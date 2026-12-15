package server

import (
	"fmt"
	"log"
	"strings"
	"sync"
)

// crewTeamShownRows remembers, per Team, viewer and agent, the sharing state last served for the viewer's own agent,
// so a row is logged when what the person sees changes, not on every poll.
var crewTeamShownRows sync.Map

// logCrewTeamShownRows logs what the Team tab, the share card and the agent header show for the viewer's own agents
// (Team decision logging, owner 30 Nov): the shown sharing next to the saved record, with mismatch= naming any field
// the screen shows differently from what is saved. One line per change; nothing on an unchanged read.
func logCrewTeamShownRows(t crewTeam, viewer string, rows []crewTeamTabAgent) {
	for _, row := range rows {
		if !row.Mine || row.ID == "" {
			continue
		}
		purposeSet, limitsSet := strings.TrimSpace(row.Purpose) != "", strings.TrimSpace(row.WhenOthersAsk) != ""
		// audience (Pair) and shared (Share) are what draw the left-menu and Team-tab icons (#8197).
		shown := fmt.Sprintf("audience=%s shared=%t in_team=%t needs_setup=%t purpose_set=%t limits_set=%t can_change=%t place=%s machine_kind=%s",
			firstNonEmptyTrimmed(string(row.Audience), "none"), row.Shared, row.InTeam, row.NeedsSetup, purposeSet, limitsSet, row.CanChange, row.Place, firstNonEmptyTrimmed(row.MachineKind, "none"))
		// The chat header's two chips (#8285): Pairing (only_me, chosen:<n> or whole_team) and Team (can_ask, plus
		// online when it answers from the server, or cant_ask).
		pairingChip := firstNonEmptyTrimmed(string(row.Audience), crewTeamAudienceOnlyMe)
		if pairingChip == crewTeamAudienceChosen {
			pairingChip = fmt.Sprintf("chosen:%d", len(row.People))
		}
		teamChip := "cant_ask"
		if row.Shared {
			teamChip = "can_ask"
			if row.OnlineProject != "" || row.Place == "server" {
				teamChip = "can_ask_online"
			}
		}
		shown += " pairing_chip=" + pairingChip + " team_chip=" + teamChip
		// space: the online project's Team / own space that decides the row's Team value (#7878); none for a Mac agent.
		shown += " space=" + firstNonEmptyTrimmed(t.onlineSpaceOf(firstNonEmptyTrimmed(row.OnlineProject, t.ProjectID)), "none")
		saved, mismatch := "saved=none", []string{}
		if a, ok := t.Agents[row.ID]; ok {
			savedPurpose := strings.TrimSpace(a.Purpose) != ""
			saved = fmt.Sprintf("saved_audience=%s saved_shared=%t saved_purpose_set=%t", a.audience(), a.Shared, savedPurpose)
			if agentSharingOn() {
				// in_team on a row means "not Private": paired with someone or the Team can ask it.
				if (a.audience() != crewTeamAudienceOnlyMe || a.Shared) != row.InTeam {
					mismatch = append(mismatch, "in_team")
				}
				if a.Shared != row.Shared {
					mismatch = append(mismatch, "shared")
				}
			} else if a.InTeam != row.InTeam {
				mismatch = append(mismatch, "in_team")
			}
			if savedPurpose != purposeSet {
				mismatch = append(mismatch, "purpose")
			}
			// A Team's copy of an online project's agent: the project's own record decides; log when they disagree.
			if online, isProject := crewTeamMemberProjectID(a.OwnerID); isProject && online != t.ProjectID {
				if canon, ok := t.projectRecordRow(a); ok {
					saved += fmt.Sprintf(" project_in_team=%t", canon.InTeam)
					if canon.InTeam != a.InTeam {
						mismatch = append(mismatch, "team_copy")
					}
				}
			}
		} else if !IsLocalMode() && crewLivesOnServer(t.ProjectID) {
			// An online agent not registered yet reads by its project's rule; a row that shows otherwise is a mismatch.
			ruleTeam, _ := crewServerCoOwnerRule(t.ProjectID, viewer, row.WatchKey)
			saved = fmt.Sprintf("saved=none rule_in_team=%t", ruleTeam)
			if ruleTeam != row.InTeam {
				mismatch = append(mismatch, "in_team")
			}
		}
		line := shown + " " + saved
		key := t.ProjectID + "|" + viewer + "|" + row.ID
		if previous, ok := crewTeamShownRows.Load(key); ok && previous == line {
			continue
		}
		crewTeamShownRows.Store(key, line)
		log.Printf("[CREW_TEAM] project=%s event=agent_row_shown user=%s agent=%s tab=%s %s mismatch=%q", t.ProjectID, logUsernameForUserID(viewer), row.ID, row.Tab, line, strings.Join(mismatch, ","))
	}
}
