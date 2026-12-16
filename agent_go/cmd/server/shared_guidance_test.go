package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
)

func TestSharedGuidanceNextUseAndLastGrant(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"other","products":["work"]}]}`)
	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	owner := companyskills.Actor{UserID: "owner"}
	person := &UserClaims{UserID: "other"}
	ctx := context.WithValue(context.Background(), UserContextKey, person)
	setTeam := func(id string, member bool) {
		team := crewTeam{ProjectID: id, OwnerID: "owner", On: true, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}}
		if member {
			team.People = []crewTeamPerson{{UserID: person.UserID}}
		}
		if e := writeCrewTeam(team); e != nil {
			t.Fatal(e)
		}
	}
	setTeam("first", true)
	setTeam("second", true)
	var stream sharedSubscription
	frames := 0
	refresh := func(want int) {
		t.Helper()
		err := stream.update(ctx, person, "", func(frame any) error {
			if len(frame.(map[string]any)) != 3 {
				t.Error("notification contains more than revision and routing")
			}
			frames++
			return nil
		})
		if err != nil || frames != want {
			t.Fatalf("frames=%d want=%d err=%v", frames, want, err)
		}
	}
	refresh(1)
	publish := func(body string) {
		files := []companyskills.SkillFileInput{{Path: "plugin.json", Content: `{"name":"toolkit","description":"Example package"}`}, {Path: "skills/one/SKILL.md", Content: "---\nname: one\ndescription: example\n---\n" + body}, {Path: "skills/one/references/info.md", Content: body}}
		opts := companyskills.PublishOptions{AllowPlugin: true, Access: "users", AllowedTeams: []string{"first", "second"}}
		preview, e := store.PublishWithOptions(owner, "", files, opts)
		if e != nil {
			t.Fatal(e)
		}
		opts.PluginPreview = preview.PluginPreview
		if _, e = store.PublishWithOptions(owner, "", files, opts); e != nil {
			t.Fatal(e)
		}
		select {
		case <-stream.changed:
		default:
			t.Fatal("committed release did not notify connected clients")
		}
	}
	publish("v1")
	refresh(2)
	list, e := serveSharedGuidance(ctx, "", "")
	if e != nil || len(list.Guides) != 1 || list.Guides[0].ID != "toolkit:one" {
		t.Fatalf("overlapping grants: %v %#v", e, list.Guides)
	}
	check := func(body string) {
		t.Helper()
		got, e := serveSharedGuidance(ctx, "toolkit:one", "")
		if e != nil || !strings.HasSuffix(got.Content, body) {
			t.Fatalf("missing current guide %s: %v", body, e)
		}
		ref, e := serveSharedGuidance(ctx, "toolkit:one", "references/info.md")
		if e != nil || ref.Content != body || got.Version != ref.Version {
			t.Fatalf("wrong supporting file %s: %v", body, e)
		}
	}
	check("v1")
	publish("v2")
	refresh(3)
	check("v2")
	setTeam("first", false)
	refresh(3)
	check("v2")
	setTeam("second", false)
	refresh(4)
	if _, err := serveSharedGuidance(ctx, "toolkit:one", ""); err == nil {
		t.Fatal("revocation did not remove indexed content")
	}
	if _, err := store.PublishFor(owner, "example", []companyskills.SkillFileInput{{Path: "SKILL.md", Content: "---\nname: example\ndescription: example\n---\ncompany"}}, "company", nil); err != nil {
		t.Fatal(err)
	}
	if got, e := serveSharedGuidance(ctx, "example", ""); e != nil || !strings.HasSuffix(got.Content, "company") {
		t.Fatal("company skill requires install", e)
	}
}

func TestSharedPickerPreservesPersonalNamesAndHidesOptOut(t *testing.T) {
	out := nativeSkillCatalog{Skills: []nativeSkillChoice{{ID: "project:one", Name: "one"}, {ID: "company:quiet", Name: "quiet"}}}
	mergeSharedChoices(&out, []sharedGuide{{ID: "toolkit:one"}, {ID: "quiet", Hidden: true}}, "codex-cli")
	if len(out.Skills) != 2 || out.Skills[0].ID != "project:one" || out.Skills[1].Name != "toolkit:one" || out.Skills[1].Shortcut != "one" {
		t.Fatal(out.Skills)
	}
}

func TestLocalPickerSharedChoicesNonBlockingAndInvalidation(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	docsDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	resetRemoteCompanySkillsCacheForTest()
	t.Cleanup(resetRemoteCompanySkillsCacheForTest)

	owners := withProjectOwnerRegistry(t)
	project := t.TempDir()
	recognitionWrite(t, filepath.Join(project, ".agentworks/settings/product.json"), `{"id":"demo","product":"work"}`)
	if err := owners.Register(projectOwnerRecord{Product: "work", Folder: "demo", ProjectID: "demo", OwnerID: "default", LocalRoot: project}); err != nil {
		t.Fatal(err)
	}

	var (
		mu           sync.Mutex
		listCalls    int
		version      = "v1"
		guides       = []sharedGuide{{ID: "toolkit:one", Description: "Guide one", Version: "v1"}}
		guideBody    = "body-v1"
		blockFirst   = true
		firstArrived = make(chan struct{})
		releaseFirst = make(chan struct{})
	)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api"+sharedGuidancePath {
			externalError(w, http.StatusNotFound, "NOT_FOUND", "not found")
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			mu.Lock()
			listCalls++
			shouldBlock := blockFirst && listCalls == 1
			mu.Unlock()
			if shouldBlock {
				close(firstArrived)
				<-releaseFirst
			}
			mu.Lock()
			reply := sharedReply{Version: version, Guides: append([]sharedGuide(nil), guides...)}
			mu.Unlock()
			externalJSON(w, reply)
			return
		}
		mu.Lock()
		reply := sharedReply{Version: version, Content: guideBody, Files: []string{"SKILL.md"}}
		mu.Unlock()
		externalJSON(w, reply)
	}))
	defer remote.Close()

	if err := writeDesktopConnections("default", []desktopConnection{{
		ID:     "srv-company",
		Name:   "Example Corp",
		Server: remote.URL,
		Token:  "jwt-token",
		User:   UserInfo{ID: "u-alex", Username: "alex"},
	}}); err != nil {
		t.Fatal(err)
	}

	makeReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/skills/invocation?workspace_path=Crew%2Fdemo", nil)
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "default", Username: "default"}))
	}

	// 1) Cold picker open returns immediately without waiting on remote HTTPS.
	var cold nativeSkillCatalog
	source, pending := appendSharedChoicesForPicker(makeReq(), &cold, "codex-cli", false)
	if source != "cold_async" || !pending || len(cold.Skills) != 0 {
		t.Fatalf("cold picker: source=%q pending=%t skills=%d", source, pending, len(cold.Skills))
	}
	select {
	case <-firstArrived:
	case <-time.After(2 * time.Second):
		t.Fatal("background shared guidance refresh did not start")
	}

	// 2) wait_shared joins the in-flight singleflight without duplicating the remote fetch.
	waitDone := make(chan struct{})
	var waited nativeSkillCatalog
	var waitSource string
	var waitPending bool
	go func() {
		defer close(waitDone)
		waitSource, waitPending = appendSharedChoicesForPicker(makeReq(), &waited, "codex-cli", true)
	}()
	close(releaseFirst)
	select {
	case <-waitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("wait_shared did not complete")
	}
	if waitPending || (waitSource != "live" && waitSource != "cache_fresh") || len(waited.Skills) != 1 || waited.Skills[0].ID != "shared:toolkit:one" {
		t.Fatalf("wait_shared: source=%q pending=%t skills=%+v", waitSource, waitPending, waited.Skills)
	}
	mu.Lock()
	callsAfterFirst := listCalls
	mu.Unlock()
	if callsAfterFirst != 1 {
		t.Fatalf("expected singleflight deduplication (1 remote list call), got %d", callsAfterFirst)
	}

	// 3) Warm subsequent picker open hits cache with zero extra remote calls.
	var warm nativeSkillCatalog
	source, pending = appendSharedChoicesForPicker(makeReq(), &warm, "codex-cli", false)
	if source != "cache_fresh" || pending || len(warm.Skills) != 1 || warm.Skills[0].ID != "shared:toolkit:one" {
		t.Fatalf("warm picker: source=%q pending=%t skills=%+v", source, pending, warm.Skills)
	}
	mu.Lock()
	if listCalls != 1 {
		mu.Unlock()
		t.Fatalf("warm cache hit triggered remote call: %d", listCalls)
	}
	// 4) Real-time skills_changed invalidation drops revoked guide immediately.
	version = "v2"
	guides = []sharedGuide{{ID: "toolkit:two", Description: "Guide two", Version: "v2"}}
	guideBody = "body-v2"
	blockFirst = false
	mu.Unlock()

	invalidateRemoteCompanySkillsCache("default", "srv-company")
	var afterRevoke nativeSkillCatalog
	source, pending = appendSharedChoicesForPicker(makeReq(), &afterRevoke, "codex-cli", false)
	if source != "cold_async" || !pending || len(afterRevoke.Skills) != 0 {
		t.Fatalf("post-invalidation picker served stale/revoked guide: source=%q pending=%t skills=%+v", source, pending, afterRevoke.Skills)
	}
	var refreshed nativeSkillCatalog
	source, pending = appendSharedChoicesForPicker(makeReq(), &refreshed, "codex-cli", true)
	if pending || len(refreshed.Skills) != 1 || refreshed.Skills[0].ID != "shared:toolkit:two" {
		t.Fatalf("refreshed picker missing v2 guide: source=%q pending=%t skills=%+v", source, pending, refreshed.Skills)
	}

	// 5) Actual read_skill guidance stays live even when the discovery list cache is warm.
	mu.Lock()
	version = "v3"
	guideBody = "body-v3"
	mu.Unlock()
	live, err := appSharedGuidance(context.Background(), "default", "Crew/demo", "toolkit:two", "")
	if err != nil || live.Content != "body-v3" || live.Version != "v3" {
		t.Fatalf("appSharedGuidance did not read live release: err=%v reply=%+v", err, live)
	}
}
