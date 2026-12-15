package server

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// The Team's issue trackers are found from its agents' work (owner, 12 Dec, approved `team-tracker-found` mockup):
// a place where agents of at least two people linked issues in the last two weeks is a tracker, next to the one a
// person set in the Ship it file. Nobody configures anything. The links are the work context each turn already
// captures from its tool calls (crew_team_work_context.go), never chat text. Only the place, the people's IDs and the
// day are kept, in the Team's own server folder.

const (
	crewTeamTrackerWindow    = 14 * 24 * time.Hour
	crewTeamTrackerMinPeople = 2
	crewTeamTrackersFile     = "trackers-seen.json"
)

// crewTeamTrackersSeen: per Team, tracker address -> person -> last day (YYYY-MM-DD) one of their agents linked an
// issue there.
var crewTeamTrackersSeen = struct {
	sync.Mutex
	loaded map[string]bool
	seen   map[string]map[string]map[string]string
}{loaded: map[string]bool{}, seen: map[string]map[string]map[string]string{}}

// trackerOfIssue is the tracker an issue link belongs to and its plain name, or "" for a link that is not an issue in
// a tracker we know (a Notion page is a page, not an issue).
func trackerOfIssue(issue string) (base, name string) {
	u, err := url.Parse(strings.TrimSpace(issue))
	if err != nil || u.Host == "" {
		return "", ""
	}
	host := strings.ToLower(u.Host)
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch {
	case host == "github.com" && len(parts) >= 4 && parts[2] == "issues":
		return "https://github.com/" + parts[0] + "/" + parts[1] + "/issues", "GitHub issues · " + parts[0] + "/" + parts[1]
	case host == "linear.app" && len(parts) >= 3 && parts[1] == "issue":
		return "https://linear.app/" + parts[0], "Linear · " + parts[0]
	case strings.HasSuffix(host, ".atlassian.net") && len(parts) >= 2 && parts[0] == "browse":
		return "https://" + host + "/browse", "Jira · " + strings.TrimSuffix(host, ".atlassian.net")
	case host == "gitlab.com":
		for i := range parts {
			if parts[i] == "-" && i+1 < len(parts) && parts[i+1] == "issues" && i > 0 {
				return "https://gitlab.com/" + strings.Join(parts[:i], "/") + "/-/issues", "GitLab issues · " + strings.Join(parts[:i], "/")
			}
		}
	}
	return "", ""
}

func crewTeamTrackersPath(project string) string {
	dir, err := crewTeamDir(project)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, crewTeamTrackersFile)
}

// crewTeamTrackersLocked returns the Team's record, read from disk the first time. Callers hold the lock.
func crewTeamTrackersLocked(project string) map[string]map[string]string {
	if !crewTeamTrackersSeen.loaded[project] {
		crewTeamTrackersSeen.loaded[project] = true
		seen := map[string]map[string]string{}
		if p := crewTeamTrackersPath(project); p != "" {
			if raw, err := os.ReadFile(p); err == nil {
				_ = json.Unmarshal(raw, &seen)
			}
		}
		crewTeamTrackersSeen.seen[project] = seen
	}
	return crewTeamTrackersSeen.seen[project]
}

// noteCrewTeamIssueLink records that one of person's agents in this Team works on issue. It writes only when a person
// is new at a tracker or their day changes, so a Team panel poll costs nothing.
func noteCrewTeamIssueLink(project, person, issue string, now time.Time) {
	base, _ := trackerOfIssue(issue)
	if base == "" || project == "" || person == "" {
		return
	}
	day := now.UTC().Format("2006-01-02")
	crewTeamTrackersSeen.Lock()
	defer crewTeamTrackersSeen.Unlock()
	seen := crewTeamTrackersLocked(project)
	if seen[base][person] == day {
		return
	}
	if seen[base] == nil {
		seen[base] = map[string]string{}
	}
	seen[base][person] = day
	oldest := now.Add(-crewTeamTrackerWindow).UTC().Format("2006-01-02")
	for b, people := range seen {
		for p, d := range people {
			if d < oldest {
				delete(people, p)
			}
		}
		if len(people) == 0 {
			delete(seen, b)
		}
	}
	if p := crewTeamTrackersPath(project); p != "" {
		if raw, err := json.Marshal(seen); err == nil {
			_ = writeFileAtomic(p, raw)
		}
	}
}

// crewTeamTrackers are the places this Team tracks work: the Ship it file's tracker, then those found from its
// agents' work, most people first. Empty while the Team is off.
func crewTeamTrackers(team crewTeam, now time.Time) []apicontract.TeamTracker {
	out := []apicontract.TeamTracker{}
	if !team.On {
		return out
	}
	set := crewTeamTracker(team)
	if set != "" {
		out = append(out, apicontract.TeamTracker{URL: set, Name: trackerName(set)})
	}
	oldest := now.Add(-crewTeamTrackerWindow).UTC().Format("2006-01-02")
	crewTeamTrackersSeen.Lock()
	found := []apicontract.TeamTracker{}
	for base, people := range crewTeamTrackersLocked(team.ProjectID) {
		count := 0
		for person, day := range people {
			if day >= oldest && team.member(person) {
				count++
			}
		}
		if count < crewTeamTrackerMinPeople {
			continue
		}
		if set != "" && issueInTracker(base+"/1", set) {
			out[0].Found, out[0].People = true, count
			continue
		}
		found = append(found, apicontract.TeamTracker{URL: base, Name: trackerName(base), Found: true, People: count})
	}
	crewTeamTrackersSeen.Unlock()
	sort.Slice(found, func(i, j int) bool {
		if found[i].People != found[j].People {
			return found[i].People > found[j].People
		}
		return found[i].URL < found[j].URL
	})
	out = append(out, found...)
	urls := []string{}
	for _, t := range out {
		urls = append(urls, t.URL)
	}
	logOnChangeEvery("team_trackers:"+team.ProjectID, logOnChangeSteady, "[WORK_CONTEXT] event=team_trackers project=%s set=%t found=%d trackers=%q", team.ProjectID, set != "", len(found), strings.Join(urls, ","))
	return out
}

// trackerName is a tracker's plain name ("GitHub issues · acme/app"), or its address when it is not one we know.
func trackerName(base string) string {
	for _, probe := range []string{"/1", "/issue/X-1", "/X-1"} {
		if b, name := trackerOfIssue(strings.TrimRight(base, "/") + probe); b != "" {
			return name
		}
	}
	return base
}

// issueInTeamTrackers: the issue is in one of the Team's trackers.
func issueInTeamTrackers(issue string, trackers []apicontract.TeamTracker) bool {
	for _, t := range trackers {
		if issueInTracker(issue, t.URL) {
			return true
		}
	}
	return false
}
