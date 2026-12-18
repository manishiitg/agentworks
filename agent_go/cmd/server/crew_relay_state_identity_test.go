package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type relayFlushRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func (r *relayFlushRecorder) Flush() {
	r.ResponseRecorder.Flush()
	select {
	case r.flushed <- struct{}{}:
	default:
	}
}

func saveRelayTestConversationRecord(t *testing.T, owner string, rec ProductConversationRecord) {
	t.Helper()
	store := defaultProductConversationRegistryStore()
	path := productConversationRegistryPath(owner)
	doc, err := store.loadDocument(context.Background(), path)
	if err != nil {
		doc = productConversationRegistryDocument{
			Version: productConversationRegistryVersion,
			Entries: map[string]ProductConversationRecord{},
		}
	}
	if doc.Entries == nil {
		doc.Entries = map[string]ProductConversationRecord{}
	}
	doc.Entries[productConversationRegistryEntryKey(rec.ProfileID, rec.ConversationKey)] = rec
	if err := store.writeDocument(context.Background(), path, doc); err != nil {
		t.Fatal(err)
	}
}

func TestCrewRelayStreamSettlesOnTurnEndAndMacDisconnect(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	owner, project, conv := "owner-settle", "11111111-1111-4111-8111-111111111111", "conv-settle-1"
	withMemoryUserDirectory(t, `{"users":[{"id":"owner-settle","username":"owner","role":"member","products":["work"]}]}`)
	t.Cleanup(func() {
		crewRelayStreams.forget(owner, project)
		crewRelaySubmissions.clearProject(owner, project)
	})

	_, _, sub, stop := crewRelayStreams.subscribe(owner, project, conv, 0)
	defer stop()

	// 1. Send marks submission received; turn running -> idle emits SSE status "completed" and clears pending submission.
	crewRelayMessageState(owner, project, conv, "sub-1", "received", "")
	select {
	case b := <-sub:
		if b.Kind != "message_state" {
			t.Fatalf("expected message_state, got %q", b.Kind)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for message_state")
	}

	crewRelayStreams.setTurnState(owner, project, conv, "running")
	select {
	case b := <-sub:
		if b.Kind != "status" || !strings.Contains(string(b.Body), `"session_status":"running"`) {
			t.Fatalf("expected running status batch, got kind=%q body=%s", b.Kind, string(b.Body))
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for running status")
	}

	crewRelayStreams.setTurnStateWithMeta(owner, project, conv, "idle", crewRelayTurnMeta{outcome: "completed"})
	select {
	case b := <-sub:
		var status apicontract.SSEStatusMessage
		if b.Kind != "status" || json.Unmarshal(b.Body, &status) != nil || status.SessionStatus != "completed" || status.DisplayStatus != apicontract.SessionDisplayIdle {
			t.Fatalf("expected completed idle status batch, got kind=%q body=%s", b.Kind, string(b.Body))
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for completed status")
	}
	crewRelaySubmissions.Lock()
	_, stillPending := crewRelaySubmissions.latest[owner+"/"+project]
	crewRelaySubmissions.Unlock()
	if stillPending {
		t.Fatal("expected pending submission cleared on turn idle")
	}

	// 2. Mac disconnect (clearRunning) while a turn is running immediately pushes inactive/idle status to open SSE viewers.
	crewRelayStreams.setTurnState(owner, project, conv, "running")
	<-sub // consume running status
	if !crewRelayStreams.clearRunning(owner, project) {
		t.Fatal("expected clearRunning to clear active stream")
	}
	select {
	case b := <-sub:
		var status apicontract.SSEStatusMessage
		if b.Kind != "status" || json.Unmarshal(b.Body, &status) != nil || status.SessionStatus != "inactive" || status.DisplayStatus != apicontract.SessionDisplayIdle || status.RuntimeState == nil || status.RuntimeState.Phase != apicontract.RuntimePhaseIdle {
			t.Fatalf("expected inactive idle status on disconnect, got kind=%q body=%s", b.Kind, string(b.Body))
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for disconnect status")
	}

	// 3. Follower status-only push (0 new events) updates stream state and fans out status to open SSE viewers.
	crewRelayStreams.setTurnState(owner, project, conv, "running")
	<-sub
	statusPayload, _ := json.Marshal(apicontract.SSEStatusMessage{
		SessionStatus: "completed",
		DisplayStatus: apicontract.SessionDisplayIdle,
		RuntimeState:  &apicontract.RuntimeSnapshot{SessionID: crewChatSessionID(project, conv), Phase: apicontract.RuntimePhaseCompleted},
	})
	crewRelayStreams.pushStatus(owner, project, conv, 7, statusPayload)
	select {
	case b := <-sub:
		if b.Kind != "status" || !strings.Contains(string(b.Body), `"session_status":"completed"`) {
			t.Fatalf("expected pushed completed status, got kind=%q body=%s", b.Kind, string(b.Body))
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for pushed status")
	}
	crewRelayStreams.Lock()
	stillRunning := crewRelayStreams.get(owner + "/" + project + "/" + conv).running
	crewRelayStreams.Unlock()
	if stillRunning {
		t.Fatal("expected pushStatus(completed) to clear stream.running")
	}

	// 4. Mac-off events read returns explicit inactive/idle lifecycle fields so polling settles isStreaming.
	crewRelayStreams.append(owner, project, conv, crewRelayBatch{
		Kind: "event",
		Seq:  10,
		Body: json.RawMessage(`{"events":[{"id":"ev-1","type":"assistant_message"}],"last_processed_index":10}`),
	})
	api := &StreamingAPI{}
	off := api.crewMacOffRead(owner, project, conv, "events")
	if off.Status != http.StatusOK {
		t.Fatalf("crewMacOffRead status = %d", off.Status)
	}
	var offBody struct {
		MacOff        bool                                  `json:"mac_off"`
		SessionStatus string                                `json:"session_status"`
		DisplayStatus apicontract.SessionDisplayStatusValue `json:"display_status"`
		RuntimeState  *apicontract.RuntimeSnapshot          `json:"runtime_state"`
	}
	if err := json.Unmarshal(off.Body, &offBody); err != nil {
		t.Fatal(err)
	}
	if !offBody.MacOff || offBody.SessionStatus != "inactive" || offBody.DisplayStatus != apicontract.SessionDisplayIdle || offBody.RuntimeState == nil || offBody.RuntimeState.Phase != apicontract.RuntimePhaseIdle {
		t.Fatalf("crewMacOffRead missing settled status: %+v", offBody)
	}

	// 5. Reconnecting SSE stream while Mac is off emits snapshot with session_status=inactive (and cache replay emits status=inactive).
	if err := saveRemoteRoute(remoteControlRoute{ID: project, OwnerID: owner, Title: "Mac Project"}); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: crewProfileID, Folder: project, OwnerID: owner, ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(project, crewroot.SyncBinding{Side: "server", Editing: "local", Mode: "relay", PairID: "pair-1", PeerProjectID: "local-1"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+crewChatSessionID(project, conv)+"/events/stream?since=0", nil).
		WithContext(context.WithValue(ctx, UserContextKey, &UserClaims{UserID: owner, Username: "owner", Provider: "web"}))
	rec := &relayFlushRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{}, 4)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		api.serveCrewMacEvents(rec, req, project, conv)
	}()
	select {
	case <-rec.flushed:
		cancel()
	case <-done:
		cancel()
		t.Fatalf("serveCrewMacEvents exited before flushing Mac-off snapshot: status=%d body=%s", rec.Code, rec.Body.String())
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("serveCrewMacEvents never flushed Mac-off snapshot")
	}
	<-done
	if !strings.Contains(rec.Body.String(), "event: snapshot") || !strings.Contains(rec.Body.String(), `"session_status":"inactive"`) {
		t.Fatalf("Mac-off SSE snapshot missing inactive status: %s", rec.Body.String())
	}
}

func TestCrewRelayOwnerTabsCacheAndPrivateOnlineSiblingIsolation(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"member","username":"priya","role":"member","products":["work"]}
	]}`)

	macProj := "22222222-2222-4222-8222-222222222222"
	onlineMineProj := "online-mine-proj"
	clearOwners := func() { crewOwners.mu.Lock(); crewOwners.entries = map[string]crewOwnerEntry{}; crewOwners.mu.Unlock() }
	clearOwners()
	t.Cleanup(func() {
		clearCrewMacOwnerTabsCache("owner", macProj)
		crewRelayStreams.forget("owner", macProj)
		clearOwners()
	})

	if err := saveRemoteRoute(remoteControlRoute{ID: macProj, OwnerID: "owner", Title: "Relay Team"}); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: macProj, OwnerID: "owner", ProjectID: macProj, Users: []string{"member"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: onlineMineProj, OwnerID: "owner", ProjectID: onlineMineProj, Private: true, MineFor: "team:" + macProj,
	}); err != nil {
		t.Fatal(err)
	}
	macManifest := `{"schema_version":1,"product":"work","id":"` + macProj + `","title":"Relay Team"}`
	onlineManifest := `{"schema_version":1,"product":"work","id":"` + onlineMineProj + `","title":"Relay Team · Just me"}`
	env.mock.mu.Lock()
	env.mock.files["Crew/"+macProj+"/product.json"] = macManifest
	env.mock.files["_users/owner/Crew/"+macProj+"/product.json"] = macManifest
	env.mock.files["Crew/"+onlineMineProj+"/product.json"] = onlineManifest
	env.mock.files["_users/owner/Crew/"+onlineMineProj+"/product.json"] = onlineManifest
	env.mock.mu.Unlock()
	if err := crewroot.WriteSync(macProj, crewroot.SyncBinding{
		Side: "server", Editing: "local", Mode: "relay", PairID: "pair-owner", PeerProjectID: "mac-local-proj",
	}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{
		ProjectID:       macProj,
		OwnerID:         "owner",
		Name:            "Relay Team",
		On:              true,
		RegistryVersion: 1,
		SharingModel:    crewTeamSharingModel,
		People:          []crewTeamPerson{{UserID: "member"}},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	// Create a real online sibling conversation in owner's private Just me online project.
	onlineChatKey := onlineMineProj + codeChatSideMarker + "sibling1"
	saveRelayTestConversationRecord(t, "owner", ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: onlineChatKey,
		ConversationID:  "conv-online-1",
		SessionID:       "product-online-sibling-session",
		WorkspacePath:   "Crew/" + onlineMineProj,
		Title:           "Remember Mango codeword",
	})

	// Seed cached Mac tabs (simulating a prior live Mac read before the Mac went to sleep).
	saveCrewMacOwnerTabsCache("owner", macProj, []AgentProfileSideChat{
		{
			IsDefaultAgent:  true,
			TabOwnerID:      "owner",
			TabOwnerName:    "alex",
			CanWrite:        true,
			ConversationKey: macProj,
			ConversationID:  "mac-main-conv",
			SessionID:       crewChatSessionID(macProj, "mac-main-conv"),
			ChatLocation:    "mac",
			Name:            "Main",
			Pinned:          true,
		},
		{
			TabOwnerID:      "owner",
			TabOwnerName:    "alex",
			CanWrite:        true,
			ConversationKey: macProj + codeChatSideMarker + "c80f0197",
			ConversationID:  "mac-side-conv",
			SessionID:       crewChatSessionID(macProj, "mac-side-conv"),
			ChatLocation:    "mac",
			Name:            "Remember Mango codeword",
			Pinned:          true,
		},
	})

	api := env.api
	ownerClaims := &UserClaims{UserID: "owner", Username: "alex", Provider: "web"}
	memberClaims := &UserClaims{UserID: "member", Username: "priya", Provider: "web"}

	// 1. With Mac offline, owner still sees cached Mac tabs (no empty flicker) AND their separate private Just me online sibling.
	req := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/side-chats?project_id="+macProj+"&with_default=1", nil).
		WithContext(context.WithValue(context.Background(), UserContextKey, ownerClaims))
	req = mux.SetURLVars(req, map[string]string{"id": crewProfileID})
	rec := httptest.NewRecorder()
	if !api.routeCrewMacTabs(rec, req, macProj) || rec.Code != http.StatusOK {
		t.Fatalf("routeCrewMacTabs offline failed: %d %s", rec.Code, rec.Body.String())
	}
	var rows []AgentProfileSideChat
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	var sawMacSide, sawOnlineSibling *AgentProfileSideChat
	for i := range rows {
		if rows[i].ConversationKey == macProj+codeChatSideMarker+"c80f0197" {
			sawMacSide = &rows[i]
		}
		if rows[i].ConversationKey == onlineChatKey {
			sawOnlineSibling = &rows[i]
		}
	}
	if sawMacSide == nil || sawMacSide.ChatLocation != "mac" || !strings.HasPrefix(sawMacSide.SessionID, pairedMacSessionPrefix) {
		t.Fatalf("cached Mac side chat missing or wrong identity while Mac offline: %+v", rows)
	}
	if sawOnlineSibling == nil || sawOnlineSibling.ChatLocation != "" || sawOnlineSibling.SessionID != "product-online-sibling-session" || sawOnlineSibling.OnlineProject == nil || sawOnlineSibling.OnlineProject.ID != onlineMineProj || sawOnlineSibling.OnlineProject.Space != onlineSpaceMine {
		t.Fatalf("private Just me online sibling missing or wrong identity: %+v", rows)
	}
	if sawMacSide.SessionID == sawOnlineSibling.SessionID {
		t.Fatal("Mac chat and online sibling must keep distinct session IDs")
	}

	// 2. Teammate NEVER sees owner's private Just me online sibling (no widened access).
	memberReq := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/side-chats?project_id="+macProj, nil).
		WithContext(context.WithValue(context.Background(), UserContextKey, memberClaims))
	memberReq = mux.SetURLVars(memberReq, map[string]string{"id": crewProfileID})
	memberOnline := api.onlineProjectTabs(memberReq, macProj, "member", true)
	for _, row := range memberOnline {
		if row.ConversationKey == onlineChatKey || (row.OnlineProject != nil && row.OnlineProject.ID == onlineMineProj) {
			t.Fatalf("teammate must never see owner's private Just me online sibling: %+v", row)
		}
	}

	// 3. Clearing cache on forget removes cached Mac tabs while preserving the separate online sibling.
	crewRelayStreams.forget("owner", macProj)
	recAfterForget := httptest.NewRecorder()
	if !api.routeCrewMacTabs(recAfterForget, req, macProj) || recAfterForget.Code != http.StatusOK {
		t.Fatalf("routeCrewMacTabs after forget failed: %d", recAfterForget.Code)
	}
	rows = nil
	if err := json.Unmarshal(recAfterForget.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ChatLocation == "mac" {
			t.Fatalf("cached Mac tab should be cleared after forget: %+v", row)
		}
	}
}

func TestCrewRelayCallCrewMacLogsNoSocketAndKeepsPollingQuiet(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")

	owner := "owner-nosock"
	other := "other-nosock"
	project := "33333333-3333-4333-8333-333333333333"
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner-nosock","username":"alex","role":"member","products":["work"]},
		{"id":"other-nosock","username":"priya","role":"member","products":["work"]}
	]}`)
	if err := saveRemoteRoute(remoteControlRoute{ID: project, OwnerID: owner, Title: "Mac Project"}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(project, crewroot.SyncBinding{
		Side: "server", Editing: "local", Mode: "relay", PairID: "secret-pair-token-xyz", PeerProjectID: "local-1",
	}); err != nil {
		t.Fatal(err)
	}
	pollKey := "crew_relay_no_socket|" + sanitizeUserIDForPath(owner) + "|" + project + "|status"
	logOnChangeLast.Delete(pollKey)
	t.Cleanup(func() { logOnChangeLast.Delete(pollKey) })

	var logBuf bytes.Buffer
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(&logBuf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(origOut)
		log.SetFlags(origFlags)
	})

	api := &StreamingAPI{}
	makeReq := func(userID, username, reqID string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/work/conversation", nil).
			WithContext(context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: userID, Username: username, Provider: "web"}))
		if reqID != "" {
			r.Header.Set("X-Request-ID", reqID)
		}
		return r
	}

	// 1. Interactive resolve & send log reason=no_socket with stable IDs and request_id, without private content or pair IDs.
	resResolve := api.callCrewMac(makeReq(owner, "alex", "req-no-socket-1"), project, crewChatCall{
		Operation: "resolve",
		Tab:       "raw-tab-key",
		Name:      "PRIVATE_TAB_NAME",
	})
	if resResolve.Status != http.StatusServiceUnavailable || string(resResolve.Body) != `{"error":"`+crewMacOffMessage+`"}` {
		t.Fatalf("resolve returned unexpected status=%d body=%s", resResolve.Status, string(resResolve.Body))
	}

	resSend := api.callCrewMac(makeReq(owner, "alex", "req-no-socket-2"), project, crewChatCall{
		Operation: "send",
		Message:   "TOP_SECRET_CHAT_TEXT",
	})
	if resSend.Status != http.StatusServiceUnavailable || string(resSend.Body) != `{"error":"`+crewMacOffMessage+`"}` {
		t.Fatalf("send returned unexpected status=%d body=%s", resSend.Status, string(resSend.Body))
	}

	// 2. Repeat polling (status) with varying request IDs logs at most once and stays quiet on repeats.
	for _, reqID := range []string{"poll-req-1", "poll-req-2", "poll-req-3"} {
		resPoll := api.callCrewMac(makeReq(owner, "alex", reqID), project, crewChatCall{Operation: "status"})
		if resPoll.Status != http.StatusServiceUnavailable {
			t.Fatalf("poll returned unexpected status=%d", resPoll.Status)
		}
	}

	// 3. Unauthorized caller still gets 403 and never logs no_socket.
	resDenied := api.callCrewMac(makeReq(other, "priya", "req-denied-1"), project, crewChatCall{Operation: "resolve"})
	if resDenied.Status != http.StatusForbidden {
		t.Fatalf("unauthorized caller expected 403, got %d", resDenied.Status)
	}

	logs := logBuf.String()
	wantResolve := `[CREW_CHAT_RELAY] event=command_failed project=` + project + ` actor=` + owner + ` operation=resolve reason=no_socket request_id="req-no-socket-1"`
	wantSend := `[CREW_CHAT_RELAY] event=command_failed project=` + project + ` actor=` + owner + ` operation=send reason=no_socket request_id="req-no-socket-2"`
	wantPoll := `[CREW_CHAT_RELAY] event=command_failed project=` + project + ` actor=` + owner + ` operation=status reason=no_socket`
	if !strings.Contains(logs, wantResolve) {
		t.Fatalf("missing resolve no_socket log:\ngot:\n%s\nwant line: %s", logs, wantResolve)
	}
	if !strings.Contains(logs, wantSend) {
		t.Fatalf("missing send no_socket log:\ngot:\n%s\nwant line: %s", logs, wantSend)
	}
	if count := strings.Count(logs, wantPoll); count != 1 {
		t.Fatalf("expected polling no_socket log once, got %d:\n%s", count, logs)
	}
	if count := strings.Count(logs, "[CREW_CHAT_RELAY]"); count != 3 {
		t.Fatalf("expected exactly 3 [CREW_CHAT_RELAY] lines (resolve, send, 1 deduped status), got %d:\n%s", count, logs)
	}
	for _, forbidden := range []string{"TOP_SECRET_CHAT_TEXT", "PRIVATE_TAB_NAME", "raw-tab-key", "secret-pair-token-xyz", "req-denied-1", "alex"} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("no_socket log leaked forbidden string %q:\n%s", forbidden, logs)
		}
	}
}
