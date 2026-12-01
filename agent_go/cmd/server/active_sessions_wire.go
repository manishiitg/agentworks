package server

import "github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"

// activeSessionToWire projects the server's internal ActiveSessionInfo into the
// pure wire DTO exported by pkg/apicontract (omitting server-only fields like
// UserID, CostAttribution, TurnProvider, and LastWorkedAt).
func activeSessionToWire(s *ActiveSessionInfo) *apicontract.ActiveSession {
	if s == nil {
		return nil
	}
	return &apicontract.ActiveSession{
		SessionID:                   s.SessionID,
		ParentSessionID:             s.ParentSessionID,
		SessionKind:                 s.SessionKind,
		AgentMode:                   s.AgentMode,
		Status:                      s.Status,
		LastActivity:                s.LastActivity,
		CreatedAt:                   s.CreatedAt,
		Query:                       s.Query,
		Title:                       s.Title,
		LastLine:                    s.LastLine,
		WorkflowName:                s.WorkflowName,
		WorkflowLabel:               s.WorkflowLabel,
		WorkspacePath:               s.WorkspacePath,
		CrewProjectID:               s.CrewProjectID,
		PresetName:                  s.PresetName,
		PresetQueryID:               s.PresetQueryID,
		PhaseID:                     s.PhaseID,
		PhaseName:                   s.PhaseName,
		WorkshopMode:                s.WorkshopMode,
		BotPlatform:                 s.BotPlatform,
		TriggeredBy:                 s.TriggeredBy,
		TriggeredByLabel:            s.TriggeredByLabel,
		LLMGuidance:                 s.LLMGuidance,
		ChatsFolder:                 s.ChatsFolder,
		IsSyntheticTurn:             s.IsSyntheticTurn,
		HasRunningBackgroundAgents:  s.HasRunningBackgroundAgents,
		RunningBackgroundAgentCount: s.RunningBackgroundAgentCount,
		HasRetainedTmuxSession:      s.HasRetainedTmuxSession,
		CurrentExecutionName:        s.CurrentExecutionName,
		NeedsUserInput:              s.NeedsUserInput,
		WaitingEventType:            s.WaitingEventType,
		WaitingMessage:              s.WaitingMessage,
		WaitingSince:                s.WaitingSince,
		DisplayStatus:               apicontract.SessionDisplayStatusValue(s.DisplayStatus),
		CanSteer:                    s.CanSteer,
		TurnCount:                   s.TurnCount,
		TotalTokens:                 s.TotalTokens,
		CostUSD:                     s.CostUSD,
		GitBranch:                   s.GitBranch,
		TouchedFilesCount:           s.TouchedFilesCount,
		StuckReason:                 s.StuckReason,
		RuntimeState:                s.RuntimeState,
	}
}

func activeSessionsToWire(sessions []*ActiveSessionInfo) []*apicontract.ActiveSession {
	out := make([]*apicontract.ActiveSession, 0, len(sessions))
	for _, s := range sessions {
		if s == nil {
			continue
		}
		out = append(out, activeSessionToWire(s))
	}
	return out
}
