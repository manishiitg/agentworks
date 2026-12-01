package server

import (
	"context"
	"fmt"
	"log"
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
	seen := map[string]bool{}
	admitted := make([]agentContextRef, 0, len(req.AgentContextRefs))
	lines := make([]string, 0, len(req.AgentContextRefs))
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

		row, ok := admittedByTarget[key]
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
		admitted = append(admitted, agentContextRef{Target: canonicalTarget, Label: label})
		if meta != "" {
			lines = append(lines, fmt.Sprintf("- #agent:%s (%s) -> target %q", label, meta, canonicalTarget))
		} else {
			lines = append(lines, fmt.Sprintf("- #agent:%s -> target %q", label, canonicalTarget))
		}
		log.Printf("[AGENT_REF] event=admitted project=%s user=%s target=%s", projectID, sanitizeUserIDForPath(claims.UserID), canonicalTarget)
	}

	req.AgentContextRefs = admitted
	notes := make([]string, 0, 2)
	if len(lines) > 0 {
		notes = append(notes, "Referenced agents for this turn (verified reachable; use messages action=send/ask, agent_status, or read_agent_chat with the exact target, do not substitute another agent):\n"+strings.Join(lines, "\n"))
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
