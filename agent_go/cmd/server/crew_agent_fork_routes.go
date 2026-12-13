package server

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

// All accept surfaces read this one list. Native bytes are available only via
// an authenticated pair for the named recipient's copy of this same Crew.
func (api *StreamingAPI) handleCrewAgentFork(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project, id, op := mux.Vars(r)["project"], mux.Vars(r)["fork"], mux.Vars(r)["op"]
	fail := func(status int, reason string) {
		log.Printf("[AGENT_FORK] project=%q fork=%q operation=%q event=refused status=%d reason=%q", project, id, op, status, reason)
		externalError(w, status, "agent_fork_unavailable", reason)
	}
	if !crewTeamClaims(claims, project, r.Method != http.MethodGet) {
		fail(403, "Sign in to use agent forks.")
		return
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		fail(400, "Choose a valid project.")
		return
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	locked := true
	unlock := func() {
		if locked {
			locked = false
			mu.Unlock()
		}
	}
	lock := func() {
		if !locked {
			mu.Lock()
			locked = true
		}
	}
	defer unlock()
	team, err := readCrewTeam(project)
	if err != nil || !team.On || !team.member(claims.UserID) || ownerOfCrewProjectID(project) != team.OwnerID || !crewTeamAccountActive(team.OwnerID) {
		fail(403, "This project's Team is not available to you.")
		return
	}
	now := time.Now().UTC()
	if id == "" && r.Method == http.MethodGet {
		offers, err := listCrewAgentForks(project, claims.UserID, now)
		if err != nil {
			fail(409, "Could not read pending forks.")
			return
		}
		for i := range offers {
			offers[i] = publicCrewAgentFork(offers[i])
		}
		externalJSON(w, map[string]any{"forks": offers})
		return
	}
	macSource := crewAgentForkRunsOnMac(team, claims.UserID)
	if id == "" {
		var in struct {
			AgentID        string `json:"agent_id"`
			Recipient      string `json:"recipient_id"`
			Operation      string `json:"operation"`
			PairWithSender bool   `json:"pair_with_sender"`
			NoteOnly       bool   `json:"note_only"`
			Note           string `json:"note"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in) != nil {
			fail(400, "Choose an agent and teammate.")
			return
		}
		if in.Operation == "self" {
			if !crewTeamMacPairAdmitted(project, claims.UserID, r.URL.Query().Get("pair")) {
				fail(403, "Use your own paired computer for this project.")
				return
			}
			offer, err := api.selfForkCrewAgent(team, claims.UserID, in.AgentID, now)
			if err != nil {
				var refusal crewAgentCopyRefusal
				if errors.As(err, &refusal) {
					fail(403, refusal.Error())
				} else {
					log.Printf("[AGENT_FORK] project=%s actor=%s event=self_fork_failed reason=source_unavailable", project, claims.UserID)
					fail(409, "Could not read this agent's saved copy. Try again after syncing finishes.")
				}
				return
			}
			externalJSON(w, publicCrewAgentFork(offer))
			return
		}
		if in.NoteOnly {
			if macSource && !crewTeamMacPairAdmitted(project, claims.UserID, r.URL.Query().Get("pair")) {
				fail(403, "Use your own paired computer for this project.")
				return
			}
			trimmedNote := trimCrewForkNote(in.Note)
			if trimmedNote == "" {
				fail(400, "Write a short note when skipping chat history.")
				return
			}
			offer, err := newCrewAgentFork(team, claims.UserID, in.Recipient, in.AgentID, now)
			if err != nil {
				fail(403, err.Error())
				return
			}
			offer.PairWithSender = in.PairWithSender
			offer.NoteOnly = true
			offer.Note = trimmedNote
			if err = saveCrewAgentFork(offer); err != nil {
				fail(409, "Could not save this fork.")
				return
			}
			payload := crewAgentForkPayload{Conversation: &crewHandoffConversation{ConversationID: "conversation-note-only-" + offer.ID}}
			if err = stageCrewAgentFork(team, offer, claims.UserID, payload, now); err != nil {
				_ = removeCrewAgentFork(offer)
				fail(409, "Could not prepare this fork.")
				return
			}
			offer.Ready = true
			publishCrewPanelChanged(project)
			go pushCrewTeamRecordChangedForce(team)
			log.Printf("[AGENT_FORK] project=%s fork=%s source=%s copy=%s recipient=%s pair_with_sender=%t note_only=true event=ready", project, offer.ID, offer.Agent.ID, offer.CopyAgentID, offer.Recipient, offer.PairWithSender)
			externalJSON(w, publicCrewAgentFork(offer))
			return
		}
		if macSource && in.Operation != "upload" {
			if !crewTeamMacPairAdmitted(project, claims.UserID, r.URL.Query().Get("pair")) {
				fail(403, "Use your own paired computer for this project.")
				return
			}
			// A Mac agent's copy comes from the chat the server already keeps for it once it is shared (#3218).
			offer, err := api.sendCrewAgentFromSyncedCopy(team, claims.UserID, in.Recipient, in.AgentID, in.PairWithSender, in.Note, now)
			if err != nil {
				var refusal crewAgentCopyRefusal
				if errors.As(err, &refusal) {
					fail(403, refusal.Error())
				} else {
					log.Printf("[AGENT_FORK] project=%s actor=%s event=send_failed reason=source_unavailable", project, claims.UserID)
					fail(409, "Could not read this agent's saved copy. Try again in a minute.")
				}
				return
			}
			publishCrewPanelChanged(project)
			go pushCrewTeamRecordChangedForce(team)
			externalJSON(w, publicCrewAgentFork(offer))
			return
		}
		if macSource && !crewTeamMacPairAdmitted(project, claims.UserID, r.URL.Query().Get("pair")) {
			fail(403, "Use your own paired computer for this project.")
			return
		}
		offer, err := newCrewAgentFork(team, claims.UserID, in.Recipient, in.AgentID, now)
		if err != nil {
			fail(403, err.Error())
			return
		}
		offer.PairWithSender = in.PairWithSender
		offer.Note = trimCrewForkNote(in.Note)
		if err = saveCrewAgentFork(offer); err != nil {
			fail(409, "Could not save this fork.")
			return
		}
		log.Printf("[AGENT_FORK] project=%s fork=%s source=%s copy=%s recipient=%s pair_with_sender=%t event=created", project, offer.ID, offer.Agent.ID, offer.CopyAgentID, offer.Recipient, offer.PairWithSender)
		if !macSource {
			// Native export may be slow. Do not hold the membership lock during
			// capture; recheck current admission when committing the snapshot.
			unlock()
			payload, captureErr := api.captureCrewAgentFork(r.Context(), claims, offer)
			lock()
			// Cancellation during export must not resurrect the pending record.
			pending, pendingErr := readCrewAgentFork(project, offer.ID)
			if captureErr == nil {
				captureErr = pendingErr
			}
			if captureErr == nil && (pending.Ready || pending.CopyAgentID != offer.CopyAgentID) {
				captureErr = fmt.Errorf("this fork changed during capture")
			}
			current, readErr := readCrewTeam(project)
			if captureErr == nil {
				captureErr = readErr
			}
			if captureErr == nil {
				captureErr = stageCrewAgentFork(current, offer, claims.UserID, payload, time.Now().UTC())
			}
			if captureErr != nil {
				_ = removeCrewAgentFork(offer)
				log.Printf("[AGENT_FORK] project=%s fork=%s event=capture_failed reason=source_unavailable", project, offer.ID)
				fail(409, "Could not copy this agent's saved conversation. Open it where it runs and try again.")
				return
			}
			offer.Ready = true
			publishCrewPanelChanged(project)
			log.Printf("[AGENT_FORK] project=%s fork=%s event=ready", project, offer.ID)
		}
		externalJSON(w, publicCrewAgentFork(offer))
		return
	}
	offer, err := readCrewAgentFork(project, id)
	if err != nil {
		fail(404, "This fork is not available.")
		return
	}
	if !now.Before(offer.Expires) {
		_ = removeCrewAgentFork(offer)
		fail(410, "This fork expired. Ask its maker to send it again.")
		return
	}
	download := op == "download" || op == "chunks" && r.Method == http.MethodPost
	if err = offer.admit(team, claims.UserID, download, now); err != nil {
		fail(403, err.Error())
		return
	}
	if op == "accept" {
		place := "server"
		if macSource {
			place = "mac"
		}
		copy, err := prepareCrewAgentForkCopy(team, offer, claims.UserID, place, now)
		if err != nil {
			log.Printf("[AGENT_FORK] project=%s fork=%s actor=%s event=prepare_failed reason=%q", project, id, claims.UserID, crewAgentForkFailureReason(err))
			fail(409, "Could not prepare your own private copy of this agent.")
			return
		}
		log.Printf("[AGENT_FORK] project=%s fork=%s copy=%s actor=%s event=accept_started", project, id, copy.ID, claims.UserID)
		if !macSource {
			unlock()
			destination, importErr := api.acceptCrewAgentForkOnServer(r, offer)
			lock()
			current, readErr := readCrewTeam(project)
			if importErr == nil {
				importErr = readErr
			}
			if importErr == nil {
				importErr = completeCrewAgentFork(current, offer, claims.UserID, time.Now().UTC())
			}
			if importErr != nil {
				log.Printf("[AGENT_FORK] project=%s fork=%s actor=%s event=accept_failed reason=%q", project, id, claims.UserID, crewAgentForkFailureReason(importErr))
				var refusal crewAgentForkRefusal
				if errors.As(importErr, &refusal) {
					fail(409, string(refusal))
					return
				}
				fail(409, "Could not finish your private copy. Try accepting again.")
				return
			}
			if refreshed, rerr := readCrewTeam(project); rerr == nil {
				current = refreshed
			}
			api.noteForkCopyAnswered(r.Context(), offer, "accepted")
			publishCrewPanelChanged(project)
			go pushCrewTeamRecordChangedForce(current)
			externalJSON(w, map[string]any{"accepted": true, "copy": copy, "conversation_key": destination.ConversationKey, "session_id": destination.SessionID, "paired": offer.PairWithSender})
			return
		}
		externalJSON(w, map[string]any{"copy": copy, "fork_id": id})
		return
	}
	if op == "complete" {
		if err = completeCrewAgentFork(team, offer, claims.UserID, now); err != nil {
			log.Printf("[AGENT_FORK] project=%s fork=%s actor=%s event=refused reason=copy_not_imported", project, id, claims.UserID)
			fail(409, "Finish importing your own private copy before accepting this fork.")
			return
		}
		if refreshed, rerr := readCrewTeam(project); rerr == nil {
			team = refreshed
		}
		api.noteForkCopyAnswered(r.Context(), offer, "accepted")
		publishCrewPanelChanged(project)
		go pushCrewTeamRecordChangedForce(team)
		externalJSON(w, map[string]bool{"accepted": true, "paired": offer.PairWithSender})
		return
	}
	if op == "cancel" {
		if err = cancelCrewAgentFork(team, offer, claims.UserID, now); err != nil {
			fail(409, "Could not remove this fork.")
			return
		}
		if claims.UserID == offer.Recipient {
			api.noteForkCopyAnswered(r.Context(), offer, "declined")
		}
		publishCrewPanelChanged(project)
		go pushCrewTeamRecordChangedForce(team)
		externalJSON(w, map[string]bool{"removed": true})
		return
	}
	if op == "chunks" && r.Method == http.MethodPut {
		if claims.UserID != offer.Sender || offer.Ready || (macSource && !crewTeamMacPairAdmitted(project, claims.UserID, r.URL.Query().Get("pair"))) {
			fail(403, "Only the maker can upload this copy.")
			return
		}
		store, err := crewAgentForkChunkStore(offer)
		if err != nil {
			fail(409, "Could not prepare storage for this copy.")
			return
		}
		unlock()
		stored, _, recErr := receiveChunks(r.Body, store)
		lock()
		if recErr != nil {
			log.Printf("[AGENT_FORK] project=%s fork=%s event=chunk_upload_failed reason=%q", project, id, crewAgentForkFailureReason(recErr))
			fail(409, "Could not upload this copy's files.")
			return
		}
		externalJSON(w, map[string]int{"stored": stored})
		return
	}
	if op == "commit" && r.Method == http.MethodPost {
		if claims.UserID != offer.Sender || offer.Ready || (macSource && !crewTeamMacPairAdmitted(project, claims.UserID, r.URL.Query().Get("pair"))) {
			fail(403, "Only the maker can finish uploading this copy.")
			return
		}
		unlock()
		var payload crewAgentForkPayload
		decodeErr := json.NewDecoder(io.LimitReader(r.Body, 128<<20)).Decode(&payload)
		lock()
		if decodeErr != nil {
			fail(400, "This copy's payload is unreadable.")
			return
		}
		pending, err := readCrewAgentFork(project, offer.ID)
		if err != nil || pending.Ready || pending.CopyAgentID != offer.CopyAgentID {
			fail(409, "This fork changed during upload. Try sending again.")
			return
		}
		current, err := readCrewTeam(project)
		if err != nil {
			fail(409, "Could not read this project's Team.")
			return
		}
		if err = stageCrewAgentFork(current, pending, claims.UserID, payload, time.Now().UTC()); err != nil {
			log.Printf("[AGENT_FORK] project=%s fork=%s event=commit_failed reason=%q", project, id, crewAgentForkFailureReason(err))
			fail(409, "Could not finish staging this copy.")
			return
		}
		pending.Ready = true
		publishCrewPanelChanged(project)
		log.Printf("[AGENT_FORK] project=%s fork=%s source=%s event=ready mode=direct_upload", project, pending.ID, pending.Agent.ID)
		externalJSON(w, publicCrewAgentFork(pending))
		return
	}
	if download {
		if op == "download" {
			f, err := openCrewAgentForkDownload(team, offer, claims.UserID, now)
			if err != nil {
				fail(409, "Could not read this fork's conversation.")
				return
			}
			defer f.Close()
			// Release the Team record mutex before streaming potentially tens of MB so concurrent
			// GET /agent-forks and Team reads never block on slow clients (#6009).
			unlock()
			log.Printf("[AGENT_FORK] project=%s fork=%s actor=%s event=downloaded", project, id, claims.UserID)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Vary", "Accept-Encoding")
			var dst io.Writer = w
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				if gz, gerr := gzip.NewWriterLevel(w, gzip.BestSpeed); gerr == nil {
					w.Header().Set("Content-Encoding", "gzip")
					defer gz.Close()
					dst = gz
				}
			}
			_, _ = io.Copy(dst, f)
			return
		}
		nativeFiles, err := readCrewAgentForkNativeFiles(team, offer, claims.UserID, now)
		if err != nil {
			fail(409, "Could not read this fork's conversation.")
			return
		}
		store, err := crewAgentForkChunkStore(offer)
		if err != nil {
			fail(409, "Could not read this fork's files.")
			return
		}
		unlock()
		serveChunks(w, r, store, func() (map[string]bool, error) {
			allowed := map[string]bool{}
			for _, file := range nativeFiles {
				for _, chunk := range file.Chunks {
					allowed[chunk.ID] = true
				}
			}
			return allowed, nil
		})
		return
	}
	fail(400, "Choose download, accept, complete or cancel.")
}
