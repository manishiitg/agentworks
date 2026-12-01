package server

import (
	"bytes"
	"context"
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
