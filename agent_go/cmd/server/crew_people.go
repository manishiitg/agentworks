package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// The People list (owner, 8 Dec, approved mockup "team-people-simple-mockup", replacing the 6 Nov two-level list): a
// person is in the project's Team, invited to it, or not there. Each row has one button, Remove (or Cancel invite), and
// every change first shows what happens and what stays, as the server writes it. Giving someone only a project's
// dashboards is the dashboard's own Share (Specific people), not a level here. The list is a view and one change route
// over the Team record, saved by the Team's own save (handleCrewTeam), so no access rule is new.
const (
	crewPeopleWorks = "works"
	crewPeopleNone  = "none"

	crewPeopleRoleOwner   = "owner"
	crewPeopleRoleCoOwner = "co_owner"
	crewPeopleRoleMember  = "member"

	crewKindServer    = "server"
	crewKindMacOnline = "mac_online"
	crewKindMacNever  = "mac_never_online"

	crewPeopleNeverOnlineLine = "Turn on Remote Control to share this project."
)

type crewPeoplePerson = apicontract.CrewPeoplePerson
type crewPeopleView = apicontract.CrewPeopleView
type crewTeamConfirm = apicontract.TeamConfirm

// crewPeopleKind says what kind of Crew this is, as the People list needs it: a server Crew, a Mac Crew that is online,
// or a Mac Crew that was never online (nobody can be added until it is).
func crewPeopleKind(project string) string {
	if crewRelayTwin(project) {
		return crewKindMacOnline
	}
	if IsLocalMode() {
		if b, _ := crewroot.ReadSync(project); b != nil && b.Side == "local" && b.PeerProjectID != "" {
			return crewKindMacOnline
		}
		return crewKindMacNever
	}
	return crewKindServer
}

func crewPeopleNote(invited bool) string {
	if invited {
		return "Invited, has not joined yet"
	}
	return ""
}

// crewPeopleAction is a row's one button for this viewer: anyone who manages the Team removes a member or cancels an
// invite; nobody removes the owner, and you leave yourself with Leave this Team.
func crewPeopleAction(kind string, canManage bool, person crewTeamPerson, viewer string) []apicontract.CrewPeopleAction {
	if kind == crewKindMacNever || !canManage || person.UserID == viewer {
		return nil
	}
	if person.Invited {
		return []apicontract.CrewPeopleAction{{Level: apicontract.CrewPeopleMoveNone, Label: "Cancel invite", Danger: true}}
	}
	return []apicontract.CrewPeopleAction{{Level: apicontract.CrewPeopleMoveNone, Label: "Remove", Danger: true}}
}

func (api *StreamingAPI) crewPeopleViewFor(claims *UserClaims, t crewTeam) crewPeopleView {
	labels := crewTeamPersonLabels(t)
	project := t.ProjectID
	kind := crewPeopleKind(project)
	owner := claims.UserID == t.OwnerID
	canManage := crewTeamCanManage(t, claims.UserID)
	directory, _ := loadUserDirectory()
	email := func(id string) string {
		if directory != nil {
			if record := directory.byID(id); record != nil {
				return record.Email
			}
		}
		return ""
	}
	view := crewPeopleView{Kind: kind, TeamOn: t.On, CanAdd: kind != crewKindMacNever && canManage, People: []crewPeoplePerson{}, CompanyTeams: companyTeamsOn(), TeamSelection: teamSelectionOn() && canManage}
	if kind == crewKindMacNever {
		view.Blocked = crewPeopleNeverOnlineLine
	}
	view.Owner = crewPeoplePerson{UserAvatarFields: avatarFieldsFor(t.OwnerID, project), UserID: t.OwnerID, Name: labels[t.OwnerID], Email: email(t.OwnerID), Owner: true, You: owner, Role: crewPeopleRoleOwner}
	for _, p := range t.People {
		if !crewTeamAccountActive(p.UserID) {
			continue
		}
		p.Invited = t.waitsToJoin(p) // a Mac project's old invite shows as in, with Remove (#8127)
		view.People = append(view.People, crewPeoplePerson{UserAvatarFields: avatarFieldsFor(p.UserID, project), UserID: p.UserID, Name: labels[p.UserID], Email: email(p.UserID),
			Note: crewPeopleNote(p.Invited), Invited: p.Invited, You: p.UserID == claims.UserID, Role: crewPeopleRoleMember, Actions: crewPeopleAction(kind, canManage, p, claims.UserID)})
	}
	viaTeam := 0
	if view.CompanyTeams && kind == crewKindMacOnline {
		viaTeam = crewMacPeopleViewTeams(&view, t, claims.UserID, canManage, email)
	}
	if view.CompanyTeams {
		logCompanyTeamsPanelView(project, claims.UserID, kind, len(view.People), viaTeam)
	}
	return view
}

// crewMacPeopleViewTeams adds a Mac project's company Teams to its People list (#8127 Phase 4): each Team in it (with
// Remove for anyone who manages the project), the Teams that can be added, and each Team member not added directly as
// a row tagged with their Teams. It returns how many rows carry a Team tag.
func crewMacPeopleViewTeams(view *crewPeopleView, t crewTeam, viewer string, canManage bool, email func(string) string) int {
	linked := []companyTeam{}
	if rec, ok := crewOwnerRecord(t.ProjectID); ok {
		linked = companyTeamsLinked(rec)
	}
	ids := []string{}
	names := []string{}
	for _, team := range linked {
		ids = append(ids, team.ID)
		names = append(names, team.Name)
		view.Teams = append(view.Teams, apicontract.CrewPeopleTeam{TeamID: team.ID, Name: team.Name, People: companyTeamActivePeople(team), CanRemove: canManage, Company: true, Selected: team.Selected})
	}
	if canManage {
		all, _ := readCompanyTeams()
		for _, team := range all {
			if !slices.Contains(ids, team.ID) {
				view.TeamChoices = append(view.TeamChoices, apicontract.CrewPeopleTeam{TeamID: team.ID, Name: team.Name, People: companyTeamActivePeople(team), Company: true})
			}
		}
	}
	direct := func(id string) bool {
		return id == t.OwnerID || slices.ContainsFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == id })
	}
	tags, first := map[string][]string{}, map[string]string{}
	order := []string{}
	for _, team := range linked {
		for _, id := range team.Members {
			if id == "" || direct(id) || !crewTeamAccountActive(id) {
				continue
			}
			if _, seen := first[id]; !seen {
				first[id] = team.ID
				order = append(order, id)
			}
			if !slices.Contains(tags[id], team.Name) {
				tags[id] = append(tags[id], team.Name)
			}
		}
	}
	for _, id := range order {
		view.People = append(view.People, crewPeoplePerson{UserAvatarFields: avatarFieldsFor(id, t.ProjectID), UserID: id, Name: crewPersonShortName(id), Email: email(id),
			Note: "Member via the " + tags[id][0] + " Team", You: id == viewer, Role: crewPeopleRoleMember, ViaTeam: first[id], ViaTeams: tags[id]})
	}
	switch {
	case !t.On || len(view.People) == 0:
		view.Intro = crewMacShareLine
	default:
		view.Intro = "Everyone here works in this project through its agents, or by opening it online. Nothing is copied to their computers."
		if len(names) > 0 {
			view.Intro += " The " + strings.Join(names, ", ") + " " + plural(len(names), "Team is", "Teams are") + " in it."
		}
	}
	return len(order)
}

// crewMacShareLine is what a Mac project says where Start Team was (#8127 Phase 4): adding someone shares it.
const crewMacShareLine = "Only you work here. Add a person or Team to share this project."

// handleCrewPeopleView is GET /crew-teams/{project}/people: the one People list, for the owner and the Team.
func (api *StreamingAPI) handleCrewPeopleView(w http.ResponseWriter, r *http.Request) {
	// An online project's one list (#7981): everyone who works in it reads it, not only the Team tab's readers.
	if project := mux.Vars(r)["project"]; crewLivesOnServer(project) {
		api.handleCrewServerPeopleView(w, r, project)
		return
	}
	t, claims, ok := crewTeamForTab(w, r, false)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	view := api.crewPeopleViewFor(claims, t)
	if crewOwnerOnlineOfMacCrew(r, t.ProjectID, claims.UserID) {
		setCrewPeopleViewChangeOnMac(&view, t.ProjectID)
	}
	externalJSON(w, view)
}

type crewPeopleChange = apicontract.CrewPeopleChange

// What a Team member gets and loses, said once for every confirm box (it is what crewTeam.member and edits grant, and
// what stopRemovedCrewTeamSessions ends).
const (
	crewConfirmLoseFiles   = "can't open the shared folder or ask the Team's agents any more."
	crewConfirmLoseAgents  = "no longer show in this Team."
	crewConfirmStopRunning = "Anything %s pairing on or running in this project's agents stops."
)

// crewPeopleConfirm is the confirm box for one person's change: invite, cancel an invite, or remove a member.
func crewPeopleConfirm(name, owner string, invited, teamOn bool, to string) crewTeamConfirm {
	if to == crewPeopleWorks {
		c := crewTeamConfirm{Title: fmt.Sprintf("Invite %s to this Team?", name), Button: "Invite",
			Happens: []string{"They get an invite and join when they accept.",
				"Once they join: their own copy of the shared folder (edits sync both ways), their own agents here, and asking the Team's shared agents."},
			Stays: []string{"Your chats, memory, passwords and keys stay private."}}
		if !teamOn {
			c.Happens = append(c.Happens, "The Team is stopped, so the invite reaches them when you start it.")
		}
		return c
	}
	if invited {
		return crewTeamConfirm{Title: fmt.Sprintf("Cancel the invite to %s?", name), Button: "Cancel invite",
			Happens: []string{"The invite goes away; they can't join with it."},
			Stays:   []string{"You can invite them again any time."}}
	}
	return crewTeamConfirm{Title: fmt.Sprintf("Remove %s from this Team?", name), Button: "Remove",
		Happens: []string{"They " + crewConfirmLoseFiles, "Their agents " + crewConfirmLoseAgents, fmt.Sprintf(crewConfirmStopRunning, "they are")},
		Stays:   []string{"Their own chats and agents.", fmt.Sprintf("%s can invite them again any time.", owner)}}
}

// crewTeamLeaveConfirm is the member's Leave this Team box.
func crewTeamLeaveConfirm(t crewTeam) *crewTeamConfirm {
	return &crewTeamConfirm{Title: fmt.Sprintf("Leave %s?", firstNonEmptyTrimmed(t.Name, "this Team")), Button: "Leave",
		Happens: []string{"You " + crewConfirmLoseFiles, "Your agents " + crewConfirmLoseAgents, fmt.Sprintf(crewConfirmStopRunning, "you are")},
		Stays:   []string{"Your own chats and agents.", crewPersonShortName(t.OwnerID) + " can invite you again."}}
}

// crewTeamStopConfirm is the owner's Stop this Team box. Turning the Team off keeps its people list: member() is false
// for everyone but the owner while it is off, so nobody else reads or syncs the shared folder or asks its agents, and
// their running work is stopped (stopRemovedCrewTeamSessions); turning it on brings the same people back.
func crewTeamStopConfirm(t crewTeam) *crewTeamConfirm {
	joined, invited := 0, 0
	for _, p := range t.People {
		if !crewTeamAccountActive(p.UserID) {
			continue
		}
		if p.Invited {
			invited++
		} else {
			joined++
		}
	}
	happens := []string{"Nobody else can open the shared folder or ask your agents.", "Nothing syncs until you start it again."}
	if joined > 0 {
		happens[0] = fmt.Sprintf("Your %d %s can't open the shared folder or ask your agents.", joined, plural(joined, "person", "people"))
		happens = append(happens, fmt.Sprintf(crewConfirmStopRunning, "they are"))
	}
	c := &crewTeamConfirm{Title: fmt.Sprintf("Stop the Team for %s?", firstNonEmptyTrimmed(t.Name, "this project")), Button: "Stop Team", Happens: happens,
		Stays: []string{"Your files, chats and agents.", "The people list. Start the Team again and they are back, without new invites."}}
	if invited > 0 {
		c.Happens = append(c.Happens, fmt.Sprintf("%d open %s until you start it again.", invited, plural(invited, "invite waits", "invites wait")))
	}
	return c
}

// changeCrewPerson adds (invites) or removes one person. Nothing is saved until the person confirms what it does.
func (api *StreamingAPI) changeCrewPerson(w http.ResponseWriter, r *http.Request, claims *UserClaims, project string, in crewPeopleChange) {
	if in.Level == apicontract.CrewPeopleMoveTeamSelect {
		api.changeProjectTeamSelection(w, r, claims, project, in)
		return
	}
	if in.TeamMode != "" || in.SelectedPeople != nil || in.ReviewKey != "" {
		externalError(w, 400, "invalid_selection", "Choose people using team_select, not a whole Team change.")
		return
	}
	if crewLivesOnServer(project) {
		api.changeCrewServerPerson(w, claims, project, in)
		return
	}
	person, level := strings.TrimSpace(in.Person), strings.TrimSpace(string(in.Level))
	actor := logUsernameForUserID(claims.UserID)
	if level == string(apicontract.CrewPeopleMoveTeamAdd) || level == string(apicontract.CrewPeopleMoveTeamRemove) {
		api.changeCompanyTeamInMacProject(w, r, claims, project, in)
		return
	}
	if person == "" || !slices.Contains([]string{crewPeopleWorks, crewPeopleNone}, level) {
		log.Printf("[CREW_TEAM] project=%s actor=%s event=person_refused level=%q reason=invalid_person", project, actor, level)
		externalError(w, 400, "invalid_person", "Choose one person, and works to add them or none to remove them.")
		return
	}
	t, err := readCrewTeamOrNew(project, claims.UserID)
	if err != nil || !crewTeamCanManage(t, claims.UserID) {
		log.Printf("[CREW_TEAM] project=%s actor=%s event=person_refused level=%s reason=team_owner_required", project, actor, level)
		externalError(w, 403, "team_owner_required", "Join this project's Team to change its people.")
		return
	}
	refuse := func(code int, reason, line string) {
		log.Printf("[CREW_TEAM] project=%s actor=%s event=person_refused level=%s reason=%s", project, actor, level, reason)
		externalError(w, code, reason, line)
	}
	switch {
	case crewPeopleKind(project) == crewKindMacNever:
		refuse(409, "mac_never_online", crewPeopleNeverOnlineLine)
		return
	case person == t.OwnerID:
		refuse(400, "invalid_person", "The owner is always in the Team.")
		return
	case person == claims.UserID && level == crewPeopleNone:
		refuse(400, "invalid_person", "Use Leave this Team to leave it yourself.")
		return
	case level == crewPeopleWorks && !crewTeamAccountActive(person):
		refuse(400, "invalid_person", "Choose active people from your company.")
		return
	}
	at := slices.IndexFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == person })
	name := crewPersonShortName(person)
	// Someone in a Mac project only through a company Team leaves it with that Team (#8127 Phase 4).
	if level == crewPeopleNone && at < 0 && crewTeamPeopleSource(t) == crewPeopleSourceMac && containsID(crewMacProjectTeamMembers(t), person) {
		team := ""
		if rec, ok := crewOwnerRecord(project); ok {
			for _, linked := range companyTeamsLinked(rec) {
				if slices.Contains(linked.Members, person) {
					team = linked.Name
					break
				}
			}
		}
		refuse(409, "via_team", name+" is here through the "+team+" Team. Remove them from that Team, or remove the Team from this project.")
		return
	}
	if (at >= 0) == (level == crewPeopleWorks) {
		changed := false
		view := api.crewPeopleViewFor(claims, t)
		note := name + " is already in this Team."
		if at < 0 {
			note = name + " is not in this Team."
		}
		externalJSON(w, apicontract.CrewPeopleReply{Changed: &changed, Note: note, View: &view})
		return
	}
	invited := at >= 0 && t.waitsToJoin(t.People[at])
	if !in.Confirm {
		preview := crewPeopleConfirm(name, crewPersonShortName(t.OwnerID), invited, t.On, level)
		if level == crewPeopleWorks && companyTeamsOn() {
			preview = crewMacPeopleAddConfirm(name)
		}
		externalJSON(w, apicontract.CrewPeopleReply{
			ConfirmNeeded: true,
			Preview:       &preview,
			Next:          "Nothing changed yet. Show the person this box in plain words (what happens, what stays) and ask. Change it only when they agree: call again with the same arguments and confirm=true.",
		})
		return
	}
	// The Team save on the current record with this one change, as the Team tab's own save does.
	current, err := readCrewTeamOrNew(project, claims.UserID)
	if err != nil {
		refuse(403, "team_owner_required", "Join this project's Team to change its people.")
		return
	}
	if level == crewPeopleWorks {
		current.People = append(current.People, crewTeamPerson{UserID: person})
	} else {
		current.People = slices.DeleteFunc(slices.Clone(current.People), func(p crewTeamPerson) bool { return p.UserID == person })
	}
	current.People = slices.DeleteFunc(current.People, func(p crewTeamPerson) bool { return !crewTeamAccountActive(p.UserID) && p.UserID != person })
	if !crewPeopleRunShare(w, r, func(rec http.ResponseWriter, req *http.Request) { api.putCrewTeam(rec, req, project, current) }) {
		return
	}
	fresh, err := readCrewTeam(project)
	if err != nil {
		fresh = t
	}
	log.Printf("[CREW_TEAM] project=%s actor=%s event=person_changed user=%s level=%s was_invited=%t team_on=%t people=%d", project, actor, logUsernameForUserID(person), level, invited, fresh.On, len(fresh.People))
	changed := true
	view := api.crewPeopleViewFor(claims, fresh)
	externalJSON(w, apicontract.CrewPeopleReply{Changed: &changed, View: &view})
}

// crewPeopleRunShare runs one Team save and passes its refusal on as it is.
func crewPeopleRunShare(w http.ResponseWriter, r *http.Request, h func(http.ResponseWriter, *http.Request)) bool {
	rec := httptest.NewRecorder()
	h(rec, r)
	if rec.Code >= 300 {
		w.Header().Set("Content-Type", rec.Header().Get("Content-Type"))
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return false
	}
	return true
}

// putCrewTeam saves a Team record through the Team's own PUT (handleCrewTeam), so the invite, removal and access rules
// stay in one place.
func (api *StreamingAPI) putCrewTeam(w http.ResponseWriter, r *http.Request, project string, t crewTeam) {
	body, _ := json.Marshal(t)
	save := r.Clone(r.Context())
	save.Method = http.MethodPut
	save.Body = io.NopCloser(bytes.NewReader(body))
	save.ContentLength = int64(len(body))
	api.handleCrewTeam(w, mux.SetURLVars(save, map[string]string{"project": project}))
}
