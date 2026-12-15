package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/gorilla/mux"
)

// crewForkTransferTimeout disables http.Client.Timeout on Mac fork transfers so multi-GB downloads aren't cut off
// mid-body; dial/TLS timeouts stay on the transport and the fork job's context bounds the whole transfer (#4884).
const crewForkTransferTimeout = time.Duration(0)

// The local app owns file capture/import. The saved pair's server alone owns
// the pending offer, recipient and Team admission. No native bytes enter a
// shared project folder or a browser response.
func (api *StreamingAPI) handleCrewAgentForkLocal(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("self") == "1" {
		api.handleCrewAgentSelfForkLocal(w, r)
		return
	}
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !IsLocalMode() || !crewTeamClaims(claims, project, true) || ownerOfCrewProjectID(project) != claims.UserID {
		externalError(w, 403, "agent_fork_unavailable", "Use your own project on this computer.")
		return
	}
	localClaims, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
	if err != nil || localClaims.UserID != claims.UserID {
		externalError(w, 409, "agent_fork_unavailable", "Connect this project to its Team first.")
		return
	}
	var in struct {
		Operation      string `json:"operation"`
		Agent          string `json:"agent_id"`
		Tab            string `json:"tab"` // the forked chat's Team tab, so only that chat is brought up to date first
		Recipient      string `json:"recipient_id"`
		Fork           string `json:"fork_id"`
		Name           string `json:"name"`
		PairWithSender bool   `json:"pair_with_sender"`
		NoteOnly       bool   `json:"note_only"`
		Note           string `json:"note"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in) != nil {
		externalError(w, 400, "agent_fork_unavailable", "Choose a teammate or pending copy.")
		return
	}
	base := "/api/crew-teams/" + url.PathEscape(binding.PeerProjectID) + "/agent-forks"
	query := "?pair=" + url.QueryEscape(binding.PairID)
	var result any
	stale := false
	switch in.Operation {
	case "send":
		// A linked SSH tab lives on its machine, not in the Mac registry.
		// Never sync the rest of the project or use a stale Team copy for it.
		machine := !in.NoteOnly && crewMachineTab(in.Tab)
		if !in.NoteOnly && !machine {
			// The copy comes from the chat the server keeps for this shared agent (#3218). Bring it up to date first,
			// so sharing and sending straight away still copies the whole chat.
			// Only the forked chat (#8147): another chat that can't be sent must not delay or fail this fork.
			syncCtx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
			found, syncErr := api.syncCrewOfflineAppChatNow(syncCtx, claims.UserID, project, in.Tab)
			scope := "chat"
			if !found && syncErr == nil {
				scope = "project"
				syncErr = api.syncCrewOfflineAppProjectNow(syncCtx, claims.UserID, project)
			}
			cancel()
			log.Printf("[AGENT_FORK] project=%s event=send_sync agent=%s tab=%s scope=%s failed=%t", project, in.Agent, in.Tab, scope, syncErr != nil)
			stale = crewForkSyncStale(project, in.Agent, syncErr)
		}
		var offer crewAgentFork
		if !machine {
			err = crewTeamRemoteJSON(context.WithValue(r.Context(), crewTeamTimeoutKey{}, crewForkTransferTimeout), claims.UserID, connection, http.MethodPost, base+query, map[string]any{"agent_id": in.Agent, "recipient_id": in.Recipient, "pair_with_sender": in.PairWithSender, "note_only": in.NoteOnly, "note": in.Note}, &offer)
		}
		// Owner decision (6 Dec, #5914): sending a copy works on Private / Only me chats too,
		// uploading a one-off snapshot directly from the Mac without changing Share settings.
		var remote *crewRemoteHTTPError
		if machine || (!in.NoteOnly && errors.As(err, &remote) && (remote.Status == http.StatusForbidden || remote.Status == http.StatusConflict)) {
			offer, err = api.sendCrewAgentForkDirectFromMac(r.Context(), claims, project, connection, binding.PeerProjectID, base, query, in.Agent, in.Tab, in.Recipient, in.PairWithSender, in.Note)
		}
		if err == nil && (offer.Project != binding.PeerProjectID || offer.Sender != connection.User.ID || !offer.Ready) {
			err = fmt.Errorf("the copy on the server changed; send it again")
		}
		if err == nil {
			invalidateDesktopProxyCacheScoped(claims.UserID, connection.ID, true, base)
		}
		sent := map[string]any{"ready": err == nil}
		if stale {
			// The sender sees it on "Fork sent" instead of an old copy going out silently (#8147).
			sent["note"] = "The latest messages may not be in their copy yet; this chat couldn't be brought up to date first. Fork it again in a minute to send them."
		}
		result = sent
	case "accept":
		if r.URL.Query().Get("async") == "1" {
			job := &crewSelfForkJob{Project: project, Fork: in.Fork, Name: in.Name, Stage: "download", Line: "Downloading the conversation to your Mac…", Percent: 20}
			startCrewForkJob(w, r, claims, job, func(detached *http.Request) (map[string]any, error) {
				out, err := api.acceptCrewAgentForkOnMac(detached, project, connection, binding.PeerProjectID, in.Fork, base, query, job)
				if err != nil {
					log.Printf("[AGENT_FORK] project=%s event=local_failed operation=accept fork=%s reason=%q", project, in.Fork, err)
					return nil, &crewSelfForkFailure{status: 409, line: "The copy wasn't added to your Mac: " + crewForkFailureLine(err), cause: err}
				}
				receipt, _ := out.(map[string]any)
				return receipt, nil
			})
			return
		}
		result, err = api.acceptCrewAgentForkOnMac(r, project, connection, binding.PeerProjectID, in.Fork, base, query, nil)
	default:
		externalError(w, 400, "agent_fork_unavailable", "Choose send or accept.")
		return
	}
	if err != nil {
		// The real cause, so a failed send or accept on a Mac can be traced from its log.
		log.Printf("[AGENT_FORK] project=%s event=local_failed operation=%s agent=%s fork=%s reason=%q", project, in.Operation, in.Agent, in.Fork, err)
		externalError(w, 409, "agent_fork_unavailable", crewForkFailureLine(err))
		return
	}
	externalJSON(w, result)
}

// crewForkFailureLine is the plain reason a send or accept failed: the server's own words, else the local cause.
func crewForkFailureLine(err error) string {
	var remote *crewRemoteHTTPError
	if errors.As(err, &remote) && remote.Message != "" {
		return laptopActionErrorText(remote.Message)
	}
	if err != nil && err.Error() != "" {
		return laptopActionErrorText(err.Error())
	}
	return "Could not copy this conversation through your project's Team. Check the connection and try again."
}

func (api *StreamingAPI) acceptCrewAgentForkOnMac(r *http.Request, project string, connection desktopConnection, remoteProject, id, base, query string, job *crewSelfForkJob) (any, error) {
	claims := GetUserFromContext(r.Context())
	transferCtx := context.WithValue(r.Context(), crewTeamTimeoutKey{}, crewForkTransferTimeout)
	// Fetch the exact pending record rather than accepting a browser's descriptor.
	var pending struct {
		Forks []crewAgentFork `json:"forks"`
	}
	if err := crewTeamRemoteJSON(transferCtx, claims.UserID, connection, http.MethodGet, base, nil, &pending); err != nil {
		return nil, err
	}
	var offer crewAgentFork
	for _, candidate := range pending.Forks {
		if candidate.ID == id {
			offer = candidate
			break
		}
	}
	if offer.ID == "" || offer.Project != remoteProject || offer.Recipient != connection.User.ID {
		return nil, fmt.Errorf("this copy is not addressed to you")
	}
	route := base + "/" + url.PathEscape(offer.ID)
	var prepared struct {
		Copy crewTeamRegisteredAgent `json:"copy"`
	}
	if err := crewTeamRemoteJSON(transferCtx, claims.UserID, connection, http.MethodPost, route+"/accept"+query, nil, &prepared); err != nil {
		return nil, err
	}
	if prepared.Copy.ID != offer.CopyAgentID || prepared.Copy.OwnerID != connection.User.ID || !prepared.Copy.private() {
		return nil, fmt.Errorf("the private copy identity changed")
	}
	var payload crewAgentForkPayload
	if err := crewTeamRemoteJSON(transferCtx, claims.UserID, connection, http.MethodPost, route+"/download"+query, nil, &payload); err != nil {
		return nil, err
	}
	if err := validateCrewAgentForkPayload(payload); err != nil {
		return nil, err
	}
	local := offer
	local.Project, local.Recipient = project, claims.UserID
	dir, err := crewAgentForkDirectory(project, offer.ID)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if payload.Conversation.Native != nil {
		chunks := map[string]transferChunk{}
		for _, file := range payload.NativeFiles {
			for _, chunk := range file.Chunks {
				chunks[chunk.ID] = chunk
			}
		}
		needed := []transferChunk{}
		var totalBytes int64
		for _, chunk := range chunks {
			needed = append(needed, chunk)
			totalBytes += chunk.Len
		}
		var progress func(int64)
		if job != nil && totalBytes > 0 {
			progress = func(received int64) {
				pct := 40 + int(received*40/totalBytes)
				if pct > 80 {
					pct = 80
				}
				job.set("download", fmt.Sprintf("Downloading the conversation (%s / %s)…", crewCopySize(received), crewCopySize(totalBytes)), pct)
			}
		}
		if _, err = fetchChunks(transferCtx, claims.UserID, connection, route, query, dir, needed, progress); err != nil {
			return nil, err
		}
		if err = crewNativeAssembleInto(filepath.Join(dir, "native"), payload.NativeFiles, func(chunk transferChunk) ([]byte, error) { return os.ReadFile(filepath.Join(dir, chunk.ID)) }); err != nil {
			return nil, err
		}
	}
	if job != nil {
		job.set("import", "Adding the copy to your project…", 80)
	}
	request := r.Clone(r.Context())
	request.Header = r.Header.Clone()
	request.Header.Del("X-Session-ID")
	request.Header.Del("X-Conversation-Continuation")
	destination, err := api.resolveCrewAgentForkDestination(request, crewAgentForkChatKey(local), offer.Agent.Name+" (fork)")
	if err != nil {
		return nil, err
	}
	if destination.ResourceID != project {
		return nil, fmt.Errorf("keep this copy in the same project")
	}
	roots, found, err := crewStorageRoots(destination.WorkspacePath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("your project storage is unavailable")
	}
	if err = api.saveCrewAgentForkCopy(request, local, payload, destination, roots); err != nil {
		return nil, err
	}
	if err = crewTeamRemoteJSON(transferCtx, claims.UserID, connection, http.MethodPost, route+"/complete"+query, nil, nil); err != nil {
		return nil, err
	}
	// Hard-evict cached GET /agent-forks on this Mac so PendingAgentForks drops the completed copy immediately (#5974).
	invalidateDesktopProxyCacheScoped(claims.UserID, connection.ID, true, base)
	log.Printf("[AGENT_FORK] project=%s fork=%s copy=%s session=%s event=local_accepted", project, offer.ID, offer.CopyAgentID, destination.SessionID)
	return map[string]any{"accepted": true, "conversation_key": destination.ConversationKey, "session_id": destination.SessionID}, nil
}

// sendCrewAgentForkDirectFromMac uploads a one-off copy directly from this Mac so the maker can
// send Private / Only me chats without turning on Team sharing (#5914).
func (api *StreamingAPI) sendCrewAgentForkDirectFromMac(ctx context.Context, claims *UserClaims, localProject string, connection desktopConnection, remoteProject, base, query, agentID, requestedTab, recipientID string, pairWithSender bool, note string) (crewAgentFork, error) {
	transferCtx := context.WithValue(ctx, crewTeamTimeoutKey{}, crewForkTransferTimeout)
	var offer crewAgentFork
	if err := crewTeamRemoteJSON(transferCtx, claims.UserID, connection, http.MethodPost, base+query, map[string]any{"operation": "upload", "agent_id": agentID, "recipient_id": recipientID, "pair_with_sender": pairWithSender, "note": note}, &offer); err != nil {
		return crewAgentFork{}, err
	}
	if offer.ID == "" || offer.Project != remoteProject || offer.Sender != connection.User.ID {
		return crewAgentFork{}, fmt.Errorf("could not start uploading this copy")
	}
	route := base + "/" + url.PathEscape(offer.ID)
	cancelOffer := func() {
		_ = crewTeamRemoteJSON(transferCtx, claims.UserID, connection, http.MethodPost, route+"/cancel"+query, nil, nil)
	}
	localOffer := offer
	localOffer.Project, localOffer.Sender = localProject, claims.UserID
	if localDir, err := crewAgentForkDirectory(localProject, offer.ID); err == nil {
		defer os.RemoveAll(localDir)
	}
	var payload crewAgentForkPayload
	var err error
	if crewMachineTab(offer.Agent.Tab) || crewMachineTab(requestedTab) {
		if offer.Agent.ID != agentID || offer.Agent.Tab != requestedTab || offer.Agent.OwnerID != offer.Sender {
			cancelOffer()
			return crewAgentFork{}, fmt.Errorf("this machine agent changed; reopen the chat before sending")
		}
		payload, err = api.captureMachineFork(transferCtx, claims.UserID, localProject, offer.Agent.Tab)
	} else {
		localKey := localProject + codeChatSideMarker + offer.Agent.Tab
		if offer.Agent.Tab == "" || offer.Agent.Tab == macDefaultTab {
			localKey = localProject
		}
		payload, err = api.captureCrewAgentForkAtKey(transferCtx, claims, localOffer, localProject, localKey)
		if err != nil && (offer.Agent.Tab == "" || offer.Agent.Tab == macDefaultTab) {
			payload, err = api.captureCrewAgentForkAtKey(transferCtx, claims, localOffer, localProject, crewOwnerDefaultAgentKey(localProject))
		}
	}
	if err != nil {
		cancelOffer()
		return crewAgentFork{}, err
	}
	if len(payload.NativeFiles) > 0 {
		store, err := crewAgentForkChunkStore(localOffer)
		if err != nil {
			cancelOffer()
			return crewAgentFork{}, err
		}
		seen := map[string]bool{}
		chunks := []transferChunk{}
		for _, file := range payload.NativeFiles {
			for _, chunk := range file.Chunks {
				if !seen[chunk.ID] {
					seen[chunk.ID] = true
					chunks = append(chunks, chunk)
				}
			}
		}
		for i := 0; i < len(chunks); {
			var frames bytes.Buffer
			for ; i < len(chunks) && (frames.Len() == 0 || int64(frames.Len())+chunkMaxBytes <= chunkBatchBytes); i++ {
				data, rerr := readChunk(store, chunks[i])
				if rerr == nil {
					rerr = writeChunkFrame(&frames, chunks[i].ID, data)
				}
				if rerr != nil {
					cancelOffer()
					return crewAgentFork{}, rerr
				}
			}
			resp, uerr := crewTeamRemoteDo(transferCtx, claims.UserID, connection, http.MethodPut, route+"/chunks"+query, "application/octet-stream", &frames)
			if uerr != nil {
				cancelOffer()
				return crewAgentFork{}, uerr
			}
			resp.Body.Close()
		}
	}
	var ready crewAgentFork
	if err := crewTeamRemoteJSON(transferCtx, claims.UserID, connection, http.MethodPost, route+"/commit"+query, payload, &ready); err != nil {
		cancelOffer()
		return crewAgentFork{}, err
	}
	log.Printf("[AGENT_FORK] project=%s fork=%s agent=%s event=local_direct_sent native=%t", localProject, ready.ID, agentID, payload.Conversation.Native != nil)
	return ready, nil
}

// crewForkSyncStale logs each chat whose copy could not be brought up to date before a fork, and says whether the
// forked chat may be among them: its own agent's copy failed, or a chat failed before the server named its agent.
// Other chats' failures don't affect this fork's copy (#8147).
func crewForkSyncStale(project, agent string, err error) bool {
	if err == nil {
		return false
	}
	var failures []error
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		failures = joined.Unwrap()
	} else {
		failures = []error{err}
	}
	stale := false
	for _, e := range failures {
		var failed *crewOfflineSyncError
		if !errors.As(e, &failed) {
			stale = true
			log.Printf("[AGENT_FORK] project=%s event=send_sync_failed agent=%s chat_agent= session= stage=list reason=%s error_type=%T", project, agent, crewOfflineErrorReason(e), e)
			continue
		}
		mine := failed.Agent == "" || failed.Agent == agent
		stale = stale || mine
		status := 0
		var remote *crewRemoteHTTPError
		if errors.As(failed.Err, &remote) {
			status = remote.Status
		}
		log.Printf("[AGENT_FORK] project=%s event=send_sync_failed agent=%s chat_agent=%s session=%s stage=%s status=%d reason=%s error_type=%T this_fork=%t", project, agent, failed.Agent, failed.Session, failed.Stage, status, crewOfflineErrorReason(failed.Err), failed.Err, mine)
	}
	log.Printf("[AGENT_FORK] project=%s event=send_sync_result agent=%s failed=%d stale=%t", project, agent, len(failures), stale)
	return stale
}
