package server

import (
	"context"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Team panel tabs (#7830, owner 14 Dec): the server decides which tabs a viewer gets and which opens; the app only
// renders them. Catch up, People and More are always tabs; one slot is left, for Requests (something waits on the
// viewer), else Onboarding (unfinished steps), else Context (the Team has a Team brain). What isn't a tab sits under
// More. The panel opens on Requests, else Onboarding, else Catch up.
func crewTeamPanelTabsFor(ctx context.Context, t crewTeam, viewer string, out *crewTeamTabReply) *apicontract.TeamPanelTabs {
	macTeam := out.PanelKind == "mac_team"
	if !macTeam && out.PanelKind != "online_team" {
		return nil
	}
	requests := len(out.PairRequests)
	for _, need := range out.Live.Needs {
		if need != nil && need.ForMe {
			requests++
		}
	}
	todo, brain := 0, false
	if macTeam {
		claims := GetUserFromContext(ctx)
		if claims == nil || claims.UserID != viewer {
			claims = &UserClaims{UserID: viewer}
		}
		todo, _ = crewChecklistToDo(claims, t) // an unreadable list leaves Onboarding under More
		if dir, err := crewTeamDir(t.ProjectID); err == nil {
			if book, err := readTeamSources(dir); err == nil {
				for _, s := range book.Sources {
					brain = brain || s.Kind == teamBrainKind
				}
			}
		}
	}
	on := teamBrainOn()
	if !on {
		featureFlagRefused("team_brain", "panel_tabs")
	}
	panel := crewTeamPanelTabs(macTeam, on, requests, todo, brain)
	keys := make([]string, 0, len(panel.Tabs))
	for _, item := range panel.Tabs {
		keys = append(keys, item.Key)
	}
	logOnChange("panel_tabs|"+t.ProjectID+"|"+viewer, "[CREW_TEAM] event=panel_tabs project=%s viewer=%s kind=%s flag=%t tabs=%s open=%s requests=%d onboarding=%d team_brain=%t", t.ProjectID, viewer, out.PanelKind, on, strings.Join(keys, ","), panel.Open, requests, todo, brain)
	return panel
}

// crewTeamPanelTabs is the rule itself: one slot after Catch up, People and More, for Requests, else Onboarding, else
// Context; the rest of Onboarding and Context sit under More (a Requests tab only exists while something waits).
// With the team_brain flag off (#8043) the panel keeps its fixed tabs: Catch up, People, Onboarding, More.
func crewTeamPanelTabs(macTeam, flagOn bool, requests, todo int, brain bool) *apicontract.TeamPanelTabs {
	tab := func(key, label string, count int) apicontract.TeamPanelTab {
		return apicontract.TeamPanelTab{Key: key, Label: label, Count: count}
	}
	if !flagOn {
		if !macTeam {
			return &apicontract.TeamPanelTabs{Open: "today", Tabs: []apicontract.TeamPanelTab{tab("today", "Catch up", 0), tab("people", "People", 0), tab("more", "More", 0)}, More: []apicontract.TeamPanelTab{tab("agents", "Search people and agents", 0)}}
		}
		open := "today"
		if todo > 0 {
			open = "onboarding"
		}
		return &apicontract.TeamPanelTabs{Open: open, Tabs: []apicontract.TeamPanelTab{tab("today", "Catch up", 0), tab("people", "People", 0), tab("onboarding", "Onboarding", todo), tab("more", "More", 0)},
			More: []apicontract.TeamPanelTab{tab("context", "Context", 0), tab("online", "Always-on agents", 0), tab("sync", "Files", 0), tab("instructions", "Instructions", 0), tab("settings", "Team settings", 0)}}
	}
	var slot *apicontract.TeamPanelTab
	more := []apicontract.TeamPanelTab{}
	add := func(item apicontract.TeamPanelTab, wanted bool) {
		if wanted && slot == nil {
			slot = &item
			return
		}
		if item.Key != "requests" {
			more = append(more, item)
		}
	}
	add(tab("requests", "Requests", requests), requests > 0)
	if macTeam {
		add(tab("onboarding", "Onboarding", todo), todo > 0)
		add(tab("context", "Context", 0), brain)
		more = append(more, tab("online", "Always-on agents", 0), tab("sync", "Files", 0), tab("instructions", "Instructions", 0), tab("settings", "Team settings", 0))
	} else {
		more = append(more, tab("agents", "Search people and agents", 0))
	}
	panel := &apicontract.TeamPanelTabs{Open: "today", More: more}
	if slot != nil {
		panel.Tabs = append(panel.Tabs, *slot)
		if slot.Key != "context" {
			panel.Open = slot.Key
		}
	}
	panel.Tabs = append(panel.Tabs, tab("today", "Catch up", 0), tab("people", "People", 0), tab("more", "More", 0))
	return panel
}
