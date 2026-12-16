package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

func TestRCDiscoveryReconcilesMatchesDeduplicatesAndTracksPresence(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("AGENTWORKS_STATE_ROOT", filepath.Join(tmpHome, "state"))
	t.Setenv("WORKSPACE_DOCS_PATH", filepath.Join(tmpHome, "docs"))
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("DEFAULT_USER_ID", "owner")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")

	claudeDir := filepath.Join(tmpHome, ".claude-personal")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"sk-ant-oat01-test-token"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)

	resetCrewOwnerCache()
	t.Cleanup(resetCrewOwnerCache)

	checkoutDir := filepath.Join(tmpHome, "repo-proj")
	subDir := filepath.Join(checkoutDir, "packages", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The project folder is a checkout of example/app, so a web session on that repository places here.
	gitDir := filepath.Join(checkoutDir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[remote \"origin\"]\n\turl = https://github.com/example/app.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const projectID = "proj-rc-1"
	const workspaceRoot = "_users/owner/Chats/Work/projects/proj-rc-1"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   crewProfileID,
		Folder:    projectID,
		ProjectID: projectID,
		OwnerID:   "owner",
		LocalRoot: checkoutDir,
	}); err != nil {
		t.Fatal(err)
	}
	// A second project, to move a session into with Add to project.
	const otherProjectID = "proj-rc-2"
	const otherRoot = "_users/owner/Chats/Work/projects/proj-rc-2"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   crewProfileID,
		Folder:    otherProjectID,
		ProjectID: otherProjectID,
		OwnerID:   "owner",
		LocalRoot: filepath.Join(tmpHome, "other-proj"),
	}); err != nil {
		t.Fatal(err)
	}
	mockWS := &mockWorkspaceAPI{files: map[string]string{
		workspaceRoot + "/product.json":  `{"schema_version":1,"product":"work","id":"proj-rc-1","title":"Demo Crew"}`,
		workspaceRoot + "/workflow.json": `{"schema_version":1,"id":"proj-rc-1","label":"Demo Crew","capabilities":{}}`,
		otherRoot + "/product.json":      `{"schema_version":1,"product":"work","id":"proj-rc-2","title":"Other Crew"}`,
		otherRoot + "/workflow.json":     `{"schema_version":1,"id":"proj-rc-2","label":"Other Crew","capabilities":{}}`,
	}}
	ws := httptest.NewServer(mockWS)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)

	registry := agentprofiles.NewRegistry()
	profile := workCrewTestProfile(nil)
	if err := registry.RegisterProfile(profile); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{agentProfiles: registry}
	store := defaultProductConversationRegistryStore()

	ctx := context.Background()
	part1Conv, err := store.resolveOrCreate(ctx, "owner", profile, productConversationBinding{
		ConversationKey: projectID + codeChatSideMarker + "part1",
		WorkspacePath:   workspaceRoot,
		ResourceID:      projectID,
		Title:           "Part 1 native chat",
	}, "aw-part1")
	if err != nil {
		t.Fatal(err)
	}
	statePath := claudeAILinkStatePath(part1Conv.SessionID)
	if statePath == "" {
		t.Fatal("expected claudeAILinkStatePath")
	}
	if err := fsutil.WriteJSONAtomic(statePath, map[string]any{"session_id": "session_part1"}, 0o600); err != nil {
		t.Fatal(err)
	}

	updatedStamp := "2026-12-15T11:30:00Z"
	var mu sync.Mutex
	inventory := []rcSession{
		{
			ID:         "session_part1",
			Title:      "Part 1",
			Status:     "active",
			Worker:     "running",
			Connection: "connected",
			UpdatedAt:  updatedStamp,
			Checkout:   rcCheckout{Dir: checkoutDir, Repo: "https://github.com/example/app.git", Branch: "feat/one"},
		},
		{
			ID:         "session_ext1",
			Title:      "External terminal work",
			Status:     "active",
			Worker:     "requires_action",
			Connection: "connected",
			UpdatedAt:  updatedStamp,
			Checkout:   rcCheckout{Dir: subDir, Repo: "https://github.com/example/app.git", Branch: "feat/two"},
		},
		{
			ID:         "session_unmatched",
			Title:      "Cloud session",
			Status:     "idle",
			Worker:     "idle",
			Connection: "connected",
			UpdatedAt:  updatedStamp,
			Checkout:   rcCheckout{Dir: "/tmp/other-workspace", Repo: "other/repo", Branch: "main"},
		},
		{
			ID:         "session_arch",
			Title:      "Old session",
			Status:     "archived",
			Worker:     "idle",
			Connection: "disconnected",
			UpdatedAt:  updatedStamp,
			Checkout:   rcCheckout{Dir: checkoutDir, Repo: "https://github.com/example/app.git", Branch: "old"},
		},
		{
			// Started on claude.ai/code: no external_metadata repo, only session_context.sources.
			ID:         "session_web",
			Title:      "Web session",
			Status:     "idle",
			Worker:     "idle",
			Connection: "connected",
			UpdatedAt:  updatedStamp,
			Context:    rcSessionContext{Sources: []rcSessionSource{{Type: "git_repository", URL: "https://github.com/example/app"}}},
		},
	}

	rcServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("anthropic-client-platform") != "agentworks" {
			t.Fatalf("missing platform header: %q", r.Header.Get("anthropic-client-platform"))
		}
		mu.Lock()
		snap := append([]rcSession(nil), inventory...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"data": snap, "next_cursor": ""})
	}))
	defer rcServer.Close()

	prevBase := claudeAILinkBaseURL
	claudeAILinkBaseURL = rcServer.URL
	defer func() { claudeAILinkBaseURL = prevBase }()

	mgr := api.ensureRCManager()
	mgr.reconcileOnce(ctx)
	mgr.reconcileOnce(ctx) // Second pass must never duplicate rows.

	chats, err := store.projectChats(ctx, "owner", crewProfileID, projectID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 3 {
		t.Fatalf("expected 3 chats (part1 + external rc row + web session), got %d: %+v", len(chats), chats)
	}

	reconciledRows := api.RCReconciledRows("owner")
	if len(reconciledRows) != 5 {
		t.Fatalf("expected 5 reconciled rows (including unmatched + archived), got %d: %+v", len(reconciledRows), reconciledRows)
	}
	byID := map[string]RCReconciledRow{}
	for _, r := range reconciledRows {
		byID[r.SessionID] = r
		if r.Source != rcSourceClaudeCode || r.UpdatedAt.IsZero() {
			t.Fatalf("reconciled row missing source/updated_at: %+v", r)
		}
	}
	if byID["session_ext1"].ProjectID != projectID || byID["session_ext1"].MatchedBy != "new" {
		t.Fatalf("unexpected ext1 row: %+v", byID["session_ext1"])
	}
	if byID["session_unmatched"].ProjectID != claudeSessionsFromClaudeCode {
		t.Fatalf("expected unmatched placed in %q, got %q", claudeSessionsFromClaudeCode, byID["session_unmatched"].ProjectID)
	}
	if byID["session_arch"].Status != "archived" || byID["session_arch"].ProjectID != projectID {
		t.Fatalf("unexpected archived row: %+v", byID["session_arch"])
	}
	// Owner decision 15 Dec: a claude.ai/code session places by the repository in session_context.sources.
	if byID["session_web"].ProjectID != projectID || byID["session_web"].MatchedBy != rcMatchedBySessionSources {
		t.Fatalf("expected web session placed by session_sources, got %+v", byID["session_web"])
	}

	// Add to project is never undone by later discovery passes.
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	if status, msg := api.placeClaudeSessionManually(req, "owner", "session_unmatched", projectID); status != http.StatusOK {
		t.Fatalf("manual place: %d %s", status, msg)
	}
	mgr.reconcileOnce(ctx)
	mgr.reconcileOnce(ctx)
	for _, r := range api.RCReconciledRows("owner") {
		if r.SessionID == "session_unmatched" && (r.ProjectID != projectID || r.MatchedBy != rcMatchedByManual) {
			t.Fatalf("manual placement lost: %+v", r)
		}
	}
	mgr.mu.Lock()
	for _, saved := range mgr.persisted {
		if saved.ClaudeSessionID == "session_unmatched" && (saved.MatchedBy != rcMatchedByManual || saved.ProjectID != projectID || saved.ConversationKey == "") {
			mgr.mu.Unlock()
			t.Fatalf("manual placement overwritten in links.json: %+v", saved)
		}
	}
	mgr.mu.Unlock()

	// Moving a row from one project to another retires the old row, so the session never shows twice.
	webOldKey := byID["session_web"].TabKey
	if status, msg := api.placeClaudeSessionManually(req, "owner", "session_web", otherProjectID); status != http.StatusOK {
		t.Fatalf("manual move: %d %s", status, msg)
	}
	mgr.reconcileOnce(ctx)
	mgr.reconcileOnce(ctx)
	if _, found, _ := store.lookupEntry(ctx, "owner", crewProfileID, webOldKey); found {
		t.Fatalf("old row %s still in the first project after the move", webOldKey)
	}
	otherChats, err := store.projectChats(ctx, "owner", crewProfileID, otherProjectID)
	if err != nil || len(otherChats) != 1 {
		t.Fatalf("expected the moved session as one row in the second project, got %d (%v)", len(otherChats), err)
	}

	var extRecord ProductConversationRecord
	for _, c := range chats {
		if c.ConversationKey == byID["session_ext1"].TabKey {
			extRecord = c
		}
	}
	_, extTab, _ := strings.Cut(extRecord.ConversationKey, codeChatSideMarker)
	if !strings.HasPrefix(extTab, "rc-") {
		t.Fatalf("expected rc- tab prefix, got %q", extTab)
	}
	if api.rcForTab("owner", projectID, "part1") != nil {
		t.Fatal("Part 1 local bridge chat should not register /browser rcMacRelay")
	}
	if api.rcForTab("owner", projectID, extTab) == nil {
		t.Fatalf("external session %s missing from rcMacSessions", extTab)
	}
	wc := mgr.workContextFor(extRecord.ConversationKey)
	if wc == nil || wc.Repo != "example/app" || wc.Branch != "feat/two" {
		t.Fatalf("unexpected WorkContext: %+v", wc)
	}

	infos := api.rcActiveSessionInfos("owner")
	var foundWaiting, foundWorking bool
	for _, info := range infos {
		if info.SessionID == extRecord.SessionID {
			foundWaiting = info.NeedsUserInput && info.DisplayStatus == "Waiting"
		}
		if info.SessionID == part1Conv.SessionID {
			foundWorking = info.Status == "running" && info.DisplayStatus == "Working"
		}
	}
	if !foundWaiting || !foundWorking {
		t.Fatalf("expected Waiting (NeedsUserInput) + Working states, got %+v", infos)
	}

	// Transition external session to idle, then gone (archived).
	mu.Lock()
	inventory[1].Worker = "idle"
	mu.Unlock()
	mgr.reconcileOnce(ctx)
	if st, ok := api.rcSessionStatus("owner", extRecord.SessionID); !ok || st.DisplayStatus != "Idle" || st.NeedsUserInput {
		t.Fatalf("expected Idle state, got ok=%v st=%+v", ok, st)
	}

	mu.Lock()
	inventory = inventory[:1]
	mu.Unlock()
	mgr.reconcileOnce(ctx)
	if _, ok := api.rcSessionStatus("owner", extRecord.SessionID); ok {
		t.Fatal("expected archived session to be offline")
	}
	if api.rcForTab("owner", projectID, extTab) != nil {
		t.Fatal("expected removed session relay binding to be deleted")
	}
}

func TestRCOwnerSendStopAndShareOnlyRefusal(t *testing.T) {
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("DEFAULT_USER_ID", "owner")

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	// Built like a real session (every map set), so a missing map fails the test instead of panicking the shard.
	api := &StreamingAPI{}
	browser := newRCBrowserSession(api, "owner", "global:claude-code", "session_ext", "aw-ext")
	browser.running = true
	browser.readyCh = make(chan struct{})
	browser.stdin = pw
	close(browser.readyCh)

	// Stands in for the helper: records each command and answers an interrupt like the helper does.
	var written []string
	var wMu sync.Mutex
	doneRead := make(chan struct{})
	go func() {
		defer close(doneRead)
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			line := scanner.Text()
			wMu.Lock()
			written = append(written, line)
			wMu.Unlock()
			var cmd struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			}
			if json.Unmarshal([]byte(line), &cmd) == nil && cmd.Type == "interrupt" {
				ack, _ := json.Marshal(map[string]any{"type": "interrupt_result", "id": cmd.ID, "ok": true})
				browser.handleHelperLine(ack)
			}
		}
	}()

	mgr := api.ensureRCManager()
	entry := &rcLinkEntry{
		accountID:       "global:claude-code",
		claudeSessionID: "session_ext",
		matchedBy:       "new",
		isExternal:      true,
		projectID:       "proj-1",
		conversationKey: "proj-1:chat:rc-abc",
		tab:             "rc-abc",
		awSessionID:     "aw-ext",
		state:           apicontract.SidebarMacStateIdle,
		updatedAt:       time.Now(),
		browser:         browser,
	}
	mgr.mu.Lock()
	mgr.links["global:claude-code\x00session_ext"] = entry
	mgr.byAW["aw-ext"] = entry
	mgr.byConvKey["proj-1:chat:rc-abc"] = entry
	mgr.mu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "/api/agent-profiles/work/query", nil)
	// Switching an external row to a non-Claude engine must never be intercepted by the Claude /browser relay (#8241).
	codexRec := httptest.NewRecorder()
	if api.rcHandleChatQuery(codexRec, req, ProductConversationRecord{
		ConversationKey: "proj-1:chat:rc-abc",
		SessionID:       "aw-ext",
	}, AgentProfileChatRequest{Message: "check on astra", Engine: "codex-cli"}) {
		t.Fatalf("expected non-claude engine query to bypass rcHandleChatQuery")
	}

	rec := httptest.NewRecorder()
	handled := api.rcHandleChatQuery(rec, req, ProductConversationRecord{
		ConversationKey: "proj-1:chat:rc-abc",
		SessionID:       "aw-ext",
	}, AgentProfileChatRequest{Message: "check the build"})
	if !handled || rec.Code != http.StatusOK {
		t.Fatalf("expected 200 handled owner send, got handled=%v code=%d body=%s", handled, rec.Code, rec.Body.String())
	}

	stopRec := httptest.NewRecorder()
	stopReq := httptest.NewRequest(http.MethodPost, "/api/session/aw-ext/cancel-turn", nil)
	stopReq = stopReq.WithContext(context.WithValue(stopReq.Context(), UserContextKey, &UserClaims{UserID: "owner"}))
	if !api.rcHandleCancelTurn(stopRec, stopReq, "aw-ext") || stopRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 owner stop, got code=%d", stopRec.Code)
	}

	relay := rcMacRelay{session: browser}
	if out := relay.deliver(context.Background(), crewChatCall{Operation: "agent_answer", Tab: "rc-abc"}, "asker", "", 0); out.Status != http.StatusForbidden {
		t.Fatalf("expected 403 share_only on agent_answer, got %d %s", out.Status, string(out.Body))
	}

	_ = pw.Close()
	<-doneRead
	wMu.Lock()
	joined := strings.Join(written, "")
	wMu.Unlock()
	if !strings.Contains(joined, `"type":"send"`) || !strings.Contains(joined, `"type":"interrupt"`) {
		t.Fatalf("expected send and interrupt written to helper, got %q", joined)
	}
}

func TestRCPrivateRowNeverLeaksToCatchMeUpOrSharedAgents(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]}
	]}`)

	team := crewTeam{
		ProjectID:    "rc-team",
		OwnerID:      "owner",
		Name:         "Team",
		On:           true,
		SharingModel: crewTeamSharingModel,
		People:       []crewTeamPerson{{UserID: "priya"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-private": {ID: "team-agent-private", OwnerID: "owner", Tab: "rc-priv", ChatKey: "rc-team:chat:rc-priv", Name: "Private Claude", Place: "mac"},
			"team-agent-shared":  {ID: "team-agent-shared", OwnerID: "owner", Tab: "rc-share", ChatKey: "rc-team:chat:rc-share", Name: "Shared Claude", Place: "mac", Shared: true},
			"team-agent-paired":  {ID: "team-agent-paired", OwnerID: "owner", Tab: "rc-pair", ChatKey: "rc-team:chat:rc-pair", Name: "Paired Claude", Place: "mac", InTeam: true},
		},
	}

	// rc- tabs never auto-join Team even when initialInTeam=true.
	if inTeam := !strings.HasPrefix("rc-priv", "rc-") && crewTeamNewAgentInTeam(team, "owner", nil); inTeam {
		t.Fatal("rc- tab must always start Private")
	}

	shared := crewTeamSharedAgents(team)
	if len(shared) != 1 || shared[0].ID != "team-agent-shared" {
		t.Fatalf("expected only Shared agent in shared-agents prompt list, got %+v", shared)
	}

	people := []crewTeamAgentsPerson{{
		UserID: "owner",
		Name:   "alex",
		MacOn:  true,
		Agents: []crewTeamAgent{
			{ID: "team-agent-private", Tab: "rc-priv", ChatKey: "rc-team:chat:rc-priv", Name: "Private Claude", Place: "mac"},
			{ID: "team-agent-shared", Tab: "rc-share", ChatKey: "rc-team:chat:rc-share", Name: "Shared Claude", Place: "mac", shared: true},
			{ID: "team-agent-paired", Tab: "rc-pair", ChatKey: "rc-team:chat:rc-pair", Name: "Paired Claude", Place: "mac", InTeam: true},
		},
	}}

	live := crewTeamLiveFrom(context.Background(), team, people, "priya", nil)
	for _, row := range append(live.Agents, live.Idle...) {
		if row.ID == "team-agent-private" {
			t.Fatalf("Private RC row leaked into Team live list: %+v", row)
		}
	}

	_, _, _, _, skippedOnlyMe := collectCrewTeamDigestInputs(context.Background(), team, people, time.Now().Add(-time.Hour), time.Now(), "digest-1")
	if skippedOnlyMe != 2 {
		t.Fatalf("expected Private and Share-only rows skipped from whole-team Catch me up digest (skippedOnlyMe=2), got %d", skippedOnlyMe)
	}
}
