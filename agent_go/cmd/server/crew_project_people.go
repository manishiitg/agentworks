package server

import (
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// An online project's one People list (owner, 14 Dec, #7981; spec deployments docs/project-people.md). Each person once,
// with one role: the Owner, Co-owners (who also change the setup, keys and files) and Members (who work in it). The
// project keeps its one shared workspace, so Co-owner and Member differ only in rights there. A Member is today's User:
// added directly, or through a Team that uses the project ("via <Team>", read live, never stored per person). The
// owner record's co_owners, users and the Teams' project links stay where they are saved; this is the one view and
// the one change route over them, for the Team panel and team_sync people alike.

// crewServerPeopleRoles is who is in the online project and how, read once per request.
type crewServerPeopleRoles struct {
	owner    string
	coOwners []string
	users    []string            // direct Members
	viaTeam  map[string]string   // person -> the first Team name they are here through
	viaID    map[string]string   // person -> that Team's ID
	viaNames map[string][]string // person -> every Team name they are here through, for the People list's tags (#8127)
	teams    []crewProjectInTeam // Teams used by the project
	// companyTeams are the company Teams in the project's People (#8127), read live; none while the flag is off.
	companyTeams []companyTeam
}

func readCrewServerPeopleRoles(project, viewer string) (crewServerPeopleRoles, string) {
	root := crewProjectRootByID(project)
	rec, ok := crewOwnerRecord(project)
	if root == "" || !ok {
		return crewServerPeopleRoles{}, ""
	}
	roles := crewServerPeopleRoles{owner: rec.OwnerID, coOwners: crewCoOwnersOnly(root), viaTeam: map[string]string{}, viaID: map[string]string{}, viaNames: map[string][]string{}, teams: crewProjectInTeams(project, viewer)}
	for _, id := range rec.Users {
		if id != rec.OwnerID && crewTeamAccountActive(id) && !containsID(roles.users, id) {
			roles.users = append(roles.users, id)
		}
	}
	for _, t := range crewTeamsJoinedByRecord(project) {
		name := crewTeamProjectName(t.ProjectID)
		for _, id := range append([]string{t.OwnerID}, crewTeamJoinedPeople(t)...) {
			roles.via(id, name, t.ProjectID)
		}
	}
	// Company Teams count each person once too: direct wins (role), else the first Team they are in.
	roles.companyTeams = companyTeamsLinked(rec)
	for _, t := range roles.companyTeams {
		for _, id := range t.Members {
			roles.via(id, t.Name, t.ID)
		}
	}
	return roles, root
}

// via records that id is here through the Team (name, teamID): the first such Team is their via_team, and every one
// is a tag (someone in through two Teams gets both).
func (p *crewServerPeopleRoles) via(id, name, teamID string) {
	if id == "" || id == p.owner || containsID(p.coOwners, id) || !crewTeamAccountActive(id) {
		return
	}
	if _, seen := p.viaTeam[id]; !seen {
		p.viaTeam[id], p.viaID[id] = name, teamID
	}
	if !slices.Contains(p.viaNames[id], name) {
		p.viaNames[id] = append(p.viaNames[id], name)
	}
}

func (p crewServerPeopleRoles) role(id string) string {
	switch {
	case id == p.owner:
		return crewPeopleRoleOwner
	case containsID(p.coOwners, id):
		return crewPeopleRoleCoOwner
	case containsID(p.users, id) || p.viaTeam[id] != "":
		return crewPeopleRoleMember
	}
	return ""
}

func (p crewServerPeopleRoles) direct(id string) bool {
	return id == p.owner || containsID(p.coOwners, id) || containsID(p.users, id)
}

// crewServerPeopleView is the list as viewer sees it, with the actions the server allows them on each row.
func crewServerPeopleView(project, viewer string) (crewPeopleView, bool) {
	p, root := readCrewServerPeopleRoles(project, viewer)
	in := p.role(viewer)
	if root == "" || in == "" {
		return crewPeopleView{}, false
	}
	isOwner, isBuilder := in == crewPeopleRoleOwner, in != crewPeopleRoleMember
	directory, _ := loadUserDirectory()
	row := func(id string) crewPeoplePerson {
		person := crewPeoplePerson{UserAvatarFields: avatarFieldsFor(id, project), UserID: id, Name: crewPersonShortName(id), Owner: id == p.owner, You: id == viewer, Role: p.role(id)}
		if directory != nil {
			if record := directory.byID(id); record != nil {
				person.Email = record.Email
			}
		}
		team := p.viaTeam[id]
		switch {
		case person.Role == crewPeopleRoleCoOwner:
			person.Note = "Can change the setup and see other owners’ project chats"
		case person.Role == crewPeopleRoleMember && !p.direct(id):
			person.Note, person.ViaTeam, person.ViaTeams = "Member via the "+team+" Team", p.viaID[id], p.viaNames[id]
		}
		if person.Role == crewPeopleRoleMember && containsID(p.users, id) && isBuilder {
			_, person.LockedPaths = crewSetupLockFor(root, id)
		}
		person.Actions = crewServerPeopleActions(p, viewer, isOwner, isBuilder, id)
		return person
	}
	view := crewPeopleView{Kind: crewKindServer, TeamOn: true, CanAdd: true, Owner: row(p.owner), People: []crewPeoplePerson{}, Teams: []apicontract.CrewPeopleTeam{}, CompanyTeams: companyTeamsOn(), TeamSelection: teamSelectionOn()}
	seen := []string{p.owner}
	add := func(id string) {
		if !containsID(seen, id) {
			seen = append(seen, id)
			view.People = append(view.People, row(id))
		}
	}
	for _, id := range p.coOwners {
		add(id)
	}
	for _, id := range p.users {
		add(id)
	}
	for _, t := range crewTeamsJoinedByRecord(project) {
		for _, id := range append([]string{t.OwnerID}, crewTeamJoinedPeople(t)...) {
			if p.viaTeam[id] != "" {
				add(id)
			}
		}
	}
	for _, t := range p.companyTeams {
		for _, id := range t.Members {
			if p.viaTeam[id] != "" {
				add(id)
			}
		}
	}
	// A Team's open invites are not Members until they accept, so they are not rows; the Team row counts them so an
	// owner who expected them sees why they are missing.
	invited, invitedTotal := map[string]int{}, 0
	for _, t := range crewTeamsJoinedByRecord(project) {
		for _, person := range t.People {
			if person.Invited && person.UserID != "" {
				invited[t.ProjectID]++
				invitedTotal++
			}
		}
	}
	names := []string{}
	for _, t := range p.teams {
		view.Teams = append(view.Teams, apicontract.CrewPeopleTeam{TeamID: t.TeamID, Name: t.Name, Owner: t.Owner, People: t.People, Invited: invited[t.TeamID], CanRemove: t.CanRemove})
		names = append(names, t.Name)
	}
	for _, t := range crewProjectTeamChoices(project, viewer) {
		view.TeamChoices = append(view.TeamChoices, apicontract.CrewPeopleTeam{TeamID: t.TeamID, Name: t.Name, Owner: t.Owner, People: t.People})
	}
	// Company Teams (#8127): anyone in the project adds or removes one, the same rule as adding a Member.
	linked := []string{}
	for _, t := range p.companyTeams {
		linked = append(linked, t.ID)
		view.Teams = append(view.Teams, apicontract.CrewPeopleTeam{TeamID: t.ID, Name: t.Name, People: companyTeamActivePeople(t), CanRemove: true, Company: true, Selected: t.Selected})
		names = append(names, t.Name)
	}
	if companyTeamsOn() {
		all, _ := readCompanyTeams()
		for _, t := range all {
			if !slices.Contains(linked, t.ID) {
				view.TeamChoices = append(view.TeamChoices, apicontract.CrewPeopleTeam{TeamID: t.ID, Name: t.Name, People: companyTeamActivePeople(t), Company: true})
			}
		}
	}
	if isBuilder {
		view.AlwaysLocked = append([]string{}, crewSetupLockedDefaultPaths...)
	}
	view.Intro = "Everyone here works in this project online."
	if len(view.People) == 0 {
		view.Intro = "Only you work here. Add a person to work on it together."
	} else if len(names) > 0 {
		view.Intro += " The " + strings.Join(names, ", ") + " " + plural(len(names), "Team is", "Teams are") + " in it."
	}
	viaTeam := 0
	for _, person := range view.People {
		if !p.direct(person.UserID) {
			viaTeam++
		}
	}
	if view.CompanyTeams {
		logCompanyTeamsPanelView(project, viewer, view.Kind, len(view.People), viaTeam)
	}
	logOnChange("project_people_shown|"+project+"|"+viewer, "[PROJECT_PEOPLE] event=people_shown project=%s viewer=%s viewer_role=%s co_owners=%d members=%d via_team=%d teams=%d company_teams=%d team_invited=%d", project, logUsernameForUserID(viewer), in, len(p.coOwners), len(view.People)-len(p.coOwners), viaTeam, len(view.Teams), len(p.companyTeams), invitedTotal)
	return view, true
}

// crewServerPeopleActions: the Owner makes and unmakes co-owners and removes anyone; the Owner and Co-owners set a
// Member's locked files; everyone in the project adds and removes Members (as on a Mac); anyone but the Owner leaves.
// Someone here only through a Team is removed by removing them from that Team, or the Team.
func crewServerPeopleActions(p crewServerPeopleRoles, viewer string, isOwner, isBuilder bool, id string) []apicontract.CrewPeopleAction {
	role := p.role(id)
	if role == crewPeopleRoleOwner {
		return nil
	}
	if id == viewer {
		if p.direct(id) {
			return []apicontract.CrewPeopleAction{{Level: apicontract.CrewPeopleMoveNone, Label: "Leave this project", Danger: true}}
		}
		return nil
	}
	out := []apicontract.CrewPeopleAction{}
	if isOwner && role == crewPeopleRoleMember {
		out = append(out, apicontract.CrewPeopleAction{Level: apicontract.CrewPeopleMoveCoOwner, Label: "Make co-owner"})
	}
	if isOwner && role == crewPeopleRoleCoOwner {
		out = append(out, apicontract.CrewPeopleAction{Level: apicontract.CrewPeopleMoveMember, Label: "Make member"})
	}
	if isBuilder && role == crewPeopleRoleMember && containsID(p.users, id) {
		out = append(out, apicontract.CrewPeopleAction{Level: apicontract.CrewPeopleMoveFiles, Label: "Files they can't change…"})
	}
	if (role == crewPeopleRoleCoOwner && isOwner) || (role == crewPeopleRoleMember && containsID(p.users, id)) {
		out = append(out, apicontract.CrewPeopleAction{Level: apicontract.CrewPeopleMoveNone, Label: "Remove", Danger: true})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (api *StreamingAPI) handleCrewServerPeopleView(w http.ResponseWriter, r *http.Request, project string) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || !crewTeamClaims(claims, project, false) {
		externalError(w, http.StatusForbidden, "team_forbidden", "Use your own account to open this project's people.")
		return
	}
	view, ok := crewServerPeopleView(project, claims.UserID)
	if !ok {
		logOnChange("project_people_refused|"+project+"|"+claims.UserID, "[PROJECT_PEOPLE] event=people_refused project=%s viewer=%s reason=not_in_project", project, logUsernameForUserID(claims.UserID))
		externalError(w, http.StatusForbidden, "team_forbidden", "This list is for the people who work in this project. Ask its owner to add you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, view)
}

// crewServerPeopleConfirm is the box shown before a change: what happens and what stays.
func crewServerPeopleConfirm(level apicontract.CrewPeopleMoveLevel, name string, self bool, teamPeople int) crewTeamConfirm {
	switch level {
	case apicontract.CrewPeopleMoveWorks:
		return crewTeamConfirm{Title: fmt.Sprintf("Add %s to this project?", name), Button: "Add",
			Happens: []string{"They're in at once, as a Member: their own agents here, typing into the Team's agents, and the project's files through their work."},
			Stays:   []string{"They can't change the setup: instructions, skills, settings, automations and keys.", "Your chats, memory, passwords and keys stay private."}}
	case apicontract.CrewPeopleMoveCoOwner:
		return crewTeamConfirm{Title: fmt.Sprintf("Make %s a co-owner?", name), Button: "Make co-owner",
			Happens: []string{"They can change the setup: instructions, skills, settings, automations and keys, and open the Files screen.", "The owner and co-owners can see each other’s existing and future chats in this project. Pairing is still needed to type in someone else’s chat."},
			Stays:   []string{"Their own chats and agents.", "Only you can make them a member again."}}
	case apicontract.CrewPeopleMoveMember:
		return crewTeamConfirm{Title: fmt.Sprintf("Make %s a member?", name), Button: "Make member",
			Happens: []string{"They keep working here, but can no longer change the setup or open the Files screen.", "They lose automatic access to other owners’ chats. Pairing stays separate."},
			Stays:   []string{"Their chats, agents and everything they built or saved."}}
	case apicontract.CrewPeopleMoveTeamAdd:
		return crewTeamConfirm{Title: fmt.Sprintf("Add the %s Team to this project?", name), Button: "Add Team",
			Happens: []string{fmt.Sprintf("The Team (%d %s) joins this project. Owners and co-owners keep their roles. Everyone else joins as a Member.", teamPeople, plural(teamPeople, "person", "people"))},
			Stays:   []string{"The Team itself and its Mac projects."}}
	case apicontract.CrewPeopleMoveTeamRemove:
		return crewTeamConfirm{Title: fmt.Sprintf("Remove the %s Team from this project?", name), Button: "Remove Team",
			Happens: []string{"Its people are no longer Members here, unless they were added on their own.", "Anything they are running in this project stops."},
			Stays:   []string{"The Team itself and its Mac projects.", "Co-owners stay co-owners."}}
	}
	if self {
		return crewTeamConfirm{Title: "Leave this project?", Button: "Leave",
			Happens: []string{"You can no longer open it or ask its agents.", "Anything you are running here stops."},
			Stays:   []string{"Your own chats and agents.", "Someone here can add you again."}}
	}
	return crewTeamConfirm{Title: fmt.Sprintf("Remove %s?", name), Button: "Remove",
		Happens: []string{"They can no longer open this project or ask its agents.", "Their agents no longer show here.", "Anything they are running in this project stops."},
		Stays:   []string{"Their own chats and agents.", "Anyone here can add them again."}}
}

// changeCrewServerPerson is one change on an online project's list. Every change but files first returns its box;
// confirm=true applies it through the owner record's own writers (changeCrewUsers, changeCrewOwners,
// changeCrewTeamUsers), which keep the Vault, sessions and logs as before.
func (api *StreamingAPI) changeCrewServerPerson(w http.ResponseWriter, claims *UserClaims, project string, in crewPeopleChange) {
	level, actor := in.Level, claims.UserID
	p, root := readCrewServerPeopleRoles(project, actor)
	viewerRole := p.role(actor)
	refuse := func(code int, reason, line string) {
		log.Printf("[PROJECT_PEOPLE] event=person_change project=%s actor=%s level=%s outcome=refused reason=%s", project, logUsernameForUserID(actor), level, reason)
		externalError(w, code, reason, line)
	}
	if root == "" || viewerRole == "" {
		refuse(http.StatusForbidden, "not_in_project", "Only people who work in this project change its people. Ask its owner to add you.")
		return
	}
	if level == apicontract.CrewPeopleMoveTeamSelect || !slices.Contains(apicontract.AllCrewPeopleMoveLevels(), level) {
		refuse(http.StatusBadRequest, "invalid_person", "Choose a change: works, none, co_owner, member, team_add, team_remove or files.")
		return
	}
	isOwner, isBuilder := viewerRole == crewPeopleRoleOwner, viewerRole != crewPeopleRoleMember
	ownerName := crewPersonShortName(p.owner)
	teamLevel := level == apicontract.CrewPeopleMoveTeamAdd || level == apicontract.CrewPeopleMoveTeamRemove
	person, name, target := "", "", ""
	if teamLevel {
		target = strings.TrimSpace(in.Team)
		if target == "" {
			refuse(http.StatusBadRequest, "invalid_team", "Pick the Team.")
			return
		}
		if isCompanyTeamID(target) {
			api.changeCompanyTeamInProject(w, claims, project, p, root, level, target, in.Confirm)
			return
		}
		name = crewTeamProjectName(target)
	} else {
		resolved, ok := resolveCrewPerson(in.Person)
		if !ok {
			refuse(http.StatusNotFound, "not_found", "That person hasn't signed in to this server yet. Ask them to sign in once, then add them.")
			return
		}
		person, name = resolved.ID, crewPersonShortName(resolved.ID)
		if person == "" || name == "" {
			name = firstNonEmptyTrimmed(resolved.Username, resolved.Email)
		}
		target = firstNonEmptyTrimmed(resolved.Email, person)
	}
	role, self := p.role(person), person == actor
	switch {
	case !teamLevel && person == p.owner:
		refuse(http.StatusBadRequest, "owner", "The owner is always in this project.")
		return
	case level == apicontract.CrewPeopleMoveWorks && role != "" && p.direct(person):
		changed := false
		view, _ := crewServerPeopleView(project, actor)
		externalJSON(w, apicontract.CrewPeopleReply{Changed: &changed, Note: name + " is already in this project.", View: &view})
		return
	case (level == apicontract.CrewPeopleMoveCoOwner || level == apicontract.CrewPeopleMoveMember) && !isOwner:
		refuse(http.StatusForbidden, "owner_only", "Only "+ownerName+", the project's owner, makes someone a co-owner or a member again.")
		return
	case level == apicontract.CrewPeopleMoveCoOwner && role == crewPeopleRoleCoOwner, level == apicontract.CrewPeopleMoveMember && role != crewPeopleRoleCoOwner:
		changed := false
		view, _ := crewServerPeopleView(project, actor)
		externalJSON(w, apicontract.CrewPeopleReply{Changed: &changed, Note: "Nothing to change for " + name + ".", View: &view})
		return
	case level == apicontract.CrewPeopleMoveFiles && (!isBuilder || !containsID(p.users, person)):
		refuse(http.StatusForbidden, "files_refused", "The owner and co-owners set the files a Member added directly can't change.")
		return
	case level == apicontract.CrewPeopleMoveNone && role == "":
		refuse(http.StatusNotFound, "not_in_project", name+" doesn't work in this project.")
		return
	case level == apicontract.CrewPeopleMoveNone && !p.direct(person):
		refuse(http.StatusConflict, "via_team", name+" is here through the "+p.viaTeam[person]+" Team. Remove them from that Team, or remove the Team from this project.")
		return
	case level == apicontract.CrewPeopleMoveNone && role == crewPeopleRoleCoOwner && !isOwner && !self:
		refuse(http.StatusForbidden, "owner_only", "Only "+ownerName+", the project's owner, removes a co-owner.")
		return
	case level == apicontract.CrewPeopleMoveWorks && !crewTeamAccountActive(person):
		refuse(http.StatusConflict, "inactive", name+" can't use projects on this server. Ask an admin to give them project access first.")
		return
	}
	if level != apicontract.CrewPeopleMoveFiles && !in.Confirm {
		people := 0
		if level == apicontract.CrewPeopleMoveTeamAdd {
			if t, err := readCrewTeam(target); err == nil {
				people = crewTeamPeopleCount(t)
			}
		}
		preview := crewServerPeopleConfirm(level, name, self, people)
		externalJSON(w, apicontract.CrewPeopleReply{ConfirmNeeded: true, Preview: &preview,
			Next: "Nothing changed yet. Show the person this box in plain words (what happens, what stays) and ask. Change it only when they agree: call again with the same arguments and confirm=true."})
		return
	}
	var status int
	var code, message string
	switch level {
	case apicontract.CrewPeopleMoveWorks, apicontract.CrewPeopleMoveMember:
		status, code, message = api.changeCrewUsers(claims, root, p.owner, "user_add", target, nil)
	case apicontract.CrewPeopleMoveCoOwner:
		status, code, message = api.changeCrewOwners(claims, root, p.owner, "add", target)
	case apicontract.CrewPeopleMoveFiles:
		status, code, message = api.changeCrewUsers(claims, root, p.owner, "user_files", target, in.LockedPaths)
	case apicontract.CrewPeopleMoveTeamAdd, apicontract.CrewPeopleMoveTeamRemove:
		status, code, message = api.changeCrewTeamUsers(claims, root, p.owner, string(level), target)
	case apicontract.CrewPeopleMoveNone:
		if role == crewPeopleRoleCoOwner {
			status, code, message = api.changeCrewOwners(claims, root, p.owner, "remove", target)
		} else {
			status, code, message = api.changeCrewUsers(claims, root, p.owner, "user_remove", target, nil)
		}
	}
	if message != "" {
		refuse(status, code, message)
		return
	}
	team := ""
	if teamLevel {
		team = target
	}
	log.Printf("[PROJECT_PEOPLE] event=person_change project=%s actor=%s actor_role=%s person=%s team=%s level=%s from=%s outcome=changed", project, logUsernameForUserID(actor), viewerRole, logUsernameForUserID(person), team, level, firstNonEmptyTrimmed(role, "none"))
	changed := true
	reply := apicontract.CrewPeopleReply{Changed: &changed}
	if view, ok := crewServerPeopleView(project, actor); ok {
		reply.View = &view
	} else {
		reply.Note = "You left this project."
	}
	externalJSON(w, reply)
}
