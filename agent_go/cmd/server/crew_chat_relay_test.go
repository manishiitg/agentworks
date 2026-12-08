package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// PLAT-856-442: the website dropped all Mac events because the store correctly
// rejects a different session owner. Project the validated main only, keeping
// foreign events out even when mixed into an otherwise valid envelope.
func TestCrewMacEventProjectionKeepsMainAndDropsForeignSessions(t *testing.T) {
	raw := []byte(`{"session_id":"local","latest_sequence":9,"events":[
{"id":"kept","session_id":"local","execution_id":"main:local","terminal_owner_id":"main:local","terminal_id":"local:main:local","data":{"session_id":"local","data":{"session_id":"local","content":"local main:local must stay in this text"}}},
{"id":"per-turn","session_id":"local","execution_id":"opaque-turn","parent_execution_id":"main:local","terminal_owner_id":"main:local","terminal_id":"local:main:local"},
{"id":"unanchored-turn","session_id":"local","execution_id":"opaque-turn","parent_execution_id":"main:local"},
{"id":"foreign","session_id":"other","data":{"content":"private"}},
{"id":"prefix","session_id":"local-other"},
{"id":"foreign-nested","session_id":"local","data":{"session_id":"other"}},
{"id":"foreign-execution","session_id":"local","execution_id":"main:local-other"}
]}`)
	got, err := projectCrewMacEvents(raw, "local", "paired")
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		SessionID string `json:"session_id"`
		Sequence  int    `json:"latest_sequence"`
		Events    []struct {
			ID          string `json:"id"`
			SessionID   string `json:"session_id"`
			ExecutionID string `json:"execution_id"`
			TerminalID  string `json:"terminal_id"`
			Owner       string `json:"terminal_owner_id"`
		} `json:"events"`
	}
	if json.Unmarshal(got, &response) != nil || response.SessionID != "paired" || response.Sequence != 9 || len(response.Events) != 2 {
		t.Fatalf("invalid projection: %s", got)
	}
	event := response.Events[0]
	if event.ID != "kept" || event.SessionID != "paired" || event.TerminalID != "paired:main:paired" || event.Owner != "main:paired" || !bytes.Contains(got, []byte("local main:local must stay in this text")) {
		t.Fatalf("routing or content changed incorrectly: %s", got)
	}
	if response.Events[1].ID != "per-turn" || response.Events[1].ExecutionID != "opaque-turn" || response.Events[1].SessionID != "paired" {
		t.Fatalf("anchored per-turn identity changed: %s", got)
	}
	if _, err := projectCrewMacEvents(raw, "another-conversation", "paired"); err == nil {
		t.Fatal("foreign envelope was relabeled")
	}
}

// PLAT-856-426: extend the real paired-Crew fixture, so refusals cannot pass
// just because the project is absent. An allowed owner roundtrip follows them.
func checkCrewChatRelayOwnerBoundary(t *testing.T, api *StreamingAPI, project, pair string) {
	t.Helper()
	request := func(claims *UserClaims, ctx context.Context) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/crew-relay/connect", nil)
		return mux.SetURLVars(r.WithContext(context.WithValue(ctx, UserContextKey, claims)), map[string]string{"project": project})
	}
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	other := &UserClaims{UserID: "other", Username: "other"}
	for _, tc := range []struct {
		name   string
		claims *UserClaims
		pair   string
	}{
		{"other valid login", other, pair},
		{"personal MCP token", crewWriter("owner"), pair},
		{"bot", &UserClaims{UserID: "owner", BotRouteGrant: "route"}, pair},
		{"wrong pair", owner, "wrong-pair"},
	} {
		if err := api.crewRelayAdmit(t.Context(), tc.claims, crewRelayCrew{Project: project, Pair: tc.pair}); err == nil {
			t.Fatalf("%s: offered another person's or a wrong Crew", tc.name)
		}
	}
	// Contract §8.5: another account's connection is never routed, and its events for my Crew are dropped.
	otherSock, err := api.crewRelayRegister(t.Context(), other, crewRelayMessage{Type: "hello", DeviceID: "mac", Crews: []crewRelayCrew{{Project: project, Pair: pair}}}, func(crewRelayMessage) error { return nil }, nil)
	if err == nil {
		defer otherSock.unregister()
		api.crewRelayHandle(t.Context(), otherSock, crewRelayMessage{Type: "event", Project: project, Conversation: "c", Seq: 5, Event: json.RawMessage(`{"events":[{}]}`)})
	}
	if replay, _, _, stop := crewRelayStreams.subscribe("owner", project, "c", 0); len(replay) != 0 {
		stop()
		t.Fatal("another account's event reached my Crew")
	} else {
		stop()
	}
	if crewMacSocketFor("owner", project, pair) != nil {
		t.Fatal("another account's connection was routed for my Crew")
	}
	commands := make(chan crewRelayMessage, 8)
	sock, err := api.crewRelayRegister(t.Context(), owner, crewRelayMessage{Type: "hello", DeviceID: "mac", Crews: []crewRelayCrew{{Project: project, Pair: pair}}}, func(m crewRelayMessage) error { commands <- m; return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r := request(owner, ctx)
	next := func() crewRelayMessage {
		t.Helper()
		select {
		case m := <-commands:
			if m.Type != "command" || m.Call == nil || m.Project != project {
				t.Fatalf("unexpected message to the Mac: %+v", m)
			}
			return m
		case <-ctx.Done():
			t.Fatal("the Mac got no command")
		}
		return crewRelayMessage{}
	}
	result := make(chan crewChatResult, 1)
	go func() { result <- api.callCrewMac(r, project, crewChatCall{Operation: "resolve"}) }()
	cmd := next()
	api.crewRelayHandle(t.Context(), sock, crewRelayMessage{Type: "ack", Result: &crewChatResult{ID: cmd.Call.ID, Status: 200, Body: json.RawMessage(`{"conversation_id":"local-conversation","session_id":"local-session"}`)}})
	got := <-result
	if got.Status != 200 || !bytes.Contains(got.Body, []byte("local-conversation")) || !bytes.Contains(got.Body, []byte(crewChatSessionID(project, ""))) {
		t.Fatalf("owner response lost local conversation: %+v", got)
	}
	sock.unregister()
	if got := api.callCrewMac(r, project, crewChatCall{Operation: "send", Message: "hello"}); got.Status != 503 {
		t.Fatalf("offline must refuse, never execute on server: %d", got.Status)
	}
	t.Run("local canonical conversation rejects a stale website generation", func(t *testing.T) {
		t.Setenv("DEFAULT_USER_ID", "owner")
		resolved := api.runDesktopCrewChat(t.Context(), "local-id", pair, crewChatCall{ID: "resolve", Operation: "resolve"})
		var current AgentProfileConversationResponse
		if resolved.Status != 200 || json.Unmarshal(resolved.Body, &current) != nil || current.ConversationID == "" {
			t.Fatalf("resolve local: %d %s", resolved.Status, resolved.Body)
		}
		stale := api.runDesktopCrewChat(t.Context(), "local-id", pair, crewChatCall{ID: "stale", Operation: "cancel", ConversationID: "old-conversation"})
		if stale.Status != 409 {
			t.Fatalf("stale website must not cancel the new local conversation: %d", stale.Status)
		}
		if crewChatSessionID(project, current.ConversationID) == crewChatSessionID(project, "old-conversation") {
			t.Fatal("new chat reused old history cursor address")
		}
		// PLAT-856-509: + New agent over the relay opens the Mac's own tab; its conversation is then addressable,
		// and a tab id with path characters never reaches the resolver.
		opened := api.runDesktopCrewChat(t.Context(), "local-id", pair, crewChatCall{ID: "tab", Operation: "resolve", Tab: "a1b2c3d4", Name: " Research "})
		var tab AgentProfileConversationResponse
		if opened.Status != 200 || json.Unmarshal(opened.Body, &tab) != nil || tab.IsDefaultAgent || tab.ConversationID == "" || tab.ConversationID == current.ConversationID {
			t.Fatalf("new tab over the relay: %d %s", opened.Status, opened.Body)
		}
		if got := api.runDesktopCrewChat(t.Context(), "local-id", pair, crewChatCall{ID: "tab-status", Operation: "status", ConversationID: tab.ConversationID}); got.Status == 409 || got.Status == 403 {
			t.Fatalf("the Mac refused its own tab's conversation: %d %s", got.Status, got.Body)
		}
		if got := api.runDesktopCrewChat(t.Context(), "local-id", pair, crewChatCall{ID: "bad-tab", Operation: "resolve", Tab: "../x", Name: "x"}); got.Status != 400 {
			t.Fatalf("a tab id with path characters was accepted: %d", got.Status)
		}
		// #6445: upload over the Mac relay saves into the local project's uploads/ folder and returns its workspace filepath.
		imgBytes := []byte("fake-png-bytes")
		uploaded := api.runDesktopCrewChat(t.Context(), "local-id", pair, crewChatCall{
			ID:             "tab-upload",
			Operation:      "upload",
			ConversationID: tab.ConversationID,
			Tab:            "a1b2c3d4",
			PairAttachments: []crewPairAttachment{{
				FileName:   "IMG_1069.png",
				FileBase64: base64.StdEncoding.EncodeToString(imgBytes),
			}},
		})
		var upReply struct {
			Filepath string `json:"filepath"`
		}
		if uploaded.Status != http.StatusOK || json.Unmarshal(uploaded.Body, &upReply) != nil || !strings.Contains(upReply.Filepath, "/uploads/") || !strings.HasSuffix(upReply.Filepath, "-IMG_1069.png") {
			t.Fatalf("local relay upload = %d %s", uploaded.Status, uploaded.Body)
		}
		if got := api.runDesktopCrewChat(t.Context(), "local-id", pair, crewChatCall{ID: "empty-upload", Operation: "upload", ConversationID: tab.ConversationID, Tab: "a1b2c3d4"}); got.Status != http.StatusBadRequest {
			t.Fatalf("empty relay upload must return 400: %d %s", got.Status, got.Body)
		}
	})
	t.Run("main website chat routes locally but other callers do not", func(t *testing.T) {
		t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
		for _, tc := range []struct {
			name, profile, key string
			claims             *UserClaims
			want               bool
		}{
			{"main owner", "work", project, owner, true},
			{"Mac tab", "work", project + ":chat:another", owner, true},
			{"Mac tab, other user", "work", project + ":chat:another", &UserClaims{UserID: "other", Username: "other"}, false},
			{"other user", "work", project, &UserClaims{UserID: "other", Username: "other"}, false},
			{"personal token", "work", project, crewWriter("owner"), false},
			{"Goal", "goal", project, owner, false},
			{"Relay", "relay", project, owner, false},
		} {
			w := httptest.NewRecorder()
			if got := api.routeCrewMainChat(w, request(tc.claims, t.Context()), tc.profile, tc.key, crewChatCall{Operation: "resolve"}); got != tc.want {
				t.Fatalf("%s: routed=%v want=%v: %s", tc.name, got, tc.want, w.Body.String())
			}
			if tc.want && w.Code != 503 {
				t.Fatalf("main owner should see Mac offline, not a server chat: %d", w.Code)
			}
			// PLAT-856-509: a caller the relay does not route must not get a turn in the empty online copy either.
			if !tc.want && tc.profile == "work" && !crewLivesOnMac(tc.profile, tc.key, "") {
				t.Fatalf("%s: would run a server turn in a Crew that lives on the Mac", tc.name)
			}
		}
	})

}

// Imported project IDs need not be UUIDs. The route separator must not split
// a project or conversation containing a dot (PLAT-856-428).
func TestCrewChatVirtualSessionKeepsDottedIDsAndConversationGeneration(t *testing.T) {
	route := crewChatSessionID("custom.project", "conversation.with.dot")
	project, conversation := crewChatSessionParts(route)
	if project != "custom.project" || conversation != "conversation.with.dot" {
		t.Fatalf("route lost identity: %q %q", project, conversation)
	}
	if route == crewChatSessionID(project, "next-conversation") {
		t.Fatal("new conversation reused old event cursor address")
	}
}

// PLAT-856-509 contract §8: the Mac's real connection code against the real
// server handler: connect, a command round trip through the local chat, a
// drop (offline refusal and the offline snapshot) and a reconnect.
func checkCrewRelaySocketEndToEnd(t *testing.T, api *StreamingAPI, project, pair string) {
	t.Helper()
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	request := func(ctx context.Context, path string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		return mux.SetURLVars(r.WithContext(context.WithValue(ctx, UserContextKey, owner)), map[string]string{"project": project})
	}
	waitFor := func(online bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if (crewMacSocketFor("owner", project, pair) != nil) == online {
				return
			}
		}
		t.Fatalf("Mac connection online=%v never happened", online)
	}
	connect := func() (context.CancelFunc, chan error) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- api.desktopCrewRelaySession(ctx, "saved") }()
		waitFor(true)
		return cancel, done
	}
	stop, done := connect()
	resolved := api.callCrewMac(request(t.Context(), "/"), project, crewChatCall{Operation: "resolve"})
	var conversation struct {
		ConversationID string `json:"conversation_id"`
	}
	if resolved.Status != 200 || json.Unmarshal(resolved.Body, &conversation) != nil || conversation.ConversationID == "" {
		t.Fatalf("command through the Mac connection: %d %s", resolved.Status, resolved.Body)
	}
	// Load on tap: the owner reads a file of the Crew's folder; nothing outside it.
	local, err := api.crewSyncRoots(t.Context(), owner, "local-id")
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(local.Files, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(filepath.Join(local.Files, "escape.txt"))
	cardPath := "note.txt"
	if local.SeparateFiles() {
		cardPath = "_files/note.txt" // as the reply card names it
	}
	for path, want := range map[string]int{cardPath: 200, "../../outside.txt": 404, "escape.txt": 404} {
		got := api.callCrewMac(request(t.Context(), "/"), project, crewChatCall{Operation: "file", ConversationID: conversation.ConversationID, Path: path})
		if got.Status != want || want == 200 && !bytes.Contains(got.Body, []byte(base64.StdEncoding.EncodeToString([]byte("local work")))) || bytes.Contains(got.Body, []byte(base64.StdEncoding.EncodeToString([]byte("private")))) {
			t.Fatalf("file %s: %d %s", path, got.Status, got.Body)
		}
	}
	stop()
	<-done
	waitFor(false)
	if got := api.callCrewMac(request(t.Context(), "/"), project, crewChatCall{Operation: "resolve"}); got.Status != 503 {
		t.Fatalf("dropped Mac must refuse: %d", got.Status)
	}
	saveCrewMacState(project, crewMacState{State: "idle", At: time.Now().UTC().Format(time.RFC3339)})
	viewCtx, viewDone := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer viewDone()
	view := httptest.NewRecorder()
	api.serveCrewMacEvents(view, request(viewCtx, "/api/sessions/x/events/stream"), project, conversation.ConversationID)
	if !bytes.Contains(view.Body.Bytes(), []byte("event: snapshot")) || !bytes.Contains(view.Body.Bytes(), []byte(`"state":{"state":"idle"`)) {
		t.Fatalf("offline viewer did not get the saved state: %d %s", view.Code, view.Body.String())
	}
	stop, done = connect()
	defer func() { stop(); <-done }()
	if got := api.callCrewMac(request(t.Context(), "/"), project, crewChatCall{Operation: "resolve"}); got.Status != 200 {
		t.Fatalf("reconnected Mac: %d %s", got.Status, got.Body)
	}
}

// PLAT-856-543: real relay HTTP reads must retain the original credential
// boundary; a live watch must stop before sending data after its grant is lost.
func TestCrewMacTeamWatchCredentialsAndLiveRevocation(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "mac-crew"}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}}
	seed := func(conversation string) {
		t.Helper()
		team.Agents = crewTeamAgentFixtures(team.ProjectID, map[string]map[string]bool{"owner": {macDefaultTab: true}})
		if err := writeCrewTeamAgentFixture(team); err != nil {
			t.Fatal(err)
		}
		if err := writeMacSharedAgents("team", []macSharedAgent{{Tab: macDefaultTab, Audience: "team"}}); err != nil {
			t.Fatal(err)
		}
		crewMacTeamTabsCache.Store("team\x00owner", crewMacTeamTabsRead{at: time.Now(), tabs: []crewMacTeamTab{{Person: "owner", Tab: macDefaultTab, ConversationID: conversation}}})
	}
	t.Cleanup(func() { crewMacTeamTabsCache.Delete("team\x00owner") })
	handler := f.api.crewChatRelayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("relay route escaped to ordinary handler")
		w.WriteHeader(500)
	}))
	call := func(claims *UserClaims) *httptest.ResponseRecorder {
		session := crewChatSessionID("team", "credential-check")
		r := httptest.NewRequest("GET", "/api/sessions/"+session+"/events", nil)
		r = mux.SetURLVars(r.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"session_id": session})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	seed("credential-check")
	if w := call(&UserClaims{UserID: "owner"}); w.Code != http.StatusOK {
		t.Fatalf("owner's paired read failed: %d %s", w.Code, w.Body.String())
	}
	// #3045: a stale foreign tab must get a specific terminal refusal, not
	// the sync resolver's misleading "only the owner can move" message.
	if w := call(&UserClaims{UserID: "outsider"}); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "chat_not_shared") || strings.Contains(w.Body.String(), "move") {
		t.Fatalf("stale foreign tab: %d %s", w.Code, w.Body.String())
	}
	if w := call(&UserClaims{UserID: "other"}); w.Code != 200 {
		t.Fatalf("admitted watch failed: %d %s", w.Code, w.Body.String())
	}
	for name, claims := range map[string]*UserClaims{
		"other Crew token":    {UserID: "other", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, CrewIDs: []string{"another"}}},
		"folder token":        {UserID: "other", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true, FileGuard: &wf.FolderGuard{ReadPaths: []string{"visible"}}}},
		"execution principal": {UserID: "other", ExecutionPrincipal: &ExecutionPrincipal{}},
		"bot route":           {UserID: "other", BotRouteGrant: "route"},
		"preview":             {UserID: "other", Scope: "report-preview"},
	} {
		if w := call(claims); w.Code != 403 {
			t.Fatalf("%s gained another person's watch: %d %s", name, w.Code, w.Body.String())
		}
	}
	for _, revocation := range []string{"only-me", "removed", "team-off", "chat-private"} {
		t.Run(revocation, func(t *testing.T) {
			seed(revocation)
			session := crewChatSessionID("team", revocation)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r = mux.SetURLVars(r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "other"})), map[string]string{"session_id": session})
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			client := server.Client()
			client.Timeout = 5 * time.Second
			response, err := client.Get(server.URL + "/api/sessions/" + session + "/events/stream")
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != 200 {
				raw, _ := io.ReadAll(response.Body)
				t.Fatalf("allowed stream: %d %s", response.StatusCode, raw)
			}
			reader := bufio.NewReader(response.Body)
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(line, "data:") {
					break
				}
			}
			revoked := team
			switch revocation {
			case "only-me":
				// Team visibility belongs to the server registry, not relay advertisements.
				revoked.Agents = crewTeamAgentFixtures(revoked.ProjectID, map[string]map[string]bool{"owner": {macDefaultTab: false}})
				err = writeCrewTeamAgentFixture(revoked)
			case "removed":
				revoked.People = nil
				err = writeCrewTeam(revoked)
			case "team-off":
				revoked.On = false
				err = writeCrewTeam(revoked)
			case "chat-private":
				revoked.Agents = crewTeamAgentFixtures(revoked.ProjectID, map[string]map[string]bool{"owner": {macDefaultTab: true}})
				for id, a := range revoked.Agents {
					a.Rule.ChatShare = crewChatShareAgent
					revoked.Agents[id] = a
				}
				err = writeCrewTeamAgentFixture(revoked)
			}
			if err != nil {
				t.Fatal(err)
			}
			crewRelayStreams.append("owner", "team", revocation, crewRelayBatch{Kind: "event", Seq: 1, Body: json.RawMessage(`{"events":[{"content":"after-revocation"}]}`)})
			rest, err := io.ReadAll(reader)
			if err != nil {
				t.Fatalf("revoked stream did not close: %v", err)
			}
			if bytes.Contains(rest, []byte("after-revocation")) {
				t.Fatal("revoked watch received private data")
			}
		})
	}
}

// PLAT-746-876: status polling reads existing authorized records, never creates Main,
// and stops accepting a conversation as soon as its registry slot changes.
func TestDesktopCrewStatusReadsOnlyCurrentOwnedRecords(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	claims := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(t.Context(), UserContextKey, claims)
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, err := readCrewProjectBinding(ctx, "owner", profile, "team", "")
	if err != nil {
		t.Fatal(err)
	}
	read := func(id string) crewChatResult {
		return f.api.desktopCrewExistingChatStatus(ctx, claims, profile, "team", crewChatCall{Operation: "status", ConversationID: id})
	}
	if got := read(""); got.Status != http.StatusNotFound {
		t.Fatalf("missing Main should remain absent, got %d", got.Status)
	}
	store := defaultProductConversationRegistryStore()
	key := "team:chat:abcdef12"
	record := ProductConversationRecord{ProfileID: "work", ConversationKey: key, ConversationID: "current", SessionID: "current-session", WorkspacePath: binding.Binding.WorkspacePath, ResourceID: "team"}
	doc := productConversationRegistryDocument{Version: 1, Entries: map[string]ProductConversationRecord{productConversationRegistryEntryKey("work", key): record}}
	if err := store.writeDocument(ctx, productConversationRegistryPath("owner"), doc); err != nil {
		t.Fatal(err)
	}
	f.api.activeSessions = map[string]*ActiveSessionInfo{"current-session": {SessionID: "current-session", UserID: "owner", Status: "completed"}}
	if got := read("current"); got.Status != http.StatusOK {
		t.Fatalf("current owned tab refused: %d %s", got.Status, got.Body)
	}
	if got := read("foreign"); got.Status != http.StatusConflict {
		t.Fatalf("unknown conversation accepted: %d", got.Status)
	}

	// A deleted/absent Main must not block the list or a physical tab (PLAT-746-966).
	t.Run("relay without Main still lists and resolves owned tabs", func(t *testing.T) {
		t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
		t.Setenv("DEFAULT_USER_ID", "owner")
		if err := writeDesktopConnections("owner", []desktopConnection{{ID: "saved", Server: "https://example.com", User: UserInfo{ID: "remote-owner"}}}); err != nil {
			t.Fatal(err)
		}
		if err := crewroot.WriteSync("team", crewroot.SyncBinding{Side: "local", Mode: "relay", Editing: "local", PairID: "pair", ConnectionID: "saved", PeerServer: "https://example.com", PeerProjectID: "remote-team"}); err != nil {
			t.Fatal(err)
		}
		// PLAT-746-1030: a wrong-computer copy request must leave a local
		// reason receipt without printing its arguments or a local path.
		var receipts bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&receipts)
		defer log.SetOutput(previous)
		call := crewChatCall{ID: "copy-request", Operation: "team_terminal_copy", Args: json.RawMessage(`{"provider":"codex","session":"11111111-2222-4333-8444-555555555555","attachment":"not-here","agent":"not-here","path":"PRIVATE_PATH_SENTINEL"}`)}
		wrong := f.api.runDesktopCrewChat(ctx, "team", "foreign-pair", call)
		if wrong.Status != 403 || !strings.Contains(receipts.String(), "event=copy_request project=team request=copy-request outcome=refused reason=pair_unavailable") {
			t.Fatalf("missing wrong-pair receipt: %d %s", wrong.Status, receipts.String())
		}
		receipts.Reset()
		absent := f.api.runDesktopCrewChat(ctx, "team", "pair", call)
		if absent.Status != 403 || !strings.Contains(receipts.String(), "reason=session_not_here") || strings.Contains(receipts.String(), "PRIVATE_PATH_SENTINEL") || strings.Contains(receipts.String(), "11111111-2222") {
			t.Fatalf("missing safe local-session receipt: %d %s", absent.Status, receipts.String())
		}
		tabs := f.api.runDesktopCrewChat(ctx, "team", "pair", crewChatCall{Operation: "tabs"})
		if tabs.Status != 200 || !bytes.Contains(tabs.Body, []byte("abcdef12")) {
			t.Fatalf("tabs require absent Main: %d %s", tabs.Status, tabs.Body)
		}
		main := f.api.runDesktopCrewChat(ctx, "team", "pair", crewChatCall{Operation: "resolve"})
		if main.Status != 409 {
			t.Fatalf("absent Main resolved: %d", main.Status)
		}
		tab := f.api.runDesktopCrewChat(ctx, "team", "pair", crewChatCall{Operation: "resolve", Tab: "abcdef12"})
		if tab.Status != 200 {
			t.Fatalf("owned tab requires Main: %d %s", tab.Status, tab.Body)
		}
		var resolvedTab AgentProfileConversationResponse
		if err := json.Unmarshal(tab.Body, &resolvedTab); err != nil || resolvedTab.ConversationID == "" {
			t.Fatalf("decode resolved tab: %v %s", err, tab.Body)
		}
		uploadRes := f.api.runDesktopCrewChat(ctx, "team", "pair", crewChatCall{
			ID:             "tab-upload",
			Operation:      "upload",
			ConversationID: resolvedTab.ConversationID,
			Tab:            "abcdef12",
			PairAttachments: []crewPairAttachment{{
				FileName:   "IMG_1069.png",
				FileBase64: base64.StdEncoding.EncodeToString([]byte("png-data")),
			}},
		})
		var uploaded struct {
			Filepath string `json:"filepath"`
		}
		if uploadRes.Status != http.StatusOK || json.Unmarshal(uploadRes.Body, &uploaded) != nil || !strings.Contains(uploaded.Filepath, "/uploads/") || !strings.HasSuffix(uploaded.Filepath, "-IMG_1069.png") {
			t.Fatalf("local relay upload: %d %s", uploadRes.Status, uploadRes.Body)
		}
		savedBytes, err := os.ReadFile(filepath.Join(f.docs, uploaded.Filepath))
		if err != nil || string(savedBytes) != "png-data" {
			t.Fatalf("saved local relay upload mismatch: err=%v got=%q", err, string(savedBytes))
		}
		denied := f.api.runDesktopCrewChat(ctx, "team", "foreign-pair", crewChatCall{Operation: "tabs"})
		if denied.Status != 403 {
			t.Fatalf("wrong pair admitted: %d", denied.Status)
		}
	})
	// Removing the saved record must invalidate status even though its runtime still exists.
	doc.Entries = map[string]ProductConversationRecord{}
	if err := store.writeDocument(ctx, productConversationRegistryPath("owner"), doc); err != nil {
		t.Fatal(err)
	}
	if got := read("current"); got.Status != http.StatusConflict {
		t.Fatalf("removed tab runtime remained addressable: %d", got.Status)
	}
	after, err := store.loadDocument(ctx, productConversationRegistryPath("owner"))
	if err != nil || len(after.Entries) != 0 {
		t.Fatalf("status created a conversation: %v", err)
	}
}

// PLAT-746-915: an old link without a pair is never live. A lookup for a
// project the Mac never offered returns "" from the twins map, which equaled
// the empty pair of a stale binding, so any live socket of the owner made the
// leftover copy look on. Empty pairs must match nothing.
func TestCrewMacSocketIgnoresEmptyPair(t *testing.T) {
	owner := "empty-pair-owner"
	crewMacSockets.Lock()
	sock := &crewMacSocket{owner: owner, device: "mac", name: "Mac", twins: map[string]string{"served": "pair-1"}, lastSeen: time.Now()}
	other := &crewMacSocket{owner: owner, device: "other-mac", name: "Other", twins: map[string]string{"served": "pair-1"}, lastSeen: time.Now()}
	crewMacSockets.byDevice[owner+"/mac"] = sock
	crewMacSockets.byDevice[owner+"/other-mac"] = other
	crewMacSockets.Unlock()
	t.Cleanup(func() {
		crewMacSockets.Lock()
		delete(crewMacSockets.byDevice, owner+"/mac")
		delete(crewMacSockets.byDevice, owner+"/other-mac")
		crewMacSockets.Unlock()
	})
	if got := crewMacSocketFor(owner, "served", "pair-1"); got == nil {
		t.Fatal("live socket offering the pair was not routed")
	}
	if got := crewMacSocketFor(owner, "served", ""); got != nil {
		t.Fatal("empty pair matched a served project")
	}
	if got := crewMacSocketFor(owner, "never-offered", ""); got != nil {
		t.Fatal("stale link without a pair looked live")
	}
	if got := crewMacSocketFor(owner, "never-offered", "pair-1"); got != nil {
		t.Fatal("unoffered project matched another project's pair")
	}
	if got := crewMacSocketServing(sock, "never-offered", ""); got != "" {
		t.Fatalf("stale link looked served by another Mac: %q", got)
	}
	if got := crewMacLastSeen(owner, "never-offered", ""); !got.IsZero() {
		t.Fatalf("stale link had a last-seen time: %v", got)
	}
	// #2758: old and new saved IDs on the same serving Mac produce one
	// sidebar group, but an unoffered/offline binding keeps its own identity.
	crewMacSockets.Lock()
	delete(crewMacSockets.byDevice, owner+"/other-mac")
	crewMacSockets.Unlock()
	sock.mu.Lock()
	sock.twins["second"] = "pair-2"
	sock.mu.Unlock()
	first, name := crewMacDisplayIdentity(owner, "served", "pair-1", "saved-before-machine-id", "Old name")
	second, _ := crewMacDisplayIdentity(owner, "second", "pair-2", "saved.with-machine-id", "Old name")
	if first != "mac" || second != first || name != "Mac" {
		t.Fatal("one live Mac split into saved-ID groups")
	}
	if device, _ := crewMacDisplayIdentity(owner, "never-offered", "pair-1", "unrelated", "Saved"); device != "unrelated" {
		t.Fatal("unoffered project acquired a live Mac identity")
	}

}

// #2827: open/list/ask follows this member's own current Mac pair, never
// the maker's pair or an unreachable new chat in the server registry.
func TestTeamMemberWorkspaceUsesOwnMacPair(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other", Where: "mac", MacPair: "member-pair"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Side: "server", Editing: "local", Mode: "relay", PairID: "owner-pair", PeerProjectID: "owner-local"}); err != nil {
		t.Fatal(err)
	}
	member := &UserClaims{UserID: "other", Username: "other"}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	commands := make(chan crewRelayMessage, 8)
	sock, err := f.api.crewRelayRegister(ctx, member, crewRelayMessage{Type: "hello", DeviceID: "member-mac", Crews: []crewRelayCrew{{Project: "team", Pair: "member-pair"}}}, func(m crewRelayMessage) error {
		if m.Type == "command" {
			commands <- m
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.unregister()
	call := func(claims *UserClaims, action string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(ctx, UserContextKey, claims))
		f.api.externalWorkspaceCall(w, r, map[string]any{"action": action, "workspace_id": "work:team", "name": "Research", "chat_id": "local-tab", "message": "Check this"})
		return w
	}
	registry := productConversationRegistryPath("other")
	before, _ := defaultProductConversationRegistryStore().loadDocument(ctx, registry)
	for _, action := range []string{"open_chat", "chats", "ask", "read_chat"} {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- call(member, action) }()
		var command crewRelayMessage
		for command.Call == nil || command.Call.Operation != "workspace" {
			select {
			case command = <-commands:
				if command.Call != nil && command.Call.Operation != "workspace" {
					// Normal Team presence also reads tabs on this same socket.
					f.api.crewRelayHandle(ctx, sock, crewRelayMessage{Type: "ack", Result: &crewChatResult{ID: command.Call.ID, Status: 200, Body: json.RawMessage(`{"tabs":[]}`)}})
				}
			case <-ctx.Done():
				t.Fatal("no command for member's current pair")
			}
		}
		if command.Project != "team" || command.Call == nil || command.Call.Operation != "workspace" || command.Call.Action != action {
			t.Fatalf("wrong own-Mac command: %+v", command.Call)
		}
		f.api.crewRelayHandle(ctx, sock, crewRelayMessage{Type: "ack", Result: &crewChatResult{ID: command.Call.ID, Status: 200, Body: json.RawMessage(`{"crew_id":"local-copy","workspace_id":"work:local-copy","chat_id":"local-tab"}`)}})
		result := <-done
		if result.Code != 200 || !strings.Contains(result.Body.String(), `"workspace_id":"work:team"`) {
			t.Fatalf("own member roundtrip: %d %s", result.Code, result.Body.String())
		}
	}
	// A normal website resolve cannot silently create a shadow instead.
	profile, err := f.api.agentProfiles.Resolve("work", 0, "other")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(ctx, UserContextKey, member))
	if _, err = f.api.resolveAgentProfileConversation(r, profile, "team:chat:shadow", "Research"); err == nil {
		t.Fatal("website created a server shadow for a member working on Mac")
	}
	after, _ := defaultProductConversationRegistryStore().loadDocument(ctx, registry)
	b, _ := json.Marshal(before)
	a, _ := json.Marshal(after)
	if !bytes.Equal(a, b) {
		t.Fatal("Mac calls changed the server conversation registry")
	}
	bounded := &UserClaims{UserID: "other", Username: "other", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, CrewIDs: []string{"team"}}}
	if w := call(bounded, "open_chat"); w.Code != 403 {
		t.Fatalf("read scope created an agent: %d %s", w.Code, w.Body.String())
	}
	sock.unregister()
	if w := call(member, "open_chat"); w.Code != 503 || !strings.Contains(w.Body.String(), "Open AgentWorks on your Mac") {
		t.Fatalf("offline member should refuse plainly: %d %s", w.Code, w.Body.String())
	}
	team.People[0].MacPair = "replacement"
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if w := call(member, "chats"); w.Code != 503 {
		t.Fatalf("replaced pair retained access: %d %s", w.Code, w.Body.String())
	}
	team.People[0].Where, team.People[0].MacPair = "", ""
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if w := call(member, "open_chat"); w.Code != 200 {
		t.Fatalf("web member could not create their own named tab without Main: %d %s", w.Code, w.Body.String())
	}
}

// #4947: a Team member who joined a Crew with "Add to my Mac" gets full Remote Control and left-menu parity on
// web/phone for their own Mac agents via their own pair, while teammates' agents stay strictly watch-only.
func TestTeamMemberOnMacRemoteControlAndLeftMenuParity(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"editor","products":["work"]},{"id":"other","username":"other","role":"editor","products":["work"]},{"id":"peer","username":"peer","role":"editor","products":["work"]}]}`)
	team := crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People: []crewTeamPerson{
			{UserID: "other", Where: "mac", MacPair: "member-pair"},
			{UserID: "peer", Where: "mac", MacPair: "peer-pair"},
		},
		Agents: crewTeamAgentFixtures("team", map[string]map[string]bool{
			"owner": {macDefaultTab: true},
			"other": {macDefaultTab: true, "active11": true, "arch2222": false},
			"peer":  {"peertab1": true},
		}),
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Side: "server", Editing: "local", Mode: "relay", PairID: "owner-pair", PeerProjectID: "owner-local"}); err != nil {
		t.Fatal(err)
	}
	pinnedTrue, pinnedFalse := true, false
	crewMacTeamTabsCache.Store("team\x00owner", crewMacTeamTabsRead{
		at:   time.Now(),
		tabs: []crewMacTeamTab{{Person: "owner", Tab: macDefaultTab, ConversationID: "owner-conv", Name: "Owner Main", Pinned: &pinnedTrue}},
	})
	crewMacTeamTabsCache.Store("team\x00peer", crewMacTeamTabsRead{
		at:   time.Now(),
		tabs: []crewMacTeamTab{{Person: "peer", Tab: "peertab1", ConversationID: "peer-conv", Name: "Peer Helper", Pinned: &pinnedTrue}},
	})
	crewMacTeamTabsCache.Store("team\x00other", crewMacTeamTabsRead{
		at: time.Now(),
		tabs: []crewMacTeamTab{
			{Person: "other", Tab: "arch2222", ConversationID: "member-arch", Name: "Archived", Position: 2, Pinned: &pinnedFalse, ForkedFrom: macDefaultTab, Purpose: "Old work", crewTeamMessagePreview: crewTeamMessagePreview{LastMessageAt: "2026-11-29T10:00:00Z"}},
			{Person: "other", Tab: "active11", ConversationID: "member-active", Name: "Active", Position: 1, Pinned: &pinnedTrue, ForkedFrom: macDefaultTab, Purpose: "Current work", crewTeamMessagePreview: crewTeamMessagePreview{LastMessageAt: "2026-11-30T10:00:00Z"}},
			{Person: "other", Tab: macDefaultTab, ConversationID: "member-main", Name: "Main", Position: 0, Pinned: &pinnedTrue},
		},
	})
	t.Cleanup(func() {
		crewMacTeamTabsCache.Delete("team\x00owner")
		crewMacTeamTabsCache.Delete("team\x00peer")
		crewMacTeamTabsCache.Delete("team\x00other")
	})

	member := &UserClaims{UserID: "other", Username: "other"}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// 1. Left-menu parity: member's own Mac tabs come first (Main then Position), writable, with archived/fork/purpose preserved;
	// owner's and peer's tabs remain watch-only.
	tabsReq := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/side-chats?project_id=team", nil).
		WithContext(context.WithValue(ctx, UserContextKey, member))
	tabsReq = mux.SetURLVars(tabsReq, map[string]string{"id": "work"})
	tabsRec := httptest.NewRecorder()
	if !f.api.routeCrewMemberMacTabs(tabsRec, tabsReq, "team") || tabsRec.Code != http.StatusOK {
		t.Fatalf("routeCrewMemberMacTabs failed: %d %s", tabsRec.Code, tabsRec.Body.String())
	}
	var rows []AgentProfileSideChat
	if err := json.Unmarshal(tabsRec.Body.Bytes(), &rows); err != nil {
		t.Fatalf("unmarshal tabs: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("expected 5 tabs (3 own + 1 owner + 1 peer), got %d: %+v", len(rows), rows)
	}
	if rows[0].ConversationKey != "team:chat:mac-other-mac-main" || !rows[0].CanWrite || !rows[0].OnYourMac || !rows[0].Pinned {
		t.Fatalf("first row should be writable Main on Mac: %+v", rows[0])
	}
	if rows[1].ConversationKey != "team:chat:mac-other-active11" || !rows[1].CanWrite || !rows[1].Pinned || rows[1].Position != 1 || rows[1].ForkedFrom != "team:chat:mac-other-mac-main" || rows[1].Purpose != "Current work" || rows[1].LastMessageAt != "2026-11-30T10:00:00Z" {
		t.Fatalf("active own Mac tab lost parity fields: %+v", rows[1])
	}
	if rows[2].ConversationKey != "team:chat:mac-other-arch2222" || !rows[2].CanWrite || rows[2].Pinned || rows[2].Position != 2 {
		t.Fatalf("archived own Mac tab should keep Pinned=false and CanWrite=true: %+v", rows[2])
	}
	if rows[3].CanWrite || rows[4].CanWrite {
		t.Fatalf("teammate/owner tabs must stay read-only: owner=%+v peer=%+v", rows[3], rows[4])
	}

	// 2. Pair isolation, owner-only route guard & read-only watch guard.
	memberReq := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(ctx, UserContextKey, member))
	if f.api.crewMacTwinForOwner(memberReq, "team") {
		t.Fatal("crewMacTwinForOwner returned true for a Team member")
	}
	if f.api.routeCrewMacTabs(httptest.NewRecorder(), memberReq, "team") {
		t.Fatal("routeCrewMacTabs intercepted a Team member")
	}
	if b, err := f.api.crewChatPair(memberReq, "team", ""); err != nil || b.PairID != "member-pair" {
		t.Fatalf("member crewChatPair should return member-pair: %+v %v", b, err)
	}
	if _, err := f.api.crewChatPair(memberReq, "team", "owner-pair"); err == nil {
		t.Fatal("member crewChatPair accepted owner-pair")
	}
	watchReq := memberReq.WithContext(context.WithValue(
		context.WithValue(memberReq.Context(), crewMacTeamWatchKey{}, crewMacTeamWatch{viewer: member, project: "team", conversation: "owner-conv", person: "owner", tab: macDefaultTab, share: crewChatShareLive}),
		UserContextKey, &UserClaims{UserID: "owner", Username: "owner"},
	))
	if _, err := f.api.crewChatPair(watchReq, "team", ""); err == nil {
		t.Fatal("teammate watch without crewRelayReadKey was admitted for writes")
	}

	// 3. Connect member's own Mac socket and verify resolve, send, cancel, answer, file, changes, agent_groups, and sync place.
	commands := make(chan crewRelayMessage, 16)
	sock, err := f.api.crewRelayRegister(ctx, member, crewRelayMessage{Type: "hello", DeviceID: "member-mac", Crews: []crewRelayCrew{{Project: "team", Pair: "member-pair"}}}, func(m crewRelayMessage) error {
		if m.Type == "command" {
			commands <- m
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.unregister()

	// Helper to expect one command on member's socket and ack it.
	expectCmd := func(wantOp string, body string) chan crewChatCall {
		got := make(chan crewChatCall, 1)
		go func() {
			for {
				select {
				case m := <-commands:
					if m.Call == nil {
						continue
					}
					if m.Call.Operation == wantOp {
						f.api.crewRelayHandle(ctx, sock, crewRelayMessage{Type: "ack", Result: &crewChatResult{ID: m.Call.ID, Status: 200, Body: json.RawMessage(body)}})
						got <- *m.Call
						return
					}
					// Answer any incidental tabs refresh.
					f.api.crewRelayHandle(ctx, sock, crewRelayMessage{Type: "ack", Result: &crewChatResult{ID: m.Call.ID, Status: 200, Body: json.RawMessage(`[]`)}})
				case <-ctx.Done():
					return
				}
			}
		}()
		return got
	}

	// routeCrewMainChat refuses another member's mac- key, routes own new side tab and normalizes conversation_key.
	peerRec := httptest.NewRecorder()
	if f.api.routeCrewMainChat(peerRec, memberReq, "work", "team:chat:mac-peer-peertab1", crewChatCall{Operation: "resolve"}) {
		t.Fatal("routeCrewMainChat routed another member's mac tab")
	}
	cmdCh := expectCmd("resolve", `{"conversation_id":"new-conv-1","session_id":"local-sess"}`)
	resolveRec := httptest.NewRecorder()
	if !f.api.routeCrewMainChat(resolveRec, memberReq, "work", "team:chat:newtab01", crewChatCall{Operation: "resolve", Name: "Research"}) || resolveRec.Code != http.StatusOK {
		t.Fatalf("member resolve new side tab failed: %d %s", resolveRec.Code, resolveRec.Body.String())
	}
	if cmd := <-cmdCh; cmd.Tab != "newtab01" {
		t.Fatalf("unexpected resolve tab: %+v", cmd)
	}
	var resolved map[string]any
	if err := json.Unmarshal(resolveRec.Body.Bytes(), &resolved); err != nil || resolved["conversation_key"] != "team:chat:mac-other-newtab01" || resolved["chat_location"] != "mac" {
		t.Fatalf("resolved member tab missing normalized key/location: %s", resolveRec.Body.String())
	}

	// Relay middleware admits cancel, answer, file, and changes for member's own Mac session.
	handler := f.api.crewChatRelayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("member Mac relay route escaped to local handler")
		w.WriteHeader(500)
	}))
	memberSession := crewChatSessionID("team", "member-active")
	for _, tc := range []struct {
		method, path, body, wantOp string
	}{
		{http.MethodPost, "/api/session/cancel-turn", `{}`, "cancel"},
		{http.MethodPost, "/api/sessions/" + memberSession + "/coding-agent-question/answer", `{"answer":"approve"}`, "answer"},
		{http.MethodGet, "/api/sessions/" + memberSession + "/file?path=README.md", "", "file"},
		{http.MethodGet, "/api/sessions/" + memberSession + "/changes?view=summary", "", "changes"},
	} {
		ch := expectCmd(tc.wantOp, `{"ok":true}`)
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(context.WithValue(ctx, UserContextKey, member))
		r.Header.Set("X-Session-ID", memberSession)
		if strings.HasPrefix(tc.path, "/api/sessions/") {
			r = mux.SetURLVars(r, map[string]string{"session_id": memberSession})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s refused for member on Mac: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if cmd := <-ch; cmd.Operation != tc.wantOp || cmd.ConversationID != "member-active" {
			t.Fatalf("unexpected relayed command for %s: %+v", tc.wantOp, cmd)
		}
	}

	// Agent groups: GET relays tab_groups (and legacy groups fallback); POST returns 409.
	for _, tc := range []struct {
		name, reply string
	}{
		{"tab_groups", `{"tab_groups":{"main":"Core","active11":"CLIAGENTS","team:team:chat:mac-peer-peertab1":"CLIAGENTS"}}`},
		{"legacy_groups", `{"groups":{"local-copy":"Core","local-copy:chat:active11":"CLIAGENTS","local-copy:team:team:chat:mac-peer-peertab1":"CLIAGENTS"}}`},
	} {
		ch := expectCmd("agent_groups", tc.reply)
		r := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/side-chats/groups?project_id=team", nil).WithContext(context.WithValue(ctx, UserContextKey, member))
		r = mux.SetURLVars(r, map[string]string{"id": "work"})
		w := httptest.NewRecorder()
		f.api.handleAgentGroups(w, r)
		<-ch
		var out struct {
			Groups map[string]string `json:"groups"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s GET groups failed: %d %s", tc.name, w.Code, w.Body.String())
		}
		if out.Groups["team:chat:mac-other-mac-main"] != "Core" || out.Groups["team:chat:mac-other-active11"] != "CLIAGENTS" || out.Groups["team:chat:mac-peer-peertab1"] != "CLIAGENTS" {
			t.Fatalf("%s mapped groups unexpectedly: %+v", tc.name, out.Groups)
		}
	}
	postGroups := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/work/side-chats/groups", strings.NewReader(`{"project_id":"team","op":"create","group":"CLIAGENTS"}`)).WithContext(context.WithValue(ctx, UserContextKey, member))
	postGroups = mux.SetURLVars(postGroups, map[string]string{"id": "work"})
	postGroupsRec := httptest.NewRecorder()
	f.api.handleAgentGroups(postGroupsRec, postGroups)
	if postGroupsRec.Code != http.StatusConflict {
		t.Fatalf("POST groups for member on Mac should return 409: %d %s", postGroupsRec.Code, postGroupsRec.Body.String())
	}

	// Sync place reports "mac" while online and "mac_off" after disconnect.
	checkSyncPlace := func(want string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/crews/team/sync", nil).WithContext(context.WithValue(ctx, UserContextKey, member))
		r = mux.SetURLVars(r, map[string]string{"project": "team"})
		w := httptest.NewRecorder()
		f.api.handleCrewSync(w, r)
		var reply crewSyncReply
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Place != want {
			t.Fatalf("handleCrewSync place=%q want=%q (status=%d body=%s)", reply.Place, want, w.Code, w.Body.String())
		}
	}
	checkSyncPlace("mac")
	sock.unregister()
	checkSyncPlace("mac_off")
}

// #5051: Full-chat Team viewers may load pasted chat attachments from a teammate's Mac relay,
// never arbitrary project files, and Agent-only viewers are refused even for uploads.
func TestCrewMacTeamWatchChatAttachmentFileAccess(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"uploads/shot.png", "uploads/shot.png", true},
		{"Crew/my-proj-1234/uploads/shot.png", "uploads/shot.png", true},
		{"shared/u1/pic.jpg", "shared/u1/pic.jpg", true},
		{"Crew/my-proj-1234/shared/u1/pic.jpg", "shared/u1/pic.jpg", true},
		{".env", "", false},
		{"code/main.go", "", false},
		{"../uploads/shot.png", "", false},
		{"Crew/my-proj/uploads/../secret.txt", "", false},
		{"uploads/", "", false},
		{"shared/u1/", "", false},
	} {
		got, ok := crewSharedChatAttachmentPath(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Errorf("crewSharedChatAttachmentPath(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "mac-crew"}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}}
	team.Agents = crewTeamAgentFixtures(team.ProjectID, map[string]map[string]bool{"owner": {macDefaultTab: true}})
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	crewMacTeamTabsCache.Store("team\x00owner", crewMacTeamTabsRead{at: time.Now(), tabs: []crewMacTeamTab{{Person: "owner", Tab: macDefaultTab, ConversationID: "conv-attach"}}})
	t.Cleanup(func() { crewMacTeamTabsCache.Delete("team\x00owner") })

	handler := f.api.crewChatRelayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("relay route escaped to ordinary handler")
		w.WriteHeader(500)
	}))
	call := func(claims *UserClaims, rawPath string) *httptest.ResponseRecorder {
		session := crewChatSessionID("team", "conv-attach")
		r := httptest.NewRequest("GET", "/api/sessions/"+session+"/file?path="+url.QueryEscape(rawPath), nil)
		r = mux.SetURLVars(r.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"session_id": session})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// Non-upload project file is refused for Full-chat teammate.
	if w := call(&UserClaims{UserID: "other"}, "code/secret.env"); w.Code != http.StatusForbidden {
		t.Fatalf("Full-chat teammate reading non-upload got %d %s, want 403", w.Code, w.Body.String())
	}
	// Chat upload path is admitted for Full-chat teammate (reaches Mac relay -> 503 when Mac is offline).
	if w := call(&UserClaims{UserID: "other"}, "Crew/some-proj/uploads/shot.png"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("Full-chat teammate reading upload got %d %s, want 503 (admitted to relay)", w.Code, w.Body.String())
	}
	// Agent-only share is refused even for chat uploads.
	for id, a := range team.Agents {
		a.Rule.ChatShare = crewChatShareAgent
		team.Agents[id] = a
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if w := call(&UserClaims{UserID: "other"}, "uploads/shot.png"); w.Code != http.StatusForbidden {
		t.Fatalf("Agent-only teammate reading upload got %d %s, want 403", w.Code, w.Body.String())
	}

	// #5968: verify the real apiRouter registers /api/sessions/{session_id}/file so paired-mac
	// attachment reads enter crewChatRelayMiddleware instead of hitting SPA 404.
	router := mux.NewRouter()
	apiRouter := router.PathPrefix("/api").Subrouter()
	apiRouter.Use(f.api.crewChatRelayMiddleware)
	apiRouter.HandleFunc("/sessions/{session_id}/file", f.api.handlePairedMacSessionRelayOnly).Methods("GET", "OPTIONS")
	session := crewChatSessionID("team", "conv-attach")
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+session+"/file?path="+url.QueryEscape("uploads/shot.png"), nil)
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "other"}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code == http.StatusNotFound {
		t.Fatalf("GET /api/sessions/{id}/file fell through to 404: %s", rec.Body.String())
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Agent-only viewer via router got %d %s, want 403", rec.Code, rec.Body.String())
	}
}
