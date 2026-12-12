package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// Personal Slack workspaces live in the person's own vault (owner, 2026-10-21: one store, Vault only). A person may
// connect multiple personal Slack workspaces (owner, 2026-12-03, #5483), and each project uses at most one at a time
// by selecting that connection (vault_<id>) like any other Vault MCP. A Crew or Goal then lends its owner's selection
// to everyone who uses it, and the Vault proxy keeps the lent Slack to its send side for them (lentVaultSlackRefusal).

const personalVaultName = "My accounts"

type personalVaultList struct {
	Vaults []personalVault `json:"vaults"`
}

type personalVault struct {
	Group struct {
		ID   string
		Name string
		// ProjectRoot is set on a project vault; "crew:<project>" marks a server Crew's vault (crew_vault.go).
		ProjectRoot string
	} `json:"group"`
	Role        string   `json:"role"`
	SecretNames []string `json:"secret_names"`
	Connections []struct {
		ID       string `json:"id"`
		Label    string `json:"label"`
		Provider string `json:"provider"`
		Status   string `json:"status"`
	} `json:"connections"`
}

func allVaultsForPerson(ctx context.Context, person string) (personalVaultList, error) {
	var list personalVaultList
	data, err := vaultPersonRequest(ctx, person, http.MethodGet, "/api/vaults", nil)
	if err != nil {
		return list, err
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return list, errors.New("Your vaults could not be read.")
	}
	for _, v := range list.Vaults {
		for _, c := range v.Connections {
			rememberVaultConnectionProvider(c.ID, c.Provider)
			rememberVaultConnectionVault(c.ID, v.Group.ID)
		}
	}
	return list, nil
}

func personalVaults(ctx context.Context, person string) (personalVaultList, error) {
	list, err := allVaultsForPerson(ctx, person)
	if err != nil {
		return list, err
	}
	// A server Crew's vault belongs to that Crew, not to any one person's accounts: it is shown and used in the Crew
	// only (crew_vault.go), never in someone's own lists, lookups or sign-in status.
	list.Vaults = slices.DeleteFunc(list.Vaults, func(v personalVault) bool { return isCrewVaultGroup(v.Group.ProjectRoot) })
	return list, nil
}

// ensurePersonalVault returns the person's one personal vault; the Vault service creates it the first time.
func ensurePersonalVault(ctx context.Context, person string) (string, error) {
	list, err := personalVaults(ctx, person)
	if err != nil {
		return "", err
	}
	for _, v := range list.Vaults {
		if v.Role == "owner" && v.Group.Name == personalVaultName {
			return v.Group.ID, nil
		}
	}
	data, err := vaultPersonRequest(ctx, person, http.MethodPost, "/api/vaults", []byte("{}"))
	if err != nil {
		return "", err
	}
	var made struct{ ID string }
	if json.Unmarshal(data, &made) != nil || made.ID == "" {
		return "", errors.New("Your Vault returned no ID.")
	}
	return made.ID, nil
}

type personalSlackConnection struct {
	VaultID string
	ID      string
	Status  string
	Label   string
}

// ownVaultSlacks returns every Slack connection in vaults owned by person, active connections first.
func ownVaultSlacks(ctx context.Context, person string) ([]personalSlackConnection, error) {
	list, err := personalVaults(ctx, person)
	if err != nil {
		return nil, err
	}
	var active, pending []personalSlackConnection
	for _, v := range list.Vaults {
		if v.Role != "owner" {
			continue
		}
		for _, c := range v.Connections {
			if !strings.EqualFold(c.Provider, "slack") {
				continue
			}
			conn := personalSlackConnection{VaultID: v.Group.ID, ID: c.ID, Status: c.Status, Label: c.Label}
			if c.Status == "active" {
				active = append(active, conn)
			} else {
				pending = append(pending, conn)
			}
		}
	}
	return append(active, pending...), nil
}

// ownVaultSlack finds one Slack connection in a vault the person owns, preferring a signed-in one.
func ownVaultSlack(ctx context.Context, person string) (personalSlackConnection, bool, error) {
	all, err := ownVaultSlacks(ctx, person)
	if err != nil || len(all) == 0 {
		return personalSlackConnection{}, false, err
	}
	return all[0], true, nil
}

// projectAppSelection is the project's saved app list and its "chosen Vault apps only" setting, from its own manifest
// (a Crew's runtime manifest, a Goal's workflow.json).
func projectAppSelection(ctx context.Context, workspace string) ([]string, bool, error) {
	if isProjectWorkspacePath(workspace) {
		return productAppSelection(ctx, "work", workspace)
	}
	manifest, exists, err := ReadWorkflowManifest(ctx, workspace)
	if err != nil || !exists || manifest == nil {
		return nil, false, errors.New("This item could not be read.")
	}
	return savedAppSelection(manifest.Capabilities.SelectedServers), manifest.Capabilities.ChosenVaultAppsOnly, nil
}

// projectSelectedServers is the project's app list as the agent runtime takes it (runtimeAppSelection).
func projectSelectedServers(ctx context.Context, workspace string) ([]string, error) {
	servers, chosenOnly, err := projectAppSelection(ctx, workspace)
	if err != nil {
		return nil, err
	}
	return runtimeAppSelection(servers, chosenOnly), nil
}

// projectVaultAppInUse reports whether a project uses one Vault app: all of them when "Use all my apps
// automatically" is on, else only the chosen ones (vaultAppChosen).
func projectVaultAppInUse(ctx context.Context, servers []string, chosenOnly bool, connectionID string) bool {
	return !chosenOnly || vaultAppChosen(ctx, servers, connectionID)
}

// vaultConnectionProviders and vaultConnectionVaults cache each connection's app (provider) and owning vault ID:
// neither changes for a connection ID.
var (
	vaultConnectionProviders sync.Map
	vaultConnectionVaults    sync.Map
)

func rememberVaultConnectionProvider(id, provider string) {
	id = strings.TrimSpace(id)
	provider = strings.ToLower(strings.TrimSpace(provider))
	if id == "" || provider == "" {
		return
	}
	vaultConnectionProviders.Store(id, provider)
}

func rememberVaultConnectionVault(id, vaultID string) {
	id = strings.TrimSpace(id)
	vaultID = strings.TrimSpace(vaultID)
	if id == "" || vaultID == "" {
		return
	}
	vaultConnectionVaults.Store(id, vaultID)
}

func vaultConnectionProvider(ctx context.Context, id string) string {
	if v, ok := vaultConnectionProviders.Load(id); ok {
		return v.(string)
	}
	c, err := vaultSavedConnection(ctx, id)
	if err != nil || strings.TrimSpace(c.Provider) == "" {
		return ""
	}
	provider := strings.ToLower(strings.TrimSpace(c.Provider))
	rememberVaultConnectionProvider(id, provider)
	rememberVaultConnectionVault(id, c.VaultID)
	return provider
}

func vaultConnectionVaultID(ctx context.Context, id string) string {
	if v, ok := vaultConnectionVaults.Load(id); ok {
		return v.(string)
	}
	c, err := vaultSavedConnection(ctx, id)
	if err != nil || strings.TrimSpace(c.VaultID) == "" {
		return ""
	}
	rememberVaultConnectionProvider(id, c.Provider)
	rememberVaultConnectionVault(id, c.VaultID)
	return strings.TrimSpace(c.VaultID)
}

// vaultAppChosen reports whether a project's chosen Vault apps include this connection. A choice names an app, not one
// person's account (owner 19 Nov: everyone uses their own vault): a chosen connection also admits another person's
// connection of the same app (provider). For personal Slack (owner 2026-12-03: multiple workspaces per person, one per
// project), a chosen Slack in the same vault never admits a different Slack workspace from that same vault.
func vaultAppChosen(ctx context.Context, servers []string, connectionID string) bool {
	if containsExactString(servers, vaultServerName(connectionID)) {
		return true
	}
	provider := vaultConnectionProvider(ctx, connectionID)
	if provider == "" {
		return false
	}
	targetVault := ""
	if provider == "slack" {
		targetVault = vaultConnectionVaultID(ctx, connectionID)
	}
	for _, name := range servers {
		if id, ok := strings.CutPrefix(vaultSelectionName(name), "vault_"); ok && vaultConnectionProvider(ctx, id) == provider {
			if provider == "slack" && targetVault != "" && vaultConnectionVaultID(ctx, id) == targetVault {
				continue
			}
			return true
		}
	}
	return false
}

// setProjectSelectedServers rewrites the project's saved app list through the same writers the app's panels use;
// chosenOnly, when given, sets "Use all my apps automatically" off (true) or on (false).
func (api *StreamingAPI) setProjectSelectedServers(ctx context.Context, workspace string, mutate func([]string) []string, chosenOnly ...bool) error {
	if isProjectWorkspacePath(workspace) {
		return updateProductSelectedServers(ctx, "work", workspace, mutate, chosenOnly...)
	}
	manifest, exists, err := ReadWorkflowManifest(ctx, workspace)
	if err != nil || !exists || manifest == nil {
		return errors.New("This item could not be read.")
	}
	caps := manifest.Capabilities
	caps.SelectedServers = savedAppSelection(mutate(savedAppSelection(caps.SelectedServers)))
	if len(chosenOnly) > 0 {
		caps.ChosenVaultAppsOnly = chosenOnly[0]
	}
	body, _ := json.Marshal(UpdateWorkflowManifestRequest{WorkspacePath: workspace, Capabilities: &caps})
	save := httptest.NewRequest(http.MethodPut, "/api/workflows/manifest", bytes.NewReader(body)).WithContext(ctx)
	save.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	requireWorkflowWriteAccess(api.handleUpdateWorkflowManifest)(recorder, save)
	if recorder.Code != http.StatusOK {
		return fmt.Errorf("The item's settings were not saved: %s", strings.TrimSpace(recorder.Body.String()))
	}
	return nil
}

// selectVaultServer adds or removes one Vault connection from the project. A project using all its owner's Vault apps
// switches to chosen apps only with every app in use kept, so one change never silently drops the others.
func (api *StreamingAPI) selectVaultServer(ctx context.Context, person, workspace, connectionID string, on bool) error {
	if !canManageProjectApps(ctx, person, workspace) {
		return errors.New("only a current Builder can change project connections")
	}
	name := vaultServerName(connectionID)
	if strings.HasPrefix(connectionID, serverVaultPrefix) {
		name = connectionID // one of the person's apps on their server, used from this Mac
	}
	current, chosenOnly, err := projectAppSelection(ctx, workspace)
	if err != nil {
		return err
	}
	owner := api.projectSecretsOwner(person, workspace)
	rows, err := vaultServersFor(ctx, owner)
	if err != nil {
		return err
	}
	available := []string{}
	allowed := false
	for _, row := range rows {
		n := vaultServerName(row.ID)
		available = append(available, n)
		if n == name {
			allowed = true
		}
	}
	if IsLocalMode() {
		sources, _ := macVaultSources(ctx, owner, workspace)
		for _, src := range sources {
			remote, err := cachedServerVaultTools(ctx, owner, src.conn)
			if err != nil {
				if !chosenOnly && err.Error() == "unreachable" {
					return errors.New("Your company's server can't be reached right now, so its apps would be switched off here too. Try again when this Mac is online.")
				}
				continue
			}
			for _, row := range remote {
				if src.ownOnly && !row.Own {
					continue
				}
				available = append(available, row.Name)
				allowed = allowed || row.Name == name
			}
		}
	}
	if on && !allowed { // Pending accounts can be selected by their owner before sign-in.
		c, e := vaultSavedConnection(ctx, connectionID)
		if e != nil || !vaultOwnerOf(ctx, person, c.VaultID) {
			return errors.New("this Vault connection is unavailable")
		}
	}
	picked := []string{}
	others := []string{}
	for _, n := range current {
		if governedVaultName(n) {
			picked = append(picked, n)
		} else {
			others = append(others, n)
		}
	}
	// Changing one Vault app by hand means chosen apps only, starting from every app in use now.
	if !chosenOnly {
		picked = available
	}
	// A choice names an app (vaultAppChosen): unticking it takes that app off for everyone, whoever chose it.
	// For Slack, each project uses at most one personal Slack workspace at a time (owner, 2026-12-03), so selecting
	// one Slack replaces any previously selected Slack connection in this project.
	drop := []string{name}
	if provider := vaultConnectionProvider(ctx, connectionID); provider != "" && (!on || provider == "slack") {
		for _, n := range picked {
			if id, ok := strings.CutPrefix(n, "vault_"); ok && vaultConnectionProvider(ctx, id) == provider {
				drop = append(drop, n)
			}
		}
	}
	picked = settingsWithout(picked, drop)
	if on {
		picked = settingsWith(picked, name)
	}
	return api.setProjectSelectedServers(ctx, workspace, func([]string) []string { return append(others, picked...) }, true)

}

func (api *StreamingAPI) personalSlackAccounts(r *http.Request, workspace, sessionID string) (slackAccountsResponse, error) {
	out := slackAccountsResponse{Accounts: []slackAccountRow{}, Notice: slackAccountNotice}
	ctx := r.Context()
	actor := personalConnectionActor(ctx)
	if actor == "" || !canManagePersonalConnection(r, actor) {
		return out, fmt.Errorf("Sign in to manage your Slack accounts in your project's Vault panel or in chat.")
	}
	if workspace == "" {
		if err := personalAccountManagementScope(r, workspace, false); err != nil {
			return out, err
		}
	}
	_, buildErr := personalConnectionItemScope(r, workspace, true, "Slack", "your project's Vault panel")
	out.CanConnect = personalAccountManagementScope(r, workspace, true) == nil && personVaultActive(actor)
	out.SignInReady = api.slackSignInReady()
	out.RedirectURI = deriveOAuthRedirectURI(r)
	selectedNames := map[string]bool{}
	var projectServers []string
	projectChosenOnly := false
	if workspace != "" {
		if servers, chosenOnly, err := projectAppSelection(ctx, workspace); err == nil {
			projectServers = servers
			projectChosenOnly = chosenOnly
			for _, s := range runtimeAppSelection(servers, chosenOnly) {
				selectedNames[s] = true
			}
		}
	}
	ownAll, err := ownVaultSlacks(ctx, actor)
	if err != nil {
		return out, err
	}
	activeOwnID, defaultOwnID, isOverride, isOff := resolvePersonalSlackForProject(ctx, actor, workspace, projectServers, projectChosenOnly, ownAll)
	out.DefaultConnectionID = defaultOwnID
	if workspace != "" {
		out.ProjectOff = isOff
		out.ProjectOverride = isOverride
	}
	row := func(owner, label string, c personalSlackConnection) slackAccountRow {
		selected := selectedNames[vaultServerName(c.ID)]
		if workspace != "" && owner == actor {
			selected = activeOwnID != "" && c.ID == activeOwnID
		}
		out := slackAccountRow{personalConnectionPermissions: personalConnectionAccess(r, owner, workspace, selected, "Slack", "your project's Vault panel"),
			ID: c.ID, Owner: owner, Label: label, Selected: selected, DefaultForAll: owner == actor && defaultOwnID != "" && c.ID == defaultOwnID, Connected: c.Status == "active", Mine: owner == actor}
		if c.Status == "active" {
			if id := api.vaultSlackIdentityCached(ctx, c.ID, true); !id.empty() {
				out.TeamName, out.TeamDomain, out.UserName = id.TeamName, id.TeamDomain, id.UserName
			}
			if problem := mcpConnectProblemFor(c.ID); problem != "" {
				out.Problem = problem
			}
		} else {
			if outcome, ok := vaultSignInOutcomes.Load(c.ID); ok {
				if o := outcome.(vaultSignInOutcome); !o.ok {
					out.Problem = o.reason
				}
			}
			if out.Problem == "" {
				out.Problem = mcpConnectProblemFor(c.ID)
			}
		}
		return out
	}
	for _, own := range ownAll {
		label := firstNonBlank(own.Label, "Your Slack")
		out.Accounts = append(out.Accounts, row(actor, label, own))
	}
	// A project's Builder also sees the Slack its owner lent to it.
	if workspace != "" && buildErr == nil {
		if lender := api.projectSecretsOwner(actor, workspace); lender != "" && lender != actor {
			if lentAll, err := ownVaultSlacks(ctx, lender); err == nil {
				for _, lent := range lentAll {
					if selectedNames[vaultServerName(lent.ID)] {
						out.Accounts = append(out.Accounts, row(lender, shareOwnerLabel(lender)+"'s Slack", lent))
					}
				}
			}
		}
	}
	// The asked-about chat's own workspace (#7326), only for the chat's owner and only one of their own accounts.
	if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
		if _, chatID, found := chatSlackConnectionFor(ctx, productWorkspaceUserID(ctx), sessionID); found && chatID != "" {
			for i := range out.Accounts {
				if out.Accounts[i].Mine && out.Accounts[i].ID == chatID {
					out.Accounts[i].ChatSelected = true
					out.ChatConnectionID = chatID
				}
			}
		}
	}
	return out, nil
}

// personalSlackSignIn starts the Slack sign-in of one of the person's own vault connections and says what to do next.
// Optional clientID and clientSecret configure this workspace's own Slack OAuth app without changing the default app.
func (api *StreamingAPI) personalSlackSignIn(r *http.Request, actor, connectionID, clientID, clientSecret string) (map[string]any, error) {
	ctx := r.Context()
	c, err := vaultConnection(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	start, discovery, err := api.beginVaultConnectionOAuth(ctx, actor, chatSessionIDFromContext(ctx), c.ID, c.OAuthServer, deriveOAuthRedirectURI(r), strings.TrimSpace(clientID), strings.TrimSpace(clientSecret))
	if err != nil {
		return nil, err
	}
	if discovery != nil {
		return map[string]any{"connection_id": connectionID, "status": discovery.Status, "message": "Provide this workspace's Slack app Client ID and secret, or ask an administrator to set up the default Slack sign-in app. Then choose Sign in again. " + discovery.Message, "notice": slackAccountNotice}, nil
	}
	return map[string]any{"connection_id": connectionID, "auth_url": start.AuthURL, "next": "Open this link and sign in with Slack, then return here. Choose Use here in any project that should use this workspace.", "notice": slackAccountNotice}, nil
}

// One operation path is used by the app and the native Builder/MCP tool.
func (api *StreamingAPI) personalSlackOperation(r *http.Request, workspace string, args map[string]interface{}) (any, error) {
	ctx := r.Context()
	actor := personalConnectionActor(ctx)
	if actor == "" || !canManagePersonalConnection(r, actor) {
		return nil, fmt.Errorf("Sign in to manage your Slack accounts in your project's Vault panel or in chat.")
	}
	action, _ := args["action"].(string)
	sessionID, _ := args["session_id"].(string)
	if action == "list_saved" {
		return api.personalSlackAccounts(r, workspace, sessionID)
	}
	if scope, _ := args["scope"].(string); scope == "chat" {
		if action != "attach" && action != "detach" {
			return nil, fmt.Errorf("Choose attach or detach to pick this chat's Slack workspace.")
		}
		id, _ := args["connection_id"].(string)
		return api.setChatSlackAccount(r, sessionID, id, action == "attach")
	}
	if action == "use_default" || action == "project_off" || action == "project_on" {
		if workspace == "" {
			return nil, fmt.Errorf("Open a project in Slack settings first.")
		}
		switch action {
		case "use_default":
			if err := setPersonalSlackProjectOverride(ctx, actor, workspace, ""); err != nil {
				return nil, err
			}
			// Keep chosen-apps-only projects in sync with the all-projects default.
			if ownAll, err := ownVaultSlacks(ctx, actor); err == nil {
				pref := loadPersonalSlackPreferences(ctx, actor)
				if defID := personalSlackDefaultID(pref, ownAll); defID != "" {
					if _, chosenOnly, err := projectAppSelection(ctx, workspace); err == nil && chosenOnly {
						_ = api.selectVaultServer(ctx, actor, workspace, defID, true)
					}
				}
			}
			return map[string]any{"project_override": false, "project_off": false, "message": "This project now follows your all-projects default Slack workspace.", "notice": slackAccountNotice}, nil
		case "project_off":
			if err := setPersonalSlackProjectOverride(ctx, actor, workspace, personalSlackProjectOff); err != nil {
				return nil, err
			}
			// If the project had a personal Slack in chosen servers, drop it too.
			if servers, chosenOnly, err := projectAppSelection(ctx, workspace); err == nil && chosenOnly {
				for _, s := range servers {
					if cid, ok := strings.CutPrefix(vaultSelectionName(s), "vault_"); ok && vaultConnectionProvider(ctx, cid) == "slack" {
						_ = api.selectVaultServer(ctx, actor, workspace, cid, false)
						break
					}
				}
			}
			return map[string]any{"project_off": true, "message": "Slack is turned off in this project. Your other projects keep your default.", "notice": slackAccountNotice}, nil
		case "project_on":
			if err := setPersonalSlackProjectOverride(ctx, actor, workspace, ""); err != nil {
				return nil, err
			}
			if ownAll, err := ownVaultSlacks(ctx, actor); err == nil {
				pref := loadPersonalSlackPreferences(ctx, actor)
				if defID := personalSlackDefaultID(pref, ownAll); defID != "" {
					if _, chosenOnly, err := projectAppSelection(ctx, workspace); err == nil && chosenOnly {
						_ = api.selectVaultServer(ctx, actor, workspace, defID, true)
					}
				}
			}
			return map[string]any{"project_off": false, "message": "Slack is back on in this project.", "notice": slackAccountNotice}, nil
		}
	}
	if action != "detach" && action != "set_default" && (workspace == "" || action == "connect") {
		if err := personalAccountManagementScope(r, workspace, action == "connect"); err != nil {
			return nil, err
		}
	}
	if !personVaultActive(actor) {
		return nil, fmt.Errorf("Your account cannot own a vault, so it cannot connect Slack. Ask an administrator.")
	}
	id, _ := args["connection_id"].(string)
	owner, _ := args["connection_owner"].(string)
	if owner == "" {
		owner = actor
	}
	if owner != sanitizeUserIDForPath(owner) {
		return nil, fmt.Errorf("Choose a saved Slack account from list_saved.")
	}
	clientID, _ := args["client_id"].(string)
	clientSecret, _ := args["client_secret"].(string)
	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	root := personalConnectionItemRoot(actor, workspace)
	if action == "connect" {
		if err := personalAccountManagementScope(r, workspace, true); err != nil {
			return nil, err
		}
		if (clientID != "") != (clientSecret != "") {
			log.Printf("[SLACK_ACCOUNTS] event=connect_refused actor=%s item=%s reason=incomplete_oauth_credentials", actor, root)
			return nil, fmt.Errorf("Enter both the Slack app's Client ID and Client secret.")
		}
		if clientID == "" && !api.slackSignInReady() {
			log.Printf("[SLACK_ACCOUNTS] event=connect_refused actor=%s item=%s reason=sign_in_app_not_ready", actor, root)
			return nil, fmt.Errorf("Default Slack sign-in is not set up on this server yet. Enter this workspace's Slack app Client ID and secret, or ask an administrator to set up the default Slack sign-in app.")
		}
		label, _ := args["label"].(string)
		trimmedLabel := strings.TrimSpace(label)
		// Multiple personal Slack workspaces per person (owner, 2026-12-03, #5483):
		// create a new connector when adding another workspace; reuse an unfinished pending connector
		// only when no distinct label was supplied so repeated clicks never pile up empty rows.
		existing, err := ownVaultSlacks(ctx, actor)
		if err != nil {
			return nil, err
		}
		var own personalSlackConnection
		reused := false
		for _, candidate := range existing {
			if candidate.Status != "active" && (trimmedLabel == "" || strings.EqualFold(strings.TrimSpace(candidate.Label), trimmedLabel)) {
				own, reused = candidate, true
				break
			}
		}
		if !reused {
			vaultID, err := ensurePersonalVault(ctx, actor)
			if err != nil {
				return nil, err
			}
			connectorLabel := trimmedLabel
			if connectorLabel == "" {
				if len(existing) == 0 {
					connectorLabel = "My Slack account"
				} else {
					connectorLabel = fmt.Sprintf("Slack workspace %d", len(existing)+1)
				}
			}
			data, err := vaultPersonRequest(ctx, actor, http.MethodPost, "/api/vaults/"+url.PathEscape(vaultID)+"/connectors", vaultPromoteJSON(map[string]string{"Provider": "Slack", "Label": connectorLabel}))
			var created struct{ ID string }
			if err == nil && (json.Unmarshal(data, &created) != nil || !vaultConnectionID.MatchString(created.ID)) {
				err = errors.New("Vault returned no connection ID")
			}
			connectionID := created.ID
			if err != nil {
				return nil, err
			}
			rememberVaultConnectionProvider(connectionID, "slack")
			rememberVaultConnectionVault(connectionID, vaultID)
			own = personalSlackConnection{VaultID: vaultID, ID: connectionID, Status: "authentication_required", Label: connectorLabel}
		}
		id = own.ID
		selected := false
		if workspace != "" {
			// Only auto-select into workspace if no Slack workspace is already selected there;
			// never overwrite a live project's working Slack while signing into a second workspace.
			hasSelectedSlack := false
			if servers, err := projectSelectedServers(ctx, workspace); err == nil {
				for _, s := range servers {
					if cid, ok := strings.CutPrefix(vaultSelectionName(s), "vault_"); ok && vaultConnectionProvider(ctx, cid) == "slack" {
						hasSelectedSlack = true
						break
					}
				}
			}
			if !hasSelectedSlack {
				if err := api.selectVaultServer(ctx, actor, workspace, id, true); err != nil {
					return nil, err
				}
				selected = true
			}
		}
		log.Printf("[SLACK_ACCOUNTS] event=connect actor=%s account=%s owner=%s item=%s vault=%s reused=%t custom_app=%t existing_count=%d auto_selected=%t", actor, id, actor, root, own.VaultID, reused, clientID != "", len(existing), selected)
		return api.personalSlackSignIn(r, actor, id, clientID, clientSecret)
	}
	slacks, err := ownVaultSlacks(ctx, owner)
	if err != nil {
		return nil, err
	}
	var own personalSlackConnection
	found := false
	for _, candidate := range slacks {
		if candidate.ID == id {
			own, found = candidate, true
			break
		}
	}
	if !found {
		log.Printf("[SLACK_ACCOUNTS] event=operation_refused action=%s actor=%s owner=%s account=%s item=%s reason=account_not_found", action, actor, owner, id, root)
		return nil, fmt.Errorf("Choose a saved Slack account from this item's Slack settings.")
	}
	selected := false
	switched := false
	if workspace != "" {
		if servers, err := projectSelectedServers(ctx, workspace); err == nil {
			selected = slices.Contains(servers, vaultServerName(id))
			for _, s := range servers {
				if cid, ok := strings.CutPrefix(vaultSelectionName(s), "vault_"); ok && cid != id && vaultConnectionProvider(ctx, cid) == "slack" {
					switched = true
				}
			}
		}
	}
	permissions := personalConnectionAccess(r, owner, workspace, selected, "Slack", "your project's Vault panel")
	switch action {
	case "set_default":
		if owner != actor {
			log.Printf("[SLACK_ACCOUNTS] event=operation_refused action=set_default actor=%s owner=%s account=%s reason=not_own_account", actor, owner, id)
			return nil, fmt.Errorf("Choose one of your own saved Slack workspaces.")
		}
		if err := setPersonalSlackDefault(ctx, actor, id); err != nil {
			return nil, err
		}
		return map[string]any{"default_connection_id": id, "message": "This Slack workspace is now your default across all projects.", "notice": slackAccountNotice}, nil
	case "attach":
		if !permissions.CanAdd {
			log.Printf("[SLACK_ACCOUNTS] event=operation_refused action=attach actor=%s owner=%s account=%s item=%s reason=cannot_add", actor, owner, id, root)
			return nil, fmt.Errorf("Add your own saved Slack account to an item you build, from your project's Vault panel.")
		}
		if owner == actor && workspace != "" {
			if err := setPersonalSlackProjectOverride(ctx, actor, workspace, id); err != nil {
				return nil, err
			}
		}
		if err := api.selectVaultServer(ctx, actor, workspace, id, true); err != nil {
			return nil, err
		}
	case "detach":
		if !permissions.CanDetach {
			log.Printf("[SLACK_ACCOUNTS] event=operation_refused action=detach actor=%s owner=%s account=%s item=%s reason=cannot_detach", actor, owner, id, root)
			return nil, fmt.Errorf("Ask this item's Builder or the account owner to remove it in your project's Vault panel or in chat.")
		}
		if owner == actor && workspace != "" {
			if err := setPersonalSlackProjectOverride(ctx, actor, workspace, personalSlackProjectOff); err != nil {
				return nil, err
			}
		}
		if err := api.selectVaultServer(ctx, actor, workspace, id, false); err != nil {
			return nil, err
		}
	case "disconnect":
		if !permissions.CanManage {
			log.Printf("[SLACK_ACCOUNTS] event=operation_refused action=disconnect actor=%s owner=%s account=%s item=%s reason=cannot_manage", actor, owner, id, root)
			return nil, fmt.Errorf("Ask the account owner or an administrator to disconnect this saved Slack account.")
		}
		// Removing the connection makes every item that selected it stop resolving it.
		if _, err := vaultPersonRequest(ctx, owner, http.MethodDelete, "/api/vaults/"+url.PathEscape(own.VaultID)+"/connectors/"+url.PathEscape(id), nil); err != nil {
			return nil, err
		}
		mutex := platformMCPOAuthMutex("vault:" + id)
		mutex.Lock()
		advanceVaultOAuthGeneration(id)
		removeVaultCredentialFiles(id)
		mutex.Unlock()
	case "reconnect":
		if !permissions.CanReconnect {
			log.Printf("[SLACK_ACCOUNTS] event=operation_refused action=reconnect actor=%s owner=%s account=%s item=%s reason=cannot_reconnect", actor, owner, id, root)
			return nil, fmt.Errorf("Only the account owner can sign in again. Ask them to reconnect this saved Slack account in your project's Vault panel or in chat.")
		}
		if (clientID != "") != (clientSecret != "") {
			log.Printf("[SLACK_ACCOUNTS] event=operation_refused action=reconnect actor=%s owner=%s account=%s item=%s reason=incomplete_oauth_credentials", actor, owner, id, root)
			return nil, fmt.Errorf("Enter both the Slack app's Client ID and Client secret.")
		}
		log.Printf("[SLACK_ACCOUNTS] event=reconnect actor=%s account=%s owner=%s item=%s custom_app=%t", actor, id, owner, root, clientID != "")
		return api.personalSlackSignIn(r, actor, id, clientID, clientSecret)
	case "refresh":
		// Refresh loads the workspace's tools again without a new sign-in, for "signed in, but Slack has not allowed
		// this app to use its tools yet" once the Slack app's owner turned it on (#7318).
		if !permissions.CanReconnect {
			log.Printf("[SLACK_ACCOUNTS] event=operation_refused action=refresh actor=%s owner=%s account=%s item=%s reason=cannot_reconnect", actor, owner, id, root)
			return nil, fmt.Errorf("Only the account owner can refresh this saved Slack account.")
		}
		started := time.Now()
		_, syncErr := vaultPersonRequest(ctx, owner, http.MethodPost, "/api/vaults/"+url.PathEscape(own.VaultID)+"/connectors/"+url.PathEscape(id)+"/sync", nil)
		log.Printf("[SLACK_ACCOUNTS] event=refresh actor=%s account=%s owner=%s item=%s ok=%t took=%s", actor, id, owner, root, syncErr == nil, time.Since(started).Round(time.Millisecond))
		if syncErr != nil {
			problem := vaultSyncProblem("Slack", syncErr)
			vaultSignInOutcomes.Store(id, vaultSignInOutcome{ok: false, reason: problem, at: time.Now()})
			return nil, fmt.Errorf("Still not working: %s.", problem)
		}
		vaultSignInOutcomes.Delete(id)
		recordMCPConnectResult(vaultServerName(id), nil)
		_ = os.Remove(vaultSlackIdentityPath(id))
		vaultSlackIdentityMiss.Delete(id)
		_ = api.refreshVaultSlackIdentity(ctx, id)
		return map[string]any{"connection_id": id, "refreshed": true, "message": "Slack is working now.", "notice": slackAccountNotice}, nil
	default:
		return nil, fmt.Errorf("Choose list_saved, connect, attach, detach, set_default, use_default, project_off, project_on, reconnect, refresh or disconnect.")
	}
	log.Printf("[SLACK_ACCOUNTS] event=%s actor=%s account=%s owner=%s item=%s switched=%t", action, actor, id, owner, root, switched && action == "attach")
	return map[string]any{"connection_id": id, "selected": action == "attach", "switched": switched && action == "attach", "notice": slackAccountNotice}, nil
}
