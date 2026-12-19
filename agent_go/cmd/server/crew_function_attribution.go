package server

import (
	"strings"
	"sync"
)

// functionRunAttribution records who is acting and who requested/approved one
// published Function run so the function's run logs and every outward action
// (Vault MCP calls, AgentBridge messages) carry uniform attribution without
// logging inputs, secret values, or chat text (#9151).
type functionRunAttribution struct {
	CallID      string
	ProjectID   string
	Function    string
	Actor       string
	RequestedBy string
	ApprovedBy  string
}

var functionSessionAttributions = struct {
	sync.RWMutex
	bySession map[string]functionRunAttribution
}{bySession: map[string]functionRunAttribution{}}

func crewFunctionActorLabel(targetID, fnName string) string {
	targetID = strings.TrimSpace(targetID)
	fnName = strings.TrimSpace(fnName)
	switch {
	case targetID != "" && fnName != "":
		return "ai_teammate:" + targetID + "/" + fnName
	case targetID != "":
		return "ai_teammate:" + targetID
	case fnName != "":
		return "ai_teammate:" + fnName
	default:
		return "ai_teammate"
	}
}

func attributionPersonLogLabel(userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return "none"
	}
	return logUsernameForUserID(userID)
}

func attributionForCrewFunctionCall(call *crewFunctionCall) functionRunAttribution {
	if call == nil {
		return functionRunAttribution{}
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	actor := strings.TrimSpace(call.Actor)
	if actor == "" {
		actor = crewFunctionActorLabel(call.TargetID, call.Function)
	}
	requestedBy := firstNonEmptyTrimmed(call.RequestedBy, call.UserID)
	return functionRunAttribution{
		CallID:      call.ID,
		ProjectID:   call.TargetID,
		Function:    call.Function,
		Actor:       actor,
		RequestedBy: requestedBy,
		ApprovedBy:  strings.TrimSpace(call.ApprovedBy),
	}
}

func registerFunctionSessionAttribution(sessionID string, call *crewFunctionCall) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || call == nil {
		return
	}
	attr := attributionForCrewFunctionCall(call)
	functionSessionAttributions.Lock()
	functionSessionAttributions.bySession[sessionID] = attr
	functionSessionAttributions.Unlock()
}

func clearFunctionSessionAttribution(sessionID, callID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	functionSessionAttributions.Lock()
	if cur, ok := functionSessionAttributions.bySession[sessionID]; ok && (callID == "" || cur.CallID == callID) {
		delete(functionSessionAttributions.bySession, sessionID)
	}
	functionSessionAttributions.Unlock()
}

func functionSessionAttribution(sessionID string) (functionRunAttribution, bool) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return functionRunAttribution{}, false
	}
	functionSessionAttributions.RLock()
	attr, ok := functionSessionAttributions.bySession[sessionID]
	functionSessionAttributions.RUnlock()
	return attr, ok
}

func logFunctionRunEvent(call *crewFunctionCall, outcome, reason string) {
	if call == nil {
		return
	}
	attr := attributionForCrewFunctionCall(call)
	kv := []any{
		"outcome", outcome,
		"call", attr.CallID,
		"project", attr.ProjectID,
		"function", attr.Function,
		"actor", attr.Actor,
		"requested_by", attributionPersonLogLabel(attr.RequestedBy),
		"approved_by", attributionPersonLogLabel(attr.ApprovedBy),
	}
	if strings.TrimSpace(reason) != "" {
		kv = append(kv, "reason", strings.TrimSpace(reason))
	}
	logOnlineAgent("function_run", kv...)
}

func logFunctionOutwardAction(sessionID, kind, target string, explicit *functionRunAttribution) {
	var attr functionRunAttribution
	if explicit != nil && (explicit.CallID != "" || explicit.Actor != "" || explicit.RequestedBy != "") {
		attr = *explicit
	} else if found, ok := functionSessionAttribution(sessionID); ok {
		attr = found
	} else {
		return
	}
	kv := []any{
		"kind", kind,
		"target", target,
		"session", strings.TrimSpace(sessionID),
		"call", attr.CallID,
		"project", attr.ProjectID,
		"function", attr.Function,
		"actor", attr.Actor,
		"requested_by", attributionPersonLogLabel(attr.RequestedBy),
		"approved_by", attributionPersonLogLabel(attr.ApprovedBy),
	}
	logOnlineAgent("outward_action", kv...)
}
