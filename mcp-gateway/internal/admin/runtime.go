package admin

import (
	"crypto/subtle"
	"encoding/json"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/auth"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/policy"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/store"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/upstream"
	"net/http"
	"strings"
)

// Only service-authenticated requests may bind a centrally validated user.
func (a *Admin) bindPlatformUser(r *http.Request) error {
	if r.Header.Get("X-Vault-Platform-User") != "1" {
		return nil
	}
	return a.Store.EnsurePlatformUser(a.WorkspaceID, r.Header.Get("X-CapLayer-Actor"))
}

// These routes are service-only, with an identity supplied by the host after
// its central account checks. No upstream URL, bearer, or OAuth config leaves here.
func (a *Admin) runtimeRoutes(mux *http.ServeMux) {
	serviceAuth := func(r *http.Request) bool {
		return a.HumanToken != "" && r.Header.Get("Cookie") == "" && r.Header.Get("Origin") == "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+a.HumanToken)) == 1
	}
	identity := func(r *http.Request) (auth.Identity, string, bool) {
		actor := r.Header.Get("X-CapLayer-Actor")
		valid := serviceAuth(r) && validID.MatchString(actor) && r.Header.Get("X-Vault-Connector") != ""
		if valid && a.bindPlatformUser(r) != nil {
			valid = false
		}
		return auth.Identity{
			UserID:           actor,
			WorkspaceID:      a.WorkspaceID,
			ClientID:         "agentworks",
			AllowedCrewVault: strings.TrimSpace(r.Header.Get("X-Vault-Crew-Vault")),
		}, r.Header.Get("X-Vault-Connector"), valid
	}
	if a.Gateway != nil {
		mux.Handle("/api/admin/runtime/external-mcp", a.Gateway.ExternalProductHandler(func(r *http.Request) (auth.Identity, string, bool) {
			actor, client := r.Header.Get("X-CapLayer-Actor"), r.Header.Get("X-Vault-OAuth-Client")
			valid := serviceAuth(r) && validID.MatchString(actor) && strings.HasPrefix(client, "mcp_client_") && len(client) == 75 && r.Header.Get("X-Vault-Platform-User") == "1"
			if valid && a.bindPlatformUser(r) != nil {
				valid = false
			}
			return auth.Identity{UserID: actor, WorkspaceID: a.WorkspaceID, ClientID: client}, "", valid
		}))
		mux.Handle("/api/admin/runtime/mcp", a.Gateway.ProductHandler(identity))
		mux.Handle("/api/admin/runtime/builder/mcp", a.Gateway.BuilderProductHandler(func(r *http.Request) (auth.Identity, string, bool) {
			id, connector, ok := identity(r)
			id.ClientID = "agentworks-vault-builder"
			return id, connector, ok && r.Header.Get("X-Vault-Builder") == "1"
		}))
	} else {
		mux.HandleFunc("/api/admin/runtime/mcp", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "MCP service unavailable", http.StatusServiceUnavailable)
		})
	}
	inventory := func(builder bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				w.WriteHeader(405)
				return
			}
			actor := r.Header.Get("X-CapLayer-Actor")
			if !serviceAuth(r) || !validID.MatchString(actor) || (builder && r.Header.Get("X-Vault-Builder") != "1") {
				w.WriteHeader(401)
				return
			}
			if err := a.bindPlatformUser(r); err != nil {
				http.Error(w, "platform permissions unavailable", 503)
				return
			}
			id := auth.Identity{UserID: actor, WorkspaceID: a.WorkspaceID, ClientID: "agentworks"}
			if !builder {
				id.AllowedCrewVault = strings.TrimSpace(r.Header.Get("X-Vault-Crew-Vault"))
			}
			type tool struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"input_schema"`
			}
			type row struct {
				ID       string                `json:"id"`
				Label    string                `json:"label"`
				Provider string                `json:"provider"`
				Tools    []tool                `json:"tools"`
				Skills   []upstream.SkillEntry `json:"skills,omitempty"`
			}
			type group struct {
				MemberCount int    `json:"member_count"`
				ProjectRoot string `json:"project_root,omitempty"`
				// Kind is "vault" for a person's own vault; empty for a company group an admin manages.
				Kind        string                 `json:"kind,omitempty"`
				ID          string                 `json:"id"`
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Servers     []row                  `json:"servers"`
				Secrets     []store.SecretResource `json:"secrets"`
			}
			eval, err := policy.NewEvaluator(a.Store)
			if err != nil {
				http.Error(w, "permissions unavailable", 503)
				return
			}
			groups := []group{}
			memberships := []string{}
			if user, ok := a.Store.GetUser(actor); ok && user.WorkspaceID == a.WorkspaceID {
				memberships = a.Store.GroupsOf(actor)
			}
			if builder {
				memberships = nil
				for _, g := range a.Store.ListGroups(a.WorkspaceID) {
					if g.IsVault() && !g.HasOwner(actor) {
						continue
					}
					memberships = append(memberships, g.ID)
				}
			}
			hidden := a.crewVaultHidden(r, builder)
			for _, gid := range memberships {
				g, ok := a.Store.GetGroup(gid)
				if ok && g.WorkspaceID == a.WorkspaceID && !hidden(g.ID) {
					groups = append(groups, group{ID: g.ID, Name: g.Name, Description: g.Description, MemberCount: len(a.Store.MembersOf(g.ID)), ProjectRoot: g.ProjectRoot, Kind: g.Kind, Servers: []row{}, Secrets: a.Store.ListSecrets(a.WorkspaceID, actor, gid, false)})
				}
			}
			rows := []row{}
			toolsByConnector := map[string][]store.ToolSnapshot{}
			for _, t := range a.Store.ListTools(a.WorkspaceID) {
				toolsByConnector[t.ConnectorID] = append(toolsByConnector[t.ConnectorID], t)
			}
			for _, c := range a.Store.ListConnectors(a.WorkspaceID) {
				if c.Status != store.StatusActive || hidden(c.VaultID) {
					continue
				}
				if builder && c.VaultID != "" && !a.Store.VaultOwnedBy(actor, c.VaultID) {
					continue
				}
				item := row{ID: c.ID, Label: c.Label, Provider: c.Provider, Tools: []tool{}}
				for _, t := range toolsByConnector[c.ID] {
					visible := false
					if builder {
						_, err := eval.AuthorizeSetup(id, t.PublicName)
						visible = err == nil
					} else {
						visible = eval.Visible(id, t.PublicName)
					}
					if visible {
						item.Tools = append(item.Tools, tool{t.PublicName, t.Description, t.InputSchema})
					}
				}
				if builder || len(item.Tools) > 0 {
					if a.Gateway != nil {
						item.Skills = a.Gateway.ConnectorSkills(c.ID)
					}
					rows = append(rows, item)
					for i := range groups {
						groupItem := row{ID: c.ID, Label: c.Label, Provider: c.Provider, Tools: []tool{}, Skills: item.Skills}
						groupIdentity := id
						groupIdentity.ViaGroup = groups[i].ID
						for _, t := range item.Tools {
							if eval.Visible(groupIdentity, t.Name) {
								groupItem.Tools = append(groupItem.Tools, t)
							}
						}
						if len(groupItem.Tools) > 0 {
							groups[i].Servers = append(groups[i].Servers, groupItem)
						}
					}
				}
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{"servers": rows, "groups": groups, "secrets": a.runtimeSecrets(r, actor, builder)})
		}
	}
	mux.HandleFunc("/api/admin/runtime/servers", inventory(false))
	mux.HandleFunc("/api/admin/runtime/builder/servers", inventory(true))
}

// crewVaultHidden leaves a server Crew's vault out of a runtime list unless the request names it in X-Vault-Crew-Vault
// (decisions log, 22 Nov): the Crew's own runtime names its vault; personal projects, "use all apps" and pickers never
// do, so the keys copied in from the owner never spread past the Crew. The Vault builder still only sees vaults it owns.
func (a *Admin) crewVaultHidden(r *http.Request, builder bool) func(string) bool {
	allowed := r.Header.Get("X-Vault-Crew-Vault")
	return func(vaultID string) bool {
		return !builder && vaultID != "" && vaultID != allowed && a.Store.IsCrewVault(vaultID)
	}
}

// runtimeSecrets are the secrets a runtime list gives actor: everything account-wide they may use outside other Crews'
// vaults, plus the secrets of the Crew vault the request names, when actor is one of its owners.
func (a *Admin) runtimeSecrets(r *http.Request, actor string, builder bool) []store.SecretResource {
	rows := visibleSecrets(a.Store.ListSecrets(a.WorkspaceID, actor, "", builder), a.crewVaultHidden(r, builder))
	if builder {
		owned := make([]store.SecretResource, 0, len(rows))
		for _, row := range rows {
			if row.VaultID != "" && !a.Store.VaultOwnedBy(actor, row.VaultID) {
				continue
			}
			owned = append(owned, row)
		}
		return owned
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
	}
	for _, row := range a.Store.CrewVaultSecrets(a.WorkspaceID, actor, r.Header.Get("X-Vault-Crew-Vault")) {
		if !seen[row.Name] {
			rows = append(rows, row)
		}
	}
	return rows
}

func visibleSecrets(rows []store.SecretResource, hidden func(string) bool) []store.SecretResource {
	out := make([]store.SecretResource, 0, len(rows))
	for _, row := range rows {
		if !hidden(row.VaultID) {
			out = append(out, row)
		}
	}
	return out
}
