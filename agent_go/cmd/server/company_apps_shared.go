package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
)

// Company apps beyond each person's own sign-in (owner, 9 Dec 2026: "integrate vault and brain into company apps"):
//   - Brain is a built-in company app wherever Brain is on: people with a Brain folder role use it in a project with one
//     click (the project's Brain access), everyone else asks an administrator.
//   - An admin may make any company app "one company account": a connection or key in the company Vault, which the
//     Vault shares to specific people and groups. People it is shared with use it in a project with one click; others
//     ask an administrator. Nobody signs in, and its key or sign-in is never shown.
// Asking stores an open request that Company › Connections lists for administrators; it closes when the person has access.

const (
	companySignsInEach    = "each"
	companySignsInCompany = "company"
	companyBrainName      = "Brain"
)

// companyAppSignIn is who signs in to a company app, its audience scope, optional custom MCP config, and linked Vault key (#8818).
type companyAppSignIn struct {
	SignsIn      string            `json:"signs_in,omitempty"`
	VaultKind    string            `json:"vault_kind,omitempty"`
	VaultItem    string            `json:"vault_item,omitempty"`
	Access       string            `json:"access,omitempty"`
	AllowedTeams []string          `json:"allowed_teams,omitempty"`
	AllowedUsers []string          `json:"allowed_users,omitempty"`
	LinkedKey    *string           `json:"linked_key,omitempty"`
	URL          string            `json:"url,omitempty"`
	Protocol     string            `json:"protocol,omitempty"`
	Command      string            `json:"command,omitempty"`
	Args         []string          `json:"args,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Description  string            `json:"description,omitempty"`
}

func (a companyApp) signsInLabel() string {
	if a.companyAccount() {
		return companySignsInCompany
	}
	return companySignsInEach
}

// companyVaultOption is one company Vault item an admin can make a company account: a connection ("mcp", by ID) or a
// key ("shared_secret", by name). Personal vaults are never offered.
type companyVaultOption struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

func companyVaultOptions(ctx context.Context, actor string) ([]companyVaultOption, error) {
	out := []companyVaultOption{}
	if !vaultConfigured() {
		return out, nil
	}
	data, err := vaultServiceRequest(ctx, actor, http.MethodGet, "/api/admin/connectors", nil)
	if err != nil {
		return out, err
	}
	var connectors struct {
		Connectors []struct {
			ID, Label, Provider, VaultID string
		} `json:"connectors"`
	}
	if err := json.Unmarshal(data, &connectors); err != nil {
		return out, errors.New("the company Vault answered oddly")
	}
	for _, c := range connectors.Connectors {
		if c.VaultID != "" {
			continue // someone's own vault
		}
		label := strings.TrimSpace(c.Label)
		if label == "" {
			label = c.Provider
		}
		out = append(out, companyVaultOption{Kind: "mcp", ID: c.ID, Label: label})
	}
	if data, err = vaultServiceRequest(ctx, actor, http.MethodGet, "/api/admin/secrets", nil); err != nil {
		return out, err
	}
	var secrets struct {
		Secrets []struct {
			Name    string `json:"name"`
			Managed bool   `json:"managed"`
			VaultID string `json:"vault_id"`
		} `json:"secrets"`
	}
	if err := json.Unmarshal(data, &secrets); err != nil {
		return out, errors.New("the company Vault answered oddly")
	}
	// Every stored company secret is "managed"; a person's own vault secrets carry a VaultID or a vault_ name. With
	// company keys on (#4148), only stored company keys are offered (no orphaned gateway rows).
	var keys map[string]bool
	if companyKeysOn() {
		keys = map[string]bool{}
		for _, name := range companyKeyNames() {
			keys[name] = true
		}
	}
	for _, s := range secrets.Secrets {
		if s.VaultID != "" || strings.TrimSpace(s.Name) == "" || isVaultSecretName(s.Name) || (keys != nil && !keys[s.Name]) {
			continue
		}
		out = append(out, companyVaultOption{Kind: "shared_secret", ID: s.Name, Label: s.Name})
	}
	return out, nil
}

// companyVaultItem is the company Vault item an admin named, or why it can't be used.
func companyVaultItem(ctx context.Context, actor, kind, id string) (companyVaultOption, error) {
	kind, id = strings.TrimSpace(kind), strings.TrimSpace(id)
	if (kind != "mcp" && kind != "shared_secret") || id == "" {
		return companyVaultOption{}, errors.New(`choose the company account: a Vault connection (vault_kind "mcp", its ID) or key (vault_kind "shared_secret", its name)`)
	}
	options, err := companyVaultOptions(ctx, actor)
	if err != nil {
		return companyVaultOption{}, fmt.Errorf("the company Vault could not be read: %w", err)
	}
	for _, option := range options {
		if option.Kind == kind && option.ID == id {
			return option, nil
		}
	}
	return companyVaultOption{}, errors.New("that connection or key is not in the company Vault")
}

// GET /api/admin/company-apps-vault: the company Vault items an admin can make a company account.
func (api *StreamingAPI) handleCompanyAppsVault(w http.ResponseWriter, r *http.Request) {
	actor := strings.TrimSpace(GetUserIDFromContext(r.Context()))
	w.Header().Set("Cache-Control", "no-store")
	if !vaultConfigured() || !vaultAdminActive(actor) {
		log.Printf("[COMPANY_APPS] event=vault_options_refused actor=%s reason=not_vault_admin", logUsernameForUserID(actor))
		writeAgentProfileError(w, http.StatusForbidden, "Only a Vault administrator can choose a company account.")
		return
	}
	options, err := companyVaultOptions(r.Context(), actor)
	if err != nil {
		log.Printf("[COMPANY_APPS] event=vault_options_refused actor=%s reason=%q", logUsernameForUserID(actor), err.Error())
		writeAgentProfileError(w, http.StatusBadGateway, "The company Vault could not be read: "+err.Error())
		return
	}
	writeAgentProfileJSON(w, http.StatusOK, map[string]any{"items": options})
}

// adminBuiltinApp is a built-in company app as Company › Connections shows it.
type adminBuiltinApp struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"` // sign_in (Google, Slack, GitHub) or brain
	Ready bool   `json:"ready"`
}

func adminBuiltinApps() []adminBuiltinApp {
	out := []adminBuiltinApp{}
	for _, builtin := range companyBuiltins {
		app, err := readMCPApp(builtin.Key)
		out = append(out, adminBuiltinApp{Name: builtin.Name, Kind: "sign_in", Ready: err == nil && app != nil})
	}
	if productEnabled("knowledgebase") {
		out = append(out, adminBuiltinApp{Name: companyBrainName, Kind: "brain", Ready: true})
	}
	return out
}

// companyBrainOffered: Brain is on here and the person has the Brain product.
func companyBrainOffered(person string) bool {
	return productEnabled("knowledgebase") && knowledgebaseProductAllowed(&UserClaims{UserID: person})
}

// companyBrainRow is Brain for the person in one project: connected (they have a folder role and the project uses
// Brain), use_here (the project has Brain off) or ask_access (no folder role yet).
func companyBrainRow(ctx context.Context, person, workspace string) (personCompanyApp, bool) {
	row := personCompanyApp{Name: companyBrainName}
	service, err := knowledgebaseService()
	if err != nil {
		logOnChange("company_apps_brain|"+person, "[COMPANY_APPS] event=app_skipped name=Brain person=%s reason=brain_unavailable", logUsernameForUserID(person))
		return row, false
	}
	access := userAccessForClaims(&UserClaims{UserID: person})
	principal := knowledgebase.Principal{IdentityID: person, IsAdmin: access.Admin && !access.Disabled}
	if !service.CanReadSomewhere(principal) {
		// A new person gets the default folder on their first sync: sync once, then check again.
		if err := knowledgebaseSyncIdentities(ctx, service); err != nil || !service.CanReadSomewhere(principal) {
			row.State = "ask_access"
			return row, true
		}
	}
	row.State = "connected"
	if strings.TrimSpace(workspace) == "" {
		return row, true
	}
	project, err := knowledgeProjectLoad(ctx, person, workspace, false)
	if err != nil {
		logOnChange("company_apps_brain|"+person+"|"+workspace, "[COMPANY_APPS] event=app_skipped name=Brain person=%s workspace=%q reason=project_unreadable", logUsernameForUserID(person), workspace)
		return row, false
	}
	if project.BrainMode() == "off" {
		row.State = "use_here"
	}
	return row, true
}

// companyVaultShare answers whether the company Vault shares an item with a person, from the Vault itself (their
// groups' connections and keys) plus company keys, which reach everyone (#4148). checked is false when the Vault
// could not be read.
type companyVaultShare struct {
	checked bool
	servers map[string]bool
	secrets map[string]bool
}

func companyVaultShareFor(ctx context.Context, person string) companyVaultShare {
	share := companyVaultShare{servers: map[string]bool{}, secrets: map[string]bool{}}
	access, err := vaultAccessFor(ctx, person)
	if err != nil {
		log.Printf("[COMPANY_APPS] event=vault_unchecked person=%s reason=%q", logUsernameForUserID(person), err.Error())
		return share
	}
	share.checked = true
	for _, server := range access.Servers {
		share.servers[server.ID] = true
	}
	for _, secret := range access.Secrets {
		share.secrets[secret.Name] = true
	}
	for _, group := range access.Groups {
		for _, server := range group.Servers {
			share.servers[server.ID] = true
		}
		for _, secret := range group.Secrets {
			share.secrets[secret.Name] = true
		}
	}
	return share
}

func (s companyVaultShare) has(kind, id string) bool {
	if kind == "shared_secret" && companyKeysOn() && isCompanyKeyName(id) {
		return true
	}
	if kind == "mcp" {
		return s.servers[id]
	}
	return s.secrets[id]
}

// companyAccountRow is a company-account app for the person. Whether it is theirs comes from the Vault's sharing; the
// project inventory (never what the project's owner lends) only says whether it is used here and can be picked.
func companyAccountRow(app companyApp, inventory projectVaultInventory, hasProject bool, share companyVaultShare) personCompanyApp {
	row := personCompanyApp{Name: app.Name, CompanyAccount: true, connectionKind: app.VaultKind, ConnectionID: app.VaultItem}
	switch {
	case !share.checked || (hasProject && inventory.Incomplete):
		row.State = "not_here" // couldn't check: never ask for access that may already be there
		return row
	case !share.has(app.VaultKind, app.VaultItem):
		row.State = "ask_access"
		return row
	case !hasProject:
		row.State = "connected"
		return row
	}
	row.State = "not_here" // theirs, but this project can't pick it (an online project uses its own Project vault)
	for _, group := range inventory.Vaults {
		if group.Project {
			continue
		}
		for _, item := range group.Items {
			if item.Kind != app.VaultKind || item.ID != app.VaultItem {
				continue
			}
			if item.Selected {
				row.State = "connected"
				return row
			}
			if item.CanSelect && !inventory.ProjectVaultMode {
				row.State = "use_here"
			}
		}
	}
	return row
}

// companyAppRequest is one person's open ask for access to a company app.
type companyAppRequest struct {
	ID        string `json:"id"`
	App       string `json:"app"`
	Person    string `json:"person"`
	Workspace string `json:"workspace,omitempty"`
	At        string `json:"at"`
}

// adminCompanyAppRequest is a request as Company › Connections lists it.
type adminCompanyAppRequest struct {
	ID      string `json:"id"`
	App     string `json:"app"`
	Person  string `json:"person"`
	Project string `json:"project,omitempty"`
	At      string `json:"at"`
}

var companyAppRequestsMu sync.Mutex

func companyAppRequestsPath() string {
	return filepath.Join(mcpagentTokensRoot(), platformMCPTokenUserID, "company_app_requests.json")
}

func readCompanyAppRequests() []companyAppRequest {
	out := []companyAppRequest{}
	data, err := os.ReadFile(companyAppRequestsPath())
	if err != nil {
		return out
	}
	var saved struct {
		Requests []companyAppRequest `json:"requests"`
	}
	if json.Unmarshal(data, &saved) == nil && saved.Requests != nil {
		out = saved.Requests
	}
	return out
}

func writeCompanyAppRequests(requests []companyAppRequest) error {
	path := companyAppRequestsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(map[string]any{"requests": requests}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func adminCompanyAppRequests() []adminCompanyAppRequest {
	companyAppRequestsMu.Lock()
	defer companyAppRequestsMu.Unlock()
	out := []adminCompanyAppRequest{}
	for _, request := range readCompanyAppRequests() {
		project := ""
		if request.Workspace != "" {
			project = filepath.Base(strings.TrimRight(request.Workspace, "/"))
		}
		out = append(out, adminCompanyAppRequest{ID: request.ID, App: request.App, Person: logUsernameForUserID(request.Person), Project: project, At: request.At})
	}
	return out
}

// withAccessRequests marks the apps the person already asked for, and closes the asks of apps they now have.
func withAccessRequests(person string, apps []personCompanyApp) []personCompanyApp {
	companyAppRequestsMu.Lock()
	defer companyAppRequestsMu.Unlock()
	requests := readCompanyAppRequests()
	if len(requests) == 0 {
		return apps
	}
	kept := requests[:0]
	changed := false
	for _, request := range requests {
		open := true
		if request.Person == person {
			for i := range apps {
				if !strings.EqualFold(apps[i].Name, request.App) {
					continue
				}
				if apps[i].State == "ask_access" {
					apps[i].State = "asked"
				} else {
					open = false
					log.Printf("[COMPANY_APPS] event=request_closed id=%s app=%s person=%s reason=has_access state=%s", request.ID, request.App, logUsernameForUserID(person), apps[i].State)
				}
			}
		}
		if open {
			kept = append(kept, request)
		} else {
			changed = true
		}
	}
	if changed {
		if err := writeCompanyAppRequests(kept); err != nil {
			log.Printf("[COMPANY_APPS] event=request_close_failed person=%s reason=%q", logUsernameForUserID(person), err.Error())
		}
	}
	return apps
}

// DELETE /api/admin/company-app-requests/{id}: an admin closes a request (done, or declined).
func (api *StreamingAPI) handleCompanyAppRequestDone(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(mux.Vars(r)["id"])
	actor := logUsernameForUserID(strings.TrimSpace(GetUserIDFromContext(r.Context())))
	companyAppRequestsMu.Lock()
	defer companyAppRequestsMu.Unlock()
	requests := readCompanyAppRequests()
	kept := requests[:0]
	found := false
	for _, request := range requests {
		if request.ID == id {
			found = true
			log.Printf("[COMPANY_APPS] event=request_closed id=%s app=%s person=%s actor=%s reason=admin", request.ID, request.App, logUsernameForUserID(request.Person), actor)
			continue
		}
		kept = append(kept, request)
	}
	if found {
		if err := writeCompanyAppRequests(kept); err != nil {
			writeAgentProfileError(w, http.StatusInternalServerError, "could not save the requests")
			return
		}
	}
	writeAgentProfileJSON(w, http.StatusOK, map[string]any{"closed": found})
}

// connectCompanyShared is the one click for asking access, Brain and company accounts.
func (api *StreamingAPI) connectCompanyShared(w http.ResponseWriter, r *http.Request, person, workspace string, app personCompanyApp) {
	who := logUsernameForUserID(person)
	reply := map[string]any{"name": app.Name}
	refuse := func(status int, reason, message string) {
		log.Printf("[COMPANY_APPS] event=connect_refused name=%s person=%s workspace=%q from_state=%s reason=%s", app.Name, who, workspace, app.State, reason)
		writeUsersError(w, status, message)
	}
	switch app.State {
	case "connected":
		reply["connected"] = true
	case "asked":
		reply["asked"] = true
		reply["message"] = "You already asked. An administrator will give you access."
	case "ask_access":
		companyAppRequestsMu.Lock()
		requests := readCompanyAppRequests()
		requests = append(requests, companyAppRequest{ID: uuid.NewString(), App: app.Name, Person: person, Workspace: workspace, At: time.Now().UTC().Format(time.RFC3339)})
		err := writeCompanyAppRequests(requests)
		companyAppRequestsMu.Unlock()
		if err != nil {
			refuse(http.StatusInternalServerError, "request_write_failed", "Your request could not be saved. Try again.")
			return
		}
		reply["asked"] = true
		reply["message"] = "Asked. An administrator sees it in Organization › Connections."
	case "use_here":
		if app.Name == companyBrainName && !app.CompanyAccount {
			project, err := knowledgeProjectLoad(r.Context(), person, workspace, true)
			if err != nil {
				refuse(http.StatusForbidden, "not_owner", "Only the project's owner can turn Brain on here. Ask them to.")
				return
			}
			args := map[string]any{"action": "set_project_access", "mode": "write", "expected_manifest_version": project.Version, "request_id": "company-apps-" + uuid.NewString()}
			if _, err := knowledgeProjectExecute(r.Context(), person, workspace, knowledgebase.ToolAccess, args); err != nil {
				refuse(http.StatusBadRequest, "brain_on_failed", err.Error())
				return
			}
		} else if _, err := api.selectProjectVaultItem(r.Context(), person, workspace, app.connectionKind, app.ConnectionID, true); err != nil {
			refuse(http.StatusBadRequest, "select_failed", err.Error())
			return
		}
		reply["connected"] = true
	default:
		refuse(http.StatusConflict, "not_available_here", "This company account can't be used in this project: online projects use their own Project vault.")
		return
	}
	if reply["connected"] == true {
		linkedName := app.LinkedKey
		if linkedName == "" && app.connectionKind == "mcp" {
			linkedName = linkedKeyForCompanyMCP(app.ConnectionID)
		}
		if linked := api.attachLinkedVaultKey(r.Context(), person, workspace, linkedName, app.Name); linked != "" {
			reply["linked_key"] = linked
		}
	}
	log.Printf("[COMPANY_APPS] event=connect name=%s person=%s workspace=%q from_state=%s company_account=%t via=shared", app.Name, who, workspace, app.State, app.CompanyAccount)
	publishCrewPanelForPerson(person)
	w.Header().Set("Cache-Control", "no-store")
	writeUsersJSON(w, http.StatusOK, reply)
}
