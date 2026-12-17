package server

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
)

// companyTeamDefaultsSummaryLink describes a deep-link target inside Organization
// pre-filtered to a specific Company Team (#8766).
type companyTeamDefaultsSummaryLink struct {
	Tab     string `json:"tab"`
	Section string `json:"section,omitempty"`
	TeamID  string `json:"team_id"`
}

// companyTeamDefaultsSummary is a read-only count summary for Organization › Teams › Team defaults.
// It reads straight from Organization Skills, Organization Vault (Keys & MCPs), and Team Onboarding
// without creating a duplicate Team defaults store (#8766).
type companyTeamDefaultsSummary struct {
	TeamID               string                                    `json:"team_id"`
	SkillsCount          int                                       `json:"skills_count"`
	PluginsCount         int                                       `json:"plugins_count"`
	VaultKeysCount       int                                       `json:"vault_keys_count"`
	MCPsCount            int                                       `json:"mcps_count"`
	BrainFoldersCount    int                                       `json:"brain_folders_count"`
	OnboardingItemsCount int                                       `json:"onboarding_items_count"`
	Links                map[string]companyTeamDefaultsSummaryLink `json:"links"`
}

func (api *StreamingAPI) buildCompanyTeamDefaultsSummary(teamID, person string) companyTeamDefaultsSummary {
	out := companyTeamDefaultsSummary{
		TeamID: teamID,
		Links: map[string]companyTeamDefaultsSummaryLink{
			"skills":     {Tab: "skills", TeamID: teamID},
			"vault_keys": {Tab: "vault", Section: "keys", TeamID: teamID},
			"vault_mcps": {Tab: "vault", Section: "mcps", TeamID: teamID},
		},
	}

	// 1. Organization Skills & Plugins accessible to this Team (Org-wide + Team-scoped).
	if store, err := companySkillsStore(); err == nil {
		if items, err := store.ListFor(companyskills.Actor{UserID: person, TeamIDs: []string{teamID}}, ""); err == nil {
			for _, sk := range items {
				if sk.Access != companyskills.AccessCompany && !slices.Contains(sk.AllowedTeams, teamID) {
					continue
				}
				if sk.IsPlugin() {
					out.PluginsCount++
				} else {
					out.SkillsCount++
				}
			}
		}
	}

	// 2. Organization Vault Keys accessible to this Team (Org-wide + Team-scoped).
	if companyKeysOn() {
		for _, s := range getGlobalSecrets() {
			if !isCompanyKeyName(s.Name) || strings.TrimSpace(s.Value) == "" {
				continue
			}
			p := companyKeyPolicyFor(s.Name)
			if p.Access != companyKeyAccessScoped || slices.Contains(p.AllowedTeams, teamID) {
				out.VaultKeysCount++
			}
		}
	}

	// 3. Organization Vault MCPs accessible to this Team (Org-wide + Team-scoped).
	if mcpState := readCompanyMCPAccessState(); len(mcpState.Connectors) > 0 {
		for _, p := range mcpState.Connectors {
			if p.Access != companyMCPAccessScoped || slices.Contains(p.AllowedTeams, teamID) {
				out.MCPsCount++
			}
		}
	}

	// 4. Organization Brain folders granted to this Team (Org-wide + Team-scoped).
	if productEnabled("knowledgebase") {
		out.Links["brain"] = companyTeamDefaultsSummaryLink{Tab: "brain", TeamID: teamID}
		if kbSvc, err := knowledgebaseService(); err == nil {
			out.BrainFoldersCount = kbSvc.TeamFolderCount(teamID)
		}
	}

	// 5. Explicit Team Onboarding items across projects linked to this Company Team.
	if projMap := companyTeamsProjects(person); len(projMap[teamID]) > 0 {
		for _, proj := range projMap[teamID] {
			if bundle, err := readTeamOnboardingBundle(proj.ID); err == nil {
				out.OnboardingItemsCount += len(bundle.Items)
			}
		}
	}

	logOnChangeEvery("team_defaults_summary|"+teamID, 0, "[TEAM_ONBOARDING] event=team_defaults_summary team=%s skills=%d plugins=%d keys=%d mcps=%d brain=%d onboarding=%d", teamID, out.SkillsCount, out.PluginsCount, out.VaultKeysCount, out.MCPsCount, out.BrainFoldersCount, out.OnboardingItemsCount)
	return out
}

func (api *StreamingAPI) handleCompanyTeamDefaultsSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to AgentWorks.")
		return
	}
	teamID := strings.TrimSpace(mux.Vars(r)["team"])
	if teamID == "" {
		externalError(w, http.StatusBadRequest, "invalid_team", "Specify a Team ID.")
		return
	}
	teams, err := readCompanyTeams()
	if err != nil {
		externalError(w, http.StatusInternalServerError, "team_read_failed", "Could not read Teams.")
		return
	}
	found := false
	for _, t := range teams {
		if t.ID == teamID {
			found = true
			if !claimsIsAdmin(claims) && !slices.Contains(t.Members, claims.UserID) {
				externalError(w, http.StatusForbidden, "forbidden", "Join this Team to see its defaults.")
				return
			}
			break
		}
	}
	if !found {
		externalError(w, http.StatusNotFound, "team_not_found", "Team not found.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, api.buildCompanyTeamDefaultsSummary(teamID, claims.UserID))
}
