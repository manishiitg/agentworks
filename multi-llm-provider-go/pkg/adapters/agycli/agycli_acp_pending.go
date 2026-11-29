package agycli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
)

// agy's record answers whether its work went on after the prompt (acpcli holds the turn open while it does).
var _ acpcli.PendingWorkCheck = agyACPOutcome{}

// Bounds on what one check reads; past any of them the record proves nothing and nothing is held.
const (
	agyPendingMaxFileBytes = 1 << 20
	agyPendingMaxMessages  = 256
	agyPendingMaxChildren  = 64
	agyPendingTailBytes    = 64 * 1024
)

// PendingWork reads agy's own record of a conversation once its prompt has ended (T3 Code #39989, #45102,
// #39519). wake: a high-priority message (a finished background task, a subagent's report) is in its inbox unread,
// or already dequeued as the transcript's last step with no reply yet; agy is about to reply by itself.
// childrenAtWork: a subagent launched by one of toolCallIDs has not reported, gone idle or been killed. Unreadable
// or oversized records prove nothing, so they hold nothing.
func (o agyACPOutcome) PendingWork(sessionID string, toolCallIDs []string) (wake, childrenAtWork bool) {
	dir := agyConversationRecord(o.home, sessionID)
	if dir == "" {
		return false, false
	}
	return agyWakePending(dir), agyChildrenAtWork(filepath.Dir(filepath.Dir(dir)), sessionID, toolCallIDs)
}

// agyConversationRecord is a conversation's .system_generated folder in agy's store, "" when it can't be named.
func agyConversationRecord(home, sessionID string) string {
	if home == "" || !agyNativeSessionID.MatchString(sessionID) {
		return ""
	}
	root, err := filepath.EvalSymlinks(home)
	if err != nil {
		return ""
	}
	return filepath.Join(root, ".gemini", "antigravity-cli", "brain", sessionID, ".system_generated")
}

type agyInboxMessage struct {
	ID             string `json:"id"`
	Sender         string `json:"sender"`
	Priority       string `json:"priority"`
	SourceMetadata struct {
		ConversationID string `json:"conversationId"`
		Tool           struct {
			ConversationID string `json:"conversationId"`
			ToolCall       struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"toolCall"`
		} `json:"tool"`
	} `json:"sourceMetadata"`
}

// agyReadFile reads a regular file (never a link) up to agyPendingMaxFileBytes.
func agyReadFile(path string) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > agyPendingMaxFileBytes {
		return nil, false
	}
	data, err := os.ReadFile(path)
	return data, err == nil
}

// agyInbox lists a conversation's inbox messages (read.json, the read receipts, is not one) and its receipts.
func agyInbox(record string) ([]agyInboxMessage, map[string]bool, bool) {
	dir := filepath.Join(record, "messages")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, os.IsNotExist(err)
	}
	receipts := map[string]bool{}
	var messages []agyInboxMessage
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, ok := agyReadFile(filepath.Join(dir, name))
		if !ok {
			return nil, nil, false
		}
		if name == "read.json" {
			if json.Unmarshal(data, &receipts) != nil {
				return nil, nil, false
			}
			continue
		}
		if len(messages) >= agyPendingMaxMessages {
			return nil, nil, false
		}
		var message agyInboxMessage
		if json.Unmarshal(data, &message) != nil {
			return nil, nil, false
		}
		if message.ID == "" {
			message.ID = strings.TrimSuffix(name, ".json")
		}
		messages = append(messages, message)
	}
	return messages, receipts, true
}

func agyWakePending(record string) bool {
	messages, receipts, ok := agyInbox(record)
	if !ok {
		return false
	}
	for _, message := range messages {
		if !receipts[message.ID] && message.Priority == "MESSAGE_PRIORITY_HIGH" {
			return true
		}
	}
	// A dequeued wake is the transcript's last step until agy replies to it.
	var last struct {
		Type    string  `json:"type"`
		Content *string `json:"content"`
	}
	if json.Unmarshal(agyTranscriptLastLine(filepath.Join(record, "logs", "transcript.jsonl")), &last) != nil || last.Type != "SYSTEM_MESSAGE" {
		return false
	}
	return last.Content == nil || strings.Contains(*last.Content, "priority=MESSAGE_PRIORITY_HIGH") ||
		!strings.Contains(*last.Content, "priority=MESSAGE_PRIORITY_LOW")
}

func agyTranscriptLastLine(path string) []byte {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	start := max(info.Size()-agyPendingTailBytes, 0)
	tail, err := io.ReadAll(io.NewSectionReader(file, start, info.Size()-start))
	if err != nil {
		return nil
	}
	tail = bytes.TrimRight(tail, "\r\n")
	cut := bytes.LastIndexByte(tail, '\n')
	if cut < 0 && start > 0 {
		return nil // one line longer than the tail: unproven
	}
	return tail[cut+1:]
}

// agyChildrenAtWork: agy 1.5 subagents outlive their invoke_subagent call and ACP reports no end for them. A child
// is settled once its message, or the runtime's "has gone idle" notice naming it, is in the parent's inbox, or its
// record or swarm roster says it was killed (or parked). Only children launched by this turn's toolCallIDs count.
func agyChildrenAtWork(brain, rootID string, toolCallIDs []string) bool {
	if len(toolCallIDs) == 0 {
		return false
	}
	launched := make(map[string]bool, len(toolCallIDs))
	for _, id := range toolCallIDs {
		launched[id] = true
	}
	root := filepath.Join(brain, rootID, ".system_generated")
	entries, err := os.ReadDir(filepath.Join(root, "subagents"))
	if err != nil {
		return false
	}
	var children []string
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if entry.Type().IsRegular() && id != entry.Name() && agyNativeSessionID.MatchString(id) {
			children = append(children, id)
		}
	}
	if len(children) == 0 || len(children) > agyPendingMaxChildren {
		return false
	}
	inbox, _, ok := agyInbox(root)
	if !ok {
		return false
	}
	reported := map[string]bool{}
	for _, message := range inbox {
		if message.Sender == "system" {
			reported[message.SourceMetadata.ConversationID] = true
		} else {
			reported[message.Sender] = true
		}
	}
	gone := agySwarmMembersGone(root)
	for _, child := range children {
		if reported[child] || gone[child] {
			continue
		}
		var record struct {
			State string `json:"state"`
		}
		if data, ok := agyReadFile(filepath.Join(root, "subagents", child+".json")); ok && json.Unmarshal(data, &record) == nil && record.State == "SUBAGENT_STATE_KILLED" {
			continue // manage_subagents kill only marks the record; a killed child never reports
		}
		if launched["swarm:"+child] {
			return true
		}
		messages, _, ok := agyInbox(filepath.Join(brain, child, ".system_generated"))
		if !ok {
			continue
		}
		for _, message := range messages {
			call := message.SourceMetadata.Tool
			if message.Sender == rootID && (call.ConversationID == "" || call.ConversationID == rootID) &&
				(call.ToolCall.Name == "invoke_subagent" || call.ToolCall.Name == "swarm") && launched[call.ToolCall.ID] {
				return true
			}
		}
	}
	return false
}

// agySwarmMembersGone: the swarm roster's members that were killed or parked, by conversation id.
func agySwarmMembersGone(root string) map[string]bool {
	gone := map[string]bool{}
	data, ok := agyReadFile(filepath.Join(root, "swarm", "members.json"))
	if !ok {
		return gone
	}
	var roster struct {
		Members map[string]struct {
			ConversationID string `json:"conversation_id"`
			DesiredState   string `json:"desired_state"`
			Phase          string `json:"phase"`
			WakeMode       string `json:"wake_mode"`
		} `json:"members"`
	}
	if json.Unmarshal(data, &roster) != nil {
		return gone
	}
	for _, member := range roster.Members {
		// A parked member waits for a mention or any post; it holds nothing (T3 Code).
		parked := member.WakeMode == "mentions" || member.WakeMode == "anything"
		if member.DesiredState == "KILLED" || member.Phase == "KILLED" || parked {
			gone[member.ConversationID] = true
		}
	}
	return gone
}
