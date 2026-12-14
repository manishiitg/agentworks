package server

import (
	"context"
	"log"
	"net/http"
	"strings"
)

// A Mac project paired with a server project lists the company's apps from that server (company_apps_mac.go), but
// the server can't see the person's accounts on this Mac. Google and Slack the person already connected on the Mac
// count here (owner, 14 Dec: "I am connected to Slack already" while the chat offered Connect Slack):
//   - used in this project on the Mac: connected, nothing to do;
//   - connected on the Mac but not used in this project: Use here, which selects that account on the Mac with no
//     sign-in. It is not selected on its own: a personal account joins a project only when its owner picks it, since a
//     shared project's agents would read it;
//   - signed out on the Mac: Sign in, on the Mac.
// The Mac's answer wins only when it is better than the server's.

var companyStateRank = map[string]int{"connect": 1, "use_here": 2, "sign_in_again": 3, "connected": 4}

// macBuiltinOverlay applies the Mac's own Google and Slack accounts (from the Mac's Vault inventory) to a paired
// project's server list. reasons has one entry per built-in app it looked at, for the log.
func macBuiltinOverlay(view personCompanyAppsView, inventory projectVaultInventory) (personCompanyAppsView, map[string]string) {
	reasons := map[string]string{}
	for i := range view.Apps {
		app := &view.Apps[i]
		b := companyBuiltinFor(app.Name)
		if b == nil || b.Kind == "" {
			continue
		}
		if app.State == "connected" {
			reasons[app.Name] = "server_connected"
			continue
		}
		local, _ := b.row(context.Background(), "", "", inventory) // Google and Slack read only the inventory
		if companyStateRank[local.State] <= companyStateRank[app.State] {
			reasons[app.Name] = "no_mac_account"
			continue
		}
		app.State, app.ConnectionID, app.connectionKind = local.State, local.ConnectionID, local.connectionKind
		reasons[app.Name] = map[string]string{"connected": "mac_account_used_here", "use_here": "mac_account_not_used_here", "sign_in_again": "mac_account_signed_out"}[local.State]
	}
	return view.withPrefs(view.prefs()), reasons
}

// prefs gives back the person's minimize choices already applied to a view, so needs_you can be decided again.
func (v personCompanyAppsView) prefs() companyAppsView {
	pref := companyAppsView{Collapsed: v.Collapsed, PanelHidden: v.PanelHidden}
	for _, app := range v.Apps {
		if app.Hidden {
			pref.Hidden = append(pref.Hidden, app.Name)
		}
	}
	return pref
}

// needsMacBuiltinCheck: whether any built-in Google or Slack row isn't already connected per the server, so the Mac's
// Vault is read only when it can change the answer.
func needsMacBuiltinCheck(view personCompanyAppsView) bool {
	for _, app := range view.Apps {
		if b := companyBuiltinFor(app.Name); b != nil && b.Kind != "" && app.State != "connected" {
			return true
		}
	}
	return false
}

// withMacBuiltins reads the Mac's Vault for a paired project's list when it matters and applies the Mac's accounts.
func (api *StreamingAPI) withMacBuiltins(ctx context.Context, person, workspace string, view personCompanyAppsView) personCompanyAppsView {
	if !needsMacBuiltinCheck(view) {
		logCompanyAppStates(person, workspace, view, nil)
		return view
	}
	inventory, err := api.projectVaultInventory(ctx, person, workspace)
	if err != nil {
		logOnChange("company_apps_mac_vault|"+person+"|"+workspace, "[COMPANY_APPS] event=mac_accounts_skipped person=%s project=%q project_id=%s reason=mac_vault_unavailable", logUsernameForUserID(person), workspace, crewProjectIDOfRoot(workspace))
		return view
	}
	view, reasons := macBuiltinOverlay(view, inventory)
	logCompanyAppStates(person, workspace, view, reasons)
	return view
}

// logCompanyAppStates records, when it changes, each app's state and whether the panel and the chat's Organization
// notice offer it (needs_you), with why.
func logCompanyAppStates(person, workspace string, view personCompanyAppsView, reasons map[string]string) {
	projectID := crewProjectIDOfRoot(workspace) // stable across a folder rename; matches the server's project
	for _, app := range view.Apps {
		reason := reasons[app.Name]
		if reason == "" {
			reason = "server_state"
		}
		logOnChange("company_app_state|"+person+"|"+workspace+"|"+strings.ToLower(app.Name), "[COMPANY_APPS] event=app_state app=%s person=%s project=%q project_id=%s state=%s needs_you=%t hidden=%t reason=%s", app.Name, logUsernameForUserID(person), workspace, projectID, app.State, app.NeedsYou, app.Hidden, reason)
	}
}

// connectMacBuiltin handles Connect for Google or Slack on a paired Mac project when the person's account for it is
// already on this Mac: it is used here (or signed in again) on the Mac instead of starting a new sign-in on the server.
// handled is false when the Mac has no account for it, so the server handles Connect.
func (api *StreamingAPI) connectMacBuiltin(w http.ResponseWriter, r *http.Request, person, workspace, name string) bool {
	b := companyBuiltinFor(name)
	if b == nil || b.Kind == "" {
		return false
	}
	if src, ok, _ := companyAppsServerFor(person, workspace); !ok || src.crewID == "" {
		return false
	}
	inventory, err := api.projectVaultInventory(r.Context(), person, workspace)
	if err != nil {
		log.Printf("[COMPANY_APPS] event=connect_mac_skipped name=%s person=%s project=%q project_id=%s reason=mac_vault_unavailable", b.Name, logUsernameForUserID(person), workspace, crewProjectIDOfRoot(workspace))
		return false
	}
	local, _ := b.row(r.Context(), person, workspace, inventory)
	if local.State == "connect" {
		return false
	}
	log.Printf("[COMPANY_APPS] event=connect_on_mac name=%s person=%s project=%q project_id=%s state=%s", b.Name, logUsernameForUserID(person), workspace, crewProjectIDOfRoot(workspace), local.State)
	api.connectCompanyBuiltin(w, r, person, workspace, *b, local)
	return true
}
