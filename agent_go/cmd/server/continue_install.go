package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// Server-to-server only. Never serialize this request into a plan, log or message.
// Online Vault imports use their existing endpoints. A dev box is a personal
// installation: only its signed-in owner can add to its own Vault.
type transferInstall struct {
	WatchOfferChat string             `json:"watch_offer_chat,omitempty"`
	Probe          bool               `json:"probe,omitempty"`
	Team           *linkedMachineTeam `json:"team,omitempty"`
	Pin            *portablePluginPin `json:"plugin,omitempty"`
	Scope          string             `json:"scope,omitempty"`
	Key            string             `json:"key,omitempty"`
	Value          string             `json:"value,omitempty"`
	App            *vaultMoveRequest  `json:"app,omitempty"`
	Home           string             `json:"home,omitempty"`
	Person         string             `json:"person,omitempty"`
	ExistingKey    string             `json:"existing_key,omitempty"`
	Connector      string             `json:"connector,omitempty"`
}

func (api *StreamingAPI) handleTransferInstall(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	project := mux.Vars(r)["project"]
	refuseDetail := func(reason, message string) {
		log.Printf("[AGENT_DESTINATION] event=setup_refused project=%s reason=%s", project, reason)
		externalError(w, 403, "setup_unavailable", firstNonEmptyTrimmed(message, "Check the project and your sign-in at the destination."))
	}
	refuse := func(reason string) {
		refuseDetail(reason, "")
	}
	if claims == nil || claims.AccessToken != nil || !plainSessionClaims(claims) || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		refuse("session")
		return
	}
	user := claims.UserID
	var root string
	if IsLocalMode() {
		if !machineContinuationAllowed(claims, project) {
			refuse("machine_scope")
			return
		}
		_, roots, ok := api.localProjectAccessFor(w, r, project, true, true)
		if !ok {
			return
		}
		if roots.Owner != user || roots.ID != project {
			refuse("machine_owner")
			return
		}
		root = roots.Virtual
		if mux.Vars(r)["provider"] == "google" {
			api.importAndVerifyMachineGoogle(w, r, project, user, root)
			return
		}
	} else {
		if !destinationAccess(claims, project, true) {
			refuse("project_scope")
			return
		}
		root = crewProjectRootByID(project)
	}
	var in transferInstall
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if root == "" || dec.Decode(&in) != nil {
		refuse("arguments")
		return
	}
	ok, kind, failReason, failMsg := false, "unknown", "", ""
	switch {
	case in.WatchOfferChat != "":
		kind = "watch_discovery"
		ok = api.startWatchDiscovery(ctx, user, project, in.WatchOfferChat)
	case in.Pin != nil:
		kind = "plugin"
		ok = api.installTransferPlugin(ctx, root, in.Scope, *in.Pin)
	case !IsLocalMode():
		refuse("not_machine")
		return
	case in.Team != nil:
		kind = "team"
		if in.Probe {
			links, err := readSavedLinkedMachineProjects(ctx, root)
			ok = err == nil && in.Team.ID != "" && in.Team.Server != ""
			for _, link := range links {
				if link.Side == linkedMachineSideDevice && link.Team != nil && link.Team.ID != "" && (link.Team.ID != in.Team.ID || !strings.EqualFold(strings.TrimRight(link.Team.Server, "/"), strings.TrimRight(in.Team.Server, "/"))) {
					ok = false
				}
			}
			break
		}
		id, conn, err := machineProjectTeam(ctx, user, project, root)
		if err == nil && id != "" && id == in.Team.ID && strings.EqualFold(strings.TrimRight(conn.Server, "/"), strings.TrimRight(in.Team.Server, "/")) {
			var t crewTeam
			err = crewTeamRemoteJSON(ctx, user, conn, http.MethodGet, "/api/crew-teams/"+url.PathEscape(id), nil, &t)
			ok = err == nil && t.ProjectID == id && t.member(conn.User.ID)
		}
	case in.Key != "":
		kind = "key"
		ok, failReason, failMsg = api.installMachineKeyDetail(ctx, user, root, in.Key, in.Value)
	case in.Home != "":
		kind = "personal_app"
		home, found := continueCheckHomeVault(ctx, user)
		ok = found && in.Person != "" && home.User.ID == in.Person && strings.EqualFold(strings.TrimRight(home.Server, "/"), strings.TrimRight(in.Home, "/"))
		if !ok {
			failReason = "home_vault_mismatch"
			failMsg = "Sign in to the same company Vault server and account on the dev box."
		} else if in.ExistingKey != "" {
			forgetMyComputersVault(user)
			ok, failReason, failMsg = api.useHomeKeyDetail(ctx, user, root, in.ExistingKey)
		} else if in.Connector != "" {
			forgetMyComputersVault(user)
			ok, failReason, failMsg = api.useHomeConnectorDetail(ctx, user, root, home, in.Connector)
		}
	case in.App != nil:
		kind = "key_app"
		ok, failReason, failMsg = api.installMachineKeyAppDetail(ctx, user, root, *in.App)
	}
	if !ok {
		refuseDetail(firstNonEmptyTrimmed(failReason, kind+"_unverified"), failMsg)
		return
	}
	log.Printf("[AGENT_DESTINATION] event=setup_verified project=%s kind=%s", project, kind)
	externalJSON(w, map[string]bool{"verified": true})
}

func (api *StreamingAPI) importAndVerifyMachineGoogle(w http.ResponseWriter, r *http.Request, project, user, root string) {
	rec := httptest.NewRecorder()
	api.importPersonalGoogle(rec, r, user, root)
	if rec.Code == http.StatusOK {
		var answer googleImportAnswer
		_ = json.Unmarshal(rec.Body.Bytes(), &answer)
		svc, err := ensureGmailService()
		owner := sanitizeUserIDForPath(user)
		verified := false
		if err == nil && svc != nil {
			if resolved, _, ok := svc.ResolvePersonalProjectAccount(owner, personalConnectionItemRoot(owner, root)); ok &&
				resolved.Enabled && resolved.Status == services.GmailConnectionConnected &&
				(answer.ID == "" || resolved.ID == answer.ID) {
				verified = true
			}
		}
		if !verified {
			log.Printf("[AGENT_DESTINATION] event=setup_refused project=%s reason=project_google_unverified", project)
			writeUsersJSON(w, http.StatusConflict, map[string]any{
				"error":         "Google Apps is turned off or unavailable for this dev box project; enable it in the dev box Vault.",
				"reason":        "project_google_unverified",
				"needs_sign_in": true,
			})
			return
		}
	}
	for k, vals := range rec.Header() {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

func (api *StreamingAPI) installMachineKey(ctx context.Context, user, root, name, value string) bool {
	ok, _, _ := api.installMachineKeyDetail(ctx, user, root, name, value)
	return ok
}

func (api *StreamingAPI) installMachineKeyDetail(ctx context.Context, user, root, name, value string) (bool, string, string) {
	if !vaultSecretUserName.MatchString(name) || value == "" {
		return false, "key_invalid", "Key name or value is unavailable."
	}
	if api.projectSecretsOwner(user, root) != user {
		return false, "key_not_owner", "Only the dev box project's owner can add Vault keys there."
	}
	vault, err := ensurePersonalVault(ctx, user)
	if err != nil {
		return false, "vault_unavailable", "Could not access your personal Vault on the dev box."
	}
	full, err := vaultSecretName(vault, name)
	if err != nil {
		return false, "key_invalid", "Could not build the Vault key name on the dev box."
	}
	if old, exists := managedGlobalValue(full); exists {
		if old != value {
			return false, "key_conflict", "Already exists in the dev box Vault with a different value; check or replace it there."
		}
	} else if api.saveOwnKey(ctx, user, vault, name, value, false) != nil {
		return false, "key_save_failed", "Could not save the key in the dev box Vault."
	}
	if selectProjectSecret(ctx, crewProfileID, root, full) != nil {
		return false, "key_select_failed", "Could not attach the key to the dev box project."
	}
	if stored, exists := managedGlobalValue(full); !exists || stored != value {
		return false, "key_unverified", "Could not verify the saved key in the dev box Vault."
	}
	markWorkflowSecretsChanged(root)
	return true, "", ""
}

func (api *StreamingAPI) installMachineKeyAppDetail(ctx context.Context, user, root string, a vaultMoveRequest) (bool, string, string) {
	if a.CrewID != "" || a.OAuthServer != "" || a.Provider == "" || a.UpstreamURL == "" {
		return false, "key_app_invalid", "This app cannot be installed as a key app on the dev box."
	}
	id, _, err := importVaultKeyApp(ctx, user, a)
	if err != nil {
		if errors.Is(err, errVaultAppAlreadyHere) {
			return false, "key_app_already_exists", "Already exists on the dev box; select or check it in the dev box Vault."
		}
		return false, "key_app_import_failed", "Could not connect this app from the dev box; check its key or network access."
	}
	if id == "" || api.selectVaultServer(ctx, user, root, id, true) != nil {
		return false, "key_app_select_failed", "App was added to the dev box Vault, but could not be selected for this project."
	}
	inv, invErr := api.projectVaultInventory(ctx, user, root)
	if invErr != nil || inv.Incomplete {
		return false, "key_app_unverified", "Could not verify the app in the dev box project's Vault."
	}
	if item, found := findVaultItem(inv, "mcp", id); !found || !item.Selected || item.Status != "connected" {
		return false, "key_app_unverified", "App is not connected in the dev box project's Vault; check it there."
	}
	return true, "", ""
}

func (api *StreamingAPI) useHomeConnectorDetail(ctx context.Context, user, root string, home desktopConnection, connector string) (bool, string, string) {
	if !vaultConnectionID.MatchString(connector) {
		return false, "connector_invalid", "Invalid Vault app reference."
	}
	tools, err := continueCheckFetchServerTools(ctx, user, home)
	if err != nil {
		return false, "home_vault_unreachable", "Could not reach your company Vault server from the dev box."
	}
	if !slices.ContainsFunc(tools, func(r vaultRuntimeServer) bool { return r.ID == connector && r.Own }) {
		return false, "connector_disconnected", "This app is disconnected or revoked in your company Vault; reconnect it in Vault."
	}
	serverID := serverVaultName(home.ID, connector)
	if api.selectVaultServer(ctx, user, root, serverID, true) != nil {
		return false, "connector_select_failed", "Could not select this app for the dev box project."
	}
	inv, invErr := api.projectVaultInventory(ctx, user, root)
	if invErr != nil || inv.Incomplete {
		return false, "connector_unverified", "Could not verify this app in the dev box project's Vault."
	}
	if item, found := findVaultItem(inv, "mcp", serverID); !found || !item.Selected || item.Status != "connected" {
		return false, "connector_unverified", "This app is not connected on the dev box; check it in Vault."
	}
	return true, "", ""
}

func (api *StreamingAPI) installTransferPlugin(ctx context.Context, root, scope string, p portablePluginPin) bool {
	if !p.valid() || (scope != "project" && scope != "personal") || scope == "personal" && personalPluginActor(ctx, root) == "" {
		return false
	}
	existing := func() (bool, bool) {
		rows, err := transferReleases(ctx, root)
		if err != nil {
			return false, true
		}
		for _, r := range rows {
			if r.scope != scope || r.Current.ID != p.ID {
				continue
			}
			pin, e := pinForRelease(r.Current, nil)
			return !r.Blocked && !r.Hidden && !r.Archived && e == nil && pin.Fingerprint == p.Fingerprint, true
		}
		return false, false
	}
	if same, found := existing(); found {
		return same
	}
	preview, err := p.inspectScope(ctx, api, root, scope)
	if err != nil {
		return false
	}
	// Installation grants no permissions. Never replace another release.
	_, err = api.requestPluginSource(ctx, root, pluginbundle.Request{Action: "install", Scope: scope, ID: p.ID, Source: p.Source, Choice: p.Choice, Selected: p.Selected, Digest: preview.Digest})
	if err != nil {
		return false
	}
	same, _ := existing()
	return same
}

// Sign-in apps keep one refresh owner. Only use the existing shared personal
// Vault when the machine has independently confirmed the very same account.
func (api *StreamingAPI) machineApp(ctx context.Context, user string, p *continueOnlinePlan, app onlineAppItem) bool {
	ok, _ := api.machineAppErr(ctx, user, p, app)
	return ok
}

func (api *StreamingAPI) machineAppErr(ctx context.Context, user string, p *continueOnlinePlan, app onlineAppItem) (bool, string) {
	if app.in.OAuthServer == "" {
		app.in.CrewID = ""
		if err := p.installErr(ctx, user, transferInstall{App: &app.in}); err != nil {
			_, msg := boundedTransferAppReason(0, err.Error())
			return false, msg
		}
		return true, ""
	}
	home, ok := continueCheckHomeVault(ctx, user)
	if !ok {
		return false, "sign in to your company Vault server on both this Mac and the dev box first"
	}
	in := transferInstall{Home: home.Server, Person: home.User.ID}
	if err := p.installErr(ctx, user, in); err != nil {
		_, msg := boundedTransferAppReason(0, err.Error())
		return false, msg
	}
	_, answer := api.moveVaultAppToServer(ctx, user, home, app.vaultID)
	in.Connector, _ = answer["server_id"].(string)
	if answer["moved"] != true || in.Connector == "" {
		raw, _ := answer["error"].(string)
		_, msg := boundedTransferAppReason(0, firstNonEmptyTrimmed(raw, "move sign-in"))
		return false, msg
	}
	if err := p.installErr(ctx, user, in); err != nil {
		_, msg := boundedTransferAppReason(0, err.Error())
		return false, msg
	}
	return true, ""
}

func (api *StreamingAPI) useHomeKey(ctx context.Context, user, root, name string) bool {
	ok, _, _ := api.useHomeKeyDetail(ctx, user, root, name)
	return ok
}

func (api *StreamingAPI) useHomeKeyDetail(ctx context.Context, user, root, name string) (bool, string, string) {
	inv, err := api.projectVaultInventory(ctx, user, root)
	if err != nil || inv.Incomplete {
		return false, "home_vault_incomplete", "Could not read your home Vault on the dev box."
	}
	for _, g := range inv.Vaults {
		for _, item := range g.Items {
			if item.Kind == "shared_secret" && item.Location == "server" && item.Everywhere && item.Name == name {
				if item.Status != "stored" {
					return false, "home_key_unavailable", "Key is unavailable in your home Vault on the dev box."
				}
				after, err := api.selectProjectVaultItem(ctx, user, root, item.Kind, item.ID, true)
				if err != nil {
					return false, "home_key_select_failed", "Could not attach this home Vault key to the dev box project."
				}
				if after.Incomplete {
					return false, "home_key_unverified", "Could not verify the home Vault key on the dev box."
				}
				if verified, found := findVaultItem(after, item.Kind, item.ID); !found || !verified.Selected || verified.Status != "stored" {
					return false, "home_key_unverified", "Key was not confirmed as selected in the dev box Vault."
				}
				return true, "", ""
			}
		}
	}
	return false, "home_key_missing", "Key was not found in your home Vault on the dev box."
}
