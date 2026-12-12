package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type crewLinkedProjectItem struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	WorkspacePath       string   `json:"workspace_path"`
	Owner               string   `json:"owner"`
	Access              string   `json:"access"`
	Shared              bool     `json:"shared,omitempty"`
	Icon                string   `json:"icon,omitempty"`
	AgentMode           string   `json:"agent_mode,omitempty"`
	SelectedAgents      []string `json:"selected_agents,omitempty"`
	SelectedAgentNames  []string `json:"selected_agent_names,omitempty"`
	AgentCount          int      `json:"agent_count,omitempty"`
	CanLinkBack         bool     `json:"can_link_back,omitempty"`
	LinkedBack          bool     `json:"linked_back,omitempty"`
	ConnectionID        string   `json:"connection_id,omitempty"`
	DeviceID            string   `json:"device_id,omitempty"`
	MachineName         string   `json:"machine_name,omitempty"`
	MachineOffline      bool     `json:"machine_offline,omitempty"`
	CompanyServer       string   `json:"company_server,omitempty"`
	RemoteWorkspacePath string   `json:"remote_workspace_path,omitempty"`
	Folder              string   `json:"folder,omitempty"`
	TeamTabPrefix       string   `json:"team_tab_prefix,omitempty"` // an SSH machine project's chats in this Mac's Team (crew_machine_chats.go)
}

type savedLinkedProjectConfig struct {
	Root   string
	Agents []string // empty means all agents in the linked project
}

type crewLinkedProjectsResponse struct {
	ProjectID         string                  `json:"project_id"`
	ProjectName       string                  `json:"project_name,omitempty"`
	WorkspacePath     string                  `json:"workspace_path"`
	DeviceID          string                  `json:"device_id,omitempty"`
	MachineName       string                  `json:"machine_name,omitempty"`
	CanEdit           bool                    `json:"can_edit"`
	LinkedProjects    []crewLinkedProjectItem `json:"linked_projects"`
	AvailableProjects []crewLinkedProjectItem `json:"available_projects"`
	// SSHMachines: the SSH machines a new agent of this project may run on. Only with ?ssh_machines=1.
	SSHMachines []crewSSHMachine `json:"ssh_machines,omitempty"`
}

func normalizeLinkedAgentIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// readSavedLinkedProjectConfigs returns each canonical Crew workspace root saved
// in `linked_projects` along with any optional per-agent allowlist from
// `linked_project_agents` in workflow.json. Empty Agents means all agents.
func readSavedLinkedProjectConfigs(ctx context.Context, workspacePath string) ([]savedLinkedProjectConfig, error) {
	workspacePath = strings.TrimSpace(workspacePath)
	if workspacePath == "" {
		return nil, nil
	}
	raw, exists, err := readProjectRuntimeManifest(ctx, crewProfileID, workspacePath)
	if err != nil {
		return nil, err
	}
	if !exists || strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var doc struct {
		LinkedProjects      []string            `json:"linked_projects"`
		LinkedProjectAgents map[string][]string `json:"linked_project_agents"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, fmt.Errorf("decode linked_projects: %w", err)
	}
	if len(doc.LinkedProjects) == 0 {
		return nil, nil
	}
	agentsByRoot := map[string][]string{}
	for rawRoot, ids := range doc.LinkedProjectAgents {
		canonical := canonicalCrewWorkspaceRoot(rawRoot)
		if canonical == "" {
			continue
		}
		if clean := normalizeLinkedAgentIDs(ids); len(clean) > 0 {
			agentsByRoot[canonical] = clean
		}
	}
	selfCanonical := canonicalCrewWorkspaceRoot(workspacePath)
	seen := map[string]bool{}
	out := make([]savedLinkedProjectConfig, 0, len(doc.LinkedProjects))
	for _, entry := range doc.LinkedProjects {
		canonical := canonicalCrewWorkspaceRoot(entry)
		if canonical == "" || canonical == selfCanonical || seen[canonical] {
			continue
		}
		seen[canonical] = true
		out = append(out, savedLinkedProjectConfig{
			Root:   canonical,
			Agents: agentsByRoot[canonical],
		})
	}
	return out, nil
}

// readSavedLinkedProjects returns the canonical Crew workspace roots saved in
// this project's runtime manifest (`linked_projects` in workflow.json).
// Stale legacy fields (`workflow_context_paths`, `linked_remote_projects`) are
// intentionally ignored.
func readSavedLinkedProjects(ctx context.Context, workspacePath string) ([]string, error) {
	configs, err := readSavedLinkedProjectConfigs(ctx, workspacePath)
	if err != nil || len(configs) == 0 {
		return nil, err
	}
	out := make([]string, 0, len(configs))
	for _, cfg := range configs {
		out = append(out, cfg.Root)
	}
	return out, nil
}

// savedLinkedProjectAccessible re-checks live existence and caller access for a
// saved linked_projects target. A saved link grants agent-only reach only while
// the target still exists and the current viewer has access to it.
func savedLinkedProjectAccessible(ctx context.Context, sourceRoot, targetRoot string) (string, bool, string) {
	sourceCanonical := canonicalCrewWorkspaceRoot(sourceRoot)
	targetCanonical := canonicalCrewWorkspaceRoot(targetRoot)
	if targetCanonical == "" || !isCrewProjectPath(targetCanonical) {
		return "", false, "invalid_target"
	}
	if targetCanonical == sourceCanonical {
		return "", false, "self"
	}
	claims := GetUserFromContext(ctx)
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		if owner, ok := crewProjectOwnerID(sourceRoot); ok && owner != "" {
			claims = &UserClaims{UserID: owner}
		} else {
			return "", false, "no_viewer"
		}
	}
	ref, ok := resolveCrewPath(ctx, claims.UserID, targetCanonical)
	if !ok {
		return "", false, "invalid_target"
	}
	resolvedRoot := canonicalCrewWorkspaceRoot(ref.Root)
	if resolvedRoot == "" || resolvedRoot == sourceCanonical {
		return "", false, "self"
	}
	if !projectDiscoveryRootIsCurrent(ref.Root) {
		return "", false, "stale_target"
	}
	if crewAccessFor(claims, ref) == crewAccessNone {
		return "", false, "no_access"
	}
	if _, exists, err := readFileFromWorkspace(ctx, filepath.ToSlash(filepath.Join(ref.Root, "product.json"))); err != nil {
		return "", false, "read_error"
	} else if !exists {
		return "", false, "missing_target"
	}
	return resolvedRoot, true, ""
}

// resolveLinkableCrewTarget resolves a caller-supplied workspace_path against
// the caller's live accessible Crew projects, refusing self, non-projects, and
// targets outside the caller's access or bearer token scope.
func resolveLinkableCrewTarget(ctx context.Context, userID, sourceWorkspace, requestedPath string) (crewLinkedProjectItem, string, error) {
	requested := strings.TrimSpace(requestedPath)
	if requested == "" {
		return crewLinkedProjectItem{}, "", errors.New("workspace_path is required")
	}
	sourceCanonical := canonicalCrewWorkspaceRoot(sourceWorkspace)
	reqCanonical := canonicalCrewWorkspaceRoot(requested)
	if reqCanonical == "" || !isCrewProjectPath(reqCanonical) {
		return crewLinkedProjectItem{}, "", errors.New("only AgentWorks projects can be linked; pick a workspace_path from workspace action=references_list")
	}
	if reqCanonical == sourceCanonical {
		return crewLinkedProjectItem{}, "", errors.New("a project cannot be linked to itself")
	}
	ref, ok := resolveCrewPath(ctx, userID, requested)
	if !ok {
		return crewLinkedProjectItem{}, "", errors.New("project not found or not accessible")
	}
	targetCanonical := canonicalCrewWorkspaceRoot(ref.Root)
	if targetCanonical == sourceCanonical {
		return crewLinkedProjectItem{}, "", errors.New("a project cannot be linked to itself")
	}
	crews, err := listAccessibleCrewProjects(ctx, userID, "")
	if err != nil {
		return crewLinkedProjectItem{}, "", err
	}
	var matched map[string]interface{}
	for _, crew := range crews {
		rawPath, _ := crew["workspace_path"].(string)
		candRef, candOK := resolveCrewPath(ctx, userID, rawPath)
		if candOK && canonicalCrewWorkspaceRoot(candRef.Root) == targetCanonical {
			matched = crew
			break
		}
		if canonicalCrewWorkspaceRoot(rawPath) == targetCanonical || canonicalCrewWorkspaceRoot(rawPath) == reqCanonical {
			matched = crew
			break
		}
	}
	if matched == nil {
		return crewLinkedProjectItem{}, "", errors.New("project not found or not accessible")
	}
	item := linkedProjectItemFromAccessible(ctx, userID, matched)
	if claims := GetUserFromContext(ctx); claims != nil && claims.AccessToken != nil {
		if !claims.AccessToken.Allows("crews:read") || !claims.AccessToken.AllowsCrew(workspaceTokenProjectID(item.ID)) {
			return crewLinkedProjectItem{}, "", errors.New("this connection does not allow linking that project")
		}
	}
	return item, targetCanonical, nil
}

func linkedProjectItemFromAccessible(_ context.Context, _ string, row map[string]interface{}) crewLinkedProjectItem {
	id, _ := row["id"].(string)
	name, _ := row["name"].(string)
	workspacePath, _ := row["workspace_path"].(string)
	owner, _ := row["owner"].(string)
	access, _ := row["access"].(string)
	return crewLinkedProjectItem{
		ID:            id,
		Name:          name,
		WorkspacePath: workspacePath,
		Owner:         owner,
		Access:        access,
		Shared:        access != "owner",
	}
}

func saveLinkedProject(ctx context.Context, userID, sourceWorkspace, targetPath string) (crewLinkedProjectItem, bool, error) {
	return saveLinkedProjectWithAgents(ctx, userID, sourceWorkspace, targetPath, nil, false)
}

func canLinkBackToTarget(ctx context.Context, userID, targetRoot, targetID string) (bool, string) {
	if !crewProjectOwnedByCaller(userID, targetRoot) {
		return false, "not_owner"
	}
	if claims := GetUserFromContext(ctx); claims != nil && claims.AccessToken != nil {
		if !claims.AccessToken.Allows("crews:write") || (targetID != "" && !claims.AccessToken.AllowsCrew(workspaceTokenProjectID(targetID))) {
			return false, "token_scope"
		}
	}
	return true, ""
}

func projectLinksTo(ctx context.Context, workspacePath, targetCanonical string) bool {
	if strings.TrimSpace(workspacePath) == "" || strings.TrimSpace(targetCanonical) == "" {
		return false
	}
	saved, err := readSavedLinkedProjects(ctx, workspacePath)
	if err != nil {
		return false
	}
	for _, entry := range saved {
		if canonicalCrewWorkspaceRoot(entry) == targetCanonical {
			return true
		}
	}
	return false
}

func saveLinkedProjectWithOptions(ctx context.Context, userID, sourceWorkspace, targetPath string, agents []string, mergeAgents bool) (crewLinkedProjectItem, bool, bool, error) {
	if !crewProjectOwnedByCaller(userID, sourceWorkspace) {
		log.Printf("[CREW_LINK] event=refused action=link source=%s target=%s by=%s reason=not_owner", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetPath), sanitizeUserIDForPath(userID))
		return crewLinkedProjectItem{}, false, false, errors.New("only the project owner or a co-owner can change linked projects")
	}
	targetItem, targetCanonical, err := resolveLinkableCrewTarget(ctx, userID, sourceWorkspace, targetPath)
	if err != nil {
		log.Printf("[CREW_LINK] event=refused action=link source=%s target=%s by=%s reason=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetPath), sanitizeUserIDForPath(userID), err.Error())
		return crewLinkedProjectItem{}, false, false, err
	}
	item, already, err := saveLinkedProjectWithAgents(ctx, userID, sourceWorkspace, targetPath, agents, mergeAgents)
	if err != nil {
		return crewLinkedProjectItem{}, false, false, err
	}
	if ok, reason := canLinkBackToTarget(ctx, userID, targetCanonical, targetItem.ID); ok {
		// Always link both ways when the caller owns/co-owns the target; mergeAgents=true
		// preserves any existing specific-agent allowlist already configured on target -> source.
		_, reverseAlready, revErr := saveLinkedProjectWithAgents(ctx, userID, targetCanonical, sourceWorkspace, nil, true)
		if revErr != nil {
			return item, already, false, revErr
		}
		item.CanLinkBack = true
		item.LinkedBack = true
		log.Printf("[CREW_LINK] event=linked_back source=%s target=%s by=%s already=%v", targetCanonical, canonicalCrewWorkspaceRoot(sourceWorkspace), sanitizeUserIDForPath(userID), reverseAlready)
		return item, already, true, nil
	} else {
		item.CanLinkBack = false
		item.LinkedBack = projectLinksTo(ctx, targetCanonical, canonicalCrewWorkspaceRoot(sourceWorkspace))
		log.Printf("[CREW_LINK] event=link_back_skipped source=%s target=%s by=%s reason=%s", targetCanonical, canonicalCrewWorkspaceRoot(sourceWorkspace), sanitizeUserIDForPath(userID), reason)
		return item, already, item.LinkedBack, nil
	}
}

func saveLinkedProjectWithAgents(ctx context.Context, userID, sourceWorkspace, targetPath string, agents []string, mergeAgents bool) (crewLinkedProjectItem, bool, error) {
	if !crewProjectOwnedByCaller(userID, sourceWorkspace) {
		log.Printf("[CREW_LINK] event=refused action=link source=%s target=%s by=%s reason=not_owner", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetPath), sanitizeUserIDForPath(userID))
		return crewLinkedProjectItem{}, false, errors.New("only the project owner or a co-owner can change linked projects")
	}
	item, targetCanonical, err := resolveLinkableCrewTarget(ctx, userID, sourceWorkspace, targetPath)
	if err != nil {
		log.Printf("[CREW_LINK] event=refused action=link source=%s target=%s by=%s reason=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetPath), sanitizeUserIDForPath(userID), err.Error())
		return crewLinkedProjectItem{}, false, err
	}
	cleanAgents := normalizeLinkedAgentIDs(agents)
	alreadyLinked := false
	finalAgents := cleanAgents
	err = mutateProjectRuntimeManifest(ctx, crewProfileID, sourceWorkspace, func(manifest, _ map[string]any) (bool, error) {
		existing := linkedProjectsFromManifestMap(manifest)
		for _, entry := range existing {
			if canonicalCrewWorkspaceRoot(entry) == targetCanonical {
				alreadyLinked = true
				break
			}
		}
		agentsMap := linkedProjectAgentsFromManifestMap(manifest)
		prevAgents := agentsMap[targetCanonical]
		nextAgents := cleanAgents
		if mergeAgents && alreadyLinked {
			if len(prevAgents) == 0 {
				// Already linked to all agents; keep all-agents reach.
				nextAgents = nil
			} else {
				nextAgents = normalizeLinkedAgentIDs(append(append([]string{}, prevAgents...), cleanAgents...))
			}
		}
		finalAgents = nextAgents
		changed := false
		if !alreadyLinked {
			manifest["linked_projects"] = append(existing, targetCanonical)
			changed = true
		}
		if !sameStringSet(prevAgents, nextAgents) {
			changed = true
			if len(nextAgents) == 0 {
				delete(agentsMap, targetCanonical)
			} else {
				agentsMap[targetCanonical] = nextAgents
			}
			if len(agentsMap) == 0 {
				delete(manifest, "linked_project_agents")
			} else {
				manifest["linked_project_agents"] = agentsMap
			}
		}
		return changed, nil
	})
	if err != nil {
		return crewLinkedProjectItem{}, false, err
	}
	mode := "all"
	if len(finalAgents) > 0 {
		mode = "specific"
		item.SelectedAgents = finalAgents
	}
	item.AgentMode = mode
	log.Printf("[CREW_LINK] event=linked source=%s target=%s target_id=%s by=%s already=%v mode=%s agents=%d", canonicalCrewWorkspaceRoot(sourceWorkspace), targetCanonical, item.ID, sanitizeUserIDForPath(userID), alreadyLinked, mode, len(finalAgents))
	return item, alreadyLinked, nil
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, s := range a {
		set[strings.ToLower(strings.TrimSpace(s))] = true
	}
	for _, s := range b {
		if !set[strings.ToLower(strings.TrimSpace(s))] {
			return false
		}
	}
	return true
}

func removeSavedLinkedProjectFromManifest(ctx context.Context, sourceWorkspace, targetCanonical, requested string) (bool, error) {
	removed := false
	err := mutateProjectRuntimeManifest(ctx, crewProfileID, sourceWorkspace, func(manifest, _ map[string]any) (bool, error) {
		existing := linkedProjectsFromManifestMap(manifest)
		kept := make([]string, 0, len(existing))
		for _, entry := range existing {
			clean := canonicalCrewWorkspaceRoot(entry)
			if clean == targetCanonical || (requested != "" && strings.Trim(strings.TrimSpace(entry), "/") == strings.Trim(requested, "/")) {
				removed = true
				continue
			}
			kept = append(kept, entry)
		}
		agentsMap := linkedProjectAgentsFromManifestMap(manifest)
		agentsRemoved := false
		for root := range agentsMap {
			if canonicalCrewWorkspaceRoot(root) == targetCanonical || (requested != "" && strings.Trim(strings.TrimSpace(root), "/") == strings.Trim(requested, "/")) {
				delete(agentsMap, root)
				agentsRemoved = true
			}
		}
		if !removed && !agentsRemoved {
			return false, nil
		}
		if len(kept) == 0 {
			delete(manifest, "linked_projects")
		} else {
			manifest["linked_projects"] = kept
		}
		if len(agentsMap) == 0 {
			delete(manifest, "linked_project_agents")
		} else {
			manifest["linked_project_agents"] = agentsMap
		}
		return true, nil
	})
	return removed, err
}

func removeLinkedProject(ctx context.Context, userID, sourceWorkspace, targetPath string) (bool, error) {
	if !crewProjectOwnedByCaller(userID, sourceWorkspace) {
		log.Printf("[CREW_LINK] event=refused action=unlink source=%s target=%s by=%s reason=not_owner", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetPath), sanitizeUserIDForPath(userID))
		return false, errors.New("only the project owner or a co-owner can change linked projects")
	}
	requested := strings.TrimSpace(targetPath)
	if requested == "" {
		return false, errors.New("workspace_path is required")
	}
	sourceCanonical := canonicalCrewWorkspaceRoot(sourceWorkspace)
	targetCanonical := canonicalCrewWorkspaceRoot(requested)
	var targetID string
	resolvedTarget := false
	if ref, ok := resolveCrewPath(ctx, userID, requested); ok {
		resolvedTarget = true
		if raw, exists, readErr := readFileFromWorkspace(ctx, filepath.ToSlash(filepath.Join(ref.Root, "product.json"))); readErr == nil && exists {
			var doc struct {
				ID string `json:"id"`
			}
			if json.Unmarshal([]byte(raw), &doc) == nil {
				targetID = strings.TrimSpace(doc.ID)
			}
		}
		if resolved := canonicalCrewWorkspaceRoot(ref.Root); resolved != "" {
			targetCanonical = resolved
		}
	}
	removed, err := removeSavedLinkedProjectFromManifest(ctx, sourceWorkspace, targetCanonical, requested)
	if err != nil {
		return false, err
	}
	log.Printf("[CREW_LINK] event=unlinked source=%s target=%s by=%s removed=%v", sourceCanonical, targetCanonical, sanitizeUserIDForPath(userID), removed)
	if resolvedTarget && targetCanonical != "" && targetCanonical != sourceCanonical {
		if ok, reason := canLinkBackToTarget(ctx, userID, targetCanonical, targetID); ok {
			revRemoved, revErr := removeSavedLinkedProjectFromManifest(ctx, targetCanonical, sourceCanonical, sourceWorkspace)
			if revErr != nil {
				log.Printf("[CREW_LINK] event=unlink_back_failed source=%s target=%s by=%s err=%q", targetCanonical, sourceCanonical, sanitizeUserIDForPath(userID), revErr.Error())
			} else {
				log.Printf("[CREW_LINK] event=unlinked_back source=%s target=%s by=%s removed=%v", targetCanonical, sourceCanonical, sanitizeUserIDForPath(userID), revRemoved)
			}
		} else {
			log.Printf("[CREW_LINK] event=unlink_back_skipped source=%s target=%s by=%s reason=%s", targetCanonical, sourceCanonical, sanitizeUserIDForPath(userID), reason)
		}
	}
	return removed, nil
}

func linkedProjectsFromManifestMap(manifest map[string]any) []string {
	raw, ok := manifest["linked_projects"]
	if !ok || raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, s := range typed {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	}
	return nil
}

func linkedProjectAgentsFromManifestMap(manifest map[string]any) map[string][]string {
	out := map[string][]string{}
	raw, ok := manifest["linked_project_agents"]
	if !ok || raw == nil {
		return out
	}
	switch typed := raw.(type) {
	case map[string][]string:
		for k, v := range typed {
			canonical := canonicalCrewWorkspaceRoot(k)
			if canonical == "" {
				continue
			}
			if clean := normalizeLinkedAgentIDs(v); len(clean) > 0 {
				out[canonical] = clean
			}
		}
	case map[string]any:
		for k, v := range typed {
			canonical := canonicalCrewWorkspaceRoot(k)
			if canonical == "" {
				continue
			}
			var list []string
			switch arr := v.(type) {
			case []string:
				list = arr
			case []any:
				for _, item := range arr {
					if s, ok := item.(string); ok {
						list = append(list, s)
					}
				}
			}
			if clean := normalizeLinkedAgentIDs(list); len(clean) > 0 {
				out[canonical] = clean
			}
		}
	}
	return out
}

// crewProjectMatchIDs returns projectID plus any paired Team/server copy ID and joined Team IDs so Mac project
// drill-down and turn-ref admission match Team agents whose team_project_id is the server Team ID (#5544).
func crewProjectMatchIDs(projectID string) []string {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	ids := []string{projectID}
	if pair, err := crewroot.ReadSync(projectID); err == nil && pair != nil && pair.PeerProjectID != "" && !slices.Contains(ids, pair.PeerProjectID) {
		ids = append(ids, pair.PeerProjectID)
	}
	for _, t := range crewTeamsJoinedBy(projectID) {
		if t.ProjectID != "" && !slices.Contains(ids, t.ProjectID) {
			ids = append(ids, t.ProjectID)
		}
	}
	return ids
}

func directoryRowMatchesProject(row map[string]interface{}, projectID string) bool {
	ids := crewProjectMatchIDs(projectID)
	if len(ids) == 0 {
		return false
	}
	kind := stringField(row["kind"])
	if kind == "crew" || kind == "goal" || kind == "crew_agent" {
		return false
	}
	if row["hidden"] == true {
		return false
	}
	if firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"])) == "" {
		return false
	}
	return slices.Contains(ids, stringField(row["crew_id"])) || slices.Contains(ids, stringField(row["team_project_id"]))
}

func directoryRowMatchesAnyAgentID(row map[string]interface{}, allow map[string]bool) bool {
	if len(allow) == 0 {
		return false
	}
	candidates := append([]string{
		stringField(row["chat_id"]),
		stringField(row["agent_id"]),
		stringField(row["target"]),
		stringField(row["id"]),
		stringField(row["agent_name"]),
	}, agentDirectoryAddresses(row)...)
	for _, c := range candidates {
		if clean := strings.ToLower(strings.TrimSpace(c)); clean != "" && allow[clean] {
			return true
		}
	}
	return false
}

func (api *StreamingAPI) resolveLinkedAgentSelectors(ctx context.Context, claims *UserClaims, targetRoot, targetID string, requested []string) []string {
	clean := normalizeLinkedAgentIDs(requested)
	if len(clean) == 0 || claims == nil || strings.TrimSpace(targetRoot) == "" || strings.TrimSpace(targetID) == "" {
		return clean
	}
	dir, err := listAgentDirectory(withDirectoryThisCrew(ctx, targetRoot), claims, api)
	if err != nil {
		return clean
	}
	rows, _ := dir["agents"].([]map[string]interface{})
	out := make([]string, 0, len(clean))
	for _, sel := range clean {
		selKey := strings.ToLower(sel)
		resolved := sel
		for _, row := range rows {
			if !directoryRowMatchesProject(row, targetID) {
				continue
			}
			candidates := append([]string{
				stringField(row["chat_id"]),
				stringField(row["agent_id"]),
				stringField(row["target"]),
				stringField(row["id"]),
				stringField(row["name"]),
				stringField(row["label"]),
				stringField(row["agent_name"]),
			}, agentDirectoryAddresses(row)...)
			matched := false
			for _, c := range candidates {
				if strings.ToLower(strings.TrimSpace(c)) == selKey {
					matched = true
					break
				}
			}
			if matched {
				resolved = firstNonEmptyTrimmed(stringField(row["chat_id"]), stringField(row["target"]), stringField(row["id"]), sel)
				break
			}
		}
		out = append(out, resolved)
	}
	return normalizeLinkedAgentIDs(out)
}

func linkedProjectAgentSummary(ctx context.Context, api *StreamingAPI, claims *UserClaims, targetRoot, targetID string, selected []string) (int, []string) {
	if claims == nil || strings.TrimSpace(targetRoot) == "" || strings.TrimSpace(targetID) == "" {
		return 0, nil
	}
	dir, err := listAgentDirectory(withDirectoryThisCrew(ctx, targetRoot), claims, api)
	if err != nil {
		return 0, nil
	}
	rows, _ := dir["agents"].([]map[string]interface{})
	allow := make(map[string]bool, len(selected))
	for _, id := range selected {
		if clean := strings.ToLower(strings.TrimSpace(id)); clean != "" {
			allow[clean] = true
		}
	}
	count := 0
	var names []string
	seenTarget := map[string]bool{}
	for _, row := range rows {
		if !directoryRowMatchesProject(row, targetID) {
			continue
		}
		targetKey := strings.ToLower(firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"])))
		if seenTarget[targetKey] {
			continue
		}
		seenTarget[targetKey] = true
		count++
		if len(allow) > 0 && directoryRowMatchesAnyAgentID(row, allow) {
			label := firstNonEmptyTrimmed(stringField(row["name"]), stringField(row["label"]), stringField(row["agent_name"]), "Agent")
			names = append(names, label)
		}
	}
	return count, names
}

func buildLinkedProjectsResponse(ctx context.Context, api *StreamingAPI, userID, projectID, sourceWorkspace string, canEdit bool) (crewLinkedProjectsResponse, error) {
	resp, _, err := buildLinkedProjectsResponseWithStats(ctx, api, userID, projectID, sourceWorkspace, canEdit)
	return resp, err
}

func buildLinkedProjectsResponseWithStats(ctx context.Context, api *StreamingAPI, userID, projectID, sourceWorkspace string, canEdit bool) (crewLinkedProjectsResponse, int, error) {
	sourceCanonical := canonicalCrewWorkspaceRoot(sourceWorkspace)
	savedConfigs, err := readSavedLinkedProjectConfigs(ctx, sourceWorkspace)
	if err != nil {
		return crewLinkedProjectsResponse{}, 0, err
	}
	savedByRoot := make(map[string]savedLinkedProjectConfig, len(savedConfigs))
	for _, cfg := range savedConfigs {
		savedByRoot[cfg.Root] = cfg
	}
	crews, err := listAccessibleCrewProjects(ctx, userID, "")
	if err != nil {
		return crewLinkedProjectsResponse{}, 0, err
	}
	claims := GetUserFromContext(ctx)
	if claims == nil && userID != "" {
		claims = &UserClaims{UserID: userID}
	}
	linked := make([]crewLinkedProjectItem, 0, len(savedConfigs))
	available := make([]crewLinkedProjectItem, 0, len(crews))
	for _, crew := range crews {
		rawPath, _ := crew["workspace_path"].(string)
		candCanonical := canonicalCrewWorkspaceRoot(rawPath)
		resolvedRoot := candCanonical
		if ref, ok := resolveCrewPath(ctx, userID, rawPath); ok {
			if resolved := canonicalCrewWorkspaceRoot(ref.Root); resolved != "" {
				candCanonical = resolved
				resolvedRoot = ref.Root
			}
		}
		if candCanonical == "" || candCanonical == sourceCanonical {
			continue
		}
		item := linkedProjectItemFromAccessible(ctx, userID, crew)
		item.CanLinkBack, _ = canLinkBackToTarget(ctx, userID, resolvedRoot, item.ID)
		item.LinkedBack = projectLinksTo(ctx, resolvedRoot, sourceCanonical)
		if cfg, isSaved := savedByRoot[candCanonical]; isSaved {
			if len(cfg.Agents) > 0 {
				item.AgentMode = "specific"
				item.SelectedAgents = cfg.Agents
			} else {
				item.AgentMode = "all"
			}
			item.AgentCount, item.SelectedAgentNames = linkedProjectAgentSummary(ctx, api, claims, resolvedRoot, item.ID, cfg.Agents)
			linked = append(linked, item)
		} else {
			available = append(available, item)
		}
	}
	linked, available, sshCalls := appendLinkedMachineProjectsWithStats(ctx, userID, sourceWorkspace, linked, available)
	resp := crewLinkedProjectsResponse{
		ProjectID:         projectID,
		ProjectName:       readProjectDisplayName(ctx, sourceWorkspace, projectID),
		WorkspacePath:     sourceWorkspace,
		CanEdit:           canEdit,
		LinkedProjects:    linked,
		AvailableProjects: available,
	}
	if IsLocalMode() {
		resp.DeviceID = desktopMachineID()
		resp.MachineName = desktopMachineDisplayName()
	}
	return resp, sshCalls, nil
}

// buildSavedLinkedProjectsResponse returns only this project's saved local and
// machine links from disk without scanning all accessible projects, calling
// listAgentDirectory, or making live SSH fan-out calls (#6834).
func buildSavedLinkedProjectsResponse(ctx context.Context, userID, projectID, sourceWorkspace string, canEdit bool) (crewLinkedProjectsResponse, error) {
	savedConfigs, err := readSavedLinkedProjectConfigs(ctx, sourceWorkspace)
	if err != nil {
		return crewLinkedProjectsResponse{}, err
	}
	linked := make([]crewLinkedProjectItem, 0, len(savedConfigs))
	for _, cfg := range savedConfigs {
		targetID := crewProjectIDOfRoot(cfg.Root)
		item := crewLinkedProjectItem{
			ID:            targetID,
			Name:          readProjectDisplayName(ctx, cfg.Root, firstNonEmptyTrimmed(targetID, filepath.Base(cfg.Root))),
			WorkspacePath: cfg.Root,
			AgentMode:     "all",
		}
		if len(cfg.Agents) > 0 {
			item.AgentMode = "specific"
			item.SelectedAgents = cfg.Agents
		}
		linked = append(linked, item)
	}
	linked = appendSavedLinkedMachineProjects(ctx, userID, sourceWorkspace, linked)
	resp := crewLinkedProjectsResponse{
		ProjectID:         projectID,
		ProjectName:       readProjectDisplayName(ctx, sourceWorkspace, projectID),
		WorkspacePath:     sourceWorkspace,
		CanEdit:           canEdit,
		LinkedProjects:    linked,
		AvailableProjects: []crewLinkedProjectItem{},
	}
	if IsLocalMode() {
		resp.DeviceID = desktopMachineID()
		resp.MachineName = desktopMachineDisplayName()
	}
	return resp, nil
}

func (api *StreamingAPI) handleCrewLinkedProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	project := mux.Vars(r)["project"]
	binding, _, _, ok := api.crewPanelScope(r, project)
	if !ok {
		externalError(w, http.StatusForbidden, "forbidden", "Open a project you can use.")
		return
	}
	claims := GetUserFromContext(r.Context())
	workspace := binding.Binding.WorkspacePath

	switch r.Method {
	case http.MethodGet:
		started := time.Now()
		wantSSHMachines := binding.OwnedByCaller && r.URL.Query().Get("ssh_machines") == "1"
		savedOnly := r.URL.Query().Get("saved_only") == "1" && !wantSSHMachines
		var (
			resp     crewLinkedProjectsResponse
			sshCalls int
			err      error
		)
		if savedOnly {
			resp, err = buildSavedLinkedProjectsResponse(r.Context(), claims.UserID, project, workspace, binding.OwnedByCaller)
		} else {
			resp, sshCalls, err = buildLinkedProjectsResponseWithStats(r.Context(), api, claims.UserID, project, workspace, binding.OwnedByCaller)
		}
		if err != nil {
			externalError(w, http.StatusInternalServerError, "read_failed", "Could not load linked projects.")
			return
		}
		if wantSSHMachines {
			resp.SSHMachines = crewSSHMachinesFor(r.Context(), claims.UserID, project, workspace)
		}
		elapsedMS := time.Since(started).Milliseconds()
		if savedOnly {
			if elapsedMS >= 50 {
				log.Printf("[CREW_LINK] event=list mode=saved_only project=%s linked=%d ssh_calls=0 ms=%d", project, len(resp.LinkedProjects), elapsedMS)
			} else {
				logOnChange("crew_link_list_saved:"+project, "[CREW_LINK] event=list mode=saved_only project=%s linked=%d ssh_calls=0 ms=%d", project, len(resp.LinkedProjects), elapsedMS)
			}
		} else {
			log.Printf("[CREW_LINK] event=list mode=full project=%s linked=%d available=%d ssh_calls=%d ms=%d", project, len(resp.LinkedProjects), len(resp.AvailableProjects), sshCalls, elapsedMS)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)

	case http.MethodPost, http.MethodDelete:
		if !binding.OwnedByCaller {
			log.Printf("[CREW_LINK] event=refused action=%s source=%s by=%s reason=not_owner", strings.ToLower(r.Method), canonicalCrewWorkspaceRoot(workspace), sanitizeUserIDForPath(claims.UserID))
			externalError(w, http.StatusForbidden, "forbidden", "Only the project owner or a co-owner can change linked projects.")
			return
		}
		targetPath := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
		skipLinkBack := r.URL.Query().Get("skip_link_back") == "1" || strings.EqualFold(r.URL.Query().Get("skip_link_back"), "true")
		var selectedAgents []string
		var mergeAgents bool
		var machineMeta linkedMachineSaveMeta
		if r.Body != nil {
			var body struct {
				WorkspacePath       string             `json:"workspace_path"`
				Agents              []string           `json:"agents"`
				MergeAgents         bool               `json:"merge_agents"`
				MachineName         string             `json:"machine_name"`
				ProjectName         string             `json:"project_name"`
				RemoteWorkspacePath string             `json:"remote_workspace_path"`
				Folder              string             `json:"folder"`
				CompanyServer       string             `json:"company_server"`
				SkipLinkBack        bool               `json:"skip_link_back"`
				Team                *linkedMachineTeam `json:"team"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
				if targetPath == "" {
					targetPath = strings.TrimSpace(body.WorkspacePath)
				}
				selectedAgents = body.Agents
				mergeAgents = body.MergeAgents
				machineMeta = linkedMachineSaveMeta{
					MachineName:         body.MachineName,
					ProjectName:         body.ProjectName,
					RemoteWorkspacePath: body.RemoteWorkspacePath,
					Folder:              body.Folder,
					CompanyServer:       body.CompanyServer,
					SkipLinkBack:        skipLinkBack || body.SkipLinkBack,
					Team:                body.Team,
				}
			}
		} else {
			machineMeta.SkipLinkBack = skipLinkBack
		}
		if targetPath == "" {
			externalError(w, http.StatusBadRequest, "invalid_request", "workspace_path is required.")
			return
		}
		if r.Method == http.MethodPost {
			var err error
			if isLinkedMachineTarget(targetPath) {
				_, _, err = saveLinkedMachineProject(r.Context(), claims.UserID, project, workspace, targetPath, machineMeta, selectedAgents, mergeAgents)
			} else {
				_, _, _, err = saveLinkedProjectWithOptions(r.Context(), claims.UserID, workspace, targetPath, selectedAgents, mergeAgents)
			}
			if err != nil {
				status := http.StatusBadRequest
				if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "not accessible") {
					status = http.StatusNotFound
				} else if strings.Contains(err.Error(), "owner") || strings.Contains(err.Error(), "does not allow") {
					status = http.StatusForbidden
				}
				externalError(w, status, "link_failed", err.Error())
				return
			}
		} else {
			var err error
			if isLinkedMachineTarget(targetPath) {
				_, err = removeLinkedMachineProject(r.Context(), claims.UserID, project, workspace, targetPath, machineMeta.SkipLinkBack)
			} else {
				_, err = removeLinkedProject(r.Context(), claims.UserID, workspace, targetPath)
			}
			if err != nil {
				status := http.StatusBadRequest
				if strings.Contains(err.Error(), "owner") {
					status = http.StatusForbidden
				}
				externalError(w, status, "unlink_failed", err.Error())
				return
			}
		}
		resp, err := buildLinkedProjectsResponse(r.Context(), api, claims.UserID, project, workspace, binding.OwnedByCaller)
		if err != nil {
			externalError(w, http.StatusInternalServerError, "read_failed", "Saved, but could not reload linked projects.")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
