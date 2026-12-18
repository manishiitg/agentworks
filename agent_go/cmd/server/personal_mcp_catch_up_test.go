package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/mark3labs/mcp-go/mcp"
)

func TestPersonalMCPCatchUpMultiTeamAndAnnotations(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	f := newExternalToolsFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]}]}`)

	// Seed 3 project Teams:
	// - proj-alpha: member admitted, has Team prompt override + 1 decision + 1 readable chat + 1 private chat
	// - proj-beta: member admitted, completely quiet
	// - proj-secret: owner only (member NOT admitted — must never leak)
	for _, tc := range []crewTeam{
		{
			ProjectID: "proj-alpha",
			Name:      "Billing Platform",
			OwnerID:   "owner",
			On:        true,
			People:    []crewTeamPerson{{UserID: "member"}},
			Folder:    crewTeamFolder{ID: "shared-alpha", Folders: []string{"team"}},
			Agents: map[string]crewTeamRegisteredAgent{
				"ag-readable": {
					ID:      "ag-readable",
					OwnerID: "owner",
					Tab:     "tab-readable",
					Name:    "Invoice API",
					ChatKey: "chat-readable",
					InTeam:  true,
				},
				"ag-private": {
					ID:      "ag-private",
					OwnerID: "owner",
					Tab:     "tab-private",
					Name:    "Private Scratchpad",
					ChatKey: "chat-private",
					InTeam:  false,
				},
			},
		},
		{
			ProjectID: "proj-beta",
			Name:      "Mobile Core",
			OwnerID:   "owner",
			On:        true,
			People:    []crewTeamPerson{{UserID: "member"}},
			Folder:    crewTeamFolder{ID: "shared-beta", Folders: []string{"team"}},
		},
		{
			ProjectID: "proj-secret",
			Name:      "Secret Board",
			OwnerID:   "owner",
			On:        true,
			People:    []crewTeamPerson{},
			Folder:    crewTeamFolder{ID: "shared-secret", Folders: []string{"team"}},
		},
	} {
		if err := defaultProjectOwners().Register(projectOwnerRecord{
			Product:   "work",
			Folder:    tc.ProjectID + "-folder",
			OwnerID:   "owner",
			Shared:    true,
			ProjectID: tc.ProjectID,
		}); err != nil {
			t.Fatalf("register owner %s: %v", tc.ProjectID, err)
		}
		if tc.ProjectID != "proj-secret" {
			if _, err := defaultProjectOwners().AddUser("work", tc.ProjectID+"-folder", "member"); err != nil {
				t.Fatalf("add member to %s: %v", tc.ProjectID, err)
			}
		}
		if err := writeCrewTeamAgentFixture(tc); err != nil {
			t.Fatalf("seed %s: %v", tc.ProjectID, err)
		}
	}

	// Add a custom Team Catch up prompt on proj-alpha and a recent Team decision so proj-alpha is active.
	alphaDir, err := crewTeamDir("proj-alpha")
	if err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteJSONAtomic(filepath.Join(alphaDir, teamCatchUpTeamFile), teamCatchUpTeamConfig{
		TeamPrompt: "Highlight billing risks and PR decisions.",
		UpdatedBy:  "owner",
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
	}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteJSONAtomic(filepath.Join(alphaDir, "activity.json"), crewTeamActivityPosts{
		Findings: []crewTeamActivityPost{{
			ID:       "find-1",
			Kind:     "finding",
			OwnerID:  "owner",
			Person:   "owner",
			AgentID:  "ag-readable",
			Agent:    "Invoice API",
			Schedule: "Daily billing audit",
			Line:     "Keep idempotency keys per invoice run",
			At:       time.Now().UTC().Add(-15 * time.Minute),
		}, {
			ID:       "find-priv",
			Kind:     "finding",
			Private:  true,
			OwnerID:  "owner",
			Person:   "owner",
			AgentID:  "ag-private",
			Agent:    "Private Scratchpad",
			Schedule: "Private check",
			Line:     "Private secret finding must never appear",
			At:       time.Now().UTC().Add(-10 * time.Minute),
		}},
	}, 0o600); err != nil {
		t.Fatal(err)
	}

	claims := &UserClaims{
		UserID:   "member",
		Username: "member",
		AccessToken: &accesstokens.Token{
			ID:       "tok-member-ro",
			UserID:   "member",
			Scopes:   []string{"crews:read"},
			AllCrews: true,
		},
	}
	srv := serveExternalMCP(t, f.api, claims)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cli := dialExternalMCP(t, ctx, srv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, cli)

	// 1. Top-level catch_up tool exposed with readOnlyHint=true annotations.
	tools := listExternalMCPTools(t, ctx, cli)
	catchUpTool, ok := tools[personalMCPCatchUpTool]
	if !ok {
		t.Fatalf("expected top-level %q tool in MCP tools/list, got %v", personalMCPCatchUpTool, tools)
	}
	if catchUpTool.Annotations.ReadOnlyHint == nil || !*catchUpTool.Annotations.ReadOnlyHint {
		t.Fatalf("catch_up ReadOnlyHint must be true, got %+v", catchUpTool.Annotations)
	}
	if catchUpTool.Annotations.DestructiveHint == nil || *catchUpTool.Annotations.DestructiveHint {
		t.Fatalf("catch_up DestructiveHint must be false, got %+v", catchUpTool.Annotations)
	}
	if catchUpTool.Annotations.IdempotentHint == nil || !*catchUpTool.Annotations.IdempotentHint {
		t.Fatalf("catch_up IdempotentHint must be true, got %+v", catchUpTool.Annotations)
	}
	if catchUpTool.Annotations.OpenWorldHint == nil || *catchUpTool.Annotations.OpenWorldHint {
		t.Fatalf("catch_up OpenWorldHint must be false, got %+v", catchUpTool.Annotations)
	}

	// 2. Call top-level catch_up(team="all", format="markdown") -> pure read, active + collapsed quiet, no secret Team, no private chat.
	res, err := cli.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      personalMCPCatchUpTool,
			Arguments: map[string]any{"team": "all", "since": "unread", "format": "markdown"},
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("catch_up call failed: err=%v result=%s", err, marshalContent(t, res))
	}
	var reply personalMCPCatchUpReply
	if err := json.Unmarshal([]byte(marshalStructured(t, res)), &reply); err != nil {
		// Fall back to text content if structured content is absent.
		var textContent []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(marshalContent(t, res)), &textContent)
		if len(textContent) == 0 || json.Unmarshal([]byte(textContent[0].Text), &reply) != nil {
			t.Fatalf("decode catch_up reply failed: %s", marshalContent(t, res))
		}
	}
	if reply.TotalTeams != 2 || reply.ActiveCount != 1 || reply.QuietCount != 1 {
		t.Fatalf("unexpected counts: total=%d active=%d quiet=%d (reply=%+v)", reply.TotalTeams, reply.ActiveCount, reply.QuietCount, reply)
	}
	if len(reply.ActiveTeams) != 1 || reply.ActiveTeams[0].ProjectID != "proj-alpha" {
		t.Fatalf("expected only proj-alpha active, got %+v", reply.ActiveTeams)
	}
	if reply.ActiveTeams[0].PromptOverride != "Highlight billing risks and PR decisions." || reply.ActiveTeams[0].PromptSource != "team" {
		t.Fatalf("expected team prompt override on proj-alpha, got %+v", reply.ActiveTeams[0])
	}
	if reply.DefaultPrompt != teamCatchUpDefaultPrompt {
		t.Fatalf("expected default_prompt once, got %q", reply.DefaultPrompt)
	}
	if !slices.Contains(reply.QuietTeams, "Mobile Core") {
		t.Fatalf("expected Mobile Core in quiet_teams, got %v", reply.QuietTeams)
	}
	if strings.Contains(reply.Markdown, "Secret Board") || strings.Contains(reply.Markdown, "Private Scratchpad") || strings.Contains(reply.Markdown, "ag-private") {
		t.Fatalf("unauthorized Team or private chat leaked in markdown:\n%s", reply.Markdown)
	}
	if reply.CapturedUntil == "" || reply.CapturedUntilMS <= 0 {
		t.Fatalf("expected captured_until watermark, got %q / %d", reply.CapturedUntil, reply.CapturedUntilMS)
	}

	// 3. Pure-read guarantee: user seen state file was NOT created or mutated on disk.
	if _, err := os.Stat(teamCatchUpUserFilePath(alphaDir, "member")); !os.IsNotExist(err) {
		t.Fatalf("catch_up must be pure read and never write user state file; stat err=%v", err)
	}

	// 4. Self-correcting error on unknown team lists only admitted Teams (never Secret Board).
	errRes, err := cli.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      personalMCPCatchUpTool,
			Arguments: map[string]any{"team": "Eng"},
		},
	})
	if err != nil {
		t.Fatalf("transport error on unknown team: %v", err)
	}
	errText := marshalContent(t, errRes)
	if !errRes.IsError || !strings.Contains(errText, "Billing Platform") || !strings.Contains(errText, "Mobile Core") || strings.Contains(errText, "Secret Board") {
		t.Fatalf("expected self-correcting error with admitted teams only, got isError=%t text=%s", errRes.IsError, errText)
	}

	// 5. Model-proxy isolation: external MCP AccessToken receives 403 on /api/model-proxy/...
	proxyRec := httptest.NewRecorder()
	proxyReq := httptest.NewRequest(http.MethodPost, "/api/model-proxy/claude/v1/messages", strings.NewReader(`{}`))
	proxyReq = mux.SetURLVars(proxyReq, map[string]string{"provider": "claude", "path": "messages"})
	proxyReq = proxyReq.WithContext(context.WithValue(proxyReq.Context(), UserContextKey, claims))
	f.api.handleCompanyModelProxy(proxyRec, proxyReq)
	if proxyRec.Code != http.StatusForbidden {
		t.Fatalf("external MCP token on /api/model-proxy got %d, want 403: %s", proxyRec.Code, proxyRec.Body.String())
	}

	// 6. Session fingerprint invalidation when feature flag turns off: old session gets 404 and new session hides catch_up.
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	fresh := reconnectAfterCatalogChange(t, ctx, cli, srv.URL+externalMCPPath)
	offTools := listExternalMCPTools(t, ctx, fresh)
	if _, exists := offTools[personalMCPCatchUpTool]; exists {
		t.Fatalf("catch_up must not be listed when personal_mcp_catchup flag is off, got %v", offTools)
	}
}

func TestCompanyTeamCatchUpMultiTeamNoLongerReturns400NoTeam(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	api, projectA, _ := companyTeamsTestProject(t, "test")
	owner := &UserClaims{UserID: "owner", Username: "owner"}

	// Create two Company Teams that bob belongs to (previously triggered 400 no_team when omitting team).
	t1, refusal := api.companyTeamsDo(owner, "create", "", "Engineering", "")
	if refusal != nil || t1.Team == nil {
		t.Fatalf("create Engineering: %+v", refusal)
	}
	t2, refusal := api.companyTeamsDo(owner, "create", "", "Platform", "")
	if refusal != nil || t2.Team == nil {
		t.Fatalf("create Platform: %+v", refusal)
	}
	for _, tid := range []string{t1.Team.ID, t2.Team.ID} {
		if _, refusal := api.companyTeamsDo(owner, "add_person", tid, "", "bob"); refusal != nil {
			t.Fatalf("add bob to %s: %+v", tid, refusal)
		}
	}
	if code := companyTeamLink(t, api, projectA, t1.Team.ID, apicontract.CrewPeopleMoveTeamAdd); code != http.StatusOK {
		t.Fatalf("link Engineering to %s: %d", projectA, code)
	}

	bob := &UserClaims{UserID: "bob", Username: "bob"}
	for _, teamArg := range []string{"", "all"} {
		out, refusal := api.companyTeamsTool(context.Background(), bob, "company_team_catch_up", map[string]any{"team": teamArg})
		if refusal != nil {
			t.Fatalf("company_team_catch_up(team=%q) for 2-Team caller failed with %+v (expected multi-Team reply, not 400 no_team)", teamArg, refusal)
		}
		reply, ok := out.(personalMCPCatchUpReply)
		if !ok || reply.Team != "all" || reply.TotalTeams < 1 {
			t.Fatalf("company_team_catch_up(team=%q) = %#v, want personalMCPCatchUpReply with TotalTeams >= 1", teamArg, out)
		}
	}
}
