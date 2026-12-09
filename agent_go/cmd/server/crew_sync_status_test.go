package server

import (
	"bytes"
	"context"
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
