package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"
)

// Enrich only rows already admitted by the directory. No model, effort
// or Crew name is accepted from a tool argument. Unknown remote records stay
// unknown; the connection's remote directory is responsible for its projection.
func (api *StreamingAPI) annotateAgentRuntimeInfo(ctx context.Context, caller string, rows []map[string]interface{}) {
	api.annotateAgentRuntimeInfoFrom(ctx, caller, rows, func() map[string]reachableAgentRuntime {
		return api.reachableAgentRuntimeInfo(ctx, caller)
	})
}

// The panel already resolved its canonical audience in this request. Reuse that
// answer for labels instead of expanding every Team again. The output still
// only decorates supplied rows; it never adds an agent or changes admission.
func (api *StreamingAPI) annotateAgentRuntimeInfoFromReach(ctx context.Context, caller string, rows []map[string]interface{}, reaches []crewTeamReachableAgent) {
	api.annotateAgentRuntimeInfoFromReachWithTeam(ctx, caller, rows, reaches, nil)
}

func (api *StreamingAPI) annotateAgentRuntimeInfoFromReachWithTeam(ctx context.Context, caller string, rows []map[string]interface{}, reaches []crewTeamReachableAgent, knownTeam *crewTeam) {
	api.annotateAgentRuntimeInfoFromReachWithTeamOptions(ctx, caller, rows, reaches, knownTeam, nil, true)
}

// annotateAgentRuntimeInfoFromReachWithTeamLabelsOnly skips teamTask
// (crewTeamActivityPostsFor) for callers like crewTeamPanelRuntimeForTeam that
// only read static runtime labels (CLI/Engine/ModelID/ReasoningEffort) and
// discard current_task, and reuses the request-scoped directory source when
// present (#7142).
func (api *StreamingAPI) annotateAgentRuntimeInfoFromReachWithTeamLabelsOnly(ctx context.Context, caller string, rows []map[string]interface{}, reaches []crewTeamReachableAgent, knownTeam *crewTeam) {
	var preloaded *agentInfoDirectorySource
	if scope := crewTeamRequestScopeFrom(ctx, caller); scope != nil {
		if doc, err := scope.registryDoc(ctx, caller); err == nil {
			preloaded = &agentInfoDirectorySource{Document: doc}
		}
	}
	api.annotateAgentRuntimeInfoFromReachWithTeamOptions(ctx, caller, rows, reaches, knownTeam, preloaded, false)
}

func (api *StreamingAPI) annotateAgentRuntimeInfoFromReachWithTeamOptions(ctx context.Context, caller string, rows []map[string]interface{}, reaches []crewTeamReachableAgent, knownTeam *crewTeam, preloaded *agentInfoDirectorySource, includeTeamTask bool) {
	var loadTeam func(string) (crewTeam, error)
	if knownTeam != nil && knownTeam.ProjectID != "" {
		loadTeam = func(project string) (crewTeam, error) {
			if project == knownTeam.ProjectID {
				return *knownTeam, nil
			}
			return readCrewTeamCtx(ctx, project)
		}
	}
	api.annotateAgentRuntimeInfoWithOptions(ctx, caller, rows, preloaded, func() map[string]reachableAgentRuntime {
		return api.runtimeInfoForAdmittedReachWithTeam(ctx, reaches, knownTeam)
	}, loadTeam, includeTeamTask)
}

func (api *StreamingAPI) annotateAgentRuntimeInfoFrom(ctx context.Context, caller string, rows []map[string]interface{}, reach func() map[string]reachableAgentRuntime) {
	api.annotateAgentRuntimeInfoWithOptions(ctx, caller, rows, nil, reach, nil, true)
}

// annotateAgentRuntimeInfoWithSource reuses an already-loaded agentDirectorySource and
// request-scoped loadTeam helper when listAgentDirectory already fetched them (#6901).
func (api *StreamingAPI) annotateAgentRuntimeInfoWithSource(ctx context.Context, caller string, rows []map[string]interface{}, preloaded *agentInfoDirectorySource, reach func() map[string]reachableAgentRuntime, loadTeam func(string) (crewTeam, error)) {
	api.annotateAgentRuntimeInfoWithOptions(ctx, caller, rows, preloaded, reach, loadTeam, true)
}

func (api *StreamingAPI) annotateAgentRuntimeInfoWithOptions(ctx context.Context, caller string, rows []map[string]interface{}, preloaded *agentInfoDirectorySource, reach func() map[string]reachableAgentRuntime, loadTeam func(string) (crewTeam, error), includeTeamTask bool) {
	// Metadata is optional: an unavailable model catalog must not hide the
	// already-authorized directory or prevent people messaging an agent.
	if api.agentProfiles == nil && api.projectActions == nil {
		log.Printf("[AGENT_INFO] caller=%s action=skipped reason=model_catalog_unavailable", caller)
	}
	var (
		source agentInfoDirectorySource
		err    error
	)
	if preloaded != nil {
		source = *preloaded
	} else {
		source, err = api.agentDirectorySource(ctx, caller)
		if err != nil {
			log.Printf("[AGENT_INFO] caller=%s action=skipped reason=registry_unavailable detail=%s", caller, chatRegistryReadReason(err))
			return
		}
	}
	if loadTeam == nil {
		loadTeam = readCrewTeam
	}
	doc := source.Document
	byAddress := map[string]ProductConversationRecord{}
	for _, record := range doc.Entries {
		if record.ConversationID != "" {
			byAddress[desktopAppAgentName(desktopMachineID(), record.ConversationID)] = record
		}
	}
	reachable := reach()
	count := 0
	// #3666: what each agent is on now, read the way agent_status reads it, once per Team for the whole list.
	doing := map[string]map[string]crewTeamActivityPost{}
	teamTask := func(project, agentID string) string {
		posts, ok := doing[project]
		if !ok {
			posts = map[string]crewTeamActivityPost{}
			if team, err := loadTeam(project); err == nil {
				posts = crewTeamActivityPostsForCtx(ctx, team, caller).Doing
			}
			doing[project] = posts
		}
		if post, ok := posts[agentID]; ok {
			return crewTeamMessageLine(post.Line)
		}
		return ""
	}
	runtimeByRecord := map[string]*agentRuntimeInfo{}
	var annotate func(map[string]interface{})
	annotate = func(row map[string]interface{}) {
		// This is the caller's registry, never a guess based on a display name
		// or a conversation key received from another company's network.
		yours, _ := row["yours"].(bool)
		localFacts := false
		if yours {
			name, _ := row["agent_name"].(string)
			record, found := byAddress[name]
			if key, _ := row["chat_id"].(string); !found && key != "" {
				record, found = doc.Entries[productConversationRegistryEntryKey(crewProfileID, key)]
			}
			if found && record.ResourceID != "" {
				recKey := record.ProfileID + "\x00" + record.ConversationKey
				info, cachedInfo := runtimeByRecord[recKey]
				if !cachedInfo {
					identity := doc.Agents[productConversationRegistryEntryKey(record.ProfileID, record.ConversationKey)]
					info = api.runtimeInfoForRecord(ctx, caller, record, identity)
					runtimeByRecord[recKey] = info
				}
				projectAgentRuntimeInfo(row, info, true)
				// The host owns this exact current record: read its live turn,
				// not a network heartbeat or an older attachment snapshot.
				live := map[string]any{}
				projectAgentActivity(live, info.Activity, info.LastActiveAt)
				delete(row, "last_active_at")
				delete(row, "last_active_label")
				for field, value := range live {
					row[field] = value
				}
				delete(row, "activity_reason")
				row["activity_source"] = "local_chat"
				localFacts = true
				if info.Activity == "Working" || info.Activity == "Waiting for you" {
					row["online"], row["presence"], row["delivery_mode"] = true, "Wakes now", "live"
					if session, ok := api.getActiveSession(record.SessionID); ok && session != nil && session.UserID == caller {
						if task := crewTeamMessageLine(session.Title); task != "" {
							row["current_task"] = task
						}
					}
				}
				count++
			}
		}
		if id, _ := row["id"].(string); id != "" && !localFacts {
			if admitted, ok := reachable[id]; ok {
				row["online"] = admitted.Reach.Online
				for key, value := range admitted.Helper {
					row[key] = value
				}
				projectAgentRuntimeInfo(row, admitted.Info, true)
				activity := admitted.Info.Activity
				if activity == "" {
					activity = "Idle"
				}
				switch admitted.Reach.Activity {
				case "running":
					activity = "Working"
				case "waiting":
					activity = "Waiting for you"
				}
				projectAgentActivity(row, activity, admitted.Info.LastActiveAt)
				row["crew_name"] = admitted.Reach.TeamName
				if includeTeamTask {
					if task := teamTask(admitted.Reach.Team, admitted.Reach.ID); task != "" {
						row["current_task"] = task
					}
				}
				count++
			}
		}
		if children, ok := row["chats"].([]map[string]interface{}); ok {
			for _, child := range children {
				annotate(child)
			}
		}
	}
	for _, row := range rows {
		annotate(row)
	}
	// The agent list polls; log the batch only when it changes (log_on_change.go). Slow ones are in [API] slow. One caller
	// reads several lists (app menu, Team, directory) in the same second, including same-sized lists, so include the first
	// row's identity in the key to prevent alternating polls from logging every time.
	// Single-agent lookups (rows=1) differ only by which agent was read: one key per caller, or every agent opened
	// logged a line (~14/min on a busy server, all enriched=0).
	// A summary of a successful polled read: at most one line per caller every 10 minutes (log check 9 Dec: the
	// per-batch-size keys still wrote ~1.5 lines a minute per caller).
	logAtMostEvery("agent_activity|directory|"+caller, logOnChangeRepeat, "[AGENT_ACTIVITY] caller=%s action=batch source=directory rows=%d enriched=%d", caller, len(rows), count)
}

// Runtime facts are public to callers who already see the agent. Project
// organization is a separate, private projection, never a directory grant.
type agentRuntimeInfo struct {
	// Current physical tab existence, supplied only by the authenticated app backend.
	ChatOpen        bool              `json:"chat_open,omitempty"`
	TeamProject     string            `json:"team_project_id,omitempty"`
	TeamTab         string            `json:"team_tab,omitempty"`
	OwnerStatus     *agentOwnerStatus `json:"owner_status,omitempty"`
	Activity        string            `json:"activity,omitempty"`
	LastActiveAt    time.Time         `json:"last_active_at,omitempty"`
	CLI             string            `json:"cli,omitempty"`
	Engine          string            `json:"engine,omitempty"`
	ModelID         string            `json:"model_id,omitempty"`
	ReasoningEffort string            `json:"reasoning_effort,omitempty"`
	CrewID          string            `json:"crew_id,omitempty"`
	CrewName        string            `json:"crew_name,omitempty"`
}

func projectAgentRuntimeInfo(row map[string]interface{}, info *agentRuntimeInfo, internal bool) {
	if info == nil {
		return
	}
	row["cli"], row["engine"], row["model_id"], row["reasoning_effort"] = info.CLI, info.Engine, info.ModelID, info.ReasoningEffort
	if internal {
		row["crew_name"] = info.CrewName
		if info.CrewID != "" && stringField(row["crew_id"]) == "" {
			row["crew_id"] = info.CrewID
		}
	}
}

// This route is private app-backend registration, not the agent tool's register
// arguments. Keep the projection bounded and exclude all runtime options,
// account identifiers, file paths and credentials.
func decodeAppAgentRuntimeInfo(raw any) (*agentRuntimeInfo, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil || len(data) > 8192 {
		return nil, fmt.Errorf("agent runtime information is too large")
	}
	var info agentRuntimeInfo
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&info); err != nil {
		return nil, fmt.Errorf("agent runtime information is invalid")
	}
	for _, field := range []string{info.TeamProject, info.TeamTab, info.Activity, info.CLI, info.Engine, info.ModelID, info.ReasoningEffort, info.CrewID, info.CrewName} {
		if len(field) > 256 || strings.ContainsAny(field, "\r\n\x00") {
			return nil, fmt.Errorf("agent runtime information must contain short single-line values")
		}
	}
	if info.Activity != "" && info.Activity != "Working" && info.Activity != "Idle" && info.Activity != "Waiting for you" {
		return nil, fmt.Errorf("agent activity is invalid")
	}
	if info.LastActiveAt.After(time.Now().Add(time.Minute)) {
		return nil, fmt.Errorf("agent activity time is invalid")
	}
	if info.OwnerStatus != nil {
		if len(info.OwnerStatus.CurrentStep) > 320 || len(info.OwnerStatus.CurrentTask) > 320 || len(info.OwnerStatus.LastMessages) > 3 {
			return nil, fmt.Errorf("agent status is too large")
		}
		for _, line := range info.OwnerStatus.LastMessages {
			if len(line) > 320 {
				return nil, fmt.Errorf("agent status line is too large")
			}
		}
	}
	return &info, nil
}

func (api *StreamingAPI) runtimeInfoForRecord(ctx context.Context, owner string, record ProductConversationRecord, identity ProductAgentIdentity) *agentRuntimeInfo {
	info := api.activityForRecord(record)
	info.TeamProject = record.ResourceID
	info.TeamTab = crewAgentKeyTab(record.ConversationKey)
	if record.ConversationKey == crewOwnerDefaultChatKey(record.ResourceID, owner) || record.ConversationKey == crewOwnerDefaultAgentKeyCtx(ctx, record.ResourceID) {
		info.TeamTab = macDefaultTab
	}
	if record.Provider != "" {
		info.CLI, info.Engine = providerAccountProductName(record.Provider), record.Provider
	}
	if record.ModelID != "" {
		info.ModelID = record.ModelID
	}
	if record.ReasoningEffort != "" {
		info.ReasoningEffort = record.ReasoningEffort
	}
	if api.agentProfiles == nil && api.projectActions == nil {
		return info
	}
	project, err := api.agentRuntimeProject(ctx, owner, record)
	if err != nil {
		return info
	}
	info.CrewID, info.CrewName = record.ResourceID, project.Manifest.displayTitle()
	model, err := effectiveProfileChatModel(project.Profile, project.Binding, record, identity)
	if err == nil {
		info.CLI, info.Engine, info.ModelID, info.ReasoningEffort = providerAccountProductName(model.Provider), model.Engine, model.ModelID, model.ReasoningEffort
	} else {
		logOnChangeEvery("agent_info|model|"+owner+"|"+record.SessionID, logOnChangeSteady, "[AGENT_INFO] owner=%s session=%s action=skipped reason=model_unavailable err=%q", owner, record.SessionID, err)
	}
	return info
}

// The same queue and pending human-input store used by the Team panel. Reading
// activity never starts a turn and never copies its question or event payload.
func (api *StreamingAPI) activityForRecord(record ProductConversationRecord) *agentRuntimeInfo {
	info := &agentRuntimeInfo{Activity: "Idle"}
	if api.sessionTurnRunning(record.SessionID) {
		info.Activity = "Working"
	}
	if len(externalPendingInputs(record.SessionID)) > 0 {
		info.Activity = "Waiting for you"
	}
	if api.eventStore != nil {
		info.LastActiveAt = api.eventStore.RetainedActivityTime(record.SessionID)
	}
	return info
}

func projectAgentActivity(row map[string]interface{}, activity string, at time.Time) {
	delete(row, "activity_reason")
	if online, known := row["online"].(bool); known && !online && row["delivery_mode"] != "on_request" {
		activity = "Offline"
		row["activity_reason"] = "no_live_connection"
	}
	if activity == "Unknown" {
		row["activity_reason"] = "activity_not_reported"
	}
	if activity == "" {
		activity = "Idle"
	}
	row["activity"] = activity
	delete(row, "last_active_at")
	delete(row, "last_active_label")
	if !at.IsZero() {
		row["last_active_at"] = at
		row["last_active_label"] = agentLastActiveLabel(time.Since(at))
	}
}

// Error classes only: workspace replies and registry contents are never logged.
func chatRegistryReadReason(err error) string {
	var syntax *json.SyntaxError
	var shape *json.UnmarshalTypeError
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errWorkspaceUnavailable):
		return "workspace_unavailable"
	case errors.Is(err, errWorkspaceReadLimit):
		return "read_limit"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "incomplete_read"
	case errors.Is(err, os.ErrPermission):
		return "permission_denied"
	case errors.As(err, &syntax):
		return "invalid_json"
	case errors.As(err, &shape):
		return "invalid_record"
	default:
		return "registry_read_failed"
	}
}

// agentLastActiveLabel says how long ago in the largest whole unit, so a day-old agent reads "1 day ago", not "1440 min".
func agentLastActiveLabel(ago time.Duration) string {
	switch minutes := int(ago.Minutes()); {
	case minutes < 1:
		return "last active just now"
	case minutes < 60:
		return fmt.Sprintf("last active %d min ago", minutes)
	case minutes < 48*60:
		return fmt.Sprintf("last active %d h ago", minutes/60)
	default:
		return fmt.Sprintf("last active %d days ago", minutes/(24*60))
	}
}
