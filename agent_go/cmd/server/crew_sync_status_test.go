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

	"github.com/gorilla/mux"
)

// #4651: GET /api/crew-sync/{project} refusal must explain status-read access
// clearly instead of returning the owner-mutation wording.
func TestCrewSyncStatusReadRefusalWording(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	call := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, "/api/crew-sync/team", bytes.NewReader([]byte(body)))
		} else {
			r = httptest.NewRequest(method, "/api/crew-sync/team", nil)
		}
		r = mux.SetURLVars(r, map[string]string{"project": "team"})
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "stranger", Username: "stranger"}))
		w := httptest.NewRecorder()
		f.api.handleCrewSync(w, r)
		return w
	}

	getRec := call(http.MethodGet, "")
	if getRec.Code != http.StatusForbidden || !strings.Contains(getRec.Body.String(), crewSyncForbiddenCode) {
		t.Fatalf("GET status refusal = %d %s", getRec.Code, getRec.Body.String())
	}
	if strings.Contains(getRec.Body.String(), "change how it is reached") {
		t.Fatalf("GET status refusal used mutation wording: %s", getRec.Body.String())
	}
	if !strings.Contains(getRec.Body.String(), "online status") {
		t.Fatalf("GET status refusal did not explain status read: %s", getRec.Body.String())
	}

	postRec := call(http.MethodPost, `{"action":"status"}`)
	if postRec.Code != http.StatusForbidden || !strings.Contains(postRec.Body.String(), "change how it is reached") {
		t.Fatalf("POST refusal = %d %s", postRec.Code, postRec.Body.String())
	}
}

func TestCrewSyncAndChatPresenceRefusalsIncludeReasonAndDeduplicateLogs(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	syncKey := "crew_sync_status_refused:team-dedupe\x00stranger-dedupe"
	presKey := "chat_presence_refused:team-dedupe\x00agent-1\x00stranger-dedupe"
	logOnChangeLast.Delete(syncKey)
	logOnChangeLast.Delete(presKey)
	t.Cleanup(func() {
		logOnChangeLast.Delete(syncKey)
		logOnChangeLast.Delete(presKey)
	})

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	for i := range 3 {
		r := httptest.NewRequest(http.MethodGet, "/api/crew-sync/team-dedupe", nil)
		r = mux.SetURLVars(r, map[string]string{"project": "team-dedupe"})
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "stranger-dedupe", Username: "stranger-dedupe"}))
		w := httptest.NewRecorder()
		f.api.handleCrewSync(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"reason":"crew_sync_forbidden"`) {
			t.Fatalf("call %d: crew-sync refusal = %d %s", i, w.Code, w.Body.String())
		}
	}

	for i := range 3 {
		r := httptest.NewRequest(http.MethodGet, "/api/crew-teams/team-dedupe/chat-presence?agent_id=agent-1", nil)
		r = mux.SetURLVars(r, map[string]string{"project": "team-dedupe"})
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "stranger-dedupe", Username: "stranger-dedupe"}))
		w := httptest.NewRecorder()
		f.api.handleCrewTeamChatPresence(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"reason":"team_forbidden"`) {
			t.Fatalf("call %d: chat-presence refusal = %d %s", i, w.Code, w.Body.String())
		}
	}

	logs := logBuf.String()
	if got := strings.Count(logs, "[CREW_SYNC] event=status_refused project=team-dedupe caller=stranger-dedupe reason=crew_sync_forbidden"); got != 1 {
		t.Fatalf("expected 1 deduplicated CREW_SYNC refusal log, got %d:\n%s", got, logs)
	}
	if got := strings.Count(logs, "[CHAT_PRESENCE] event=refused project=team-dedupe agent=agent-1 caller=stranger-dedupe reason=team_forbidden"); got != 1 {
		t.Fatalf("expected 1 deduplicated CHAT_PRESENCE refusal log, got %d:\n%s", got, logs)
	}
}

// #8602: an invited Team member (crewRoleUser / ProjectUser) of an online project must get the
// right panel (ChatOnly=false) while staying summary-only and without widening /panel sources.
func TestOnlineProjectUserCrewSyncAllowsTeamPanelWithoutWideningSources(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_PRODUCTS_AVAILABLE_TO_ALL", "")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]}]}`)
	registry := withProjectOwnerRegistry(t)
	folder := "team-online"
	project := "team-online-id"
	root := "Crew/" + folder
	if err := registry.Register(projectOwnerRecord{Product: "work", Folder: folder, ProjectID: project, OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.AddUser("work", folder, "member"); err != nil {
		t.Fatal(err)
	}
	crewTeamWriteGen.Add(1)

	api := &StreamingAPI{}
	claims := &UserClaims{UserID: "member", Username: "member"}
	req := httptest.NewRequest(http.MethodGet, "/api/crew-sync/"+project, nil)
	req = mux.SetURLVars(req, map[string]string{"project": project})
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
	rec := httptest.NewRecorder()
	api.handleCrewSync(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("handleCrewSync status=%d body=%s", rec.Code, rec.Body.String())
	}
	var reply crewSyncReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode crewSyncReply: %v", err)
	}
	if reply.Role != crewRoleUser || !reply.ProjectUser || reply.AccessView != "summary" {
		t.Fatalf("unexpected role/summary for online project user: %+v", reply)
	}
	if reply.ChatOnly {
		t.Fatalf("online Team project user got ChatOnly=true, hiding right panel: %+v", reply)
	}
	if len(reply.AccessTabs) != 0 {
		t.Fatalf("summary-only project user must not gain access tabs: %+v", reply.AccessTabs)
	}

	sources := api.crewPanelSources(req, project, root, crewProjectBinding{OwnerID: "owner", OwnedByCaller: true})
	allowed := map[string]bool{}
	for _, s := range sources {
		if s.allowed {
			allowed[s.id] = true
		}
	}
	if !allowed["access"] {
		t.Fatalf("expected access section allowed for project user, got %+v", allowed)
	}
	for _, forbidden := range []string{"changes", "connections", "browser", "github", "slack_bot", "computer_use", "whatsapp", "schedules", "watchers", "activity", "webhooks", "workflow"} {
		if allowed[forbidden] {
			t.Fatalf("project user widened panel source %q: allowed=%+v", forbidden, allowed)
		}
	}
}
