package server

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	stepworkflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
)

// What one agent() call of a Python run did (#6485): its tools, messages and
// answers, read from the call's transcript with the same project read grant as
// the run's steps. The page polls with after=<next> while the step runs.
func (api *StreamingAPI) handleWorkspaceRunAgentActivity(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	workspace, valid := cleanWorkspaceReadPath(query.Get("workspace_path"), true)
	claims := GetUserFromContext(r.Context())
	if IsMultiUserMode() && (claims == nil || strings.TrimSpace(claims.UserID) == "") {
		http.Error(w, "Authentication required", http.StatusUnauthorized)
		return
	}
	if !valid || len(strings.Split(workspace, "/")) != 2 || !workflowInspectionProductAllowed(claims, workspace) ||
		!workspaceReadAllowed(r.Context(), claims, workspace, logicalPathIsDefaultUser, false) || !workflowStepInspectionWorkspace(r.Context(), workspace) {
		log.Printf("[RUN_AGENT_ACTIVITY] event=refused workspace=%q reason=workspace_not_readable", workspace)
		http.Error(w, "Workspace not found", http.StatusNotFound)
		return
	}
	run, agent := query.Get("run_folder"), query.Get("agent_id")
	after, _ := strconv.ParseInt(query.Get("after"), 10, 64)
	items, next, err := stepworkflow.ReadPythonAgentActivity(fsutil.PromptDocsRoot(), workspace, run, agent, after)
	if err != nil {
		log.Printf("[RUN_AGENT_ACTIVITY] event=refused workspace=%q run=%q agent=%q after=%d reason=%q", workspace, run, agent, after, err.Error())
		http.Error(w, "This AI step's activity is unavailable. Open the run's full log instead.", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"items": items, "next": next})
}
