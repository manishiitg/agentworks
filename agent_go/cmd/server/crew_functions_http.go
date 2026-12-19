package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Crew functions in the Automation panel (PLAT-357): the Functions tab lists
// a Crew's declared functions and recent calls
// made to them, including saved calls from before a restart. Deletion is limited to the
// Crew owner.

const crewFunctionRecentCallsLimit = 25

// crewFunctionTarget resolves the Crew a functions request is about through the shared-Crew lookup
// (resolveCrewProjectBinding: the caller's own Crew, else a Crew shared with them or that they co-own, else
// refused). Everyone it resolves for reads the functions; only the owner (or a joined Team member with owner rights,
// OwnedByCaller) may change them, which `manage` asks for. canManage tells the screen which it is. Other products
// (Code) keep the caller's own projects only.
func (s *ProjectActionDispatcher) crewFunctionTarget(r *http.Request, manage bool) (target triggerTarget, canManage bool, status int, message string) {
	profileID, projectID := productWebhookCoordinates(r)
	if profileID == "" {
		profileID = "work"
	}
	userID := productWorkspaceUserID(r.Context())
	if profileID != crewProfileID {
		_, binding, _, err := s.projectManifest(r.Context(), userID, profileID, projectID)
		if err != nil {
			return triggerTarget{}, false, http.StatusNotFound, err.Error()
		}
		return triggerTarget{
			Kind: triggerCallerCrew, Path: agentProfileRuntimeWorkspace(userID, binding.WorkspacePath),
			CrewID: projectID, CrewProfile: profileID, CrewOwner: userID,
		}, true, 0, ""
	}
	if s.registry == nil {
		return triggerTarget{}, false, http.StatusNotFound, "Project not found"
	}
	if crewCollaboratorRestricted(projectID, userID) {
		logCollaboratorViewRefusal(projectID, "", userID, "functions", "not_maintainer")
		return triggerTarget{}, false, http.StatusForbidden, "Only this project's maintainers can view its functions."
	}
	profile, err := s.registry.Resolve(profileID, 0, userID)
	if err != nil {
		return triggerTarget{}, false, http.StatusNotFound, "Project not found"
	}
	project, err := resolveCrewProjectBinding(r.Context(), userID, profile, projectID, "")
	if err != nil {
		// The functions panel reads this on every open: a refusal is logged once per change (#5024).
		logOnChange("crew_function_target|"+projectID+"|"+userID, "[CREW_FUNCTION] event=panel_refused project=%s user=%s manage=%t reason=project_not_resolved", projectID, logUsernameForUserID(userID), manage)
		return triggerTarget{}, false, http.StatusNotFound, "Project not found"
	}
	canManage = project.OwnedByCaller && !crewSetupLocked(project.Binding.WorkspacePath, userID)
	if manage && !canManage {
		log.Printf("[CREW_FUNCTION] event=change_refused project=%s user=%s owner=%s reason=not_owner", projectID, logUsernameForUserID(userID), project.OwnerID)
		return triggerTarget{}, false, http.StatusForbidden, "Only the project's owner or co-owners can change its functions."
	}
	return triggerTarget{Kind: triggerCallerCrew, Path: project.Binding.WorkspacePath, CrewID: projectID, CrewProfile: profileID, CrewOwner: project.OwnerID}, canManage, 0, ""
}

// Progress notes and returned files are stored on call records with the same shape the Functions tab reads.
type (
	crewFunctionProgress   = apicontract.CrewFunctionProgress
	structuredFunctionFile = apicontract.CrewFunctionFile
)

// crewFunctionCallView is a recent call as the Functions tab shows it, plus whether the requester made it (for MCP).
type crewFunctionCallView struct {
	apicontract.CrewFunctionCall
	CallerYou bool `json:"-"`
}

// recentCrewFunctionCalls is the shared website/MCP history for an admitted
// Crew. Published function results belong to the project; private chat-to-chat
// calls remain outside its history.
func recentCrewFunctionCalls(ctx context.Context, targetID, requesterID string) []crewFunctionCallView {
	loadExternalSavedFunctionCalls(ctx)
	crewFunctionCalls.Lock()
	calls := make([]*crewFunctionCall, 0, len(crewFunctionCalls.m))
	for _, call := range crewFunctionCalls.m {
		calls = append(calls, call)
	}
	crewFunctionCalls.Unlock()
	views := []crewFunctionCallView{}
	for _, call := range calls {
		call.mu.Lock()
		if call.TargetKind != triggerCallerCrew || call.TargetID != strings.TrimSpace(targetID) || call.TargetChat != "" {
			call.mu.Unlock()
			continue
		}
		view := crewFunctionCallView{CrewFunctionCall: apicontract.CrewFunctionCall{
			CallID: call.ID, Function: call.Function, CallerKind: call.CallerKind, CallerLabel: call.CallerLabel,
			Status: call.Status, Result: call.Result, Error: call.Error, StartedAt: call.CreatedAt,
			Progress: append([]crewFunctionProgress(nil), call.Progress...),
			Answer:   call.Answer, Files: append([]structuredFunctionFile(nil), call.Files...),
			IsolatedExecution: call.IsolatedExecution,
		}, CallerYou: call.UserID == strings.TrimSpace(requesterID)}
		if len(call.Progress) > 0 {
			latest := call.Progress[len(call.Progress)-1]
			view.LatestProgress = &latest
		}
		if call.terminalLocked() {
			finished := call.UpdatedAt
			view.FinishedAt = &finished
		}
		call.mu.Unlock()
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].StartedAt.After(views[j].StartedAt) })
	if len(views) > crewFunctionRecentCallsLimit {
		views = views[:crewFunctionRecentCallsLimit]
	}
	return views
}

func (s *ProjectActionDispatcher) listCrewFunctionsHTTP(w http.ResponseWriter, r *http.Request) {
	target, canManage, status, message := s.crewFunctionTarget(r, false)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	functions, err := readCrewFunctions(r.Context(), target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	reply := apicontract.CrewFunctionsResponse{CanManage: canManage, Functions: []apicontract.CrewFunction{}, Calls: []apicontract.CrewFunctionCall{}}
	for _, fn := range offeredCrewFunctions(r.Context(), target, functions) {
		_, declared := findCrewFunction(functions, fn.Name)
		reply.Functions = append(reply.Functions, apicontract.CrewFunction{
			Name: fn.Name, Description: fn.Description, InputSchema: fn.InputSchema, ResultSchema: fn.ResultSchema,
			Instructions: fn.Instructions, CreatedBy: fn.CreatedBy, CreatedAt: fn.CreatedAt, UpdatedAt: fn.UpdatedAt,
			TriggerID: fn.TriggerID, Execution: fn.Execution, Agent: fn.Agent, RequireApproval: fn.RequireApproval, Implicit: !declared,
		})
	}
	for _, call := range recentCrewFunctionCalls(r.Context(), target.CrewID, GetUserIDFromContext(r.Context())) {
		reply.Calls = append(reply.Calls, call.CrewFunctionCall)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

func (s *ProjectActionDispatcher) deleteCrewFunctionHTTP(w http.ResponseWriter, r *http.Request) {
	target, _, status, message := s.crewFunctionTarget(r, true)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	name := strings.TrimSpace(mux.Vars(r)["name"])
	functions, err := readCrewFunctions(r.Context(), target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	kept := make([]crewFunction, 0, len(functions))
	removed := false
	for _, fn := range functions {
		if fn.Name == name {
			removed = true
			continue
		}
		kept = append(kept, fn)
	}
	if !removed {
		http.Error(w, "function not found", http.StatusNotFound)
		return
	}
	if err := writeCrewFunctions(r.Context(), target, kept); err != nil {
		http.Error(w, "cannot delete function", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *ProjectActionDispatcher) updateCrewFunctionHTTP(w http.ResponseWriter, r *http.Request) {
	target, _, status, message := s.crewFunctionTarget(r, true)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	var patch apicontract.CrewFunctionPatchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&patch); err != nil {
		http.Error(w, "invalid function update payload", http.StatusBadRequest)
		return
	}
	if patch.RequireApproval == nil {
		http.Error(w, "nothing to update", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(mux.Vars(r)["name"])
	functions, err := readCrewFunctions(r.Context(), target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	idx := -1
	for i := range functions {
		if functions[i].Name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		http.Error(w, "function not found", http.StatusNotFound)
		return
	}
	if functions[idx].publication != nil && functions[idx].publication.AgentID != "" {
		http.Error(w, "Change this function at its published agent source.", http.StatusConflict)
		return
	}
	functions[idx].RequireApproval = *patch.RequireApproval
	functions[idx].UpdatedAt = time.Now().UTC()
	if err := writeCrewFunctions(r.Context(), target, functions); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fn := functions[idx]
	log.Printf("[CREW_FUNCTION] event=setting_changed project=%s function=%q require_approval=%t by=%s source=http", target.CrewID, fn.Name, fn.RequireApproval, logUsernameForUserID(productWorkspaceUserID(r.Context())))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apicontract.CrewFunction{
		Name: fn.Name, Description: fn.Description, InputSchema: fn.InputSchema, ResultSchema: fn.ResultSchema,
		Instructions: fn.Instructions, CreatedBy: fn.CreatedBy, CreatedAt: fn.CreatedAt, UpdatedAt: fn.UpdatedAt,
		TriggerID: fn.TriggerID, Execution: fn.Execution, Agent: fn.Agent, RequireApproval: fn.RequireApproval,
	})
}
