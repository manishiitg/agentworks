package server

import (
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

// crewTeamDoingLine is the line under a person in the Team panel: what the daily summary says they are on. Their agents
// are listed below it by the screen (owner, 11 Dec), so an agent's name never stands in for the person's work.
func crewTeamDoingLine(briefing *crewTeamDigestBriefing, name string) string {
	if briefing == nil || name == "" {
		return ""
	}
	var items []apicontract.TeamDigestPersonItem
	sections := 0
	for _, p := range briefing.People {
		if strings.EqualFold(strings.TrimSpace(strings.TrimSuffix(p.Name, "· Summaries only")), strings.TrimSpace(name)) {
			sections++
			items = p.Items
		}
	}
	if sections != 1 { // two people with one name: never put one's work under the other
		return ""
	}
	for _, status := range []string{"in_progress", "blocked"} {
		for _, item := range items {
			if item.Status == status {
				return item.Text
			}
		}
	}
	return ""
}

// crewTeamFillDoing adds each teammate's line to the Team view. Only a member sees it: the daily summary is the Team's.
func crewTeamFillDoing(t crewTeam, viewer string, people []crewTeamTabPerson) {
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
		p.Doing = crewTeamDoingLine(from, p.Name)
		key := "team_doing|" + t.ProjectID + "|" + viewer + "|" + p.UserID
		logOnChangeEvery(key, logOnChangeSteady, "[CREW_TEAM_TAB] project=%s viewer=%s person=%s event=doing_shown line=%t summary=%t", t.ProjectID, viewer, p.UserID, p.Doing != "", from != nil)
	}
}
