package server

import (
	"context"
	"fmt"
	"log"
	"strings"

	virtualtools "github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/virtual-tools"
)

// NotifyScript uses a server-known caller/destination, not a script-provided
// user or chat ID. Progress is appended through the existing conversation
// journal; it neither resumes an agent nor uses Slack/email destinations.
func (r *crewWorkflowResources) NotifyScript(ctx context.Context, workspace, sessionID, receiptID, text string) (string, error) {
	if r.crews == nil || r.crews.api == nil || r.crews.registry == nil {
		return "", nil // the caller still retains its progress in the helper log
	}
	binding, err := findCrewExecutable(workspace)
	if err != nil {
		return "", err
	}
	if binding == nil {
		return "", nil
	}
	owner, ok := crewProjectOwnerID(binding.CrewRoot)
	if !ok || directoryUserIsDisabled(&UserClaims{UserID: owner}) {
		return "", fmt.Errorf("this project's execution owner is unavailable")
	}
	manifest, found, err := ReadWorkflowManifest(ctx, workspace)
	if err != nil || !found {
		return "", fmt.Errorf("this automation is unavailable")
	}
	scheduler := r.crews.api.scheduler
	if scheduler == nil {
		scheduler = &SchedulerService{api: r.crews.api}
	}
	sctx := buildScheduleContext(workspace, manifest, WorkflowSchedule{Name: manifest.Label})

	caller, callerUser := sessionID, r.userID
	if parent := virtualtools.GetParentChat(sessionID); parent != nil {
		caller, callerUser = parent.SessionID, parent.UserID
	} else {
		scheduleOrigins.mu.RLock()
		origin := scheduleOrigins.originBySchedule[sessionID]
		scheduleOrigins.mu.RUnlock()
		if origin != "" {
			caller = origin
			if active, found := r.crews.api.getActiveSession(origin); found {
				callerUser = active.UserID
			}
		}
	}

	var target *ProductConversationRecord
	if caller != "" && callerUser != "" {
		claims := &UserClaims{UserID: callerUser}
		profile, err := r.crews.registry.Resolve("work", 0, callerUser)
		if err == nil && userAllowedProduct(claims, "work") && !directoryUserIsDisabled(claims) {
			crew, accessErr := resolveCrewProjectBinding(ctx, callerUser, profile, binding.CrewID, binding.CrewRoot)
			if accessErr == nil && canonicalCrewWorkspaceRoot(crew.Binding.WorkspacePath) == binding.CrewRoot {
				chats, err := defaultProductConversationRegistryStore().projectChats(ctx, callerUser, "work", binding.CrewID)
				if err != nil {
					return "", err
				}
				for _, chat := range chats {
					if chat.SessionID == caller && canonicalCrewWorkspaceRoot(chat.WorkspacePath) == binding.CrewRoot {
						copy := chat
						target = &copy
						sctx.OwnerUserID = callerUser
						break
					}
				}
			}
		}
	}
	// No originating agent means progress stays in the automation's run log.
	// A notification never creates Main or chooses another agent on its own.
	if target == nil || strings.TrimSpace(target.SessionID) == "" {
		log.Printf("[PYTHON_NOTIFY] event=kept_in_log workflow=%s crew=%s caller=%s reason=no_originating_chat", workspace, binding.CrewID, caller)
		return "", nil
	}
	if err := scheduler.appendCrewAutomationMessage(ctx, sctx, target, receiptID, "update", text); err != nil {
		log.Printf("[PYTHON_NOTIFY] event=failed workflow=%s crew=%s session=%s err=%v", workspace, binding.CrewID, target.SessionID, err)
		return "", err
	}
	log.Printf("[PYTHON_NOTIFY] event=delivered workflow=%s crew=%s session=%s receipt=%s", workspace, binding.CrewID, target.SessionID, receiptID)
	return target.SessionID, nil
}
