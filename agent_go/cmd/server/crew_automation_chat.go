package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	storeEvents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	workflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	agentEvents "github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

var errScriptTimerInputs = fmt.Errorf("script timer inputs are incomplete")

// Saved work retains its own run identity; the chat is its durable destination,
// never a replacement for a workflow checkpoint or a provider session handle.
func validateExecutableSchedule(ctx context.Context, sctx *ScheduleContext) error {

	if sctx.Schedule.GroupNames != nil {
		return fmt.Errorf(retiredWorkflowGroupsMessage)
	}
	if sctx.Schedule.InputPreset != "" || len(sctx.Schedule.Inputs) > 0 {
		if _, err := resolveWorkflowInvocationInputs(ctx, sctx.WorkspacePath, sctx.Schedule.InputPreset, sctx.Schedule.Inputs); err != nil {
			return err
		}
	}

	if sctx.CrewExecutable == nil {
		return nil
	}
	owner, ok := crewProjectOwnerID(sctx.CrewExecutable.CrewRoot)
	if !ok || owner == "" || sctx.OwnerUserID != owner || directoryUserIsDisabled(&UserClaims{UserID: owner}) {
		return fmt.Errorf("this project's execution owner is unavailable")
	}
	chat := strings.TrimSpace(sctx.Schedule.ChatID)
	if chat == "" {
		return nil
	}
	_, err := projectScheduleChatKey(ctx, owner, "work", sctx.CrewExecutable.CrewID, chat)
	return err
}

func prepareCrewExecutableSchedules(ctx context.Context, root string, manifest *WorkflowManifest) error {
	binding, err := findCrewExecutable(root)
	if err != nil {
		return err
	}
	if binding == nil {
		return nil
	}
	manifest.crewExecutable = binding
	for i := range manifest.Schedules {
		schedule := &manifest.Schedules[i]
		if owner := workflowExecutionOwnerUserID(manifest); schedule.RunAs != "" && schedule.RunAs != owner {
			return fmt.Errorf("automation must run as its project owner")
		}
		// Script timers execute Python directly: no agent can fill missing inputs.
		// Pausing stays possible; webhook/function caller values arrive later.
		if binding.Kind == "script" && schedule.Enabled && schedule.ScheduleType != "webhook" {
			definitions, err := readWorkflowInputDefinitions(ctx, root)
			if err != nil {
				return fmt.Errorf("%w: %w", errScriptTimerInputs, err)
			}
			values, err := workflow.ResolveWorkflowInputs(definitions, schedule.InputPreset, schedule.Inputs)
			if err != nil {
				return fmt.Errorf("%w: %w", errScriptTimerInputs, err)
			}
			if err := workflow.ValidateWorkflowLaunchInputs(definitions, values); err != nil {
				return fmt.Errorf("%w: %w", errScriptTimerInputs, err)
			}
		}
		// Pausing must remain possible after the destination chat was closed.
		// Admission validates the destination again before any actual execution.
		if !schedule.Enabled {
			continue
		}
		if err := validateExecutableSchedule(ctx, buildScheduleContext(root, manifest, *schedule)); err != nil {
			return err
		}
	}
	return nil
}

func (s *SchedulerService) openCrewAutomationChat(ctx context.Context, sctx *ScheduleContext) (*ProductConversationRecord, error) {
	if sctx.CrewExecutable == nil || strings.TrimSpace(sctx.Schedule.ChatID) == "" {
		return nil, nil
	}
	if s.api == nil || s.api.projectActions == nil || s.api.projectActions.registry == nil {
		return nil, fmt.Errorf("Project chats are unavailable")
	}
	profile, err := s.api.projectActions.registry.Resolve("work", 0, sctx.OwnerUserID)
	if err != nil {
		return nil, err
	}
	key, err := projectScheduleChatKey(ctx, sctx.OwnerUserID, "work", sctx.CrewExecutable.CrewID, sctx.Schedule.ChatID)
	if err != nil {
		return nil, err
	}
	binding, err := resolveProductConversationBinding(ctx, sctx.OwnerUserID, profile, key)
	if err != nil {
		return nil, err
	}
	if canonicalCrewWorkspaceRoot(binding.WorkspacePath) != sctx.CrewExecutable.CrewRoot {
		return nil, fmt.Errorf("automation chat belongs to another project")
	}
	record, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, sctx.OwnerUserID, profile, binding, "")
	if err != nil {
		return nil, err
	}
	return &record, nil
}

type crewAutomationReceiptMeta struct {
	RunFolder string
	Error     string
	StartedAt time.Time
}

func automationTriggerKind(sctx *ScheduleContext) string {
	if sctx != nil && (sctx.WebhookInput != nil || strings.EqualFold(strings.TrimSpace(sctx.Schedule.ScheduleType), "webhook")) {
		return "webhook"
	}
	return "schedule"
}

func buildCrewAutomationMetadata(sctx *ScheduleContext, runID, status string, now time.Time, meta crewAutomationReceiptMeta) map[string]interface{} {
	info := map[string]interface{}{
		"run_id":       runID,
		"workflow_id":  sctx.WorkflowID,
		"trigger_id":   sctx.Schedule.ID,
		"trigger_name": sctx.Schedule.Name,
		"trigger_kind": automationTriggerKind(sctx),
		"status":       status,
	}
	if sctx.CrewExecutable != nil && strings.TrimSpace(sctx.CrewExecutable.CrewID) != "" {
		info["crew_id"] = strings.TrimSpace(sctx.CrewExecutable.CrewID)
	}
	if strings.TrimSpace(sctx.WorkspacePath) != "" {
		info["workspace_path"] = strings.TrimSpace(sctx.WorkspacePath)
	}
	if folder := strings.TrimSpace(meta.RunFolder); folder != "" {
		info["run_folder"] = folder
	}
	if errText := strings.TrimSpace(meta.Error); errText != "" {
		info["error"] = errText
	}
	if status == "started" {
		started := meta.StartedAt
		if started.IsZero() {
			started = now
		}
		info["started_at"] = started.UTC().Format(time.RFC3339)
	} else if status == "completed" || status == "failed" || status == "stopped" {
		info["completed_at"] = now.UTC().Format(time.RFC3339)
		if !meta.StartedAt.IsZero() {
			info["started_at"] = meta.StartedAt.UTC().Format(time.RFC3339)
			if durationMs := now.Sub(meta.StartedAt).Milliseconds(); durationMs >= 0 {
				info["duration_ms"] = durationMs
			}
		}
	}
	return info
}

// Append through the normal conversation journal. No agent call, transcript
// rewrite or client-side queue is needed for a script/program notification.
func (s *SchedulerService) appendCrewAutomationMessage(ctx context.Context, sctx *ScheduleContext, target *ProductConversationRecord, runID, status, detail string) error {
	return s.appendCrewAutomationReceipt(ctx, sctx, target, runID, status, detail, crewAutomationReceiptMeta{})
}

func (s *SchedulerService) appendCrewAutomationReceipt(ctx context.Context, sctx *ScheduleContext, target *ProductConversationRecord, runID, status, detail string, meta crewAutomationReceiptMeta) error {
	file, found, err := s.api.liveConversationPath(sctx.OwnerUserID, target.SessionID, target.WorkspacePath)
	if err != nil {
		return err
	}
	if !found {
		var ok bool
		file, ok = workProjectChatHistoryConversationPath(sctx.OwnerUserID, target.WorkspacePath, target.SessionID, time.Now())
		if !ok {
			return fmt.Errorf("automation chat history is unavailable")
		}
	}
	lock := chatConversationMutex(file)
	lock.Lock()
	defer lock.Unlock()
	raw, exists, err := readConversationTailFromWorkspace(ctx, file, 100)
	if err != nil {
		return err
	}
	record := map[string]interface{}{}
	if exists {
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			return err
		}
		if stringFromRecord(record, "user_id") != sctx.OwnerUserID || stringFromRecord(record, "session_id") != target.SessionID {
			return fmt.Errorf("automation chat history identity mismatch")
		}
	}
	receiptID := runID + ":" + status
	var previous []map[string]interface{}
	if data, ok := record["conversation_history"]; ok {
		encoded, _ := json.Marshal(data)
		_ = json.Unmarshal(encoded, &previous)
	}
	for _, message := range previous {
		if message["automation_receipt_id"] == receiptID {
			return s.appendCrewAutomationEvent(sctx, target, receiptID, message)
		}
	}
	role := llmtypes.ChatMessageTypeAI
	text := fmt.Sprintf("%s · %s", sctx.Schedule.Name, status)
	if detail != "" {
		text += "\n\n" + detail
	}
	message := llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	encoded, err := json.Marshal(message)
	if err != nil {
		return err
	}
	now := time.Now()
	var event map[string]interface{}
	_ = json.Unmarshal(encoded, &event)
	event["automation_receipt_id"] = receiptID
	event["automation"] = buildCrewAutomationMetadata(sctx, runID, status, now, meta)
	encoded, err = json.Marshal(event)
	if err != nil {
		return err
	}
	runtime := &ChatHistoryAgentRuntime{WorkspacePath: target.WorkspacePath}
	if !exists {
		record = map[string]interface{}{"session_id": target.SessionID, "user_id": sctx.OwnerUserID, "agent_mode": "agent_profile", "title": target.Title, "runtime": runtime, "conversation_history": []json.RawMessage{encoded}, "updated_at": now.Format(time.RFC3339Nano)}
		content, e := json.Marshal(record)
		if e != nil {
			return e
		}
		if e = writeRawFileToWorkspace(ctx, file, string(content)); e != nil {
			return e
		}
	} else {
		advanceChatConversationRevision(record)
		if err := appendConversationHistoryInWorkspace(ctx, file, []json.RawMessage{encoded}, map[string]interface{}{"updated_at": now.Format(time.RFC3339Nano), "revision": record["revision"]}); err != nil {
			return err
		}
	}
	total := len(previous) + 1
	if count, ok := record["history_total"].(float64); ok {
		total = int(count) + 1
	}
	if err := updatePersistedChatHistoryIndexWithCount(sctx.OwnerUserID, target.SessionID, "agent_profile", []llmtypes.MessageContent{message}, total, runtime, file, 0, now, nil); err != nil {
		return err
	}
	if err := s.appendCrewAutomationEvent(sctx, target, receiptID, event); err != nil {
		return err
	}
	log.Printf("[AUTOMATION_CHAT] event=receipt status=%s run=%s workflow=%s trigger=%s kind=%s run_folder=%s session=%s", status, runID, sctx.WorkflowID, sctx.Schedule.ID, automationTriggerKind(sctx), strings.TrimSpace(meta.RunFolder), target.SessionID)
	publishSessionsChanged()
	return nil
}

// Receipts are whole assistant messages, not foreground turns. Persist them in
// the canonical journal as well as the conversation JSON, with a stable ID so
// retrying an interrupted append cannot duplicate a result (PLAT-746-336).
func (s *SchedulerService) appendCrewAutomationEvent(sctx *ScheduleContext, target *ProductConversationRecord, receiptID string, message map[string]interface{}) error {
	if s.api.eventStore == nil {
		return fmt.Errorf("automation chat event journal is unavailable")
	}
	encoded, err := json.Marshal(message)
	if err != nil {
		return err
	}
	var display builderConversationMessage
	if err := json.Unmarshal(encoded, &display); err != nil {
		return err
	}
	now := time.Now()
	store := s.api.eventStore
	store.SetSessionOwner(target.SessionID, sctx.OwnerUserID)
	if err := store.SetSessionPersistenceClass(target.SessionID, storeEvents.SessionPersistenceInteractiveChat); err != nil {
		return err
	}
	return store.AddEventChecked(target.SessionID, storeEvents.Event{
		ID: "automation-receipt:" + receiptID, Type: "streaming_chunk", SessionID: target.SessionID, Timestamp: now,
		Data: agentEvents.NewAgentEvent(&agentEvents.StreamingChunkEvent{
			BaseEventData: agentEvents.BaseEventData{Timestamp: now, Metadata: map[string]interface{}{"automation": message["automation"]}},
			Source:        "transcript", Content: builderConversationMessageText(display),
		}),
	})
}

func crewExecutableChatChoices(manifest *WorkflowManifest) []ScheduleRunDestination {
	if manifest == nil || manifest.crewExecutable == nil {
		return nil
	}
	owner := workflowExecutionOwnerUserID(manifest)
	profile := "work"
	choices := projectRunDestinations(productScheduleJob{UserID: owner, Profile: agentprofiles.Profile{ID: profile}, ProjectID: manifest.crewExecutable.CrewID, WorkspacePath: manifest.crewExecutable.CrewRoot})
	out := []ScheduleRunDestination{}
	for _, choice := range choices {
		if choice.ID != "isolated" {
			out = append(out, choice)
		}
	}
	return out
}
