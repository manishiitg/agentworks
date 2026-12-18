package server

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/gorilla/mux"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestArtifactGrantIsolation(t *testing.T) {
	dir := t.TempDir()
	q := artifactGrantRequest{Mode: "publish", Access: "people", Page: "one", Project: "source", Revision: "first", HTML: "<p>first</p>"}
	run := func(owner string, q artifactGrantRequest, ids ...string) artifactGrant {
		rows, err := artifactGrants(dir, "https://example.com", owner, q, ids)
		if err != nil || len(rows) != 1 || rows[0].HTML != "" {
			t.Fatalf("metadata: %v", err)
		}
		return rows[0]
	}
	a := run("owner", q, "reader")
	if a.ID != run("owner", q, "reader").ID {
		t.Fatal("duplicate grant")
	}
	q.Page = "two"
	b := run("owner", q, "other")
	q.Page = "one"
	q.Access = "public"
	p := run("owner", q)
	if a.ID == p.ID || !strings.Contains(p.URL, "/p/") || !strings.Contains(a.URL, "/d/") {
		t.Fatal("audiences not separate")
	}
	read := func(id string) artifactGrant {
		g, e := readArtifactGrant(dir, id)
		if e != nil {
			t.Fatal(e)
		}
		return g
	}
	if !read(a.ID).visibleTo("reader", false) || read(a.ID).visibleTo("other", false) || read(a.ID).visibleTo("", true) || read(a.ID).visibleTo("", false) || read(b.ID).visibleTo("reader", false) || !read(p.ID).visibleTo("", true) {
		t.Fatal("wrong audience")
	}
	for _, mode := range []string{"inspect", "update", "revoke", "recipients"} {
		_, err := artifactGrants(dir, "", "reader", artifactGrantRequest{Mode: mode, ID: a.ID}, nil)
		if err != missingArtifactGrant {
			t.Fatalf("nonowner %s: %v", mode, err)
		}
	}
	q.Mode = "update"
	q.ID = a.ID
	q.Version = 1
	q.Access = "people"
	q.Revision = "new"
	q.HTML = "<p>new</p>"
	if run("owner", q).URL != a.URL || read(a.ID).HTML != q.HTML || read(p.ID).HTML == q.HTML {
		t.Fatal("update crossed snapshots")
	}
	if _, e := artifactGrants(dir, "", "owner", q, nil); e == nil {
		t.Fatal("stale update")
	}
	q.Mode = "recipients"
	q.Version = 2
	run("owner", q, "other")
	if read(a.ID).visibleTo("reader", false) || !read(a.ID).visibleTo("other", false) {
		t.Fatal("recipient revocation")
	}
	for _, id := range []string{a.ID, p.ID} {
		if _, e := artifactGrants(dir, "", "owner", artifactGrantRequest{Mode: "revoke", ID: id}, nil); e != nil {
			t.Fatal(e)
		}
		if _, e := readArtifactGrant(dir, id); e != missingArtifactGrant {
			t.Fatal("revoked copy accessible")
		}
	}
	if !read(b.ID).visibleTo("other", false) {
		t.Fatal("sibling changed")
	}
	q.Mode = "update"
	q.Version = 3
	if _, e := artifactGrants(dir, "", "owner", q, nil); e != missingArtifactGrant {
		t.Fatal("late update recreated grant")
	}
}

func TestArtifactGrantHTTP(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AUTH_SECRET", strings.Repeat("x", 32))
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","products":["work"]},{"id":"reader","email":"reader@example.com","role":"member","products":["work"]},{"id":"outsider","role":"member","products":["work"]}]}`)
	t.Setenv("PUBLIC_URL", "https://app.example.com")
	t.Setenv("MULTI_USER_MODE", "true")
	router := mux.NewRouter()
	api := router.PathPrefix("/api").Subrouter()
	f.api.registerDashboardShortLinkRoutes(api)
	f.api.registerDashboardPublicRoutes(router)
	api.HandleFunc("/dashboards", f.api.handleDashboards)
	request := func(actor, path string, data any, want int) string {
		t.Helper()
		method := "GET"
		if data != nil {
			method = "POST"
		}
		raw, _ := json.Marshal(data)
		var c *UserClaims
		if actor != "" {
			c = &UserClaims{UserID: actor, Username: actor}
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		if c != nil {
			req = req.WithContext(context.WithValue(req.Context(), UserContextKey, c))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d want %d: %.160s", actor, method, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	q := artifactGrantRequest{Mode: "publish", Access: "people", Account: "owner", Emails: []string{"reader@example.com"}, Project: "source", Page: "example", Revision: "rev", HTML: "<p>sample-page</p>"}
	send := func() string {
		data := request("owner", "/api/dashboards/artifact-share", q, 200)
		var out struct {
			Shares []artifactGrant `json:"shares"`
		}
		if json.Unmarshal([]byte(data), &out) != nil || len(out.Shares) != 1 {
			t.Fatal("no share")
		}
		return out.Shares[0].ID
	}
	id := send()
	path := "/api/dashboards/by-code/" + id
	// The person named gets a "shared with you" notice; the sharer and anyone else get none (#8983).
	notices := func(who string) []artifactShareNotice {
		return artifactShareNotices(&UserClaims{UserID: who, Username: who})
	}
	first := notices("reader")
	if len(first) != 1 || first[0].Kind != "people" || first[0].URL != "/d/"+id || first[0].By != "owner" || len(notices("owner")) != 0 || len(notices("outsider")) != 0 {
		t.Fatalf("shared-with-you notices: %+v", first)
	}
	// A Mac carries a server's notices as full links there: a bare /d/ link replaced the Mac app window (#8983 follow-up).
	if on := artifactShareNoticesOn("https://team.example.com/", first); on[0].URL != "https://team.example.com/d/"+id || first[0].URL != "/d/"+id {
		t.Fatalf("carried notice link: %q", on[0].URL)
	}
	if !strings.Contains(request("reader", path, nil, 200), "sample-page") {
		t.Fatal("missing copy")
	}
	request("outsider", path, nil, 404)
	request("", path, nil, 404)
	request("", "/p/"+id, nil, 404)
	request("reader", path+"/comments", map[string]any{"action": "add", "text": "feedback"}, 200)
	if !strings.Contains(request("owner", path+"/comments", nil, 200), "feedback") {
		t.Fatal("no discussion")
	}
	request("outsider", path+"/comments", nil, 404)
	q.Access = "public"
	q.Emails = nil
	public := send()
	// A link clicked in a public page opens (#9000): the page's frame may navigate the tab on a click.
	if page := request("", "/p/"+public, nil, 200); !strings.Contains(page, `allow-top-navigation-by-user-activation allow-popups`) || !strings.Contains(page, `&lt;base target=&#34;_top&#34;&gt;`) {
		t.Fatal("public page blocks link clicks")
	}
	if strings.Contains(request("reader", "/api/dashboards/by-code/"+public+"/comments", nil, 200), "feedback") {
		t.Fatal("leaked discussion")
	}
	// An explicit update replaces just the named copy, not the public one.
	q.Mode, q.Access, q.ID, q.Version = "update", "people", id, 1
	q.HTML, q.Revision = "<p>reviewed-second</p>", "second"
	request("outsider", "/api/dashboards/artifact-share", q, 404)
	if send() != id || !strings.Contains(request("reader", path, nil, 200), "reviewed-second") {
		t.Fatal("update changed the address or failed to replace the named snapshot")
	}
	if again := notices("reader"); len(again) != 1 || again[0].At != first[0].At {
		t.Fatalf("an update is not a new share: %+v", again)
	}
	// An open page learns of the new version: signed-in by ?check=1, public through its hidden version frame (#8935).
	if !strings.Contains(request("reader", path+"?check=1", nil, 200), `"version":"second"`) {
		t.Fatal("signed-in check did not report the new version")
	}
	if !strings.Contains(request("", "/p/"+public, nil, 200), "This page was updated") || !strings.Contains(request("", "/p/"+public+"/version", nil, 200), `awPageVersion:"rev"`) {
		t.Fatal("public page lacks its update check")
	}
	request("", "/p/"+id+"/version", nil, 404)
	request("outsider", path, nil, 404)
	request("owner", "/api/dashboards/artifact-share", q, 409)
	revoke := map[string]any{"action": "artifact_share", "mode": "revoke", "share_id": id}
	request("outsider", "/api/dashboards", revoke, 404)
	request("owner", "/api/dashboards", revoke, 200)
	request("reader", path, nil, 404)
	request("reader", path+"/comments", nil, 404)
	if page := request("", "/p/"+public, nil, 200); !strings.Contains(page, "sample-page") || strings.Contains(page, "reviewed-second") {
		t.Fatal("named update or revocation affected public copy")
	}
	revoke["share_id"] = public
	request("owner", "/api/dashboards", revoke, 200)
	request("", "/p/"+public, nil, 404)
	request("", "/p/"+public+"/version", nil, 404)
}
