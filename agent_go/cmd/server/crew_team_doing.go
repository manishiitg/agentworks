package server

import (
	"fmt"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// crewTeamDoingDigestAge is how old a daily summary may be and still say what a person is on.
const crewTeamDoingDigestAge = 3 * 24 * time.Hour

// crewTeamRecentBriefing is the newest daily summary's structured part, nil when there is none from the last days.
func crewTeamRecentBriefing(project string, now time.Time) *crewTeamDigestBriefing {
	entries := listCrewTeamDigestEntries(project)
	if len(entries) == 0 || entries[0].Date < now.UTC().Add(-crewTeamDoingDigestAge).Format("2006-01-02") {
		return nil
	}
	raw, ok := committedTeamFile(project, crewTeamDigestsDir+"/"+entries[0].Date+".json")
	if !ok {
		return nil
	}
	return parseCrewTeamDigestBriefingJSON(raw)
}

// crewTeamDoingLine is the one line under a person in the Team panel (owner, 11 Dec): what the daily summary says they
// are on, else the names of their agents at work now, else the agent they last worked
// with. A Private chat is never the source: the daily summary skips them,
// and so does the agent list here. rows are already the viewer's admitted agents.
func crewTeamDoingLine(briefing *crewTeamDigestBriefing, rows []crewTeamPanelReach, userID, name string) (line, at, source string) {
	if briefing != nil && name != "" {
		var items []apicontract.TeamDigestPersonItem
		sections := 0
		for _, p := range briefing.People {
			if strings.EqualFold(strings.TrimSpace(strings.TrimSuffix(p.Name, "· Summaries only")), strings.TrimSpace(name)) {
				sections++
				items = p.Items
			}
		}
		if sections == 1 { // two people with one name: never put one's work under the other
			for _, status := range []string{"in_progress", "blocked"} {
				for _, item := range items {
					if item.Status == status {
						return item.Text, "", "summary"
					}
				}
			}
		}
	}
	var names []string
	last, shared := crewTeamPanelReach{}, 0
	for _, row := range rows {
		if userID == "" || row.PersonID != userID || row.OnlineProject != "" || row.Worker || row.ChatShare == crewChatShareAgent {
			continue
		}
		if row.Activity == "running" || row.Activity == "waiting" {
			names = append(names, row.Name)
		}
		shared++
		if row.LastMessageAt != "" && crewTeamLaterTime(row.LastMessageAt, last.LastMessageAt) {
			last = row
		}
	}
	if len(names) > 0 {
		return strings.Join(names, ", "), "", "agents"
	}
	// Never a blank row (owner, 11 Dec): the agent they last worked with and when, else how many they share.
	switch {
	case last.ID != "":
		return last.Name, last.LastMessageAt, "last_worked"
	case shared == 1:
		return "1 agent shared", "", "count"
	case shared > 1:
		return fmt.Sprintf("%d agents shared", shared), "", "count"
	}
	return "No agents shared yet", "", "none"
}

func crewTeamLaterTime(a, b string) bool {
	at, errA := time.Parse(time.RFC3339Nano, a)
	bt, errB := time.Parse(time.RFC3339Nano, b)
	return errA == nil && (errB != nil || at.After(bt))
}

// crewTeamFillDoing adds each teammate's line to the Team view. Only a member sees it: the daily summary is the Team's.
func crewTeamFillDoing(t crewTeam, viewer string, rows []crewTeamPanelReach, people []crewTeamTabPerson) {
	var briefing *crewTeamDigestBriefing
	if viewer == t.OwnerID || t.member(viewer) {
		briefing = crewTeamRecentBriefing(t.ProjectID, time.Now())
	}
	named := map[string]int{}
	for _, p := range people {
		named[strings.ToLower(strings.TrimSpace(p.Name))]++
	}
	for i := range people {
		p := &people[i]
		if p.You || p.Note == "invited" {
			continue
		}
		from := briefing
		if named[strings.ToLower(strings.TrimSpace(p.Name))] > 1 {
			from = nil
		}
		source := ""
		p.Doing, p.DoingAt, source = crewTeamDoingLine(from, rows, p.UserID, p.Name)
		key := "team_doing|" + t.ProjectID + "|" + viewer + "|" + p.UserID
		logOnChangeEvery(key, logOnChangeSteady, "[CREW_TEAM_TAB] project=%s viewer=%s person=%s event=doing_shown source=%s summary=%t", t.ProjectID, viewer, p.UserID, source, from != nil)
	}
}
