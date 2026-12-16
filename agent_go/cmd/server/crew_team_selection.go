package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// A pick belongs to the project. The source ID groups individual grants for
// editing; it isn't a live link, and never grants access to a future joiner.
type projectTeamPick struct {
	Name   string   `json:"name"`
	People []string `json:"people"`
}

func teamSelectionOn() bool { return companyTeamsOn() && featureflags.On("team_selection") }

func sortedSelectionIDs(rec projectOwnerRecord) []string {
	return slices.Sorted(maps.Keys(rec.TeamSelections))
}

func withTeamSelectionProps(props map[string]any) map[string]any {
	if !featureflags.On("team_selection") {
		return props
	}
	if level, ok := props["level"].(map[string]any); ok {
		switch e := level["enum"].(type) {
		case []string:
			level["enum"] = append(slices.Clone(e), "team_select")
		case []any:
			level["enum"] = append(slices.Clone(e), "team_select")
		}
	}
	props["team_mode"] = externalString("people: use level team_select with team_id alone for candidates. Then team_mode chosen with selected_people (IDs), everyone for the whole Team, or remove for no access through this selection. Show the preview first.")
	props["selected_people"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Complete selection of individual user IDs for this one project. Does not follow future Team changes."}
	props["review_key"] = externalString("After approval, repeat team_select with confirm=true and the review_key from that exact preview.")
	return props
}

var errSelectionStale = errors.New("project access changed")

// Snapshot other access independently of the link being edited. Use IDs, not
// Team names (two Teams can have the same display name).
func projectSelectionView(rec projectOwnerRecord, t crewTeam, online bool, id string, teams []companyTeam) (*apicontract.ProjectTeamSelection, error) {
	team, exists := findCompanyTeam(teams, id)
	pick, chosen := rec.TeamSelections[id]
	if !exists && !chosen {
		return nil, errors.New("missing team")
	}
	v := &apicontract.ProjectTeamSelection{Name: team.Name, Mode: "none", Available: exists, Members: []apicontract.ProjectTeamCandidate{}}
	if !exists {
		v.Name = pick.Name
	}
	current := pick.People
	if chosen {
		v.Mode = "chosen"
	} else if slices.Contains(rec.CompanyTeams, id) {
		v.Mode = "everyone"
		current = team.Members
	}
	other := map[string]string{}
	if online {
		for _, link := range crewTeamsJoinedByRecord(rec.ProjectID) {
			for _, user := range append([]string{link.OwnerID}, crewTeamJoinedPeople(link)...) {
				other[user] = "Another Team"
			}
		}
		for _, user := range rec.Users {
			other[user] = "Added directly"
		}
		for _, user := range rec.CoOwners {
			other[user] = "Co-owner"
		}
	} else {
		for _, p := range t.People {
			other[p.UserID] = "Added directly"
		}
	}
	other[rec.OwnerID] = "Owner"
	for _, linked := range linkedProjectTeams(rec, teams) {
		if linked.ID == id {
			continue
		}
		for _, user := range linked.Members {
			if other[user] == "" {
				other[user] = "Via " + linked.Name
			}
		}
	}
	for _, user := range current {
		if _, known := other[user]; !known {
			other[user] = ""
		}
	}
	for user := range other {
		active, err := crewTeamAccountActiveChecked(user)
		if err != nil {
			return nil, err
		}
		if active {
			v.Count++
		}
	}
	seen := map[string]bool{}
	for _, user := range append(slices.Clone(team.Members), pick.People...) {
		if seen[user] || user == "" {
			continue
		}
		seen[user] = true
		active, err := crewTeamAccountActiveChecked(user)
		if err != nil {
			return nil, err
		}
		if !active {
			continue
		}
		v.Members = append(v.Members, apicontract.ProjectTeamCandidate{UserID: user, Name: crewPersonShortName(user), Selected: slices.Contains(current, user), Other: other[user], Former: !slices.Contains(team.Members, user)})
	}
	return v, nil
}

type projectSelectionPlan struct {
	Mode    string
	People  []string
	Lost    []string
	Preview crewTeamConfirm
}

func selectionPlan(v *apicontract.ProjectTeamSelection, in crewPeopleChange) (projectSelectionPlan, error) {
	p := projectSelectionPlan{Mode: in.TeamMode}
	p.Preview = crewTeamConfirm{Title: "Review changes · " + v.Name, Button: "Save changes", Stays: []string{"Other projects, Team membership and separate access stay the same."}}
	switch p.Mode {
	case "everyone":
		if !v.Available || len(in.SelectedPeople) > 0 {
			return p, errors.New("Choose an available Team without individual picks.")
		}
		p.Preview.Happens = []string{"Everyone in this Team, including future members, gets access."}
	case "chosen":
		if len(in.SelectedPeople) == 0 {
			return p, errors.New("Choose at least one person.")
		}
		p.Preview.Happens = []string{"Only the selected people get individual access here. Joining or leaving the Team later won’t change this list."}
	case "remove":
		if v.Mode == "none" || len(in.SelectedPeople) > 0 {
			return p, errors.New("Choose a Team already in this project.")
		}
		p.Preview.Happens = []string{"Remove this Team’s access to this project."}
	default:
		return p, errors.New("Choose Everyone or Choose people.")
	}
	var gains, losses, keeps []string
	for _, m := range v.Members {
		requested := slices.Contains(in.SelectedPeople, m.UserID)
		if requested {
			if m.Other != "" || (m.Former && !m.Selected) {
				return p, errors.New("Choose people who need access from this Team.")
			}
			p.People = append(p.People, m.UserID)
		}
		next := requested || p.Mode == "everyone" && !m.Former
		switch {
		case m.Other != "":
			keeps = append(keeps, m.Name+" ("+m.Other+")")
		case next && !m.Selected:
			gains = append(gains, m.Name)
		case !next && m.Selected:
			p.Lost = append(p.Lost, m.UserID)
			losses = append(losses, m.Name)
		case next:
			keeps = append(keeps, m.Name)
		}
	}
	if len(p.People) != len(in.SelectedPeople) {
		return p, errors.New("Choose each person once from the current Team list.")
	}
	if len(gains) > 0 {
		p.Preview.Happens = append(p.Preview.Happens, "Gain access: "+strings.Join(gains, ", "))
	}
	if len(losses) > 0 {
		p.Preview.Happens = append(p.Preview.Happens, "Lose access and stop running work: "+strings.Join(losses, ", "))
	}
	if len(keeps) > 0 {
		p.Preview.Stays = append(p.Preview.Stays, "Keep access: "+strings.Join(keeps, ", "))
	}
	return p, nil
}

// A single registry write replaces the link, so kept people never lose access
// between a remove and a series of individual adds. Reject competing writes.
func saveProjectSelection(rec projectOwnerRecord, teamID, name string, p projectSelectionPlan) error {
	return defaultProjectOwners().modify(func(projects map[string]projectOwnerRecord) (bool, error) {
		k := projectOwnerKey(rec.Product, rec.Folder)
		cur, ok := projects[k]
		if !ok || !reflect.DeepEqual(cur, rec) {
			return false, errSelectionStale
		}
		cur.CompanyTeams = slices.DeleteFunc(slices.Clone(cur.CompanyTeams), func(id string) bool { return id == teamID })
		cur.TeamSelections = maps.Clone(cur.TeamSelections)
		delete(cur.TeamSelections, teamID)
		switch p.Mode {
		case "everyone":
			cur.CompanyTeams = append(cur.CompanyTeams, teamID)
		case "chosen":
			if cur.TeamSelections == nil {
				cur.TeamSelections = map[string]projectTeamPick{}
			}
			cur.TeamSelections[teamID] = projectTeamPick{Name: name, People: p.People}
		}
		projects[k] = cur
		return true, nil
	})
}

func (api *StreamingAPI) changeProjectTeamSelection(w http.ResponseWriter, r *http.Request, claims *UserClaims, project string, in crewPeopleChange) {
	actor, id := claims.UserID, strings.TrimSpace(in.Team)
	refuse := func(status int, reason, line string) {
		log.Printf("[PROJECT_PEOPLE] event=selection_refused project=%s actor=%s reason=%s", project, actor, reason)
		externalError(w, status, reason, line)
	}
	if !teamSelectionOn() || !isCompanyTeamID(id) {
		refuse(400, "selection_unavailable", "Choose a company Team in People.")
		return
	}
	rec, found := crewOwnerRecord(project)
	online := crewLivesOnServer(project)
	var t crewTeam
	if online {
		roles, root := readCrewServerPeopleRoles(project, actor)
		if !found || root == "" || roles.role(actor) == "" {
			refuse(403, "not_in_project", "Ask the project owner to update access.")
			return
		}
	} else {
		var err error
		t, err = readCrewTeamOrNew(project, actor)
		if err != nil || !crewTeamCanManage(t, actor) || crewPeopleKind(project) == crewKindMacNever {
			refuse(403, "team_owner_required", "Open this project on its Mac or ask the owner to update access.")
			return
		}
		if !found {
			rec = projectOwnerRecord{ProjectID: project, OwnerID: t.OwnerID}
		}
	}
	teams, err := readCompanyTeams()
	if err != nil {
		refuse(503, "teams_unavailable", "Couldn’t load Teams. Try again.")
		return
	}
	v, err := projectSelectionView(rec, t, online, id, teams)
	if err != nil {
		refuse(409, "people_unavailable", "Reopen People to see the latest Team list.")
		return
	}
	if in.TeamMode == "" && !in.Confirm && len(in.SelectedPeople) == 0 {
		logOnChange("team_candidates|"+project+"|"+actor+"|"+id, "[PROJECT_PEOPLE] event=team_candidates project=%s actor=%s team=%s mode=%s count=%d", project, actor, id, v.Mode, len(v.Members))
		externalJSON(w, apicontract.CrewPeopleReply{Selection: v})
		return
	}
	p, err := selectionPlan(v, in)
	if err != nil {
		refuse(400, "invalid_selection", err.Error())
		return
	}
	b, _ := json.Marshal([]any{project, actor, id, online, v, p})
	key := fmt.Sprintf("%x", sha256.Sum256(b))
	if !in.Confirm {
		externalJSON(w, apicontract.CrewPeopleReply{ConfirmNeeded: true, Preview: &p.Preview, ReviewKey: key, Next: "Show this review. After approval repeat the same change with confirm=true and review_key."})
		return
	}
	stale := func() { refuse(409, "selection_changed", "Access changed. Reopen People and review the latest list.") }
	if key != in.ReviewKey {
		stale()
		return
	}
	if !online && !t.On && p.Mode != "remove" {
		t.On = true
		req := r.WithContext(context.WithValue(r.Context(), crewTeamShareStartKey{}, true))
		if !crewPeopleRunShare(w, req, func(out http.ResponseWriter, req *http.Request) { api.putCrewTeam(out, req, project, t) }) {
			return
		}
		fresh, ok := crewOwnerRecord(project)
		if !ok || fresh.OwnerID != rec.OwnerID || !slices.Equal(fresh.CompanyTeams, rec.CompanyTeams) || !reflect.DeepEqual(fresh.TeamSelections, rec.TeamSelections) {
			stale()
			return
		}
		rec = fresh
	}
	if err := saveProjectSelection(rec, id, v.Name, p); err != nil {
		if errors.Is(err, errSelectionStale) {
			stale()
			return
		}
		refuse(500, "save_failed", "Couldn’t save changes. Try again.")
		return
	}
	signalSharedGuidance()
	root := crewProjectRootByID(project)
	fresh, readErr := readCrewTeam(project)
	for _, user := range p.Lost {
		if root != "" && !crewIsCoOwner(root, user) && (online || readErr == nil && !fresh.member(user)) {
			api.stopRemovedOwnerSessions(user, root)
		}
	}
	if readErr == nil {
		go pushCrewTeamRecordChangedForce(fresh)
	}
	log.Printf("[PROJECT_PEOPLE] event=selection_saved project=%s actor=%s team=%s mode=%s selected=%d removed=%d", project, actor, id, p.Mode, len(p.People), len(p.Lost))
	yes := true
	reply := apicontract.CrewPeopleReply{Changed: &yes, Note: "Project access updated."}
	if online {
		if view, ok := crewServerPeopleView(project, actor); ok {
			reply.View = &view
		}
	} else if readErr == nil && crewTeamCanManage(fresh, actor) {
		view := api.crewPeopleViewFor(claims, fresh)
		reply.View = &view
	}
	if reply.View == nil {
		reply.Note = "You no longer have access to this project."
	}
	externalJSON(w, reply)
}
