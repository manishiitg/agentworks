package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	var saved struct {
		UserID  string                    `json:"user_id"`
		Session string                    `json:"session_id"`
		History []llmtypes.MessageContent `json:"conversation_history"`
	}
	if json.Unmarshal(raw, &saved) != nil || saved.UserID != user || saved.Session != session {
		return fmt.Errorf("source history owner changed")
	}
	stage = "journal"
	path, err := crewOfflineAppJournal(roots, record, saved.History)
	if err != nil {
		return err
	}
	f, base, size, err := openCrewOfflineJournal(path)
	if err != nil {
		return err
	}
	defer f.Close()
	rewind := crewOfflineRewindPending(record)
	for _, target := range copies {
		stage = "delta_commit"
		if err := target.write(ctx, f, base, size, crewOfflineBinding{Provider: "agentworks", Session: record.SessionID, Attachment: record.ConversationID}, rewind); err != nil {
			var behind crewOfflineBehindError
			if errors.As(err, &behind) {
				// A copy needs bytes the server no longer keeps (#7895): every copy resets on the next turn.
				log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=copy_behind reason=%s base=%d journal_end=%d", target.project, target.agent, session, behind.reason, base, size)
				if e := markCrewOfflineReset(record, behind.reason); e != nil {
					return e
				}
			}
			return fmt.Errorf("copy for team %s: %w", target.project, err)
		}
	}
	if rewind {
		clearCrewOfflineRewind(record)
	}
	f.Close()
	// Every copy now has the whole journal: keep only the tail (#7895).
	if e := trimCrewOfflineJournal(path, size, record.ConversationKey, "confirmed"); e != nil {
		log.Printf("[AGENT_OFFLINE_COPY] project=%s session=%s event=journal_trim_failed reason=%s", project, session, crewOfflineErrorReason(e))
	}
	return nil
}

// write brings this copy up to the journal, checking before every commit that it may still be kept.
func (c crewOfflineServerCopy) write(ctx context.Context, f *os.File, base, size int64, b crewOfflineBinding, reset bool) error {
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
		behind := ""
		switch got, e := crewOfflineTailHashAt(f, base, h.Offset); {
		case h.Offset > size:
			behind = "server_ahead_of_journal"
		case errors.Is(e, errCrewOfflineCopyBehind):
			behind = "server_behind_local_tail"
		case e != nil:
			mu.Unlock()
			return e
		case got != h.TailHash:
			behind = "tail_mismatch"
		}
		if behind != "" {
			mu.Unlock()
			return crewOfflineBehindError{behind}
		}
		if h.Offset == size {
			mu.Unlock()
			break
		}
		data := make([]byte, min(int64(crewOfflineDeltaLimit), size-h.Offset))
		_, e = f.ReadAt(data, h.Offset-base)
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
			_, e = commitCrewOfflineDelta(c.project, c.agent, dir, h, crewOfflineDelta{crewOfflineBinding: b, BaseRevision: h.Revision, Offset: h.Offset, PreviousTailHash: h.TailHash, Delta: version, SourceSize: size})
		}
		mu.Unlock()
		if e != nil {
			return e
		}
	}
	return nil
}
