package server

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"

	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUIControlHTTPPlanReceiptRoundTrip(t *testing.T) {
	ws := httptest.NewServer(&mockWorkspaceAPI{files: map[string]string{
		"Workflow/test/workflow.json": `{"id":"wf-test","label":"Test","created_by":"user-a","access":{"owners":["user-a"]}}`,
	}})
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	api := &StreamingAPI{activeSessions: map[string]*ActiveSessionInfo{"s": {SessionID: "s", UserID: "user-a"}}}
	b := api.uiBroker()
	b.setScope("s", "Workflow/test")
	call := func(body map[string]interface{}) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := mux.SetURLVars(requestWithUserForSessionAccess("user-a"), map[string]string{"session_id": "s"})
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		w := httptest.NewRecorder()
		api.handleUIControl(w, r)
		return w
	}
	w := call(map[string]interface{}{"operation": "bind", "version": 1})
	if w.Code != 200 {
		t.Fatalf("bind: %d %s", w.Code, w.Body.String())
	}
	var binding map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	request := func(op string, extra map[string]interface{}) *httptest.ResponseRecorder {
		body := map[string]interface{}{"operation": op, "version": 1, "binding": binding["binding"], "token": binding["token"]}
		for k, v := range extra {
			body[k] = v
		}
		return call(body)
	}
	a, _, err := b.submit("s", "report", "open", "livekit-quality", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	w = request("sync", map[string]interface{}{"state": uiSnapshot{View: "report", Revision: 1, Visible: true}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), a.RequestID) {
		t.Fatalf("sync: %d %s", w.Code, w.Body.String())
	}
	w = request("ack", map[string]interface{}{"request_id": a.RequestID, "status": "applied", "state": uiSnapshot{View: "report", Target: "livekit-quality", Revision: 2, Visible: true}})
	if w.Code != 200 {
		t.Fatalf("ack: %d %s", w.Code, w.Body.String())
	}
	receipt, err := b.result("s", a.RequestID)
	if err != nil || receipt.Status != "applied" || !receipt.Visible {
		t.Fatalf("receipt: %+v %v", receipt, err)
	}
}

func TestUIControlHTTPRejectsForeignAndOwnerlessSessions(t *testing.T) {
	for _, owner := range []string{"other-user", ""} {
		api := &StreamingAPI{activeSessions: map[string]*ActiveSessionInfo{"s": {SessionID: "s", UserID: owner}}}
		r := mux.SetURLVars(requestWithUserForSessionAccess("user-a"), map[string]string{"session_id": "s"})
		w := httptest.NewRecorder()
		api.handleUIControl(w, r)
		if w.Code != 403 {
			t.Fatalf("owner %q: %d", owner, w.Code)
		}
	}
}

// A Crew's chat at the shared Crew/<id> root binds for a caller who may use the Crew; before the fix every
// such bind was refused with unsupported_surface. A caller the Crew is not shared with stays refused.
func TestUIControlHTTPRestoresCrewScopeAndAcceptsCrewViews(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	stubCrewLookups(t, map[string]string{"Crew/crew-1": "user-a"}, nil)
	api := &StreamingAPI{activeSessions: map[string]*ActiveSessionInfo{
		"work:project:crew-1":   {SessionID: "work:project:crew-1", UserID: "user-a", WorkspacePath: "Crew/crew-1"},
		"work:project:crew-1-b": {SessionID: "work:project:crew-1-b", UserID: "user-b", WorkspacePath: "Crew/crew-1"},
	}}
	call := func(user, session string, body map[string]interface{}) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := mux.SetURLVars(requestWithUserForSessionAccess(user), map[string]string{"session_id": session})
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		w := httptest.NewRecorder()
		api.handleUIControl(w, r)
		return w
	}

	w := call("user-a", "work:project:crew-1", map[string]interface{}{"operation": "bind", "version": 1})
	if w.Code != 200 {
		t.Fatalf("bind: %d %s", w.Code, w.Body.String())
	}
	var binding map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	if binding["workspace"] != "Crew/crew-1" {
		t.Fatalf("restored workspace = %#v", binding["workspace"])
	}

	a, _, err := api.uiBroker().submitForContract("work:project:crew-1", workUIControlContract, "report", "open", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	w = call("user-a", "work:project:crew-1", map[string]interface{}{
		"operation": "sync", "version": 1, "binding": binding["binding"], "token": binding["token"],
		"state": map[string]interface{}{"view": "report", "revision": 1, "visible": true},
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), a.RequestID) {
		t.Fatalf("memory sync: %d %s", w.Code, w.Body.String())
	}

	// user-b owns this chat session but the private Crew is not shared with them.
	w = call("user-b", "work:project:crew-1-b", map[string]interface{}{"operation": "bind", "version": 1})
	if w.Code != 403 || strings.TrimSpace(w.Body.String()) != "forbidden" {
		t.Fatalf("bind without Crew access: %d %s", w.Code, w.Body.String())
	}
}

// In someone else's Crew a Run person's screen shows only the chat and the dashboard (AGENTS.md, one company per
// server): their bound page lists only the dashboard and their agent's open of Files is refused; the owner gets Files.
func TestUIControlEveryoneGetsOnlyTheDashboard(t *testing.T) {
	withMemoryUserDirectory(t, `{"users":[{"id":"user-a","username":"user-a","products":["work"]},{"id":"user-c","username":"user-c","products":["work"]}]}`)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	stubCrewLookups(t, map[string]string{"Crew/crew-1": "user-a"}, nil)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "crew-1", OwnerID: "user-a", ProjectID: "crew-1-id", Shared: true}); err != nil {
		t.Fatal(err)
	}
	shareCrewUsersForTest(t, "Crew/crew-1", "user-c")
	api := &StreamingAPI{activeSessions: map[string]*ActiveSessionInfo{
		"work:project:crew-1":   {SessionID: "work:project:crew-1", UserID: "user-a", WorkspacePath: "Crew/crew-1"},
		"work:project:crew-1-c": {SessionID: "work:project:crew-1-c", UserID: "user-c", WorkspacePath: "Crew/crew-1"},
	}}
	bindViews := func(user, session string) []string {
		t.Helper()
		r := mux.SetURLVars(requestWithUserForSessionAccess(user), map[string]string{"session_id": session})
		r.Body = io.NopCloser(strings.NewReader(`{"operation":"bind","version":1}`))
		w := httptest.NewRecorder()
		api.handleUIControl(w, r)
		var out struct {
			Contract uiContract `json:"contract"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s bind: %d %s", user, w.Code, w.Body.String())
		}
		return uiContractViewIDs(out.Contract)
	}
	if got := bindViews("user-c", "work:project:crew-1-c"); strings.Join(got, ",") != "report" {
		t.Fatalf("Run person's page views = %v, want only report", got)
	}
	if got := strings.Join(bindViews("user-a", "work:project:crew-1"), ","); got != "report" {
		t.Fatalf("owner's page views = %s, want only report", got)
	}

	reg := &recordingRegistrar{}
	if err := api.registerOpenWorkWorkspaceViewTool(reg, "user-c", "work:project:crew-1-c", "Crew/crew-1", false); err != nil {
		t.Fatal(err)
	}
	out, _ := reg.tools["perform_ui_action"].exec(context.Background(), map[string]interface{}{"view": "files", "action": "open"})
	if !strings.Contains(out, `"code":"unsupported_view"`) {
		t.Fatalf("Run person's agent opened Files: %s", out)
	}
	if err := validateUIActionForContract(projectUIControlContract("Crew/crew-1", true), "files", "open", ""); err == nil {
		t.Fatal("owner's agent may open Files; only the Dashboard is offered")
	}
}

func TestUIControlHTTPDoesNotRestoreAutomatedCrewScope(t *testing.T) {
	api := &StreamingAPI{activeSessions: map[string]*ActiveSessionInfo{
		"work:project:crew-1": {
			SessionID: "work:project:crew-1", UserID: "user-a",
			WorkspacePath: "Chats/Work/projects/crew-1", TriggeredBy: "cron",
		},
	}}
	raw, _ := json.Marshal(map[string]interface{}{"operation": "bind", "version": 1})
	r := mux.SetURLVars(requestWithUserForSessionAccess("user-a"), map[string]string{"session_id": "work:project:crew-1"})
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	w := httptest.NewRecorder()
	api.handleUIControl(w, r)
	if w.Code != 409 || strings.TrimSpace(w.Body.String()) != "unsupported_surface" {
		t.Fatalf("automated Crew bind: %d %s", w.Code, w.Body.String())
	}
}

func TestUIControlScopeChangeInvalidatesBindings(t *testing.T) {
	b, c := boundUI(t)
	b.setScope(c.session, "Workflow/first")
	a, _, _ := b.submit(c.session, "report", "open", "", "", nil)
	b.setScope(c.session, "Workflow/second")
	if _, err := b.syncClient(c.session, c.id, c.token, uiSnapshot{}); err == nil {
		t.Fatal("old workspace binding survived")
	}
	r, _ := b.result(c.session, a.RequestID)
	if r.Status != "cancelled" {
		t.Fatal(r)
	}
}

func boundUI(t *testing.T) (*uiControlBroker, *uiBinding) {
	t.Helper()
	b := newUIControlBroker()
	c, err := b.bind("session-a")
	if err != nil {
		t.Fatal(err)
	}
	return b, c
}

// Owner, 3 Nov: Goals and Flows offer only the Dashboard, with open and refresh.
func TestUIControlOnlyAdvertisesActualActions(t *testing.T) {
	if len(uiControlContract.Views) != 1 || uiControlContract.Views[0].ID != "report" {
		t.Fatalf("Goal UI views = %v, want only report", uiContractViewIDs(uiControlContract))
	}
	for _, action := range []string{"open", "refresh"} {
		if err := validateUIAction("report", action, ""); err != nil {
			t.Fatalf("report %s: %v", action, err)
		}
	}
	if validateUIAction("report", "delete", "") == nil {
		t.Fatal("mutation advertised")
	}
	for _, view := range []string{"flow", "files", "identity", "notify"} {
		if validateUIAction(view, "open", "") == nil {
			t.Fatalf("%s is still offered", view)
		}
	}
}

func TestUIControlDisconnectedAndAmbiguousClients(t *testing.T) {
	b := newUIControlBroker()
	if _, _, err := b.submit("session-a", "report", "open", "", "", nil); err == nil || err.Error() != "browser_disconnected" {
		t.Fatal(err)
	}
	_, _ = b.bind("session-a")
	second, _ := b.bind("session-a")
	if _, _, err := b.submit("session-a", "report", "open", "", "", nil); err == nil || err.Error() != "ambiguous_client" {
		t.Fatal(err)
	}
	// The chat open in several tabs (PLAT-664): the visible one is the one in use.
	if _, err := b.syncClient("session-a", second.id, second.token, uiSnapshot{View: "report", Visible: true}); err != nil {
		t.Fatal(err)
	}
	a, _, err := b.submit("session-a", "report", "open", "", "", nil)
	if err != nil || a.binding != second.id {
		t.Fatalf("action went to %q, %v; want the visible tab %q", a.binding, err, second.id)
	}
}
func TestUIControlDeduplicationAndReceiptIsolation(t *testing.T) {
	b, c := boundUI(t)
	a, fresh, err := b.submit(c.session, "report", "refresh", "", "same", nil)
	if err != nil || !fresh {
		t.Fatal(err)
	}
	duplicate, fresh, err := b.submit(c.session, "report", "refresh", "", "same", nil)
	if err != nil || fresh || duplicate.RequestID != a.RequestID {
		t.Fatal("not idempotent")
	}
	if _, _, err := b.submit(c.session, "report", "open", "", "same", nil); err == nil {
		t.Fatal("key reused for different action")
	}
	if _, err := b.result("other-session", a.RequestID); err == nil {
		t.Fatal("cross-session result")
	}
	state := uiSnapshot{View: "report", Revision: 1, Visible: true}
	if _, err := b.syncClient("other-session", c.id, c.token, state); err == nil {
		t.Fatal("cross-session claim")
	}
	if _, err := b.syncClient(c.session, c.id, "wrong-token", state); err == nil {
		t.Fatal("unauthenticated claim")
	}
	if err := b.ack(c.session, c.id, c.token, a.RequestID, "applied", "", state); err == nil {
		t.Fatal("ack before claim")
	}
	commands, err := b.syncClient(c.session, c.id, c.token, state)
	if err != nil || len(commands) != 1 {
		t.Fatal(err, len(commands))
	}
	commands, _ = b.syncClient(c.session, c.id, c.token, state)
	if len(commands) != 0 {
		t.Fatal("duplicate claim on reconnect")
	}
	if err := b.ack(c.session, c.id, c.token, a.RequestID, "applied", "", state); err != nil {
		t.Fatal(err)
	}
	result, _ := b.result(c.session, a.RequestID)
	if result.Status != "applied" || !result.Visible {
		t.Fatal(result)
	}
	duplicate, _, _ = b.submit(c.session, "report", "refresh", "", "same", nil)
	if duplicate.Status != "applied" {
		t.Fatal("completed retry executed")
	}
}
func TestUIControlRevisionAndLeaseExpiry(t *testing.T) {
	b, c := boundUI(t)
	now := time.Now()
	b.now = func() time.Time { return now }
	_, _ = b.syncClient(c.session, c.id, c.token, uiSnapshot{View: "report", Revision: 2})
	old := int64(1)
	if _, _, err := b.submit(c.session, "report", "open", "", "", &old); err == nil || err.Error() != "stale_state" {
		t.Fatal(err)
	}
	current := int64(2)
	a, _, _ := b.submit(c.session, "report", "open", "", "", &current)
	commands, err := b.syncClient(c.session, c.id, c.token, uiSnapshot{View: "report", Revision: 3})
	if err != nil || len(commands) != 0 {
		t.Fatal(err)
	}
	r, _ := b.result(c.session, a.RequestID)
	if r.Code != "stale_state" {
		t.Fatal(r)
	}
	a, _, _ = b.submit(c.session, "report", "open", "", "", nil)
	now = now.Add(11 * time.Second)
	r, _ = b.result(c.session, a.RequestID)
	if r.Status != "expired" || r.Visible {
		t.Fatal(r)
	}
	now = now.Add(10 * time.Minute)
	if _, err := b.result(c.session, a.RequestID); err == nil {
		t.Fatal("unbounded retention")
	}
	now = now.Add(uiControlBindingLease)
	if _, err := b.snapshot(c.session); err == nil {
		t.Fatal("expired browser")
	}
}
func TestUIControlUnbindCancelsWithoutReplay(t *testing.T) {
	b, c := boundUI(t)
	a, _, _ := b.submit(c.session, "report", "open", "", "", nil)
	if err := b.unbind(c.session, c.id, c.token); err != nil {
		t.Fatal(err)
	}
	r, _ := b.result(c.session, a.RequestID)
	if r.Status != "cancelled" {
		t.Fatal(r)
	}
	newClient, _ := b.bind(c.session)
	commands, _ := b.syncClient(c.session, newClient.id, newClient.token, uiSnapshot{})
	if len(commands) != 0 {
		t.Fatal("replayed old binding")
	}
}
func TestUIControlStateIsBoundedAndRedacted(t *testing.T) {
	b, c := boundUI(t)
	if _, err := b.syncClient(c.session, c.id, c.token, uiSnapshot{View: "SECRET_VALUE"}); err == nil {
		t.Fatal("unbounded state")
	}
	a, _, _ := b.submit(c.session, "secrets", "open", "", "", nil)
	text := uiJSON(a)
	if strings.Contains(text, c.token) || strings.Contains(text, c.id) || strings.Contains(text, c.session) {
		t.Fatal("private binding leaked")
	}
}

// PLAT-434: a project under _users/<id>/ (every multi-user server) got the
// workflow contract, so the Code page's views were refused as invalid_state
// and the agent saw "browser disconnected".
func TestUIContractForScopeIgnoresUserPrefix(t *testing.T) {
	for _, scope := range []string{"Chats/Code/projects/hi", "_users/manish/Chats/Code/projects/hi"} {
		if !validUIViewForContract(uiContractForScope(scope), "report") {
			t.Errorf("%s: a Code project must accept the Dashboard", scope)
		}
	}
	for _, scope := range []string{"Chats/Work/projects/site", "_users/manish/Chats/Work/projects/site"} {
		if !validUIViewForContract(uiContractForScope(scope), "report") {
			t.Errorf("%s: a Crew project must accept the Dashboard", scope)
		}
	}
}

// PLAT-434: the Code page reports the tab it shows. Terminal, Plan and Suggestions are not views the agent can open, but a page showing one must still register
// (it was refused as invalid_state, so the agent saw "browser_disconnected").
func TestObservedUIViewIsAcceptedEvenWhenTheAgentCannotOpenIt(t *testing.T) {
	for _, view := range []string{"", "report", "shell", "plan", "suggestions", "execution-logs"} {
		if !validObservedUIView(view) {
			t.Errorf("view %q must be accepted as an observation", view)
		}
	}
	for _, view := range []string{"../x", "Shell", "a b", "x;y", "9lives", strings.Repeat("a", 33), "<script>"} {
		if validObservedUIView(view) {
			t.Errorf("view %q is not a well-formed view name", view)
		}
	}
	// Opening is still limited to the contract: the Code contract has no terminal view to open.
	if validUIViewForContract(uiContractForScope("_users/manish/Chats/Code/projects/hi"), "shell") {
		t.Error("an action must not be able to open a view the contract does not list")
	}
}

// A tab whose chat SSE dropped waited up to 5 minutes for its backup sync to
// pick up a queued view action. Submitting also wakes the owner's tabs over
// the live feed, and the notice never reaches another user's stream.
func TestPerformUIActionWakesOwnerThroughLiveFeed(t *testing.T) {
	api := &StreamingAPI{activeSessions: map[string]*ActiveSessionInfo{"s-live": {SessionID: "s-live", UserID: "user-a"}}}
	b := api.uiBroker()
	b.setScope("s-live", "Workflow/test")
	if _, err := b.bind("s-live"); err != nil {
		t.Fatal(err)
	}
	sub := livefeed.Default.Subscribe()
	defer livefeed.Default.Unsubscribe(sub)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := api.performUIAction(ctx, "s-live", "Workflow/test", map[string]interface{}{"view": "report", "action": "open"}); err != nil {
		t.Fatal(err)
	}
	notices, _ := sub.Drain()
	var wake *livefeed.Notice
	for i, n := range notices {
		if n.Kind == livefeed.UIControl && n.Session == "s-live" {
			wake = &notices[i]
		}
	}
	if wake == nil {
		t.Fatalf("no ui_control notice for the session: %+v", notices)
	}
	if !liveFeedNoticeForUser(*wake, &UserClaims{UserID: "user-a"}) || liveFeedNoticeForUser(*wake, &UserClaims{UserID: "user-b"}) || liveFeedNoticeForUser(*wake, nil) {
		t.Fatal("ui_control notice must reach only the session owner")
	}
	if raw, _ := json.Marshal(wake); strings.Contains(string(raw), "user-a") || strings.Contains(string(raw), "flow") {
		t.Fatalf("notice leaks owner or action data: %s", raw)
	}
}

func TestUIControlScopesAreEvictedNotRefused(t *testing.T) {
	b := newUIControlBroker()
	now := time.Unix(1_000_000, 0)
	b.now = func() time.Time { return now }
	b.setScope("bound", "Workflow/a")
	bound, err := b.bind("bound")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < uiControlScopeSoftCap+1; i++ {
		now = now.Add(time.Second)
		b.setScope(fmt.Sprintf("chat-%d", i), "Workflow/a")
	}
	if b.scope("chat-4096") == "" {
		t.Fatal("a new chat past the cap got no scope")
	}
	if b.scope("chat-0") != "" {
		t.Fatal("oldest idle scope was kept at the cap")
	}
	now = now.Add(uiControlScopeIdle + time.Minute)
	b.mu.Lock()
	b.bindings[bound.id].seen = now
	b.prune()
	b.mu.Unlock()
	if b.scope("chat-4000") != "" || b.scope("bound") == "" {
		t.Fatal("idle unbound scope kept, or a bound scope dropped")
	}
}

func TestUIControlPairedMacReturnsUnsupportedSurface(t *testing.T) {
	api := &StreamingAPI{}
	session := pairedMacSessionPrefix + "proj.conv-1"
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+session+"/ui-control", strings.NewReader(`{"operation":"bind","version":1}`))
	req = mux.SetURLVars(req, map[string]string{"session_id": session})
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "user-a", Username: "user-a"}))
	rec := httptest.NewRecorder()
	api.handleUIControl(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != "unsupported_surface" {
		t.Fatalf("body = %q, want unsupported_surface", got)
	}
}

func TestDesktopProxyUIControlPathClassifier(t *testing.T) {
	if !isDesktopProxyUIControlPath("/api/sessions/paired-mac-abc/ui-control") {
		t.Fatal("expected ui-control session path to match")
	}
	if isDesktopProxyUIControlPath("/api/sessions/abc/events") || isDesktopProxyUIControlPath("/api/crews/p/panel") {
		t.Fatal("unexpected non-ui-control match")
	}
}

func TestDesktopProxyUIControlBoundedTimeoutAndNoCacheWipe(t *testing.T) {
	prevTimeout := desktopProxyUIControlTimeout
	desktopProxyUIControlTimeout = 120 * time.Millisecond
	t.Cleanup(func() { desktopProxyUIControlTimeout = prevTimeout })

	prevSecret, prevHost, prevSocketKey := desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey
	desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = "test-desktop-secret", "localhost:8000", nil
	t.Cleanup(func() {
		desktopBootstrapSecret, desktopBootstrapHost, desktopSocketKey = prevSecret, prevHost, prevSocketKey
	})

	resetDesktopAgentNetworkCacheForTest()
	t.Cleanup(resetDesktopAgentNetworkCacheForTest)

	// Stalled upstream simulates a hung server/Wi-Fi drop.
	release := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		stalled.Close()
	}()

	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	t.Setenv("AGENTWORKS_LOCAL_MODE", "true")
	owner := "user-a"
	conn := desktopConnection{
		ID:     "conn-ui-timeout",
		Name:   "srv",
		Server: stalled.URL,
		Token:  "tok",
		User:   UserInfo{ID: owner},
	}
	if err := writeDesktopConnections(owner, []desktopConnection{conn}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	// Seed desktopAgentNetworkCache to verify ui-control POST does NOT wipe it.
	cacheKey := owner + "\x00" + conn.ID + "\x00" + conn.Server + "\x00" + owner
	desktopAgentNetworkCache.Lock()
	desktopAgentNetworkCache.entries[cacheKey] = desktopAgentNetworkCacheEntry{
		owner:      owner,
		connID:     conn.ID,
		rows:       []map[string]interface{}{{"id": "agent:1"}},
		freshUntil: time.Now().Add(time.Minute),
		staleUntil: time.Now().Add(5 * time.Minute),
		errUntil:   time.Now().Add(5 * time.Minute),
	}
	desktopAgentNetworkCache.Unlock()

	api := &StreamingAPI{}
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8000/api/connections/"+conn.ID+"/api/sessions/s1/ui-control", strings.NewReader(`{"operation":"bind","version":1}`))
	req.Host = "localhost:8000"
	req.Header.Set("Authorization", "Bearer local-session")
	req.Header.Set("X-AgentWorks-Desktop", "test-desktop-secret")
	req = mux.SetURLVars(req, map[string]string{"connection": conn.ID, "path": "api/sessions/s1/ui-control"})
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: owner}))
	rec := httptest.NewRecorder()

	started := time.Now()
	api.handleDesktopConnectionProxy(rec, req)
	elapsed := time.Since(started)

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d body=%s, want 504", rec.Code, rec.Body.String())
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("ui-control proxy took %v, want bounded timeout ~120ms", elapsed)
	}
	desktopAgentNetworkCache.Lock()
	_, stillCached := desktopAgentNetworkCache.entries[cacheKey]
	desktopAgentNetworkCache.Unlock()
	if !stillCached {
		t.Fatal("ui-control POST must not wipe desktopAgentNetworkCache")
	}
}
