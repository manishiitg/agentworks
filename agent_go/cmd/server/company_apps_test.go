package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
)

func companyAppsFixture(t *testing.T) *StreamingAPI {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AUTH_SECRET", "test-auth-secret-with-enough-entropy")
	api, _ := newCodePrivacyFixture(t)
	withMCPConnectionsRoot(t)
	catalogPath := filepath.Join(t.TempDir(), "mcp.json")
	catalog := `{"mcpServers":{
		"Linear":{"url":"https://mcp.linear.app/mcp","protocol":"http","oauth":{"auth_url":"https://mcp.linear.app/authorize","token_url":"https://mcp.linear.app/token","registration_endpoint":"https://mcp.linear.app/register"}},
		"Asana":{"url":"https://mcp.asana.com/sse","protocol":"sse","oauth":{"auth_url":"https://app.asana.com/-/oauth_authorize","token_url":"https://app.asana.com/-/oauth_token"}},
		"GoogleGmail":{"url":"https://gmailmcp.googleapis.com/mcp/v1","protocol":"http","oauth":{"auth_url":"https://accounts.google.com/o/oauth2/v2/auth","token_url":"https://oauth2.googleapis.com/token"}},
		"LocalTool":{"command":"local-tool"}
	}}`
	if err := os.WriteFile(catalogPath, []byte(catalog), 0o600); err != nil {
		t.Fatal(err)
	}
	api.mcpConfigPath = catalogPath
	api.logger = loggerv2.NewNoop()
	return api
}

// Company apps (#6340): an admin adds catalog apps; Google and Slack stay with their sign-in apps; an app that needs a
// company OAuth app can be set up through the sign-in app store only once it is a company app, and is ready after.
func TestCompanyAppsAdminAddSetUpAndRemove(t *testing.T) {
	api := companyAppsFixture(t)
	list := func() adminCompanyAppsView {
		t.Helper()
		rec := personalRoute(api, (*StreamingAPI).handleListCompanyApps, http.MethodGet, "/x", "", "owner", nil)
		var out adminCompanyAppsView
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
		}
		return out
	}
	view := list()
	names := []string{}
	for _, app := range view.Catalog {
		names = append(names, app.Name)
	}
	if len(view.Apps) != 0 || strings.Join(names, ",") != "Asana,Linear" {
		t.Fatalf("first view = %+v (catalog %v)", view.Apps, names)
	}
	put := func(name string) int {
		return personalRoute(api, (*StreamingAPI).handlePutCompanyApp, http.MethodPut, "/x", "", "owner", map[string]string{"name": name}).Code
	}
	if code := put("GoogleGmail"); code != http.StatusBadRequest {
		t.Fatalf("adding a Google server = %d", code)
	}
	if code := put("Nope"); code != http.StatusBadRequest {
		t.Fatalf("adding an app not in the catalog = %d", code)
	}
	// Before Asana is a company app nobody can set up its OAuth app.
	if rec := personalRoute(api, (*StreamingAPI).handlePutMCPApp, http.MethodPut, "/x", `{"client_id":"a","client_secret":"b"}`, "owner", map[string]string{"key": "asana"}); rec.Code != http.StatusNotFound {
		t.Fatalf("asana app before it is a company app = %d", rec.Code)
	}
	if put("linear") != http.StatusOK || put("Asana") != http.StatusOK || put("Linear") != http.StatusOK {
		t.Fatal("adding catalog apps failed")
	}
	view = list()
	if len(view.Apps) != 2 || view.Apps[0].Name != "Linear" || !view.Apps[0].Ready || view.Apps[0].NeedsCompanyApp {
		t.Fatalf("apps = %+v", view.Apps)
	}
	if asana := view.Apps[1]; asana.Name != "Asana" || !asana.NeedsCompanyApp || asana.Ready || asana.AppKey != "asana" {
		t.Fatalf("asana = %+v", asana)
	}
	if len(view.Catalog) != 0 {
		t.Fatalf("added apps are still offered: %+v", view.Catalog)
	}
	if rec := personalRoute(api, (*StreamingAPI).handlePutMCPApp, http.MethodPut, "/x", `{"client_id":"asana-id","client_secret":"s"}`, "owner", map[string]string{"key": "asana"}); rec.Code != http.StatusOK {
		t.Fatalf("saving the Asana app = %d %s", rec.Code, rec.Body.String())
	}
	if view = list(); !view.Apps[1].Ready {
		t.Fatalf("asana after its app = %+v", view.Apps[1])
	}
	rec := personalRoute(api, (*StreamingAPI).handlePutCompanyApp, http.MethodDelete, "/x", "", "owner", map[string]string{"name": "Linear"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removed":true`) {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body.String())
	}
	if view = list(); len(view.Apps) != 1 || view.Apps[0].Name != "Asana" {
		t.Fatalf("after remove = %+v", view.Apps)
	}
}

// The person's state comes from their Vault inventory: used here and working beats signed out, which beats an
// account not used here yet; an online project's Project vault never offers "use here".
func TestCompanyAppStatePicksTheBestConnection(t *testing.T) {
	item := func(id, provider, status string, selected bool) projectVaultItem {
		return projectVaultItem{ID: id, Kind: "mcp", Provider: provider, Status: status, Selected: selected, CanSelect: true}
	}
	inventory := projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{
		item("other", "Notion", "connected", true),
		item("idle", "linear", "connected", false),
	}}}}
	if state, id := companyAppState(inventory, "Linear"); state != "use_here" || id != "idle" {
		t.Fatalf("not used here = %s %s", state, id)
	}
	inventory.Vaults[0].Items = append(inventory.Vaults[0].Items, item("expired", "Linear", "needs_attention", true))
	if state, id := companyAppState(inventory, "Linear"); state != "sign_in_again" || id != "expired" {
		t.Fatalf("signed out here = %s %s", state, id)
	}
	inventory.Vaults[0].Items = append(inventory.Vaults[0].Items, item("live", "Linear", "connected", true))
	if state, id := companyAppState(inventory, "Linear"); state != "connected" || id != "live" {
		t.Fatalf("connected = %s %s", state, id)
	}
	if state, _ := companyAppState(inventory, "Figma"); state != "connect" {
		t.Fatalf("none = %s", state)
	}
	online := projectVaultInventory{ProjectVaultMode: true, Vaults: []projectVaultGroup{{Items: []projectVaultItem{item("idle", "Linear", "connected", false)}}}}
	if state, _ := companyAppState(online, "Linear"); state != "connect" {
		t.Fatalf("project vault mode = %s", state)
	}
}

// Minimizing is per person: hide and show one app, fold and open the section, and leave the other choice alone.
func TestCompanyAppsViewHidesShowsAndFolds(t *testing.T) {
	yes, no := true, false
	view := companyAppsView{}.changed("Linear", &yes, nil).changed("Figma", &yes, nil)
	if strings.Join(view.Hidden, ",") != "Linear,Figma" || view.Collapsed {
		t.Fatalf("hidden = %+v", view)
	}
	view = view.changed("linear", &no, &yes)
	if strings.Join(view.Hidden, ",") != "Figma" || !view.Collapsed {
		t.Fatalf("shown and folded = %+v", view)
	}
	view = view.changed("Figma", &yes, nil)
	if strings.Join(view.Hidden, ",") != "Figma" {
		t.Fatalf("hiding twice = %+v", view)
	}
	if again := view.changed("", &yes, &no); again.Collapsed || len(again.Hidden) != 1 {
		t.Fatalf("no name = %+v", again)
	}
}
