package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestSSHTeamLinuxWordingAndMachineIdentity(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	// Local-mode Access card on a Linux machine never says "Mac".
	localReply := crewSyncReply{
		ProjectID:   "proj-linux-local",
		Place:       "offline",
		MachineKind: "linux",
		MachineName: "devbox",
	}
	crewAccessPage(&localReply)
	if localReply.AccessMac == nil {
		t.Fatalf("expected AccessMac card")
	}
	if localReply.AccessMac.Status != "Only on devbox" {
		t.Fatalf("local status = %q, want %q", localReply.AccessMac.Status, "Only on devbox")
	}
	if strings.Contains(localReply.AccessMac.Line, "Mac") {
		t.Fatalf("local Linux card line mentions Mac: %q", localReply.AccessMac.Line)
	}
	if localReply.AccessMac.MachineKind != "linux" || localReply.AccessMac.MachineName != "devbox" {
		t.Fatalf("local card machine metadata = (%q, %q), want (linux, devbox)", localReply.AccessMac.MachineKind, localReply.AccessMac.MachineName)
	}

	// Online server-side Access card & refusals for a Linux relay twin.
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if err := crewroot.WriteSync("proj-linux-twin", crewroot.SyncBinding{
		Mode:          "relay",
		Side:          "server",
		Editing:       "local",
		PairID:        "pair-linux-1",
		PeerProjectID: "local-linux-1",
		MacName:       "devbox",
		MachineKind:   "linux",
	}); err != nil {
		t.Fatalf("write sync binding: %v", err)
	}
	serverOnline := crewSyncReply{
		ProjectID:   "proj-linux-twin",
		Place:       "mac",
		MachineKind: "linux",
		MachineName: "devbox",
		AccessView:  "team",
		Binding:     &crewroot.SyncBinding{MacName: "devbox", MachineKind: "linux", Editing: "local"},
	}
	crewAccessPage(&serverOnline)
	if serverOnline.AccessMac == nil || serverOnline.AccessMac.Status != "Online · devbox" {
		t.Fatalf("server online status = %+v, want Online · devbox", serverOnline.AccessMac)
	}
	if strings.Contains(serverOnline.AccessMac.Line, "Mac") || strings.Contains(serverOnline.AccessMac.Kept, "Mac") {
		t.Fatalf("server Linux online card mentions Mac: line=%q kept=%q", serverOnline.AccessMac.Line, serverOnline.AccessMac.Kept)
	}

	serverOffline := crewSyncReply{
		ProjectID:   "proj-linux-twin",
		Place:       "mac_off",
		MachineKind: "linux",
		MachineName: "devbox",
		AccessView:  "team",
		Binding:     &crewroot.SyncBinding{MacName: "devbox", MachineKind: "linux", Editing: "local"},
	}
	crewAccessPage(&serverOffline)
	if serverOffline.AccessMac == nil || serverOffline.AccessMac.Status != "Offline · devbox" {
		t.Fatalf("server offline status = %+v, want Offline · devbox", serverOffline.AccessMac)
	}
	if strings.Contains(serverOffline.AccessMac.Line, "Mac") {
		t.Fatalf("server Linux offline card mentions Mac: %q", serverOffline.AccessMac.Line)
	}

	if got := crewChangeOnMacLine("proj-linux-twin"); got != "This project lives on devbox. Change it in the app there." {
		t.Fatalf("crewChangeOnMacLine = %q", got)
	}
	if got := crewChatOnlyLineFor("Demo", "devbox", "linux", true); !strings.Contains(got, "from devbox") || strings.Contains(got, "Mac") {
		t.Fatalf("crewChatOnlyLineFor(online) = %q", got)
	}
	if got := crewChatOnlyLineFor("Demo", "devbox", "linux", false); !strings.Contains(got, "devbox is off") || strings.Contains(got, "Mac") {
		t.Fatalf("crewChatOnlyLineFor(offline) = %q", got)
	}

	// Place label and presence for Linux vs Mac.
	if label, tone := crewMacPlaceLabelFor(true, false, "linux", "devbox"); label != "On devbox" || tone != "ok" {
		t.Fatalf("crewMacPlaceLabelFor(linux on) = (%q, %q)", label, tone)
	}
	if label, tone := crewMacPlaceLabelFor(false, false, "linux", "devbox"); label != "devbox off" || tone != "" {
		t.Fatalf("crewMacPlaceLabelFor(linux off) = (%q, %q)", label, tone)
	}
	if label, tone := crewMacPlaceLabelFor(true, true, "mac", "MacBook"); label != "On your Mac" || tone != "ok" {
		t.Fatalf("crewMacPlaceLabelFor(mac on) = (%q, %q)", label, tone)
	}

	team := crewTeam{
		ProjectID: "proj-linux-twin",
		Name:      "Platform",
		OwnerID:   "owner-1",
		On:        true,
		People: []crewTeamPerson{
			{UserID: "member-1", Where: "mac", MacPair: "pair-m1", MachineKind: "linux", MachineName: "devbox"},
		},
	}
	pres := crewTeamPersonPresence(team, crewTeamAgentsPerson{
		UserID:      "member-1",
		Name:        "Alex",
		MacOn:       true,
		MachineKind: "linux",
		MachineName: "devbox",
		AppVersion:  "0.50.6010",
	}, "owner-1")
	if pres == nil || !pres.Online || !strings.Contains(pres.Line, "devbox is on") || strings.Contains(pres.Line, "Mac") {
		t.Fatalf("Linux presence = %+v", pres)
	}
	if pres.MachineKind != "linux" || pres.MachineName != "devbox" {
		t.Fatalf("Linux presence metadata = (%q, %q)", pres.MachineKind, pres.MachineName)
	}
	if got := crewTerminalCopyUnavailable(team); !strings.Contains(got, "devbox") || strings.Contains(got, "Mac") {
		t.Fatalf("crewTerminalCopyUnavailable = %q", got)
	}
}

func TestSSHTeamWhereMoveNoticeAndPreviousPairRevoked(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	const project = "team-ssh-move-test"
	crewTeamTestDocs(t, project, project)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]},{"id":"member","username":"member","can_create":true,"products":["work"]}]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatalf("register owner: %v", err)
	}
	if err := writeCrewTeam(crewTeam{
		ProjectID: project,
		Name:      "Platform",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member"}},
		Folder:    crewTeamFolder{ID: "folder-1", Folders: []string{"team"}},
	}); err != nil {
		t.Fatalf("writeCrewTeam: %v", err)
	}
	api := &StreamingAPI{}
	memberCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "member", Username: "member"})

	callWhere := func(body map[string]any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+project+"/where", bytes.NewReader(raw)).WithContext(memberCtx)
		req = mux.SetURLVars(req, map[string]string{"project": project})
		rec := httptest.NewRecorder()
		api.handleCrewTeamWhere(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("handleCrewTeamWhere status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode reply: %v", err)
		}
		return out
	}

	// First copy on MacBook Pro: no move notice.
	first := callWhere(map[string]any{"where": "mac", "machine_name": "MacBook Pro", "machine_kind": "mac"})
	pair1, _ := first["pair"].(string)
	if pair1 == "" {
		t.Fatalf("expected pair1, got %+v", first)
	}
	if notice, _ := first["move_notice"].(string); notice != "" {
		t.Fatalf("unexpected move_notice on first machine: %q", notice)
	}

	// Second join from Linux SSH machine devbox: replaces pair and emits plain move notice.
	second := callWhere(map[string]any{"where": "mac", "machine_name": "devbox", "machine_kind": "linux", "join_id": "5f0c2f5e-0f6a-4a59-9f0a-6f2c0f0d9b11"})
	pair2, _ := second["pair"].(string)
	if pair2 == "" || pair2 == pair1 {
		t.Fatalf("expected new pair on machine move: pair1=%q pair2=%q", pair1, pair2)
	}
	if prev, _ := second["previous_machine"].(string); prev != "MacBook Pro" {
		t.Fatalf("previous_machine = %q, want MacBook Pro", prev)
	}
	wantNotice := "Your agents in Platform will work on devbox; MacBook Pro stops being used for Platform. Want both machines? Use Linked projects."
	if got, _ := second["move_notice"].(string); got != wantNotice {
		t.Fatalf("move_notice = %q, want %q", got, wantNotice)
	}

	saved, err := readCrewTeam(project)
	if err != nil {
		t.Fatalf("readCrewTeam: %v", err)
	}
	view := saved.view("member")
	if view.Where != "mac" || view.MachineKind != "linux" || view.MachineName != "devbox" {
		t.Fatalf("viewer Team projection = (%q, %q, %q), want (mac, linux, devbox)", view.Where, view.MachineKind, view.MachineName)
	}
	_ = apicontract.TeamPerson{}
}

func TestSSHDesktopConnectionGateAndProxyAllowlist(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	oldSecret, oldHost, oldKey := desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey
	desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = "", "", nil
	t.Cleanup(func() {
		desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = oldSecret, oldHost, oldKey
	})

	unixReq := func(path string, claims *UserClaims) *http.Request {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer session-jwt")
		ctx := context.WithValue(req.Context(), unixSocketRequestContextKey{}, true)
		if claims != nil {
			ctx = context.WithValue(ctx, UserContextKey, claims)
		}
		return req.WithContext(ctx)
	}

	// Private Unix socket with interactive session JWT passes.
	if !desktopConnectionGate(httptest.NewRecorder(), unixReq("/api/desktop-connections", &UserClaims{UserID: "default"})) {
		t.Fatalf("expected private Unix socket interactive request to pass desktopConnectionGate")
	}
	// Loopback TCP without desktop proof is refused.
	tcpReq := httptest.NewRequest(http.MethodGet, "/api/desktop-connections", nil).WithContext(context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "default"}))
	tcpReq.Header.Set("Authorization", "Bearer session-jwt")
	if desktopConnectionGate(httptest.NewRecorder(), tcpReq) {
		t.Fatalf("loopback TCP without desktop proof must be refused")
	}
	// PAT/MCP token over Unix socket is refused.
	if desktopConnectionGate(httptest.NewRecorder(), unixReq("/api/desktop-connections", &UserClaims{UserID: "default", AccessToken: &accesstokens.Token{ID: "pat-1"}})) {
		t.Fatalf("PAT/MCP token must be refused on Unix socket")
	}
	// Cross-origin browser request over Unix socket is refused.
	withOrigin := unixReq("/api/desktop-connections", &UserClaims{UserID: "default"})
	withOrigin.Header.Set("Origin", "https://evil.example.com")
	if desktopConnectionGate(httptest.NewRecorder(), withOrigin) {
		t.Fatalf("request with Origin header must be refused on Unix socket")
	}

	// Allowlist checks.
	allowed := []string{
		"/api/desktop-connections",
		"/api/desktop-connections/sign-in/abc_123",
		"/api/desktop-connections/srv-1",
		"/api/desktop-connections/srv-1/token-usage",
		"/api/desktop-connections/srv-1/crew-sync/proj-1",
		"/api/desktop-connections/srv-1/member-crew/proj-1",
		"/api/desktop-connections/srv-1/crew-teams/proj-1",
		"/api/desktop-connections/srv-1/crew-teams/proj-1/join",
		"/api/desktop-connections/srv-1/crew-teams/proj-1/local",
		"/api/desktop-connections/srv-1/crew-teams/proj-1/sync-anyway",
		"/api/desktop-connections/srv-1/crew-teams/proj-1/switch",
		"/api/desktop-connections/srv-1/crew-teams/proj-1/add-to-mac",
		"/api/desktop-connections/srv-1/crew-teams/proj-1/remove-from-mac",
		"/api/connections/srv-1/api/crew-teams",
		"/api/connections/srv-1/api/crew-teams/proj-1/tab",
		"/api/connections/srv-1/api/crews/proj-1/panel",
		"/api/connections/srv-1/api/account/avatars/user-1",
		"/api/connections/srv-1/api/provider-accounts/limits",
	}
	for _, p := range allowed {
		if !sshAllowedDesktopProxyPath(p) {
			t.Errorf("sshAllowedDesktopProxyPath(%q) = false, want true", p)
		}
	}
	blocked := []string{
		"/api/desktop-connections/ssh/hosts",
		"/api/desktop-connections/ssh/bootstrap",
		"/api/desktop-connections/overview",
		"/api/desktop-connections/srv-1/provider-accounts",
		"/api/desktop-connections/srv-1/token-usage/extra",
		"/api/connections/srv-1/api/provider-connections",
		"/api/connections/srv-1/api/connections/srv-2/api/crew-teams",
		"/api/connections/srv-1/api/desktop-connections",
		"/api/connections/srv-1/api/admin/users",
		"/api/connections/srv-1/api/auth/login",
	}
	for _, p := range blocked {
		if sshAllowedDesktopProxyPath(p) {
			t.Errorf("sshAllowedDesktopProxyPath(%q) = true, want false", p)
		}
	}
}

func TestSSHRelayedServerSignInExchange(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AUTH_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	api := &StreamingAPI{}
	oldSecret, oldHost, oldKey := desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey
	desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = "", "", nil
	t.Cleanup(func() {
		desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = oldSecret, oldHost, oldKey
	})

	// Mock remote Team server implementing /api/auth/desktop/exchange.
	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/auth/desktop/exchange", api.handleDesktopConnectExchange)
	remote := httptest.NewServer(remoteMux)
	defer remote.Close()

	makeUnixReq := func(method, target, body string) *http.Request {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer local-session")
		req.Header.Set("Content-Type", "application/json")
		ctx := context.WithValue(req.Context(), unixSocketRequestContextKey{}, true)
		ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: "default", Username: "default"})
		return req.WithContext(ctx)
	}

	// 1. Start relayed sign-in on SSH machine.
	startRec := httptest.NewRecorder()
	api.handleDesktopConnections(startRec, makeUnixReq(http.MethodPost, "/api/desktop-connections", `{"server":"`+remote.URL+`","callback_mode":"relay"}`))
	if startRec.Code != http.StatusOK {
		t.Fatalf("relayed sign-in start failed: %d %s", startRec.Code, startRec.Body.String())
	}
	var started struct {
		State     string `json:"state"`
		Challenge string `json:"challenge"`
		Server    string `json:"server"`
		Verifier  string `json:"verifier"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode start reply: %v", err)
	}
	if started.State == "" || started.Challenge == "" || started.Server != remote.URL {
		t.Fatalf("unexpected start reply: %+v", started)
	}
	if started.Verifier != "" {
		t.Fatalf("PKCE verifier must never leave the SSH machine")
	}

	// 2. User approves sign-in on remote Team server as their own account.
	code := "test-connect-code-123456"
	storeDesktopConnectCode(code, &UserClaims{UserID: "member-real", Username: "alex", Email: "alex@example.com"}, started.Challenge)

	// 3. Complete relayed sign-in on SSH machine with the code.
	completeReq := makeUnixReq(http.MethodPost, "/api/desktop-connections/sign-in/"+started.State+"/complete", `{"code":"`+code+`"}`)
	completeReq = mux.SetURLVars(completeReq, map[string]string{"state": started.State})
	completeRec := httptest.NewRecorder()
	api.handleDesktopSignInComplete(completeRec, completeReq)
	if completeRec.Code != http.StatusOK {
		t.Fatalf("relayed sign-in complete failed: %d %s", completeRec.Code, completeRec.Body.String())
	}
	var completed struct {
		ConnectionID string `json:"connection_id"`
	}
	if err := json.Unmarshal(completeRec.Body.Bytes(), &completed); err != nil || completed.ConnectionID == "" {
		t.Fatalf("unexpected complete reply: %s", completeRec.Body.String())
	}

	// 4. Replaying the same state is refused.
	replayReq := makeUnixReq(http.MethodPost, "/api/desktop-connections/sign-in/"+started.State+"/complete", `{"code":"`+code+`"}`)
	replayReq = mux.SetURLVars(replayReq, map[string]string{"state": started.State})
	replayRec := httptest.NewRecorder()
	api.handleDesktopSignInComplete(replayRec, replayReq)
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("replayed sign-in status = %d, want 400", replayRec.Code)
	}

	// 5. Status poll reports the saved connection_id, and saved connection belongs to the browser-authenticated user.
	statusReq := makeUnixReq(http.MethodGet, "/api/desktop-connections/sign-in/"+started.State, "")
	statusReq = mux.SetURLVars(statusReq, map[string]string{"state": started.State})
	statusRec := httptest.NewRecorder()
	api.handleDesktopSignInStatus(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("sign-in status failed: %d %s", statusRec.Code, statusRec.Body.String())
	}
	saved, err := readDesktopConnections("default")
	if err != nil || len(saved) != 1 || saved[0].ID != completed.ConnectionID || saved[0].User.ID != "member-real" {
		t.Fatalf("saved connections = %+v (err=%v)", saved, err)
	}
}
