package server

import (
	"encoding/json"
	"net/http"
	"strings"
)

// Webhooks of a project (Crew), workflow or Flow over MCP. Workflows and Flows
// use manage_workflow_webhook; projects use the project chat webhook store
// (#5562). Changes need owner/editor access; a webhook's secret is returned
// once, on create or rotate, as in the app.

func externalTriggerDefinitions(add func(string, string, bool, bool, map[string]any, ...string)) {
	add("manage_triggers", "List, create, update or delete the webhooks of a project, workflow or Flow, or read a trigger's recent deliveries (runs): authenticated HTTP webhooks; for workflows and Flows also test a trigger and read a test run's status. Pass project. List first: it shows existing triggers. A webhook's secret is returned once, when it is created or rotated.", true, false, map[string]any{
		"project": externalString("Project ID or name."),
		"action":  map[string]any{"type": "string", "enum": []any{"list", "create", "update", "delete", "test", "status", "runs"}},
		"limit":   externalInteger(1, 100),
		"id":      externalString("Trigger ID from list; required for update, delete, test and runs."),
		"trigger": map[string]any{"type": "object", "description": "For create and update. Projects: name, enabled, message, auth_mode (bearer or github), run_destination (chat or new), chat_id, event_filter, rotate_secret. Workflows and Flows: name, enabled, auth_mode, route_selections, input_preset, inputs, chat_id, step_id, input_mode, allowed_variables, payload_mappings, rotate_secret. For test: payload, event, delivery_id; for status: run_id."},
	}, "action", "project")
}

func (api *StreamingAPI) externalWorkflowTriggerCall(w http.ResponseWriter, r *http.Request, args map[string]any, workflow DiscoveredWorkflow, access WorkflowAccessLevel) {
	claims := GetUserFromContext(r.Context())
	action := externalArg(args, "action")
	if action != "list" && action != "runs" && access != WorkflowAccessOwner && access != WorkflowAccessWrite {
		externalError(w, 403, "forbidden", "Changing or testing triggers needs owner or editor access.")
		return
	}
	if t := claims.AccessToken; t != nil {
		if (action == "test" || action == "status") && !t.Allows("runs:execute") || !t.Allows("workflows:read") && !t.Allows("runs:execute") {
			externalError(w, 403, "insufficient_scope", "This connection does not allow "+action+" here.")
			return
		}
	}
	if action == "runs" {
		if externalArg(args, "id") == "" {
			externalError(w, 400, "invalid_arguments", "id is required for runs.")
			return
		}
		api.externalScheduleRuns(w, r, map[string]any{"schedule_id": externalArg(args, "id"), "limit": float64(externalInt(args, "limit", 20))}, workflow)
		return
	}
	flat := map[string]any{"action": action}
	if trigger, ok := args["trigger"].(map[string]any); ok {
		for key, value := range trigger {
			flat[key] = value
		}
	}
	if id := externalArg(args, "id"); id != "" {
		flat["id"] = id
	}
	out, err := api.manageWorkflowWebhook(r.Context(), workflow.WorkspacePath, flat)
	if err != nil {
		externalError(w, 400, "trigger_rejected", err.Error())
		return
	}
	externalTriggerJSON(w, out)
}

func (api *StreamingAPI) externalCrewTriggerCall(w http.ResponseWriter, r *http.Request, args map[string]any, crewID string) {
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	action := externalArg(args, "action")
	if trigger, ok := args["trigger"].(map[string]any); ok {
		if kind, _ := trigger["kind"].(string); kind != "" && kind != "webhook" {
			externalError(w, 400, "use_functions", "Use functions for reusable work.")
			return
		}
		if trigger["caller"] != nil || trigger["function"] != nil {
			externalError(w, 400, "use_functions", "Use functions for reusable work.")
			return
		}
	}
	if t := claims.AccessToken; t != nil {
		scope := "crews:write"
		if action == "list" || action == "runs" {
			scope = "crews:read"
		}
		if !t.Allows(scope) || !t.AllowsCrew(crewID) {
			externalError(w, 403, "insufficient_scope", "This connection does not allow "+action+" on this project.")
			return
		}
	}
	if api.projectActions == nil {
		externalError(w, 503, "triggers_unavailable", "Project webhooks are unavailable.")
		return
	}
	crew, manifest, _, ok := api.externalCrewResolve(ctx, claims, crewID)
	if !ok {
		externalError(w, 404, "not_found", "Project not found or not allowed for this connection.")
		return
	}
	if action != "list" && action != "runs" && !crew.OwnedByCaller {
		externalError(w, 403, "forbidden", "Only the project's owner can change its webhooks.")
		return
	}
	if action != "list" && action != "runs" && refuseCrewOwnerOnline(w, r, manifest.ID, claims.UserID) {
		return
	}
	userID, profileID := claims.UserID, "work"
	trigger, _ := args["trigger"].(map[string]any)
	if trigger == nil {
		trigger = map[string]any{}
	}
	str := func(key, fallback string) string {
		if value, ok := trigger[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
		return fallback
	}
	parseFilter := func(raw any) []string {
		switch v := raw.(type) {
		case []any:
			out := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok {
					out = append(out, s)
				}
			}
			return normalizeWebhookEventFilter(out)
		case string:
			return normalizeWebhookEventFilter([]string{v})
		default:
			return nil
		}
	}
	switch action {
	case "list":
		entries, err := api.projectActions.projectWebhookConfigs(ctx, crew.OwnerID, profileID, manifest.ID)
		if err != nil {
			externalError(w, 400, "trigger_rejected", err.Error())
			return
		}
		out := make([]productWebhookResponse, 0, len(entries))
		for _, entry := range entries {
			if !entry.IsInternal() {
				out = append(out, productWebhookDTO(entry))
			}
		}
		externalJSON(w, map[string]any{"triggers": out})
	case "create":
		enabled := true
		if v, ok := trigger["enabled"].(bool); ok {
			enabled = v
		}
		req := productWebhookRequest{
			ProfileID:      profileID,
			ProjectID:      manifest.ID,
			Name:           str("name", ""),
			Message:        str("message", ""),
			Enabled:        enabled,
			AuthMode:       str("auth_mode", "bearer"),
			RunDestination: str("run_destination", runDestinationChat),
			ChatID:         str("chat_id", ""),
			EventFilter:    parseFilter(trigger["event_filter"]),
		}
		resp, _, err := api.projectActions.saveProductWebhookConfig(ctx, userID, req, "")
		if err != nil {
			externalError(w, 400, "trigger_rejected", err.Error())
			return
		}
		externalJSON(w, resp)
	case "update":
		id := externalArg(args, "id")
		if id == "" {
			externalError(w, 400, "invalid_arguments", "id is required for update.")
			return
		}
		entries, err := api.projectActions.projectWebhookConfigs(ctx, userID, profileID, manifest.ID)
		if err != nil {
			externalError(w, 400, "trigger_rejected", err.Error())
			return
		}
		var current *productWebhookTrigger
		for i := range entries {
			if entries[i].ID == id && !entries[i].IsInternal() {
				current = &entries[i]
				break
			}
		}
		if current == nil {
			externalError(w, 404, "not_found", "Webhook not found.")
			return
		}
		enabled := current.Enabled
		if v, ok := trigger["enabled"].(bool); ok {
			enabled = v
		}
		rotate, _ := trigger["rotate_secret"].(bool)
		authMode := ""
		if current.Webhook != nil {
			authMode = current.Webhook.AuthMode
		}
		req := productWebhookRequest{
			ProfileID:      profileID,
			ProjectID:      manifest.ID,
			Name:           str("name", current.Name),
			Message:        str("message", current.Message),
			Enabled:        enabled,
			AuthMode:       str("auth_mode", authMode),
			RotateSecret:   rotate,
			RunDestination: str("run_destination", current.RunDestination),
			ChatID:         str("chat_id", ""),
		}
		if _, hasFilter := trigger["event_filter"]; hasFilter {
			req.EventFilter = parseFilter(trigger["event_filter"])
			if req.EventFilter == nil {
				req.EventFilter = []string{}
			}
		}
		resp, _, err := api.projectActions.saveProductWebhookConfig(ctx, userID, req, id)
		if err != nil {
			externalError(w, 400, "trigger_rejected", err.Error())
			return
		}
		externalJSON(w, resp)
	case "delete":
		id := externalArg(args, "id")
		if id == "" {
			externalError(w, 400, "invalid_arguments", "id is required for delete.")
			return
		}
		if err := api.projectActions.deleteProductWebhookConfig(ctx, userID, profileID, manifest.ID, id); err != nil {
			externalError(w, 400, "trigger_rejected", err.Error())
			return
		}
		externalJSON(w, map[string]any{"deleted": true, "id": id})
	case "runs":
		id := externalArg(args, "id")
		if id == "" {
			externalError(w, 400, "invalid_arguments", "id is required for runs.")
			return
		}
		runsWorkspace := agentProfileRuntimeWorkspace(crew.OwnerID, crew.Binding.WorkspacePath)
		jobID := projectScheduleJobID(profileID, manifest.ID, id)
		runs, total, err := ListScheduleRuns(ctx, runsWorkspace, jobID, externalInt(args, "limit", 20), 0)
		if err != nil {
			externalError(w, 400, "trigger_rejected", err.Error())
			return
		}
		externalJSON(w, map[string]any{"runs": runs, "total": total})
	default:
		externalError(w, 400, "invalid_arguments", "Unsupported action for project webhooks: "+action)
	}
}

// externalTriggerJSON passes the shared implementation's JSON through, and
// wraps a plain-text answer.
func externalTriggerJSON(w http.ResponseWriter, out string) {
	if json.Valid([]byte(out)) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(out))
		return
	}
	externalJSON(w, map[string]any{"result": out})
}
