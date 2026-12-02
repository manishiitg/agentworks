package step_based_workflow

import (
	"context"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	mcpexecutor "github.com/manishiitg/mcpagent/executor"
)

// PlanMutationContext attaches a server-owned read receipt to each native mutation.
// It never serializes a whole conversation.
var PlanMutationContext func(context.Context, map[string]interface{}) context.Context

type planChangeOriginContextKey struct{}

type PlanChangeOrigin struct {
	Type         string   `json:"type"`
	AgentName    string   `json:"agent_name,omitempty"`
	SessionID    string   `json:"session_id,omitempty"`
	UserID       string   `json:"user_id,omitempty"`
	Username     string   `json:"username,omitempty"`
	OperationID  string   `json:"operation_id,omitempty"`
	ViaToken     string   `json:"via_token,omitempty"`
	IssueIDs     []string `json:"issue_ids,omitempty"`
	FixAttemptID string   `json:"fix_attempt_id,omitempty"`
	HumanInputID string   `json:"human_input_id,omitempty"`
}

// WithWorkflowSettingsOrigin attributes a change (a typed settings save, a
// knowledge base edit, a team source edit) to its trusted authenticated actor.
// Every workflow change log entry must say who made it; an empty userID leaves
// the context unchanged so a system write is never attributed to nobody-as-user.
func WithWorkflowSettingsOrigin(ctx context.Context, userID, username string) context.Context {
	userID, username = strings.TrimSpace(userID), strings.TrimSpace(username)
	if userID == "" {
		return ctx
	}
	origin, _ := ctx.Value(planChangeOriginContextKey{}).(PlanChangeOrigin)
	if origin.UserID != userID {
		origin.Username = ""
	}
	origin.UserID = userID
	if username != "" {
		origin.Username = username
	}
	if origin.Type == "" || origin.Type == "other" {
		origin.Type = "user_action"
	}
	return context.WithValue(ctx, planChangeOriginContextKey{}, origin)
}

func planChangeOriginFromContext(ctx context.Context, workspacePath string) PlanChangeOrigin {
	origin, _ := ctx.Value(planChangeOriginContextKey{}).(PlanChangeOrigin)
	if strings.TrimSpace(origin.Type) == "" {
		origin.Type = "other"
	}
	if origin.UserID == "" {
		if userID, _ := ctx.Value(common.UserIDKey).(string); strings.TrimSpace(userID) != "" {
			origin.UserID = strings.TrimSpace(userID)
			if username, _ := ctx.Value(common.UsernameKey).(string); strings.TrimSpace(username) != "" && strings.TrimSpace(username) != "-" {
				origin.Username = strings.TrimSpace(username)
			}
		}
	}
	if origin.SessionID == "" {
		origin.SessionID = strings.TrimSpace(mcpexecutor.SessionIDFromContext(ctx))
	}

	return origin
}
