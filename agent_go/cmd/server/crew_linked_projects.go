package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gorilla/mux"
)

type crewLinkedProjectItem struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	WorkspacePath string `json:"workspace_path"`
	Owner         string `json:"owner"`
	Access        string `json:"access"`
	Shared        bool   `json:"shared,omitempty"`
	Icon          string `json:"icon,omitempty"`
	AgentWorks    bool   `json:"agent_works,omitempty"`
}

type crewLinkedProjectsResponse struct {
	ProjectID         string                  `json:"project_id"`
	WorkspacePath     string                  `json:"workspace_path"`
	CanEdit           bool                    `json:"can_edit"`
	LinkedProjects    []crewLinkedProjectItem `json:"linked_projects"`
	AvailableProjects []crewLinkedProjectItem `json:"available_projects"`
}

// readSavedLinkedProjects returns the canonical Crew workspace roots saved in
// this project's runtime manifest (`linked_projects` in workflow.json).
// Stale legacy fields (`workflow_context_paths`, `linked_remote_projects`) are
// intentionally ignored.
func readSavedLinkedProjects(ctx context.Context, workspacePath string) ([]string, error) {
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
		LinkedProjects []string `json:"linked_projects"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, fmt.Errorf("decode linked_projects: %w", err)
	}
	if len(doc.LinkedProjects) == 0 {
		return nil, nil
	}
	selfCanonical := canonicalCrewWorkspaceRoot(workspacePath)
	seen := map[string]bool{}
	out := make([]string, 0, len(doc.LinkedProjects))
	for _, entry := range doc.LinkedProjects {
		canonical := canonicalCrewWorkspaceRoot(entry)
		if canonical == "" || canonical == selfCanonical || seen[canonical] {
			continue
		}
		seen[canonical] = true
		out = append(out, canonical)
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

func linkedProjectItemFromAccessible(ctx context.Context, userID string, row map[string]interface{}) crewLinkedProjectItem {
	id, _ := row["id"].(string)
	name, _ := row["name"].(string)
	if ident, ok := row["identity"].(accessibleProjectIdentity); ok && strings.TrimSpace(ident.Name) != "" {
		name = strings.TrimSpace(ident.Name)
	}
	workspacePath, _ := row["workspace_path"].(string)
	owner, _ := row["owner"].(string)
	access, _ := row["access"].(string)
	item := crewLinkedProjectItem{
		ID:            id,
		Name:          name,
		WorkspacePath: workspacePath,
		Owner:         owner,
		Access:        access,
		Shared:        access != "owner",
	}
	if ref, ok := resolveCrewPath(ctx, userID, workspacePath); ok {
		if raw, exists, err := readFileFromWorkspace(ctx, filepath.ToSlash(filepath.Join(ref.Root, "product.json"))); err == nil && exists {
			var doc struct {
				Role     string `json:"role"`
				Identity struct {
					Icon string `json:"icon"`
				} `json:"identity"`
			}
			if json.Unmarshal([]byte(raw), &doc) == nil {
				item.Icon = strings.TrimSpace(doc.Identity.Icon)
				item.AgentWorks = access == "owner" && strings.EqualFold(strings.TrimSpace(doc.Role), "agentworks")
			}
		}
	}
	return item
}

func saveLinkedProject(ctx context.Context, userID, sourceWorkspace, targetPath string) (crewLinkedProjectItem, bool, error) {
	if !crewProjectOwnedByCaller(userID, sourceWorkspace) {
		log.Printf("[CREW_LINK] event=refused action=link source=%s target=%s by=%s reason=not_owner", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetPath), sanitizeUserIDForPath(userID))
		return crewLinkedProjectItem{}, false, errors.New("only the project owner or a co-owner can change linked projects")
	}
	item, targetCanonical, err := resolveLinkableCrewTarget(ctx, userID, sourceWorkspace, targetPath)
	if err != nil {
		log.Printf("[CREW_LINK] event=refused action=link source=%s target=%s by=%s reason=%q", canonicalCrewWorkspaceRoot(sourceWorkspace), strings.TrimSpace(targetPath), sanitizeUserIDForPath(userID), err.Error())
		return crewLinkedProjectItem{}, false, err
	}
	alreadyLinked := false
	err = mutateProjectRuntimeManifest(ctx, crewProfileID, sourceWorkspace, func(manifest, _ map[string]any) (bool, error) {
		existing := linkedProjectsFromManifestMap(manifest)
		for _, entry := range existing {
			if canonicalCrewWorkspaceRoot(entry) == targetCanonical {
				alreadyLinked = true
				return false, nil
			}
		}
		manifest["linked_projects"] = append(existing, targetCanonical)
		return true, nil
	})
	if err != nil {
		return crewLinkedProjectItem{}, false, err
	}
	log.Printf("[CREW_LINK] event=linked source=%s target=%s target_id=%s by=%s already=%v", canonicalCrewWorkspaceRoot(sourceWorkspace), targetCanonical, item.ID, sanitizeUserIDForPath(userID), alreadyLinked)
	return item, alreadyLinked, nil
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
	targetCanonical := canonicalCrewWorkspaceRoot(requested)
	if ref, ok := resolveCrewPath(ctx, userID, requested); ok {
		if resolved := canonicalCrewWorkspaceRoot(ref.Root); resolved != "" {
			targetCanonical = resolved
		}
	}
	removed := false
	err := mutateProjectRuntimeManifest(ctx, crewProfileID, sourceWorkspace, func(manifest, _ map[string]any) (bool, error) {
		existing := linkedProjectsFromManifestMap(manifest)
		kept := make([]string, 0, len(existing))
		for _, entry := range existing {
			clean := canonicalCrewWorkspaceRoot(entry)
			if clean == targetCanonical || strings.Trim(strings.TrimSpace(entry), "/") == strings.Trim(requested, "/") {
				removed = true
				continue
			}
			kept = append(kept, entry)
		}
		if !removed {
			return false, nil
		}
		if len(kept) == 0 {
			delete(manifest, "linked_projects")
		} else {
			manifest["linked_projects"] = kept
		}
		return true, nil
	})
	if err != nil {
		return false, err
	}
	log.Printf("[CREW_LINK] event=unlinked source=%s target=%s by=%s removed=%v", canonicalCrewWorkspaceRoot(sourceWorkspace), targetCanonical, sanitizeUserIDForPath(userID), removed)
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

func buildLinkedProjectsResponse(ctx context.Context, userID, projectID, sourceWorkspace string, canEdit bool) (crewLinkedProjectsResponse, error) {
	sourceCanonical := canonicalCrewWorkspaceRoot(sourceWorkspace)
	saved, err := readSavedLinkedProjects(ctx, sourceWorkspace)
	if err != nil {
		return crewLinkedProjectsResponse{}, err
	}
	savedSet := make(map[string]bool, len(saved))
	for _, root := range saved {
		savedSet[root] = true
	}
	crews, err := listAccessibleCrewProjects(ctx, userID, "")
	if err != nil {
		return crewLinkedProjectsResponse{}, err
	}
	linked := make([]crewLinkedProjectItem, 0, len(saved))
	available := make([]crewLinkedProjectItem, 0, len(crews))
	for _, crew := range crews {
		rawPath, _ := crew["workspace_path"].(string)
		candCanonical := canonicalCrewWorkspaceRoot(rawPath)
		if ref, ok := resolveCrewPath(ctx, userID, rawPath); ok {
			if resolved := canonicalCrewWorkspaceRoot(ref.Root); resolved != "" {
				candCanonical = resolved
			}
		}
		if candCanonical == "" || candCanonical == sourceCanonical {
			continue
		}
		item := linkedProjectItemFromAccessible(ctx, userID, crew)
		if savedSet[candCanonical] {
			linked = append(linked, item)
		} else {
			available = append(available, item)
		}
	}
	return crewLinkedProjectsResponse{
		ProjectID:         projectID,
		WorkspacePath:     sourceWorkspace,
		CanEdit:           canEdit,
		LinkedProjects:    linked,
		AvailableProjects: available,
	}, nil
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
		resp, err := buildLinkedProjectsResponse(r.Context(), claims.UserID, project, workspace, binding.OwnedByCaller)
		if err != nil {
			externalError(w, http.StatusInternalServerError, "read_failed", "Could not load linked projects.")
			return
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
		if targetPath == "" && r.Body != nil {
			var body struct {
				WorkspacePath string `json:"workspace_path"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
				targetPath = strings.TrimSpace(body.WorkspacePath)
			}
		}
		if targetPath == "" {
			externalError(w, http.StatusBadRequest, "invalid_request", "workspace_path is required.")
			return
		}
		if r.Method == http.MethodPost {
			if _, _, err := saveLinkedProject(r.Context(), claims.UserID, workspace, targetPath); err != nil {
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
			if _, err := removeLinkedProject(r.Context(), claims.UserID, workspace, targetPath); err != nil {
				status := http.StatusBadRequest
				if strings.Contains(err.Error(), "owner") {
					status = http.StatusForbidden
				}
				externalError(w, status, "unlink_failed", err.Error())
				return
			}
		}
		resp, err := buildLinkedProjectsResponse(r.Context(), claims.UserID, project, workspace, binding.OwnedByCaller)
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
