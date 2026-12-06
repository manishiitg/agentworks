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
