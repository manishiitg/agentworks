package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// registerWorkScheduleTools exposes the project-scoped subset Work needs:
// recurring one-message jobs. Definitions live in schedules.json and execution
// reuses ProjectActionDispatcher, so there is no second scheduler.
func (api *StreamingAPI) registerWorkScheduleTools(registrar definitionToolRegistrar, profileID, userID, sessionID, workspacePath string, readOnly bool) error {
	if api.projectActions == nil {
		return nil
	}
	// Product conversations keep a public Chats/... binding, while project
	// manifests live under the paired user's _users/<id>/Chats/... directory.
	// Read the manifest from that runtime path before registering tools.
	projectWorkspace := agentProfileRuntimeWorkspace(userID, workspacePath)
	raw, found, err := readFileFromWorkspace(context.Background(), filepath.ToSlash(filepath.Join(projectWorkspace, "product.json")))
	if err != nil || !found {
		return firstError(err, fmt.Errorf("project manifest not found"))
	}
	var manifest productProjectManifest
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return err
	}
	if !strings.EqualFold(manifest.Product, profileID) || !isProjectProfileID(profileID) || strings.TrimSpace(manifest.ID) == "" {
		return fmt.Errorf("invalid project manifest")
	}
	projectID := manifest.ID
	if !readOnly && (profileID == crewProfileID || profileID == "work") {
		if err := api.registerConditionTools(registrar, userID, profileID, projectID, sessionID); err != nil {
			return err
		}
	}
	// Crew Run mode: readers list the crew's own schedules and triggers,
	// resolved under the crew owner. Mutations below are owner-only.
	listUserID := userID
	if readOnly {
		if ownerID, ok := crewProjectOwnerID(projectWorkspace); ok {
			listUserID = ownerID
		}
	}
	register := func(name, description string, parameters map[string]interface{}, execute func(context.Context, map[string]interface{}) (string, error)) error {
		return registrar.RegisterCustomTool(name, description, parameters, execute, "work_schedule_tools")
	}
	resolveID := func(value string) string {
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, projectScheduleJobPrefix) {
			return value
		}
		return projectScheduleJobID(profileID, projectID, value)
	}
	if err := register("list_project_schedules", "List this project's timers, including its workflow timers, with the same scope as its Schedules panel. Workflow timers must be converted to project schedules before these project tools can edit them. This chat is already bound to its project: use automations action=list scope=schedule, without a project argument.", map[string]interface{}{
		"type": "object", "properties": map[string]interface{}{},
	}, func(ctx context.Context, _ map[string]interface{}) (string, error) {
		out, err := api.chatProjectScheduleRows(ctx, userID, projectWorkspace)
		if err != nil {
			return "", err
		}
		// Run-mode chat already has access to this exact Crew. Preserve its
		// owner-scoped message schedules without impersonating the owner for
		// workflow discovery or broadening access to any other project.
		if readOnly && listUserID != userID {
			jobs, listErr := api.projectActions.JobsForBuilder(ctx, listUserID)
			if listErr != nil {
				return "", listErr
			}
			seen := make(map[string]bool, len(out))
			for _, row := range out {
				seen[row.ID] = true
			}
			chatsCache := scheduleProjectChatsCache{}
			for _, job := range jobs {
				if !strings.EqualFold(job.Profile.ID, profileID) || job.ProjectID != projectID || job.Schedule.Condition != nil {
					continue
				}
				runsWorkspace, _ := api.projectActions.RunsWorkspace(ctx, job)
				row := withScheduleStatusText(ctx, api.projectActions.jobResponseWithChats(job, runsWorkspace, chatsCache))
				if !seen[row.ID] {
					out = append(out, row)
					seen[row.ID] = true
				}
			}
		}
		result := map[string]interface{}{"schedules": out}
		for _, job := range out {
			if job.EntityType == "workflow" {
				result["notice"] = "This list includes workflow timers shown in this project's Schedules panel. Timers with entity_type=workflow still need conversion to project schedules before the project schedule tools can change them. Do not guess a product schedule ID or recreate these timers."
				break
			}
		}
		encoded, err := json.MarshalIndent(result, "", "  ")
		return string(encoded), err
	}); err != nil {
		return err
	}

	if !readOnly {
		if err := register("create_project_schedule", "Repeat work using cron_expression: every 5 minutes is */5 * * * *, every hour is 0 * * * *, with timezone. Use in_minutes or run_at ONLY for a one-time reminder (for example, check the deploy in 3 hours). in_minutes:5 means once in five minutes, NEVER every five minutes. Confirm the saved timing_summary to the person. Where the message goes: chat (the default) is an existing chat: this chat when no chat_id is given, or the default agent or a tab by chat_id, steering it if already running. isolated is its own chat, a new chat for this schedule that every run continues, only when the person asks for that.", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"name":            map[string]interface{}{"type": "string"},
				"message":         map[string]interface{}{"type": "string", "description": "The instruction the agent should perform at each occurrence. For several turns in order, use messages."},
				"messages":        map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Several instructions sent in order in the same chat, each after the previous turn finishes (a follow-up is a second item). Use instead of message."},
				"cron_expression": map[string]interface{}{"type": "string", "description": "REPEATING schedule: every 5 minutes = */5 * * * *; every hour = 0 * * * *. Five fields, plus timezone. Use this for every/repeat requests, not in_minutes."},
				"in_minutes":      map[string]interface{}{"type": "integer", "minimum": 1, "maximum": oneTimeMaxMinutes, "description": "ONE TIME ONLY: run once this many minutes from now (5 = once in five minutes; 180 = once in three hours). Never use for every N minutes or repeating work."},
				"run_at":          map[string]interface{}{"type": "string", "description": "One-time: run once at this exact moment, RFC3339 with an offset, for example 2026-10-05T21:30:00+05:30. Must be in the future."},
				"timezone":        map[string]interface{}{"type": "string", "description": "IANA timezone, for example Asia/Kolkata. Required with cron_expression; for a one-time schedule it only sets how the time is shown."},
				"enabled":         map[string]interface{}{"type": "boolean"},
				"run_destination": map[string]interface{}{"type": "string", "enum": messageScheduleDestinationEnum(), "description": messageScheduleDestinationHelp},
				"chat_id":         map[string]interface{}{"type": "string", "description": "With run_destination chat: run in this tab of the project (a chat_id from the project's chat list) instead of the default agent. With run_destination chat and no chat_id, it runs in the chat this is called from."},
			},
			"required": []string{"name"},
		}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			name, _ := args["name"].(string)
			messages := scheduleToolMessages(args)
			if len(messages) == 0 {
				return "", fmt.Errorf("give message, or messages for several turns in order")
			}
			cronExpression, _ := args["cron_expression"].(string)
			timezone, _ := args["timezone"].(string)
			runAt, err := oneTimeRunAt(args, time.Now())
			if err != nil {
				return "", err
			}
			if (strings.TrimSpace(cronExpression) != "") == (runAt != "") {
				return "", fmt.Errorf("give exactly one of cron_expression (recurring) or in_minutes / run_at (one-time)")
			}
			if runAt == "" && strings.TrimSpace(timezone) == "" {
				return "", fmt.Errorf("timezone is required with cron_expression")
			}
			enabled, hasEnabled := args["enabled"].(bool)
			destination, _ := args["run_destination"].(string)
			destinationSetting, err := parseRunDestination(destination)
			if err != nil {
				return "", err
			}
			// Naming no place runs it in the chat it was made from (owner, 22 Nov; replaces 9 Nov's own chat by default).
			isolated := destinationSetting.Isolated
			if !hasEnabled {
				enabled = true
			}
			// Set from one of the project's agents, it runs back in that agent's chat (owner, 2026-10-07). With no agent
			// to name it runs in its own chat, never an implied Main (#4046).
			chatKey := ""
			if chatID, _ := args["chat_id"].(string); strings.TrimSpace(chatID) != "" {
				if isolated {
					return "", fmt.Errorf("an isolated schedule has its own conversation; use either chat_id or run_destination isolated or new")
				}
				key, chatErr := projectScheduleChatKey(ctx, userID, profileID, projectID, chatID)
				if chatErr != nil {
					return "", chatErr
				}
				chatKey = key
			} else if !isolated && isProjectProfileID(profileID) {
				if project, chatErr := api.codeChatsFor(internalBotRequestContext(ctx, userID), userID, sessionID, workspacePath); chatErr == nil && strings.HasPrefix(project.Self.Key, strings.TrimSpace(projectID)+codeChatSideMarker) {
					chatKey = project.Self.Key
				}
				if chatKey == "" {
					isolated = true
				}
			}
			job, err := api.projectActions.CreateProjectSchedule(ctx, userID, profileID, projectID, productschedule.Schedule{
				Name: strings.TrimSpace(name), Messages: messages, CronExpression: strings.TrimSpace(cronExpression), RunAt: runAt, Timezone: strings.TrimSpace(timezone), Enabled: enabled, Isolated: isolated, New: destinationSetting.New, ChatKey: chatKey,
			})
			if err != nil {
				return "", err
			}
			runsWorkspace, _ := api.projectActions.RunsWorkspace(ctx, job)
			encoded, err := json.MarshalIndent(withScheduleStatusText(ctx, api.projectActions.jobResponse(job, runsWorkspace)), "", "  ")
			return string(encoded), err
		}); err != nil {
			return err
		}
		if err := register("update_project_schedule", "Update a project message schedule. Call list_project_schedules first and use its exact id.", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id": map[string]interface{}{"type": "string"}, "name": map[string]interface{}{"type": "string"}, "message": map[string]interface{}{"type": "string"},
				"messages":        map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Replace all of the schedule's messages, sent in order each after the previous turn finishes."},
				"cron_expression": map[string]interface{}{"type": "string"}, "timezone": map[string]interface{}{"type": "string"},
				"in_minutes": map[string]interface{}{"type": "integer", "minimum": 1, "maximum": oneTimeMaxMinutes, "description": "Make it one-time: run once this many minutes from now. Replaces the recurring timing."},
				"run_at":     map[string]interface{}{"type": "string", "description": "Make it one-time: run once at this RFC3339 moment. Replaces the recurring timing."}, "enabled": map[string]interface{}{"type": "boolean"},
				"run_destination": map[string]interface{}{"type": "string", "enum": messageScheduleDestinationEnum(), "description": messageScheduleDestinationHelp},
				"chat_id":         map[string]interface{}{"type": "string", "description": "Move the schedule to this tab of the project (a chat_id from the project's chat list). It runs there until moved again; use run_destination isolated for its own chat."},
			},
			"required": []string{"id"},
		}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			id, _ := args["id"].(string)
			runAt, runAtErr := oneTimeRunAt(args, time.Now())
			if runAtErr != nil {
				return "", runAtErr
			}
			var requestedDestination *runDestinationSetting
			if value, ok := args["run_destination"].(string); ok {
				destination, destinationErr := parseRunDestination(value)
				if destinationErr != nil {
					return "", destinationErr
				}
				requestedDestination = &destination
			}
			var requestedChatKey *string
			if value, ok := args["chat_id"].(string); ok {
				key, chatErr := projectScheduleChatKey(ctx, userID, profileID, projectID, value)
				if chatErr != nil {
					return "", chatErr
				}
				requestedChatKey = &key
			}
			if requestedChatKey != nil && *requestedChatKey == "" && (requestedDestination == nil || !requestedDestination.Isolated) && isProjectProfileID(profileID) {
				return "", fmt.Errorf("%s", scheduleChooseAgentMessage)
			}
			job, err := api.projectActions.UpdateProjectSchedule(ctx, userID, resolveID(id), func(schedule *productschedule.Schedule) {
				if requestedChatKey != nil {
					schedule.ChatKey = *requestedChatKey
					if *requestedChatKey != "" {
						schedule.Isolated, schedule.New = false, false
					}
				}
				if value, ok := args["name"].(string); ok && strings.TrimSpace(value) != "" {
					schedule.Name = strings.TrimSpace(value)
				}
				if messages := scheduleToolMessages(args); len(messages) > 0 {
					schedule.Messages = messages
				}
				if value, ok := args["cron_expression"].(string); ok && strings.TrimSpace(value) != "" {
					schedule.CronExpression, schedule.CadenceHours, schedule.RunAt = strings.TrimSpace(value), 0, ""
				}
				if runAt != "" {
					schedule.RunAt, schedule.CronExpression, schedule.CadenceHours = runAt, "", 0
				}
				if value, ok := args["timezone"].(string); ok && strings.TrimSpace(value) != "" {
					schedule.Timezone = strings.TrimSpace(value)
				}
				if value, ok := args["enabled"].(bool); ok {
					schedule.Enabled = value
				}
				if requestedDestination != nil {
					requestedDestination.apply(schedule)
				}
			})
			if err != nil {
				return "", err
			}
			runsWorkspace, _ := api.projectActions.RunsWorkspace(ctx, job)
			encoded, err := json.MarshalIndent(withScheduleStatusText(ctx, api.projectActions.jobResponse(job, runsWorkspace)), "", "  ")
			return string(encoded), err
		}); err != nil {
			return err
		}
		if err := register("delete_project_schedule", "Delete a project schedule. Call list_project_schedules first and use its exact id.", map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"id": map[string]interface{}{"type": "string"}}, "required": []string{"id"},
		}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			id, _ := args["id"].(string)
			if err := api.projectActions.DeleteProjectSchedule(ctx, userID, resolveID(id)); err != nil {
				return "", err
			}
			return "Schedule deleted.", nil
		}); err != nil {
			return err
		}
	}
	if !readOnly {
		if err := register("trigger_project_schedule", "Run a project schedule now. Call list_project_schedules first and use its exact id.", map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"id": map[string]interface{}{"type": "string"}}, "required": []string{"id"},
		}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			id, _ := args["id"].(string)
			sessionID, err := api.projectActions.Trigger(ctx, userID, resolveID(id))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Schedule started in session %s.", sessionID), nil
		}); err != nil {
			return err
		}
	}

	if err := register("list_project_triggers", "List this project's chat webhooks (authenticated HTTP URLs that deliver directly into a project chat tab or new chat per delivery). This chat is already bound to its project.", map[string]interface{}{
		"type": "object", "properties": map[string]interface{}{},
	}, func(ctx context.Context, _ map[string]interface{}) (string, error) {
		entries, err := api.projectActions.projectWebhookConfigs(ctx, listUserID, profileID, projectID)
		if err != nil {
			return "", err
		}
		out := make([]productWebhookResponse, 0, len(entries))
		for _, entry := range entries {
			if entry.IsInternal() {
				continue
			}
			out = append(out, productWebhookDTO(entry))
		}
		encoded, err := json.MarshalIndent(map[string]interface{}{"webhooks": out}, "", "  ")
		return string(encoded), err
	}); err != nil {
		return err
	}

	if !readOnly {
		parseEventFilter := func(raw interface{}) []string {
			switch v := raw.(type) {
			case []interface{}:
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
		if err := register("create_project_trigger", "Create an authenticated HTTP webhook that delivers directly into a project chat (chosen chat tab with FIFO queue, or a new chat per delivery — never a hidden isolated session). Returns the webhook URL and one-time secret.", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"name":            map[string]interface{}{"type": "string"},
				"message":         map[string]interface{}{"type": "string", "description": "Instruction sent to the chat with each delivery's payload file."},
				"auth_mode":       map[string]interface{}{"type": "string", "enum": []string{"bearer", "github"}},
				"run_destination": map[string]interface{}{"type": "string", "enum": []string{"chat", "new"}, "description": "chat (default): deliver into the chosen chat tab (FIFO queue); new: open a new chat tab per delivery."},
				"chat_id":         map[string]interface{}{"type": "string", "description": "With run_destination=chat: target chat tab id (or 'main' for the default chat). Omit to use the default/Main chat."},
				"event_filter":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Optional list of X-GitHub-Event / X-Webhook-Event names to accept (e.g. ['pull_request']). Non-matching events return 200 ignored without waking the chat."},
				"enabled":         map[string]interface{}{"type": "boolean"},
			},
			"required": []string{"name", "message"},
		}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			name, _ := args["name"].(string)
			message, _ := args["message"].(string)
			authMode, _ := args["auth_mode"].(string)
			dest, _ := args["run_destination"].(string)
			chatID, _ := args["chat_id"].(string)
			enabled, hasEnabled := args["enabled"].(bool)
			if !hasEnabled {
				enabled = true
			}
			response, _, err := api.projectActions.saveProductWebhookConfig(ctx, userID, productWebhookRequest{
				ProfileID: profileID, ProjectID: projectID, Name: name, Message: message,
				Enabled: enabled, AuthMode: authMode, RunDestination: dest, ChatID: chatID,
				EventFilter: parseEventFilter(args["event_filter"]),
			}, "")
			if err != nil {
				return "", err
			}
			encoded, err := json.MarshalIndent(response, "", "  ")
			return string(encoded), err
		}); err != nil {
			return err
		}
		if err := register("update_project_trigger", "Update a project chat webhook (name, message, enabled, auth_mode, run_destination, chat_id, event_filter, or rotate_secret). Call list_project_triggers first to get its exact id.", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id":              map[string]interface{}{"type": "string"},
				"name":            map[string]interface{}{"type": "string"},
				"message":         map[string]interface{}{"type": "string"},
				"auth_mode":       map[string]interface{}{"type": "string", "enum": []string{"bearer", "github"}},
				"run_destination": map[string]interface{}{"type": "string", "enum": []string{"chat", "new"}},
				"chat_id":         map[string]interface{}{"type": "string"},
				"event_filter":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"enabled":         map[string]interface{}{"type": "boolean"},
				"rotate_secret":   map[string]interface{}{"type": "boolean"},
			},
			"required": []string{"id"},
		}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			id, _ := args["id"].(string)
			entries, err := api.projectActions.projectWebhookConfigs(ctx, userID, profileID, projectID)
			if err != nil {
				return "", err
			}
			var current *productWebhookTrigger
			for i := range entries {
				if entries[i].ID == id && !entries[i].IsInternal() {
					current = &entries[i]
					break
				}
			}
			if current == nil {
				return "", fmt.Errorf("webhook not found")
			}
			req := productWebhookRequest{
				ProfileID: profileID, ProjectID: projectID,
				Name: current.Name, Message: current.Message, Enabled: current.Enabled,
				RunDestination: current.RunDestination,
			}
			if current.Webhook != nil {
				req.AuthMode = current.Webhook.AuthMode
			}
			if v, ok := args["name"].(string); ok && strings.TrimSpace(v) != "" {
				req.Name = v
			}
			if v, ok := args["message"].(string); ok && strings.TrimSpace(v) != "" {
				req.Message = v
			}
			if v, ok := args["auth_mode"].(string); ok && strings.TrimSpace(v) != "" {
				req.AuthMode = v
			}
			if v, ok := args["run_destination"].(string); ok && strings.TrimSpace(v) != "" {
				req.RunDestination = v
			}
			if v, ok := args["chat_id"].(string); ok {
				req.ChatID = v
			}
			if v, ok := args["enabled"].(bool); ok {
				req.Enabled = v
			}
			if v, ok := args["rotate_secret"].(bool); ok {
				req.RotateSecret = v
			}
			if _, hasFilter := args["event_filter"]; hasFilter {
				req.EventFilter = parseEventFilter(args["event_filter"])
				if req.EventFilter == nil {
					req.EventFilter = []string{}
				}
			}
			response, _, err := api.projectActions.saveProductWebhookConfig(ctx, userID, req, current.ID)
			if err != nil {
				return "", err
			}
			encoded, err := json.MarshalIndent(response, "", "  ")
			return string(encoded), err
		}); err != nil {
			return err
		}
		if err := register("delete_project_trigger", "Delete a project chat webhook by id.", map[string]interface{}{
			"type": "object", "properties": map[string]interface{}{"id": map[string]interface{}{"type": "string"}}, "required": []string{"id"},
		}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			id, _ := args["id"].(string)
			entries, err := api.projectActions.projectWebhookConfigs(ctx, userID, profileID, projectID)
			if err != nil {
				return "", err
			}
			found := false
			for _, entry := range entries {
				if entry.ID == id && !entry.IsInternal() {
					found = true
					break
				}
			}
			if !found {
				return "", fmt.Errorf("webhook not found")
			}
			if err := api.projectActions.deleteProductWebhookConfig(ctx, userID, profileID, projectID, id); err != nil {
				return "", err
			}
			return "Webhook deleted.", nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// oneTimeMaxMinutes is the longest in_minutes a one-time schedule accepts (a year).
const oneTimeMaxMinutes = 365 * 24 * 60

// oneTimeRunAt turns the tool's in_minutes / run_at arguments into the RFC3339 instant stored on a
// one-time schedule. It returns "" when neither is given. A moment in the past is refused: the
// scheduler would run it at once, which is never what "check this later" means.
func oneTimeRunAt(args map[string]interface{}, now time.Time) (string, error) {
	runAt, _ := args["run_at"].(string)
	runAt = strings.TrimSpace(runAt)
	minutes, hasMinutes := 0, false
	switch value := args["in_minutes"].(type) {
	case float64:
		minutes, hasMinutes = int(value), true
	case int:
		minutes, hasMinutes = value, true
	}
	if runAt != "" && hasMinutes {
		return "", fmt.Errorf("give either in_minutes or run_at, not both")
	}
	if hasMinutes {
		if minutes < 1 || minutes > oneTimeMaxMinutes {
			return "", fmt.Errorf("in_minutes must be between 1 and %d", oneTimeMaxMinutes)
		}
		return now.Add(time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339), nil
	}
	if runAt == "" {
		return "", nil
	}
	at, err := productschedule.Schedule{RunAt: runAt}.RunAtTime()
	if err != nil {
		return "", err
	}
	if !at.After(now) {
		return "", fmt.Errorf("run_at %s is not in the future", runAt)
	}
	return at.UTC().Format(time.RFC3339), nil
}

// PLAT-746: the Schedules panel includes workflow timers inside a Crew.
// Chat must list the same owner-filtered, workspace-scoped rows rather than
// only the Crew message schedules in ProjectActionDispatcher.
func (api *StreamingAPI) chatProjectScheduleRows(ctx context.Context, user, root string) ([]ScheduledJobResponse, error) {
	if api.scheduler == nil {
		return nil, fmt.Errorf("the scheduler is unavailable")
	}
	r := httptest.NewRequest(http.MethodGet, "/api/scheduler/jobs", nil).WithContext(internalBotRequestContext(ctx, user))
	status, body := scheduleHandler(r, listScheduledJobsHandler(api.scheduler), http.MethodGet, "/api/scheduler/jobs", nil,
		url.Values{"entity_type": {"product"}, "workspace_path": {root}, "limit": {"1000"}}, nil)
	if status >= 400 {
		return nil, fmt.Errorf("could not list this project's schedules: %s", strings.TrimSpace(string(body)))
	}
	var page struct {
		Jobs []ScheduledJobResponse `json:"jobs"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, err
	}
	out := make([]ScheduledJobResponse, 0, len(page.Jobs))
	for _, job := range page.Jobs {
		if job.ScheduleType != "webhook" && job.Kind != "condition" {
			out = append(out, job)
		}
	}
	return out, nil
}

// scheduleToolMessages reads a schedule's instructions: messages (several, in order) or
// the single message. Blank entries are dropped.
func scheduleToolMessages(args map[string]interface{}) []string {
	var out []string
	if list, ok := args["messages"].([]interface{}); ok {
		for _, item := range list {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, strings.TrimSpace(text))
			}
		}
	}
	if len(out) == 0 {
		if text, ok := args["message"].(string); ok && strings.TrimSpace(text) != "" {
			out = []string{strings.TrimSpace(text)}
		}
	}
	return out
}
