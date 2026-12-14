package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func crewOfflineServerOwner(ctx context.Context, user string, record ProductConversationRecord, t crewTeam) (crewTeamRegisteredAgent, error) {
	a, ok := t.registeredAgent(user, record.ConversationKey)
	if !ok || a.Terminal != nil || a.Place == "mac" || a.OwnerID != user || crewOfflineSourceOwner(t, user, a) != nil || !crewTeamAccountActive(user) || ownerOfCrewProjectID(t.ProjectID) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) {
		return a, fmt.Errorf("server source unavailable")
	}
	current, ok, err := defaultProductConversationRegistryStore().lookupEntry(ctx, user, crewProfileID, record.ConversationKey)
	if err != nil {
		return a, err
	}
	if !ok || current.SessionID != record.SessionID || current.ConversationID != record.ConversationID || current.WorkspacePath != record.WorkspacePath || current.ProfileID != record.ProfileID {
		return a, fmt.Errorf("server source binding changed")
	}
	return a, nil
}

func crewOfflineServerSource(ctx context.Context, user string, record ProductConversationRecord, t crewTeam) (crewTeamRegisteredAgent, error) {
	a, err := crewOfflineServerOwner(ctx, user, record, t)
	if err != nil {
		return a, err
	}
	wanted, err := crewOfflineAppWanted(t, a, crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID})
	if err != nil || !wanted {
		return a, fmt.Errorf("server source not requested")
	}
	return a, nil
}

// crewOfflineServerCopy is one Team's copy of a server chat: the Team's project, its row for the chat, and whether that
// row may still have a copy now.
type crewOfflineServerCopy struct {
	project, agent string
	allowed        func(crewTeam) error
}

// crewOfflineLinkedCopies are the copies an online project's chat has in the Teams that use the project, where its
// maker shares it. Without one, a teammate's agent could not read a chat shared with it (#6791).
func crewOfflineLinkedCopies(user, project string, record ProductConversationRecord) []crewOfflineServerCopy {
	if !crewLivesOnServer(project) {
		return nil
	}
	owner := crewTeamProjectMakerID(project, user)
	source := func(t crewTeam) (crewTeamRegisteredAgent, error) {
		a, ok := t.registeredAgent(owner, record.ConversationKey)
		if !ok || !crewTeamProjectMakerAllowed(t, project, user) || !crewTeamAccountActive(user) {
			return a, fmt.Errorf("online source unavailable")
		}
		if wanted, err := crewOfflineAppWanted(t, a); err != nil || !wanted {
			return a, fmt.Errorf("online source not requested")
		}
		return a, nil
	}
	var out []crewOfflineServerCopy
	for _, t := range crewTeamsJoinedBy(project) {
		a, err := source(t)
		if err != nil {
			continue
		}
		out = append(out, crewOfflineServerCopy{project: t.ProjectID, agent: a.ID, allowed: func(current crewTeam) error {
			_, err := source(current)
			return err
		}})
	}
	return out
}

// queueCrewOfflineLinkedCopies sends an online project's chats to the Teams that now share them: sharing one must work
// at once, not after the chat's next turn.
func queueCrewOfflineLinkedCopies(project string) {
	api := runningServerAPI
	if IsLocalMode() || api == nil {
		return
	}
	queued := map[string]bool{}
	for _, t := range crewTeamsJoinedBy(project) {
		for _, a := range t.Agents {
			maker := crewTeamProjectMaker(a.OwnerID)
			if maker == "" || crewTeamRowProject(t, a.OwnerID) != project || queued[maker+a.ChatKey] {
				continue
			}
			if wanted, err := crewOfflineAppWanted(t, a); err != nil || !wanted {
				continue
			}
			record, ok, err := defaultProductConversationRegistryStore().lookupEntry(context.Background(), maker, crewProfileID, a.ChatKey)
			if err != nil || !ok {
				continue
			}
			queued[maker+a.ChatKey] = true
			api.queueCrewOfflineAppTurn(maker, record.SessionID, record.WorkspacePath)
		}
	}
}

// The same coalesced finished-turn worker captures server sources. It writes
// only appended portable JSONL chunks, with a fresh source gate per commit.
func (api *StreamingAPI) syncCrewOfflineServerTurn(ctx context.Context, user, session, workspace string) (retErr error) {
	records, err := defaultProductConversationRegistryStore().crewWorkspaceChats(ctx, user, workspace)
	if err != nil {
		return err
	}
	var record ProductConversationRecord
	for _, r := range records {
		if r.ProfileID == crewProfileID && r.SessionID == session && r.WorkspacePath == workspace && !hiddenFromTabStrip(r.ConversationKey) {
			if record.ConversationKey != "" {
				return fmt.Errorf("server source ambiguous")
			}
			record = r
		}
	}
	if record.ConversationKey == "" {
		return nil
	}
	project := crewResourceProjectID(record.ConversationKey)
	var copies []crewOfflineServerCopy
	if t, err := readCrewTeam(project); err == nil {
		// Return receipts use exact ownership even if sync selection is now off.
		// This never provisions a home or captures an otherwise private source.
		if _, e := crewOfflineServerOwner(ctx, user, record, t); e == nil {
			if _, e := crewOfflineCloudHandback(ctx, user, record); e != nil {
				logOnChange("offline_handback_skip|"+project+"|"+session, "[AGENT_OFFLINE_COPY] project=%s session=%s event=handback_skipped reason=cloud_source_unavailable", project, session)
			}
		}
		if a, err := crewOfflineServerSource(ctx, user, record, t); err == nil {
			copies = append(copies, crewOfflineServerCopy{project: project, agent: a.ID, allowed: func(current crewTeam) error {
				_, err := crewOfflineServerSource(ctx, user, record, current)
				return err
			}})
		}
	}
	copies = append(copies, crewOfflineLinkedCopies(user, project, record)...)
	if len(copies) == 0 {
		return nil // ordinary private chats are not copied implicitly
	}
	stage := "history"
	log.Printf("[AGENT_OFFLINE_COPY] project=%s session=%s copies=%d event=server_capture_started", project, session, len(copies))
	defer func() {
		if retErr != nil {
			log.Printf("[AGENT_OFFLINE_COPY] project=%s session=%s event=server_capture_failed stage=%s reason=%s error_type=%T", project, session, stage, crewOfflineErrorReason(retErr), retErr)
		} else {
			log.Printf("[AGENT_OFFLINE_COPY] project=%s session=%s event=server_capture_finished", project, session)
		}
	}()
	roots, found, err := crewStorageRoots(workspace)
	if err != nil || !found || roots.ID != project || roots.Owner != ownerOfCrewProjectID(project) {
		return fmt.Errorf("source project changed")
	}
	raw, err := ReadChatHistoryConversation(user, session, workspace)
	if err != nil {
		return err
	}
	rawHistory, err := crewOfflineSavedHistory(raw, user, session)
	if err != nil {
		return err
	}
	loadHistory := func() ([]llmtypes.MessageContent, error) {
		decoded := make([]llmtypes.MessageContent, 0, len(rawHistory))
		for _, item := range rawHistory {
			var msg llmtypes.MessageContent
			if uErr := json.Unmarshal(item, &msg); uErr != nil {
				return nil, fmt.Errorf("source history owner changed")
			}
			decoded = append(decoded, msg)
		}
		return decoded, nil
	}
	stage = "journal"
	dir, legacyPath, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		return err
	}
	binding := crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}
	rewind := crewOfflineRewindPending(record)
	targetStateDir := func(target crewOfflineServerCopy) (string, error) {
		if target.project == project {
			return dir, nil
		}
		return crewOfflineEnsureNoSymlinkSubdir(dir, "targets", crewTransferDigest(target.project+"/"+target.agent)[:16])
	}

	// Legacy messages.jsonl migration (#7895): finish syncing existing messages.jsonl
	// bytes to every target copy first, then replace messages.jsonl with the 4 KB tail.
	if st, lErr := os.Lstat(legacyPath); lErr == nil {
		if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("private source journal changed")
		}
		f, oErr := os.Open(legacyPath)
		if oErr != nil {
			return oErr
		}
		var extraDirs []string
		for _, target := range copies {
			stage = "delta_commit"
			if err := target.writeLegacyFile(ctx, f, binding, rewind); err != nil {
				f.Close()
				return fmt.Errorf("copy for team %s: %w", target.project, err)
			}
			td, tdErr := targetStateDir(target)
			if tdErr != nil {
				f.Close()
				return tdErr
			}
			if td != dir {
				extraDirs = append(extraDirs, td)
			}
		}
		tailHash, hErr := crewOfflineFileTailHash(f, st.Size())
		f.Close()
		if hErr != nil {
			return hErr
		}
		stage = "legacy_migration"
		if _, _, err := crewOfflineMigrateLegacyJournal(dir, legacyPath, record.ConversationKey, session, st.Size(), tailHash, loadHistory, extraDirs, "fully_synced"); err != nil {
			return err
		}
		rewind = false
	} else if !os.IsNotExist(lErr) {
		return lErr
	}

	for _, target := range copies {
		stage = "delta_commit"
		stateDir, tdErr := targetStateDir(target)
		if tdErr != nil {
			return tdErr
		}
		if err := target.syncTail(ctx, stateDir, record, binding, rewind, rawHistory); err != nil {
			return fmt.Errorf("copy for team %s: %w", target.project, err)
		}
	}
	if crewOfflineRewindPending(record) {
		clearCrewOfflineRewind(record)
	}
	return nil
}

// writeLegacyFile brings this copy up to an existing legacy messages.jsonl before migration,
// checking before every commit that it may still be kept.
func (c crewOfflineServerCopy) writeLegacyFile(ctx context.Context, f *os.File, b crewOfflineBinding, reset bool) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	dir, err := crewOfflineWritableDirectory(c.project, c.agent)
	if err != nil {
		return err
	}
	teamDir, err := crewTeamDir(c.project)
	if err != nil {
		return err
	}
	mu := crewTeamRecordMutex(teamDir)
	current := func() error {
		t, err := readCrewTeam(c.project)
		if err == nil {
			err = c.allowed(t)
		}
		return err
	}
	if reset {
		mu.Lock()
		e := current()
		if e == nil {
			e = resetCrewOfflineCopy(c.project, c.agent, dir, b)
		}
		mu.Unlock()
		if e != nil {
			return e
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		mu.Lock()
		if e := current(); e != nil {
			mu.Unlock()
			return e
		}
		h, e := readCrewOfflineHistory(dir, b)
		if e != nil {
			mu.Unlock()
			return e
		}
		if h.Offset > st.Size() {
			mu.Unlock()
			return fmt.Errorf("source journal shrank")
		}
		got, e := crewOfflineFileTailHash(f, h.Offset)
		if e != nil || got != h.TailHash {
			mu.Unlock()
			return fmt.Errorf("source journal prefix changed")
		}
		if h.Offset == st.Size() {
			mu.Unlock()
			break
		}
		data := make([]byte, min(int64(crewOfflineDeltaLimit), st.Size()-h.Offset))
		_, e = f.ReadAt(data, h.Offset)
		if e != nil {
			mu.Unlock()
			return e
		}
		end := bytes.LastIndexByte(data, '\n') + 1
		if end == 0 {
			mu.Unlock()
			return fmt.Errorf("one source message exceeds delta capacity")
		}
		data = data[:end]
		version, e := chunkReader(bytes.NewReader(data), int64(len(data)), false, func(id string, data []byte) error { return putChunk(filepath.Join(dir, "chunks"), id, data) })
		if e == nil {
			_, e = commitCrewOfflineDelta(c.project, c.agent, dir, h, crewOfflineDelta{crewOfflineBinding: b, BaseRevision: h.Revision, Offset: h.Offset, PreviousTailHash: h.TailHash, Delta: version, SourceSize: st.Size()})
		}
		mu.Unlock()
		if e != nil {
			return e
		}
	}
	return nil
}

// syncTail brings this server-hosted copy up to date using the shared 4 KB tail + pending-batch engine (#7895).
func (c crewOfflineServerCopy) syncTail(ctx context.Context, stateDir string, record ProductConversationRecord, b crewOfflineBinding, reset bool, rawHistory []json.RawMessage) error {
	copyDir, err := crewOfflineWritableDirectory(c.project, c.agent)
	if err != nil {
		return err
	}
	teamDir, err := crewTeamDir(c.project)
	if err != nil {
		return err
	}
	mu := crewTeamRecordMutex(teamDir)
	current := func() error {
		t, err := readCrewTeam(c.project)
		if err == nil {
			err = c.allowed(t)
		}
		return err
	}
	resetLocked := func(reason string) (crewOfflineCursor, error) {
		mu.Lock()
		defer mu.Unlock()
		if e := current(); e != nil {
			return crewOfflineCursor{}, e
		}
		if e := resetCrewOfflineCopyWithReason(c.project, c.agent, copyDir, b, reason); e != nil {
			return crewOfflineCursor{}, e
		}
		h, e := readCrewOfflineHistory(copyDir, b)
		if e != nil {
			return crewOfflineCursor{}, e
		}
		return h.crewOfflineCursor, nil
	}
	var cursor crewOfflineCursor
	if reset {
		cursor, err = resetLocked("rewind")
		if err != nil {
			return err
		}
	} else {
		mu.Lock()
		err = current()
		var h crewOfflineHistory
		if err == nil {
			h, err = readCrewOfflineHistory(copyDir, b)
		}
		mu.Unlock()
		if err != nil {
			return err
		}
		cursor = h.crewOfflineCursor
	}
	_, _, err = syncCrewOfflineTailTarget(ctx, cursor, crewOfflineTailTarget{
		project:         c.project,
		agent:           c.agent,
		session:         record.SessionID,
		conversationKey: record.ConversationKey,
		stateDir:        stateDir,
		justReset:       reset,
		loadRawHistory: func() ([]json.RawMessage, error) {
			return rawHistory, nil
		},
		commitBatch: func(ctx context.Context, cur crewOfflineCursor, sourceSize int64, data []byte) (crewOfflineCursor, error) {
			if err := ctx.Err(); err != nil {
				return cur, err
			}
			mu.Lock()
			defer mu.Unlock()
			if e := current(); e != nil {
				return cur, e
			}
			h, e := readCrewOfflineHistory(copyDir, b)
			if e != nil {
				return cur, e
			}
			version, e := chunkReader(bytes.NewReader(data), int64(len(data)), false, func(id string, chunk []byte) error {
				return putChunk(filepath.Join(copyDir, "chunks"), id, chunk)
			})
			if e != nil {
				return cur, e
			}
			return commitCrewOfflineDelta(c.project, c.agent, copyDir, h, crewOfflineDelta{
				crewOfflineBinding: b,
				BaseRevision:       cur.Revision,
				Offset:             cur.Offset,
				PreviousTailHash:   cur.TailHash,
				Delta:              version,
				SourceSize:         sourceSize,
			})
		},
		resetServer: func(ctx context.Context, reason string) (crewOfflineCursor, error) {
			if err := ctx.Err(); err != nil {
				return crewOfflineCursor{}, err
			}
			return resetLocked(reason)
		},
	})
	return err
}
