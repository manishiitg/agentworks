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
func crewTeamPanelFor(ctx context.Context, t crewTeam, viewer string, out *crewTeamTabReply) *apicontract.TeamPanelView {
	// One ⚙ menu for a Mac Team and an online Team (owner via Team Module Manager, 14 Dec): Team context, setups and
	// Team files all live in the same Team folder for both kinds.
	if out.PanelKind != "mac_team" && out.PanelKind != "online_team" {
		return nil
	}
	crewTeamFillToday(out, time.Now())
	panel := &apicontract.TeamPanelView{Menu: []apicontract.TeamPanelMenuItem{}}
	today := 0
	for _, p := range out.People {
		if p.You || (p.Presence != nil && p.Presence.Online) {
			panel.Online++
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
	panel.Onboarding, _ = crewChecklistToDo(claims, t)
	if data, err := readCrewChecklists(t.ProjectID); err == nil {
		steps = len(data.Setups)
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
	if owner || steps > 0 {
		panel.Menu = append(panel.Menu, apicontract.TeamPanelMenuItem{Key: "onboarding", Label: "Onboarding steps"})
	}
	panel.SetUpOnboarding = owner && steps == 0 && !crewTeamOnboardingHintDismissed(viewer, t.ProjectID)
	panel.Menu = append(panel.Menu, apicontract.TeamPanelMenuItem{Key: "settings", Label: "Team settings"})
	keys := make([]string, 0, len(panel.Menu))
	for _, item := range panel.Menu {
		keys = append(keys, item.Key)
	}
	logOnChange("team_panel|"+t.ProjectID+"|"+viewer, "[CREW_TEAM] event=team_panel project=%s viewer=%s kind=%s people=%d active_today=%d online=%d menu=%s onboarding=%d set_up_onboarding=%t steps=%d", t.ProjectID, viewer, out.PanelKind, len(out.People), today, panel.Online, strings.Join(keys, ","), panel.Onboarding, panel.SetUpOnboarding, steps)
	return panel
}

// crewTeamFillToday sets each person's today line from their agents' newest work in the reach rows the viewer already
// may see: the chat title, else the last message, with when it happened. No line means "Quiet today".
func crewTeamFillToday(out *crewTeamTabReply, now time.Time) {
	type latest struct {
		line string
		at   time.Time
	}
	best := map[string]latest{}
	for _, row := range out.Reachable {
		at, err := time.Parse(time.RFC3339, row.LastMessageAt)
		line := strings.TrimSpace(firstNonEmptyTrimmed(row.Title, row.LastMessage))
		if err != nil || row.PersonID == "" || line == "" || now.Sub(at) > crewTeamTodayWindow {
			continue
		}
		if cur, ok := best[row.PersonID]; !ok || at.After(cur.at) {
			best[row.PersonID] = latest{line: line, at: at}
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
}

// The owner's "Not now" on "Set up onboarding for new teammates" hides it for good (#8102); it stays reachable from
// ⚙ › Onboarding steps. Kept with the person's other Team notices.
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
