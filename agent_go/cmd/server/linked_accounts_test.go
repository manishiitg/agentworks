package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/chathistory"
)

// #7107: an account gets another account's keys and skills only after that other account itself confirmed, never by
// asking, by confirming its own ask or with an access token; unlinking ends it at once.
func TestAnotherAccountsKeysAreReachedOnlyAfterItConfirmed(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AUTH_SECRET", strings.Repeat("k", 32))
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","email":"alice@example.com","can_create":true},{"id":"alice2","username":"alice2","email":"alice2@example.com","can_create":true},{"id":"bob","username":"bob","email":"bob@example.com","can_create":true}]}`)
	vault := newOwnerVaultFake(t)
	store, err := chathistory.NewFilesystemStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{chatStore: store}
	vault.seed(t, api, "alice", "", "FIRST_KEY", "first-value")
	vault.seed(t, api, "alice2", "", "SECOND_KEY", "second-value")
	router := mux.NewRouter()
	api.registerVaultMeRoutes(router.PathPrefix("/api").Subrouter())
	call := func(user, method, path, body string) *httptest.ResponseRecorder {
		claims := &UserClaims{UserID: user, Username: user}
		if user == "token" {
			claims = &UserClaims{UserID: "alice2", Username: "alice2", AccessToken: &accesstokens.Token{Scopes: []string{"workflows:read"}}}
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	const second = "/api/vault/me/secret/SECOND_KEY?own=1"
	const links = "/api/account/links"
	if w := call("alice2", "PUT", "/api/my-skills/notes", `{"files":[{"path":"SKILL.md","content":"---\nname: notes\ndescription: d\n---\nx"}]}`); w.Code != 200 {
		t.Fatalf("skill: %d %s", w.Code, w.Body.String())
	}

	if w := call("alice", "POST", links, `{"account":"alice2@example.com"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "waiting") {
		t.Fatalf("ask: %d %s", w.Code, w.Body.String())
	}
	if w := call("alice", "POST", links+"/alice2", ""); w.Code == 200 {
		t.Fatal("an account confirmed its own ask")
	}
	if w := call("bob", "POST", links+"/alice", ""); w.Code == 200 {
		t.Fatal("an account that was not asked confirmed")
	}
	if w := call("token", "POST", links+"/alice", ""); w.Code == 200 {
		t.Fatal("an access token confirmed")
	}
	if w := call("alice", "GET", second, ""); w.Code != http.StatusNotFound {
		t.Fatalf("a key was reached before the other account confirmed: %d", w.Code)
	}

	if w := call("alice2", "POST", links+"/alice", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "linked") {
		t.Fatalf("confirm: %d %s", w.Code, w.Body.String())
	}
	if w := call("alice", "GET", second, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "second-value") {
		t.Fatalf("linked key: %d", w.Code)
	}
	if w := call("alice", "GET", "/api/vault/me/keys", ""); !strings.Contains(w.Body.String(), "FIRST_KEY") || !strings.Contains(w.Body.String(), "SECOND_KEY") {
		t.Fatalf("keys: %s", w.Body.String())
	}
	if w := call("alice", "GET", "/api/my-skills/notes", ""); w.Code != 200 {
		t.Fatalf("linked skill: %d", w.Code)
	}
	if w := call("bob", "GET", second, ""); w.Code != http.StatusNotFound {
		t.Fatalf("someone else reached a linked key: %d", w.Code)
	}

	if w := call("alice", "DELETE", links+"/alice2", ""); w.Code != 200 {
		t.Fatalf("unlink: %d", w.Code)
	}
	if w := call("alice", "GET", second, ""); w.Code != http.StatusNotFound {
		t.Fatalf("a key was reached after unlinking: %d", w.Code)
	}
	if w := call("alice", "GET", "/api/my-skills", ""); strings.Contains(w.Body.String(), "notes") {
		t.Fatalf("a skill was reached after unlinking: %s", w.Body.String())
	}
}
