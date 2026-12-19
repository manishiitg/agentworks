package server

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// crewTeamTodayWindow is how far back a person's agents count as "today" in the Team panel (#8102).
const crewTeamTodayWindow = 24 * time.Hour

// crewTeamPanelFor is the Team panel without tabs (owner approved 14 Dec, #8102), for everyone (owner, 19:14: no test flag): each
// person's today line, how many people are online, the ⚙ menu and the slim onboarding lines. The app only shows it.
func crewTeamPanelFor(ctx context.Context, t crewTeam, viewer string, out *crewTeamTabReply, people []crewTeamAgentsPerson) *apicontract.TeamPanelView {
	// One ⚙ menu for a Mac Team and an online Team (owner via Team Module Manager, 14 Dec): Team context, setups and
	// Team files all live in the same Team folder for both kinds.
	if out.PanelKind != "mac_team" && out.PanelKind != "online_team" {
		return nil
	}
	counts := crewTeamFillToday(out, people, time.Now())
	panel := &apicontract.TeamPanelView{Menu: []apicontract.TeamPanelMenuItem{}}
	today := 0
	byPerson := make([]string, 0, len(out.People))
	onlinePeople := []string{}
	for _, p := range out.People {
		byPerson = append(byPerson, fmt.Sprintf("%s:%d", p.UserID, counts[p.UserID]))
		if p.You || p.Note == "invited" {
			continue // the panel lists joined teammates only (owner, 22:53: "Hide myself from the list"); counts follow it
		}
		if p.Presence != nil && p.Presence.Online {
			panel.Online++
			src := "twin"
			if live, liveSrc, _, _, _ := crewProjectPersonOnline(t.ProjectID, p.UserID); live && liveSrc != "" {
				src = liveSrc
			}
			onlinePeople = append(onlinePeople, fmt.Sprintf("%s:%s", p.UserID, src))
		}
		if p.Today != "" {
			today++
		}
	}
	steps := 0
	claims := GetUserFromContext(ctx)
	if claims == nil || claims.UserID != viewer {
		claims = &UserClaims{UserID: viewer}
	}
	panel.Setups = t.On
	if t.On {
		panel.Onboarding, _ = crewChecklistToDo(claims, t)
		if data, err := readCrewChecklists(t.ProjectID); err == nil {
			steps = len(data.Setups)
		}
	}
	sources := 0
	if dir, err := crewTeamDir(t.ProjectID); err == nil {
		if book, err := readTeamSources(dir); err == nil {
			sources = len(book.Sources)
		}
	}
	note := "Let the agent fill it"
	if sources == 1 {
		note = "1 source"
	} else if sources > 1 {
		note = fmt.Sprintf("%d sources", sources)
	}
	panel.Menu = append(panel.Menu, apicontract.TeamPanelMenuItem{Key: "context", Label: "Team context", Note: note},
		apicontract.TeamPanelMenuItem{Key: "sync", Label: "Files", Note: "Instructions"})
	owner := viewer == t.OwnerID
	// Everyone who may set up the project can open the full list, even with nothing left to do (owner, 19 Dec): the panel's
	// own row goes away then.
	if t.On && (owner || steps > 0 || !crewOnboardingProjectUser(t.ProjectID, viewer)) {
		panel.Menu = append(panel.Menu, apicontract.TeamPanelMenuItem{Key: "onboarding", Label: "Recommended"})
	}
	panel.SetUpOnboarding = t.On && owner && steps == 0 && !crewTeamOnboardingHintDismissed(viewer, t.ProjectID)
	// Where company Teams are on (#8127) the panel is titled with the project, not "Team · <name>". This server hosts the
	// Team, so a Mac project's panel follows this server's switch, not the Mac's.
	running, runningNames := 0, []string(nil) // logged on the team_panel line below (#8127)
	if companyTeamsOn() {
		// The People list is the one place for members (#8127): each teammate whose agent runs a turn now gets a green dot.
		panel.CompanyTeams = true
		running, runningNames = crewTeamMarkRunning(out, people)
		panel.Header = crewTeamProjectName(t.ProjectID)
		if panel.Header == "Project" && strings.TrimSpace(t.Name) != "" {
			panel.Header = strings.TrimSpace(t.Name) // a Mac project's name, as its Team was named after it
		}
	}
	panel.Menu = append(panel.Menu, apicontract.TeamPanelMenuItem{Key: "settings", Label: "Team settings"})
	keys := make([]string, 0, len(panel.Menu))
	for _, item := range panel.Menu {
		keys = append(keys, item.Key)
	}
	logOnChange("team_panel|"+t.ProjectID+"|"+viewer, "[CREW_TEAM] event=team_panel project=%s viewer=%s kind=%s people=%d active_today=%d online=%d online_people=%s today_by_person=%s menu=%s onboarding=%d set_up_onboarding=%t steps=%d running=%d running_people=%s", t.ProjectID, viewer, out.PanelKind, len(out.People), today, panel.Online, strings.Join(onlinePeople, ","), strings.Join(byPerson, ","), strings.Join(keys, ","), panel.Onboarding, panel.SetUpOnboarding, steps, running, strings.Join(runningNames, ","))
	return panel
}

// crewTeamFillToday sets each person's today line from all their registered agents' newest work (owner, 22:51-22:53: the
// line read only the rows the viewer can reach, so someone working in their own chats read Quiet today). A chat the
// viewer may see gives its title, else its last message; a chat private to its person still counts, as "Working in a
// private chat", so its title never leaks. No line means "Quiet today". It returns each person's agents active today.
func crewTeamFillToday(out *crewTeamTabReply, people []crewTeamAgentsPerson, now time.Time) map[string]int {
	type latest struct {
		line string
		at   time.Time
	}
	best, counts := map[string]latest{}, map[string]int{}
	consider := func(person string, preview apicontract.SidebarMessagePreview) {
		at, err := time.Parse(time.RFC3339, preview.LastMessageAt)
		line := strings.TrimSpace(firstNonEmptyTrimmed(preview.Title, preview.LastMessage))
		if err != nil || person == "" || line == "" || now.Sub(at) > crewTeamTodayWindow {
			return
		}
		counts[person]++
		if cur, ok := best[person]; !ok || at.After(cur.at) {
			best[person] = latest{line: line, at: at}
		}
	}
	for _, row := range out.Reachable {
		consider(row.PersonID, row.SidebarMessagePreview)
	}
	seen := map[string]bool{}
	for _, row := range out.Reachable {
		seen[row.ID] = row.ID != ""
	}
	for _, row := range out.Agents {
		if row.ID == "" || !seen[row.ID] {
			seen[row.ID] = true
			consider(row.OwnerID, row.SidebarMessagePreview)
		}
	}
	for _, p := range people {
		for _, a := range p.Agents {
			if a.ID == "" || seen[a.ID] || a.lastWorkedAt.IsZero() {
				continue
			}
			seen[a.ID] = true
			consider(p.UserID, apicontract.SidebarMessagePreview{Title: "Working in a private chat", LastMessageAt: a.lastWorkedAt.UTC().Format(time.RFC3339)})
		}
	}
	for i := range out.People {
		if b, ok := best[out.People[i].UserID]; ok {
			line := strings.Join(strings.Fields(b.line), " ")
			if utf8.RuneCountInString(line) > 120 {
				line = string([]rune(line)[:119]) + "…"
			}
			out.People[i].Today, out.People[i].TodayAt = line, b.at.UTC().Format(time.RFC3339)
		}
	}
	return counts
}

// crewTeamMarkRunning marks each person with an agent running a turn right now, from the agents this request already
// read: any of their chats, a private one too (only the dot shows, never its title). It returns how many teammates (not
// the viewer, who isn't listed) are running, and their IDs for the log.
func crewTeamMarkRunning(out *crewTeamTabReply, people []crewTeamAgentsPerson) (int, []string) {
	running := map[string]bool{}
	for _, p := range people {
		for _, a := range p.Agents {
			if a.Activity == "running" {
				running[p.UserID] = true
				break
			}
		}
	}
	for _, row := range out.Agents {
		if row.Activity == "running" && row.OwnerID != "" {
			running[row.OwnerID] = true
		}
	}
	for _, row := range out.Reachable {
		if row.Activity == "running" && row.PersonID != "" {
			running[row.PersonID] = true
		}
	}
	ids := []string{}
	for i := range out.People {
		out.People[i].Running = running[out.People[i].UserID]
		if out.People[i].Running && !out.People[i].You {
			ids = append(ids, out.People[i].UserID)
		}
	}
	return len(ids), ids
}

// The owner's "Not now" on the line that offers to set this up for new teammates hides it for good (#8102); it stays reachable from
// ⚙ › Recommended. Kept with the person's other Team notices.
func crewTeamOnboardingHintKey(project string) string { return "onboarding_hint:" + project }

func crewTeamOnboardingHintDismissed(person, project string) bool {
	dismissed := false
	_ = teamPluginNotices(person, func(notices map[string]string) bool {
		dismissed = notices[crewTeamOnboardingHintKey(project)] != ""
		return false
	})
	return dismissed
}

func crewTeamDismissOnboardingHint(person, project string) error {
	err := teamPluginNotices(person, func(notices map[string]string) bool {
		notices[crewTeamOnboardingHintKey(project)] = time.Now().UTC().Format(time.RFC3339)
		return true
	})
	reason := ""
	if err != nil {
		reason = " reason=save_failed"
	}
	logOnChange("onboarding_hint|"+project+"|"+person, "[CREW_TEAM] event=onboarding_hint_dismissed project=%s person=%s ok=%t%s", project, person, err == nil, reason)
	return err
}
