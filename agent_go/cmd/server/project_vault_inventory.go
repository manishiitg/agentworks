package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

// The panel and chat read the same names-only snapshot. Selection still uses
// the existing settings, personal-account and laptop operations.
type projectVaultItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Provider     string `json:"provider,omitempty"`
	AccountEmail string `json:"account_email,omitempty"`
	App          string `json:"app,omitempty"`
	Owner        string `json:"owner,omitempty"`
	// Source says whose it is, in plain words: "you", a Company group's name or "the project's owner".
	Source string `json:"source,omitempty"`
	// Location says where the item lives: "mac" ("On this Mac") or "server" ("On the server").
	Location string `json:"location,omitempty"`
	// SignIn marks an app each person signs in to themselves (it is listed for the Team, never copied).
	SignIn    bool   `json:"sign_in,omitempty"`
	Status    string `json:"status"`
	Selected  bool   `json:"selected"`
	CanSelect bool   `json:"can_select"`
	CanReveal bool   `json:"can_reveal,omitempty"`
	// CanRemove is server-decided: true for Project vault items when the caller is an owner or co-owner.
	CanRemove bool `json:"can_remove,omitempty"`
	// CanCopyToProject is server-decided: true for personal server keys an owner/co-owner can copy into the Project vault.
	CanCopyToProject bool `json:"can_copy_to_project,omitempty"`
	// OverriddenByProject is true when the online project's own Project vault has a key/app that takes priority.
	OverriddenByProject bool `json:"overridden_by_project,omitempty"`
	// UsedIn names the person's own projects that use this item (only for Yours), so they know what removing it affects.
	UsedIn []string `json:"used_in,omitempty"`
	// Everywhere marks the person's own item that all their computers use; CanMove, one they may switch between this
	// Mac only and all their computers (#7107, my_computers_vault.go).
	Everywhere bool `json:"everywhere,omitempty"`
	CanMove    bool `json:"can_move,omitempty"`
}

// One checkbox edits one existing setting through the same native services as
// Builder and MCP. In particular, no browser-side selection policy is needed.
func (api *StreamingAPI) selectProjectVaultItem(ctx context.Context, person, workspace, kind, id string, selected bool) (projectVaultInventory, error) {
	before, err := api.projectVaultInventory(ctx, person, workspace)
	if err != nil {
		return before, err
	}
	if before.ProjectVaultMode && (kind == "all_vault_apps" || kind == "mcp" || kind == "shared_secret") {
		log.Printf("[PROJECT_VAULT] event=select_refused project=%s person=%s kind=%s reason=server_crew_uses_project_vault", before.CrewID, logUsernameForUserID(person), kind)
		return before, errors.New("This online project uses its Project vault automatically instead of personal selections.")
	}
	// "Use all my apps automatically" (PLAT-856-394): one project switch, the same Builder check as one app.
	if kind == "all_vault_apps" {
		if before.UseAllVaultApps == selected {
			return before, nil
		}
		r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
		scope, err := personalConnectionItemScope(r, workspace, true, "Vault", "Vault")
		if err != nil {
			return before, err
		}
		if err := api.setProjectSelectedServers(ctx, scope.Workspace, func(current []string) []string { return current }, !selected); err != nil {
			return before, err
		}
		publishCrewPanelForPerson(person)
		return api.projectVaultInventory(ctx, person, workspace)
	}
	var item *projectVaultItem
	for _, group := range before.Vaults {
		for _, row := range group.Items {
			if row.Kind == kind && row.ID == id {
				copy := row
				item = &copy
			}
		}
	}
	if item == nil || !item.CanSelect {
		return before, errors.New("Choose an available item from this project's Vault panel")
	}
	if item.Selected == selected {
		return before, nil
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	scope, err := personalConnectionItemScope(r, workspace, true, "Vault", "Vault")
	if err != nil {
		return before, err
	}
	root := scope.Workspace
	settings := map[string]any{}
	switch kind {
	case "google", "slack":
		action := "detach"
		if selected {
			action = "attach"
		}
		args := map[string]any{"action": action, "connection_id": id, "connection_owner": item.Owner}
		if kind == "google" {
			_, err = api.personalGoogleOperation(r, root, args)
		} else {
			_, err = api.personalSlackOperation(r, root, args)
		}
	case "computer":
		caller := GetUserFromContext(ctx)
		if !personalLaptopSettingsClaims(caller) || !laptopProjectAllowed(ctx, caller, root) {
			return before, errors.New("Use your own Builder connection to select this computer")
		}
		args := map[string]any{"action": "remove"}
		if selected {
			args = map[string]any{"action": "set", "device_id": id, "folders": []any{}, "commands": false}
		}
		w := httptest.NewRecorder()
		api.laptopAccessAction(w, r, caller, root, args)
		if w.Code >= 400 {
			err = errors.New(laptopActionErrorText(w.Body.String()))
		}
	case "shared_secret":
		operation := "unselect"
		if selected {
			operation = "select"
		}
		names := []any{id}
		// A chosen secret is that name for everyone (actingSecretPicks): unticking drops every pick with the name.
		for _, picked := range before.Shared {
			if !selected && picked != id && isVaultSecretName(picked) && vaultSecretShortName(picked) == vaultSecretShortName(id) {
				names = append(names, picked)
			}
		}
		settings["secrets"] = map[string]any{operation: names}
	case "mcp":
		err = api.selectVaultServer(ctx, person, root, id, selected)
		if err == nil && selected {
			if linkedKey := linkedKeyForCompanyMCP(id); linkedKey != "" && companyKeyAllowedForPerson(linkedKey, person) {
				settings["secrets"] = map[string]any{"select": []any{linkedKey}}
				log.Printf("[VAULT_MCP] event=linked_key_attached connector=%s key=%s person=%s workspace=%q", id, linkedKey, logUsernameForUserID(person), root)
			}
		}
	default:
		return before, errors.New("Choose an app, secret or computer from Vault")
	}
	if err != nil {
		return before, err
	}
	if len(settings) > 0 {
		w := httptest.NewRecorder()
		if isCrewProjectPath(root) {
			manifest, e := readCrewProjectManifests(ctx, crewProfileID, root)
			if e != nil {
				return before, e
			}
			settings["crew_id"] = manifest.ID
			api.externalCrewSettingsCall(w, r, "update_settings", settings)
		} else {
			level, manifest := workflowAccessForWorkspacePath(ctx, GetUserFromContext(ctx), root)
			if manifest == nil {
				return before, errors.New("Open a Goal you can build")
			}
			api.externalSettingsCall(w, r, "update_settings", settings, DiscoveredWorkflow{WorkspacePath: root, Manifest: manifest}, level)
		}
		if w.Code >= 400 {
			return before, errors.New(laptopActionErrorText(w.Body.String()))
		}
	}
	log.Printf("[PROJECT_VAULT] actor=%q workspace=%q kind=%q item=%q selected=%t", person, root, kind, id, selected)
	publishCrewPanelForPerson(person)
	return api.projectVaultInventory(ctx, person, root)
}

type projectVaultGroup struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Sharing string             `json:"sharing"`
	Project bool               `json:"project"`
	// Collapsed tells the UI to start this section collapsed (e.g. Your personal vault on online projects).
	Collapsed bool               `json:"collapsed,omitempty"`
	Items     []projectVaultItem `json:"items"`
}

type projectVaultInventory struct {
	Vaults  []projectVaultGroup `json:"vaults"`
	Notices []string            `json:"notices"`
	// Incomplete is set when a lookup failed. A notice alone may only explain something.
	Incomplete bool `json:"-"`
	Servers []string            `json:"selected_servers"`
	// UseAllVaultApps is "Use all my apps automatically" (PLAT-856-394).
	UseAllVaultApps bool               `json:"use_all_vault_apps"`
	Shared          []string           `json:"selected_global_secret_names"`
	Computer        crewLaptopSettings `json:"-"`
	// ProjectPlace is "server" for online/server projects or "mac" for local Mac projects.
	ProjectPlace string `json:"project_place,omitempty"`
	// CrewID is set when ProjectVaultMode is true (online server Crew).
	CrewID string `json:"crew_id,omitempty"`
	// ProjectVaultMode is true for a server Crew using its shared Project vault (no personal-selection checkboxes).
	ProjectVaultMode bool `json:"project_vault_mode,omitempty"`
	// CanEditProjectVault is server-decided: true only for the server Crew's main owner and active co-owners.
	CanEditProjectVault bool `json:"can_edit_project_vault,omitempty"`
	// Role is the caller's server-decided role on this project ("owner", "co_owner", "user", "reader", "none", or "").
	Role string `json:"role,omitempty"`
}

// copyPersonalSecretToProjectVault copies one of person's personal keys into the online project's
// Project vault server-to-server (never exposing the value to the browser). Owner and co-owners only.
func (api *StreamingAPI) copyPersonalSecretToProjectVault(ctx context.Context, person, workspace, name string) (projectVaultInventory, error) {
	var empty projectVaultInventory
	r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	if mcpCaller(ctx) != person {
		return empty, errors.New("Use your own project chat to open Vault")
	}
	scope, err := personalConnectionItemScope(r, workspace, true, "Vault", "Vault")
	if err != nil {
		return empty, err
	}
	root := scope.Workspace
	project := serverCrewForPath(root)
	if project == "" {
		log.Printf("[PROJECT_VAULT] event=copy_secret_refused workspace=%s person=%s secret=%s reason=not_server_crew", root, logUsernameForUserID(person), vaultSecretShortName(name))
		return empty, errNotServerCrew
	}
	if !slices.Contains(crewVaultOwners(project), person) || !personVaultActive(person) || crewIsProjectUser(root, person) {
		log.Printf("[PROJECT_VAULT] event=copy_secret_refused project=%s person=%s secret=%s reason=not_vault_owner", project, logUsernameForUserID(person), vaultSecretShortName(name))
		return empty, errCrewVaultOwner
	}
	_, short, _, err := api.copySecretInto(ctx, person, root, name, secretPlaceProject)
	if err != nil {
		log.Printf("[PROJECT_VAULT] event=copy_secret_refused project=%s person=%s secret=%s reason=copy_failed", project, logUsernameForUserID(person), vaultSecretShortName(name))
		return empty, err
	}
	log.Printf("[PROJECT_VAULT] event=copy_secret project=%s person=%s secret=%s", project, logUsernameForUserID(person), short)
	publishCrewPanelForPerson(person)
	return api.projectVaultInventory(ctx, person, root)
}

func logProjectVaultPanelState(root, person string, out projectVaultInventory) {
	mode := "personal_select"
	if out.ProjectVaultMode {
		mode = "project_vault"
	}
	projID := out.CrewID
	if projID == "" {
		projID = root
	}
	role := out.Role
	if role == "" {
		role = "none"
	}
	projApps, projKeys, compKeys, personalItems := 0, 0, 0, 0
	personalCollapsed := false
	for _, g := range out.Vaults {
		switch g.ID {
		case "project_vault":
			for _, it := range g.Items {
				if it.Kind == "mcp" {
					projApps++
				} else if it.Kind == "shared_secret" {
					projKeys++
				}
			}
		case "company":
			for _, it := range g.Items {
				if it.Kind == "shared_secret" {
					compKeys++
				}
			}
		case "yours":
			personalItems = len(g.Items)
			personalCollapsed = g.Collapsed
		}
	}
	logOnChange(
		"project_vault_panel|"+root+"|"+person,
		"[PROJECT_VAULT] event=panel_state project=%s person=%s place=%s mode=%s role=%s can_edit=%t project_apps=%d project_keys=%d company_keys=%d personal_items=%d personal_collapsed=%t incomplete=%t",
		projID, logUsernameForUserID(person), out.ProjectPlace, mode, role, out.CanEditProjectVault,
		projApps, projKeys, compKeys, personalItems, personalCollapsed, out.Incomplete,
	)
}

// couldNotCheck adds the notice for a lookup that failed.
func (out *projectVaultInventory) couldNotCheck(line string) {
	out.Notices = append(out.Notices, line)
	out.Incomplete = true
}

func (api *StreamingAPI) projectVaultInventory(ctx context.Context, person, workspace string) (projectVaultInventory, error) {
	out := projectVaultInventory{Vaults: []projectVaultGroup{}, Notices: vaultRenameNotices(workspace)}
	r := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	if mcpCaller(ctx) != person {
		return out, errors.New("Use your own project chat to open Vault")
	}
	scope, err := personalConnectionItemScope(r, workspace, true, "Vault", "Vault")
	if err != nil {
		return out, err
	}
	root := scope.Workspace
	if project := serverCrewForPath(root); project != "" {
		return api.serverCrewVaultInventory(ctx, r, person, root, project)
	}
	if IsLocalMode() {
		out.ProjectPlace = "mac"
	} else {
		out.ProjectPlace = "server"
	}
	out.Role = crewRoleOf(root, person)
	raw, found, err := readProjectRuntimeManifest(ctx, "work", root)
	if err != nil || !found {
		return out, errors.New("Project selections could not be read. Reopen the project and try again")
	}
	var saved struct {
		Capabilities WorkflowCapabilities `json:"capabilities"`
	}
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return out, errors.New("Project selections could not be read")
	}
	caps := saved.Capabilities
	out.Servers = savedAppSelection(caps.SelectedServers)
	out.UseAllVaultApps = !caps.ChosenVaultAppsOnly
	out.Shared = []string{}
	if caps.SelectedGlobalSecretNames != nil {
		out.Shared = append(out.Shared, (*caps.SelectedGlobalSecretNames)...)
	}
	// With every Vault app on, each app the owner may use is in use; otherwise only the chosen ones. Report actual use.
	chosenOnly := caps.ChosenVaultAppsOnly
	lender := api.projectSecretsOwner(person, root)
	var (
		lenderAccess vaultAccessInventory
		lenderErr    error
		vaultsData   []byte
		vaultsErr    error
		personAccess vaultAccessInventory
		personAccErr error
		googleData   any
		googleErr    error
		slackData    any
		slackErr     error
	)
	var invWG sync.WaitGroup
	invWG.Add(4)
	go func() {
		defer invWG.Done()
		lenderAccess, lenderErr = vaultAccessFor(ctx, lender)
	}()
	go func() {
		defer invWG.Done()
		vaultsData, vaultsErr = vaultPersonRequest(ctx, person, http.MethodGet, "/api/vaults", nil)
	}()
	go func() {
		defer invWG.Done()
		googleData, googleErr = api.personalGoogleOperation(r, root, map[string]any{"action": "list_saved"})
	}()
	go func() {
		defer invWG.Done()
		slackData, slackErr = api.personalSlackOperation(r, root, map[string]any{"action": "list_saved"})
	}()
	if lender != person {
		invWG.Add(1)
		go func() {
			defer invWG.Done()
			personAccess, personAccErr = vaultAccessFor(ctx, person)
		}()
	}
	invWG.Wait()
	available := map[string]bool{}
	for _, row := range lenderAccess.Servers {
		available[row.ID] = true
	}
	// A chosen app is that app for everyone (vaultAppChosen); a chosen secret is that name (actingSecretPicks).
	serverUsed := func(id string) bool {
		return available[id] && !chosenOnly || vaultAppChosen(ctx, out.Servers, id)
	}
	secretUsed := func(name string) bool {
		return slices.ContainsFunc(out.Shared, func(picked string) bool {
			return picked == name || isVaultSecretName(picked) && vaultSecretShortName(picked) == vaultSecretShortName(name)
		})
	}
	if lenderErr != nil {
		out.couldNotCheck("Project app access could not be checked.")
	}
	var list struct {
		Vaults []struct {
			Group struct {
				ID, Name, ProjectRoot string
				Owners                []string
			}
			Members     []string `json:"members"`
			Connections []struct {
				ID, Label, Provider, Status string
				SignInError                 string `json:"sign_in_error"`
				SignIn                      bool   `json:"sign_in"`
				Local                       bool   `json:"local"`
			} `json:"connections"`
			SecretNames []string `json:"secret_names"`
		} `json:"vaults"`
	}
	groups := map[string]*projectVaultGroup{}
	// The person's own keys and apps on this Mac that can move to all their computers (my_computers_vault.go).
	movable, localVaultID := map[string]bool{}, ""
	// Every item lands under one of three headings (PLAT-856-400): Yours, Company, This project only.
	category := map[string]string{}
	if vaultsErr == nil && json.Unmarshal(withVaultSignInErrors(vaultsData), &list) == nil {
		for _, row := range list.Vaults {
			// A place's own vault (Brain's keystore) is not a product's to use.
			if row.Group.ProjectRoot != "" {
				continue
			}
			group := &projectVaultGroup{ID: row.Group.ID, Name: row.Group.Name, Items: []projectVaultItem{}}
			switch {
			case slices.Contains(row.Group.Owners, person) && len(settingsWith(row.Members, row.Group.Owners...)) <= 1:
				category[group.ID] = "yours"
			default:
				category[group.ID] = "company"
			}
			own := IsLocalMode() && lender == person && slices.Contains(row.Group.Owners, person) && row.Group.Name == personalVaultName
			if own {
				localVaultID = row.Group.ID
			}
			for _, c := range row.Connections {
				status := "needs_attention"
				if c.Status == "active" && c.SignInError == "" {
					status = "connected"
				}
				movable["mcp:"+c.ID] = own && !c.Local && status == "connected"
				group.Items = append(group.Items, projectVaultItem{ID: c.ID, Name: c.Label, Provider: c.Provider, Kind: "mcp", SignIn: c.SignIn, Status: status, Selected: serverUsed(c.ID), CanSelect: available[c.ID] || lender == person || slices.Contains(out.Servers, vaultServerName(c.ID))})
			}
			for _, name := range row.SecretNames {
				movable["shared_secret:"+name] = own && !slices.ContainsFunc(gitHubConnections(person), func(rec githubAccountRecord) bool { return rec.SecretName == name })
				group.Items = append(group.Items, projectVaultItem{ID: name, Name: vaultSecretShortName(name), Kind: "shared_secret", Status: "stored", Selected: secretUsed(name), CanSelect: true})
			}
			groups[group.ID] = group
		}
	} else {
		out.couldNotCheck("Vaults could not be loaded. Ask in chat to check the connection.")
	}
	// Company and other shared grants are included even when they are not
	// person-owned vaults. Runtime metadata contains no credential values.
	access, accessErr := lenderAccess, lenderErr
	if lender != person {
		access, accessErr = personAccess, personAccErr
	}
	if accessErr == nil {
		for _, row := range access.Groups {
			if row.ProjectRoot != "" {
				continue
			}
			group := groups[row.ID]
			if group == nil {
				group = &projectVaultGroup{ID: row.ID, Name: row.Name, Items: []projectVaultItem{}}
				groups[row.ID] = group
				category[row.ID] = "company"
			}
			for _, c := range row.Servers {
				if slices.ContainsFunc(group.Items, func(i projectVaultItem) bool { return i.Kind == "mcp" && i.ID == c.ID }) {
					continue
				}
				group.Items = append(group.Items, projectVaultItem{ID: c.ID, Name: c.Label, Provider: c.Provider, Kind: "mcp", Status: "connected", Selected: serverUsed(c.ID), CanSelect: available[c.ID] || lender == person || slices.Contains(out.Servers, vaultServerName(c.ID))})
			}
			for _, secret := range row.Secrets {
				if slices.ContainsFunc(group.Items, func(i projectVaultItem) bool { return i.ID == secret.Name }) {
					continue
				}
				group.Items = append(group.Items, projectVaultItem{ID: secret.Name, Name: vaultSecretShortName(secret.Name), Kind: "shared_secret", Status: "stored", Selected: secretUsed(secret.Name), CanSelect: true})
			}
		}
	} else {
		out.couldNotCheck("Shared Vault access could not be checked.")
	}
	if lender != person {
		project := &projectVaultGroup{ID: "project-apps", Name: "the project's owner", Project: true, Items: []projectVaultItem{}}
		// The owner's secrets this project uses, lent to everyone who builds in it (names only).
		for _, name := range out.Shared {
			seen := false
			for _, group := range groups {
				seen = seen || slices.ContainsFunc(group.Items, func(i projectVaultItem) bool { return i.Kind == "shared_secret" && i.ID == name })
			}
			if !seen {
				project.Items = append(project.Items, projectVaultItem{ID: name, Name: vaultSecretShortName(name), Kind: "shared_secret", Status: "stored", Selected: true, CanSelect: true})
			}
		}
		category[project.ID] = "project"
		for _, row := range lenderAccess.Servers {
			seen := false
			for _, group := range groups {
				seen = seen || slices.ContainsFunc(group.Items, func(i projectVaultItem) bool { return i.Kind == "mcp" && i.ID == row.ID })
			}
			if serverUsed(row.ID) && !seen {
				project.Items = append(project.Items, projectVaultItem{ID: row.ID, Name: row.Label, Provider: row.Provider, Kind: "mcp", Status: "connected", Selected: true, CanSelect: true})
			}
		}
		groups[project.ID] = project
	}
	// Shared Google connections use the existing company registry, rather than
	// personal list_saved. Show the same project-scoped accounts as the Google
	// tools without making them attachable through personal-account controls.
	if google := services.GetGmailService(); google != nil {
		company := &projectVaultGroup{ID: "company-google", Name: "Company Google", Items: []projectVaultItem{}}
		category[company.ID] = "company"
		scope := gmailToolScope(root)
		current, _ := google.ConnectionForScope("", scope)
		for _, account := range google.ConnectionsUsableFrom(scope) {
			if account.IsPrivate() {
				continue
			}
			status := "needs_attention"
			if account.Enabled && account.Status == services.GmailConnectionConnected {
				status = "connected"
			}
			company.Items = append(company.Items, projectVaultItem{ID: account.ID, Name: account.DisplayName, AccountEmail: account.Email, Provider: "Google", Kind: "google", Status: status, Selected: account.ID == current.ID})
		}
		groups[company.ID] = company
	}
	personal := projectVaultGroup{ID: "personal", Name: "you", Items: []projectVaultItem{}}
	if googleErr == nil {
		encoded, _ := json.Marshal(googleData)
		var result struct {
			Accounts []personalGoogleAccountRow `json:"accounts"`
		}
		if json.Unmarshal(encoded, &result) == nil {
			for _, a := range result.Accounts {
				status := "needs_attention"
				if a.Connected {
					status = "connected"
				}
				email := ""
				if a.Mine {
					email = a.Google.Email
				}
				personal.Items = append(personal.Items, projectVaultItem{ID: a.ID, Name: a.Label, AccountEmail: email, Provider: "Google", Owner: a.Owner, Kind: "google", Status: status, Selected: a.Selected, CanSelect: a.CanAdd || a.CanDetach})
			}
		}
	} else {
		out.couldNotCheck("Google account status could not be checked.")
	}
	if slackErr == nil {
		encoded, _ := json.Marshal(slackData)
		var result slackAccountsResponse
		if json.Unmarshal(encoded, &result) == nil {
			for _, a := range result.Accounts {
				seen := false
				for _, group := range groups {
					for i := range group.Items {
						if group.Items[i].ID == a.ID && group.Items[i].Kind == "mcp" {
							// Keep the canonical MCP selection; identify the already-authorized personal Slack app.
							group.Items[i].App = "slack"
							seen = true
						}
					}
				}
				if seen {
					continue
				}
				status := "needs_attention"
				if a.Connected && a.Problem == "" {
					status = "connected"
				}
				identity := formatSlackIdentity(vaultSlackIdentity{TeamName: a.TeamName, UserName: a.UserName})
				personal.Items = append(personal.Items, projectVaultItem{ID: a.ID, Name: a.Label, AccountEmail: identity, Provider: "Slack", Owner: a.Owner, Kind: "slack", Status: status, Selected: a.Selected, CanSelect: a.CanAdd || a.CanDetach})
			}
		}
	} else {
		out.couldNotCheck("Slack account status could not be checked.")
	}
	if caller := GetUserFromContext(ctx); caller != nil && laptopProjectAllowed(ctx, caller, root) {
		if comp, compErr := readLaptopSettings(person, root); compErr != nil {
			out.couldNotCheck("Computer selection could not be checked.")
		} else {
			out.Computer = comp
		}
		for _, device := range api.localDeviceListForOwner(caller) {
			rememberVaultComputer(person, device.DeviceID)
			personal.Items = append(personal.Items, projectVaultItem{ID: device.DeviceID, Name: device.DeviceID, Kind: "computer", Status: "online", Selected: out.Computer.DeviceID == device.DeviceID, CanSelect: true})
		}
		for _, id := range knownVaultComputers(person) {
			if !slices.ContainsFunc(personal.Items, func(i projectVaultItem) bool { return i.Kind == "computer" && i.ID == id }) {
				personal.Items = append(personal.Items, projectVaultItem{ID: id, Name: id, Kind: "computer", Status: "offline", Selected: out.Computer.DeviceID == id, CanSelect: true})
			}
		}
		if out.Computer.DeviceID != "" && !slices.ContainsFunc(personal.Items, func(i projectVaultItem) bool { return i.Kind == "computer" && i.ID == out.Computer.DeviceID }) {
			personal.Items = append(personal.Items, projectVaultItem{ID: out.Computer.DeviceID, Name: out.Computer.DeviceID, Kind: "computer", Status: "offline", Selected: true, CanSelect: true})
		}
	}
	groups[personal.ID] = &personal
	category[personal.ID] = "yours"
	headings := []projectVaultGroup{
		{ID: "yours", Name: "Yours", Sharing: "Only you, and the projects you build that use them", Items: []projectVaultItem{}},
		{ID: "company", Name: "Company", Sharing: "Given to you by an administrator", Items: []projectVaultItem{}},
		{ID: "project", Name: "The project's owner", Sharing: "Lent by the project's owner", Project: true, Items: []projectVaultItem{}},
	}
	ids := make([]string, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	// Yours first, so an item reached both as yours and through a group shows as yours; then by source name.
	order := map[string]int{"yours": 0, "company": 1, "project": 2}
	sort.SliceStable(ids, func(i, j int) bool {
		if order[category[ids[i]]] != order[category[ids[j]]] {
			return order[category[ids[i]]] < order[category[ids[j]]]
		}
		return strings.ToLower(groups[ids[i]].Name) < strings.ToLower(groups[ids[j]].Name)
	})
	seen := map[string]bool{}
	isAdmin := canManageGlobalSecrets(person)
	for _, id := range ids {
		group, heading := groups[id], &headings[order[category[id]]]
		source := group.Name
		if source == "Platform" {
			source = "Everyone"
		} else if category[id] == "yours" {
			source = "you"
		}
		for _, item := range group.Items {
			if key := item.Kind + ":" + item.ID; !seen[key] {
				seen[key] = true
				item.Source = source
				if item.Kind == "shared_secret" {
					item.CanReveal = category[id] == "yours" || (isAdmin && category[id] != "project")
				}
				heading.Items = append(heading.Items, item)
			}
		}
	}
	itemLocation := "server"
	if IsLocalMode() {
		itemLocation = "mac"
	}
	if yours := &headings[0]; len(yours.Items) > 0 {
		used := api.personalUsedIn(ctx, person)
		for i, item := range yours.Items {
			if yours.Items[i].Location == "" && (item.Kind == "mcp" || item.Kind == "shared_secret" || item.Kind == "google" || item.Kind == "slack") {
				yours.Items[i].Location = itemLocation
			}
			if item.Kind == "mcp" || item.Kind == "shared_secret" || item.Kind == "computer" {
				yours.Items[i].UsedIn = used.forItem(item.Kind, item.ID)
			}
		}
	}
	// On a Mac, the person's items on their servers stand beside the ones on this Mac (#3596, #7107).
	if IsLocalMode() {
		headings[0].Items = api.addServerVaultItems(ctx, lender, root, headings[0].Items, movable, localVaultID, chosenOnly, out.Servers, secretUsed)
		for _, name := range api.macCompanyKeyNames(ctx, person, root) {
			if !slices.ContainsFunc(headings[1].Items, func(i projectVaultItem) bool { return i.Kind == "shared_secret" && i.ID == name }) {
				headings[1].Items = append(headings[1].Items, projectVaultItem{
					ID:        name,
					Name:      name,
					Kind:      "shared_secret",
					Status:    "stored",
					Source:    "Company key",
					Location:  "server",
					Selected:  true,
					CanSelect: false,
				})
			}
		}
	}
	// Company keys (#4148, #8697): org-wide keys and Team/User-scoped keys allowed for this person appear under Company.
	if companyKeysOn() {
		company := &headings[1]
		for _, name := range companyKeyNames() {
			if !companyKeyAllowedForPerson(name, person) {
				continue
			}
			if !slices.ContainsFunc(company.Items, func(i projectVaultItem) bool { return i.Kind == "shared_secret" && i.ID == name }) {
				company.Items = append(company.Items, projectVaultItem{ID: name, Name: name, Kind: "shared_secret", Status: "stored", Source: "Everyone", Location: "server", Selected: secretUsed(name), CanSelect: true, CanReveal: isAdmin})
			}
		}
	}
	for _, heading := range headings {
		if len(heading.Items) > 0 {
			out.Vaults = append(out.Vaults, heading)
		}
	}
	logProjectVaultPanelState(root, person, out)
	return out, nil
}

// serverCrewVaultInventory builds the server-decided Vault panel snapshot for an online project (server Crew).
// Sections: (1) Project vault (always shown, no checkboxes; edit/reveal/remove for owner & co-owners only),
// (2) Company keys (used automatically, marked when overridden by a Project vault key), and
// (3) Your personal vault (starts collapsed; own-turn items with "On the server" location labels and
// 1-click Copy to project for owners/co-owners).
func (api *StreamingAPI) serverCrewVaultInventory(ctx context.Context, r *http.Request, person, root, project string) (projectVaultInventory, error) {
	role := crewRoleOf(root, person)
	canEdit := slices.Contains(crewVaultOwners(project), person) && personVaultActive(person) && !crewIsProjectUser(root, person)
	out := projectVaultInventory{
		Vaults:              []projectVaultGroup{},
		Notices:             vaultRenameNotices(root),
		Servers:             []string{},
		Shared:              []string{},
		ProjectPlace:        "server",
		CrewID:              project,
		ProjectVaultMode:    true,
		CanEditProjectVault: canEdit,
		Role:                role,
	}
	var (
		crewContents crewVaultContents
		crewErr      error
		vaultsData   []byte
		vaultsErr    error
		googleData   any
		googleErr    error
		slackData    any
		slackErr     error
	)
	var invWG sync.WaitGroup
	if vaultConfigured() {
		invWG.Add(2)
		go func() {
			defer invWG.Done()
			crewContents, crewErr = api.readCrewVault(ctx, project)
		}()
		go func() {
			defer invWG.Done()
			vaultsData, vaultsErr = vaultPersonRequest(ctx, person, http.MethodGet, "/api/vaults", nil)
		}()
	}
	invWG.Add(2)
	go func() {
		defer invWG.Done()
		googleData, googleErr = api.personalGoogleOperation(r, root, map[string]any{"action": "list_saved"})
	}()
	go func() {
		defer invWG.Done()
		slackData, slackErr = api.personalSlackOperation(r, root, map[string]any{"action": "list_saved"})
	}()
	invWG.Wait()

	// 1. Project vault section (always present on online projects so empty state + add actions render cleanly).
	projectGroup := projectVaultGroup{
		ID:      "project_vault",
		Name:    "Project vault",
		Sharing: "Every chat, agent, schedule, and workflow in this project uses everything here automatically.",
		Project: true,
		Items:   []projectVaultItem{},
	}
	projectKeyNames := map[string]bool{}
	projectProviders := map[string]bool{}
	if vaultConfigured() {
		if crewErr != nil {
			out.couldNotCheck("Could not load the project vault right now. Existing chats keep working; try again in a moment.")
		} else {
			for _, c := range crewContents.Apps {
				status := "needs_attention"
				if c.Status == "active" && c.SignInError == "" {
					status = "connected"
				}
				if p := strings.ToLower(strings.TrimSpace(c.Provider)); p != "" {
					projectProviders[p] = true
				}
				out.Servers = append(out.Servers, vaultServerName(c.ID))
				projectGroup.Items = append(projectGroup.Items, projectVaultItem{
					ID:        c.ID,
					Name:      c.Label,
					Kind:      "mcp",
					Provider:  c.Provider,
					Source:    "Project vault",
					Location:  "server",
					SignIn:    c.SignIn,
					Status:    status,
					Selected:  true,
					CanSelect: false,
					CanRemove: canEdit,
				})
			}
			sortedSecrets := append([]string(nil), crewContents.SecretNames...)
			sort.Slice(sortedSecrets, func(i, j int) bool {
				return strings.ToLower(vaultSecretShortName(sortedSecrets[i])) < strings.ToLower(vaultSecretShortName(sortedSecrets[j]))
			})
			for _, full := range sortedSecrets {
				short := vaultSecretShortName(full)
				projectKeyNames[short] = true
				out.Shared = append(out.Shared, full)
				projectGroup.Items = append(projectGroup.Items, projectVaultItem{
					ID:        full,
					Name:      short,
					Kind:      "shared_secret",
					Source:    "Project vault",
					Location:  "server",
					Status:    "stored",
					Selected:  true,
					CanSelect: false,
					CanReveal: canEdit,
					CanRemove: canEdit,
				})
			}
		}
	}
	out.Vaults = append(out.Vaults, projectGroup)

	// 2. Company keys (+ company Google accounts when configured).
	companyGroup := projectVaultGroup{
		ID:      "company",
		Name:    "Company keys",
		Sharing: "Available automatically across online projects. A Project vault key with the same name takes priority.",
		Items:   []projectVaultItem{},
	}
	isAdmin := canManageGlobalSecrets(person)
	if companyKeysOn() {
		for _, name := range companyKeyNames() {
			if !companyKeyAllowedForProject(name, project) {
				continue
			}
			companyGroup.Items = append(companyGroup.Items, projectVaultItem{
				ID:                  name,
				Name:                name,
				Kind:                "shared_secret",
				Source:              "Company key",
				Location:            "server",
				Status:              "stored",
				Selected:            true,
				CanSelect:           false,
				CanReveal:           isAdmin,
				OverriddenByProject: projectKeyNames[name],
			})
		}
	}
	if google := services.GetGmailService(); google != nil {
		scope := gmailToolScope(root)
		current, _ := google.ConnectionForScope("", scope)
		for _, account := range google.ConnectionsUsableFrom(scope) {
			if account.IsPrivate() {
				continue
			}
			status := "needs_attention"
			if account.Enabled && account.Status == services.GmailConnectionConnected {
				status = "connected"
			}
			companyGroup.Items = append(companyGroup.Items, projectVaultItem{
				ID:           account.ID,
				Name:         account.DisplayName,
				AccountEmail: account.Email,
				Provider:     "Google",
				Source:       "Company Google",
				Location:     "server",
				Kind:         "google",
				Status:       status,
				Selected:     account.ID == current.ID,
				CanSelect:    false,
			})
		}
	}
	if len(companyGroup.Items) > 0 {
		out.Vaults = append(out.Vaults, companyGroup)
	}

	// 3. Your personal vault (starts collapsed on online projects per owner decision, 6 Dec).
	yoursGroup := projectVaultGroup{
		ID:        "yours",
		Name:      "Your personal vault",
		Sharing:   "Your personal apps and keys on the server join your own chats, schedules, Watchers, and own-agent messages here — never teammates, bots, webhooks, or workflows.",
		Collapsed: true,
		Items:     []projectVaultItem{},
	}
	seenPersonal := map[string]bool{}
	if vaultConfigured() {
		var list struct {
			Vaults []struct {
				Group struct {
					ID, Name, ProjectRoot string
					Owners                []string
				}
				Members     []string `json:"members"`
				Connections []struct {
					ID, Label, Provider, Status string
					SignInError                 string `json:"sign_in_error"`
					SignIn                      bool   `json:"sign_in"`
				} `json:"connections"`
				SecretNames []string `json:"secret_names"`
			} `json:"vaults"`
		}
		if vaultsErr == nil && json.Unmarshal(withVaultSignInErrors(vaultsData), &list) == nil {
			for _, row := range list.Vaults {
				if row.Group.ProjectRoot != "" {
					continue
				}
				isPersonal := slices.Contains(row.Group.Owners, person) && len(settingsWith(row.Members, row.Group.Owners...)) <= 1
				if !isPersonal {
					continue
				}
				for _, c := range row.Connections {
					if seenPersonal["mcp:"+c.ID] {
						continue
					}
					seenPersonal["mcp:"+c.ID] = true
					status := "needs_attention"
					if c.Status == "active" && c.SignInError == "" {
						status = "connected"
					}
					yoursGroup.Items = append(yoursGroup.Items, projectVaultItem{
						ID:                  c.ID,
						Name:                c.Label,
						Kind:                "mcp",
						Provider:            c.Provider,
						Source:              "you",
						Location:            "server",
						SignIn:              c.SignIn,
						Status:              status,
						Selected:            false,
						CanSelect:           false,
						OverriddenByProject: projectProviders[strings.ToLower(strings.TrimSpace(c.Provider))],
					})
				}
				sortedPersonalSecrets := append([]string(nil), row.SecretNames...)
				sort.Slice(sortedPersonalSecrets, func(i, j int) bool {
					return strings.ToLower(vaultSecretShortName(sortedPersonalSecrets[i])) < strings.ToLower(vaultSecretShortName(sortedPersonalSecrets[j]))
				})
				for _, full := range sortedPersonalSecrets {
					if seenPersonal["shared_secret:"+full] {
						continue
					}
					seenPersonal["shared_secret:"+full] = true
					short := vaultSecretShortName(full)
					overridden := projectKeyNames[short]
					yoursGroup.Items = append(yoursGroup.Items, projectVaultItem{
						ID:                  full,
						Name:                short,
						Kind:                "shared_secret",
						Source:              "you",
						Location:            "server",
						Status:              "stored",
						Selected:            false,
						CanSelect:           false,
						CanReveal:           true,
						OverriddenByProject: overridden,
						CanCopyToProject:    canEdit && !overridden,
					})
				}
			}
		} else {
			out.couldNotCheck("Your personal vault could not be loaded right now.")
		}
	}
	if googleErr == nil {
		encoded, _ := json.Marshal(googleData)
		var result struct {
			Accounts []personalGoogleAccountRow `json:"accounts"`
		}
		if json.Unmarshal(encoded, &result) == nil {
			for _, a := range result.Accounts {
				status := "needs_attention"
				if a.Connected {
					status = "connected"
				}
				email := ""
				if a.Mine {
					email = a.Google.Email
				}
				yoursGroup.Items = append(yoursGroup.Items, projectVaultItem{
					ID:           a.ID,
					Name:         a.Label,
					AccountEmail: email,
					Provider:     "Google",
					Owner:        a.Owner,
					Source:       "you",
					Location:     "server",
					Kind:         "google",
					Status:       status,
					Selected:     a.Selected,
					CanSelect:    a.CanAdd || a.CanDetach,
				})
			}
		}
	} else {
		out.couldNotCheck("Google account status could not be checked.")
	}
	if slackErr == nil {
		encoded, _ := json.Marshal(slackData)
		var result slackAccountsResponse
		if json.Unmarshal(encoded, &result) == nil {
			for _, a := range result.Accounts {
				if seenPersonal["mcp:"+a.ID] {
					for i := range yoursGroup.Items {
						if yoursGroup.Items[i].Kind == "mcp" && yoursGroup.Items[i].ID == a.ID {
							yoursGroup.Items[i].App = "slack"
						}
					}
					continue
				}
				status := "needs_attention"
				if a.Connected && a.Problem == "" {
					status = "connected"
				}
				identity := formatSlackIdentity(vaultSlackIdentity{TeamName: a.TeamName, UserName: a.UserName})
				yoursGroup.Items = append(yoursGroup.Items, projectVaultItem{
					ID:           a.ID,
					Name:         a.Label,
					AccountEmail: identity,
					Provider:     "Slack",
					Owner:        a.Owner,
					Source:       "you",
					Location:     "server",
					Kind:         "slack",
					Status:       status,
					Selected:     a.Selected,
					CanSelect:    a.CanAdd || a.CanDetach,
				})
			}
		}
	} else {
		out.couldNotCheck("Slack account status could not be checked.")
	}
	if caller := GetUserFromContext(ctx); caller != nil && laptopProjectAllowed(ctx, caller, root) {
		if comp, compErr := readLaptopSettings(person, root); compErr != nil {
			out.couldNotCheck("Computer selection could not be checked.")
		} else {
			out.Computer = comp
		}
		for _, device := range api.localDeviceListForOwner(caller) {
			rememberVaultComputer(person, device.DeviceID)
			yoursGroup.Items = append(yoursGroup.Items, projectVaultItem{ID: device.DeviceID, Name: device.DeviceID, Source: "you", Kind: "computer", Status: "online", Selected: out.Computer.DeviceID == device.DeviceID, CanSelect: true})
		}
		for _, id := range knownVaultComputers(person) {
			if !slices.ContainsFunc(yoursGroup.Items, func(i projectVaultItem) bool { return i.Kind == "computer" && i.ID == id }) {
				yoursGroup.Items = append(yoursGroup.Items, projectVaultItem{ID: id, Name: id, Source: "you", Kind: "computer", Status: "offline", Selected: out.Computer.DeviceID == id, CanSelect: true})
			}
		}
		if out.Computer.DeviceID != "" && !slices.ContainsFunc(yoursGroup.Items, func(i projectVaultItem) bool { return i.Kind == "computer" && i.ID == out.Computer.DeviceID }) {
			yoursGroup.Items = append(yoursGroup.Items, projectVaultItem{ID: out.Computer.DeviceID, Name: out.Computer.DeviceID, Source: "you", Kind: "computer", Status: "offline", Selected: true, CanSelect: true})
		}
	}
	if len(yoursGroup.Items) > 0 {
		out.Vaults = append(out.Vaults, yoursGroup)
	}
	logProjectVaultPanelState(root, person, out)
	return out, nil
}
