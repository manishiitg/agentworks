package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	workflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// Resolve the target from private executable/ownership records, at save and
// again at execution. A schedule cannot select another Crew's source or owner.
func crewTimerWorkflowContext(ctx context.Context, crewRoot, crewID, owner string, timer productschedule.Schedule) (*ScheduleContext, error) {
	binding, err := findCrewExecutableByID(timer.WorkflowID)
	if err != nil {
		return nil, err
	}
	if binding == nil || binding.CrewID != crewID || binding.CrewRoot != canonicalCrewWorkspaceRoot(crewRoot) || binding.Kind != "script" {
		return nil, fmt.Errorf("Choose a saved Python workflow from this project. Convert an old workflow before scheduling it.")
	}
	currentOwner, found := crewProjectOwnerID(binding.CrewRoot)
	if !found || owner == "" || currentOwner != owner {
		return nil, fmt.Errorf("This workflow must run as its current project owner. Ask that owner to save the schedule.")
	}
	manifest, found, err := crewScriptManifest(ctx, binding)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("Choose a saved workflow from this project.")
	}
	// A timer names its agent by id or runs in its own chat (#4046); the project key is no stand-in for Main.
	chat := ""
	if strings.HasPrefix(timer.ChatKey, crewID+codeChatSideMarker) {
		chat = strings.TrimPrefix(timer.ChatKey, crewID+codeChatSideMarker)
	}
	// A timer whose agent was removed runs in its own chat, as the removal preview says (#4046);
	// checking the removed tab here failed every run instead.
	if chat != "" && !projectChatExists(ctx, owner, "work", crewID, timer.ChatKey) {
		scheduleLogf("[CREW_TIMER_WORKFLOW] event=own_chat project=%s schedule=%s workflow=%s reason=agent_removed chat=%s", crewID, timer.ID, timer.WorkflowID, chat)
		chat = ""
	}
	sctx := buildScheduleContext(binding.Root, manifest, WorkflowSchedule{ID: timer.ID, Name: timer.Name, Enabled: timer.Enabled,
		InputPreset: timer.InputPreset, Inputs: timer.Inputs, RouteSelections: timer.RouteSelections, ChatID: chat, Mode: "workshop", WorkshopMode: "run",
		KeepAwake: timer.KeepAwake, KeepAwakeOnBattery: timer.KeepAwakeOnBattery})
	if timer.Enabled {
		definitions, err := readWorkflowInputDefinitions(ctx, binding.Root)
		if err != nil {
			return nil, err
		}
		values, err := workflow.ResolveWorkflowInputs(definitions, timer.InputPreset, timer.Inputs)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errScriptTimerInputs, err)
		}
		if err := workflow.ValidateWorkflowLaunchInputs(definitions, values); err != nil {
			return nil, fmt.Errorf("%w: %w", errScriptTimerInputs, err)
		}
		if err := validateExecutableSchedule(ctx, sctx); err != nil {
			return nil, err
		}
	}
	return sctx, nil
}

// The dispatcher already owns the Crew chat turn and the one ledger run.
// Launch saved Python directly and append ordinary durable chat receipts.
func (s *ProjectActionDispatcher) executeCrewWorkflowTimer(ctx context.Context, job productScheduleJob, sctx *ScheduleContext, conversation ProductConversationRecord, runsWorkspace, runID, trigger string) (answer string, runErr error) {
	scheduler := s.api.scheduler
	folder, err := allocateImmutableRunFolder(sctx.WorkspacePath, runID, "schedule", ".schedule-run-id")
	if err != nil {
		return "", err
	}
	if err := UpdateScheduleRun(ctx, runsWorkspace, runID, "running", "", nil, folder, conversation.SessionID); err != nil {
		return "", err
	}
	if scheduler == nil {
		return "", fmt.Errorf("project timer run ledger is unavailable")
	}
	scheduler.stateStoreMu.RLock()
	store := scheduler.stateStore
	if store == nil {
		scheduler.stateStoreMu.RUnlock()
		scheduleLogf("[CREW_TIMER] event=assign_run_folder_skipped crew=%s schedule=%s run=%s reason=state_store_closed", job.ProjectID, job.Schedule.ID, runID)
		return "", fmt.Errorf("project timer run ledger is unavailable")
	}
	err = store.AssignRunFolder(ctx, runID, folder)
	scheduler.stateStoreMu.RUnlock()
	if err != nil {
		return "", err
	}
	sctx.TriggerSource = trigger
	sctx.OriginSessionID, sctx.ChatDestinationSessionID = conversation.SessionID, conversation.SessionID
	startedAt := time.Now()
	if err := scheduler.appendCrewAutomationReceipt(ctx, sctx, &conversation, runID, "started", "", crewAutomationReceiptMeta{RunFolder: folder, StartedAt: startedAt}); err != nil {
		return "", err
	}
	defer desktopKeepAwake.holdRun(runID, sctx.Schedule)()
	defer func() {
		status := "completed"
		detail := fmt.Sprintf("Run files: `%s/runs/%s`", sctx.WorkspacePath, folder)
		reason := ""
		if runErr != nil {
			status = "failed"
			reason = runErr.Error()
			detail = runErr.Error() + "\n\n" + detail
		}
		if errors.Is(runErr, context.Canceled) {
			status = "stopped"
		}
		runProblems.noteOutcome(job, status, folder, reason)
		if err := scheduler.appendCrewAutomationReceipt(context.WithoutCancel(ctx), sctx, &conversation, runID, status, detail, crewAutomationReceiptMeta{RunFolder: folder, Error: reason, StartedAt: startedAt}); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("chat result delivery: %w", err))
		}
	}()
	sessionID := scheduler.newScheduleSessionID(sctx)
	if err := scheduler.startCrewScriptInvocation(ctx, sctx, runID, sessionID, folder, &job); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	return fmt.Sprintf("%s completed. Run files: `%s/runs/%s`", job.Schedule.Name, sctx.WorkspacePath, folder), nil
}
