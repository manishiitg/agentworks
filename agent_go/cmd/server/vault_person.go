package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/manishiitg/mcpagent/executor"
	"github.com/manishiitg/mcpagent/mcpclient"
)

// A person's own Vault items (PLAT-856-400): each person has one personal vault holding their own sign-ins and secrets,
// used only by them and the projects they build. Nobody creates more vaults or adds members; sharing with colleagues
// goes through Company groups that the administrator manages. The Vault service enforces ownership on every call; this
// file is the tool and the plumbing around it.

// personVaultActive reports whether person may keep their own Vault items: an enabled account that can create things (not a
// read-only one). It is not the platform Vault's administrator check.
func personVaultActive(person string) bool {
	if !productEnabled("mcp-gateway") {
		return false
	}
	claims := &UserClaims{UserID: person}
	access := userAccessForClaims(claims)
	return person != "" && !access.Disabled && userAllowedProduct(claims, "mcp-gateway") && workflowAccessForClaims(claims) != WorkflowAccessRead
}

// vaultOwnerOf reports whether person owns vaultID, according to the Vault service.
func vaultOwnerOf(ctx context.Context, person, vaultID string) bool {
	data, err := vaultPersonRequest(ctx, person, http.MethodGet, "/api/vaults/"+url.PathEscape(vaultID), nil)
	if err != nil {
		return false
	}
	var view struct {
		Role string `json:"role"`
	}
	return json.Unmarshal(data, &view) == nil && view.Role == "owner"
}

// vaultActorCanManage reports whether person may sign in, sync or disconnect connectionID: the platform administrator for
// platform-level (non-vault) connections, or an owner of the vault a vault-owned connection belongs to (matching
// mcp-gateway's VaultOwnedBy enforcement). Rechecked on every call, so a change of role or ownership takes effect at once.
func (api *StreamingAPI) vaultActorCanManage(ctx context.Context, person, connectionID string) bool {
	if !activeMCPPerson(person) {
		log.Printf("[VAULT] event=manage_check person=%s connection=%s allowed=false reason=inactive_person", logUsernameForUserID(person), connectionID)
		return false
	}
	c, err := vaultSavedConnection(ctx, connectionID)
	if err != nil {
		log.Printf("[VAULT] event=manage_check person=%s connection=%s allowed=false reason=connection_lookup_failed", logUsernameForUserID(person), connectionID)
		return false
	}
	if c.VaultID == "" {
		if vaultAdminActive(person) {
			return true
		}
		log.Printf("[VAULT] event=manage_check person=%s connection=%s vault=platform allowed=false reason=not_vault_admin", logUsernameForUserID(person), connectionID)
		return false
	}
	if workflowAccessForClaims(&UserClaims{UserID: person}) == WorkflowAccessRead {
		log.Printf("[VAULT] event=manage_check person=%s connection=%s vault=%s allowed=false reason=read_only_account", logUsernameForUserID(person), connectionID, c.VaultID)
		return false
	}
	if vaultOwnerOf(ctx, person, c.VaultID) {
		return true
	}
	log.Printf("[VAULT] event=manage_check person=%s connection=%s vault=%s admin=%t allowed=false reason=not_vault_owner", logUsernameForUserID(person), connectionID, c.VaultID, vaultAdminActive(person))
	return false
}

const manageMyVaultsDescription = "Your own Vault items: your sign-ins (MCP apps), secrets and computers, used only by you and the projects you build. Sharing with colleagues goes through Company groups an administrator manages. " +
	"Operations: project_select {workspace_path, kind, item_id, selected} (tick one app, secret or computer for the project); project {workspace_path} (the project's Vault panel: accessible apps, secret names and computers with actual project selections; no values); set_place {kind: mcp or shared_secret (may be left out), item_id, place: all or mac, replace} (on a Mac: move one of the person's own apps or keys to all their computers, or a key back to this Mac only; if it answers needs_replace, ask the person, then repeat with replace=true); laptops (your connected computers and one-time setup steps; choose where to use them with manage_laptop_access); apps (the apps Vault can connect, by catalog name); " +
	"connect {provider, label} for a server in the Vault catalog (returns the sign-in link for you to open); " +
	"sign_in {connection_id, client_id?, client_secret?} to finish or renew sign-in in chat; " +
	"set_secret {name, value, replace} stores a value the person gave you (replace=true to overwrite an existing name); the answer names the secret and never repeats the value, and you must not either; remove_secret {name}; " +
	"github_status shows this project’s GitHub selection and reusable saved connections. github_connect {workspace_path, method: saved|gh|pat|oauth, connection_id?, login?, token?} offers gh first on a single-user local installation, PAT on local or server, and optional OAuth last. github_status lists gh_accounts on local installs and reusable connections; method=saved selects connection_id for this project only. With multiple accounts, ask which login to use and pass login. gh copies only that account into separate encrypted storage without switching the terminal account; later gh changes do not change it. pat takes the token you provide. Never repeat the token. github_disconnect unselects GitHub for this project only. Saved connections remain reusable. " +
	"sync {connection_id}; remove_connection {connection_id}. " +
	"A project made on the server uses only its own project vault, shared by its owner and co-owners: crew {crew_id} shows it, and connect, set_secret or remove_secret with crew_id change it. " +
	"A person can give you a secret value to store with set_secret, or run `agentworks secret set NAME` in their terminal."

func manageMyVaultsParameters() map[string]interface{} {
	str := func(desc string) map[string]interface{} {
		return map[string]interface{}{"type": "string", "description": desc}
	}
	return map[string]interface{}{
		"type": "object", "additionalProperties": false,
		"required": []string{"operation"},
		"properties": map[string]interface{}{
			"operation":        map[string]interface{}{"type": "string", "enum": []string{"project", "project_select", "set_place", "laptops", "github_status", "github_connect", "github_disconnect", "apps", "crew", "connect", "sign_in", "set_secret", "remove_secret", "sync", "remove_connection"}},
			"crew_id":          str("A project made on the server: crew shows its project vault; with connect, set_secret or remove_secret the change goes to that project vault instead of your own (its owner and co-owners only)."),
			"expected_home_id": str("set_place: for agent preparation pass the exact expected_home_id from the destination check, place=all, no replace. Personal items only; never grants project access."),
			"place":            map[string]interface{}{"type": "string", "enum": []string{"all", "mac"}, "description": "set_place: all (all the person's computers) or mac (this Mac only)."},
			"kind":             str("project_select: mcp, shared_secret, google, slack or computer; all_vault_apps with selected true/false turns 'Use all my apps automatically' on or off."),
			"item_id":          str("project_select, set_place: exact item ID from project inventory; for set_place a key's name also works."),
			"selected":         map[string]interface{}{"type": "boolean", "description": "project_select: whether this project uses the item."},
			"workspace_path":   str("project / project_select: the project or Goal folder; defaults to this chat's project. Access is rechecked."),
			"name":             str("set_secret / remove_secret: the secret's name. connect with url: the custom server's name."),
			"provider":         str("connect: the catalog server's name."),
			"method":           str("github_connect: gh (local owner only), pat (personal access token), or oauth (browser sign-in)."),
			"login":            str("github_connect with method=gh: account name from github_status.gh_accounts; required when multiple accounts are signed in."),
			"token":            str("github_connect with method=pat: the supplied personal access token. Stored encrypted; never return or repeat it."),
			"url":              str("Verified custom MCP URL, with name instead of provider."),
			"label":            str("connect: an account label, e.g. Notion · Engineering."),
			"connection_id":    str("The connection's ID (c-...) from project; for github_connect with method=saved, the id from github_status.connections (selects only for this project)."),
			"value":            str("set_secret: the secret value the person gave you. Stored on the server; never repeat it."),
			"api_key":          str("User-provided connection key; encrypted in Vault, never repeat."),
			"api_key_header":   str("Provider's documented API-key header."), "api_key_format": str("Header format, such as Bearer {}."),
			"client_id": str("OAuth app client ID when required."), "client_secret": str("OAuth app secret when required; encrypted, never repeat."),
			"replace": map[string]interface{}{"type": "boolean", "description": "set_secret, set_place: replace an existing secret with this name."},
		},
	}
}

// registerMyVaultsTool offers manage_my_vaults in a chat to any enabled, non-read-only account.
func (api *StreamingAPI) registerMyVaultsTool(reg definitionToolRegistrar, person string) error {
	if !personVaultActive(person) {
		return nil
	}
	err := reg.RegisterCustomTool("manage_my_vaults", manageMyVaultsDescription, manageMyVaultsParameters(),
		func(ctx context.Context, args map[string]interface{}) (string, error) {
			if !personVaultActive(person) {
				return "", errors.New("your account cannot manage vaults")
			}
			return api.myVaultsOperation(ctx, person, args)
		}, "vault")
	if err != nil && (strings.Contains(err.Error(), "already") || strings.Contains(err.Error(), "duplicate")) {
		return nil
	}
	return err
}

func argString(args map[string]interface{}, key string) string {
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

func (api *StreamingAPI) myVaultsOperation(ctx context.Context, person string, args map[string]interface{}) (string, error) {
	// In a project's own chat the project is the chat's; callers often leave workspace_path out.
	if op := argString(args, "operation"); (op == "project" || op == "project_select" || op == "project_copy_secret" || strings.HasPrefix(op, "github_")) && argString(args, "workspace_path") == "" {
		if root := api.projectRootForSession(executor.SessionIDFromContext(ctx)); root != "" {
			args["workspace_path"] = root
		}
	}
	if argString(args, "operation") == "project_copy_secret" {
		data, err := api.copyPersonalSecretToProjectVault(ctx, person, argString(args, "workspace_path"), argString(args, "name"))
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(data)
		return string(raw), err
	}
	if argString(args, "operation") == "project_select" {
		selected, ok := args["selected"].(bool)
		if !ok {
			return "", errors.New("selected must say whether the project uses this item")
		}
		data, err := api.selectProjectVaultItem(ctx, person, argString(args, "workspace_path"), argString(args, "kind"), argString(args, "item_id"), selected)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(data)
		return string(raw), err
	}
	if argString(args, "operation") == "set_place" {
		out, err := api.setVaultItemPlace(ctx, person, argString(args, "kind"), argString(args, "item_id"), argString(args, "place"), argString(args, "expected_home_id"), args["replace"] == true)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(out)
		return string(raw), err
	}
	if argString(args, "operation") == "remove_connection" && strings.HasPrefix(argString(args, "connection_id"), serverVaultPrefix) {
		return api.removeAppOnServer(ctx, person, argString(args, "connection_id"))
	}
	if argString(args, "operation") == "project" {
		data, err := api.projectVaultInventory(ctx, person, argString(args, "workspace_path"))
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(data)
		return string(raw), err
	}
	if op := argString(args, "operation"); strings.HasPrefix(op, "github_") {
		return api.githubVaultOperation(ctx, person, op, args)
	}
	if argString(args, "operation") == "laptops" {
		if !personVaultActive(person) {
			return "", errors.New("Your account cannot keep its own Vault items")
		}
		data, err := json.Marshal(api.personalLaptopConnections(&UserClaims{UserID: person}))
		return string(data), err
	}
	if _, _, err := capLayerServiceConfig(); err != nil {
		return "", errors.New("Vault is not set up on this server")
	}
	operation := argString(args, "operation")
	connectionID := argString(args, "connection_id")
	call := func(method, path string, body any) ([]byte, error) {
		var payload []byte
		if body != nil {
			payload, _ = json.Marshal(body)
		}
		return vaultPersonRequest(ctx, person, method, path, payload)
	}
	// The screen uses the native exact-connection management path, including its
	// current owner/admin gate. Never accept a browser-provided vault or project.
	if args["_screen"] == true {
		native := map[string]string{"edit_connection": "edit_mcp_server", "sign_in": "install_mcp_server", "sync": "trigger_mcp_discovery", "remove_connection": "remove_mcp_server"}[operation]
		if native != "" {
			if !vaultConnectionID.MatchString(connectionID) {
				return "", errors.New("Choose an exact saved connection")
			}
			if crew := argString(args, "crew_id"); crew != "" {
				if _, err := api.crewVaultFor(ctx, person, crew); err != nil {
					return "", err
				}
				if saved, err := vaultSavedConnection(ctx, connectionID); err != nil || saved.VaultID != crewVaultID(crew) {
					return "", errors.New("Choose an app from this project's vault")
				}
				defer forgetCrewVaultContents(crew)
			} else if saved, err := vaultSavedConnection(ctx, connectionID); err == nil && saved.VaultID != "" {
				if p := crewProjectIDForVault(saved.VaultID); p != "" {
					defer forgetCrewVaultContents(p)
				}
			}
			in := map[string]interface{}{"_vault_only": true, "_screen": true, "name": vaultServerName(connectionID)}
			for _, field := range []string{"label", "url", "api_key", "api_key_header", "api_key_format", "client_id", "client_secret"} {
				if value, ok := args[field]; ok {
					in[field] = value
				}
			}
			if operation == "sign_in" {
				in["reconnect"] = true
			}
			return api.mcpConnectionTool(ctx, person, native, in)
		}
	}
	// Every change goes to the person's own vault (PLAT-856-400), or with crew_id to that server Crew's vault, which its
	// owner and co-owners own together (crew_vault.go).
	vaultID := ""
	if crew := argString(args, "crew_id"); crew != "" && operation != "apps" {
		var err error
		if vaultID, err = api.crewVaultFor(ctx, person, crew); err != nil {
			return "", err
		}
		defer forgetCrewVaultContents(crew) // the Crew's runtime sees the change at once
	} else if operation != "apps" {
		var err error
		if vaultID, err = ensurePersonalVault(ctx, person); err != nil {
			return "", err
		}
	}
	switch operation {
	case "crew":
		if argString(args, "crew_id") == "" {
			return "", errors.New("Name the project (crew_id) whose project vault to show.")
		}
		contents, err := api.readCrewVault(ctx, argString(args, "crew_id"))
		if err != nil {
			return "", err
		}
		secrets := make([]string, 0, len(contents.SecretNames))
		for _, name := range contents.SecretNames {
			secrets = append(secrets, vaultSecretShortName(name))
		}
		raw, err := json.Marshal(map[string]any{"apps": contents.Apps, "secret_names": secrets, "note": "Every agent, chat and workflow of this project uses exactly these; values are never shown."})
		return string(raw), err
	case "apps":
		// The Vault catalog: what connect accepts as provider. The gateway route is the admin catalog, which the host's
		// service credential reaches; only names and whether a sign-in is needed go to the person, never upstream URLs.
		data, err := call(http.MethodGet, "/api/admin/catalog", nil)
		if err != nil {
			return "", err
		}
		// Mark OAuth apps whose sign-in cannot start on its own here (PLAT-708), so people know before they pick one.
		needsAdminSetup := func(string) bool { return false }
		if config, e := mcpclient.LoadMergedConfig(api.mcpConfigPath, api.logger); e == nil {
			redirect := deriveOAuthRedirectURIFromEnv()
			needsAdminSetup = func(name string) bool { return oauthNeedsAdminSetup(config, name, redirect) }
		}
		return vaultCatalogApps(data, needsAdminSetup)
	case "connect", "sign_in":
		in := map[string]interface{}{"_vault_only": true, "vault_id": vaultID, "catalog": argString(args, "provider"), "label": argString(args, "label"), "name": argString(args, "name"), "url": argString(args, "url"), "_screen": args["_screen"]}
		if operation == "sign_in" {
			in["name"] = vaultServerName(connectionID)
			delete(in, "catalog")
			delete(in, "label")
			delete(in, "url")
		}
		for _, field := range []string{"api_key", "api_key_header", "api_key_format", "client_id", "client_secret"} {
			if value, ok := args[field]; ok {
				in[field] = value
			}
		}
		return api.mcpConnectionTool(ctx, person, "install_mcp_server", in)
	case "set_secret":
		name := argString(args, "name")
		replace := args["replace"] == true
		rawValue, _ := args["value"].(string)
		save := api.setVaultSecret
		if argString(args, "crew_id") == "" {
			save = api.saveOwnKey
		}
		if err := save(ctx, person, vaultID, name, rawValue, replace); err != nil {
			return "", err
		}
		if replace {
			return "Stored " + name + " in the vault (replaced if it existed). The value is not shown again.", nil
		}
		return "Stored " + name + " in the vault. The value is not shown again.", nil
	case "remove_secret":
		if argString(args, "crew_id") == "" {
			if removed, err := api.removeKeyOnServer(ctx, person, vaultID, argString(args, "name")); removed || err != nil {
				return "Removed the key from all your computers; its value is deleted.", err
			}
		}
		if err := api.removeVaultSecret(ctx, person, vaultID, argString(args, "name")); err != nil {
			return "", err
		}
		if crew := argString(args, "crew_id"); crew != "" {
			if root := crewProjectRootByID(crew); root != "" {
				markWorkflowSecretsChanged(root)
			}
			publishCrewPanelForPerson(person)
		}
		return "Removed the secret from the vault; its value is deleted.", nil
	case "sync":
		if _, err := call(http.MethodPost, "/api/vaults/"+url.PathEscape(vaultID)+"/connectors/"+url.PathEscape(connectionID)+"/sync", nil); err != nil {
			return "", err
		}
		return "Synced; the connection's tools are up to date.", nil
	case "remove_connection":
		if _, err := call(http.MethodDelete, "/api/vaults/"+url.PathEscape(vaultID)+"/connectors/"+url.PathEscape(connectionID), nil); err != nil {
			return "", err
		}
		mutex := platformMCPOAuthMutex("vault:" + connectionID)
		mutex.Lock()
		advanceVaultOAuthGeneration(connectionID)
		removeVaultCredentialFiles(connectionID)
		mutex.Unlock()
		return "Removed the connection and its sign-in from the vault.", nil
	}
	return "", errors.New("unknown operation")
}

// vaultCatalogApps trims the gateway catalog ({providers:[{Name,Key,URL,OAuth}]}) to {apps:[{name,oauth,needs_admin_setup}]},
// apps that need an admin's setup last.
func vaultCatalogApps(data []byte, needsAdminSetup func(name string) bool) (string, error) {
	var catalog struct {
		Providers []struct {
			Name  string
			OAuth bool
		}
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return "", errors.New("invalid Vault catalog")
	}
	type app struct {
		Name            string `json:"name"`
		OAuth           bool   `json:"oauth"`
		NeedsAdminSetup bool   `json:"needs_admin_setup,omitempty"`
	}
	apps := make([]app, 0, len(catalog.Providers))
	for _, p := range catalog.Providers {
		if name := strings.TrimSpace(p.Name); name != "" {
			apps = append(apps, app{Name: name, OAuth: p.OAuth, NeedsAdminSetup: p.OAuth && needsAdminSetup(name)})
		}
	}
	sort.Slice(apps, func(i, j int) bool {
		if apps[i].NeedsAdminSetup != apps[j].NeedsAdminSetup {
			return !apps[i].NeedsAdminSetup
		}
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
	out, _ := json.Marshal(map[string]any{"apps": apps})
	return string(out), nil
}

// vaultConnectionInVault reports whether connectionID is in vaultID and person owns it.
func vaultConnectionInVault(ctx context.Context, person, vaultID, connectionID string) bool {
	if !vaultConnectionID.MatchString(connectionID) || !vaultOwnerOf(ctx, person, vaultID) {
		return false
	}
	c, err := vaultSavedConnection(ctx, connectionID)
	return err == nil && c.VaultID == vaultID
}

// vaultSignInLink starts the owner's sign-in for a vault connection, or reports that none is needed.
func (api *StreamingAPI) vaultSignInLink(ctx context.Context, person, connectionID, prefix string) (string, error) {
	c, err := vaultSavedConnection(ctx, connectionID)
	if err != nil {
		return prefix + "It needs no sign-in or is not ready yet; use sync to discover its tools.", nil
	}
	start, discovery, err := api.beginVaultConnectionOAuth(ctx, person, chatSessionIDFromContext(ctx), c.ID, c.OAuthServer, api.mcpToolOAuthRedirect(ctx, person), "", "")
	if err != nil {
		return "", err
	}
	if discovery != nil {
		return prefix + mcpOAuthAppSetupMessage(vaultServerName(c.ID), discovery), nil
	}

	data, err := json.Marshal(start)
	if err != nil {
		return "", err
	}
	return prefix + "Connection " + c.ID + ". Sign-in: " + string(data), nil
}
