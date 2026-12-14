package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type crewOfflineAppJob struct{ again bool }

var crewOfflineAppJobs = struct {
	sync.Mutex
	pending map[string]*crewOfflineAppJob
}{pending: map[string]*crewOfflineAppJob{}}

// A finished turn only queues work. No native I/O, remote request or failed
// copy can delay or fail that turn. Overlapping turns coalesce, without polling.
func (api *StreamingAPI) queueCrewOfflineAppTurn(user, session, workspace string) {
	if user == "" || session == "" || workspace == "" {
		return
	}
	queueCrewOfflineAppJob(user, session, func(ctx context.Context) error { return api.syncCrewOfflineAppTurn(ctx, user, session, workspace) })
}

func queueCrewOfflineAppJob(user, session string, run func(context.Context) error) {
	key := user + "\x00" + session
	crewOfflineAppJobs.Lock()
	if current := crewOfflineAppJobs.pending[key]; current != nil {
		current.again = true
		crewOfflineAppJobs.Unlock()
		return
	}
	job := &crewOfflineAppJob{}
	crewOfflineAppJobs.pending[key] = job
	crewOfflineAppJobs.Unlock()
	go func() {
		for {
			// One catch-up may span many deltas; each delta has its own deadline (sendCrewOfflineAppDelta),
			// so a long backlog is not cut off mid-upload (live: invalid_chunks at the 60-second mark).
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			err := run(ctx)
			cancel()
			if err != nil {
				log.Printf("[AGENT_OFFLINE_COPY] session=%s event=refused reason=source_sync_failed", session)
			}
			crewOfflineAppJobs.Lock()
			if !job.again {
				delete(crewOfflineAppJobs.pending, key)
				crewOfflineAppJobs.Unlock()
				return
			}
			job.again = false
			crewOfflineAppJobs.Unlock()
		}
	}()
}

// syncCrewOfflineAppProjectNow brings every shared chat of this Mac Crew up to date on the server before a copy is
// sent (#3218, owner 19 Nov: sharing and then sending at once must still work). It waits for a sync already running
// for a chat, then runs one itself; a turn that finishes meanwhile queues the usual follow-up. Unshared chats return
// after one status call.
func (api *StreamingAPI) syncCrewOfflineAppProjectNow(ctx context.Context, user, project string) error {
	records, err := defaultProductConversationRegistryStore().projectChats(ctx, user, crewProfileID, project)
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.SessionID == "" || r.WorkspacePath == "" {
			continue
		}
		// One chat that can't be sent (an empty one, say) must not hold back the others (#6791).
		if e := api.syncCrewOfflineAppNow(ctx, user, r.SessionID, r.WorkspacePath); e != nil && err == nil {
			err = e
		}
	}
	// A machine that is off must not hold back this Mac's own chats: its failure is logged where it happens.
	for _, machine := range api.crewMachineProjects(ctx, user, project) {
		for _, chat := range machine.Chats {
			_ = runCrewOfflineAppJob(ctx, user, chat.SessionID, func(ctx context.Context) error {
				return api.syncCrewOfflineMachineChat(ctx, user, project, machine, chat)
			})
		}
	}
	return err
}

// queueCrewOfflineMachineChats sends the machine chats that moved on since the last list to their Team copy.
func (api *StreamingAPI) queueCrewOfflineMachineChats(user, project string, previous, next []crewMachineProject) {
	seen := map[string]crewMachineChat{}
	for _, machine := range previous {
		for _, chat := range machine.Chats {
			seen[machine.prefix()+chat.Tab] = chat
		}
	}
	for _, machine := range next {
		for _, chat := range machine.Chats {
			old, known := seen[machine.prefix()+chat.Tab]
			if chat.SessionID == "" || known && old.LastMessageAt == chat.LastMessageAt && old.SessionID == chat.SessionID {
				continue
			}
			queueCrewOfflineAppJob(user, chat.SessionID, func(ctx context.Context) error {
				return api.syncCrewOfflineMachineChat(ctx, user, project, machine, chat)
			})
		}
	}
}

// crewOfflineAppProjectJobs coalesces Team record changes per Mac Crew: one project sync at a time, plus one more if
// the record changed again meanwhile.
var crewOfflineAppProjectJobs sync.Map // project -> *crewOfflineAppJob

// crewOfflineAppProjectDebounce coalesces rapid bursts of team.changed relay events into one project scan
// while keeping synchronous syncCrewOfflineAppProjectNow calls immediate.
var crewOfflineAppProjectDebounce = 5 * time.Second

// queueCrewOfflineAppProject brings this Mac Crew's shared chats up to date on the server after its Team record
// changed. A chat that just became Full chat was never sent (a copy only followed a finished turn), so Fork refused
// it as "not on the server yet" until the agent next answered. Unshared chats cost one status call each.
func (api *StreamingAPI) queueCrewOfflineAppProject(user, project string) {
	if user == "" || project == "" {
		return
	}
	job := &crewOfflineAppJob{}
	if current, busy := crewOfflineAppProjectJobs.LoadOrStore(project, job); busy {
		crewOfflineAppJobs.Lock()
		current.(*crewOfflineAppJob).again = true
		crewOfflineAppJobs.Unlock()
		return
	}
	go func() {
		for {
			if crewOfflineAppProjectDebounce > 0 {
				time.Sleep(crewOfflineAppProjectDebounce)
				crewOfflineAppJobs.Lock()
				job.again = false
				crewOfflineAppJobs.Unlock()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			err := api.syncCrewOfflineAppProjectNow(ctx, user, project)
			cancel()
			if err != nil {
				log.Printf("[AGENT_OFFLINE_COPY] project=%s event=team_change_sync_failed reason=%s error_type=%T", project, crewOfflineErrorReason(err), err)
			}
			crewOfflineAppJobs.Lock()
			again := job.again
			job.again = false
			if !again {
				crewOfflineAppProjectJobs.Delete(project)
			}
			crewOfflineAppJobs.Unlock()
			if !again {
				return
			}
		}
	}()
}

func (api *StreamingAPI) syncCrewOfflineAppNow(ctx context.Context, user, session, workspace string) error {
	return runCrewOfflineAppJob(ctx, user, session, func(ctx context.Context) error { return api.syncCrewOfflineAppTurn(ctx, user, session, workspace) })
}

func runCrewOfflineAppJob(ctx context.Context, user, session string, run func(context.Context) error) error {
	if session == "" {
		return nil
	}
	key := user + "\x00" + session
	job := &crewOfflineAppJob{}
	for {
		crewOfflineAppJobs.Lock()
		if crewOfflineAppJobs.pending[key] == nil {
			crewOfflineAppJobs.pending[key] = job
			crewOfflineAppJobs.Unlock()
			break
		}
		crewOfflineAppJobs.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	err := run(ctx)
	crewOfflineAppJobs.Lock()
	again := job.again
	delete(crewOfflineAppJobs.pending, key)
	crewOfflineAppJobs.Unlock()
	if again {
		queueCrewOfflineAppJob(user, session, run)
	}
	return err
}

func (api *StreamingAPI) syncCrewOfflineAppTurn(ctx context.Context, user, session, workspace string) error {
	claims := &UserClaims{UserID: user, Username: user}
	ctx = context.WithValue(ctx, UserContextKey, claims)
	if !IsLocalMode() {
		return api.syncCrewOfflineServerTurn(ctx, user, session, workspace)
	}
	records, err := defaultProductConversationRegistryStore().crewWorkspaceChats(ctx, user, workspace)
	if err != nil {
		logCrewOfflineSyncFailed(session, "source_registry", err)
		return err
	}
	var record ProductConversationRecord
	for _, r := range records {
		if r.ProfileID == crewProfileID && r.SessionID == session && r.WorkspacePath == workspace {
			if record.ConversationKey != "" {
				return fmt.Errorf("source session is ambiguous")
			}
			record = r
		}
	}
	if record.ConversationKey == "" {
		return nil
	}
	project := crewResourceProjectID(record.ConversationKey)
	tab := strings.TrimPrefix(record.ConversationKey, project+codeChatSideMarker)
	if record.ConversationKey == project || record.ConversationKey == crewOwnerDefaultAgentKey(project) {
		tab = macDefaultTab
	}
	return sendCrewOfflineMacCopy(ctx, user, crewOfflineMacSource{project: project, tab: tab, record: record,
		stamp: func() string {
			stamp, _ := StatChatHistoryConversation(user, session, workspace)
			return stamp
		},
		history: func() ([]json.RawMessage, error) {
			raw, err := ReadChatHistoryConversation(user, session, workspace)
			if err != nil {
				return nil, err
			}
			return crewOfflineSavedHistory(raw, user, session)
		}})
}

// syncCrewOfflineMachineChat does the same for a chat on a linked machine (#6791): only this Mac holds both the Team
// connection and the machine's, so it reads the chat there when the Team wants a copy of it.
func (api *StreamingAPI) syncCrewOfflineMachineChat(ctx context.Context, user, project string, machine crewMachineProject, chat crewMachineChat) error {
	if chat.SessionID == "" {
		return nil
	}
	ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: user, Username: user})
	roots, found, err := crewStorageRoots(crewProjectRootByID(project))
	if err != nil || !found {
		err = fmt.Errorf("source project ownership changed")
		logCrewOfflineSyncFailed(chat.SessionID, "source_roots", err)
		return err
	}
	tab := machine.prefix() + chat.Tab
	source := crewOfflineMacSource{project: project, tab: tab, machine: true,
		record: ProductConversationRecord{ProfileID: crewProfileID, ConversationKey: project + codeChatSideMarker + tab, ConversationID: chat.ConversationID, SessionID: chat.SessionID, WorkspacePath: roots.Virtual},
		stamp: func() string {
			if chat.LastMessageAt == "" {
				return ""
			}
			return "machine:" + chat.LastMessageAt
		},
		history: func() ([]json.RawMessage, error) {
			result := api.callCrewMachine(ctx, user, project, "", machine, chat, crewChatCall{Operation: crewMachineHistoryOperation})
			if result.Status != http.StatusOK {
				return nil, &crewRemoteHTTPError{Status: result.Status, Message: "the machine did not send the chat"}
			}
			return crewOfflineSavedHistory(result.Body, "", chat.SessionID)
		}}
	return sendCrewOfflineMacCopy(ctx, user, source)
}

// crewOfflineSavedHistory is a saved chat's messages; user "" is a chat on a machine, which has its own accounts.
func crewOfflineSavedHistory(raw []byte, user, session string) ([]json.RawMessage, error) {
	var saved struct {
		UserID  string            `json:"user_id"`
		Session string            `json:"session_id"`
		History []json.RawMessage `json:"conversation_history"`
	}
	if json.Unmarshal(raw, &saved) != nil || user != "" && saved.UserID != user || saved.Session != session {
		return nil, fmt.Errorf("source history owner changed")
	}
	return saved.History, nil
}

// No raw error text: remote bodies, transcript/parser errors and
// OS paths may hold private content. Stage/status/reason are enough to
// locate the failing boundary without logging that content.
func logCrewOfflineSyncFailed(session, stage string, err error) {
	status := 0
	var remote *crewRemoteHTTPError
	if errors.As(err, &remote) {
		status = remote.Status
	}
	log.Printf("[AGENT_OFFLINE_COPY] session=%s event=source_sync_failed stage=%s status=%d reason=%s error_type=%T retry=next_finished_turn", session, stage, status, crewOfflineErrorReason(err), err)
}

// crewOfflineMacSource is one chat this Mac copies to the Team: its own, or one on a linked machine.
type crewOfflineMacSource struct {
	project, tab string
	record       ProductConversationRecord
	stamp        func() string // changes when the chat does; "" when unknown
	history      func() ([]json.RawMessage, error)
	machine      bool
}

func sendCrewOfflineMacCopy(ctx context.Context, user string, source crewOfflineMacSource) (retErr error) {
	project, record, session := source.project, source.record, source.record.SessionID
	stage := "source_pair"
	defer func() {
		if retErr != nil {
			logCrewOfflineSyncFailed(session, stage, retErr)
		}
	}()
	pair, err := crewroot.ReadSync(project)
	if err != nil {
		return err
	}
	if pair == nil || pair.Side != "local" || pair.ConnectionID == "" || pair.PeerProjectID == "" {
		return nil
	}
	stage = "source_connection"
	connection, err := desktopConnectionFor(user, pair.ConnectionID)
	if err != nil {
		return err
	}
	binding := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}
	var status struct {
		crewOfflineCursor
		Wanted bool   `json:"wanted"`
		Agent  string `json:"agent"`
		Reset  bool   `json:"reset"`
	}
	reset := crewOfflineRewindPending(record)
	base := "/api/crew-teams/" + url.PathEscape(pair.PeerProjectID)
	stage = "remote_status"
	if err = crewTeamRemoteJSON(ctx, user, connection, http.MethodPost, base+"/offline-copy-status", map[string]any{"provider": binding.Provider, "session": binding.Session, "attachment": binding.Attachment, "source_tab": source.tab, "reset": reset}, &status); err != nil {
		return err
	}
	if reset && status.Wanted && status.Reset {
		clearCrewOfflineRewind(record)
	}
	skipKey := "offline_copy_app_skip|" + project + "|" + session
	if !status.Wanted {
		if dir := crewOfflineSourceJournalDir(record); dir != "" {
			crewOfflineMigrateUnsharedLegacyIfConfirmed(dir, filepath.Join(dir, "messages.jsonl"), record.ConversationKey, session)
		}
		logOnChangeEvery(skipKey, logOnChangeSteady, "[AGENT_OFFLINE_COPY] project=%s session=%s event=skipped reason=app_not_shared", project, session)
		return nil
	}
	logOnChangeLast.Delete(skipKey)
	if status.Agent == "" {
		return fmt.Errorf("source agent unavailable")
	}
	stage = "source_roots"
	roots, found, err := crewStorageRoots(record.WorkspacePath)
	if err != nil || !found || roots.Owner != user {
		return fmt.Errorf("source project ownership changed")
	}
	var (
		rawLoaded     bool
		cachedRaw     []json.RawMessage
		historyLoaded bool
		cachedHistory []llmtypes.MessageContent
	)
	loadRawHistory := func() ([]json.RawMessage, error) {
		if rawLoaded {
			return cachedRaw, nil
		}
		saved, rErr := source.history()
		if rErr != nil {
			return nil, rErr
		}
		cachedRaw, rawLoaded = saved, true
		return cachedRaw, nil
	}
	loadHistory := func() ([]llmtypes.MessageContent, error) {
		if historyLoaded {
			return cachedHistory, nil
		}
		rawHist, rErr := loadRawHistory()
		if rErr != nil {
			return nil, rErr
		}
		decoded := make([]llmtypes.MessageContent, 0, len(rawHist))
		for _, item := range rawHist {
			var msg llmtypes.MessageContent
			if uErr := json.Unmarshal(item, &msg); uErr != nil {
				return nil, fmt.Errorf("source history owner changed")
			}
			decoded = append(decoded, msg)
		}
		cachedHistory = decoded
		historyLoaded = true
		return cachedHistory, nil
	}
	stage = "portable_journal"
	dir, legacyPath, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		return err
	}
	cursor := status.crewOfflineCursor
	route := base + "/agents/" + url.PathEscape(status.Agent) + "/offline-copy/"
	// Legacy messages.jsonl migration (#7895): finish syncing any unsynced bytes
	// already in messages.jsonl first; once server offset == local size, replace
	// messages.jsonl with the 4 KB tail.bin and delete messages.jsonl.
	if st, lErr := os.Lstat(legacyPath); lErr == nil {
		if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("private source journal changed")
		}
		file, oErr := os.Open(legacyPath)
		if oErr != nil {
			return oErr
		}
		sourceSize := st.Size()
		stage = "cursor_prefix"
		if cursor.Offset < 0 || cursor.Offset > sourceSize {
			file.Close()
			return fmt.Errorf("source cursor exceeds its journal")
		}
		if got, hErr := crewOfflineFileTailHash(file, cursor.Offset); hErr != nil || got != cursor.TailHash {
			file.Close()
			return fmt.Errorf("source journal prefix changed")
		}
		for cursor.Offset < sourceSize {
			if err = ctx.Err(); err != nil {
				file.Close()
				return err
			}
			n := min(int64(crewOfflineDeltaLimit), sourceSize-cursor.Offset)
			data := make([]byte, n)
			if _, err = file.ReadAt(data, cursor.Offset); err != nil {
				file.Close()
				return err
			}
			end := bytes.LastIndexByte(data, '\n') + 1
			if end == 0 {
				file.Close()
				return fmt.Errorf("one source message exceeds delta capacity")
			}
			data = data[:end]
			stage = "delta_upload"
			ack, e := sendCrewOfflineAppDelta(ctx, user, connection, route, binding, cursor, sourceSize, data)
			if e != nil {
				file.Close()
				return e
			}
			stage = "delta_receipt"
			wantHash, e := crewOfflineFileTailHash(file, cursor.Offset+int64(len(data)))
			if e != nil || ack.Offset != cursor.Offset+int64(len(data)) || ack.Revision != cursor.Revision+1 || ack.TailHash != wantHash {
				file.Close()
				return fmt.Errorf("source acknowledgement changed")
			}
			cursor = ack
			stage = "save_cursor"
			if err = fsutil.WriteJSONAtomic(filepath.Join(dir, "ack.json"), cursor, 0600); err != nil {
				file.Close()
				return err
			}
		}
		file.Close()
		stage = "legacy_migration"
		if _, _, err = crewOfflineMigrateLegacyJournal(dir, legacyPath, record.ConversationKey, session, cursor.Offset, cursor.TailHash, loadHistory, nil, "fully_synced"); err != nil {
			return err
		}
	} else if !os.IsNotExist(lErr) {
		return lErr
	}

	sourceStamp := source.stamp()
	stage = "tail_sync"
	cursor, _, err = syncCrewOfflineTailTarget(ctx, cursor, crewOfflineTailTarget{
		project:         pair.PeerProjectID,
		agent:           status.Agent,
		session:         session,
		conversationKey: record.ConversationKey,
		stateDir:        dir,
		writeAckFile:    true,
		sourceStamp:     sourceStamp,
		justReset:       reset,
		loadRawHistory:  loadRawHistory,
		commitBatch: func(ctx context.Context, cur crewOfflineCursor, sourceSize int64, data []byte) (crewOfflineCursor, error) {
			return sendCrewOfflineAppDelta(ctx, user, connection, route, binding, cur, sourceSize, data)
		},
		resetServer: func(ctx context.Context, reason string) (crewOfflineCursor, error) {
			var refreshed struct {
				crewOfflineCursor
				Wanted bool   `json:"wanted"`
				Agent  string `json:"agent"`
				Reset  bool   `json:"reset"`
			}
			if e := crewTeamRemoteJSON(ctx, user, connection, http.MethodPost, base+"/offline-copy-status", map[string]any{
				"provider":     binding.Provider,
				"session":      binding.Session,
				"attachment":   binding.Attachment,
				"source_tab":   source.tab,
				"reset":        true,
				"reset_reason": reason,
			}, &refreshed); e != nil {
				return crewOfflineCursor{}, e
			}
			if !refreshed.Wanted || !refreshed.Reset || refreshed.Agent == "" {
				return crewOfflineCursor{}, fmt.Errorf("source reset unavailable")
			}
			status.Agent = refreshed.Agent
			route = base + "/agents/" + url.PathEscape(status.Agent) + "/offline-copy/"
			return refreshed.crewOfflineCursor, nil
		},
	})
	if err != nil {
		return err
	}
	if source.machine {
		return nil // answers given to the copy are not brought back to a machine's chat
	}
	stage = "handback"
	return syncCrewOfflineAppReturnsLazy(ctx, user, connection, route, record, loadHistory)
}

func crewOfflineFileTailHash(file *os.File, offset int64) (string, error) {
	start := max(int64(0), offset-4096)
	raw := make([]byte, offset-start)
	if len(raw) > 0 {
		if _, err := file.ReadAt(raw, start); err != nil {
			return "", err
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func sendCrewOfflineAppDelta(ctx context.Context, user string, c desktopConnection, route string, b crewOfflineBinding, cursor crewOfflineCursor, sourceSize int64, data []byte) (crewOfflineCursor, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	content := map[string][]byte{}
	version, err := chunkReader(bytes.NewReader(data), int64(len(data)), false, func(id string, data []byte) error { content[id] = bytes.Clone(data); return nil })
	if err != nil {
		return cursor, err
	}
	in := crewOfflineDelta{crewOfflineBinding: b, BaseRevision: cursor.Revision, Offset: cursor.Offset, PreviousTailHash: cursor.TailHash, Delta: version, SourceSize: sourceSize}
	var plan struct {
		Missing []string `json:"missing"`
	}
	if err = crewTeamRemoteJSON(ctx, user, c, http.MethodPost, route+"plan", in, &plan); err != nil {
		return cursor, err
	}
	query := url.Values{"provider": {b.Provider}, "session": {b.Session}, "attachment": {b.Attachment}}
	var frames bytes.Buffer
	flush := func() error {
		if frames.Len() == 0 {
			return nil
		}
		response, e := crewTeamRemoteDo(ctx, user, c, http.MethodPut, route+"chunks?"+query.Encode(), "application/octet-stream", bytes.NewReader(frames.Bytes()))
		if response != nil {
			io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			response.Body.Close()
		}
		if e != nil {
			status := 0
			var remote *crewRemoteHTTPError
			if errors.As(e, &remote) {
				status = remote.Status
			}
			log.Printf("[AGENT_OFFLINE_COPY] session=%s event=chunks_upload_failed bytes=%d limit=%d status=%d revision=%d offset=%d reason=%s retry=next_finished_turn", b.Session, frames.Len(), chunkBatchBytes, status, cursor.Revision, cursor.Offset, crewOfflineErrorReason(e))
		}
		frames.Reset()
		return e
	}
	for _, id := range plan.Missing {
		chunk, ok := content[id]
		if !ok {
			return cursor, fmt.Errorf("unknown source chunk requested")
		}
		if frames.Len()+36+len(chunk) > chunkBatchBytes {
			if err = flush(); err != nil {
				return cursor, err
			}
		}
		if err = writeChunkFrame(&frames, id, chunk); err != nil {
			return cursor, err
		}
	}
	if err = flush(); err != nil {
		return cursor, err
	}
	var ack crewOfflineCursor
	err = crewTeamRemoteJSON(ctx, user, c, http.MethodPost, route+"commit", in, &ack)
	return ack, err
}

// crewOfflineErrorReason classifies an offline-copy failure into a safe reason label without logging raw error text
// (which can include remote bodies, transcript parser snippets, or OS paths).
func crewOfflineErrorReason(err error) string {
	var remote *crewRemoteHTTPError
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case os.IsNotExist(err):
		return "not_found"
	case os.IsPermission(err):
		return "permission_denied"
	case errors.As(err, &remote):
		return "remote_refused"
	default:
		return "operation_failed"
	}
}
