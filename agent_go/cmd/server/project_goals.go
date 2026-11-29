package server

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// Goals in Project tasks (owner, 29 Nov): a target the lead works toward, such
// as "X followers to 5,000 by 31 March". The lead saves it, records a reading
// of the number each day (from a schedule it sets up), plans tasks for it
// (task goal_id) and says what it is trying and what worked. The server works
// out progress, the needed pace and on track or behind, so the panel and the
// lead read the same thing.

const (
	projectGoalsMax       = 6
	projectGoalTriesMax   = 8
	projectGoalPointsKept = 400
	projectGoalPointsSent = 60
)

type projectGoalTry struct {
	What   string `json:"what"`
	Result string `json:"result,omitempty"`
	State  string `json:"state,omitempty"` // keep, testing or stopped
}

type projectGoalPoint struct {
	At    int64   `json:"at"`
	Value float64 `json:"value"`
}

type projectGoal struct {
	ID       string             `json:"id"`
	Name     string             `json:"name"`
	Unit     string             `json:"unit,omitempty"`
	Start    float64            `json:"start"`
	Target   float64            `json:"target"`
	Due      string             `json:"due,omitempty"` // YYYY-MM-DD
	Measured string             `json:"measured,omitempty"`
	Rules    string             `json:"rules,omitempty"`
	Trying   string             `json:"trying,omitempty"`
	Tries    []projectGoalTry   `json:"tries,omitempty"`
	Points   []projectGoalPoint `json:"points,omitempty"`
	State    string             `json:"state,omitempty"` // "" while worked on, reached or dropped
	Created  int64              `json:"created_at"`
}

// crewPanelProjectGoal is a goal as the panel and the lead read it.
type crewPanelProjectGoal struct {
	projectGoal
	Now        float64 `json:"now"`
	Status     string  `json:"status"`             // on_track, behind, reached, dropped, or "" without a due date or reading
	Expected   float64 `json:"expected,omitempty"` // where the number should be today for the due date
	PerDay     float64 `json:"per_day,omitempty"`  // the pace so far
	NeedPerDay float64 `json:"need_per_day,omitempty"`
	DaysLeft   int     `json:"days_left,omitempty"`
	OpenTasks  int     `json:"open_tasks,omitempty"`
	LastRead   int64   `json:"last_read_at,omitempty"`
	QuietDays  int     `json:"quiet_days,omitempty"` // whole days without a reading on a goal still worked on; set from 2 days
}

// A goal is read once a day, so a worked-on goal with no reading for two days
// means the lead's reading schedule stopped; the panel says so instead of
// showing a number that silently stopped moving.
const projectGoalQuietAfter = 2 * 24 * time.Hour

func projectGoalNumber(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

func projectGoalView(list projectTaskList, g projectGoal, now time.Time) crewPanelProjectGoal {
	view := crewPanelProjectGoal{projectGoal: g, Now: g.Start}
	if n := len(g.Points); n > 0 {
		view.Now = g.Points[n-1].Value
		view.LastRead = g.Points[n-1].At
		if n > projectGoalPointsSent {
			view.Points = g.Points[n-projectGoalPointsSent:]
		}
		if days := float64(g.Points[n-1].At-g.Points[0].At) / 86400; days >= 1 {
			view.PerDay = math.Round((g.Points[n-1].Value-g.Points[0].Value)/days*100) / 100
		}
	}
	if since := g.Created; g.State == "" && since > 0 {
		if view.LastRead > 0 {
			since = view.LastRead
		}
		if quiet := now.Sub(time.Unix(since, 0)); quiet >= projectGoalQuietAfter {
			view.QuietDays = int(quiet / (24 * time.Hour))
		}
	}
	for _, t := range list.Tasks {
		if t.Goal == g.ID && !list.done(t) {
			view.OpenTasks++
		}
	}
	dir := 1.0
	if g.Target < g.Start {
		dir = -1
	}
	switch {
	case g.State != "":
		view.Status = g.State
		return view
	case (view.Now-g.Target)*dir >= 0 && len(g.Points) > 0:
		view.Status = "reached"
		return view
	}
	due, err := time.ParseInLocation("2006-01-02", g.Due, time.Local)
	if err != nil || g.Created == 0 {
		return view
	}
	end := due.Add(24 * time.Hour)
	total, elapsed := end.Sub(time.Unix(g.Created, 0)).Hours(), now.Sub(time.Unix(g.Created, 0)).Hours()
	frac := 1.0
	if total > 0 {
		frac = math.Max(0, math.Min(1, elapsed/total))
	}
	view.Expected = math.Round((g.Start+(g.Target-g.Start)*frac)*100) / 100
	if left := end.Sub(now).Hours() / 24; left > 0 {
		view.DaysLeft = int(math.Ceil(left))
		view.NeedPerDay = math.Round((g.Target-view.Now)/left*100) / 100
	}
	if len(g.Points) == 0 {
		return view
	}
	if (view.Now-view.Expected)*dir >= 0 {
		view.Status = "on_track"
	} else {
		view.Status = "behind"
	}
	return view
}

func projectGoalViews(list projectTaskList, all bool) []crewPanelProjectGoal {
	out := []crewPanelProjectGoal{}
	now := time.Now()
	for _, g := range list.Goals {
		if all || g.State != "dropped" {
			out = append(out, projectGoalView(list, g, now))
		}
	}
	return out
}

func projectGoalFloat(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

// projectGoalSet adds or changes one goal from task_settings {goal: {...}}.
func projectGoalSet(list *projectTaskList, raw map[string]interface{}, by string, now int64) (projectGoal, error) {
	id, name := feedText(raw["id"], 20), feedText(raw["name"], 60)
	at := -1
	for i, g := range list.Goals {
		if (id != "" && g.ID == id) || (id == "" && name != "" && strings.EqualFold(g.Name, name)) {
			at = i
		}
	}
	if at < 0 {
		if id != "" {
			return projectGoal{}, errors.New("goal not found; read tasks for the goals and their ids, or leave id out to add one")
		}
		target, ok := projectGoalFloat(raw["target"])
		if name == "" || !ok {
			return projectGoal{}, errors.New("a new goal needs a name and a target number")
		}
		active := 0
		for _, g := range list.Goals {
			if g.State == "" {
				active++
			}
		}
		if active >= projectGoalsMax {
			return projectGoal{}, errors.New("a project works toward at most 6 goals at once; mark one reached or dropped first")
		}
		start, ok := projectGoalFloat(raw["start"])
		if !ok {
			start, _ = projectGoalFloat(raw["value"])
		}
		list.NextGoal++
		list.Goals = append(list.Goals, projectGoal{ID: "g" + strconv.Itoa(list.NextGoal), Name: name, Start: start, Target: target, Created: now})
		at = len(list.Goals) - 1
		list.move(by, "goal", "Set goal "+name+": "+projectGoalNumber(target), "", now)
	}
	g := &list.Goals[at]
	if name != "" {
		g.Name = name
	}
	if v, ok := projectGoalFloat(raw["target"]); ok {
		g.Target = v
	}
	if v, ok := projectGoalFloat(raw["start"]); ok {
		g.Start = v
	}
	if v, ok := raw["due"].(string); ok {
		due, err := projectTaskDue(v)
		if err != nil {
			return projectGoal{}, err
		}
		g.Due = due
	}
	if v, ok := raw["unit"].(string); ok {
		g.Unit = feedText(v, 20)
	}
	if v, ok := raw["measured"].(string); ok {
		g.Measured = feedText(v, 160)
	}
	if v, ok := raw["rules"].(string); ok {
		g.Rules = feedText(v, 300)
	}
	if v, ok := raw["trying"].(string); ok && feedText(v, 160) != g.Trying {
		g.Trying = feedText(v, 160)
		if g.Trying != "" {
			list.move(by, "goal", "Trying on "+g.Name+": "+g.Trying, "", now)
		}
	}
	if v, ok := raw["tries"].([]interface{}); ok {
		tries := []projectGoalTry{}
		for _, item := range v {
			m, _ := item.(map[string]interface{})
			what := feedText(m["what"], 80)
			if what == "" {
				return projectGoal{}, errors.New("each try needs what: the approach in a few words")
			}
			state := feedText(m["state"], 10)
			if state != "" && state != "keep" && state != "testing" && state != "stopped" {
				return projectGoal{}, errors.New("a try's state is keep, testing or stopped")
			}
			tries = append(tries, projectGoalTry{What: what, Result: feedText(m["result"], 60), State: state})
		}
		if len(tries) > projectGoalTriesMax {
			return projectGoal{}, errors.New("a goal keeps at most 8 tries; drop old stopped ones")
		}
		g.Tries = tries
	}
	if v, ok := projectGoalFloat(raw["value"]); ok {
		// One reading a day: a second one the same day replaces the first.
		day := time.Unix(now, 0).Format("2006-01-02")
		if n := len(g.Points); n > 0 && time.Unix(g.Points[n-1].At, 0).Format("2006-01-02") == day {
			g.Points[n-1] = projectGoalPoint{At: now, Value: v}
		} else {
			g.Points = append(g.Points, projectGoalPoint{At: now, Value: v})
		}
		if len(g.Points) > projectGoalPointsKept {
			g.Points = g.Points[len(g.Points)-projectGoalPointsKept:]
		}
	}
	if v, ok := raw["state"].(string); ok && v != g.State {
		if v != "" && v != "reached" && v != "dropped" {
			return projectGoal{}, errors.New("a goal's state is reached, dropped or \"\" (worked on again)")
		}
		g.State = v
		if v != "" {
			list.move(by, "goal", map[string]string{"reached": "Reached goal ", "dropped": "Dropped goal "}[v]+g.Name, "", now)
		}
	}
	return *g, nil
}

func projectGoalOf(list projectTaskList, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	for _, g := range list.Goals {
		if g.ID == id {
			return id, nil
		}
	}
	return "", errors.New("goal_id is not one of the list's goals; read tasks for their ids")
}
