package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Company Teams (#8127, Phase 1; spec deployments docs/teams-and-projects.md): a Team is a group of people in the
// company (Engineering, QA), made once in Organization › Teams, that works on many projects. An online project's one
// People list (crew_project_people.go, #7981) can hold whole company Teams: everyone in the Team is a Member there
// "via <Team>", read live from the Team at every check and never copied per person. Adding a person to the Team gives
// them every project that has it; removing them takes it away unless they were also added directly.
//
// The Teams live in the app's STATE area (<state root>/company-teams/teams.json: 0700 directory, 0600 file), where
// neither a person nor an agent turn can write them, like ownership/projects.json. Any company member creates a Team
// and adds or removes its people; its creator or an admin renames or deletes it. Behind the company_teams flag: off,
// the store is never read and nothing anywhere changes.

const (
	companyTeamsFlag     = "company_teams"
	companyTeamsDir      = "company-teams"
	companyTeamsFileName = "teams.json"
	companyTeamIDPrefix  = "cteam_"
	companyTeamNameMax   = 60
	companyTeamsOffLine  = "Company Teams aren't switched on on this server yet. Add people to the project one by one for now."
	// companyTeamsOverviewAdminsOnly is the refusal of the Teams overview's data to someone who isn't an admin.
	companyTeamsOverviewAdminsOnly = "The Teams overview is for admins. Open a project to see its People and what they're working on."
)

// companyTeamsOn: the flag, on a server only. A Mac project follows the flag of the server that keeps its Team record.
func companyTeamsOn() bool { return !IsLocalMode() && featureflags.On(companyTeamsFlag) }

// companyTeam is one company Team as saved.
type companyTeam struct {
	Selected  bool     `json:"-"` // project view only; never a company roster
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Members   []string `json:"members"`
	CreatedBy string   `json:"created_by"`
	CreatedAt string   `json:"created_at"`
}

type companyTeamsFile struct {
	SchemaVersion int           `json:"schema_version"`
	Teams         []companyTeam `json:"teams"`
}

func isCompanyTeamID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), companyTeamIDPrefix)
}

// companyTeamsStore keeps the parsed file while it is unchanged: the project-people resolver reads it on access checks.
var companyTeamsStore struct {
	sync.Mutex
	path  string
	size  int64
	mtime time.Time
	teams []companyTeam
}

func companyTeamsPath() (string, error) {
	// A test binary never touches the real state area (as defaultProjectOwners).
	if testing.Testing() && strings.TrimSpace(os.Getenv("AGENTWORKS_STATE_ROOT")) == "" {
		return "", errors.New("no state area")
	}
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, companyTeamsDir, companyTeamsFileName), nil
}

// readCompanyTeams is every company Team. A missing file is none.
func readCompanyTeams() ([]companyTeam, error) {
	path, err := companyTeamsPath()
	if err != nil {
		return nil, err
	}
	companyTeamsStore.Lock()
	defer companyTeamsStore.Unlock()
	return readCompanyTeamsLocked(path)
}

func readCompanyTeamsLocked(path string) ([]companyTeam, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return []companyTeam{}, nil
	}
	if err != nil {
		return nil, err
	}
	s := &companyTeamsStore
	if s.path == path && s.size == info.Size() && s.mtime.Equal(info.ModTime()) {
		return slices.Clone(s.teams), nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file companyTeamsFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("company Teams file unreadable: %w", err)
	}
	s.path, s.size, s.mtime, s.teams = path, info.Size(), info.ModTime(), file.Teams
	return slices.Clone(file.Teams), nil
}

// changeCompanyTeams applies fn to the Teams and saves the result atomically when fn reports a change.
func changeCompanyTeams(fn func([]companyTeam) ([]companyTeam, bool, error)) error {
	path, err := companyTeamsPath()
	if err != nil {
		return err
	}
	companyTeamsStore.Lock()
	defer companyTeamsStore.Unlock()
	companyTeamsStore.path = "" // read fresh
	teams, err := readCompanyTeamsLocked(path)
	if err != nil {
		return err
	}
	next, changed, err := fn(teams)
	if err != nil || !changed {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(companyTeamsFile{SchemaVersion: 1, Teams: next}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".teams-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(append(encoded, '\n'))
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o600)
	}
	if werr == nil {
		werr = os.Rename(name, path)
	}
	if werr != nil {
		_ = os.Remove(name)
		return werr
	}
	companyTeamsStore.path = ""
	signalSharedGuidance()
	go syncCompanyMCPsForTeamsChange()
	return nil
}

func findCompanyTeam(teams []companyTeam, id string) (companyTeam, bool) {
	for _, t := range teams {
		if t.ID == id {
			return t, true
		}
	}
	return companyTeam{}, false
}

// companyTeamsLinked are the company Teams in an online project's People that still exist, in the order added. None
// while the flag is off.
func companyTeamsLinked(rec projectOwnerRecord) []companyTeam {
	if (len(rec.CompanyTeams) == 0 && len(rec.TeamSelections) == 0) || !companyTeamsOn() {
		return nil
	}
	teams, err := readCompanyTeams()
	if err != nil {
		logOnChange("company_teams_read_failed", "[COMPANY_TEAMS] event=refused reason=read_failed err=%q", err.Error())
		return nil
	}
	return linkedProjectTeams(rec, teams)
}

// Use the same roster snapshot for the selected Team and all overlapping grants.
func linkedProjectTeams(rec projectOwnerRecord, teams []companyTeam) []companyTeam {
	out := []companyTeam{}
	for _, id := range rec.CompanyTeams {
		if t, ok := findCompanyTeam(teams, id); ok {
			out = append(out, t)
		}
	}
	// Resolve fixed grants through the same project membership checks as everyone else.
	// A rename, deletion or later join to the source Team cannot change this list.
	for _, id := range sortedSelectionIDs(rec) {
		pick := rec.TeamSelections[id]
		name := pick.Name
		if t, ok := findCompanyTeam(teams, id); ok {
			name = t.Name
		}
		out = append(out, companyTeam{ID: id, Name: name, Members: pick.People, Selected: true})
	}
	return out
}

// crewCompanyTeamUserIDs are the people a project has through its company Teams, without its owner and co-owners (they
// keep their own place), as crewProjectTeamUserIDs does for project Teams. Active accounts are checked by the callers.
func crewCompanyTeamUserIDs(rec projectOwnerRecord) []string {
	ids := []string{}
	for _, t := range companyTeamsLinked(rec) {
		for _, id := range t.Members {
			if id != "" && id != rec.OwnerID && !containsID(rec.CoOwners, id) && !containsID(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// logCompanyTeamsPanelView records what the Team panel's People list shows where company Teams are on (#8127): the
// header is the project, people rows, and how many carry a Team tag.
func logCompanyTeamsPanelView(project, viewer, kind string, people, viaTeam int) {
	logOnChange("company_teams_panel_view|"+project+"|"+viewer, "[COMPANY_TEAMS] event=panel_view project=%s viewer=%s kind=%s header=project people=%d via_team=%d", project, logUsernameForUserID(viewer), kind, people, viaTeam)
}

// companyTeamActivePeople counts a Team's people who can use projects here.
func companyTeamActivePeople(t companyTeam) int {
	n := 0
	for _, id := range t.Members {
		if crewTeamAccountActive(id) {
			n++
		}
	}
	return n
}

// crewCompanyTeamHas says whether target (a sanitized id) is an active member of one of rec's company Teams.
func crewCompanyTeamHas(rec projectOwnerRecord, target string) bool {
	for _, id := range crewCompanyTeamUserIDs(rec) {
		if sanitizeUserIDForPath(id) == target && crewTeamAccountActive(id) {
			return true
		}
	}
	return false
}

// --- Phase 2b (#8127): an online project's Team features (Team chats and agents, the shared folder's sync, the Team
// vault) read who is in it from the project's People, not from team.json, while company_teams is on. So people moved
// out of team.json into People (the migration) or into a company Team keep every Team feature, and someone taken off
// the Team loses them at once. A Remote Route's Team and every Team while the flag is off keep reading team.json. The
// Team's on/off switch, folder and agents' Team/Private choices stay as they are.
//
// Phase 4 (#8127; owner, 14 Dec 20:55: "Mac projects without sync"): a Mac project's People are its owner, the people
// in its team.json (its direct People) and everyone in the company Teams on its owner record (company_teams, the same
// field an online project uses). Adding a Team lists the project for its members: they work in it through its Team
// agents or by opening it online. No file sync onto their Macs and no invite to accept.

const (
	crewPeopleSourceTeamJSON = ""
	crewPeopleSourceOnline   = "online"
	crewPeopleSourceMac      = "mac"
)

// crewTeamPeopleSource says where t's people come from: its online project's People, its Mac project's People
// (team.json plus its company Teams), or team.json alone (the flag off, or no project record).
func crewTeamPeopleSource(t crewTeam) string {
	source, _ := crewTeamPeopleSourceRecord(t)
	return source
}

// crewTeamPeopleSourceRecord is crewTeamPeopleSource plus the project record it read, so a member check reads the
// record once instead of once here, once more in crewLivesOnServer and again in crewProjectPeopleHas.
func crewTeamPeopleSourceRecord(t crewTeam) (string, projectOwnerRecord) {
	if t.ProjectID == "" || !companyTeamsOn() {
		return crewPeopleSourceTeamJSON, projectOwnerRecord{}
	}
	out, reason := crewPeopleSourceOnline, "online_project"
	rec, found := crewOwnerRecord(t.ProjectID)
	if !found {
		out, reason = crewPeopleSourceTeamJSON, "no_project"
	} else if !crewRecordLivesOnServer(rec) {
		out, reason = crewPeopleSourceMac, "mac_project"
	}
	source := "people"
	if out == crewPeopleSourceTeamJSON {
		source = "team_json"
	}
	logOnChangeEvery("company_teams_people_source|"+t.ProjectID, logOnChangeSteady, "[COMPANY_TEAMS] event=people_source project=%s source=%s reason=%s", t.ProjectID, source, reason)
	return out, rec
}

// crewMacProjectTeamMembers are the people a Mac project has through its company Teams (none while the flag is off),
// without its owner, each once, with an active account.
func crewMacProjectTeamMembers(t crewTeam) []string {
	rec, ok := crewOwnerRecord(t.ProjectID)
	if !ok {
		return nil
	}
	ids := []string{}
	for _, team := range companyTeamsLinked(rec) {
		for _, id := range team.Members {
			if id != "" && id != t.OwnerID && !containsID(ids, id) && crewTeamAccountActive(id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// macPeopleHas: user is one of a Mac project's People besides its owner: in team.json (an invite from before the flag
// counts: see waitsToJoin), or in one of its company Teams. The caller checked the flag and that the Team is on.
func (t crewTeam) macPeopleHas(user string) bool {
	if slices.ContainsFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == user }) {
		return true
	}
	return containsID(crewMacProjectTeamMembers(t), user)
}

// waitsToJoin: p is an invite still waiting to be accepted. Where company Teams are on, a Mac project's invites from
// before the flag are direct People, in at once with nothing to accept (#8127; decided 15 Dec: "old invites on Mac
// projects become direct People"); the migration then clears them in team.json (mac_kept, invites_joined).
func (t crewTeam) waitsToJoin(p crewTeamPerson) bool {
	return p.Invited && crewTeamPeopleSource(t) != crewPeopleSourceMac
}

// crewProjectPeopleHas says whether user is in an online project's People: its owner, a co-owner, a direct Member or a
// Member through a Team (company or linked project Team), read live, with an active account.
func crewProjectPeopleHas(project, user string) bool {
	rec, ok := crewOwnerRecord(project)
	return ok && crewRecordPeopleHas(rec, user)
}

// crewRecordPeopleHas is crewProjectPeopleHas for a record the caller already read.
func crewRecordPeopleHas(rec projectOwnerRecord, user string) bool {
	if strings.TrimSpace(user) == "" {
		return false
	}
	if user == rec.OwnerID {
		return true
	}
	// Direct places first; the Teams' people (a scan of the Team records) only when not found there.
	if containsID(rec.CoOwners, user) || containsID(rec.Users, user) {
		return crewTeamAccountActive(user)
	}
	return containsID(crewProjectTeamUserIDs(rec), user) && crewTeamAccountActive(user)
}

// crewProjectPeopleIDs are everyone in an online project's People besides its owner (co-owners, direct Members, then
// Members through a Team), each once, with an active account.
func crewProjectPeopleIDs(rec projectOwnerRecord) []string {
	ids := []string{}
	for _, id := range append(append(append([]string{}, rec.CoOwners...), rec.Users...), crewProjectTeamUserIDs(rec)...) {
		if id != "" && id != rec.OwnerID && !containsID(ids, id) && crewTeamAccountActive(id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// peopleRows are the Team's people as its features list them (who gets its folder synced, whose agents are listed,
// who is in its vault): team.json's people, or for an online project with company_teams on, its People as joined
// people (keeping a person's saved team.json entry, such as their Mac, when they still have one). A Mac project with
// company_teams on lists team.json's people (invites included) and then its company Teams' members as joined people.
func (t crewTeam) peopleRows() []crewTeamPerson {
	switch crewTeamPeopleSource(t) {
	case crewPeopleSourceTeamJSON:
		return t.People
	case crewPeopleSourceMac:
		out := slices.Clone(t.People)
		for i := range out {
			out[i].Invited = false // a Mac project's invites are direct People (waitsToJoin)
		}
		for _, id := range crewMacProjectTeamMembers(t) {
			if slices.ContainsFunc(out, func(p crewTeamPerson) bool { return p.UserID == id }) {
				continue
			}
			out = append(out, crewTeamPerson{UserID: id})
		}
		return out
	}
	rec, ok := crewOwnerRecord(t.ProjectID)
	if !ok {
		return nil
	}
	out := []crewTeamPerson{}
	for _, id := range crewProjectPeopleIDs(rec) {
		if id == t.OwnerID {
			continue
		}
		row := crewTeamPerson{UserID: id}
		if at := slices.IndexFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == id && !p.Invited }); at >= 0 {
			row = t.People[at]
		}
		out = append(out, row)
	}
	return out
}

// newProjectPeople is the New screen's optional "Who works here" (#8127, owner 14 Dec: a new project starts private;
// the maker may pick Teams and people in the form). Empty keeps the project private.
type newProjectPeople struct {
	Teams  []string `json:"teams,omitempty"`
	People []string `json:"people,omitempty"`
	// Server is, for a project made on this Mac, the saved server it is shared through (#8127 Phase 4).
	Server string `json:"server,omitempty"`
}

const newProjectPeopleMax = 50

// addNewProjectPeople puts the chosen Teams and people in a just-made online project's People through the People
// list's own change path (changeCrewServerPerson, confirmed), so the checks and log lines are the panel's. On the Mac
// app it shares a project made on this Mac through its server (addNewMacProjectPeople). It returns
// one plain warning when something could not be added; the project itself is made either way.
func (api *StreamingAPI) addNewProjectPeople(ctx context.Context, claims *UserClaims, project string, in *newProjectPeople) []string {
	if in == nil || claims == nil || len(in.Teams)+len(in.People) == 0 {
		return nil
	}
	if IsLocalMode() {
		return api.addNewMacProjectPeople(ctx, claims, project, in) // a project made on this Mac (#8127 Phase 4)
	}
	refuse := func(reason, line string) []string {
		log.Printf("[COMPANY_TEAMS] event=who_works_here project=%s actor=%s teams=%d people=%d added=0 outcome=refused reason=%s", project, logUsernameForUserID(claims.UserID), len(in.Teams), len(in.People), reason)
		return []string{line}
	}
	switch {
	case !companyTeamsOn():
		featureFlagRefused(companyTeamsFlag, "who_works_here")
		return refuse("feature_off", "Your project is ready and private. Add people from its People list.")
	case !crewLivesOnServer(project):
		return refuse("not_online", "Your project is ready and private: people are added to projects that work online.")
	case len(in.Teams)+len(in.People) > newProjectPeopleMax:
		return refuse("too_many", fmt.Sprintf("Your project is ready and private. Pick up to %d Teams and people, or add them from its People list.", newProjectPeopleMax))
	}
	changes := []crewPeopleChange{}
	for _, id := range in.Teams {
		if id = strings.TrimSpace(id); isCompanyTeamID(id) {
			changes = append(changes, crewPeopleChange{Level: apicontract.CrewPeopleMoveTeamAdd, Team: id, Confirm: true})
		}
	}
	for _, id := range in.People {
		if id = strings.TrimSpace(id); id != "" && id != claims.UserID {
			changes = append(changes, crewPeopleChange{Level: apicontract.CrewPeopleMoveWorks, Person: id, Confirm: true})
		}
	}
	added, failed := 0, []string{}
	for _, change := range changes {
		rec := httptest.NewRecorder()
		api.changeCrewServerPerson(rec, claims, project, change)
		if rec.Code == http.StatusOK {
			added++
			continue
		}
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		failed = append(failed, externalErrorMessage(body, "One choice could not be added."))
	}
	outcome := "added"
	if len(failed) > 0 {
		outcome = "partly_added"
	}
	log.Printf("[COMPANY_TEAMS] event=who_works_here project=%s actor=%s teams=%d people=%d added=%d refused=%d outcome=%s", project, logUsernameForUserID(claims.UserID), len(in.Teams), len(in.People), added, len(failed), outcome)
	if len(failed) == 0 {
		return nil
	}
	return []string{"Your project is ready, but not everyone you picked could be added: " + strings.Join(failed, " ") + " Add them from the project's People list."}
}

// --- The Teams themselves: list, create, rename, delete, add and remove a person. One set of checks for the routes and
// the team_sync / crew_team_sync tools.

type companyTeamPersonView struct {
	apicontract.UserAvatarFields
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Email  string `json:"email,omitempty"`
	You    bool   `json:"you,omitempty"`
}

// companyTeamProjectView is one online project a Team is in (its People holds the Team). Everyone who sees the Team
// sees the names (one company per server); can_open says whether this viewer works there and so may open it.
type companyTeamProjectView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	CanOpen bool   `json:"can_open,omitempty"`
}

type companyTeamView struct {
	ID     string                  `json:"id"`
	Name   string                  `json:"name"`
	People []companyTeamPersonView `json:"people"`
	// Projects are the online projects whose People hold this Team, by name.
	Projects  []companyTeamProjectView `json:"projects"`
	CreatedBy string                   `json:"created_by"`
	CreatedAt string                   `json:"created_at"`
	// CanManage: the viewer renames and deletes it (its creator or an admin). Everyone adds and removes people.
	CanManage bool `json:"can_manage,omitempty"`
}

type companyTeamsView struct {
	On        bool              `json:"on"`
	Intro     string            `json:"intro,omitempty"`
	CanCreate bool              `json:"can_create,omitempty"`
	Teams     []companyTeamView `json:"teams"`
	Changed   *bool             `json:"changed,omitempty"`
	Note      string            `json:"note,omitempty"`
	Team      *companyTeamView  `json:"team,omitempty"`
	// UnassignedPeople and Unassigned (admins only): how many people can use projects here and are in no Team, and who
	// they are, for the "Not in a Team" row.
	UnassignedPeople *int                    `json:"unassigned_people,omitempty"`
	Unassigned       []companyTeamPersonView `json:"unassigned,omitempty"`
	// Overview: the viewer may open the Teams overview (admins only where company Teams are on); the app shows its tab
	// only when true.
	Overview bool `json:"overview"`
}

type companyTeamsRefusal struct {
	status        int
	code, message string
}

// companyTeamsOverviewAllowed: where company Teams are on, the Teams overview (Organization › Teams › Overview, and the
// same board in the top bar's Team monitor) is for admins only (owner, 15 Dec, #8127). With the flag off everyone keeps it.
func companyTeamsOverviewAllowed(claims *UserClaims) bool {
	return !companyTeamsOn() || claimsIsAdmin(claims)
}

func companyTeamsCanUse(claims *UserClaims) bool {
	return claims != nil && claims.UserID != "" && claims.Provider != "bot_route" && crewTeamAccountActive(claims.UserID)
}

// companyTeamMaker is who made a Team, as people read it. A Team made when an admin added someone on the host
// (`server add-user --teams`) or by the one-off migration has no maker: only admins rename or delete it.
func companyTeamMaker(t companyTeam) string {
	if t.CreatedBy == "" {
		return "an admin"
	}
	return crewPersonShortName(t.CreatedBy)
}

func companyTeamViewFor(t companyTeam, viewer string, admin bool, projects []companyTeamProjectView) companyTeamView {
	directory, _ := loadUserDirectory()
	if projects == nil {
		projects = []companyTeamProjectView{}
	}
	view := companyTeamView{ID: t.ID, Name: t.Name, People: []companyTeamPersonView{}, Projects: projects, CreatedBy: companyTeamMaker(t), CreatedAt: t.CreatedAt,
		CanManage: admin || (t.CreatedBy != "" && t.CreatedBy == viewer)}
	for _, id := range t.Members {
		if !crewTeamAccountActive(id) {
			continue
		}
		person := companyTeamPersonView{UserAvatarFields: avatarFieldsFor(id, ""), UserID: id, Name: crewPersonShortName(id), You: id == viewer}
		if directory != nil {
			if record := directory.byID(id); record != nil {
				person.Email = record.Email
			}
		}
		view.People = append(view.People, person)
	}
	return view
}

func companyTeamsListView(claims *UserClaims) companyTeamsView {
	if !companyTeamsOn() {
		return companyTeamsView{Teams: []companyTeamView{}, Overview: true}
	}
	teams, _ := readCompanyTeams()
	sort.SliceStable(teams, func(i, j int) bool { return strings.ToLower(teams[i].Name) < strings.ToLower(teams[j].Name) })
	admin := claimsIsAdmin(claims)
	view := companyTeamsView{On: true, CanCreate: companyTeamsCanUse(claims), Teams: []companyTeamView{}, Overview: admin,
		Intro: "Add a Team to a project's People and everyone in it works there. A Team doesn't open anyone's private projects."}
	projects := companyTeamsProjects(claims.UserID)
	for _, t := range teams {
		view.Teams = append(view.Teams, companyTeamViewFor(t, claims.UserID, admin, projects[t.ID]))
	}
	unassigned := "-" // only admins get the people in no Team
	if admin {
		view.Unassigned = companyTeamsUnassignedPeople(teams, claims.UserID)
		n := len(view.Unassigned)
		view.UnassignedPeople, unassigned = &n, fmt.Sprint(n)
	}
	logOnChange("company_teams_list_view|"+claims.UserID, "[COMPANY_TEAMS] event=list_view viewer=%s teams=%d unassigned=%s overview=%t", logUsernameForUserID(claims.UserID), len(teams), unassigned, view.Overview)
	return view
}

// companyTeamsProjects are, by Team ID, the projects (online, and Mac projects with a Team record here) whose People
// hold that Team, sorted by name. can_open is whether viewer works in the project (its People, read live), so the
// screen opens only what the viewer can.
func companyTeamsProjects(viewer string) map[string][]companyTeamProjectView {
	all, err := defaultProjectOwners().All()
	if err != nil {
		logOnChange("company_teams_projects_failed", "[COMPANY_TEAMS] event=refused op=list_projects reason=read_failed err=%q", err.Error())
		return nil
	}
	out := map[string][]companyTeamProjectView{}
	for _, rec := range all {
		if len(rec.CompanyTeams) == 0 || rec.Product != crewProfileID || rec.ProjectID == "" {
			continue
		}
		_, name := crewOwnerAndTitle(rec.ProjectID)
		row := companyTeamProjectView{ID: rec.ProjectID, Name: name}
		if crewLivesOnServer(rec.ProjectID) {
			row.CanOpen = crewProjectPeopleHas(rec.ProjectID, viewer)
		} else if t, err := readCrewTeamReadOnly(rec.ProjectID); err == nil && t.OwnerID == rec.OwnerID {
			row.CanOpen = t.member(viewer) // a Mac project's People (#8127 Phase 4)
		} else {
			continue // a Mac project with no Team record here
		}
		for _, id := range rec.CompanyTeams {
			if !slices.ContainsFunc(out[id], func(p companyTeamProjectView) bool { return p.ID == row.ID }) {
				out[id] = append(out[id], row)
			}
		}
	}
	for id := range out {
		sort.SliceStable(out[id], func(i, j int) bool { return strings.ToLower(out[id][i].Name) < strings.ToLower(out[id][j].Name) })
	}
	return out
}

// companyTeamsUnassignedPeople are the people who can use projects here (active, not disabled) and are in no Team, by
// name, as the Team rows show their people.
func companyTeamsUnassignedPeople(teams []companyTeam, viewer string) []companyTeamPersonView {
	out := []companyTeamPersonView{}
	directory, err := loadUserDirectory()
	if err != nil || directory == nil {
		return out
	}
	inTeam := map[string]bool{}
	for _, t := range teams {
		for _, id := range t.Members {
			inTeam[id] = true
		}
	}
	for _, rec := range directory.Users {
		if rec.ID != "" && !rec.Disabled && !inTeam[rec.ID] && crewTeamAccountActive(rec.ID) {
			out = append(out, companyTeamPersonView{UserAvatarFields: avatarFieldsFor(rec.ID, ""), UserID: rec.ID, Name: crewPersonShortName(rec.ID), Email: rec.Email, You: rec.ID == viewer})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// companyTeamsDo runs one Team operation for claims: list, create (name), rename (team, name), delete (team),
// add_person or remove_person (team, person: email or user id). It returns the fresh list, or a refusal.
func (api *StreamingAPI) companyTeamsDo(claims *UserClaims, op, teamID, name, person string) (companyTeamsView, *companyTeamsRefusal) {
	actor := ""
	if claims != nil {
		actor = claims.UserID
	}
	teamID, name, person = strings.TrimSpace(teamID), strings.TrimSpace(name), strings.TrimSpace(person)
	refuse := func(status int, reason, message string) (companyTeamsView, *companyTeamsRefusal) {
		log.Printf("[COMPANY_TEAMS] event=refused op=%s team=%s project= actor=%s person=%s reason=%s", op, teamID, logUsernameForUserID(actor), logUsernameForUserID(person), reason)
		return companyTeamsView{}, &companyTeamsRefusal{status: status, code: reason, message: message}
	}
	if !companyTeamsOn() {
		featureFlagRefused(companyTeamsFlag, "company_teams_"+op)
		if op == "list" {
			return companyTeamsListView(claims), nil
		}
		return refuse(http.StatusNotFound, "feature_off", companyTeamsOffLine)
	}
	if !companyTeamsCanUse(claims) {
		return refuse(http.StatusForbidden, "not_company_member", "Only people with project access on this server use company Teams. Ask an admin to give you project access.")
	}
	if op == "list" {
		return companyTeamsListView(claims), nil
	}
	if (op == "create" || op == "rename") && (name == "" || len([]rune(name)) > companyTeamNameMax) {
		return refuse(http.StatusBadRequest, "invalid_name", fmt.Sprintf("Give the Team a name, up to %d characters, such as Engineering.", companyTeamNameMax))
	}
	var target runSharePerson
	if op == "add_person" || op == "remove_person" {
		found, ok := resolveCrewPerson(person)
		if !ok && op == "remove_person" && person != "" {
			// Someone whose account is gone can still be taken off a Team by their id.
			found, ok = runSharePerson{ID: person}, true
		}
		if !ok {
			return refuse(http.StatusNotFound, "not_found", "That person hasn't signed in to this server yet. Ask them to sign in once, then add them.")
		}
		if op == "add_person" && !crewTeamAccountActive(found.ID) {
			return refuse(http.StatusConflict, "inactive", firstNonEmptyTrimmed(found.Username, found.Email)+" can't use projects on this server. Ask an admin to give them project access first.")
		}
		target, person = found, found.ID
	}
	admin := claimsIsAdmin(claims)
	var refusal *companyTeamsRefusal
	var saved companyTeam
	changed, note, event := false, "", ""
	err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		if op == "create" {
			for _, t := range teams {
				if strings.EqualFold(t.Name, name) {
					_, refusal = refuse(http.StatusConflict, "name_taken", "There is already a Team called "+t.Name+". Add people to it, or pick another name.")
					return nil, false, nil
				}
			}
			id, err := newCompanyTeamID()
			if err != nil {
				return nil, false, err
			}
			saved = companyTeam{ID: id, Name: name, Members: []string{actor}, CreatedBy: actor, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
			teamID, changed, event = id, true, "created"
			return append(teams, saved), true, nil
		}
		at := slices.IndexFunc(teams, func(t companyTeam) bool { return t.ID == teamID })
		if at < 0 {
			_, refusal = refuse(http.StatusNotFound, "team_not_found", "That Team doesn't exist any more. Pick one from Organization › Teams.")
			return nil, false, nil
		}
		t := teams[at]
		saved = t
		switch op {
		case "rename", "delete":
			if !admin && (t.CreatedBy == "" || t.CreatedBy != actor) {
				line := "Only " + companyTeamMaker(t) + ", who made the " + t.Name + " Team, or an admin can " + op + " it."
				if t.CreatedBy == "" {
					line = "Only an admin can " + op + " the " + t.Name + " Team."
				}
				_, refusal = refuse(http.StatusForbidden, "creator_or_admin", line)
				return nil, false, nil
			}
			if op == "delete" {
				changed, event = true, "deleted"
				return slices.Delete(slices.Clone(teams), at, at+1), true, nil
			}
			for _, other := range teams {
				if other.ID != t.ID && strings.EqualFold(other.Name, name) {
					_, refusal = refuse(http.StatusConflict, "name_taken", "There is already a Team called "+other.Name+".")
					return nil, false, nil
				}
			}
			if t.Name == name {
				return nil, false, nil
			}
			t.Name, changed, event = name, true, "renamed"
		case "add_person":
			if slices.Contains(t.Members, person) {
				note = crewPersonShortName(person) + " is already in the " + t.Name + " Team."
				return nil, false, nil
			}
			t.Members, changed, event = append(slices.Clone(t.Members), person), true, "person_added"
		case "remove_person":
			if !slices.Contains(t.Members, person) {
				note = crewPersonShortName(person) + " isn't in the " + t.Name + " Team."
				return nil, false, nil
			}
			t.Members = slices.DeleteFunc(slices.Clone(t.Members), func(id string) bool { return id == person })
			changed, event = true, "person_removed"
		default:
			_, refusal = refuse(http.StatusBadRequest, "invalid_op", "Choose list, create, rename, delete, add_person or remove_person.")
			return nil, false, nil
		}
		saved = t
		next := slices.Clone(teams)
		next[at] = t
		return next, true, nil
	})
	if refusal != nil {
		return companyTeamsView{}, refusal
	}
	if err != nil {
		log.Printf("[COMPANY_TEAMS] event=refused op=%s team=%s project= actor=%s person= reason=save_failed err=%q", op, teamID, logUsernameForUserID(actor), err.Error())
		return companyTeamsView{}, &companyTeamsRefusal{status: http.StatusInternalServerError, code: "save_failed", message: "The Team could not be saved. Try again."}
	}
	if changed {
		log.Printf("[COMPANY_TEAMS] event=%s team=%s project= actor=%s person=%s people=%d", event, teamID, logUsernameForUserID(actor), logUsernameForUserID(target.ID), len(saved.Members))
		switch event {
		case "person_removed":
			api.stopCompanyTeamLeavers(saved.ID, []string{person}, nil)
		case "deleted":
			had, err := defaultProjectOwners().DropCompanyTeam(saved.ID)
			if err != nil {
				log.Printf("[COMPANY_TEAMS] event=refused op=delete team=%s project= actor=%s person= reason=projects_not_updated err=%q", saved.ID, logUsernameForUserID(actor), err.Error())
			}
			api.stopCompanyTeamLeavers(saved.ID, saved.Members, had)
		}
	}
	view := companyTeamsListView(claims)
	view.Changed, view.Note = &changed, note
	if event != "deleted" {
		if at := slices.IndexFunc(view.Teams, func(t companyTeamView) bool { return t.ID == saved.ID }); at >= 0 {
			one := view.Teams[at]
			view.Team = &one
		}
	}
	return view, nil
}

func newCompanyTeamID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return companyTeamIDPrefix + hex.EncodeToString(b), nil
}

// companyTeamsOffForPeople is the refusal when an admin names Teams for a person on a server without company Teams.
const companyTeamsOffForPeople = "Company Teams aren't switched on on this server yet, so a person can't be put in Teams. Leave Teams out and add them to projects one by one."

// splitCompanyTeamNames reads "Engineering, QA" (add-user's --teams, a migration CSV cell) as Team names.
func splitCompanyTeamNames(raw string) []string {
	out := []string{}
	for _, name := range strings.Split(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// cleanCompanyTeamNames checks the Team names an admin gave for a person: each once (in any case), each a valid name.
func cleanCompanyTeamNames(names []string) ([]string, error) {
	out := []string{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || len([]rune(name)) > companyTeamNameMax || strings.ContainsAny(name, ",\n\r\t") {
			return nil, fmt.Errorf("Team names are up to %d characters, without commas, such as Engineering or QA", companyTeamNameMax)
		}
		if !slices.ContainsFunc(out, func(seen string) bool { return strings.EqualFold(seen, name) }) {
			out = append(out, name)
		}
	}
	return out, nil
}

// setPersonCompanyTeams puts person in the named company Teams, making any Team that doesn't exist yet (owner, 14 Dec:
// Teams are set when a user is added). actor makes the new Teams; "" is an admin on the host (add-user, the migration),
// and only admins rename or delete those. replace also takes the person out of every other Team (the users tool's
// update); otherwise it only adds (add-user, the migration's --assign). It returns the IDs of the Teams they left.
func setPersonCompanyTeams(actor, person string, names []string, replace bool, source string) ([]string, error) {
	if !companyTeamsOn() {
		featureFlagRefused(companyTeamsFlag, "person_teams_"+source)
		return nil, errors.New(companyTeamsOffForPeople)
	}
	person = strings.TrimSpace(person)
	if person == "" {
		return nil, errors.New("a person is needed")
	}
	names, err := cleanCompanyTeamNames(names)
	if err != nil {
		return nil, err
	}
	type change struct {
		event, team string
		people      int
	}
	var changes []change
	left := []string{}
	err = changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		changes, left = nil, []string{}
		next := slices.Clone(teams)
		for _, name := range names {
			at := slices.IndexFunc(next, func(t companyTeam) bool { return strings.EqualFold(t.Name, name) })
			if at < 0 {
				id, err := newCompanyTeamID()
				if err != nil {
					return nil, false, err
				}
				next = append(next, companyTeam{ID: id, Name: name, Members: []string{}, CreatedBy: actor, CreatedAt: time.Now().UTC().Format(time.RFC3339)})
				at = len(next) - 1
				changes = append(changes, change{"created", id, 0})
			}
			if !slices.Contains(next[at].Members, person) {
				next[at].Members = append(slices.Clone(next[at].Members), person)
				changes = append(changes, change{"person_added", next[at].ID, len(next[at].Members)})
			}
		}
		if replace {
			for i, t := range next {
				named := slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(t.Name, name) })
				if !named && slices.Contains(t.Members, person) {
					next[i].Members = slices.DeleteFunc(slices.Clone(t.Members), func(id string) bool { return id == person })
					changes = append(changes, change{"person_removed", t.ID, len(next[i].Members)})
					left = append(left, t.ID)
				}
			}
		}
		return next, len(changes) > 0, nil
	})
	if err != nil {
		log.Printf("[COMPANY_TEAMS] event=refused op=person_teams team= project= actor=%s person=%s reason=save_failed source=%s err=%q", companyTeamsActorLabel(actor), logUsernameForUserID(person), source, err.Error())
		return nil, err
	}
	for _, c := range changes {
		who := logUsernameForUserID(person)
		if c.event == "created" {
			who = ""
		}
		log.Printf("[COMPANY_TEAMS] event=%s team=%s project= actor=%s person=%s people=%d source=%s", c.event, c.team, companyTeamsActorLabel(actor), who, c.people, source)
	}
	return left, nil
}

func companyTeamsActorLabel(actor string) string {
	if actor == "" {
		return "admin_on_host"
	}
	return logUsernameForUserID(actor)
}

// companyTeamNamesByPerson is each person's company Teams by name, for the users tool. Nil while the flag is off.
func companyTeamNamesByPerson() map[string][]string {
	if !companyTeamsOn() {
		return nil
	}
	teams, err := readCompanyTeams()
	if err != nil {
		return nil
	}
	out := map[string][]string{}
	for _, t := range teams {
		for _, id := range t.Members {
			out[id] = append(out[id], t.Name)
		}
	}
	for id := range out {
		sort.Strings(out[id])
	}
	return out
}

// stopCompanyTeamLeavers stops what people who lost a project through a company Team were running there, unless they
// are still in it another way. projects are the records that had the Team (a deleted Team); nil reads them now.
func (api *StreamingAPI) stopCompanyTeamLeavers(teamID string, people []string, projects []projectOwnerRecord) {
	if projects == nil {
		all, err := defaultProjectOwners().All()
		if err != nil {
			return
		}
		for _, rec := range all {
			if slices.Contains(rec.CompanyTeams, teamID) {
				projects = append(projects, rec)
			}
		}
	}
	for _, rec := range projects {
		root := crewProjectRootByID(rec.ProjectID)
		if root == "" {
			continue
		}
		for _, id := range people {
			if id != "" && id != rec.OwnerID && !crewIsCoOwner(root, id) {
				api.stopRemovedOwnerSessions(id, root)
			}
		}
	}
}

// --- Routes: GET/POST /api/company-teams, PUT/DELETE /api/company-teams/{team}, POST /api/company-teams/{team}/people,
// DELETE /api/company-teams/{team}/people/{person}.

func (api *StreamingAPI) handleCompanyTeams(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to AgentWorks.")
		return
	}
	vars := mux.Vars(r)
	var in struct {
		Name   string `json:"name"`
		Person string `json:"person"`
	}
	if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut) {
		_ = json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in)
	}
	team, person := vars["team"], firstNonEmptyTrimmed(vars["person"], in.Person)
	op := "list"
	switch {
	case team == "" && r.Method == http.MethodPost:
		op = "create"
	case team != "" && strings.HasSuffix(r.URL.Path, "/people") && r.Method == http.MethodPost:
		op = "add_person"
	case team != "" && vars["person"] != "" && r.Method == http.MethodDelete:
		op = "remove_person"
	case team != "" && r.Method == http.MethodPut:
		op = "rename"
	case team != "" && r.Method == http.MethodDelete:
		op = "delete"
	}
	view, refusal := api.companyTeamsDo(claims, op, team, in.Name, person)
	if refusal != nil {
		externalError(w, refusal.status, refusal.code, refusal.message)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, view)
}

// companyTeamsTool is the company Team actions of the team_sync chat tool and the crew_team_sync MCP tool.
func (api *StreamingAPI) companyTeamsTool(ctx context.Context, claims *UserClaims, action string, args map[string]any) (any, *companyTeamsRefusal) {
	if action == "company_team_catch_up" {
		return api.companyTeamCatchUp(ctx, claims, firstNonEmptyTrimmed(externalArg(args, "team"), externalArg(args, "team_id")), externalArg(args, "period"), externalInt(args, "offset", 0))
	}
	ops := map[string]string{"company_teams_list": "list", "company_team_create": "create", "company_team_rename": "rename", "company_team_delete": "delete",
		"company_team_add_person": "add_person", "company_team_remove_person": "remove_person"}
	view, refusal := api.companyTeamsDo(claims, ops[action], externalArg(args, "team_id"), externalArg(args, "name"), externalArg(args, "person"))
	if refusal != nil {
		return nil, refusal
	}
	return view, nil
}

// companyTeamsToolActions are the tool actions, offered only where the flag is on (a flag is fixed per installation,
// so the tool list stays the same from turn to turn).
func companyTeamsToolActions() []string {
	if !companyTeamsOn() {
		return nil
	}
	return []string{"company_teams_list", "company_team_create", "company_team_rename", "company_team_delete", "company_team_add_person", "company_team_remove_person", "company_team_catch_up"}
}

// companyTeamsMacChat: a chat on a Mac app whose own installation has company Teams on may add a company Team to its
// Mac project's People (#8127 Phase 4). The project's server decides; with its flag off it refuses plainly.
func companyTeamsMacChat() bool { return IsLocalMode() && featureflags.On(companyTeamsFlag) }

func companyTeamsToolHelp() string {
	if companyTeamsMacChat() {
		return " Company Teams: people with level team_add / team_remove and a company Team's team_id (from people's team_choices) adds or removes a whole Team in this project's People: everyone in it works here through its agents, or online."
	}
	if !companyTeamsOn() {
		return ""
	}
	return " Company Teams (groups of people, like Engineering, that work on many projects): company_teams_list; company_team_create (name); company_team_rename and company_team_delete (team_id; its maker or an admin); company_team_add_person and company_team_remove_person (team_id, person = user_id from directory); company_team_catch_up (team = the Team's name, period day or week, offset = next_offset) for \"catch me up on <Team>\": a short digest across that Team's projects the caller works in (who did what, what needs them, what waits on whom, what is stuck). people with level team_add / team_remove and a company Team's team_id adds or removes the whole Team in this project (online or on a Mac): everyone in it is a Member. There is no Start Team: adding the first person or Team shares a Mac project."
}

// --- A company Team in an online project's People (team_add / team_remove on the one People list).

// changeCompanyTeamInProject adds or removes a whole company Team in an online project. Who may: anyone who works in the
// project, the same rule as adding a Member (owner, 14 Dec, #7981). The caller checked that the actor is in it.
func (api *StreamingAPI) changeCompanyTeamInProject(w http.ResponseWriter, claims *UserClaims, project string, p crewServerPeopleRoles, root string, level apicontract.CrewPeopleMoveLevel, teamID string, confirm bool) {
	actor := claims.UserID
	adding := level == apicontract.CrewPeopleMoveTeamAdd
	refuse := func(status int, reason, line string) {
		log.Printf("[COMPANY_TEAMS] event=refused op=%s team=%s project=%s actor=%s person= reason=%s", level, teamID, project, logUsernameForUserID(actor), reason)
		log.Printf("[PROJECT_PEOPLE] event=person_change project=%s actor=%s level=%s outcome=refused reason=%s", project, logUsernameForUserID(actor), level, reason)
		externalError(w, status, reason, line)
	}
	if !companyTeamsOn() {
		featureFlagRefused(companyTeamsFlag, "project_people")
		refuse(http.StatusNotFound, "feature_off", companyTeamsOffLine)
		return
	}
	id, ok := projectIdentityOf(root)
	rec, found := crewOwnerRecord(project)
	if !ok || !found {
		refuse(http.StatusConflict, "mac_crew", crewOwnersServerOnly)
		return
	}
	teams, _ := readCompanyTeams()
	team, exists := findCompanyTeam(teams, teamID)
	if !exists {
		refuse(http.StatusNotFound, "team_not_found", "That Team doesn't exist any more. Pick one from Organization › Teams.")
		return
	}
	if _, selected := rec.TeamSelections[teamID]; selected {
		refuse(409, "edit_selection", "This project uses selected people. Use Edit access in People to change the selection.")
		return
	}
	linked := slices.Contains(rec.CompanyTeams, teamID)
	if linked == adding {
		changed := false
		note := "The " + team.Name + " Team is already in this project."
		if !adding {
			note = "The " + team.Name + " Team isn't in this project."
		}
		view, _ := crewServerPeopleView(project, actor)
		externalJSON(w, apicontract.CrewPeopleReply{Changed: &changed, Note: note, View: &view})
		return
	}
	if !confirm {
		people := companyTeamActivePeople(team)
		preview := crewTeamConfirm{Title: fmt.Sprintf("Add the %s Team to this project?", team.Name), Button: "Add Team",
			Happens: []string{fmt.Sprintf("Everyone in it (%d %s) works here as a Member, and so does anyone added to the Team later.", people, plural(people, "person", "people"))},
			Stays:   []string{"They can't change the setup: instructions, skills, settings, automations and keys.", "The Team itself and its other projects."}}
		if !adding {
			preview = crewTeamConfirm{Title: fmt.Sprintf("Remove the %s Team from this project?", team.Name), Button: "Remove Team",
				Happens: []string{"Its people are no longer Members here, unless they were added on their own.", "Anything they are running in this project stops."},
				Stays:   []string{"The Team itself and its other projects.", "Co-owners stay co-owners."}}
		}
		externalJSON(w, apicontract.CrewPeopleReply{ConfirmNeeded: true, Preview: &preview,
			Next: "Nothing changed yet. Show the person this box in plain words (what happens, what stays) and ask. Change it only when they agree: call again with the same arguments and confirm=true."})
		return
	}
	if _, err := defaultProjectOwners().SetCompanyTeam(id.Product, id.Folder, teamID, adding); err != nil {
		log.Printf("[COMPANY_TEAMS] event=refused op=%s team=%s project=%s actor=%s person= reason=save_failed err=%q", level, teamID, project, logUsernameForUserID(actor), err.Error())
		externalError(w, http.StatusInternalServerError, "failed", "The change could not be saved. Try again.")
		return
	}
	event := "project_team_added"
	if !adding {
		event = "project_team_removed"
		for _, m := range team.Members {
			if m != rec.OwnerID && !crewIsCoOwner(root, m) {
				api.stopRemovedOwnerSessions(m, root)
			}
		}
	}
	log.Printf("[COMPANY_TEAMS] event=%s team=%s project=%s actor=%s person= people=%d", event, teamID, project, logUsernameForUserID(actor), len(team.Members))
	log.Printf("[PROJECT_PEOPLE] event=person_change project=%s actor=%s actor_role=%s person= team=%s level=%s from=none outcome=changed", project, logUsernameForUserID(actor), p.role(actor), teamID, level)
	changed := true
	reply := apicontract.CrewPeopleReply{Changed: &changed}
	if view, ok := crewServerPeopleView(project, actor); ok {
		reply.View = &view
	} else {
		reply.Note = "You were here through the " + team.Name + " Team, so you are no longer in this project."
	}
	externalJSON(w, reply)
}

func companyTeamsToolActionsAny() []any {
	out := []any{}
	for _, action := range companyTeamsToolActions() {
		out = append(out, action)
	}
	return out
}

// withCompanyTeamsChatProps lets the team_sync chat tool's people action add or remove a whole company Team where the
// flag is on (team_id, level team_add / team_remove); off, the tool's schema is unchanged.
func withCompanyTeamsChatProps(props map[string]any) map[string]any {
	if !companyTeamsOn() && !companyTeamsMacChat() {
		return props
	}
	props["team_id"] = externalString("people with level team_add / team_remove, and the company_team actions: the company Team's team_id (from company_teams_list, or people's team_choices).")
	if companyTeamsOn() {
		withCompanyTeamCatchUpProps(props)
	}
	if level, ok := props["level"].(map[string]any); ok {
		if enum, ok := level["enum"].([]string); ok {
			level["enum"] = append(slices.Clone(enum), "team_add", "team_remove")
		}
	}
	return withTeamSelectionProps(props)
}
