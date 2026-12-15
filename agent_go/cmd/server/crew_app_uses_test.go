package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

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
