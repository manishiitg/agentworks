package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

func TestAgentWakeEventsRespectAccountAndSenderAccess(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AUTH_SECRET", "wake-fixture-secret")
	store, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/external/v1/call", env.api.handleExternalCall)
	mux.HandleFunc("/api/external/v1/agents/events", env.api.handleAgentEvents)
	mux.HandleFunc("/api/external/v1/agents/attachment", env.api.handleAgentAttachment)
	srv := httptest.NewServer(AuthMiddleware(mux))
	defer srv.Close()
	t.Setenv("PUBLIC_URL", srv.URL)
	issue := func(user string) (*agentworksclient.Client, string, string) {
		t.Helper()
		device, verification, e := store.CreateCLIDevice(context.Background(), "crews:run", "workflows:read", "runs:execute")
		if e != nil {
			t.Fatal(e)
		}
		if e = store.DecideCLIDevice(context.Background(), verification, &UserClaims{UserID: user, Username: user}, true); e != nil {
			t.Fatal(e)
		}
		grant, token, _, e := store.PollCLIDevice(context.Background(), device, srv.URL+"/api/external/v1")
		if e != nil {
			t.Fatal(e)
		}
		c, e := agentworksclient.New(srv.URL, token)
		if e != nil {
			t.Fatal(e)
		}
		return c, mcpOAuthTokenForGrant(grant).ID, token
	}
	call := func(c *agentworksclient.Client, args map[string]any) map[string]any {
		t.Helper()
		raw, e := c.Call(context.Background(), "messages", args)
		if e != nil {
			t.Fatal(e)
		}
		var out map[string]any
		if e = json.Unmarshal(raw, &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	owner, _, _ := issue("owner")
	_, connection, token := issue("owner") // Fresh parent has no old per-name grants.
	other, _, _ := issue("other")
	for _, name := range []string{"dormant", "source"} {
		call(owner, map[string]any{"action": "register", "agent_name": name})
	}
	for _, name := range []string{"private-destination", "private-source"} {
		call(other, map[string]any{"action": "register", "agent_name": name})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attachment, err := owner.AttachAgent(ctx, agentworksclient.AgentAttachmentOptions{AgentName: "dormant", Provider: "codex", SessionID: "saved-native-session"})
	if err != nil {
		t.Fatal(err)
	}
	childConfig, err := owner.CreateAgentConnection(ctx, "dormant")
	if err != nil {
		t.Fatal(err)
	}
	child, err := agentworksclient.New(srv.URL, childConfig.Token)
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce an old lifecycle detach: the saved child is still authorized,
	// while the current parent is a new sign-in and the name has no lease.
	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/external/v1/agents/attachment", strings.NewReader(`{"action":"detach","agent_name":"dormant","attachment_id":"`+attachment.ID+`"}`))
	request.Header.Set("Authorization", "Bearer "+childConfig.Token)
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != 200 {
		t.Fatalf("lifecycle detach: %v %v", response, err)
	}
	response.Body.Close()
	// None of these same-account names may borrow authority from a fresh login.
	for _, blocked := range []string{"revoked-child", "revoked-parent", "removed-child-grant"} {
		prior, parent, _ := issue("owner")
		registered := call(prior, map[string]any{"action": "register", "agent_name": blocked})
		cfg, e := prior.CreateAgentConnection(ctx, blocked)
		if e != nil {
			t.Fatal(e)
		}
		var family string
		if e = store.db.QueryRow(`SELECT family_id FROM tokens WHERE hash=?`, mcpOAuthHash(cfg.Token)).Scan(&family); e != nil {
			t.Fatal(e)
		}
		switch blocked {
		case "revoked-child":
			e = store.RevokeFamily(ctx, family, "owner")
		case "revoked-parent":
			e = store.RevokeFamily(ctx, strings.TrimPrefix(parent, "oauth-"), "owner")
		case "removed-child-grant":
			agentMessageMu.Lock()
			s, readErr := readAgentMessageStore(ctx)
			if readErr == nil {
				for i := range s.Agents {
					if s.Agents[i].ID == registered["agent_id"] {
						s.Agents[i].Connections = slices.DeleteFunc(s.Agents[i].Connections, func(id string) bool { return id == "oauth-"+family })
					}
				}
				readErr = saveAgentMessageStore(ctx, s)
			}
			agentMessageMu.Unlock()
			e = readErr
		}
		if e != nil {
			t.Fatal(e)
		}
		call(owner, map[string]any{"action": "send", "agent_name": "source", "target": "agent:" + blocked, "message": "must remain stored", "submission_id": blocked})
	}
	boundCtx, stopBound := context.WithTimeout(ctx, time.Second)
	defer stopBound()
	err = child.StreamAgentWakeHints(boundCtx, func(agentworksclient.AgentLiveMessage) error {
		t.Fatal("bound chat read an account stream")
		return nil
	})
	var apiError *agentworksclient.APIError
	if !errors.As(err, &apiError) || apiError.Status != 403 {
		t.Fatalf("bound connection: %v", err)
	}
	request, _ = http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/external/v1/agents/events", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	if cc := response.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") || !strings.Contains(cc, "no-transform") {
		t.Fatalf("expected no-store, no-transform Cache-Control for SSE through tunnels/proxies, got %q", cc)
	}
	scanner := bufio.NewScanner(response.Body)
	if !scanner.Scan() || !strings.Contains(scanner.Text(), `"connected"`) {
		t.Fatal("no account connection frame")
	}
	frames := make(chan map[string]any, 8)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				var frame map[string]any
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame) == nil {
					frames <- frame
				}
			}
		}
	}()
	call(other, map[string]any{"action": "send", "agent_name": "private-source", "target": "agent:private-destination", "message": "other person's private body", "submission_id": "foreign-private"})
	select {
	case frame := <-frames:
		t.Fatalf("other account mail emitted metadata: %v", frame)
	case <-time.After(100 * time.Millisecond):
	}
	call(owner, map[string]any{"action": "send", "agent_name": "source", "target": "agent:dormant", "message": "permitted private body", "submission_id": "own-wake"})
	select {
	case frame := <-frames:
		if len(frame) != 4 || frame["type"] != "inbox_changed" || frame["agent_id"] != attachment.AgentID || frame["attachment_id"] != nil || frame["sequence"].(float64) <= 0 {
			t.Fatalf("wrong or excess wake metadata: %v", frame)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no permitted wake")
	}
	// PLAT-856-418: hint positions are advisory. A recipient revoked after
	// receiving a hint must get neither a body nor a later hint; keep the allowed
	// body read first so this cannot pass because of an unavailable fixture.
	permitted, e := child.Call(ctx, "messages", map[string]any{"action": "read", "agent_name": "dormant"})
	if e != nil || !strings.Contains(string(permitted), "permitted private body") {
		t.Fatalf("allowed body read: %s %v", permitted, e)
	}
	var childFamily string
	if e = store.db.QueryRow(`SELECT family_id FROM tokens WHERE hash=?`, mcpOAuthHash(childConfig.Token)).Scan(&childFamily); e != nil {
		t.Fatal(e)
	}
	if e = store.RevokeFamily(ctx, childFamily, "owner"); e != nil {
		t.Fatal(e)
	}
	refused, e := child.Call(ctx, "messages", map[string]any{"action": "read", "agent_name": "dormant"})
	apiError = nil
	if !errors.As(e, &apiError) || (apiError.Status != 401 && apiError.Status != 403) || strings.Contains(string(refused), "permitted private body") {
		t.Fatalf("revoked recipient body: %s %v", refused, e)
	}
	call(owner, map[string]any{"action": "send", "agent_name": "source", "target": "agent:dormant", "message": "must stay inaccessible", "submission_id": "revoked-after-hint"})
	select {
	case frame := <-frames:
		t.Fatalf("revoked recipient got a new hint: %v", frame)
	case <-time.After(100 * time.Millisecond):
	}
	if err = store.RevokeFamily(ctx, strings.TrimPrefix(connection, "oauth-"), "owner"); err != nil {
		t.Fatal(err)
	}
	notifyAgentLiveChanged()
	select {
	case frame := <-frames:
		if frame["type"] != "login_changed" {
			t.Fatalf("revoked stream still released metadata: %v", frame)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("revoked account stream remained open")
	}
	cancel()
	response.Body.Close()
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("account reader did not stop")
	}
}

// #5194: an attached Claude Code session that a helper's login-level wake stream can reopen listed as Offline
// ("messages wait") and asks got waiting_offline, although the wake delivered live seconds later.
func TestAgentWakeStreamMakesWakeableChatReachable(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AUTH_SECRET", "wake-fixture-secret")
	store, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/external/v1/call", env.api.handleExternalCall)
	mux.HandleFunc("/api/external/v1/agents/events", env.api.handleAgentEvents)
	mux.HandleFunc("/api/external/v1/agents/attachment", env.api.handleAgentAttachment)
	srv := httptest.NewServer(AuthMiddleware(mux))
	defer srv.Close()
	t.Setenv("PUBLIC_URL", srv.URL)
	device, verification, err := store.CreateCLIDevice(context.Background(), "crews:run", "workflows:read", "runs:execute")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.DecideCLIDevice(context.Background(), verification, &UserClaims{UserID: "owner", Username: "owner"}, true); err != nil {
		t.Fatal(err)
	}
	_, token, _, err := store.PollCLIDevice(context.Background(), device, srv.URL+"/api/external/v1")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := agentworksclient.New(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err = owner.Call(ctx, "messages", map[string]any{"action": "register", "agent_name": "claude-chat"}); err != nil {
		t.Fatal(err)
	}
	attachment, err := owner.AttachAgent(ctx, agentworksclient.AgentAttachmentOptions{AgentName: "claude-chat", Provider: "claude", SessionID: "saved-claude-session"})
	if err != nil {
		t.Fatal(err)
	}
	agentMessageMu.Lock()
	s, err := readAgentMessageStore(ctx)
	if err == nil {
		for i := range s.Agents {
			if s.Agents[i].ID == attachment.AgentID && s.Agents[i].Attachment != nil {
				s.Agents[i].Attachment.DeliveryRoute = "claude_session"
			}
		}
		err = saveAgentMessageStore(ctx, s)
	}
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	reachable := func() bool {
		a, e := namedAgentByID(ctx, "owner", attachment.AgentID)
		return e == nil && namedAgentOnline(a) && agentDeliveryMode(a) == "live"
	}
	if reachable() {
		t.Fatal("reachable before any wake stream is open")
	}
	streamCtx, closeStream := context.WithCancel(ctx)
	request, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/api/external/v1/agents/events", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != 200 {
		t.Fatalf("wake stream: %v %v", response, err)
	}
	defer response.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for !reachable() {
		if time.Now().After(deadline) {
			t.Fatal("wakeable chat still Offline while its login's wake stream is open")
		}
		time.Sleep(20 * time.Millisecond)
	}
	closeStream()
	deadline = time.Now().Add(3 * time.Second)
	for reachable() {
		if time.Now().After(deadline) {
			t.Fatal("chat stayed reachable after the wake stream closed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// #5327: batched per-scan OAuth family preload must match LiveFamily semantics for live
// root/child grants and immediately reject revoked children, revoked parents, and missing families.
func TestWakePreloadMatchesLiveFamilyAndRejectsRevoked(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AUTH_SECRET", "wake-fixture-secret")
	store, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/external/v1/call", env.api.handleExternalCall)
	mux.HandleFunc("/api/external/v1/agents/attachment", env.api.handleAgentAttachment)
	srv := httptest.NewServer(AuthMiddleware(mux))
	defer srv.Close()
	t.Setenv("PUBLIC_URL", srv.URL)

	issue := func(user string) (*agentworksclient.Client, mcpOAuthGrant) {
		t.Helper()
		device, verification, e := store.CreateCLIDevice(context.Background(), "crews:run", "workflows:read", "runs:execute")
		if e != nil {
			t.Fatal(e)
		}
		if e = store.DecideCLIDevice(context.Background(), verification, &UserClaims{UserID: user, Username: user}, true); e != nil {
			t.Fatal(e)
		}
		grant, token, _, e := store.PollCLIDevice(context.Background(), device, srv.URL+"/api/external/v1")
		if e != nil {
			t.Fatal(e)
		}
		c, e := agentworksclient.New(srv.URL, token)
		if e != nil {
			t.Fatal(e)
		}
		return c, grant
	}

	ctx := context.Background()
	owner, parentGrant := issue("owner")
	other, _ := issue("other")
	for _, name := range []string{"alpha", "beta"} {
		if _, err := owner.Call(ctx, "messages", map[string]any{"action": "register", "agent_name": name}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := other.Call(ctx, "messages", map[string]any{"action": "register", "agent_name": "gamma"}); err != nil {
		t.Fatal(err)
	}
	connAlpha, err := owner.CreateAgentConnection(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	connBeta, err := owner.CreateAgentConnection(ctx, "beta")
	if err != nil {
		t.Fatal(err)
	}
	connOther, err := other.CreateAgentConnection(ctx, "gamma")
	if err != nil {
		t.Fatal(err)
	}
	alphaGrant, err := store.Authenticate(ctx, connAlpha.Token)
	if err != nil {
		t.Fatal(err)
	}
	betaGrant, err := store.Authenticate(ctx, connBeta.Token)
	if err != nil {
		t.Fatal(err)
	}
	otherGrant, err := store.Authenticate(ctx, connOther.Token)
	if err != nil {
		t.Fatal(err)
	}

	live, err := agentMessageConnectionClaims(ctx, "oauth-"+parentGrant.FamilyID)
	if err != nil {
		t.Fatal(err)
	}
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	findAgent := func(name string) namedMessageAgent {
		t.Helper()
		for _, a := range s.Agents {
			if a.Name == name {
				return a
			}
		}
		t.Fatalf("missing agent %s", name)
		return namedMessageAgent{}
	}
	agentA := findAgent("alpha")
	agentA.Attachment = &namedAgentAttachment{ID: "att-a", DeliveryRoute: "codex_desktop", ConnectionID: "oauth-" + alphaGrant.FamilyID}
	agentB := findAgent("beta")
	agentB.Attachment = &namedAgentAttachment{ID: "att-b", DeliveryRoute: "claude_session", ConnectionID: "oauth-" + betaGrant.FamilyID}

	// 1. Both live child connections match single-lookup agentWakeReceiver.
	lookups := preloadWakeConnectionLookups(ctx, "owner", true, false)
	if !lookups.oauthPreloaded {
		t.Fatal("expected oauthPreloaded=true")
	}
	if got := agentWakeReceiverIn(ctx, live, agentA, lookups); got == nil || got.AccessToken.BoundAgentID != agentA.ID {
		t.Fatalf("alpha preload receiver = %+v, want bound to %s", got, agentA.ID)
	}
	if got := agentWakeReceiverIn(ctx, live, agentB, lookups); got == nil || got.AccessToken.BoundAgentID != agentB.ID {
		t.Fatalf("beta preload receiver = %+v, want bound to %s", got, agentB.ID)
	}
	if _, err := lookups.claims(ctx, "oauth-missing-family"); err == nil {
		t.Fatal("expected missing oauth family to fail")
	}
	if _, err := lookups.claims(ctx, "oauth-"+otherGrant.FamilyID); err == nil {
		t.Fatal("expected another user's oauth family to be excluded from owner preload")
	}

	// 2. Revoking child beta takes effect on the next scan while alpha stays live.
	if err := store.RevokeFamily(ctx, betaGrant.FamilyID, "owner"); err != nil {
		t.Fatal(err)
	}
	lookups = preloadWakeConnectionLookups(ctx, "owner", true, false)
	if got := agentWakeReceiverIn(ctx, live, agentB, lookups); got != nil {
		t.Fatalf("revoked beta still accepted: %+v", got)
	}
	if got := agentWakeReceiverIn(ctx, live, agentA, lookups); got == nil {
		t.Fatal("live alpha dropped when sibling beta was revoked")
	}

	// 3. Revoking the parent login immediately invalidates child alpha too.
	if err := store.RevokeFamily(ctx, parentGrant.FamilyID, "owner"); err != nil {
		t.Fatal(err)
	}
	lookups = preloadWakeConnectionLookups(ctx, "owner", true, false)
	if got := agentWakeReceiverIn(ctx, live, agentA, lookups); got != nil {
		t.Fatalf("child alpha accepted after parent revocation: %+v", got)
	}
}

func TestAgentWakeEventsScopedLookupIdleHeartbeatAndUserIsolation(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AUTH_SECRET", "wake-scoped-secret")
	prevHeartbeat := agentWakeHeartbeatInterval
	agentWakeHeartbeatInterval = 25 * time.Millisecond
	t.Cleanup(func() { agentWakeHeartbeatInterval = prevHeartbeat })

	store, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/external/v1/call", env.api.handleExternalCall)
	mux.HandleFunc("/api/external/v1/agents/events", env.api.handleAgentEvents)
	mux.HandleFunc("/api/external/v1/agents/attachment", env.api.handleAgentAttachment)
	srv := httptest.NewServer(AuthMiddleware(mux))
	defer srv.Close()
	t.Setenv("PUBLIC_URL", srv.URL)

	ctx := context.Background()
	issue := func(user string) (*agentworksclient.Client, mcpOAuthGrant, string) {
		t.Helper()
		device, verification, e := store.CreateCLIDevice(ctx, "crews:run", "workflows:read", "runs:execute")
		if e != nil {
			t.Fatal(e)
		}
		if e = store.DecideCLIDevice(ctx, verification, &UserClaims{UserID: user, Username: user}, true); e != nil {
			t.Fatal(e)
		}
		grant, token, _, e := store.PollCLIDevice(ctx, device, srv.URL+"/api/external/v1")
		if e != nil {
			t.Fatal(e)
		}
		c, e := agentworksclient.New(srv.URL, token)
		if e != nil {
			t.Fatal(e)
		}
		return c, grant, token
	}
	call := func(c *agentworksclient.Client, args map[string]any) {
		t.Helper()
		if _, e := c.Call(ctx, "messages", args); e != nil {
			t.Fatal(e)
		}
	}

	owner, parentGrant, ownerToken := issue("owner")
	other, otherGrant, _ := issue("other")
	call(owner, map[string]any{"action": "register", "agent_name": "alpha"})
	call(owner, map[string]any{"action": "register", "agent_name": "beta"})
	call(other, map[string]any{"action": "register", "agent_name": "gamma"})

	alphaCfg, err := owner.CreateAgentConnection(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	betaCfg, err := owner.CreateAgentConnection(ctx, "beta")
	if err != nil {
		t.Fatal(err)
	}
	alphaGrant, err := store.Authenticate(ctx, alphaCfg.Token)
	if err != nil {
		t.Fatal(err)
	}
	betaGrant, err := store.Authenticate(ctx, betaCfg.Token)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Scoped lookup loads only requested families, excludes unrequested sibling and other users, and skips empty slices.
	empty := preloadWakeConnectionLookupsForFamilies(ctx, "owner", []string{}, false)
	if empty.oauthPreloaded || len(empty.byID) != 0 {
		t.Fatalf("empty family list must skip oauth preload: preloaded=%v byID=%d", empty.oauthPreloaded, len(empty.byID))
	}
	scoped := preloadWakeConnectionLookupsForFamilies(ctx, "owner", []string{alphaGrant.FamilyID}, false)
	if !scoped.oauthPreloaded {
		t.Fatal("expected scoped oauthPreloaded=true")
	}
	if _, ok := scoped.byID["oauth-"+alphaGrant.FamilyID]; !ok {
		t.Fatal("expected alpha family in scoped preload")
	}
	if _, ok := scoped.byID["oauth-"+betaGrant.FamilyID]; ok {
		t.Fatal("unrequested beta family must not be loaded by scoped preload")
	}
	if _, err := scoped.claims(ctx, "oauth-"+otherGrant.FamilyID); err == nil {
		t.Fatal("other user family must be rejected")
	}

	// 2. Open wake stream for owner: idle heartbeats, presence bumps, and other-user writes must NOT trigger re-scans.
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/api/external/v1/agents/events", nil)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	readEvent := func() map[string]any {
		t.Helper()
		for {
			line, e := reader.ReadString('\n')
			if e != nil {
				t.Fatalf("stream read failed: %v", e)
			}
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var ev map[string]any
			if e := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); e != nil {
				t.Fatal(e)
			}
			return ev
		}
	}
	if ev := readEvent(); ev["type"] != "connected" {
		t.Fatalf("expected connected, got %v", ev)
	}
	// Wait for first heartbeat so the initial scan has completed and stream is parked in the wait loop.
	if ev := readEvent(); ev["type"] != "heartbeat" {
		t.Fatalf("expected first heartbeat, got %v", ev)
	}
	scansAfterInitial := agentWakeScanCounter.Load()

	// Presence bump and another user's mailbox change must not wake owner's stream.
	s, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range s.Agents {
		if a.Name == "alpha" {
			if err := recordAgentPresence(ctx, a.ID, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
		}
	}
	call(other, map[string]any{"action": "register", "agent_name": "delta"})

	// Consume two more idle heartbeats and verify zero additional wake scans ran.
	for range 2 {
		if ev := readEvent(); ev["type"] != "heartbeat" {
			t.Fatalf("expected idle heartbeat, got %v", ev)
		}
	}
	if got := agentWakeScanCounter.Load(); got != scansAfterInitial {
		t.Fatalf("idle heartbeats/other-user writes triggered %d extra wake scans (before=%d after=%d)", got-scansAfterInitial, scansAfterInitial, got)
	}

	// 3. Revoking owner's login still emits login_changed on the next heartbeat.
	if err := store.RevokeFamily(ctx, parentGrant.FamilyID, "owner"); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		ev := readEvent()
		if ev["type"] == "login_changed" {
			return
		}
	}
	t.Fatal("expected login_changed after revoking parent login")
}
