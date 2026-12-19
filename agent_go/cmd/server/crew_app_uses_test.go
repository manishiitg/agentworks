package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// #8041: the left menu's app groups come from each app's saved links, and only people with the project see them.
func TestCrewAppUsesReadsSavedLinksForProjectPeopleOnly(t *testing.T) {
	svc, _, ctx := newCrewCreationTestEnv(t)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	crew, err := svc.CreateCrewProject(ctx, CreateCrewRequest{UserID: "owner", WorkflowPath: "Workflow/build", Title: "Shop", Purpose: "Orders", IdempotencyKey: "app-uses"})
	if err != nil {
		t.Fatal(err)
	}
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member"},{"id":"stranger","username":"stranger","role":"member"}]}`)
	receipt, err := openAppReceipt("links:" + crew.CrewID + ":orders")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(appLinks{Workflows: []string{"refresh", "returns"}, Tables: []string{"orders", "returns"}})
	if err := os.MkdirAll(filepath.Dir(receipt.file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receipt.file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// A moved app remembers where it went, so the menu can put the Mac copy behind the online one.
	recordAppOnline(crew.CrewID, "orders", "online-shop", "app-orders", "https://example.com/d/orders")
	// Its link is the online copy's; an App that is only on this Mac keeps the local one (#9181 follow-up).
	t.Run("link", func(t *testing.T) {
		t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
		for app, want := range map[string]string{"orders": "https://example.com/d/orders", "pricing": "http://127.0.0.1/d/mac"} {
			link := map[string]any{"url": "http://127.0.0.1/d/mac"}
			if addAppOnlineURL(dashboardTarget{Kind: "crew", ID: crew.CrewID}, app, link); link["url"] != want {
				t.Fatalf("%s link: %v, want %s", app, link, want)
			}
		}
	})
	api := &StreamingAPI{projectActions: svc}
	call := func(user string, want int) map[string]crewAppUse {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/api/crew-app-uses?crew_id="+crew.CrewID+"&apps=orders,pricing,../bad", nil).WithContext(internalBotRequestContext(t.Context(), user))
		response := httptest.NewRecorder()
		api.handleCrewAppUses(response, request)
		if response.Code != want {
			t.Fatalf("%s: %d %s", user, response.Code, response.Body.String())
		}
		var out struct {
			Apps map[string]crewAppUse `json:"apps"`
		}
		_ = json.Unmarshal(response.Body.Bytes(), &out)
		return out.Apps
	}
	apps := call("owner", 200)
	if got := apps["orders"]; len(got.Workflows) != 2 || got.Tables != 2 || len(got.Agents) != 0 {
		t.Fatalf("orders uses = %+v", got)
	}
	if apps["orders"].CanMove {
		t.Fatal("a project without a Team offered Move online")
	}
	if got := apps["orders"].Online; got == nil || got.Dashboard != "app-orders" || got.Project != "online-shop" {
		t.Fatalf("orders online = %+v", got)
	}
	if got, ok := apps["pricing"]; !ok || len(got.Workflows) != 0 || got.Tables != 0 || got.Online != nil {
		t.Fatalf("an app with no saved links is a page on its own: %+v", got)
	}
	if _, ok := apps["../bad"]; ok {
		t.Fatal("an invalid app id was read")
	}
	call("stranger", 403)
	t.Setenv(featureflags.RingEnv, "")
	if apps := call("owner", 200); len(apps) != 0 {
		t.Fatalf("with app_groups off a customer install shows no groups: %+v", apps)
	}
}

// Owner, 15 Dec: Move online always has somewhere to go. With no Team project that takes apps from this person, the
// picker offers a new online project instead of refusing; with app_groups off the old refusal stays.
func TestMoveOnlineOffersNewProjectWhenNoTeamProjectTakesApps(t *testing.T) {
	var view appTeamDestinations
	view.Team.On = true
	view.Unavailable = 1
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	var out appPublishResult
	if err := view.resolve("mac", "", "Server", &out, nil); err != nil || len(out.Projects) != 0 || out.Unavailable != 1 {
		t.Fatalf("resolve = %v, projects=%d unavailable=%d", err, len(out.Projects), out.Unavailable)
	}
	if err := view.resolve("mac", "picked", "Server", &appPublishResult{}, nil); err == nil {
		t.Fatal("a pick outside the Team's projects was accepted")
	}
	t.Setenv(featureflags.RingEnv, "")
	if err := view.resolve("mac", "", "Server", &appPublishResult{}, nil); err == nil {
		t.Fatal("with app_groups off, no usable project should still refuse")
	}
}

// Owner, 15 Dec: apps link themselves to the workflows and agents named like them, so the left menu groups them with
// no step. Each name goes to its single best app; a weak or tied match links nothing.
func TestAppBestMatchLinksByName(t *testing.T) {
	apps := []string{"invoices", "invoices-archive", "acme-bank-balances", "card-spend-year-in-review", "personal-accounts-dashboard"}
	for name, want := range map[string]string{
		"Check Invoices":    "invoices",
		"Acme bank parsing": "acme-bank-balances",
		"Card spend":        "card-spend-year-in-review",
		"Personal accounts": "personal-accounts-dashboard",
		"Mutual fund sync":  "",
		"Old archive":       "",
	} {
		if got := appBestMatch(name, apps); got != want {
			t.Errorf("%q matched %q, want %q", name, got, want)
		}
	}
}

// Review 16 Dec (perf rule: stop the work, don't cache it): auto-linking runs when something is saved, not on the
// left menu's polled read. A new workflow joins the app its name matches right after it is created, and an app whose
// links are already saved keeps them.
func TestNewWorkflowLinksItsAppAtSaveTime(t *testing.T) {
	svc, _, ctx := newCrewCreationTestEnv(t)
	t.Setenv("AGENT_PRODUCTS", "work,agentworks")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	crew, err := svc.CreateCrewProject(ctx, CreateCrewRequest{UserID: "owner", WorkflowPath: "Workflow/build", Title: "Shop", Purpose: "Orders", IdempotencyKey: "autolink-save"})
	if err != nil {
		t.Fatal(err)
	}
	delay, list := appAutoLinkDelay, appAutoLinkApps
	appAutoLinkDelay = 0
	appAutoLinkApps = func(context.Context, string, string) ([]string, error) { return []string{"orders", "pricing"}, nil }
	t.Cleanup(func() { appAutoLinkDelay, appAutoLinkApps = delay, list })
	_, pricingFile, err := readAppLinks(crew.CrewID, "pricing")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveLinkedApp(pricingFile, appLinks{Tables: []string{"prices"}}); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{projectActions: svc}
	createCrewWorkflowForTest(t, api, ctx, crew.CrewID, "Pricing update")
	created := createCrewWorkflowForTest(t, api, ctx, crew.CrewID, "Orders refresh")
	deadline := time.Now().Add(10 * time.Second)
	var orders appLinks
	for {
		links, file, e := readAppLinks(crew.CrewID, "orders")
		if e == nil && appLinksSaved(file) {
			orders = links
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("creating the workflow did not link the orders app")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !appSelected(orders.Workflows, created.ID) {
		t.Fatalf("orders links = %+v, want workflow %s", orders, created.ID)
	}
	lock, _ := appAutoLinkRunning.LoadOrStore(canonicalCrewWorkspaceRoot(created.CrewRoot), &sync.Mutex{})
	lock.(*sync.Mutex).Lock() // let the run finish before the test's folders go
	lock.(*sync.Mutex).Unlock()
	if pricing, _, _ := readAppLinks(crew.CrewID, "pricing"); len(pricing.Workflows) != 0 || len(pricing.Tables) != 1 {
		t.Fatalf("saved pricing links were overwritten: %+v", pricing)
	}
}
