package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type nativeSyncItem struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // plugin | skill | command
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Digest      string `json:"digest"`
	Provenance  string `json:"provenance,omitempty"` // org | team | org_team
	CommandSlug string `json:"command_slug"`
	Content     string `json:"content"`
}

type nativeSyncPendingScripted struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // plugin | skill
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Digest      string `json:"digest"`
	Provenance  string `json:"provenance,omitempty"`
	Source      string `json:"source,omitempty"`
	Reason      string `json:"reason"`
}

type nativeSyncManifest struct {
	SetupAllowed    bool                        `json:"setup_allowed"`
	Revision        string                      `json:"revision"`
	AutoItems       []nativeSyncItem            `json:"auto_items"`
	ScriptedPending []nativeSyncPendingScripted `json:"scripted_pending"`
	VaultMCPCount   int                         `json:"vault_mcp_count"`
	VaultKeyCount   int                         `json:"vault_key_count"`
}

var nativeSyncSlugInvalid = regexp.MustCompile(`[^a-z0-9-]+`)

func nativeSyncCommandSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.NewReplacer(":", "-", "_", "-", "/", "-", " ", "-").Replace(s)
	s = nativeSyncSlugInvalid.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-")
	}
	return s
}

func nativeSyncSHA256(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func nativeSyncJoinedProjects(person string) (builderProjects []string, projectUserCount int) {
	root, err := crewroot.StateRoot()
	if err != nil || root == "" {
		return nil, 0
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		return nil, 0
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		project := entry.Name()
		team, err := readCrewTeamRecord(project)
		if err != nil || !team.On || !team.member(person) {
			continue
		}
		if crewOnboardingProjectUser(project, person) {
			projectUserCount++
			continue
		}
		builderProjects = append(builderProjects, project)
	}
	sort.Strings(builderProjects)
	return builderProjects, projectUserCount
}

// buildNativeClaudeSyncManifest resolves the caller's deduplicated Org-wide,
// Company Team (personCompanyTeamIDs), and joined project Team safe sync items
// for standalone Claude Code (~/.claude user scope, #8785). Works even when the
// person has joined zero projects yet; never includes secret values or silently
// activates scripted/hook plugins.
func (api *StreamingAPI) buildNativeClaudeSyncManifest(ctx context.Context, person string) nativeSyncManifest {
	out := nativeSyncManifest{
		SetupAllowed:    true,
		AutoItems:       []nativeSyncItem{},
		ScriptedPending: []nativeSyncPendingScripted{},
	}
	person = strings.TrimSpace(person)
	if person == "" || IsLocalMode() {
		out.SetupAllowed = false
		return out
	}

	userCompanyTeams := personCompanyTeamIDs(person)
	builderProjects, projectUserCount := nativeSyncJoinedProjects(person)

	// If the caller is only a Project User (setup=false) with no builder projects
	// and no Organization Teams, gate managed local installs cleanly.
	if projectUserCount > 0 && len(builderProjects) == 0 && len(userCompanyTeams) == 0 {
		out.SetupAllowed = false
		logOnChangeEvery("native_sync_manifest|"+person, 0, "[NATIVE_SYNC] event=manifest_served person=%s company_teams=0 project_teams=0 auto_items=0 scripted_pending=0 setup_allowed=false", person)
		return out
	}

	teamLookupIDs := make([]string, 0, len(userCompanyTeams)+len(builderProjects))
	seenLookup := map[string]bool{}
	for tid := range userCompanyTeams {
		if tid != "" && !seenLookup[tid] {
			seenLookup[tid] = true
			teamLookupIDs = append(teamLookupIDs, tid)
		}
	}
	for _, pid := range builderProjects {
		if pid != "" && !seenLookup[pid] {
			seenLookup[pid] = true
			teamLookupIDs = append(teamLookupIDs, pid)
		}
	}

	autoByID := map[string]nativeSyncItem{}
	scriptedByID := map[string]nativeSyncPendingScripted{}
	mergeProv := func(a, b string) string {
		if a == "" {
			return b
		}
		if b == "" || a == b {
			return a
		}
		return "org_team"
	}

	// 1. Org-wide, Company Team, personal, and project-Team skills & text-only plugins.
	if store, err := companySkillsStore(); err == nil {
		actor := companyskills.Actor{UserID: person, TeamIDs: teamLookupIDs}
		if shared, err := store.ListFor(actor, ""); err == nil {
			for _, sk := range shared {
				if sk.Slug == "" || sk.Version == "" {
					continue
				}
				inTeam := false
				for _, tid := range sk.AllowedTeams {
					if seenLookup[tid] {
						inTeam = true
						break
					}
				}
				inOrg := sk.Access == companyskills.AccessCompany || slices.Contains(sk.AllowedUsers, person)
				if !inTeam && !inOrg {
					continue
				}
				prov := "org"
				if inTeam && inOrg {
					prov = "org_team"
				} else if inTeam {
					prov = "team"
				}
				kind := "skill"
				source := "company:" + sk.Slug
				baseID := "skill:" + sk.Slug
				if sk.IsPlugin() {
					kind = "plugin"
					source = "company-plugin:" + sk.Slug
					baseID = "plugin:" + sk.Slug
				}
				if sk.HasScripts {
					scriptedByID[baseID] = nativeSyncPendingScripted{
						ID:          baseID,
						Kind:        kind,
						Name:        firstNonEmptyTrimmed(sk.Name, sk.Slug),
						Description: strings.TrimSpace(sk.Description),
						Version:     sk.Version,
						Digest:      nativeSyncSHA256(source + "@" + sk.Version),
						Provenance:  prov,
						Source:      source,
						Reason:      "scripted_requires_review",
					}
					continue
				}
				release, rErr := loadSharedRelease(ctx, store, actor, sk)
				if rErr != nil {
					continue
				}
				for _, g := range release.guides {
					if g.Hidden {
						continue
					}
					rawMD := release.files[g.ID][skills.SkillFileName]
					if len(rawMD) == 0 {
						continue
					}
					slug := nativeSyncCommandSlug(g.ID)
					if slug == "" {
						continue
					}
					itemID := kind + ":" + g.ID
					content := fmt.Sprintf("<!-- agentworks-managed: %s@%s (%s) -->\n%s\n", g.ID, sk.Version, prov, strings.TrimSpace(string(rawMD)))
					item := nativeSyncItem{
						ID:          itemID,
						Kind:        kind,
						Name:        firstNonEmptyTrimmed(sk.Name, g.ID),
						Description: strings.TrimSpace(g.Description),
						Version:     sk.Version,
						Digest:      nativeSyncSHA256(content),
						Provenance:  prov,
						CommandSlug: slug,
						Content:     content,
					}
					if prev, exists := autoByID[itemID]; exists {
						item.Provenance = mergeProv(prev.Provenance, prov)
					}
					autoByID[itemID] = item
				}
			}
		}
	}

	// 2. Team slash commands from every joined builder project's Team Onboarding bundle.
	for _, project := range builderProjects {
		bundle, err := readTeamOnboardingBundle(project)
		if err != nil {
			continue
		}
		for _, it := range bundle.Items {
			if it.Kind != "command" || strings.TrimSpace(it.CommandName) == "" || strings.TrimSpace(it.CommandContent) == "" {
				continue
			}
			if it.Audience == "specific" && !slices.Contains(it.Assignees, person) {
				continue
			}
			slug := nativeSyncCommandSlug(it.CommandName)
			if slug == "" {
				continue
			}
			itemID := "command:" + slug
			content := fmt.Sprintf("<!-- agentworks-managed: %s (team:%s) -->\n%s\n", itemID, project, strings.TrimSpace(it.CommandContent))
			autoByID[itemID] = nativeSyncItem{
				ID:          itemID,
				Kind:        "command",
				Name:        firstNonEmptyTrimmed(it.Name, it.CommandName),
				Description: strings.TrimSpace(it.Description),
				Version:     firstNonEmptyTrimmed(it.Version, fmt.Sprintf("rev-%d", bundle.Revision)),
				Digest:      nativeSyncSHA256(content),
				Provenance:  "team",
				CommandSlug: slug,
				Content:     content,
			}
		}
	}

	// 3. Summary counts for auto-available Vault MCPs & keys (never values).
	if mcpState := readCompanyMCPAccessState(); len(mcpState.Connectors) > 0 {
		for _, p := range mcpState.Connectors {
			if p.Access != companyMCPAccessScoped || slices.Contains(p.AllowedUsers, person) {
				out.VaultMCPCount++
				continue
			}
			for _, tid := range p.AllowedTeams {
				if userCompanyTeams[tid] {
					out.VaultMCPCount++
					break
				}
			}
		}
	}
	if companyKeysOn() && companyKeyReader(person) {
		for _, s := range getGlobalSecrets() {
			if !isCompanyKeyName(s.Name) || strings.TrimSpace(s.Value) == "" {
				continue
			}
			if companyKeyPolicyAllowsPerson(companyKeyPolicyFor(s.Name), person, userCompanyTeams) {
				out.VaultKeyCount++
			}
		}
	}

	// Deterministic ordering & overall revision hash.
	autoIDs := make([]string, 0, len(autoByID))
	for id := range autoByID {
		autoIDs = append(autoIDs, id)
	}
	sort.Strings(autoIDs)
	for _, id := range autoIDs {
		out.AutoItems = append(out.AutoItems, autoByID[id])
	}
	scriptedIDs := make([]string, 0, len(scriptedByID))
	for id := range scriptedByID {
		scriptedIDs = append(scriptedIDs, id)
	}
	sort.Strings(scriptedIDs)
	for _, id := range scriptedIDs {
		out.ScriptedPending = append(out.ScriptedPending, scriptedByID[id])
	}

	revHash := sha256.New()
	for _, it := range out.AutoItems {
		fmt.Fprintf(revHash, "a:%s:%s\n", it.ID, it.Digest)
	}
	for _, sp := range out.ScriptedPending {
		fmt.Fprintf(revHash, "s:%s:%s\n", sp.ID, sp.Digest)
	}
	out.Revision = hex.EncodeToString(revHash.Sum(nil))[:20]

	logOnChangeEvery("native_sync_manifest|"+person, 0, "[NATIVE_SYNC] event=manifest_served person=%s company_teams=%d project_teams=%d auto_items=%d scripted_pending=%d setup_allowed=%t", person, len(userCompanyTeams), len(builderProjects), len(out.AutoItems), len(out.ScriptedPending), out.SetupAllowed)
	return out
}

func (api *StreamingAPI) externalCrewNativeSyncManifest(w http.ResponseWriter, r *http.Request, claims *UserClaims) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to AgentWorks.")
		return
	}
	manifest := api.buildNativeClaudeSyncManifest(r.Context(), claims.UserID)
	raw, err := json.Marshal(manifest)
	if err != nil {
		externalError(w, http.StatusInternalServerError, "encode_failed", "Could not build native sync manifest.")
		return
	}
	externalJSON(w, json.RawMessage(raw))
}
