package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// The first-time Team wizard (owner, 9 Nov, approved mock "First-time Team wizard"). The server says when a Crew's
// Team is new (crewTeamIsNew, sent as new_team on the Team tab reply) and supplies each step's options
// (GET /crew-teams/{project}/setup); the page only renders them. One save at Finish (POST .../setup) runs the saves
// that already exist, in order: the Team save (Team on, the people invited, folder choice) and the owner's own agent
// choices. Nothing is saved before Finish, and no access
// rule is new: every step goes through the route that owns it. From chat or MCP the same writes are the team_sync
// tool's settings, people and agent actions.

// crewTeamIsNew: the Crew has no Team yet (no record, or off with nobody in it) and the viewer is the Crew's owner.
func crewTeamIsNew(t crewTeam, viewer string) bool {
	return viewer != "" && viewer == t.OwnerID && !t.On && len(t.People) == 0
}

type crewWizardPerson = apicontract.TeamWizardPerson
type crewWizardAgent = apicontract.TeamWizardAgent
type crewWizardFolders = apicontract.TeamWizardFolders
type crewWizardView = apicontract.TeamWizardView
type crewWizardChoice = apicontract.TeamWizardChoice

// crewWizardAgents are the owner's own agents as the Team tab lists them while the Team is off, in their own order;
// IsDefault marks the default agent (#4046: it is an agent like any other).
func crewWizardAgents(ctx context.Context, t crewTeam) []crewWizardAgent {
	defaultKey := crewOwnerDefaultAgentKey(t.ProjectID)
	out := []crewWizardAgent{}
	for _, a := range crewTeamSoloAgents(ctx, t, crewTabSetupSource{}, defaultKey) {
		inTeam := false // agents from before the Team stay Private until their owner picks them (#6870)
		if saved, ok := t.registeredAgent(t.OwnerID, a.WatchKey); ok {
			inTeam = saved.InTeam
		}
		out = append(out, crewWizardAgent{Key: a.Key, Name: a.Name, InTeam: inTeam, IsDefault: a.Tab == macDefaultTab || crewTeamDefaultAgentWithKey(t, t.OwnerID, a.WatchKey, defaultKey)})
	}
	return out
}

// handleCrewTeamSetup is GET (the wizard's options) and POST (Finish) on /crew-teams/{project}/setup.
func (api *StreamingAPI) handleCrewTeamSetup(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	write := r.Method == http.MethodPost
	if !crewTeamClaims(claims, project, write) {
		externalError(w, 403, "team_forbidden", "Use your own account to set up this Team.")
		return
	}
	t, err := readCrewTeamOrNew(project, claims.UserID)
	if err != nil || !crewTeamCanManage(t, claims.UserID) || t.OwnerID != ownerOfCrewProjectID(project) || !crewTeamAccountActive(t.OwnerID) {
		externalError(w, 403, "team_owner_required", "Only this project's owner can set up its Team.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if write {
		api.finishCrewTeamSetup(w, r, claims, t)
		return
	}
	view := crewWizardView{NewTeam: crewTeamIsNew(t, claims.UserID), People: []crewWizardPerson{}, Agents: []crewWizardAgent{}, Folders: crewWizardFolders{Default: crewTeamDefaultFolder, Folders: []string{}}}
	if crewPeopleKind(project) == crewKindMacNever {
		view.PeopleBlocked = crewPeopleNeverOnlineLine
	}
	if !view.NewTeam || crewOwnerOnlineOfMacCrew(r, project, claims.UserID) {
		view.NewTeam = false
		externalJSON(w, view)
		return
	}
	if directory, _ := loadUserDirectory(); directory != nil {
		for _, u := range directory.Users {
			if u.ID != t.OwnerID && crewTeamAccountActive(u.ID) {
				view.People = append(view.People, crewWizardPerson{UserID: u.ID, Name: crewPersonShortName(u.ID), Email: u.Email})
			}
		}
	}
	slices.SortFunc(view.People, func(a, b crewWizardPerson) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	// The Crew's folders, through the Team tab's own folder route (a Crew on a Mac is read from its Mac).
	rec := httptest.NewRecorder()
	api.handleCrewTeamFolders(rec, mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/folders", nil).WithContext(r.Context()), map[string]string{"project": project}))
	var listing struct {
		Folders []string `json:"folders"`
		Offline string   `json:"offline"`
	}
	if rec.Code < 300 && json.Unmarshal(rec.Body.Bytes(), &listing) == nil {
		view.Folders.Folders, view.Folders.Offline = listing.Folders, listing.Offline
	}
	view.Folders.Default = crewTeamDefaultFolder
	if !slices.Contains(view.Folders.Folders, view.Folders.Default) {
		view.Folders.Folders = append([]string{view.Folders.Default}, view.Folders.Folders...) // a missing one is made
	}
	view.Agents = crewWizardAgents(r.Context(), t)
	externalJSON(w, view)
}

// finishCrewTeamSetup is the wizard's one save.
func (api *StreamingAPI) finishCrewTeamSetup(w http.ResponseWriter, r *http.Request, claims *UserClaims, t crewTeam) {
	project := t.ProjectID
	if !crewTeamIsNew(t, claims.UserID) {
		externalError(w, 409, "team_exists", "This project already has a Team. Change it on the Team tab.")
		return
	}
	var in crewWizardChoice
	if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in) != nil || len(in.People) > 100 {
		externalError(w, 400, "invalid_team", "Choose people and what this Team shares.")
		return
	}
	team := crewTeam{ProjectID: project, OwnerID: t.OwnerID, On: true, People: []crewTeamPerson{}}
	seen := map[string]bool{}
	for _, id := range in.People {
		if id == t.OwnerID || seen[id] || !crewTeamAccountActive(id) {
			log.Printf("[CREW_TEAM] project=%s actor=%s event=wizard_refused reason=invalid_person", project, logUsernameForUserID(claims.UserID))
			externalError(w, 400, "invalid_person", "Choose active people from your company.")
			return
		}
		seen[id] = true
		team.People = append(team.People, crewTeamPerson{UserID: id})
	}
	if len(team.People) > 0 && crewPeopleKind(project) == crewKindMacNever {
		log.Printf("[CREW_TEAM] project=%s actor=%s event=wizard_refused reason=mac_never_online", project, logUsernameForUserID(claims.UserID))
		externalError(w, 409, "mac_never_online", crewPeopleNeverOnlineLine)
		return
	}
	team.Folder = crewTeamFolder{Folders: []string{firstNonEmptyTrimmed(in.Folder, crewTeamDefaultFolder)}}
	// The Team save: the same route and checks as the Team tab (folder limits, invites, owner only).
	if !crewPeopleRunShare(w, r, func(rec http.ResponseWriter, req *http.Request) { api.putCrewTeam(rec, req, project, team) }) {
		return
	}
	var left []string
	// The owner's agents: apply the selection explicitly, including old Only me choices.
	// Turn the checked agents on first, so hiding the others never hides the last shared agent.
	fresh, err := readCrewTeam(project)
	if err != nil {
		fresh = team
	}
	agents := crewWizardAgents(r.Context(), fresh)
	if in.Agents == nil {
		for _, a := range agents {
			if a.InTeam {
				in.Agents = append(in.Agents, a.Key)
			}
		}
	}
	for _, a := range agents {
		if slices.Contains(in.Agents, a.Key) {
			var setup crewTeamNeedsSetupError
			if err := setCrewTeamAgentChoice(r.Context(), project, t.OwnerID, a.Key, true); errors.As(err, &setup) {
				left = append(left, a.Name+": set up what it's for and its limits in its own chat (Set up in chat), then share it")
			} else if err != nil {
				left = append(left, a.Name+": "+err.Error())
			}
		}
	}
	for _, a := range agents {
		if !slices.Contains(in.Agents, a.Key) {
			if err := setCrewTeamAgentChoice(r.Context(), project, t.OwnerID, a.Key, false); err != nil {
				left = append(left, a.Name+": "+err.Error())
			}
		}
	}
	log.Printf("[CREW_TEAM] project=%s actor=%s event=wizard_finished people=%d folders=%d left=%d", project, logUsernameForUserID(claims.UserID), len(team.People), len(team.Folder.Folders), len(left))
	if len(left) > 0 {
		externalError(w, 409, "setup_partial", "The Team is on, but some choices were not saved. "+strings.Join(left, " · "))
		return
	}
	externalJSON(w, map[string]any{"saved": true})
}
