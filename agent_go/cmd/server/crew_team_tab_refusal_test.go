package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// #5871: /tab and /terminal-agents answer 403 with a stable error.reason (and log reason=)
// so clients can stop polling steady refusals while retrying transient read failures.
func TestCrewTeamTabRefusalReasonsAndLogs(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"outsider","username":"outsider","products":["work"]}]}`)

	for _, proj := range []string{"no-team-proj", "team-off-proj", "team-on-proj", "corrupt-team-proj"} {
		if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: proj, OwnerID: "owner", ProjectID: proj}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "team-off-proj", OwnerID: "owner", Name: "Off", On: false}); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "team-on-proj", OwnerID: "owner", Name: "On", On: true}); err != nil {
		t.Fatal(err)
	}
	corruptDir := filepath.Join(stateRoot, "team-folders", "corrupt-team-proj")
	if err := os.MkdirAll(corruptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptDir, "team.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	api := &StreamingAPI{}
	router := mux.NewRouter()
	api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())

	call := func(path string, claims *UserClaims) (int, string, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if claims != nil {
			r = r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Reason  string `json:"reason"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s body %q: %v", path, w.Body.String(), err)
		}
		return w.Code, body.Error.Code, body.Error.Reason
	}

	outsider := &UserClaims{UserID: "outsider", Username: "outsider"}

	for _, tc := range []struct {
		name       string
		path       string
		claims     *UserClaims
		wantCode   string
		wantReason string
	}{
		{"no team.json /tab", "/api/crew-teams/no-team-proj/tab", outsider, "team_forbidden", "not_team_project"},
		{"no team.json /terminal-agents", "/api/crew-teams/no-team-proj/terminal-agents", outsider, "team_forbidden", "not_team_project"},
		{"team off /tab", "/api/crew-teams/team-off-proj/tab", outsider, "team_forbidden", "not_team_project"},
		{"team on non-member /tab", "/api/crew-teams/team-on-proj/tab", outsider, "team_forbidden", "not_team_member"},
		{"corrupt team.json transient", "/api/crew-teams/corrupt-team-proj/tab", outsider, "team_forbidden", "team_read_failed"},
		{"unauthenticated /tab", "/api/crew-teams/no-team-proj/tab", nil, "team_forbidden", "account_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, code, reason := call(tc.path, tc.claims)
			if status != http.StatusForbidden {
				t.Fatalf("status=%d want 403", status)
			}
			if code != tc.wantCode || reason != tc.wantReason {
				t.Fatalf("got code=%q reason=%q want code=%q reason=%q", code, reason, tc.wantCode, tc.wantReason)
			}
		})
	}

	logs := logBuf.String()
	for _, want := range []string{
		"project=no-team-proj event=tab_refused user=outsider reason=not_team_project",
		"project=team-on-proj event=tab_refused user=outsider reason=not_team_member",
		"project=corrupt-team-proj event=tab_refused user=outsider reason=team_read_failed",
		"project=no-team-proj event=tab_refused user= reason=account_mismatch",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("expected log line containing %q, got:\n%s", want, logs)
		}
	}
}

func TestDesktopProxyCacheInvalidationScopedOnTeam403(t *testing.T) {
	resetDesktopProxyCacheForTest()
	t.Cleanup(resetDesktopProxyCacheForTest)

	fresh := time.Now().Add(time.Minute)
	seed := func(key, path string, isAvatar bool) {
		desktopProxyCache.Lock()
		desktopProxyCache.entries[key] = desktopProxyCacheEntry{
			owner:      "owner",
			connID:     "conn-1",
			path:       path,
			isAvatar:   isAvatar,
			freshUntil: fresh,
			staleUntil: fresh,
			status:     http.StatusOK,
		}
		desktopProxyCache.Unlock()
	}
	seed("k-proj-a", "/api/crew-teams/proj-a/tab", false)
	seed("k-proj-a-term", "/api/crew-teams/proj-a/terminal-agents", false)
	seed("k-proj-b", "/api/crew-teams/proj-b/tab", false)
	seed("k-summary", "/api/header-summary", false)
	seed("k-avatar", "/api/account/avatar", true)

	invalidateDesktopProxyCacheOnAuthStatus("owner", "conn-1", "/api/crew-teams/proj-a/tab", http.StatusForbidden)

	desktopProxyCache.Lock()
	_, hasA := desktopProxyCache.entries["k-proj-a"]
	_, hasATerm := desktopProxyCache.entries["k-proj-a-term"]
	_, hasB := desktopProxyCache.entries["k-proj-b"]
	_, hasSummary := desktopProxyCache.entries["k-summary"]
	_, hasAvatar := desktopProxyCache.entries["k-avatar"]
	desktopProxyCache.Unlock()

	if hasA || hasATerm {
		t.Fatalf("expected proj-a entries evicted on 403, got hasA=%v hasATerm=%v", hasA, hasATerm)
	}
	if !hasB || !hasSummary || !hasAvatar {
		t.Fatalf("project-scoped 403 must not evict other entries: hasB=%v hasSummary=%v hasAvatar=%v", hasB, hasSummary, hasAvatar)
	}

	invalidateDesktopProxyCacheOnAuthStatus("owner", "conn-1", "/api/crew-teams/proj-a/tab", http.StatusUnauthorized)

	desktopProxyCache.Lock()
	remaining := len(desktopProxyCache.entries)
	desktopProxyCache.Unlock()
	if remaining != 0 {
		t.Fatalf("expected full connection cache wipe on 401, remaining=%d", remaining)
	}
}

// #8602: an online project member admitted solely via a company Team (team.json missing or On=false,
// direct Users empty) must be able to read /tab and /terminal-agents without getting reason=not_team_project,
// while /folders, team writes, and outsiders stay refused.
func TestCrewTeamTabAndTerminalAgentsAdmitCompanyTeamMemberWhenTeamOff(t *testing.T) {
	api, project, _ := companyTeamsTestProject(t, "customer")
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	bob := &UserClaims{UserID: "bob", Username: "bob"}
	cara := &UserClaims{UserID: "cara", Username: "cara"}

	created, refusal := api.companyTeamsDo(owner, "create", "", "Engineering", "")
	if refusal != nil || created.Team == nil {
		t.Fatalf("create company team: %+v", refusal)
	}
	teamID := created.Team.ID
	if _, refusal := api.companyTeamsDo(owner, "add_person", teamID, "", "bob"); refusal != nil {
		t.Fatalf("add bob to company team: %+v", refusal)
	}
	if code := companyTeamLink(t, api, project, teamID, apicontract.CrewPeopleMoveTeamAdd); code != http.StatusOK {
		t.Fatalf("link company team to project: status=%d", code)
	}

	router := mux.NewRouter()
	api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())

	call := func(method, path string, claims *UserClaims, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if claims != nil {
			r = r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}

	assertForbiddenReason := func(t *testing.T, w *httptest.ResponseRecorder, wantReason string) {
		t.Helper()
		if w.Code != http.StatusForbidden {
			t.Fatalf("status=%d want 403 body=%s", w.Code, w.Body.String())
		}
		var errBody struct {
			Error struct {
				Reason string `json:"reason"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &errBody); err != nil {
			t.Fatalf("decode 403 body %q: %v", w.Body.String(), err)
		}
		if wantReason != "" && errBody.Error.Reason != wantReason {
			t.Fatalf("reason=%q want %q (body=%s)", errBody.Error.Reason, wantReason, w.Body.String())
		}
	}

	checkMemberAllowedAndBoundaries := func(t *testing.T) {
		t.Helper()
		// Company-Team-only member reads /tab -> 200 online_team with owner + bob in People and TeamPanel populated.
		tabW := call(http.MethodGet, "/api/crew-teams/"+project+"/tab", bob, "")
		if tabW.Code != http.StatusOK {
			t.Fatalf("bob GET /tab status=%d want 200 body=%s", tabW.Code, tabW.Body.String())
		}
		var tabReply crewTeamTabReply
		if err := json.Unmarshal(tabW.Body.Bytes(), &tabReply); err != nil {
			t.Fatalf("decode /tab reply: %v", err)
		}
		if tabReply.PanelKind != "online_team" {
			t.Fatalf("panel_kind=%q want online_team", tabReply.PanelKind)
		}
		if tabReply.TeamPanel == nil {
			t.Fatalf("expected team_panel populated for online_team member")
		}
		if tabReply.Team.CanManage {
			t.Fatalf("expected non-builder company-Team member can_manage=false")
		}
		seenOwner, seenBob := false, false
		for _, p := range tabReply.People {
			if p.UserID == "owner" {
				seenOwner = true
			}
			if p.UserID == "bob" {
				seenBob = true
			}
		}
		if !seenOwner || !seenBob {
			t.Fatalf("expected owner and bob in tab.people, got %+v", tabReply.People)
		}

		// Company-Team-only member reads /terminal-agents -> 200 (not 403 reason=not_team_project).
		termW := call(http.MethodGet, "/api/crew-teams/"+project+"/terminal-agents", bob, "")
		if termW.Code != http.StatusOK {
			t.Fatalf("bob GET /terminal-agents status=%d want 200 body=%s", termW.Code, termW.Body.String())
		}
		var termReply struct {
			Agents []crewOwnTerminalAgent `json:"agents"`
		}
		if err := json.Unmarshal(termW.Body.Bytes(), &termReply); err != nil {
			t.Fatalf("decode /terminal-agents reply: %v", err)
		}

		// /folders must stay refused for non-builder company-Team members (no folder browsing widening).
		foldersW := call(http.MethodGet, "/api/crew-teams/"+project+"/folders", bob, "")
		assertForbiddenReason(t, foldersW, "not_team_member")

		// Online projects refuse the Mac Team toggle before it reaches a role check.
		writeW := call(http.MethodPut, "/api/crew-teams/"+project, bob, `{"on":true,"name":"Hijack"}`)
		var denied struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if writeW.Code != http.StatusConflict || json.Unmarshal(writeW.Body.Bytes(), &denied) != nil || denied.Error.Code != "server_crew" {
			t.Fatalf("member PUT status=%d want 409 server_crew body=%s", writeW.Code, writeW.Body.String())
		}
		// Exercise the authorization check itself, not just the unsupported toggle.
		put := httptest.NewRequest(http.MethodPut, "/api/crew-teams/"+project, nil)
		put = mux.SetURLVars(put.WithContext(context.WithValue(put.Context(), UserContextKey, bob)), map[string]string{"project": project})
		refused := httptest.NewRecorder()
		if _, _, ok := crewTeamForTab(refused, put, true); ok {
			t.Fatal("company Team reader admitted to Team writes")
		}
		assertForbiddenReason(t, refused, "not_team_project")

		// Outsider (not in company Team) still gets 403 reason=not_team_project on /tab and /terminal-agents.
		assertForbiddenReason(t, call(http.MethodGet, "/api/crew-teams/"+project+"/tab", cara, ""), "not_team_project")
		assertForbiddenReason(t, call(http.MethodGet, "/api/crew-teams/"+project+"/terminal-agents", cara, ""), "not_team_project")
	}

	t.Run("no team.json", checkMemberAllowedAndBoundaries)

	if err := writeCrewTeam(crewTeam{ProjectID: project, OwnerID: "owner", Name: "Engineering Project", On: false, People: []crewTeamPerson{}}); err != nil {
		t.Fatal(err)
	}
	t.Run("team.json on=false", checkMemberAllowedAndBoundaries)

	// Removing bob from the company Team revokes /tab and /terminal-agents immediately.
	if _, refusal := api.companyTeamsDo(owner, "remove_person", teamID, "", "bob"); refusal != nil {
		t.Fatalf("remove bob from company team: %+v", refusal)
	}
	t.Run("revoked after leaving company team", func(t *testing.T) {
		assertForbiddenReason(t, call(http.MethodGet, "/api/crew-teams/"+project+"/tab", bob, ""), "not_team_project")
		assertForbiddenReason(t, call(http.MethodGet, "/api/crew-teams/"+project+"/terminal-agents", bob, ""), "not_team_project")
	})
}
