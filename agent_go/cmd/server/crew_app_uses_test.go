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
