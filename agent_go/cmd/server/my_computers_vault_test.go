package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/chathistory"
)

// #7107: a person's Mac saves and reads only that person's own keys on their server. A key an administrator gave them
// is not "their own", a different value is never replaced without asking, and an access token or a web page gets nothing.
func TestVaultMeKeepsOnlyThePersonsOwnKeysForTheirComputers(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AUTH_SECRET", strings.Repeat("k", 32))
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	vault := newOwnerVaultFake(t)
	store, err := chathistory.NewFilesystemStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{chatStore: store}
	vault.seed(t, api, "alice", "", "OWN_KEY", "own-value")
	vault.seed(t, api, "alice", "Workflow/shared", "GIVEN_KEY", "given-value")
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
	token := &UserClaims{UserID: "alice", Username: "alice", AccessToken: &accesstokens.Token{Scopes: []string{"workflows:read"}}}
	const route = "/api/vault/me/secret/"

	if w := call(alice, "GET", "/api/vault/me/keys", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "OWN_KEY") || strings.Contains(w.Body.String(), "GIVEN_KEY") || strings.Contains(w.Body.String(), "own-value") {
		t.Fatalf("own keys: %d %s", w.Code, w.Body.String())
	}
	if w := call(alice, "GET", route+"GIVEN_KEY?own=1", "", ""); w.Code != 404 {
		t.Fatalf("a key that is not the person's own was returned: %d", w.Code)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"access token": call(token, "PUT", route+"NEW_KEY", `{"value":"v"}`, ""),
		"web page":     call(alice, "PUT", route+"NEW_KEY", `{"value":"v"}`, "https://page.example.com"),
		"delete":       call(alice, "DELETE", route+"OWN_KEY", "", "https://page.example.com"),
	} {
		if w.Code != 403 {
			t.Fatalf("%s changed a key: %d", name, w.Code)
		}
	}
	if w := call(alice, "PUT", route+"OWN_KEY", `{"value":"other"}`, ""); w.Code != 409 {
		t.Fatalf("a different value was replaced without asking: %d %s", w.Code, w.Body.String())
	}
	if w := call(alice, "PUT", route+"OWN_KEY", `{"value":"other","replace":true}`, ""); w.Code != 200 || vaultHomeSince("alice") == 0 {
		t.Fatalf("replace: %d %s", w.Code, w.Body.String())
	}
	if w := call(alice, "GET", route+"OWN_KEY?own=1", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"other"`) {
		t.Fatalf("saved key: %d", w.Code)
	}
	if w := call(alice, "DELETE", route+"OWN_KEY", "", ""); w.Code != 200 {
		t.Fatalf("delete: %d", w.Code)
	}
	if w := call(alice, "GET", route+"OWN_KEY", "", ""); w.Code != 404 {
		t.Fatalf("a removed key was still returned: %d", w.Code)
	}
}

// #7107: with several server sign-ins every computer must agree which one holds the person's items: the one that
// already received some, whatever this Mac's projects are linked to. A Mac project takes only the person's own keys
// from it, and only under a name this Mac's Vault does not have.
func TestAProjectOnTheMacUsesThePersonsKeysFromTheirHomeServer(t *testing.T) {
	desktopTestEnvironment(t)
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	resetServerVaultSecretCache()
	resetMyComputersVaultCaches()
	t.Cleanup(resetServerVaultSecretCache)
	t.Cleanup(resetMyComputersVaultCaches)
	asked := []string{}
	serve := func(keys []string, since int64) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name, isSecret := strings.CutPrefix(r.URL.Path, "/api/vault/me/secret/")
			switch {
			case r.URL.Path == "/api/vault/me/keys":
				_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys, "home_since": since})
			case isSecret:
				asked = append(asked, name+"?"+r.URL.RawQuery)
				_ = json.NewEncoder(w).Encode(map[string]any{"value": "from-home"})
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(s.Close)
		return s
	}
	other, home := serve([]string{"MINE"}, 0), serve([]string{"MINE", "TAKEN"}, 1700000000)
	if err := writeDesktopConnections("alice", []desktopConnection{{ID: "aaaaaaaa1", Server: other.URL, Token: "t"}, {ID: "bbbbbbbb1", Server: home.URL, Token: "t"}}); err != nil {
		t.Fatal(err)
	}
	if c, ok := homeVaultServer(context.Background(), "alice"); !ok || c.ID != "bbbbbbbb1" {
		t.Fatalf("home server: %s %t", c.ID, ok)
	}
	selection := []string{"VLT_ABCD__MINE", "TAKEN", "NOT_MINE"}
	got := (&StreamingAPI{}).addServerVaultSelected(context.Background(), "alice", "Crew/mac-project", []resolvedSecret{{Name: "TAKEN", Value: "this-mac"}}, &selection)
	if len(got) != 2 || got[0].Value != "this-mac" || got[1].Name != "MINE" || got[1].Value != "from-home" {
		t.Fatalf("keys of the turn: %+v", got)
	}
	if len(asked) != 1 || asked[0] != "VLT_ABCD__MINE?own=1" {
		t.Fatalf("asked the server for %v", asked)
	}
}
