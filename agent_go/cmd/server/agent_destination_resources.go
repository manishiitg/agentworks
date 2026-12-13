package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// Only the destination project's own automatic grants. No personal fallback,
// account IDs, OAuth data, skill bodies or key values travel with this check.
type destinationResources struct {
	AcceptsMachineChat bool     `json:"accepts_machine_chat,omitempty"`
	VaultKnown         bool     `json:"vault_known"`
	Providers          []string `json:"providers,omitempty"`
	Keys               []string `json:"keys,omitempty"`
	SkillsKnown        bool     `json:"skills_known"`
	CompanySkills      []string `json:"company_skills,omitempty"`
}

func (api *StreamingAPI) destinationProjectResources(ctx context.Context, project, person string) *destinationResources {
	root := crewProjectRootByID(project)
	if root == "" || crewIsProjectUser(root, person) {
		logOnChange("dest_resources|"+project+"|"+person, "[AGENT_DESTINATION] event=resources project=%s user=%s reason=not_vault_editor", project, person)
		return nil
	}
	out := &destinationResources{}
	if vaultConfigured() && personVaultActive(person) {
		if vault, err := api.readCrewVault(ctx, project); err == nil {
			out.VaultKnown = true
			for _, app := range vault.Apps {
				if app.Status == "active" && app.SignInError == "" && !app.SignIn {
					out.Providers = append(out.Providers, strings.ToLower(strings.TrimSpace(app.Provider)))
				}
			}
			for _, key := range vault.SecretNames {
				out.Keys = append(out.Keys, vaultSecretShortName(key))
			}
		}
	}
	out.readInstalledSkills(root)
	logOnChange("dest_resources|"+project+"|"+person, "[AGENT_DESTINATION] event=resources project=%s user=%s vault_known=%t skills_known=%t reason=project_only", project, person, out.VaultKnown, out.SkillsKnown)
	return out
}

func (out *destinationResources) readInstalledSkills(root string) {
	if inv, err := skills.DiscoverSkillsIn(getWorkspaceAPIURL(), root); err == nil && inv != nil {
		out.SkillsKnown = true
		for slug := range extractInstalledCompanySkillVersions(inv) {
			out.CompanySkills = append(out.CompanySkills, slug)
		}
		slices.Sort(out.CompanySkills)
	}
}

// A provider match does not prove the same account or scopes. Report only
// gaps against selections known to the source, never the target inventory.
type destinationGaps struct {
	Personal       *personalDestinationOptions `json:"personal_vault,omitempty"`
	VaultCompared  bool                        `json:"selected_vault_compared"`
	SkillsCompared bool                        `json:"company_skills_compared"`
	Providers      []string                    `json:"providers_without_project_connection,omitempty"`
	Keys           []string                    `json:"keys_not_in_project_vault,omitempty"`
	Skills         []string                    `json:"company_skills_not_installed,omitempty"`
	Unidentified   int                         `json:"unmatched_app_types,omitempty"`
}

func compareDestinationResources(src projectVaultInventory, selected []string, target *destinationResources) destinationGaps {
	source, unknown := selectedVaultNames(src, false)
	gaps := compareDestinationNames(source, selected, target)
	if gaps.VaultCompared {
		gaps.Unidentified = unknown
	}
	return gaps
}

func compareDestinationNames(source *destinationResources, selected []string, target *destinationResources) destinationGaps {
	var gaps destinationGaps
	if target == nil {
		return gaps
	}
	gaps.SkillsCompared = target.SkillsKnown
	if target.SkillsKnown {
		for _, name := range selected {
			if slug, ok := companySkillSlug(name); ok && slug != "" && !slices.Contains(target.CompanySkills, slug) && !slices.Contains(gaps.Skills, slug) {
				gaps.Skills = append(gaps.Skills, slug)
			}
		}
	}
	if source == nil || !source.VaultKnown || !target.VaultKnown {
		return gaps
	}
	gaps.VaultCompared = true
	gaps.Keys = missingDestinationNames(source.Keys, target.Keys)
	gaps.Providers = missingDestinationNames(source.Providers, target.Providers)
	return gaps
}

func missingDestinationNames(source, target []string) []string {
	var missing []string
	for _, name := range source {
		if name != "" && !slices.Contains(target, name) && !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// Both new agents and continuations address the project itself, never a
// different Team ID. Check the token's project scope on reads and writes.
func destinationAccess(claims *UserClaims, project string, write bool) bool {
	return validDirectRemoteProjectID(project) && crewTeamClaims(claims, project, write) && slices.Contains(crewVaultOwners(project), claims.UserID)
}

func (api *StreamingAPI) handleDestinationResources(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	write := r.Method == http.MethodPost
	var root string
	if IsLocalMode() {
		// A personal SSH machine is a local installation. A linked agent or
		// a file-only token is not authority to inspect this person's setup.
		if !validDirectRemoteProjectID(project) || !crewTeamClaims(claims, project, write) {
			externalError(w, 403, "project_scope", "Choose one of your own machine projects.")
			return
		}
		_, roots, ok := api.localProjectAccessFor(w, r, project, write, true)
		if !ok {
			return
		}
		root = roots.Virtual
		if !write {
			snapshot := api.localDestinationResources(r.Context(), claims.UserID, root)
			snapshot.AcceptsMachineChat = roots.ID == project && roots.Owner == claims.UserID && machineContinuationAllowed(claims, project)
			externalJSON(w, snapshot)
			return
		}
	} else {
		if !destinationAccess(claims, project, write) {
			logOnChange("dest_denied|"+project, "[AGENT_DESTINATION] event=refused project=%s write=%t reason=project_scope", project, write)
			externalError(w, 403, "project_scope", "Choose a project you own and can access.")
			return
		}
		root = crewProjectRootByID(project)
	}
	if write {
		ref, ok := resolveCrewPath(r.Context(), claims.UserID, root)
		if !ok || crewAccessFor(claims, ref) != crewAccessOwner {
			externalError(w, 403, "project_scope", "Only project owners can install skills.")
			return
		}
		query := url.Values{"workspace_path": {root}}
		r.URL.RawQuery = query.Encode()
		// Never force a reset or forward caller options to the installer.
		r.Body = http.NoBody
		workspaceSkillRoute(true, api.handleInstallCompanySkill)(w, r)
		return
	}
	resources := api.destinationProjectResources(r.Context(), project, claims.UserID)
	if resources == nil {
		externalError(w, 403, "project_scope", "Can't check this project's connections.")
		return
	}
	externalJSON(w, resources)
}

func (api *StreamingAPI) destinationResourceCheck(ctx context.Context, user string, plan *continueOnlinePlan) destinationGaps {
	if !validDirectRemoteProjectID(plan.ProjectID) {
		return destinationGaps{}
	}
	target := remoteDestinationResources(ctx, user, plan.conn, plan.ProjectID)
	if target == nil {
		return destinationGaps{}
	}
	src, err := api.projectVaultInventory(ctx, user, plan.macRoot)
	if err != nil {
		src.Incomplete = true
	}
	gaps := compareDestinationResources(src, plan.requirements.selected, target)
	if gaps.VaultCompared && plan.conn.Kind != desktopConnectionKindSSH {
		if home, ok := homeVaultServer(ctx, user); ok && home.ID != "" && home.ID == plan.conn.ID {
			gaps.Personal = personalSetupOptions(src, home.ID)
		}
	}
	return gaps
}

func (api *StreamingAPI) prepareOnlineAgent(ctx context.Context, user, project, chat string, conn desktopConnection, dest, slug string) (map[string]any, error) {
	if !validDirectRemoteProjectID(dest) {
		return nil, fmt.Errorf("choose a project from projects")
	}
	record, roots, err := destinationSource(ctx, user, project, chat)
	if err != nil {
		return nil, err
	}
	plan := &continueOnlinePlan{macRoot: roots.Virtual, conn: conn, requirements: requirementsFromChat(record), ProjectID: dest}
	gaps := api.destinationResourceCheck(ctx, user, plan)
	if slug != "" {
		if !slices.Contains(gaps.Skills, slug) {
			return nil, fmt.Errorf("choose one missing Company skill from this chat's project dependency check")
		}
		var result struct {
			Installed bool   `json:"installed"`
			Slug      string `json:"slug"`
		}
		err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/agent-destinations/"+url.PathEscape(dest)+"/skills/"+url.PathEscape(slug), nil, &result)
		if err != nil || !result.Installed || result.Slug != slug {
			return nil, fmt.Errorf("could not confirm the Company skill installation; check the destination project's skills")
		}
		gaps = api.destinationResourceCheck(ctx, user, plan)
		if !gaps.SkillsCompared || slices.Contains(gaps.Skills, slug) {
			return nil, fmt.Errorf("the server accepted the install but the skill could not be verified in the project")
		}
	}
	report := agentDestinationReport{Source: plan.requirements, ProviderState: "unknown", AutomationState: "remain_at_source"}
	api.resolveDestinationAI(ctx, user, conn, &report)
	logOnChange("dest_prepare|"+user+"|"+project+"|"+dest, "[AGENT_DESTINATION] event=prepare user=%s project=%s destination=%s vault_known=%t skills_known=%t installed=%t reason=%s", user, project, dest, gaps.VaultCompared, gaps.SkillsCompared, slug != "", report.AccountReason)
	return map[string]any{"destination_check": report, "project_dependency_check": gaps, "skill_installed": slug != ""}, nil
}

// This is a suggestion for the person's own Vault tool. Project preparation
// itself has no authority to move credentials or add a project grant.
type personalDestinationOptions struct {
	Destination string `json:"expected_home_id"`
	Apps        int    `json:"movable_selected_apps"`
	Keys        int    `json:"movable_selected_keys"`
	Next        string `json:"next"`
}

func personalSetupOptions(src projectVaultInventory, home string) *personalDestinationOptions {
	if home == "" || src.Incomplete || src.ProjectVaultMode {
		return nil
	}
	options := personalDestinationOptions{Destination: home}
	for _, group := range src.Vaults {
		if group.Project {
			continue
		}
		for _, item := range group.Items {
			if !item.Selected || !item.CanMove || item.Location != "mac" || item.Everywhere {
				continue
			}
			switch item.Kind {
			case "mcp":
				options.Apps++
			case "shared_secret":
				options.Keys++
			}
		}
	}
	if options.Apps+options.Keys == 0 {
		return nil
	}
	options.Next = "Personal use only, never for a Team agent. Only if the person requests All my computers: use manage_my_vaults project for their selected movable item, then set_place with its kind, item_id, place=all and this expected_home_id. Check project inventory again. This moves the personal item, not project access."
	return &options
}
