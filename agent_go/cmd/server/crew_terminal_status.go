package server

import (
	"context"
	"log"
	"net/http"
)

// Read-only metadata for this exact attachment. No native journal, message body,
// acknowledgement, join, setting or new grant is returned or changed here.
func (api *StreamingAPI) externalTerminalStatus(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	named, _, err := currentAgentAttachment(r.Context(), claims, externalArg(args, "agent_name"), externalArg(args, "attachment_id"))
	if err != nil || named.Attachment == nil || (named.Attachment.Provider != "claude" && named.Attachment.Provider != "codex") {
		externalError(w, 403, "attachment_unavailable", "This exact session is unavailable.")
		return
	}
	t, row, joined, err := terminalCrewForNamed(named.ID)
	if err != nil {
		externalError(w, 503, "status_unavailable", "Project status is unavailable.")
		return
	}
	out := map[string]any{"attached": true}
	if !joined {
		externalJSON(w, out)
		return
	}
	if _, err = terminalCrewAdmission(t.ProjectID, claims.UserID); err != nil {
		externalError(w, 403, "crew_unavailable", "Project membership changed.")
		return
	}
	current, err := currentCrewTeamTerminal(r.Context(), t, row)
	if err != nil || current.Attachment.ID != named.Attachment.ID {
		externalError(w, 403, "attachment_changed", "The attached session changed.")
		return
	}
	ownerCtx := context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: t.OwnerID, Username: t.OwnerID})
	manifest, err := readCrewProjectMetadata(ownerCtx, crewProfileID, crewProjectRootByID(t.ProjectID))
	if err != nil {
		externalError(w, 503, "status_unavailable", "The project name is unavailable.")
		return
	}
	out["crew_name"] = firstNonEmptyTrimmed(manifest.Title, manifest.Label, t.Name, "Crew")
	// Pair (who works in this chat) and Share (the Team can ask it) are two choices (#8197); in_team is either.
	inTeam := row.audience() != crewTeamAudienceOnlyMe || row.Shared
	out["team_on"], out["in_team"], out["pair"], out["shared"] = t.On, inTeam, row.audience(), row.Shared
	pane := externalArg(args, "action") == "team_pane"
	if t.On && inTeam {
		online := 0
		people := teamAgentsByPersonWithDefault(r.Context(), t, claims.UserID, crewOwnerDefaultAgentKey(t.ProjectID))
		reach := crewTeamReachableFrom(r.Context(), t, claims.UserID, people)
		for _, a := range reach {
			if a.Online {
				online++
			}
		}
		// People and agents are counted apart: teammates who are active now, and their agents that are online.
		teammates := teamPanePeople(t, claims.UserID, people)
		peopleOnline := 0
		for _, p := range teammates {
			if p.Online {
				peopleOnline++
			}
		}
		out["online"], out["people_online"] = online, peopleOnline
		workContext := crewTeamAgentWorkContexts(r.Context(), t, claims.UserID)
		if myOverlaps := crewTeamComputeOverlaps(r.Context(), t, people, claims.UserID, workContext)[row.ID]; len(myOverlaps) > 0 {
			out["overlaps"] = crewTerminalStatusOverlaps(myOverlaps)
		}
		if pane && externalArg(args, "query") != "" {
			// One agent opened in the pane (#3357): its row and, when shared Live, its last messages.
			detail, ok := api.teamPaneAgentDetail(r.Context(), t, claims.UserID, externalArg(args, "query"))
			if !ok {
				externalError(w, 404, "agent_unavailable", "That agent is not in your Team view anymore.")
				return
			}
			log.Printf("[TERMINAL_STATUS] agent=%s project=%s pane_agent=%s note=%s messages=%d last=%t", named.ID, t.ProjectID, detail.ID, detail.Note, len(detail.Messages), detail.Last != "")
			out["agent"] = detail
			externalJSON(w, out)
			return
		}
		if pane {
			out["agents"] = teamPaneAgents(crewTeamOwnSourceRows(r.Context(), t, claims.UserID), reach, teamPaneRuntime(r.Context(), t, claims.UserID, people, reach))
			out["people"] = teammates
			out["kit"] = api.teamPaneKit(r.Context(), claims, t)
			out["needs"] = teamPaneNeeds(crewWorkNeedsFromRequests(agentTeamRequests(r.Context(), t, claims.UserID), claims.UserID))
		}
		// Count only currently admitted incoming mail; counting never acknowledges it.
		if snapshot, e := readAgentMessageSnapshot(r.Context()); e == nil {
			if pane {
				out["asks"] = teamPaneAsks(crewTeamTasks(r.Context(), t, claims.UserID, snapshot), row.ID)
			}
			unread := 0
			for _, c := range snapshot.Conversations {
				checked, admitted := false, false
				for _, m := range c.Messages {
					side := 1 - m.From
					if side < 0 || side > 1 {
						continue
					}
					dest := c.Endpoints[side]
					if dest.UserID != claims.UserID || dest.NamedAgentID != named.ID || !m.InboxRemovedAt.IsZero() || !m.DeliveredAt.IsZero() || m.Delivery == "delivered" {
						continue
					}
					if !checked {
						admitted = api.externalAuthorizeConversationPeer(r.Context(), claims, c, side, false) == nil
						checked = true
					}
					if admitted {
						unread++
					}
				}
			}
			out["unread"] = unread
		}
	}
	latest, e := readCrewTeam(t.ProjectID)
	latestRow, ok := latest.Agents[row.ID]
	if e != nil || !ok || latest.Revision != t.Revision {
		externalError(w, 403, "status_changed", "Project status changed; try the next refresh.")
		return
	}
	if _, e = currentCrewTeamTerminal(r.Context(), latest, latestRow); e != nil {
		externalError(w, 403, "attachment_changed", "The attached session changed.")
		return
	}
	log.Printf("[TERMINAL_STATUS] agent=%s project=%s pane=%t outcome=ready", named.ID, t.ProjectID, pane)
	externalJSON(w, out)
}

func crewTerminalStatusOverlaps(overlaps []crewTeamOverlap) []map[string]any {
	out := make([]map[string]any, 0, min(len(overlaps), 3))
	for _, ov := range overlaps {
		if len(out) >= 3 {
			break
		}
		item := map[string]any{
			"kind":       ov.Kind,
			"peer_owner": ov.PeerOwner,
			"peer_name":  ov.PeerName,
		}
		if ov.PeerMine {
			item["peer_mine"] = true
		}
		if ov.PeerBranch != "" {
			item["branch"] = ov.PeerBranch
		}
		if len(ov.Files) > 0 {
			files := ov.Files
			if len(files) > 2 {
				files = files[:2]
			}
			item["files"] = files
		}
		out = append(out, item)
	}
	return out
}
