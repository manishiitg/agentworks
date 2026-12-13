package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
)

type defaultPlugin struct {
	Panel       *pluginPanel `json:"panel,omitempty"`
	ID          string       `json:"id"`
	Command     string       `json:"command"`
	Description string       `json:"description"`
	Installed   bool         `json:"installed"`
}

var defaultPlugins = []defaultPlugin{
	{ID: "agentworks.review", Command: "review", Description: "Ask another model to review a reply, plan or pull request."},
	{ID: "agentworks.discuss", Command: "discuss", Description: "Compare ideas or solve a problem with multiple models."},
	{ID: "agentworks.grill-me", Command: "grill-me", Description: "Challenge a design one question at a time.", Panel: &pluginPanel{Version: 1, Roles: []string{"Interviewer", "Challenger"}, Input: "What decision are you working through?", Context: "task_project_read", Output: "question", instructions: "Ask exactly one short question about the most important unresolved decision. The challenger should challenge a risky assumption. Account for prior answers. Return just the question."}},
	{ID: "agentworks.simplify", Command: "simplify", Description: "Find simpler alternatives and pick suggestions for chat.", Panel: &pluginPanel{Version: 1, Roles: []string{"Analyst", "Second opinion"}, Input: "What should be simpler?", Context: "task_project_read", Output: "findings", instructions: "Suggest up to five concrete simplifications that preserve behavior. Give evidence and tradeoffs. Return one independent suggestion per line without a preamble."}},
}

func removedPlugins(ctx context.Context, root string) (map[string]bool, error) {
	raw, found, err := readProjectRuntimeManifest(ctx, crewProfileID, root)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("project manifest unavailable")
	}
	var data struct {
		Capabilities struct {
			Removed map[string]bool `json:"removed_default_plugins"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, err
	}
	return data.Capabilities.Removed, nil
}

// Gate execution as well as discovery. History and stop remain available.
func allowDefaultPlugin(w http.ResponseWriter, r *http.Request, root, command string) bool {
	if _, ok := parseCrewPath("", root); !ok {
		return true
	}
	removed, err := removedPlugins(r.Context(), root)
	if err != nil {
		log.Printf("[PLUGINS] event=refused project=%s command=%s reason=manifest", root, command)
		externalError(w, 503, "plugin_unavailable", "Could not check project plugins. Try again.")
		return false
	}
	for _, p := range defaultPlugins {
		if p.Command == command && removed[p.ID] {
			log.Printf("[PLUGINS] event=refused project=%s command=%s reason=removed", root, command)
			externalError(w, 403, "plugin_removed", "This command was removed. Ask a project owner to restore it in Plugins → Manage built-ins.")
			return false
		}
	}
	return true
}

// workspaceSkillRoute checks the workspace and requires owner access on writes.
func defaultPluginHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	root := r.URL.Query().Get("workspace_path")
	ref, ok := resolveCrewPath(ctx, claims.UserID, root)
	if !ok || ref.Rest != "" {
		externalError(w, 400, "invalid_project", "Choose a project.")
		return
	}
	manage := crewAccessFor(claims, ref) == crewAccessOwner && workflowAccessForClaims(claims) != WorkflowAccessRead
	if r.Method == http.MethodPut {
		if !manage {
			externalError(w, 403, "owner_required", "Ask a project owner to change default plugins.")
			return
		}
		var input struct {
			ID        string `json:"id"`
			Installed *bool  `json:"installed"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || input.Installed == nil {
			externalError(w, 400, "invalid_request", "Choose Remove or Restore.")
			return
		}
		valid := false
		for _, p := range defaultPlugins {
			if p.ID == input.ID {
				valid = true
				break
			}
		}
		if !valid {
			externalError(w, 400, "invalid_plugin", "Choose a default plugin.")
			return
		}
		changed := false
		err := mutateProjectRuntimeManifest(ctx, crewProfileID, root, func(_, caps map[string]any) (bool, error) {
			removed, _ := caps["removed_default_plugins"].(map[string]any)
			if removed == nil {
				removed = map[string]any{}
			}
			alreadyRemoved, _ := removed[input.ID].(bool)
			if alreadyRemoved != *input.Installed {
				return false, nil
			}
			if *input.Installed {
				delete(removed, input.ID)
			} else {
				removed[input.ID] = true
			}
			if len(removed) == 0 {
				delete(caps, "removed_default_plugins")
			} else {
				caps["removed_default_plugins"] = removed
			}
			changed = true
			return true, nil
		})
		if err != nil {
			externalFailure(w, err)
			return
		}
		log.Printf("[PLUGINS] event=set_default project=%s user=%s plugin=%s installed=%t changed=%t", root, claims.UserID, input.ID, *input.Installed, changed)
	}
	removed, err := removedPlugins(ctx, root)
	if err != nil {
		externalFailure(w, err)
		return
	}
	rows := append([]defaultPlugin(nil), defaultPlugins...)
	for i, p := range rows {
		rows[i].Installed = !removed[p.ID]
	}
	w.Header().Set("Cache-Control", "no-store")
	writeAgentProfileJSON(w, 200, map[string]any{"plugins": rows, "can_manage": manage})
}
