package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	orchestratorevents "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/events"
)

// Website, MCP and trusted Builder factories create through the same native
// service. The current caller creates their own project, including co-owners
// whose current turn uses the main owner's provider account.
func projectCreationGate(claims *UserClaims, profileID string) (int, string) {
	status, message, _ := projectGate(claims, profileID, true)
	return status, message
}

// projectLinkGate admits the server copy made when someone starts a Team for their own Mac project (#7308): the link
// the Team needs, not a new project of their choosing. It keeps every check of projectCreationGate (signed in, the
// product, not disabled, may edit, the connection's token) except the account's create permission, so a member an
// admin kept from creating in the product can still start a Team. reason names the check that refused.
func projectLinkGate(claims *UserClaims, profileID string) (status int, message, reason string) {
	return projectGate(claims, profileID, false)
}

func projectGate(claims *UserClaims, profileID string, create bool) (int, string, string) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		return http.StatusUnauthorized, "Sign in to create a project.", "signed_out"
	}
	access := userAccessForClaims(claims)
	reason := ""
	switch {
	case !isProjectProfileID(profileID):
		reason = "not_project_product"
	case !workspaceOriginAllowed(claims, profileID):
		reason = "product_not_allowed"
	case access.Disabled:
		reason = "account_disabled"
	case !access.CanEdit:
		reason = "cannot_edit"
	case create && !access.CanCreateIn(profileID):
		reason = "cannot_create"
	case !workspaceCreateTokenAllowed(claims):
		reason = "token_scope"
	}
	if reason != "" {
		return http.StatusForbidden, "This account cannot create a project here. An administrator can change its create permissions.", reason
	}
	return 0, "", ""
}

func projectCreationWarning(err error) string {
	return "The project was created, but some setup needs attention: " + err.Error() + ". Open it to finish setup; you do not need to create it again."
}

// localProjectFolder is the folder that holds a project's files on this computer, or "" on a server.
func localProjectFolder(workspacePath string) string {
	if !IsLocalMode() {
		return ""
	}
	if roots, bound, err := localCrewRoots(workspacePath); err == nil && bound {
		return roots.Files
	}
	return filepath.Join(fsutil.WorkspaceDocsRoot(), filepath.FromSlash(crewFilesPath(workspacePath)))
}

func crewCreationPath(root, name, suffix string) string {
	return root + "/" + slugifyCrewTitle(name) + "-" + suffix
}

// A display-only preview. It neither reserves an identity nor probes folders.
func (api *StreamingAPI) handleProjectCreationLocation(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	profileID := strings.TrimSpace(mux.Vars(r)["id"])
	if status, message := projectCreationGate(claims, profileID); status != 0 {
		writeAgentProfileError(w, status, message)
		return
	}
	if api == nil || api.agentProfiles == nil {
		writeAgentProfileError(w, http.StatusNotFound, "Project creation is unavailable")
		return
	}
	profile, err := api.agentProfiles.Resolve(profileID, 0, claims.UserID)
	if err != nil {
		writeAgentProfileError(w, http.StatusNotFound, "Project creation is unavailable")
		return
	}
	root, err := projectProfileProjectsRoot(profile, claims.UserID)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, "The project folder could not be resolved")
		return
	}
	root = crewCreationRoot(profileID, agentProfileRuntimeWorkspace(claims.UserID, root))
	if IsLocalMode() {
		root = filepath.Join(fsutil.WorkspaceDocsRoot(), filepath.FromSlash(root))
	}
	out := map[string]any{
		"folder":            crewCreationPath(root, r.URL.Query().Get("name"), "…"),
		"can_choose_folder": IsLocalMode(),
	}
	if name := strings.TrimSpace(r.URL.Query().Get("name")); name != "" && IsLocalMode() {
		// Where new_folder makes it (#6754).
		if folder, err := crewTeamDefaultJoinFolder(name); err == nil {
			out["new_folder"] = folder
		}
	}
	writeAgentProfileJSON(w, http.StatusOK, out)
}

func (api *StreamingAPI) createdProjectResponse(ctx context.Context, claims *UserClaims, profileID, id string) (map[string]any, error) {
	profile, err := api.agentProfiles.Resolve(profileID, 0, claims.UserID)
	if err != nil {
		return nil, err
	}
	binding, err := resolveProductProjectBindingWithStore(ctx, claims.UserID, profile, id, defaultProductProjectStore())
	if err != nil {
		return nil, err
	}
	root := binding.WorkspacePath
	read := func(name string) (map[string]any, error) {
		raw, exists, err := readFileFromWorkspace(ctx, root+"/"+name)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, fmt.Errorf("created project settings are unavailable")
		}
		var doc map[string]any
		err = json.Unmarshal([]byte(raw), &doc)
		return doc, err
	}
	manifest, err := read("product.json")
	if err != nil {
		return nil, err
	}
	runtime, err := read("workflow.json")
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspace_id": profileID + ":" + id, "id": id, "workspace_path": root, "files_path": crewFilesPath(root), "folder": localProjectFolder(root), "product_manifest": manifest, "runtime_manifest": runtime}, nil
}

// Record the decision on the machine that actually resolved the target.
// Do not rely on a client-supplied machine name or include paths or messages.
func logNewTarget(kind, project, reason string) {
	place := "online"
	if IsLocalMode() {
		place = currentMachineKind()
	}
	log.Printf("[CREW_PLACE] event=new_target kind=%s project=%s place=%s reason=%s", kind, logContextValue(project), place, reason)
}

func (api *StreamingAPI) handleCreateAgentProfileProject(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	started := time.Now()
	claims := GetUserFromContext(r.Context())
	userID := ""
	if claims != nil {
		userID = claims.UserID
	}
	profileID := strings.TrimSpace(mux.Vars(r)["id"])
	if status, message := projectCreationGate(claims, profileID); status != 0 {
		log.Printf("[CREW_PROJECT] event=create_refused profile=%s user=%s status=%d reason=permission", logContextValue(profileID), logContextValue(userID), status)
		writeAgentProfileError(w, status, message)
		return
	}
	if api == nil || api.agentProfiles == nil {
		log.Printf("[CREW_PROJECT] event=create_refused profile=%s user=%s status=%d reason=unavailable", logContextValue(profileID), logContextValue(userID), http.StatusNotFound)
		writeAgentProfileError(w, http.StatusNotFound, "Project creation is unavailable")
		return
	}
	// first_message is the start page's first message (#4439): with no name, the project is named from it.
	var input struct {
		crewSpec
		FirstMessage string `json:"first_message,omitempty"`
		// NewFolder makes ~/AgentWorks/<name> on this computer for the project (#6754).
		NewFolder bool `json:"new_folder,omitempty"`
		// WhoWorksHere is the New screen's optional "Who works here" (#8127): company Teams and people the server adds
		// to the new online project's People once it is made. Left out, the project stays private.
		WhoWorksHere *newProjectPeople `json:"who_works_here,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&input); err != nil {
		log.Printf("[CREW_PROJECT] event=create_refused profile=%s user=%s status=%d reason=invalid_body", logContextValue(profileID), logContextValue(userID), http.StatusBadRequest)
		writeAgentProfileError(w, http.StatusBadRequest, "Send a project name and its optional settings.")
		return
	}
	spec, err := resolveNewProjectFolderSpec(input.crewSpec, input.FirstMessage, input.NewFolder, IsLocalMode())
	if err != nil {
		log.Printf("[CREW_PLACE] event=new_folder_failed reason=%q", err.Error())
		writeAgentProfileError(w, http.StatusInternalServerError, "The new folder could not be made. Choose an existing folder instead.")
		return
	}
	if existing, ok := api.existingProjectInFolder(r.Context(), claims, profileID, spec.RootPath); ok {
		existingID, _ := existing["id"].(string)
		logNewTarget("chosen_folder", existingID, "folder_match")
		log.Printf("[CREW_PROJECT] event=create_existing profile=%s project=%s user=%s ms=%d", logContextValue(profileID), logContextValue(existingID), logContextValue(userID), time.Since(started).Milliseconds())
		writeAgentProfileJSON(w, http.StatusOK, existing)
		return
	}
	spec.Name = startProjectName(spec.Name, spec.RootPath, input.FirstMessage)
	id, setupErr := api.createWorkspaceFromSpec(r.Context(), claims, profileID, spec, false)
	if setupErr != nil && id == "" {
		log.Printf("[CREW_PROJECT] event=create_failed profile=%s user=%s reason=create_error ms=%d err=%v", logContextValue(profileID), logContextValue(userID), time.Since(started).Milliseconds(), setupErr)
		writeAgentProfileError(w, http.StatusBadRequest, externalCrewCreateError(id, setupErr))
		return
	}
	response, err := api.createdProjectResponse(r.Context(), claims, profileID, id)
	if err != nil {
		log.Printf("[CREW_PROJECT] event=create_failed profile=%s project=%s user=%s reason=response_error ms=%d err=%v", logContextValue(profileID), logContextValue(id), logContextValue(userID), time.Since(started).Milliseconds(), err)
		writeAgentProfileError(w, http.StatusInternalServerError, externalCrewCreateError(id, err))
		return
	}
	if input.NewFolder || strings.TrimSpace(spec.RootPath) == "" {
		logNewTarget("new_folder", id, "created")
	} else {
		logNewTarget("chosen_folder", id, "created")
	}
	warnings := []string{}
	if setupErr != nil {
		warnings = append(warnings, projectCreationWarning(setupErr))
	}
	if profileID == crewProfileID {
		warnings = append(warnings, api.addNewProjectPeople(r.Context(), claims, id, input.WhoWorksHere)...)
	}
	warningsCount := len(warnings)
	if warningsCount > 0 {
		response["warnings"] = warnings
	}
	log.Printf("[CREW_PROJECT] event=created profile=%s project=%s user=%s has_folder=%t new_folder=%t warnings=%d ms=%d", logContextValue(profileID), logContextValue(id), logContextValue(userID), strings.TrimSpace(spec.RootPath) != "", input.NewFolder, warningsCount, time.Since(started).Milliseconds())
	writeAgentProfileJSON(w, http.StatusCreated, response)
}

// resolveNewProjectFolderSpec derives the project name from first_message before creating ~/AgentWorks/<name>
// when new_folder is requested in local mode (#7310), keeping the folder name and project name identical.
func resolveNewProjectFolderSpec(spec crewSpec, firstMessage string, newFolder, localMode bool) (crewSpec, error) {
	if !newFolder || !localMode || strings.TrimSpace(spec.RootPath) != "" {
		return spec, nil
	}
	name := strings.TrimSpace(startProjectName(spec.Name, "", firstMessage))
	if name == "" {
		return spec, nil
	}
	folder, err := crewTeamDefaultJoinFolder(name)
	if err == nil {
		err = os.MkdirAll(folder, 0o755)
	}
	if err != nil {
		return spec, err
	}
	spec.Name = name
	spec.RootPath = folder
	log.Printf("[CREW_PLACE] event=new_folder_made folder=%q", filepath.Base(folder))
	return spec, nil
}

func (api *StreamingAPI) projectCreationTool(profileID, userID, sessionID string, binding agentprofiles.ToolBinding, turnClaims ...*UserClaims) func(context.Context, map[string]any) (string, error) {
	var captured *UserClaims
	if len(turnClaims) > 0 && turnClaims[0] != nil {
		copy := *turnClaims[0]
		captured = &copy
	}
	return func(ctx context.Context, args map[string]any) (string, error) {
		claims := captured
		if claims == nil {
			claims = GetUserFromContext(ctx)
		}
		if claims == nil || claims.UserID != userID {
			return "", fmt.Errorf("open your project's Builder to create another project")
		}
		ctx = context.WithValue(ctx, UserContextKey, claims)
		spec := crewSpec{Name: externalArg(args, "name"), RootPath: externalArg(args, "root_path")}
		if existing, ok := api.existingProjectInFolder(ctx, claims, profileID, spec.RootPath); ok {
			encoded, _ := json.Marshal(existing)
			return string(encoded), nil
		}
		spec.Name = startProjectName(spec.Name, spec.RootPath, "")
		id, setupErr := api.createWorkspaceFromSpec(ctx, claims, profileID, spec, false)
		if setupErr != nil && id == "" {
			return "", fmt.Errorf("%s", externalCrewCreateError(id, setupErr))
		}
		response, err := api.createdProjectResponse(ctx, claims, profileID, id)
		if err != nil {
			return "", err
		}
		kind := "project_created"
		if binding.Interaction != nil && strings.TrimSpace(binding.Interaction.Kind) != "" {
			kind = strings.TrimSpace(binding.Interaction.Kind)
		}
		api.emitAgentProfileEvent(sessionID, &orchestratorevents.ProductInteractionEvent{Product: profileID, Kind: kind, Payload: map[string]any{"operation": "created", "project_id": id, "name": spec.Name, "workspace_path": response["workspace_path"]}})
		response["status"], response["project_id"], response["name"] = "created", id, spec.Name
		if setupErr != nil {
			response["warnings"] = []string{projectCreationWarning(setupErr)}
		}
		response["message"] = "The project is ready. Select it from the project menu to open it."
		delete(response, "product_manifest")
		delete(response, "runtime_manifest")
		data, err := json.Marshal(response)
		return string(data), err
	}
}
