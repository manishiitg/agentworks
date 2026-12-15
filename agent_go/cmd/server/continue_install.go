package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/gorilla/mux"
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
	refuse := func(reason string) {
		log.Printf("[AGENT_DESTINATION] event=setup_refused project=%s reason=%s", project, reason)
		externalError(w, 403, "setup_unavailable", "Check the project and your sign-in at the destination.")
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
			api.importPersonalGoogle(w, r, user, root)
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
	ok, kind := false, "unknown"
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
		ok = api.installMachineKey(ctx, user, root, in.Key, in.Value)
	case in.Home != "":
		kind = "personal_app"
		home, found := homeVaultServer(ctx, user)
		ok = found && in.Person != "" && home.User.ID == in.Person && strings.EqualFold(strings.TrimRight(home.Server, "/"), strings.TrimRight(in.Home, "/"))
		if ok && in.ExistingKey != "" {
			forgetMyComputersVault(user)
			ok = api.useHomeKey(ctx, user, root, in.ExistingKey)
		} else if ok && in.Connector != "" {
			forgetMyComputersVault(user)
			ok = vaultConnectionID.MatchString(in.Connector) && api.selectVaultServer(ctx, user, root, serverVaultName(home.ID, in.Connector), true) == nil
		}
	case in.App != nil:
		kind = "key_app"
		a := *in.App
		if a.CrewID == "" && a.OAuthServer == "" && a.Provider != "" && a.UpstreamURL != "" {
			id, _, err := importVaultKeyApp(ctx, user, a)
			ok = err == nil && id != "" && api.selectVaultServer(ctx, user, root, id, true) == nil
		}
	}
	if !ok {
		refuse(kind + "_unverified")
		return
	}
	log.Printf("[AGENT_DESTINATION] event=setup_verified project=%s kind=%s", project, kind)
	externalJSON(w, map[string]bool{"verified": true})
}

func (api *StreamingAPI) installMachineKey(ctx context.Context, user, root, name, value string) bool {
	if !vaultSecretUserName.MatchString(name) || value == "" || api.projectSecretsOwner(user, root) != user {
		return false
	}
	vault, err := ensurePersonalVault(ctx, user)
	if err != nil {
		return false
	}
	full, err := vaultSecretName(vault, name)
	if err != nil {
		return false
	}
	if old, exists := managedGlobalValue(full); exists {
		if old != value {
			return false
		}
	} else if api.saveOwnKey(ctx, user, vault, name, value, false) != nil {
		return false
	}
	if selectProjectSecret(ctx, crewProfileID, root, full) != nil {
		return false
	}
	markWorkflowSecretsChanged(root)
	return true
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
	if app.in.OAuthServer == "" {
		app.in.CrewID = ""
		return p.install(ctx, user, transferInstall{App: &app.in})
	}
	home, ok := homeVaultServer(ctx, user)
	if !ok {
		return false
	}
	in := transferInstall{Home: home.Server, Person: home.User.ID}
	if !p.install(ctx, user, in) {
		return false
	}
	_, answer := api.moveVaultAppToServer(ctx, user, home, app.vaultID)
	in.Connector, _ = answer["server_id"].(string)
	return answer["moved"] == true && in.Connector != "" && p.install(ctx, user, in)
}

func (api *StreamingAPI) useHomeKey(ctx context.Context, user, root, name string) bool {
	inv, err := api.projectVaultInventory(ctx, user, root)
	if err != nil {
		return false
	}
	for _, g := range inv.Vaults {
		for _, item := range g.Items {
			if item.Kind == "shared_secret" && item.Location == "server" && item.Everywhere && item.Name == name {
				_, err := api.selectProjectVaultItem(ctx, user, root, item.Kind, item.ID, true)
				return err == nil
			}
		}
	}
	return false
}
