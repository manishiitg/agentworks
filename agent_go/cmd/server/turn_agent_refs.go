package server

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// agentContextRef is an agent picked from the composer's # menu. The client
// supplies the selected target and label; the server always re-validates live
// reach against the caller's authorized directory before injecting the target.
type agentContextRef = apicontract.AgentContextRef

const maxTurnAgentContextRefs = 10

// admitTurnAgentRefs validates client-supplied #agent references against the
// caller's live, reach-scoped agent directory (including this project, its
// Team, saved linked projects, and any #crew projects admitted for this turn).
// Verified targets are appended to req.Query as a trailing Turn context note so
// the active agent can message or inspect them directly without searching or
// guessing, while leaving the cached system prompt unchanged.
func (api *StreamingAPI) admitTurnAgentRefs(ctx context.Context, req *QueryRequest) {
	if req == nil || len(req.AgentContextRefs) == 0 || isSlashCommandQuery(req.Query) {
		return
	}
	claims := GetUserFromContext(ctx)
	projectID := crewProjectIDOfRoot(req.SelectedFolder)
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		log.Printf("[AGENT_REF] event=refused project=%s count=%d reason=unauthenticated", projectID, len(req.AgentContextRefs))
		req.AgentContextRefs = nil
		return
	}

	dirCtx := ctx
	if isCrewProjectPath(req.SelectedFolder) {
		dirCtx = withDirectoryThisCrew(dirCtx, req.SelectedFolder)
	}
	if len(req.authorizedWorkflowContextReadPaths) > 0 {
		dirCtx = withTurnReachReferences(dirCtx, req.authorizedWorkflowContextReadPaths)
	}

	directory, err := listAgentDirectory(dirCtx, claims, api)
	if err != nil {
		log.Printf("[AGENT_REF] event=refused project=%s user=%s count=%d reason=directory_error err=%v", projectID, sanitizeUserIDForPath(claims.UserID), len(req.AgentContextRefs), err)
		req.AgentContextRefs = nil
		req.Query = appendTurnContextNote(req.Query, "Referenced agents could not be verified right now; use messages action=list_agents to look up their target.")
		return
	}

	admittedByTarget := indexReachableAgentDirectoryRows(directory)
	projectIndexes := map[string]map[string]map[string]interface{}{}
	projectAccessDenied := map[string]bool{}
	seen := map[string]bool{}
	admitted := make([]agentContextRef, 0, len(req.AgentContextRefs))
	turnTargets := make([]string, 0, len(req.AgentContextRefs)*2)
	lines := make([]string, 0, len(req.AgentContextRefs))
	personLines := make([]string, 0, len(req.AgentContextRefs))
	refusedCount := 0

	for _, ref := range req.AgentContextRefs {
		if len(admitted) >= maxTurnAgentContextRefs {
			break
		}
		requested := strings.TrimSpace(ref.Target)
		if requested == "" {
			continue
		}
		key := strings.ToLower(requested)
		if seen[key] {
			continue
		}
		seen[key] = true

		// #7215, #7480, #7862: #person:<user_id> tags admit any joined member of the caller's active Team
		// for THIS project only (never people from linked projects; never display name).
		if strings.HasPrefix(key, "person:") {
			personID := strings.TrimSpace(requested[len("person:"):])
			thisProjectIDs := crewProjectMatchIDs(projectID)
			teamLabel, inTeam := admitTurnTeamPerson(projectID, claims.UserID, personID)
			matchedRows, rowLabel := matchDirectoryRowsByOwnerIDForProjects(directory, personID, thisProjectIDs)
			dirTeamLabel, inDirTeam := matchDirectoryTeamPersonForProjects(directory, personID, thisProjectIDs)
			if !inTeam && !inDirTeam && len(matchedRows) == 0 {
				// Distinguish a person who only exists in a linked project vs someone not in any admitted Team (#7862).
				linkedRows, _ := matchDirectoryRowsByOwnerID(directory, personID)
				_, inLinkedTeam := matchDirectoryTeamPerson(directory, personID)
				if len(linkedRows) > 0 || inLinkedTeam {
					refusedCount++
					log.Printf("[CREW_REACH] event=refused project=%s target=person:%s reason=person_from_linked_project", projectID, logUsernameForUserID(personID))
					continue
				}
				if hasMissingOwnerIDTeamRow(directory) {
					log.Printf("[AGENT_REF] event=owner_id_missing project=%s user=%s person=%s reason=owner_id_missing", projectID, sanitizeUserIDForPath(claims.UserID), logUsernameForUserID(personID))
				}
				refusedCount++
				log.Printf("[AGENT_REF] event=refused project=%s user=%s person=%s reason=person_not_in_team", projectID, sanitizeUserIDForPath(claims.UserID), logUsernameForUserID(personID))
				continue
			}
			canonicalTarget := "person:" + personID
			displayLabel := firstNonEmptyTrimmed(rowLabel, teamLabel, dirTeamLabel, strings.TrimSpace(ref.Label), "Teammate")
			admitted = append(admitted, agentContextRef{Target: canonicalTarget, Label: displayLabel})
			log.Printf("[AGENT_REF] event=admitted_person project=%s user=%s person=%s agents=%d", projectID, sanitizeUserIDForPath(claims.UserID), logUsernameForUserID(personID), len(matchedRows))
			agentSummaries := make([]string, 0, len(matchedRows))
			for _, m := range matchedRows {
				t := firstNonEmptyTrimmed(stringField(m["target"]), stringField(m["id"]))
				if t == "" {
					continue
				}
				n := firstNonEmptyTrimmed(stringField(m["name"]), stringField(m["label"]), "Agent")
				access := "chat readable, btw and ask allowed"
				if !mentionRowMessageable(m) {
					// Team agent (#8179): read only for teammates; never message it.
					access = "read only: read its chat with messages action=history, do not message it"
				}
				presence := "offline"
				if online, _ := m["online"].(bool); online {
					presence = "online"
				}
				agentSummaries = append(agentSummaries, fmt.Sprintf("%s (%s, %s) -> target %q", n, access, presence, t))
			}
			if len(agentSummaries) > 0 {
				personLines = append(personLines, fmt.Sprintf("- #person:%s (person_id %q) -> %s", displayLabel, personID, strings.Join(agentSummaries, "; ")))
			} else {
				personLines = append(personLines, fmt.Sprintf("- #person:%s (no shared agents) -> ask them directly with messages send target=%q (a question card in their Needs you; the answer comes back to this chat)", displayLabel, canonicalTarget))
			}
			continue
		}

		row, ok := admittedByTarget[key]
		viaProjectDrill := false
		refProjectID := strings.TrimSpace(ref.ProjectID)
		if !ok {
			if deviceID, devProjectID, selector, isDeviceAgent := parseLinkedDeviceAgentTarget(requested); isDeviceAgent && IsLocalMode() {
				if localDevice := desktopMachineID(); localDevice != "" && deviceID == localDevice {
					refusedCount++
					log.Printf("[AGENT_REF] event=refused project=%s target_device=%s target_project=%s user=%s target=%s reason=same_machine", projectID, deviceID, devProjectID, sanitizeUserIDForPath(claims.UserID), requested)
					continue
				}
				if matchedRow, found := findCompanyServerDeviceAgentRow(ctx, claims.UserID, deviceID, devProjectID, selector); found {
					row = matchedRow
					ok = true
					viaProjectDrill = true
					refProjectID = devProjectID
					log.Printf("[AGENT_REF] event=admitted_device_ref project=%s target_device=%s target_project=%s target=%s rewritten=%s", projectID, deviceID, devProjectID, requested, firstNonEmptyTrimmed(stringField(matchedRow["target"]), stringField(matchedRow["id"])))
				} else {
					refusedCount++
					log.Printf("[AGENT_REF] event=refused project=%s target_device=%s target_project=%s user=%s target=%s reason=different_company_server", projectID, deviceID, devProjectID, sanitizeUserIDForPath(claims.UserID), requested)
					continue
				}
			}
		}
		if !ok && refProjectID != "" {
			if connID, _, isNet := splitDesktopAgentNetworkAddress(requested); isNet && IsLocalMode() {
				remoteKey := connID + ":" + refProjectID
				if !projectAccessDenied[remoteKey] {
					projIndex, loaded := projectIndexes[remoteKey]
					if !loaded {
						conn, connErr := desktopConnectionFor(claims.UserID, connID)
						if connErr != nil {
							projectAccessDenied[remoteKey] = true
							log.Printf("[AGENT_REF] event=refused project=%s target_conn=%s target_project=%s user=%s target=%s reason=remote_connection_no_access", projectID, connID, refProjectID, sanitizeUserIDForPath(claims.UserID), requested)
						} else if remoteRows, remoteOK := desktopAgentNetworkRowsForConnection(ctx, claims.UserID, conn); remoteOK {
							projIndex = indexProjectAgentDirectoryRows(map[string]interface{}{"agents": remoteRows}, refProjectID)
							projectIndexes[remoteKey] = projIndex
						}
					}
					if projIndex != nil {
						if matchedRow, found := projIndex[key]; found {
							row = matchedRow
							ok = true
							viaProjectDrill = true
						}
					}
				}
			} else if !projectAccessDenied[refProjectID] {
				projIndex, loaded := projectIndexes[refProjectID]
				if !loaded {
					root, allowed := turnRefProjectRoot(ctx, claims, refProjectID)
					if !allowed {
						projectAccessDenied[refProjectID] = true
						log.Printf("[AGENT_REF] event=refused project=%s target_project=%s user=%s target=%s reason=project_no_access", projectID, refProjectID, sanitizeUserIDForPath(claims.UserID), requested)
					} else if projDir, projErr := listAgentDirectory(withDirectoryThisCrew(ctx, root), claims, api); projErr == nil {
						projIndex = indexProjectAgentDirectoryRows(projDir, refProjectID)
						projectIndexes[refProjectID] = projIndex
					}
				}
				if projIndex != nil {
					if matchedRow, found := projIndex[key]; found {
						row = matchedRow
						ok = true
						viaProjectDrill = true
					}
				}
			}
		}
		if !ok {
			refusedCount++
			log.Printf("[AGENT_REF] event=refused project=%s user=%s target=%s reason=out_of_reach", projectID, sanitizeUserIDForPath(claims.UserID), requested)
			continue
		}
		canonicalTarget := firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"]))
		if canonicalTarget == "" {
			refusedCount++
			log.Printf("[AGENT_REF] event=refused project=%s user=%s target=%s reason=no_target", projectID, sanitizeUserIDForPath(claims.UserID), requested)
			continue
		}
		label := firstNonEmptyTrimmed(stringField(row["name"]), stringField(row["label"]), stringField(row["agent_name"]), strings.TrimSpace(ref.Label), "Agent")
		meta := formatAdmittedAgentRefMeta(row, projectID)
		admitted = append(admitted, agentContextRef{Target: canonicalTarget, Label: label, ProjectID: refProjectID})
		if viaProjectDrill {
			for _, idCandidate := range append([]string{
				canonicalTarget,
				stringField(row["id"]),
				stringField(row["agent_id"]),
				stringField(row["chat_id"]),
			}, agentDirectoryAddresses(row)...) {
				if clean := strings.TrimSpace(idCandidate); clean != "" {
					turnTargets = append(turnTargets, clean)
				}
			}
			log.Printf("[AGENT_REF] event=admitted_project_agent project=%s target_project=%s user=%s target=%s", projectID, refProjectID, sanitizeUserIDForPath(claims.UserID), canonicalTarget)
		} else {
			log.Printf("[AGENT_REF] event=admitted project=%s user=%s target=%s", projectID, sanitizeUserIDForPath(claims.UserID), canonicalTarget)
		}
		if meta != "" {
			lines = append(lines, fmt.Sprintf("- #agent:%s (%s) -> target %q", label, meta, canonicalTarget))
		} else {
			lines = append(lines, fmt.Sprintf("- #agent:%s -> target %q", label, canonicalTarget))
		}
	}

	req.AgentContextRefs = admitted
	req.authorizedTurnAgentTargets = normalizeLinkedAgentIDs(turnTargets)
	notes := make([]string, 0, 3)
	if len(lines) > 0 {
		notes = append(notes, "Referenced agents for this turn (verified reachable; use messages action=btw/ask/send, agent_status, or read_agent_chat with the exact target, do not substitute another agent):\n"+strings.Join(lines, "\n"))
	}
	if len(personLines) > 0 {
		notes = append(notes, "Referenced teammates for this turn (verified in your Team; do not widen access): check saved work first with team_sync action=search (person=<name>, since=\"today\" with your timezone for today); if current verification is needed on an agent that can be asked, use non-interrupting messages action=btw (or ask_agent_btw); use live messages action=ask only when live work is needed and allowed; if they have no shared agents, ask them directly with messages send target=\"person:<id>\" (a question card in their Needs you; the answer comes back to this chat):\n"+strings.Join(personLines, "\n"))
	}
	if refusedCount == 1 {
		notes = append(notes, "Note: 1 referenced agent is not reachable from this project, its Team, or a linked project and was left out.")
	} else if refusedCount > 1 {
		notes = append(notes, fmt.Sprintf("Note: %d referenced agents are not reachable from this project, its Team, or a linked project and were left out.", refusedCount))
	}
	if len(notes) > 0 {
		req.Query = appendTurnContextNote(req.Query, strings.Join(notes, "\n"))
	}
}

// updateLiveTurnReachRefs syncs the current turn's verified #project / #agent
// reach and per-turn caller/restriction fields onto lastQueryRequests[sessionID]
// before a live-input delivery into a retained coding CLI so tool_execution_context.go
// and desktopAgentNetworkMessage see the new turn's authority and tags (and clear
// stale teammate/shared-agent restrictions or one-turn tags from the previous turn, #6661).
// Returns a restore callback to revert if live-input delivery is not accepted.
func (api *StreamingAPI) updateLiveTurnReachRefs(sessionID string, req QueryRequest) func() {
	if api == nil || strings.TrimSpace(sessionID) == "" || req.IsAutoNotification {
		return func() {}
	}
	api.lastQueryMu.Lock()
	prior, known := api.lastQueryRequests[sessionID]
	if !known {
		api.lastQueryMu.Unlock()
		return func() {}
	}
	prevPaths := slices.Clone(prior.WorkflowContextPaths)
	prevAuthPaths := slices.Clone(prior.authorizedWorkflowContextReadPaths)
	prevAgentRefs := slices.Clone(prior.AgentContextRefs)
	prevAgentTargets := slices.Clone(prior.authorizedTurnAgentTargets)
	prevSharedSender := prior.SharedAgentSender
	prevOtherPerson := prior.AgentMessageFromOtherPerson
	prevInbox := prior.AgentMessageInbox
	prevReplyTo := prior.appAgentReplyTo
	prevPinRun := prior.PinRunMode
	prevGuest := prior.CrewGuestCaller
	prevBot := prior.BotPlatform
	prevAskedBy := prior.AskedBy
	prevTriggeredBy := prior.TriggeredBy
	prevTriggeredByLabel := prior.TriggeredByLabel

	prior.WorkflowContextPaths = slices.Clone(req.WorkflowContextPaths)
	prior.authorizedWorkflowContextReadPaths = slices.Clone(req.authorizedWorkflowContextReadPaths)
	prior.AgentContextRefs = slices.Clone(req.AgentContextRefs)
	prior.authorizedTurnAgentTargets = slices.Clone(req.authorizedTurnAgentTargets)
	prior.SharedAgentSender = req.SharedAgentSender
	prior.AgentMessageFromOtherPerson = req.AgentMessageFromOtherPerson
	prior.AgentMessageInbox = req.AgentMessageInbox
	prior.appAgentReplyTo = req.appAgentReplyTo
	prior.PinRunMode = req.PinRunMode
	prior.CrewGuestCaller = req.CrewGuestCaller
	prior.BotPlatform = req.BotPlatform
	prior.AskedBy = req.AskedBy
	prior.TriggeredBy = req.TriggeredBy
	prior.TriggeredByLabel = req.TriggeredByLabel
	api.lastQueryRequests[sessionID] = prior
	api.lastQueryMu.Unlock()

	if len(prior.authorizedWorkflowContextReadPaths) > 0 || len(prior.authorizedTurnAgentTargets) > 0 || len(prevAuthPaths) > 0 || len(prevAgentTargets) > 0 {
		log.Printf("[TURN_REACH] event=live_turn_refs_updated session=%s projects=%d agents=%d prev_projects=%d prev_agents=%d",
			sessionID, len(prior.authorizedWorkflowContextReadPaths), len(prior.authorizedTurnAgentTargets), len(prevAuthPaths), len(prevAgentTargets))
	}
	if prevSharedSender != req.SharedAgentSender || prevOtherPerson != req.AgentMessageFromOtherPerson || prevPinRun != req.PinRunMode || prevGuest != req.CrewGuestCaller || prevBot != req.BotPlatform || prevAskedBy != req.AskedBy || prevReplyTo != req.appAgentReplyTo {
		log.Printf("[TURN_AUTH] event=live_turn_identity_updated session=%s prev_shared=%q shared=%q prev_other_person=%t other_person=%t prev_asked_by=%q asked_by=%q",
			sessionID, prevSharedSender, req.SharedAgentSender, prevOtherPerson, req.AgentMessageFromOtherPerson, prevAskedBy, req.AskedBy)
	}

	return func() {
		api.lastQueryMu.Lock()
		if cur, ok := api.lastQueryRequests[sessionID]; ok {
			cur.WorkflowContextPaths = prevPaths
			cur.authorizedWorkflowContextReadPaths = prevAuthPaths
			cur.AgentContextRefs = prevAgentRefs
			cur.authorizedTurnAgentTargets = prevAgentTargets
			cur.SharedAgentSender = prevSharedSender
			cur.AgentMessageFromOtherPerson = prevOtherPerson
			cur.AgentMessageInbox = prevInbox
			cur.appAgentReplyTo = prevReplyTo
			cur.PinRunMode = prevPinRun
			cur.CrewGuestCaller = prevGuest
			cur.BotPlatform = prevBot
			cur.AskedBy = prevAskedBy
			cur.TriggeredBy = prevTriggeredBy
			cur.TriggeredByLabel = prevTriggeredByLabel
			api.lastQueryRequests[sessionID] = cur
		}
		api.lastQueryMu.Unlock()
	}
}

// turnRefProjectRoot is the root of the project a # project -> agent drill-down names, when the person may browse its
// agents: they own it, it is shared with them, or they are in its Team.
func turnRefProjectRoot(ctx context.Context, claims *UserClaims, projectID string) (string, bool) {
	root := crewProjectRootByID(projectID)
	if root == "" || claims == nil {
		return root, false
	}
	if crewProjectOwnedByCaller(claims.UserID, root) {
		return root, true
	}
	if IsLocalMode() {
		return root, false
	}
	if crewRef, resolved := resolveCrewPath(ctx, claims.UserID, root); resolved && crewAccessFor(claims, crewRef) != crewAccessNone {
		return root, true
	}
	if team, teamErr := readCrewTeam(projectID); teamErr == nil && crewTeamAgentsVisible(team, claims.UserID) {
		return root, true
	}
	return root, false
}

func indexReachableAgentDirectoryRows(directory map[string]interface{}) map[string]map[string]interface{} {
	index := map[string]map[string]interface{}{}
	rows, _ := directory["agents"].([]map[string]interface{})
	for _, row := range rows {
		kind := stringField(row["kind"])
		if agentDirectoryProjectKind(kind) {
			continue
		}
		for _, candidate := range append([]string{stringField(row["target"]), stringField(row["id"])}, agentDirectoryAddresses(row)...) {
			clean := strings.ToLower(strings.TrimSpace(candidate))
			if clean == "" {
				continue
			}
			if _, exists := index[clean]; !exists {
				index[clean] = row
			}
		}
	}
	return index
}

func indexProjectAgentDirectoryRows(directory map[string]interface{}, projectID string) map[string]map[string]interface{} {
	index := map[string]map[string]interface{}{}
	rows, _ := directory["agents"].([]map[string]interface{})
	for _, row := range rows {
		if !directoryRowMatchesProject(row, projectID) {
			continue
		}
		for _, candidate := range append([]string{stringField(row["target"]), stringField(row["id"])}, agentDirectoryAddresses(row)...) {
			clean := strings.ToLower(strings.TrimSpace(candidate))
			if clean == "" {
				continue
			}
			if _, exists := index[clean]; !exists {
				index[clean] = row
			}
		}
	}
	return index
}

func formatAdmittedAgentRefMeta(row map[string]interface{}, currentProjectID string) string {
	parts := make([]string, 0, 2)
	kind := stringField(row["kind"])
	owner := stringField(row["owner"])
	team := stringField(row["team_name"])
	crewID := stringField(row["crew_id"])
	crewName := stringField(row["crew_name"])

	switch {
	case kind == "team_agent":
		if team != "" {
			parts = append(parts, "Team: "+team)
		} else {
			parts = append(parts, "Team")
		}
		if owner != "" {
			parts = append(parts, owner)
		}
	case currentProjectID != "" && crewID == currentProjectID:
		parts = append(parts, "this project")
	case crewName != "":
		parts = append(parts, crewName)
	}
	return strings.Join(parts, " · ")
}

// admitTurnTeamPerson verifies that personID is a joined member of the caller's active Team
// for projectID (membership check, never display name and not limited to owners of shared agents).
func admitTurnTeamPerson(projectID, callerUserID, personID string) (string, bool) {
	projectID = strings.TrimSpace(projectID)
	callerUserID = strings.TrimSpace(callerUserID)
	personID = strings.TrimSpace(personID)
	if projectID == "" || personID == "" || personID == callerUserID {
		return "", false
	}

	teamHasActiveMember := func(t crewTeam, uid string) bool {
		if !t.On || uid == "" {
			return false
		}
		if uid == t.OwnerID {
			return IsLocalMode() || crewTeamAccountActive(uid)
		}
		return t.member(uid) && (IsLocalMode() || crewTeamAccountActive(uid))
	}

	admits := func(t crewTeam) bool {
		if !t.On {
			return false
		}
		if !IsLocalMode() && !teamHasActiveMember(t, callerUserID) {
			return false
		}
		return teamHasActiveMember(t, personID)
	}

	if IsLocalMode() {
		t, err := liveCrewTeam(projectID)
		if err == nil && admits(t) {
			return crewPersonShortName(personID), true
		}
		return "", false
	}

	if t, _, _, err := readCrewTeamHeaderRaw(projectID); err == nil {
		crewTeamRecordHeaderOnly.Add(1)
		if admits(t) {
			return crewPersonShortName(personID), true
		}
	}
	for _, t := range crewTeamsOnServer() {
		if t.hasProject(projectID) && admits(t) {
			return crewPersonShortName(personID), true
		}
	}
	return "", false
}

// matchDirectoryRowsByOwnerID finds all already-admitted Team agent rows belonging to ownerID
// (exact match on stable owner_id, never display label). Never widens visibility beyond directory["agents"].
func matchDirectoryRowsByOwnerID(directory map[string]interface{}, ownerID string) ([]map[string]interface{}, string) {
	return matchDirectoryRowsByOwnerIDForProjects(directory, ownerID, nil)
}

func matchDirectoryRowsByOwnerIDForProjects(directory map[string]interface{}, ownerID string, projectIDs []string) ([]map[string]interface{}, string) {
	want := strings.TrimSpace(ownerID)
	if want == "" {
		return nil, ""
	}
	rows, _ := directory["agents"].([]map[string]interface{})
	var matched []map[string]interface{}
	displayLabel := ""
	for _, row := range rows {
		if stringField(row["kind"]) != "team_agent" {
			continue
		}
		if yours, _ := row["yours"].(bool); yours {
			continue
		}
		if len(projectIDs) > 0 {
			rowCrew := strings.TrimSpace(stringField(row["crew_id"]))
			rowTeam := strings.TrimSpace(stringField(row["team_project_id"]))
			if (rowCrew != "" || rowTeam != "") && !slices.Contains(projectIDs, rowCrew) && !slices.Contains(projectIDs, rowTeam) {
				continue
			}
		}
		rowOwnerID := strings.TrimSpace(stringField(row["owner_id"]))
		if rowOwnerID == "" || rowOwnerID != want {
			continue
		}
		if displayLabel == "" {
			displayLabel = strings.TrimSpace(stringField(row["owner"]))
		}
		matched = append(matched, row)
	}
	return matched, displayLabel
}

// matchDirectoryTeamPerson checks whether personID is a current human member of any Team in the caller's
// live admitted directory["team_people"] (#7215), even when that teammate has no shared agents yet.
func matchDirectoryTeamPerson(directory map[string]interface{}, personID string) (string, bool) {
	return matchDirectoryTeamPersonForProjects(directory, personID, nil)
}

func matchDirectoryTeamPersonForProjects(directory map[string]interface{}, personID string, projectIDs []string) (string, bool) {
	want := strings.TrimSpace(personID)
	if want == "" {
		return "", false
	}
	people, _ := directory["team_people"].([]map[string]interface{})
	for _, person := range people {
		uid := strings.TrimSpace(stringField(person["user_id"]))
		if uid == "" || uid != want {
			continue
		}
		if len(projectIDs) > 0 {
			teamID := strings.TrimSpace(stringField(person["team_project_id"]))
			if teamID != "" && !slices.Contains(projectIDs, teamID) {
				continue
			}
		}
		return strings.TrimSpace(stringField(person["name"])), true
	}
	return "", false
}

func hasMissingOwnerIDTeamRow(directory map[string]interface{}) bool {
	rows, _ := directory["agents"].([]map[string]interface{})
	for _, row := range rows {
		if stringField(row["kind"]) != "team_agent" {
			continue
		}
		if yours, _ := row["yours"].(bool); yours {
			continue
		}
		if strings.TrimSpace(stringField(row["owner_id"])) == "" {
			return true
		}
	}
	return false
}
