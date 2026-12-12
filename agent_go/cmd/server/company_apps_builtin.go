package server

import (
	"context"
	"log"
	"net/http"
	"strings"
)

// Built-in company apps (owner, 9 Dec 2026: "google and slack is also an app"). Google, Slack and GitHub are
// company apps without an admin adding them: once their sign-in app is set in Company › Apps (or during deployment),
// every project lists them with the admin's picks and counts them. Each keeps its own setup:
//   - Google: the person's Google account for the project ("Google apps": Gmail, Drive, Calendar, Docs, ...).
//   - Slack: the person's own Slack ("Slack as me").
//   - GitHub: the person's GitHub connection for the project (company_apps_github.go).
//
// For Google and Slack, Use here selects a saved account at once. Slack's Connect and Sign in start its sign-in in a
// new tab; Google's Connect is its one-click sign-in with every Google app on (#7349).

type companyBuiltin struct {
	Name  string // as listed
	Key   string // its sign-in app (mcp_sign_in_apps.go)
	Kind  string // its Vault item kind; empty for GitHub
	Opens string // the project's setup screen for it
}

var companyBuiltins = []companyBuiltin{
	{Name: "Google", Key: "google", Kind: "google", Opens: "mcp:gmail"},
	{Name: "Slack", Key: "slack", Kind: "slack", Opens: "mcp:slack-account"},
	{Name: "GitHub", Key: "github"}, // Connect is the GitHub sign-in itself (company_apps_github.go)
}

func companyBuiltinFor(name string) *companyBuiltin {
	for i := range companyBuiltins {
		if strings.EqualFold(strings.TrimSpace(name), companyBuiltins[i].Name) {
			return &companyBuiltins[i]
		}
	}
	return nil
}

// readyCompanyBuiltins are the built-in apps whose sign-in app is set.
func readyCompanyBuiltins() []companyBuiltin {
	out := []companyBuiltin{}
	for _, builtin := range companyBuiltins {
		if app, err := readMCPApp(builtin.Key); err == nil && app != nil {
			out = append(out, builtin)
		}
	}
	return out
}

// row is the built-in app's row for this person and project, or false when it is not offered here.
func (b companyBuiltin) row(ctx context.Context, person, workspace string, inventory projectVaultInventory) (personCompanyApp, bool) {
	if b.Key == "github" {
		return companyGitHubRow(ctx, person, workspace)
	}
	row := personCompanyApp{Name: b.Name, Opens: b.Opens}
	// A personal Slack that is also a Vault MCP connection is listed once, as that connection marked App "slack"
	// (project_vault_inventory.go); it is still the person's Slack.
	match := func(item projectVaultItem) bool {
		return item.Kind == b.Kind || (b.Kind != "" && item.Kind == "mcp" && item.App == b.Kind)
	}
	row.State, row.ConnectionID = companyItemState(inventory, match)
	row.connectionKind = b.Kind
	for _, group := range inventory.Vaults {
		for _, item := range group.Items {
			if item.ID == row.ConnectionID && match(item) {
				row.connectionKind = item.Kind
			}
		}
	}
	return row, true
}

// connectCompanyBuiltin is Google's and Slack's one click: use a saved account here, or open the app's own setup.
func (api *StreamingAPI) connectCompanyBuiltin(w http.ResponseWriter, r *http.Request, person, workspace string, b companyBuiltin, app personCompanyApp) {
	who := logUsernameForUserID(person)
	reply := map[string]any{"name": app.Name}
	switch app.State {
	case "connected":
		reply["connected"] = true
	case "use_here":
		if _, err := api.selectProjectVaultItem(r.Context(), person, workspace, app.connectionKind, app.ConnectionID, true); err != nil {
			log.Printf("[COMPANY_APPS] event=connect_refused name=%s person=%s workspace=%q reason=select_failed", app.Name, who, workspace)
			writeUsersError(w, http.StatusBadRequest, err.Error())
			return
		}
		reply["connected"] = true
	case "connect", "sign_in_again":
		if b.Kind == "google" {
			// One click (#7349): sign in with every Google app on; signing in again keeps the account's own access.
			args := map[string]any{"action": "connect", "everything": true}
			if app.State == "sign_in_again" && app.ConnectionID != "" {
				args = map[string]any{"action": "reconnect", "connection_id": app.ConnectionID}
			}
			result, err := api.personalGoogleOperation(r, workspace, args)
			started, _ := result.(map[string]any)
			authURL, _ := started["auth_url"].(string)
			if err != nil || authURL == "" {
				log.Printf("[COMPANY_APPS] event=connect_opens_setup name=%s person=%s workspace=%q from_state=%s reason=google_sign_in_failed", app.Name, who, workspace, app.State)
				reply["open"] = b.Opens
				if err != nil {
					reply["message"] = err.Error()
				}
				break
			}
			reply["auth_url"], reply["connection_id"] = authURL, started["connection_id"]
			break
		}
		if b.Kind != "slack" {
			reply["open"] = b.Opens
			break
		}
		// Slack starts its sign-in here, like any other app: opening its setup screen did nothing where the project
		// has no Slack row (RTS, 9 Dec). Signing in again is only for the person's own saved account.
		args := map[string]any{"action": "connect"}
		if app.State == "sign_in_again" && app.ConnectionID != "" {
			args = map[string]any{"action": "reconnect", "connection_id": app.ConnectionID}
		}
		result, err := api.personalSlackOperation(r, workspace, args)
		started, _ := result.(map[string]any)
		authURL, _ := started["auth_url"].(string)
		if err != nil || authURL == "" {
			reason := "no_sign_in_link"
			if err != nil {
				reason = "slack_sign_in_failed"
			}
			log.Printf("[COMPANY_APPS] event=connect_opens_setup name=%s person=%s workspace=%q from_state=%s reason=%s", app.Name, who, workspace, app.State, reason)
			reply["open"] = b.Opens
			if err != nil {
				reply["message"] = err.Error()
			}
			break
		}
		reply["auth_url"], reply["connection_id"] = authURL, started["connection_id"]
	default:
		reply["open"] = b.Opens
	}
	log.Printf("[COMPANY_APPS] event=connect name=%s person=%s workspace=%q from_state=%s opens=%t sign_in_started=%t via=builtin", app.Name, who, workspace, app.State, reply["open"] != nil, reply["auth_url"] != nil)
	publishCrewPanelForPerson(person)
	w.Header().Set("Cache-Control", "no-store")
	writeUsersJSON(w, http.StatusOK, reply)
}
