package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

func TestGoogleAllProjectsDefaultAndOverrides(t *testing.T) {
	t.Setenv("GOG_HOME", t.TempDir())
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())

	cfg, _ := json.Marshal(services.GmailConfig{
		Connections: []services.GmailConnection{
			{ID: "g1", DisplayName: "Work", Personal: true, OwnerID: "owner", Enabled: true, Status: services.GmailConnectionConnected, AuthBackend: "gog", Email: "alex@example.com"},
			{ID: "g2", DisplayName: "Sales", Personal: true, OwnerID: "owner", Enabled: true, Status: services.GmailConnectionConnected, AuthBackend: "gog", Email: "sales@example.com"},
			{ID: "g3", DisplayName: "Unconnected", Personal: true, OwnerID: "owner", Enabled: true},
			{ID: "t1", DisplayName: "Teammate", Personal: true, OwnerID: "teammate", Enabled: true, Status: services.GmailConnectionConnected, AuthBackend: "gog", Email: "jamie@example.com"},
		},
	})
	mock := &mockWorkspaceAPI{files: map[string]string{"config/gmail-config.json": string(cfg)}}
	ws := httptest.NewServer(mock)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)

	prev := services.GetGmailService()
	t.Cleanup(func() { services.SetGmailService(prev) })
	svc, err := services.InitGmailService()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Connect once -> first connected account is default across all projects for owner, never for teammate.
	if c, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-a", UserID: "owner"}); err != nil || c.ID != "g1" {
		t.Fatalf("all-projects default for owner: got %+v err=%v, want g1", c, err)
	}
	if c, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-a", UserID: "teammate"}); err != nil || c.ID != "t1" {
		t.Fatalf("teammate should get own default t1, not owner's g1: got %+v err=%v", c, err)
	}
	if _, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-a", UserID: "other-user"}); err == nil {
		t.Fatal("user with no Google account inherited owner's personal default")
	}

	// 2. Make default switches all-projects default without affecting explicit overrides.
	if err := svc.SetPersonalDefault(t.Context(), "owner", "g2"); err != nil {
		t.Fatalf("SetPersonalDefault: %v", err)
	}
	if c, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-b", UserID: "owner"}); err != nil || c.ID != "g2" {
		t.Fatalf("after SetPersonalDefault(g2): got %+v err=%v, want g2", c, err)
	}

	// 3. Per-project override replaces previous selection (one active account per project).
	if err := svc.SelectPersonalConnection(t.Context(), "g1", "Crew/proj-b", true); err != nil {
		t.Fatalf("SelectPersonalConnection(g1): %v", err)
	}
	if c, source, ok := svc.ResolvePersonalProjectAccount("owner", "Crew/proj-b"); !ok || c.ID != "g1" || source != "override" {
		t.Fatalf("proj-b override: got %s source=%s ok=%t", c.ID, source, ok)
	}
	if err := svc.ResetPersonalProjectToDefault(t.Context(), "owner", "Crew/proj-b"); err != nil {
		t.Fatalf("ResetPersonalProjectToDefault: %v", err)
	}
	if c, source, ok := svc.ResolvePersonalProjectAccount("owner", "Crew/proj-b"); !ok || c.ID != "g2" || source != "default" {
		t.Fatalf("after reset to default: got %s source=%s ok=%t", c.ID, source, ok)
	}

	// 4. Turn off in one project leaves other projects on the default.
	if err := svc.SetPersonalProjectOff(t.Context(), "owner", "Crew/proj-b", true); err != nil {
		t.Fatalf("SetPersonalProjectOff: %v", err)
	}
	if _, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-b", UserID: "owner"}); err == nil {
		t.Fatal("turned-off project still resolved personal default")
	}
	if c, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-a", UserID: "owner"}); err != nil || c.ID != "g2" {
		t.Fatalf("other project affected by proj-b off: got %+v err=%v", c, err)
	}

	// 5. ChatConnectionID resolves only for the account owner.
	if c, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-a", UserID: "owner", ChatConnectionID: "g1"}); err != nil || c.ID != "g1" {
		t.Fatalf("chat override scope resolved to %+v err=%v, want g1", c, err)
	}
	if _, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-a", UserID: "teammate", ChatConnectionID: "g1"}); err == nil {
		t.Fatal("teammate used owner's ChatConnectionID")
	}

	// 6. Workflows/scripts never auto-attach an unselected personal default (#7529);
	// they require explicit selection in Workspaces.
	if _, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Workflow/wf-unselected", UserID: "owner"}); err == nil {
		t.Fatal("unselected workflow auto-attached owner's personal default")
	}
	if _, err := svc.ConnectionForScope("g2", services.GmailUseScope{Workspace: "Workflow/wf-unselected", UserID: "owner"}); err == nil {
		t.Fatal("unselected workflow allowed owner's personal default by id")
	}
	if _, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Crew/proj-a", UserID: "owner", RequireExplicitSelection: true}); err == nil {
		t.Fatal("RequireExplicitSelection scope fell back to owner's personal default")
	}
	if err := svc.SelectPersonalConnection(t.Context(), "g1", "Workflow/wf-selected", true); err != nil {
		t.Fatalf("SelectPersonalConnection on workflow: %v", err)
	}
	if c, err := svc.ConnectionForScope("", services.GmailUseScope{Workspace: "Workflow/wf-selected", UserID: "owner", RequireExplicitSelection: true}); err != nil || c.ID != "g1" {
		t.Fatalf("explicitly selected workflow account: got %+v err=%v, want g1", c, err)
	}
	if err := svc.SelectPersonalConnection(t.Context(), "g1", "Workflow/wf-unselected", false); err == nil {
		t.Fatal("detaching unselected personal default from a workflow succeeded")
	}
}

func TestChatGoogleChoiceIsSavedOnTheChat(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")
	t.Setenv("GOG_HOME", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)

	cfg, _ := json.Marshal(services.GmailConfig{
		Connections: []services.GmailConnection{
			{ID: "g1", DisplayName: "Work", Personal: true, OwnerID: "owner", Enabled: true, Status: services.GmailConnectionConnected, AuthBackend: "gog", Email: "alex@example.com"},
			{ID: "g3", DisplayName: "Unconnected", Personal: true, OwnerID: "owner", Enabled: true},
			{ID: "t1", DisplayName: "Teammate", Personal: true, OwnerID: "teammate", Enabled: true, Status: services.GmailConnectionConnected, AuthBackend: "gog", Email: "jamie@example.com"},
		},
	})
	f.write(t, "config/gmail-config.json", string(cfg))
	prev := services.GetGmailService()
	t.Cleanup(func() { services.SetGmailService(prev) })
	if _, err := services.InitGmailService(); err != nil {
		t.Fatal(err)
	}

	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:chat:google-choice")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/", nil).WithContext(ctx)
	if _, err := f.api.setChatGoogleAccount(r, chat.SessionID, "t1", true); err == nil {
		t.Fatal("owner attached teammate's Google account to chat")
	}
	if _, err := f.api.setChatGoogleAccount(r, chat.SessionID, "g3", true); err == nil {
		t.Fatal("unconnected Google account was accepted for chat")
	}
	if _, err := f.api.setChatGoogleAccount(r, chat.SessionID, "g1", true); err != nil {
		t.Fatalf("setChatGoogleAccount(g1): %v", err)
	}
	if _, got, found := chatGoogleConnectionFor(ctx, "owner", chat.SessionID); !found || got != "g1" {
		t.Fatalf("saved chat choice = %q found=%t, want g1", got, found)
	}
	if _, _, found := chatGoogleConnectionFor(ctx, "teammate", chat.SessionID); found {
		t.Fatal("teammate found owner's chat")
	}
	if _, err := f.api.setChatGoogleAccount(r, chat.SessionID, "", false); err != nil {
		t.Fatalf("clear chat Google choice: %v", err)
	}
	if _, got, _ := chatGoogleConnectionFor(ctx, "owner", chat.SessionID); got != "" {
		t.Fatalf("cleared chat choice still %q", got)
	}
}

func TestPersonalSlackAllProjectsDefaultAndOverrides(t *testing.T) {
	mock := &mockWorkspaceAPI{files: map[string]string{}}
	ws := httptest.NewServer(mock)
	defer ws.Close()
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	ctx := t.Context()

	slacks := []personalSlackConnection{
		{ID: "s1", Label: "Eng", Status: "active"},
		{ID: "s2", Label: "Design", Status: "active"},
	}

	// Default picks first active workspace across any project.
	active, def, override, off := resolvePersonalSlackForProject(ctx, "owner", "Crew/p1", nil, false, slacks)
	if active != "s1" || def != "s1" || override || off {
		t.Fatalf("initial default: active=%s def=%s override=%t off=%t", active, def, override, off)
	}

	// Make default switches all projects.
	if err := setPersonalSlackDefault(ctx, "owner", "s2"); err != nil {
		t.Fatal(err)
	}
	active, def, override, off = resolvePersonalSlackForProject(ctx, "owner", "Crew/p1", nil, false, slacks)
	if active != "s2" || def != "s2" || override || off {
		t.Fatalf("after Make default(s2): active=%s def=%s override=%t off=%t", active, def, override, off)
	}

	// Per-project override only affects p1.
	if err := setPersonalSlackProjectOverride(ctx, "owner", "Crew/p1", "s1"); err != nil {
		t.Fatal(err)
	}
	active, def, override, off = resolvePersonalSlackForProject(ctx, "owner", "Crew/p1", nil, false, slacks)
	if active != "s1" || def != "s2" || !override || off {
		t.Fatalf("p1 override: active=%s def=%s override=%t off=%t", active, def, override, off)
	}
	active, def, override, off = resolvePersonalSlackForProject(ctx, "owner", "Crew/p2", nil, false, slacks)
	if active != "s2" || def != "s2" || override || off {
		t.Fatalf("p2 should keep default s2: active=%s def=%s override=%t off=%t", active, def, override, off)
	}

	// Turn off in p1 only.
	if err := setPersonalSlackProjectOverride(ctx, "owner", "Crew/p1", personalSlackProjectOff); err != nil {
		t.Fatal(err)
	}
	active, def, override, off = resolvePersonalSlackForProject(ctx, "owner", "Crew/p1", nil, false, slacks)
	if active != "" || def != "s2" || override || !off {
		t.Fatalf("p1 off: active=%s def=%s override=%t off=%t", active, def, override, off)
	}
	active, _, _, off = resolvePersonalSlackForProject(ctx, "owner", "Crew/p2", nil, false, slacks)
	if active != "s2" || off {
		t.Fatalf("p2 should stay on s2: active=%s off=%t", active, off)
	}
}
