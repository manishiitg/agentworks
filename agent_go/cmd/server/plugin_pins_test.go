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
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

func TestPluginPinIsolation(t *testing.T) {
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
	p, err := pinForRelease(pinFixtureRelease(), nil)
	if err != nil {
		t.Fatal(err)
	}
	put := func(change pluginPinChange, code int) pluginPinList {
		data, _ := json.Marshal(change)
		w := call(alice, "PUT", pluginPinRoute, string(data), "")
		if w.Code != code {
			t.Fatalf("got %d, want %d: %s", w.Code, code, w.Body.String())
		}
		var list pluginPinList
		if code == 200 && (json.Unmarshal(w.Body.Bytes(), &list) != nil || !validPinList(list)) {
			t.Fatal("invalid response")
		}
		return list
	}
	save := pluginPinChange{ID: p.ID, Save: &p}
	put(pluginPinChange{ID: p.ID, Save: &p, Account: "bob"}, 403)
	first := put(save, 200).Pins[0]
	if first.Version != "1.2.3" {
		t.Fatal("personal release version missing from pin")
	}
	put(save, 409)
	for _, who := range []*UserClaims{bob, token} {
		w := call(who, "GET", pluginPinRoute, "", "")
		if strings.Contains(w.Body.String(), p.ID) || who == token && w.Code == 200 {
			t.Fatal("leaked pin")
		}
	}
	for _, method := range []string{"GET", "PUT"} {
		if w := call(alice, method, pluginPinRoute, "{}", "https://example.com"); w.Code != 403 {
			t.Fatal("web request not denied")
		}
	}
	if w := call(alice, "PUT", pluginPinRoute, `{"files":[],"grant":true}`, ""); w.Code != 400 {
		t.Fatal("accepted extra fields")
	}
	w := call(alice, "GET", pluginPinRoute, "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), first.Revision) || strings.Contains(w.Body.String(), "fixture-local") {
		t.Fatal("expected only portable selection")
	}
	save.Base = first.Revision
	next := put(save, 200).Pins[0]
	if next.Revision == first.Revision {
		t.Fatal("revision reused")
	}
	remove := pluginPinChange{ID: p.ID, Base: first.Revision, Remove: true}
	put(remove, 409)
	remove.Base = next.Revision
	put(pluginPinChange{ID: p.ID, Base: next.Revision}, 400)
	if len(put(remove, 200).Pins) != 0 {
		t.Fatal("forget failed")
	}
	put(save, 409)
}

func pinFixtureRelease() pluginbundle.Release {
	return pluginbundle.Release{ID: strings.Repeat("a", 64), Source: "example/guides", Version: "1.2.3", Digest: strings.Repeat("b", 64), Skills: []pluginbundle.Skill{{Name: "notes", Alias: "fixture-local", Description: "fixture-local", Hash: strings.Repeat("c", 64), GuideHash: strings.Repeat("d", 64)}}}
}
func TestPluginPinFingerprint(t *testing.T) {
	r := pinFixtureRelease()
	p, err := pinForRelease(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Version = "1.2.4"
	if got, e := pinForRelease(r, p.Selected); e != nil || got.Fingerprint == p.Fingerprint {
		t.Fatal("version drift ignored")
	}
	r.Version = "1.2.3"
	r.Digest = strings.Repeat("e", 64)
	r.Skills[0].Alias = "other"
	r.Skills = append(r.Skills, pluginbundle.Skill{Name: "unused"})
	if got, e := pinForRelease(r, p.Selected); e != nil || got.Fingerprint != p.Fingerprint {
		t.Fatal("host aliases or selection changed portable identity")
	}
	if _, e := pinForRelease(r, []string{"missing"}); e == nil {
		t.Fatal("missing guide accepted")
	}
	r.ComponentDigest = strings.Repeat("f", 64)
	if got, e := pinForRelease(r, p.Selected); e != nil || got.Fingerprint == p.Fingerprint {
		t.Fatal("component drift")
	}
	r.ComponentDigest = ""
	r.Skills[0].Hash = strings.Repeat("a", 64)
	if got, e := pinForRelease(r, p.Selected); e != nil || got.Fingerprint == p.Fingerprint {
		t.Fatal("supporting file drift")
	}
	for _, src := range []string{"zip", "native:abc", "/local/plugin", "example/repo?key=value", "example/../foo", "https://example.com"} {
		p.Source = src
		if p.valid() {
			t.Fatal("nonportable source")
		}
	}
}
func TestPluginPinConsent(t *testing.T) {
	a := []unifiedevents.CodingAgentQuestionAnswer{{ID: "sync_restore", SelectedLabels: []string{"Install personally"}}}
	if !pinApproved(false, a, "sync_restore", "Install personally") || pinApproved(true, a, "sync_restore", "Install personally") || pinApproved(false, a, "sync_save", "Install personally") {
		t.Fatal("approval not scoped")
	}
	a[0].OtherText = "yes"
	if pinApproved(false, a, "sync_restore", "Install personally") {
		t.Fatal("accepted free text")
	}
	r := pinFixtureRelease()
	result := map[string]any{"personal_available": true, "installed": []any{map[string]any{"current": r}}}
	if _, e := personalPinRelease(result, r.ID, r.Digest); e == nil {
		t.Fatal("project release")
	}
	row := map[string]any{"current": r, "hidden": true}
	result["personal"] = []any{row}
	if _, e := personalPinRelease(result, r.ID, r.Digest); e == nil {
		t.Fatal("hidden release")
	}
	row["hidden"] = false
	for _, flag := range []string{"archived", "policy_blocked"} {
		row[flag] = true
		if _, e := personalPinRelease(result, r.ID, r.Digest); e == nil {
			t.Fatal("inactive release synced")
		}
		delete(row, flag)
	}
	if _, e := personalPinRelease(result, r.ID, ""); e == nil {
		t.Fatal("missing base")
	}
	if _, e := personalPinRelease(result, r.ID, r.Digest); e != nil {
		t.Fatal(e)
	}
}

func TestPluginPinHomeAccount(t *testing.T) {
	home := desktopConnection{ID: "home", Server: "https://example.com", User: UserInfo{ID: "alice"}, Token: "fixture"}
	dest := pinDestination{person: "local", remote: &home}
	ctx := context.WithValue(context.Background(), crewTeamTransportKey{}, releaseTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" {
			t.Fatal("sent pins over insecure transport")
		}
		w := httptest.NewRecorder()
		w.WriteString(`{"account":"alice","pins":[]}`)
		return w.Result(), nil
	}))
	if _, err := dest.exchange(ctx, nil); err != nil {
		t.Fatal(err)
	}
	home.User.ID = "bob"
	if _, err := dest.exchange(ctx, nil); err == nil {
		t.Fatal("accepted another account's pins")
	}
	home.User.ID = "alice"
	home.Server = "http://example.com"
	if _, err := dest.exchange(ctx, nil); err == nil {
		t.Fatal("accepted insecure home")
	}
}
