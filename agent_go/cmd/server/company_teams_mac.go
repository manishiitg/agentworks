package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Company Teams on Mac projects (#8127 Phase 4; owner, 14 Dec 20:55: "Mac projects without sync"). A Mac project's
// server Team record keeps its direct People in team.json and its company Teams on its owner record (company_teams,
// the same field an online project uses). With the flag on there is no Start Team: adding the first person or Team
// (the People list, chat or MCP) makes the record and switches it on, and an added person is in at once, with no
// invite to accept. With the flag off nothing here runs.

// crewTeamShareStartKey marks the Team save that adding the first company Team makes: it may switch the Team on with
// nobody in team.json, because the Team is added to the owner record right after.
type crewTeamShareStartKey struct{}

// crewMacShareRefusal is the refusal of a bare Start Team where company Teams are on: a project is shared by adding
// someone, not by a switch. "" when the save may go ahead. raw is the save's body.
func crewMacShareRefusal(ctx context.Context, project string, raw []byte) string {
	if !companyTeamsOn() {
		return ""
	}
	var input struct {
		On     bool              `json:"on"`
		People []json.RawMessage `json:"people"`
	}
	if json.Unmarshal(raw, &input) != nil || !input.On || len(input.People) > 0 {
		return ""
	}
	if started, _ := ctx.Value(crewTeamShareStartKey{}).(bool); started {
		return ""
	}
	if t, err := readCrewTeamReadOnlyErr(project); err == nil && t.On {
		return ""
	}
	if rec, ok := crewOwnerRecord(project); ok && (len(rec.CompanyTeams) > 0 || len(rec.TeamSelections) > 0) {
		return ""
	}
	return crewMacShareLine
}

// refuseCrewMacStart reads a Team save's body, puts it back for the save, and refuses a bare Start Team (see
// crewMacShareRefusal). It reports whether it refused.
func refuseCrewMacStart(w http.ResponseWriter, r *http.Request, claims *UserClaims, project string) bool {
	if !companyTeamsOn() || r.Body == nil {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	line := crewMacShareRefusal(r.Context(), project, raw)
	if line == "" {
		return false
	}
	log.Printf("[COMPANY_TEAMS] event=refused op=start_team team= project=%s actor=%s person= reason=add_people_to_share", project, logUsernameForUserID(claims.UserID))
	externalError(w, http.StatusConflict, "add_people_to_share", line)
	return true
}

// crewMacPeopleAddConfirm is the box before adding a person to a Mac project where company Teams are on.
func crewMacPeopleAddConfirm(name string) crewTeamConfirm {
	return crewTeamConfirm{Title: fmt.Sprintf("Add %s to this project?", name), Button: "Add",
		Happens: []string{"They're in at once: they work in it through its agents, or by opening it online."},
		Stays:   []string{"Nothing is copied to their computer.", "Your chats, memory, passwords and keys stay private."}}
}

// changeCompanyTeamInMacProject adds or removes a whole company Team in a Mac project's People. Who may: anyone who
// manages its Team (its owner, or anyone in the project), the same rule as adding a person there. Adding the first Team
// makes the project's Team record and switches it on.
func (api *StreamingAPI) changeCompanyTeamInMacProject(w http.ResponseWriter, r *http.Request, claims *UserClaims, project string, in crewPeopleChange) {
	actor, level, teamID := claims.UserID, in.Level, strings.TrimSpace(in.Team)
	adding := level == apicontract.CrewPeopleMoveTeamAdd
	refuse := func(status int, reason, line string) {
		log.Printf("[COMPANY_TEAMS] event=refused op=%s team=%s project=%s actor=%s person= reason=%s place=mac", level, teamID, project, logUsernameForUserID(actor), reason)
		externalError(w, status, reason, line)
	}
	if !companyTeamsOn() {
		featureFlagRefused(companyTeamsFlag, "project_people")
		refuse(http.StatusNotFound, "feature_off", companyTeamsOffLine)
		return
	}
	if !isCompanyTeamID(teamID) {
		refuse(http.StatusBadRequest, "invalid_team", "Pick a Team from Organization › Teams.")
		return
	}
	if crewPeopleKind(project) == crewKindMacNever {
		refuse(http.StatusConflict, "mac_never_online", crewPeopleNeverOnlineLine)
		return
	}
	t, err := readCrewTeamOrNew(project, actor)
	if err != nil || !crewTeamCanManage(t, actor) {
		refuse(http.StatusForbidden, "team_owner_required", "Only people who work in this project change its people. Ask its owner to add you.")
		return
	}
	teams, _ := readCompanyTeams()
	team, exists := findCompanyTeam(teams, teamID)
	if !exists {
		refuse(http.StatusNotFound, "team_not_found", "That Team doesn't exist any more. Pick one from Organization › Teams.")
		return
	}
	linked := false
	if rec, ok := crewOwnerRecord(project); ok {
		if _, selected := rec.TeamSelections[teamID]; selected {
			refuse(409, "edit_selection", "This project uses selected people. Use Edit access in People to change the selection.")
			return
		}
		linked = slices.Contains(rec.CompanyTeams, teamID)
	}
	if linked == adding {
		changed := false
		note := "The " + team.Name + " Team is already in this project."
		if !adding {
			note = "The " + team.Name + " Team isn't in this project."
		}
		view := api.crewPeopleViewFor(claims, t)
		externalJSON(w, apicontract.CrewPeopleReply{Changed: &changed, Note: note, View: &view})
		return
	}
	if !in.Confirm {
		people := companyTeamActivePeople(team)
		preview := crewTeamConfirm{Title: fmt.Sprintf("Add the %s Team to this project?", team.Name), Button: "Add Team",
			Happens: []string{fmt.Sprintf("Everyone in it (%d %s) works in this project through its agents, or by opening it online, and so does anyone added to the Team later.", people, plural(people, "person", "people"))},
			Stays:   []string{"Nothing is copied to their computers.", "The Team itself and its other projects."}}
		if !adding {
			preview = crewTeamConfirm{Title: fmt.Sprintf("Remove the %s Team from this project?", team.Name), Button: "Remove Team",
				Happens: []string{"Its people no longer work in this project, unless they were added on their own.", "Anything they are running in this project stops."},
				Stays:   []string{"The Team itself and its other projects."}}
		}
		externalJSON(w, apicontract.CrewPeopleReply{ConfirmNeeded: true, Preview: &preview,
			Next: "Nothing changed yet. Show the person this box in plain words (what happens, what stays) and ask. Change it only when they agree: call again with the same arguments and confirm=true."})
		return
	}
	started := false
	if adding && !t.On {
		// The first share: the Team's own save makes the record (and turns a Remote Route into its project), switched on.
		current := t
		current.On = true
		save := r.WithContext(context.WithValue(r.Context(), crewTeamShareStartKey{}, true))
		if !crewPeopleRunShare(w, save, func(rec http.ResponseWriter, req *http.Request) { api.putCrewTeam(rec, req, project, current) }) {
			log.Printf("[COMPANY_TEAMS] event=refused op=%s team=%s project=%s actor=%s person= reason=team_record_failed place=mac", level, teamID, project, logUsernameForUserID(actor))
			return
		}
		started = true
	}
	rec, ok := crewOwnerRecord(project)
	if !ok {
		refuse(http.StatusConflict, "no_project", "This project isn't online on this server right now. Open it on its Mac and try again.")
		return
	}
	if _, err := defaultProjectOwners().SetCompanyTeam(rec.Product, rec.Folder, teamID, adding); err != nil {
		log.Printf("[COMPANY_TEAMS] event=refused op=%s team=%s project=%s actor=%s person= reason=save_failed place=mac err=%q", level, teamID, project, logUsernameForUserID(actor), err.Error())
		externalError(w, http.StatusInternalServerError, "failed", "The change could not be saved. Try again.")
		return
	}
	fresh, err := readCrewTeam(project)
	if err != nil {
		fresh = t
	}
	if !adding {
		root := crewProjectRootByID(project)
		for _, m := range team.Members {
			if m != fresh.OwnerID && !fresh.member(m) && root != "" {
				api.stopRemovedOwnerSessions(m, root)
			}
		}
	}
	go pushCrewTeamRecordChangedForce(fresh) // its people's Macs and panels read the change now
	event := map[bool]string{true: "project_team_added", false: "project_team_removed"}[adding]
	log.Printf("[COMPANY_TEAMS] event=%s team=%s project=%s actor=%s person= people=%d place=mac team_started=%t", event, teamID, project, logUsernameForUserID(actor), len(team.Members), started)
	log.Printf("[PROJECT_PEOPLE] event=person_change project=%s actor=%s person= team=%s level=%s from=none outcome=changed place=mac", project, logUsernameForUserID(actor), teamID, level)
	changed := true
	reply := apicontract.CrewPeopleReply{Changed: &changed}
	if fresh.member(actor) || crewTeamCanManage(fresh, actor) {
		view := api.crewPeopleViewFor(claims, fresh)
		reply.View = &view
	} else {
		reply.Note = "You were here through the " + team.Name + " Team, so you are no longer in this project."
	}
	externalJSON(w, reply)
}

// --- The New screen's "Who works here" for a project made on this Mac (#8127 Phase 4): the Mac makes the project,
// puts it online on the chosen server (the project's server record, as Start Team did), then adds each pick through
// that server's People list, the same change the panel sends.

// addNewMacProjectPeople runs on the Mac app after it made project. It returns one plain warning when something could
// not be added; the project itself is made either way.
func (api *StreamingAPI) addNewMacProjectPeople(ctx context.Context, claims *UserClaims, project string, in *newProjectPeople) []string {
	if in == nil || claims == nil || len(in.Teams)+len(in.People) == 0 {
		return nil
	}
	refuse := func(reason, line string) []string {
		log.Printf("[COMPANY_TEAMS] event=who_works_here project=%s actor=%s teams=%d people=%d added=0 outcome=refused reason=%s place=mac", project, logUsernameForUserID(claims.UserID), len(in.Teams), len(in.People), reason)
		return []string{line}
	}
	if len(in.Teams)+len(in.People) > newProjectPeopleMax {
		return refuse("too_many", fmt.Sprintf("Your project is ready and private. Pick up to %d Teams and people, or add them from its People list.", newProjectPeopleMax))
	}
	connection, err := desktopConnectionFor(claims.UserID, strings.TrimSpace(in.Server))
	if err != nil || strings.TrimSpace(in.Server) == "" {
		return refuse("no_server", "Your project is ready and private. Add people from its People list once it is online.")
	}
	binding, _ := crewroot.ReadSync(project)
	if binding == nil {
		if !desktopServerSupportsRelay(ctx, claims.UserID, connection) {
			return refuse("server_update_needed", "Your project is ready and private: its server needs an update before people can be added.")
		}
		_, manifest, ok := api.resolveExternalWorkspace(ctx, claims, project)
		if !ok {
			return refuse("no_project", "Your project is ready and private. Add people from its People list.")
		}
		if err := api.createDesktopCrewRelayTwin(ctx, claims.UserID, connection, project, manifest.displayTitle()); err != nil {
			log.Printf("[COMPANY_TEAMS] event=who_works_here project=%s actor=%s outcome=refused reason=online_failed place=mac err=%q", project, logUsernameForUserID(claims.UserID), err.Error())
			return []string{"Your project is ready and private, but it couldn't go online on " + crewTeamMonitorServerName(connection) + " to add people. Add them from its People list."}
		}
		binding, _ = crewroot.ReadSync(project)
	}
	if binding == nil || binding.PeerProjectID == "" || binding.ConnectionID != connection.ID {
		return refuse("other_server", "Your project is ready and private. Add people from its People list.")
	}
	changes := []crewPeopleChange{}
	for _, id := range in.Teams {
		if id = strings.TrimSpace(id); isCompanyTeamID(id) {
			changes = append(changes, crewPeopleChange{Level: apicontract.CrewPeopleMoveTeamAdd, Team: id, Confirm: true})
		}
	}
	for _, id := range in.People {
		if id = strings.TrimSpace(id); id != "" && id != claims.UserID {
			changes = append(changes, crewPeopleChange{Person: id, Level: apicontract.CrewPeopleMoveWorks, Confirm: true})
		}
	}
	route := "/api/crew-teams/" + url.PathEscape(binding.PeerProjectID) + "/people"
	added, failed := 0, []string{}
	for _, change := range changes {
		var reply apicontract.CrewPeopleReply
		if err := crewTeamRemoteJSON(withCrewTeamCaller(ctx, "who_works_here"), claims.UserID, connection, http.MethodPost, route, change, &reply); err != nil {
			line := "One choice could not be added."
			var refused *crewRemoteHTTPError
			if errors.As(err, &refused) && strings.TrimSpace(refused.Message) != "" {
				line = refused.Message
			}
			failed = append(failed, line)
			continue
		}
		added++
	}
	outcome := "added"
	if len(failed) > 0 {
		outcome = "partly_added"
	}
	log.Printf("[COMPANY_TEAMS] event=who_works_here project=%s actor=%s teams=%d people=%d added=%d refused=%d outcome=%s place=mac server_project=%s", project, logUsernameForUserID(claims.UserID), len(in.Teams), len(in.People), added, len(failed), outcome, binding.PeerProjectID)
	if len(failed) == 0 {
		return nil
	}
	return []string{"Your project is ready, but not everyone you picked could be added: " + strings.Join(failed, " ") + " Add them from the project's People list."}
}
