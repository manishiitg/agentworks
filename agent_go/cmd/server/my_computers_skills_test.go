package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

// #7107: a skill on all a person's computers is theirs alone: another person, an access token or a web page cannot
// read or change it, it may hold scripts without an administrator, and a different one is not replaced unasked.
func TestMySkillsAreOnlyThePersonsOwn(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AUTH_SECRET", strings.Repeat("k", 32))
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	newOwnerVaultFake(t)
	api := &StreamingAPI{}
	router := mux.NewRouter()
	api.registerVaultMeRoutes(router.PathPrefix("/api").Subrouter())
	call := func(claims *UserClaims, method, path, body, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	alice := &UserClaims{UserID: "alice", Username: "alice"}
	bob := &UserClaims{UserID: "bob", Username: "bob"}
	token := &UserClaims{UserID: "alice", Username: "alice", AccessToken: &accesstokens.Token{Scopes: []string{"workflows:read"}}}
	skill := func(line string) string {
		return `{"files":[{"path":"SKILL.md","content":"---\nname: notes\ndescription: d\n---\n` + line + `"},{"path":"scripts/run.py","content":"print(1)"}]`
	}
	const route = "/api/my-skills/notes"

	if w := call(alice, "PUT", route, skill("one")+"}", ""); w.Code != 200 || vaultHomeSince("alice") == 0 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"token read":   call(token, "GET", route, "", ""),
		"token save":   call(token, "PUT", route, skill("two")+`,"replace":true}`, ""),
		"page save":    call(alice, "PUT", route, skill("two")+`,"replace":true}`, "https://page.example.com"),
		"page removal": call(alice, "DELETE", route, "", "https://page.example.com"),
	} {
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", name, w.Code)
		}
	}
	if w := call(bob, "GET", route, "", ""); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "one") {
		t.Fatalf("another person read the skill: %d", w.Code)
	}
	if w := call(bob, "DELETE", route, "", ""); w.Code != 200 {
		t.Fatalf("removing nothing: %d", w.Code)
	}
	if w := call(alice, "PUT", route, skill("two")+"}", ""); w.Code != http.StatusConflict {
		t.Fatalf("a different skill was replaced unasked: %d", w.Code)
	}
	if w := call(alice, "GET", route, "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "one") || !strings.Contains(w.Body.String(), "print(1)") {
		t.Fatalf("own skill: %d %s", w.Code, w.Body.String())
	}
	if w := call(alice, "PUT", route, skill("two")+`,"replace":true}`, ""); w.Code != 200 {
		t.Fatalf("replace: %d", w.Code)
	}
	if w := call(alice, "DELETE", route, "", ""); w.Code != 200 {
		t.Fatalf("remove: %d", w.Code)
	}
	if w := call(alice, "GET", "/api/my-skills", "", ""); w.Code != 200 || strings.Contains(w.Body.String(), "notes") {
		t.Fatalf("list after removing: %d %s", w.Code, w.Body.String())
	}
}
