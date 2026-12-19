package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Cloud sources use the same private return cache and quoted human receipt as
// Mac sources. The current exact owned row gates this, not upload selection or
// general home membership. No transcript is read from the copy.
func crewOfflineCloudHandback(ctx context.Context, user string, record ProductConversationRecord) (string, error) {
	claims := GetUserFromContext(ctx)
	if IsLocalMode() || claims == nil || claims.UserID != user || claims.AccessToken != nil || claims.Scope != "" || record.ProfileID != crewProfileID {
		return "", fmt.Errorf("cloud source owner unavailable")
	}
	project := crewResourceProjectID(record.ConversationKey)
	teamDir, err := crewTeamDir(project)
	if err != nil {
		return "", err
	}
	mu := crewTeamRecordMutex(teamDir)
	mu.Lock()
	defer mu.Unlock()
	team, err := readCrewTeam(project)
	if err != nil {
		return "", err
	}
	a, err := crewOfflineServerOwner(ctx, user, record, team)
	if err != nil {
		return "", err
	}
	roots, found, err := crewStorageRoots(record.WorkspacePath)
	if err != nil || !found || roots.ID != project || roots.Owner != team.OwnerID {
		return "", fmt.Errorf("source roots changed")
	}
	b := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}
	if !b.valid() {
		return "", fmt.Errorf("source binding changed")
	}
	path, err := crewOfflineAppReturnsPathIn(roots.Private, record)
	if err != nil {
		return "", err
	}
	cached, err := readCrewOfflineAppReturns(path, b)
	if err != nil {
		return "", err
	}
	readStarted := time.Now()
	accepted, read, err := crewOfflineCloudSourceAccepted(user, record, crewOfflineAppReturnsText(cached.Records), crewOfflineAppReturnsReceipt(cached.Records))
	if err != nil {
		return "", err
	}
	// Before #9123 every sync read and decoded the whole chat (read=full); now only its header unless returns wait.
	if took := time.Since(readStarted); read == "full" || took >= 50*time.Millisecond {
		logAtMostEvery("offline_handback_read|"+record.SessionID, 10*time.Minute, "[AGENT_OFFLINE_COPY] project=%s session=%s event=handback_source_read read=%s returns=%d ms=%d",
			project, record.SessionID, read, len(cached.Records), took.Milliseconds())
	}
	dir, err := crewOfflineDirectory(project, a.ID)
	if err != nil {
		return "", err
	}
	if accepted {
		ids := make([]string, 0, len(cached.Records))
		for _, r := range cached.Records {
			ids = append(ids, r.ID)
		}
		if err = acknowledgeCrewOfflineReturns(project, a.ID, dir, b, ids); err != nil {
			return "", err
		}
		cached.Records = nil
	}
	// Preserve an unreceipted batch: newer replies must not change its receipt.
	if len(cached.Records) == 0 {
		state, err := readCrewOfflineReturns(dir, b)
		if err != nil {
			return "", err
		}
		pending := state.Pending
		if len(pending) > 200 {
			pending = pending[:200]
		}
		cached = crewOfflineAppReturns{Binding: b, Records: pending}
		if err = fsutil.WriteJSONAtomic(path, cached, 0600); err != nil {
			return "", err
		}
	}
	log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=handback_cached count=%d place=server", project, a.ID, record.SessionID, len(cached.Records))
	return path, nil
}

// crewOfflineCloudSourceAccepted checks that the source chat is still this person's session and whether a saved HUMAN
// message already carries the cached returns (text). It reads the chat's header, and its history lines only when
// returns wait, filtered by the receipt before decoding (#9123). read says what was read: header, header+log, or full
// when the chat is not on this server's disk and the whole record came back.
func crewOfflineCloudSourceAccepted(user string, record ProductConversationRecord, text, receipt string) (accepted bool, read string, err error) {
	checked := false
	raw, err := readChatHistoryConversation(user, record.SessionID, record.WorkspacePath, func(fullPath string) ([]byte, error) {
		var e error
		if accepted, read, e = crewOfflineSourceFileAccepted(fullPath, user, record.SessionID, text, receipt); e != nil {
			return nil, e
		}
		checked = true
		return []byte("{}"), nil
	})
	if err != nil {
		return false, read, err
	}
	if checked {
		return accepted, read, nil
	}
	var saved struct {
		UserID  string                    `json:"user_id"`
		Session string                    `json:"session_id"`
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if json.Unmarshal(raw, &saved) != nil || saved.UserID != user || saved.Session != record.SessionID {
		return false, "full", errCrewOfflineSourceChanged
	}
	return crewOfflineAppReturnsAccepted(saved.History, text), "full", nil
}

var errCrewOfflineSourceChanged = errors.New("source saved history changed")

// crewOfflineSourceFileAccepted is crewOfflineCloudSourceAccepted for a chat file on this server's disk: the header for
// the owner check, the history lines only when text (cached returns) is set.
func crewOfflineSourceFileAccepted(fullPath, user, sessionID, text, receipt string) (accepted bool, read string, err error) {
	header, err := chatlog.LoadHeader(fullPath)
	if err != nil {
		return false, "", err
	}
	var id struct {
		UserID  string `json:"user_id"`
		Session string `json:"session_id"`
	}
	if json.Unmarshal(header, &id) != nil || id.UserID != user || id.Session != sessionID {
		return false, "header", errCrewOfflineSourceChanged
	}
	if text == "" {
		return false, "header", nil
	}
	accepted, err = crewOfflineAppReturnsAcceptedInFile(fullPath, user, sessionID, text, receipt)
	return accepted, "header+log", err
}
