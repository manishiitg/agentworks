package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
)

// "Catch me up on <Team>" (#8127, Phase 3; owner, 14 Dec: no new page or panel switch, the person asks their own agent
// in any chat; 15 Dec: people who aren't admins catch up this way, the Overview board is for admins). One tool action,
// team_sync / crew_team_sync action=company_team_catch_up, gives a short digest across the online projects whose People
// hold that company Team, only the ones the caller works in. Each project's part is built from the same reads as the
// Team panel and Teams overview: crewTeamOverviewOf (who did what, who is working now, decisions), the Team's asks
// (crewTeamTasks: what is waiting on whom, what is stuck) and the caller's Needs-you cards (the live view's Needs).
// Nothing is written and no chat text is logged.

const (
	companyTeamCatchUpPage  = 5 // projects per reply; next_offset pages the rest
	companyTeamCatchUpItems = 4 // rows per list in one project
)

type companyTeamCatchUpTask struct {
	What    string `json:"what"`
	On      string `json:"on,omitempty"`
	AskedBy string `json:"asked_by,omitempty"`
	State   string `json:"state"`
}

type companyTeamCatchUpPerson struct {
	Person  string `json:"person"`
	Did     string `json:"did,omitempty"`
	Last    string `json:"last,omitempty"`
	Working bool   `json:"working_now,omitempty"`
}

type companyTeamCatchUpProject struct {
	Project    string                     `json:"project"`
	NeedsYou   []companyTeamCatchUpTask   `json:"needs_you,omitempty"`
	Stuck      []companyTeamCatchUpTask   `json:"stuck,omitempty"`
	Waiting    []companyTeamCatchUpTask   `json:"waiting,omitempty"`
	WorkingNow []string                   `json:"working_now,omitempty"`
	People     []companyTeamCatchUpPerson `json:"people,omitempty"`
	Decisions  []string                   `json:"decisions,omitempty"`
	More       string                     `json:"more,omitempty"`
	Quiet      bool                       `json:"quiet,omitempty"`
	Note       string                     `json:"note,omitempty"`
}

type companyTeamCatchUpReply struct {
	Team       string                      `json:"team"`
	Period     string                      `json:"period"`
	Projects   []companyTeamCatchUpProject `json:"projects"`
	Total      int                         `json:"total_projects"`
	NextOffset int                         `json:"next_offset,omitempty"`
	NotYours   string                      `json:"not_included,omitempty"`
	Hint       string                      `json:"hint"`
}

// companyTeamCatchUp answers company_team_catch_up for claims: team is a company Team's name (or its team_id), period
// day (today) or week, offset the first project of the page.
func (api *StreamingAPI) companyTeamCatchUp(ctx context.Context, claims *UserClaims, team, period string, offset int) (any, *companyTeamsRefusal) {
	viewer := ""
	if claims != nil {
		viewer = claims.UserID
	}
	rawPeriod := strings.TrimSpace(period)
	if strings.EqualFold(rawPeriod, "today") {
		period = "day"
	}
	period, label, _ := crewTeamOverviewWindow(period)
	team, offset = strings.TrimSpace(team), max(offset, 0)
	teamID, projects := "", 0
	logLine := func(outcome, reason string) {
		log.Printf("[COMPANY_TEAMS] event=catch_up team=%s viewer=%s projects=%d period=%s outcome=%s reason=%s", teamID, logUsernameForUserID(viewer), projects, period, outcome, reason)
	}
	refuse := func(status int, reason, message string) (any, *companyTeamsRefusal) {
		logLine("refused", reason)
		return nil, &companyTeamsRefusal{status: status, code: reason, message: message}
	}
	if !companyTeamsOn() {
		featureFlagRefused(companyTeamsFlag, "company_team_catch_up")
		return refuse(http.StatusNotFound, "feature_off", companyTeamsOffLine)
	}
	if !companyTeamsCanUse(claims) {
		return refuse(http.StatusForbidden, "not_company_member", "Only people with project access on this server use company Teams. Ask an admin to give you project access.")
	}
	all, err := readCompanyTeams()
	if err != nil {
		return refuse(http.StatusInternalServerError, "read_failed", "Your Teams could not be read. Try again.")
	}
	mine := []companyTeam{}
	for _, t := range all {
		if slices.Contains(t.Members, viewer) {
			mine = append(mine, t)
		}
	}
	names := make([]string, 0, len(mine))
	for _, t := range mine {
		names = append(names, t.Name)
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	yours := "You aren't in a Team yet. Ask a teammate to add you in Organization › Teams, or ask me to catch you up on one project."
	if len(names) > 0 {
		yours = "Your Teams: " + strings.Join(names, ", ") + "."
	}
	var picked companyTeam
	found := false
	switch {
	case (strings.EqualFold(team, "all") || (team == "" && len(mine) > 1)) && personalMCPCatchUpOn():
		// Multi-Team catch up (#8986): delegate to the unified pure-read aggregator instead of refusing 400 no_team.
		since := rawPeriod
		if strings.EqualFold(since, "today") {
			since = "day"
		}
		if since == "" {
			since = "unread"
		}
		reply, refusal := api.personalMCPCatchUp(ctx, claims, personalMCPCatchUpRequest{
			Team:   "all",
			Since:  since,
			Offset: offset,
			Format: "json",
		})
		if refusal != nil {
			return nil, refusal
		}
		return reply, nil
	case team == "" && len(mine) == 1:
		picked, found = mine[0], true
	case team != "":
		at := slices.IndexFunc(all, func(t companyTeam) bool { return t.ID == team || strings.EqualFold(t.Name, team) })
		if at >= 0 {
			picked, found = all[at], true
		}
	}
	if !found {
		if team == "" {
			return refuse(http.StatusBadRequest, "no_team", "Say which Team to catch up on. "+yours)
		}
		return refuse(http.StatusNotFound, "team_not_found", "There is no Team called "+team+". "+yours)
	}
	teamID = picked.ID
	if !slices.Contains(picked.Members, viewer) {
		line := "You aren't in the " + picked.Name + " Team, so there is no catch up on it for you. Ask someone in it to add you in Organization › Teams, or catch up on a project you work in. " + yours
		if claimsIsAdmin(claims) {
			line += " As an admin, you also see every Team on the Teams overview."
		}
		return refuse(http.StatusForbidden, "not_in_team", line)
	}
	linked := companyTeamsProjects(viewer)[picked.ID]
	open := []companyTeamProjectView{}
	for _, p := range linked {
		if p.CanOpen {
			open = append(open, p)
		}
	}
	projects = len(open)
	if len(open) == 0 {
		logLine("empty", "no_project")
		return companyTeamCatchUpReply{Team: picked.Name, Period: label, Projects: []companyTeamCatchUpProject{},
			Hint: "No project has the " + picked.Name + " Team in its People yet. Tell your person they can add the Team to a project from that project's People list (+ Add a person or Team)."}, nil
	}
	out := companyTeamCatchUpReply{Team: picked.Name, Period: label, Projects: []companyTeamCatchUpProject{}, Total: len(open),
		Hint: "Lead with what needs your person, then what is stuck and what is waiting on whom, then who did what. One or two lines per project, named; put quiet projects together in one line at the end. This comes from each project's asks, chats and decisions; for more on one project, look in its chat or its People panel. With next_offset, say more projects follow and fetch them if asked."}
	if n := len(linked) - len(open); n > 0 {
		out.NotYours = fmt.Sprintf("%d more %s of this Team %s not included because you don't work there; its owner can add you from its People list.", n, plural(n, "project", "projects"), plural(n, "is", "are"))
	}
	var store *agentMessageStore
	if s, err := readAgentMessageSnapshot(ctx); err == nil {
		store = &s
	}
	if offset >= len(open) {
		offset = 0
	}
	end := min(len(open), offset+companyTeamCatchUpPage)
	for _, p := range open[offset:end] {
		out.Projects = append(out.Projects, companyTeamCatchUpOne(ctx, p, viewer, period, store))
	}
	if end < len(open) {
		out.NextOffset = end
	}
	logLine("shown", "none")
	return out, nil
}

// companyTeamCatchUpOne is one project's part of the digest, from its Team record, for viewer.
func companyTeamCatchUpOne(ctx context.Context, p companyTeamProjectView, viewer, period string, store *agentMessageStore) companyTeamCatchUpProject {
	row := companyTeamCatchUpProject{Project: p.Name}
	t, err := readCrewTeamCtx(ctx, p.ID)
	if err != nil || !crewTeamReachOpen(t, viewer) {
		row.Quiet, row.Note = true, "Nothing is recorded here yet: its Team asks and activity start once someone works in it."
		return row
	}
	live := crewTeamLiveFor(ctx, t, teamAgentsByPerson(ctx, t, viewer), viewer)
	overview := crewTeamOverviewOf(ctx, t, live, viewer, period, true)
	more := 0
	clip := func(n int) int {
		if n > companyTeamCatchUpItems {
			more += n - companyTeamCatchUpItems
			return companyTeamCatchUpItems
		}
		return n
	}
	for _, need := range live.Needs[:clip(len(live.Needs))] {
		row.NeedsYou = append(row.NeedsYou, companyTeamCatchUpTask{What: firstLineClip(need.Line, 140), AskedBy: companyTeamCatchUpAsker(need.Person, need.Agent), State: "waiting for your answer"})
	}
	if store != nil {
		stuck, waiting := []companyTeamCatchUpTask{}, []companyTeamCatchUpTask{}
		for _, task := range crewTeamTasks(ctx, t, viewer, *store) {
			if task.ForMe { // a card for the viewer is in needs_you
				continue
			}
			item := companyTeamCatchUpTask{What: firstLineClip(task.Title, 140), On: companyTeamCatchUpOn(task), AskedBy: task.AskedBy, State: companyTeamCatchUpState(task.State)}
			switch task.State {
			case "blocked", "stalled":
				stuck = append(stuck, item)
			case "open", "in_progress", "needs_you", agentTaskAwaitingParent:
				waiting = append(waiting, item)
			}
		}
		row.Stuck, row.Waiting = stuck[:clip(len(stuck))], waiting[:clip(len(waiting))]
	}
	for _, now := range overview.Now {
		line := now.Person + " with " + now.Agent
		if now.Title != "" {
			line += " on “" + now.Title + "”"
		}
		row.WorkingNow = append(row.WorkingNow, line)
	}
	people := []companyTeamCatchUpPerson{}
	for _, person := range overview.People {
		if person.Done == "" && person.Working == 0 {
			continue
		}
		one := companyTeamCatchUpPerson{Person: person.Person, Did: person.Done, Working: person.Working > 0}
		if person.Last != nil {
			one.Last = firstLineClip(person.Last.Line, 140)
		}
		people = append(people, one)
	}
	row.People = people[:clip(len(people))]
	decisions := slices.Clone(overview.Decisions)
	slices.SortFunc(decisions, func(a, b crewTeamOverviewItem) int { return b.At.Compare(a.At) })
	for _, d := range decisions[:clip(len(decisions))] {
		row.Decisions = append(row.Decisions, d.Person+" decided “"+d.Line+"”")
	}
	if more > 0 {
		row.More = fmt.Sprintf("%d more %s in this project's Team panel.", more, plural(more, "item", "items"))
	}
	row.Quiet = len(row.NeedsYou)+len(row.Stuck)+len(row.Waiting)+len(row.WorkingNow)+len(row.People)+len(row.Decisions) == 0
	return row
}

func companyTeamCatchUpAsker(person, agent string) string {
	switch {
	case person != "" && agent != "":
		return person + "'s " + agent
	case agent != "":
		return agent
	}
	return person
}

// companyTeamCatchUpOn is who an ask waits on: your agent, a teammate's agent, or a person.
func companyTeamCatchUpOn(task crewTeamTask) string {
	switch {
	case task.Agent != "" && task.Mine:
		return "your " + task.Agent
	case task.Agent != "":
		return companyTeamCatchUpAsker(task.Person, task.Agent)
	}
	return task.Person
}

func companyTeamCatchUpState(state string) string {
	switch state {
	case "open":
		return "not started"
	case "in_progress":
		return "in progress"
	case "needs_you":
		return "waiting for a person's answer"
	case agentTaskAwaitingParent:
		return "waiting for the agent that asked"
	case "stalled":
		return "no reply for a while"
	}
	return state
}

// withCompanyTeamCatchUpProps adds company_team_catch_up's arguments to the team_sync and crew_team_sync schemas where
// the flag is on (a flag is fixed per installation, so the tool list stays the same from turn to turn).
func withCompanyTeamCatchUpProps(props map[string]any) map[string]any {
	if !companyTeamsOn() {
		return props
	}
	props["team"] = externalString("company_team_catch_up: the company Team's name, as the person says it (or its team_id), or \"all\" for every Team you belong to. Left out, catches up across all your Teams (or your only Team).")
	if _, ok := props["offset"]; !ok {
		props["offset"] = map[string]any{"type": "integer", "minimum": 0, "description": "company_team_catch_up: where the page of projects starts (next_offset from the previous reply)."}
	}
	return props
}
