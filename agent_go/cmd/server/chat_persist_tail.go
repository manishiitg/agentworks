package server

import (
	"context"
	"encoding/json"
	"github.com/manishiitg/coding-agent-loop/workspace/chatlog"
	"log"
	"maps"
	"os"
	"reflect"
	"strings"
	"time"

	internalevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func visibleResumeUser(message llmtypes.MessageContent) bool {
	role := strings.ToLower(strings.TrimSpace(string(message.Role)))
	if role != "human" && role != "user" {
		return false
	}
	// Match the projection's exact role/text rules, but never encode old tool rows.
	raw, err := json.Marshal(message)
	if err != nil {
		return false
	}
	_, text := chatHistoryMessageRoleAndText(raw)
	return !isClaudeLocalCommandRecord(text) && !isProviderTaskNotification(text)
}
func visibleResumeUserCount(history []llmtypes.MessageContent) int {
	n := 0
	for _, message := range history {
		if visibleResumeUser(message) {
			n++
		}
	}
	return n
}

// Called under chatConversationMutex, after current session/file admission.
// A proven saved prefix means full alignment's cursor ends at the old tail:
// every remaining incoming row is new, even when its text repeats an old row.
func (api *StreamingAPI) persistableChatTail(user, session, path string, history []llmtypes.MessageContent) (*resumeHistorySource, []llmtypes.MessageContent, bool) {
	source, tail, _, fallback, _, _ := api.persistableChatTailWithReason(user, session, session, path, history)
	return source, tail, fallback == ""
}

func (api *StreamingAPI) persistableChatTailWithReason(user, liveSession, persistSession, path string, history []llmtypes.MessageContent) (*resumeHistorySource, []llmtypes.MessageContent, string, string, string, int) {
	api.conversationMux.RLock()
	lookupSession := liveSession
	source := api.resumeHistorySources[lookupSession]
	current := api.conversationHistory[lookupSession]
	if source == nil && persistSession != "" && persistSession != lookupSession {
		lookupSession = persistSession
		source = api.resumeHistorySources[lookupSession]
		current = api.conversationHistory[lookupSession]
	}
	api.conversationMux.RUnlock()
	if source == nil {
		return nil, nil, lookupSession, "no_source", "", -1
	}
	if !source.prefixStable {
		return nil, nil, lookupSession, "prefix_unstable", source.unstableReason, source.unstableMismatchIdx
	}
	if source.user != user {
		return nil, nil, lookupSession, "owner_mismatch", "", -1
	}
	if source.path != path {
		return nil, nil, lookupSession, "path_mismatch", "", -1
	}
	currentStat := statResumeHistory(user, source.workspace, path)
	if currentStat == nil {
		return nil, nil, lookupSession, "file_changed", "", -1
	}
	if !source.same(currentStat) {
		// Allow header-only metadata updates (e.g. title rename) when the
		// append-only history log file itself is unchanged and the header
		// still points to the same jsonl-v1 log at the expected row count.
		if source.log == nil || !sameResumeFile(source.log, currentStat.log) {
			return nil, nil, lookupSession, "file_changed", "", -1
		}
		_, isLog, historyCount, err := readChatConversationHeaderWithLogState(path)
		if err != nil || !isLog || historyCount != source.persistedBody+source.target.Base {
			return nil, nil, lookupSession, "file_changed", "", -1
		}
	}
	body, canonical := chatHistoryBody(history), chatHistoryBody(current)
	if source.persistedSystem && (len(history) == 0 || history[0].Role != llmtypes.ChatMessageTypeSystem) {
		return nil, nil, lookupSession, "missing_system", "", -1
	}
	if !appendableHistoryShape(history) {
		return nil, nil, lookupSession, "bad_shape", "", -1
	}
	if len(body) < source.persistedBody {
		return nil, nil, lookupSession, "shorter_history", "", -1
	}
	if len(canonical) < source.persistedBody {
		return nil, nil, lookupSession, "shorter_canonical", "", -1
	}
	if idx := firstPersistedPrefixMismatch(body, canonical, source.persistedBody); idx >= 0 {
		return nil, nil, lookupSession, "prefix_mismatch", "", idx
	}
	return source, body[source.persistedBody:], lookupSession, "", "", -1
}

func readChatConversationHeader(path string) (map[string]interface{}, error) {
	header, _, _, err := readChatConversationHeaderWithLogState(path)
	return header, err
}

func readChatConversationHeaderWithLogState(path string) (map[string]interface{}, bool, int, error) {
	raw, err := os.ReadFile(resolvedChatHistoryPath(chatHistoryStoragePath(path)))
	if os.IsNotExist(err) {
		text, found, readErr := readFileFromWorkspaceQuery(context.Background(), path, "header_only=true")
		if readErr != nil {
			return nil, false, 0, readErr
		}
		if !found {
			return nil, false, 0, os.ErrNotExist
		}
		raw, err = []byte(text), nil
	}
	if err != nil {
		return nil, false, 0, err
	}
	var header map[string]interface{}
	if err = json.Unmarshal(raw, &header); err != nil {
		return nil, false, 0, err
	}
	isLog := stringFromRecord(header, "history_log") == "jsonl-v1"
	historyCount := 0
	if count, ok := header["history_count"].(float64); ok {
		historyCount = int(count)
	}
	for _, key := range []string{"conversation_history", "history_log", "history_count", "history_system", "history_tail", "history_total"} {
		delete(header, key)
	}
	return header, isLog, historyCount, nil
}

// seedResumeSourceFromHeaderTail seeds resumeHistorySources from the small
// jsonl-v1 header file (which carries history_count and the inline recent tail)
// when a restored or idle-evicted session arrives with fallback=no_source (#6303).
// It never opens .history.jsonl and returns false whenever alignment is ambiguous.
func (api *StreamingAPI) seedResumeSourceFromHeaderTail(user, liveSession, persistSession, path string, history []llmtypes.MessageContent) (seeded bool, diskCount int, overlap int) {
	if api == nil || strings.TrimSpace(path) == "" || !appendableHistoryShape(history) {
		return false, 0, 0
	}
	body := chatHistoryBody(history)
	if len(body) == 0 {
		return false, 0, 0
	}
	stat := statResumeHistory(user, "", path)
	if stat == nil || stat.log == nil {
		return false, 0, 0
	}
	raw, err := os.ReadFile(resolvedChatHistoryPath(chatHistoryStoragePath(path)))
	if err != nil {
		return false, 0, 0
	}
	var hdr struct {
		UserID     string                    `json:"user_id"`
		HistoryLog string                    `json:"history_log"`
		Count      int                       `json:"history_count"`
		System     json.RawMessage           `json:"history_system"`
		Tail       []llmtypes.MessageContent `json:"conversation_history"`
	}
	if json.Unmarshal(raw, &hdr) != nil || hdr.HistoryLog != "jsonl-v1" || hdr.Count <= 0 {
		return false, 0, 0
	}
	if hdr.UserID != "" && hdr.UserID != user {
		return false, hdr.Count, 0
	}
	tailBody := chatHistoryBody(hdr.Tail)
	if len(tailBody) == 0 {
		return false, hdr.Count, 0
	}

	// Find the largest suffix of the disk tail that matches a prefix of body.
	maxK := min(len(tailBody), len(body))
	matched := 0
	for k := maxK; k >= 1; k-- {
		if samePersistedPrefix(tailBody[len(tailBody)-k:], body, k) {
			matched = k
			break
		}
	}
	if matched == 0 {
		// Safety guard: if body contains the end of disk's tail embedded later inside
		// body, then body started before the header tail window; let full_merge align it.
		lastTail := tailBody[len(tailBody)-1]
		if len(tailBody) >= 2 {
			prevTail := tailBody[len(tailBody)-2]
			for i := 1; i < len(body); i++ {
				if reflect.DeepEqual(body[i], lastTail) && reflect.DeepEqual(body[i-1], prevTail) {
					return false, hdr.Count, 0
				}
			}
		} else {
			for i := 0; i < len(body); i++ {
				if reflect.DeepEqual(body[i], lastTail) {
					return false, hdr.Count, 0
				}
			}
		}
	}

	base := hdr.Count - matched
	if base < 0 {
		return false, hdr.Count, 0
	}
	hasSystem := len(hdr.System) > 0 && string(hdr.System) != "null"

	api.conversationMux.Lock()
	defer api.conversationMux.Unlock()
	if api.resumeHistorySources[liveSession] != nil {
		return false, hdr.Count, 0
	}
	if persistSession != "" && persistSession != liveSession && api.resumeHistorySources[persistSession] != nil {
		return false, hdr.Count, 0
	}
	if matched > 0 {
		currentBody := chatHistoryBody(api.conversationHistory[liveSession])
		if len(currentBody) < matched || !samePersistedPrefix(body, currentBody, matched) {
			return false, hdr.Count, 0
		}
	}

	source := *stat
	source.target = resolvedResumeTarget{
		SessionID:        firstNonEmptyTrimmed(persistSession, liveSession),
		ConversationPath: path,
		Base:             base,
	}
	source.persistedBody = matched
	source.persistedSystem = hasSystem && len(history) > 0 && history[0].Role == llmtypes.ChatMessageTypeSystem
	source.persistedTurns = visibleResumeUserCount(body[:matched])
	source.prefixStable = true

	if api.resumeHistorySources == nil {
		api.resumeHistorySources = map[string]*resumeHistorySource{}
	}
	api.resumeHistorySources[liveSession] = &source
	if persistSession != "" && persistSession != liveSession {
		copySource := source
		api.resumeHistorySources[persistSession] = &copySource
	}
	return true, hdr.Count, matched
}

func (api *StreamingAPI) tryPersistChatTail(liveSession, persistSession, mode, user string, history []llmtypes.MessageContent, runtime *ChatHistoryAgentRuntime, ui []internalevents.Event, path string, patch map[string]interface{}, now time.Time, bot *ChatHistoryBotMetadata) (bool, string) {
	source, tail, lookupSession, fallback, detailReason, mismatchIdx := api.persistableChatTailWithReason(user, liveSession, persistSession, path, history)
	seededFromHeader := false
	if fallback == "no_source" {
		if ok, _, _ := api.seedResumeSourceFromHeaderTail(user, liveSession, persistSession, path, history); ok {
			seededFromHeader = true
			source, tail, lookupSession, fallback, detailReason, mismatchIdx = api.persistableChatTailWithReason(user, liveSession, persistSession, path, history)
		}
	}
	if fallback != "" {
		if fallback != "no_source" {
			switch {
			case fallback == "prefix_unstable" && detailReason != "":
				log.Printf("[CHAT_PERSIST_TAIL] session=%s persist_session=%s fallback=%s reason=%s mismatch_idx=%d", liveSession, persistSession, fallback, detailReason, mismatchIdx)
			case fallback == "prefix_mismatch":
				log.Printf("[CHAT_PERSIST_TAIL] session=%s persist_session=%s fallback=%s mismatch_idx=%d history_len=%d", liveSession, persistSession, fallback, mismatchIdx, len(history))
			default:
				log.Printf("[CHAT_PERSIST_TAIL] session=%s persist_session=%s fallback=%s", liveSession, persistSession, fallback)
			}
		}
		return false, fallback
	}
	// A failed attempt must leave the full merger's input intact.
	patch = maps.Clone(patch)
	header, isLog, historyCount, err := readChatConversationHeaderWithLogState(path)
	if err != nil {
		log.Printf("[CHAT_PERSIST_TAIL] session=%s header_error=true", liveSession)
		return false, "header_error"
	}
	if owner := stringFromRecord(header, "user_id"); owner != "" && owner != user {
		return false, "header_owner_mismatch"
	}
	afterHeaderStat := statResumeHistory(user, source.workspace, path)
	if afterHeaderStat == nil {
		return false, "file_changed_after_header"
	}
	if !source.same(afterHeaderStat) {
		if source.log == nil || !sameResumeFile(source.log, afterHeaderStat.log) || !isLog || historyCount != source.persistedBody+source.target.Base {
			return false, "file_changed_after_header"
		}
	}
	delete(patch, "conversation_history")
	if _, present := patch["title"]; !present {
		if title := stringFromRecord(header, "title"); title != "" {
			patch["title"] = title
		} else if title = chatHistoryTitleFromPersistedIndex(user, persistSession, path); title != "" {
			patch["title"] = title
		}
	}
	patch["revision"] = header["revision"]
	advanceChatConversationRevision(patch)
	var previousUI []internalevents.Event
	if value, exists := header["ui_events"]; exists {
		raw, err := json.Marshal(value)
		if err != nil || json.Unmarshal(raw, &previousUI) != nil {
			return false, "ui_events_decode_error"
		}
	}
	ui = trimChatHistoryUIEvents(mergeChatHistoryUIEvents(previousUI, ui))
	if len(ui) > 0 {
		patch["ui_events"] = ui
	}
	messages := tail
	if len(history) > 0 && history[0].Role == llmtypes.ChatMessageTypeSystem {
		messages = make([]llmtypes.MessageContent, 0, len(tail)+1)
		messages = append(messages, history[0])
		messages = append(messages, tail...)
	}
	encoded, err := chatHistoryToRaw(messages)
	if err != nil {
		return false, "encode_error"
	}
	appendStat := statResumeHistory(user, source.workspace, path)
	if !afterHeaderStat.same(appendStat) {
		return false, "file_changed_before_append"
	}
	expected, err := chatlog.VersionFromInfos(appendStat.header, appendStat.log)
	if err != nil {
		return false, "version_error"
	}
	if err = appendConversationHistoryInWorkspace(context.Background(), path, encoded, patch, &expected); err != nil {
		log.Printf("[CHAT_PERSIST_TAIL] session=%s append_error=true", liveSession)
		return false, "append_error"
	}
	// No old row can be removed by Append. Its saved prefix therefore already
	// satisfies the full writer's user-turn-loss guard without another file read.
	totalTurns := source.persistedTurns + visibleResumeUserCount(tail)
	api.rememberWrittenResumeHistory(user, lookupSession, path, history, runtime, totalTurns)
	for key, value := range patch {
		header[key] = value
	}
	if err = writeChatTailResumeSnapshot(path, header, history, totalTurns, source.target.Base); err != nil {
		log.Printf("[CHAT_PERSIST_TAIL] session=%s resume_error=true", liveSession)
		return false, "resume_error"
	}
	size := int64(0)
	if stat := statResumeHistory(user, source.workspace, path); stat != nil {
		size = stat.header.Size()
	} else {
		return false, "stat_error"
	}
	if err = updatePersistedChatHistoryIndexWithCount(user, persistSession, mode, history, len(history)+source.target.Base, runtime, path, size, now, bot); err != nil {
		log.Printf("[CHAT_PERSIST_TAIL] session=%s index_error=true", liveSession)
		return false, "index_error"
	}
	log.Printf("[CHAT_PERSIST_TAIL] session=%s seeded_from_header=%t prior_messages=%d appended_messages=%d messages=%d window_base=%d", liveSession, seededFromHeader, source.persistedBody, len(tail), len(history), source.target.Base)
	return true, ""
}

// base: saved messages before history (a recent window); positions stay the file's.
func writeChatTailResumeSnapshot(path string, metadata map[string]interface{}, history []llmtypes.MessageContent, totalTurns, base int) error {
	snapshotPath := chatHistoryResumeSnapshotPath(path)
	if snapshotPath == "" {
		return nil
	}
	start, count := len(history), 0
	for start > 0 {
		start--
		if visibleResumeUser(history[start]) {
			count++
			if count == chatHistoryResumeSnapshotTurns {
				break
			}
		}
	}
	metadata["conversation_history"] = history[start:]
	raw, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	projected := projectChatHistoryResumeWindow(raw, chatHistoryResumeSnapshotTurns, 0, start+base, len(history)+base, max(0, totalTurns-count))
	return writeRawFileToWorkspace(context.Background(), snapshotPath, string(boundChatHistoryResumeSnapshot(projected)))
}
