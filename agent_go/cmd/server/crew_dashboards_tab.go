package server

import (
	"log"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// The Access page's Dashboards tab, next to Share (owner, 6 Nov mockup; its own tab again 9 Nov): everything the Crew
// publishes (dashboards, artifacts and motion), each with its kind, when it was updated, and who can open it (sharing is the dashboard's one Share window). The
// server writes every line; the card renders them. It reads the same rows and the same Team and Share records as the Team
// card's Dashboards list (crew_team_dashboards.go), so it adds no access rule: the Crew's owner or a Team member opens
// it, and only the owner changes who can open an item or its public link.

type crewDashboardsTabItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
	// Workspace is set for a dashboard of an online project in this Team (it lives in that project, not this one).
	Workspace string `json:"workspace,omitempty"`
	// Space is that online project's "team" or "mine" (#7878), for its left-menu mark.
	Space string `json:"space,omitempty"`
	Kind  string `json:"kind"` // dashboard, artifact or motion
	// Line is "Dashboard · updated 5 min ago", written here.
	Line string `json:"line"`
	// Who says who can open it: the Team always, and the people the owner shared the Crew with.
	Who string `json:"who"`
	// When is "2 h ago" and Group is Today, This week or Older (owner, 25 Nov mockup); items come newest first.
	When  string `json:"when,omitempty"`
	Group string `json:"group"`
	// CanDelete: this person may delete it (the owner); the page then offers Delete with Undo.
	CanDelete bool `json:"can_delete,omitempty"`
	// Team sharing (owner, 25 Nov): CanShareTeam offers Share with Team on an Artifact of a project whose Team is on;
	// TeamShared says its copy is in the Team's folder. FromTeam marks a copy someone shared, opened from that folder.
	CanShareTeam bool `json:"can_share_team,omitempty"`
	TeamShared   bool `json:"team_shared,omitempty"`
	FromTeam     bool `json:"from_team,omitempty"`
	// Description and IconURL are the page's own, set by whoever saved it (#8954).
	Description string `json:"description,omitempty"`
	IconURL     string `json:"icon_url,omitempty"`
	updated     time.Time
}

type crewDashboardsTabFilter = apicontract.CrewDashboardsTabFilter

// The kinds the Artifacts page lists, each with its hint. Live and motion dashboards are not on this page (owner,
// 29 Nov and 9 Dec): they sit under the project in the left menu, which reads them with kind=dashboard and kind=motion,
// and open full width. The page ("all") lists artifacts only.
var crewDashboardsTabKinds = []struct{ key, label, hint, ask string }{
	{"artifact", "Artifacts", "A finished page made in a chat to show one idea: a proposal, plan or comparison. No live data.",
		"Make an artifact: one page that sums up this project's latest results."},
}

type crewDashboardsTabEmpty = apicontract.CrewDashboardsTabEmpty
type crewDashboardsTabKind = apicontract.CrewDashboardsTabKind

type crewDashboardsTab struct {
	// Workspace is the Crew's folder, which the card opens a row's file in.
	Workspace string `json:"workspace"`
	Intro     string `json:"intro"`
	// CanChange: this person is the Crew's main owner (who can open it and the public link are theirs).
	CanChange bool `json:"can_change"`
	// OnMac: the Crew lives on its owner's Mac, so its public link and sharing outside the Team need it online first.
	OnMac bool `json:"on_mac,omitempty"`
	// PutOnline: the owner may put it online from the card (Mac Crews only).
	PutOnline bool                      `json:"put_online,omitempty"`
	Note      string                    `json:"note,omitempty"`
	Filter    string                    `json:"filter"`
	Filters   []crewDashboardsTabFilter `json:"filters"`
	Items     []crewDashboardsTabItem   `json:"items"`
	Empty     *crewDashboardsTabEmpty   `json:"empty,omitempty"`
}

const (
	crewDashboardsMacOwnerNote    = "Buttons on these work on your Mac. To share with other people, or make a public link, put this project online."
	crewDashboardsMacTeammateNote = "Buttons on these work on the owner's Mac for now."
	crewDashboardsTeammateNote    = "Only the owner changes who can open these."
)

func crewDashboardKind(row crewTeamDashboard) (key, label string) {
	switch {
	case row.Motion:
		return "motion", "App with playback"
	case row.Artifact:
		return "artifact", "Artifact"
	}
	return "dashboard", "App"
}

// crewDashboardsTabWho is the "Who can open it" line: the people who work with the owner (the Team), and the people or
// everyone the owner also shared the Crew with. Only the owner reads the Share record, as for the Share tree.
func (api *StreamingAPI) crewDashboardsTabWho(r *http.Request, root string, owner bool) string {
	team := "people who work with you"
	if !owner {
		return team
	}
	var share struct {
		Mode   string
		People []struct{ Username, Email string }
	}
	if err := crewPanelRead(r, api.handleDashboards, http.MethodPost, "/api/dashboards", nil, nil, map[string]string{"workspace": root, "action": "share_status"}, &share); err != nil {
		return team
	}
	switch share.Mode {
	case runShareEveryone:
		return team + " and everyone on this server"
	case runSharePeople:
		names := []string{}
		for _, person := range share.People {
			if name := firstNonEmptyTrimmed(person.Username, person.Email); name != "" {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			return team + ", " + strings.Join(names, ", ")
		}
	}
	return team
}

// crewTeamForDashboards admits what crewTeamForTab admits for a read (the owner, co-owners and Team members) and also
// a server project's Users (owner, 4 Dec): they work in the project, so its dashboards are listed for them
// too, in their left menu and on its Artifacts page. Only the owner still changes who can open an item.
func crewTeamForDashboards(w http.ResponseWriter, r *http.Request) (crewTeam, *UserClaims, bool) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !IsLocalMode() && crewTeamClaims(claims, project, false) && crewLivesOnServer(project) {
		root, owner := crewProjectRootByID(project), ownerOfCrewProjectID(project)
		if root != "" && owner != "" && crewTeamAccountActive(owner) && (crewIsProjectUser(root, claims.UserID) || func() bool {
			if !crewCollaboratorRestricted(project, claims.UserID) {
				return false
			}
			_, paired := crewCollaboratorPairedAgents(project, claims.UserID)
			return len(paired) > 0
		}()) {
			t, err := readCrewTeam(project)
			if err != nil {
				if !os.IsNotExist(err) {
					log.Printf("[CREW_DASHBOARDS] project=%s event=tab_refused user=%s reason=%q", project, claims.UserID, err)
					externalError(w, 409, "dashboards_unavailable", "This project's dashboards can't be read right now.")
					return crewTeam{}, nil, false
				}
				t = crewTeam{ProjectID: project, People: []crewTeamPerson{}}
			}
			t.ProjectID, t.OwnerID = project, owner
			logOnChange("dashboards_tab_user|"+project+"|"+claims.UserID, "[CREW_DASHBOARDS] project=%s event=tab_admitted user=%s as=project_user", project, claims.UserID)
			return t, claims, true
		}
	}
	return crewTeamForTab(w, r, false)
}

// crewDashboardsTabFor builds the tab for the owner, a co-owner, a Team member or a server project's User; the filter
// is "", all, dashboard, artifact, motion or sidebar (dashboard + motion together for the left menu).
func (api *StreamingAPI) crewDashboardsTabFor(w http.ResponseWriter, r *http.Request, filter string) (crewDashboardsTab, bool) {
	started := time.Now()
	t, claims, ok := crewTeamForDashboards(w, r)
	if !ok {
		return crewDashboardsTab{}, false
	}
	root := crewProjectRootByID(t.ProjectID)
	owner := t.OwnerID == claims.UserID
	onMac := dashboardPublicMacCrewBlocked(t.ProjectID)
	switch filter {
	case "dashboard", "artifact", "motion", "sidebar":
	default:
		filter = "all"
	}
	shown := func(key string) bool {
		if filter == "sidebar" {
			return key == "dashboard" || key == "motion"
		}
		return filter == key || filter == "all" && key == "artifact"
	}
	// Run independent dashboard list, share-status, and Team artifacts reads
	// concurrently. Only the Artifacts page (all/artifact) uses share-status
	// and Team shared artifacts; dashboard, motion, and sidebar skip them (#7072).
	var collabAllowed map[string]bool
	if crewCollaboratorRestricted(t.ProjectID, claims.UserID) {
		if allowedIDs, paired := crewCollaboratorAllowedDashboardIDs(r.Context(), t.ProjectID, root, claims.UserID); paired {
			collabAllowed = allowedIDs
		}
	}
	var (
		rows        []crewTeamDashboard
		rowsStatus  int
		rowsErrCode string
		rowsErrMsg  string
		who         = "people who work with you"
		shared      []crewTeamArtifact
		hasTeamDir  bool
		// artifactProject is whose own pages these are, to tell their Team copies from a teammate's of the same name.
		artifactProject string
		readShared      = (filter == "all" || filter == "artifact") && collabAllowed == nil
	)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		rows, rowsStatus, rowsErrCode, rowsErrMsg = api.fetchCrewTeamDashboardRows(r, t, root, filter == "sidebar")
	}()
	if readShared {
		wg.Add(2)
		go func() {
			defer wg.Done()
			who = api.crewDashboardsTabWho(r, root, owner && !onMac)
		}()
		go func() {
			defer wg.Done()
			if roots, found, err := crewStorageRoots(root); err == nil && found {
				place, teamErr := crewTeamArtifactsPlaceFor(roots.ID, roots.Files)
				hasTeamDir, artifactProject = teamErr == nil && !place.ReadOnly, roots.ID
				shared = crewTeamArtifacts(dashboardTeamRoots{ID: roots.ID, Files: roots.Files})
			}
		}()
	}
	wg.Wait()
	if rowsStatus != 0 {
		externalError(w, rowsStatus, rowsErrCode, rowsErrMsg)
		return crewDashboardsTab{}, false
	}
	if rowsErrCode == "canceled" {
		return crewDashboardsTab{}, false
	}
	tab := crewDashboardsTab{Workspace: root, Intro: "Artifacts made in this project.", CanChange: owner && !crewOwnerOnlineOfMacCrew(r, t.ProjectID, GetUserIDFromContext(r.Context())), OnMac: onMac, PutOnline: owner && onMac, Filter: filter, Items: []crewDashboardsTabItem{}}
	counts := map[string]int{}
	for _, row := range rows {
		if collabAllowed != nil && !collabAllowed[row.ID] {
			continue
		}
		key, label := crewDashboardKind(row)
		counts[key]++
		if !shown(key) {
			continue
		}
		var updated time.Time
		if row.UpdatedAt > 0 {
			updated = time.Unix(row.UpdatedAt, 0)
		}
		line, when := label, ""
		if !updated.IsZero() {
			when = roughAgo(time.Since(updated))
			line += " · updated " + when
		}
		item := crewDashboardsTabItem{ID: row.ID, Title: row.Title, Description: row.Description, IconURL: dashboards.IconURL(row.Icon), Path: row.Path, Kind: key, Line: line, Who: who, When: when, Group: crewDashboardsGroup(updated, time.Now()), CanDelete: tab.CanChange, updated: updated}
		tab.Items = append(tab.Items, item)
	}
	sort.SliceStable(tab.Items, func(i, j int) bool { return tab.Items[i].updated.After(tab.Items[j].updated) })
	if (filter == "dashboard" || filter == "motion" || filter == "sidebar") && collabAllowed == nil {
		tab.Items = append(tab.Items, api.crewTeamProjectDashboards(r, t, filter)...)
	}
	// Pages in the Team's shared artifacts/ folder: this project's own copies mark their row; the rest are listed
	// under From the Team, newest first, after this project's own pages.
	if readShared {
		sort.SliceStable(shared, func(i, j int) bool { return shared[i].Updated.After(shared[j].Updated) })
		for i := range tab.Items {
			tab.Items[i].CanShareTeam = hasTeamDir && tab.CanChange && tab.Items[i].Kind == "artifact"
		}
		for _, a := range shared {
			if at := slices.IndexFunc(tab.Items, func(item crewDashboardsTabItem) bool { return !item.FromTeam && a.ownedBy(artifactProject, item.ID) }); at >= 0 {
				tab.Items[at].TeamShared = true
				continue
			}
			if at := slices.IndexFunc(rows, func(row crewTeamDashboard) bool { return a.ownedBy(artifactProject, row.ID) }); at >= 0 {
				continue // this project's own page, filtered out of view
			}
			counts["artifact"]++
			if !shown("artifact") {
				continue
			}
			line, when := "Artifact · shared with the Team", ""
			if !a.Updated.IsZero() {
				when = roughAgo(time.Since(a.Updated))
			}
			if a.By != "" {
				line = "Artifact · shared by " + a.By
			}
			tab.Items = append(tab.Items, crewDashboardsTabItem{ID: a.ID, Title: a.Title, Path: a.Path, Kind: "artifact", Line: line, Who: "Everyone in the Team", When: when, Group: "From the Team", FromTeam: true, CanShareTeam: tab.CanChange, TeamShared: true, updated: a.Updated})
		}
	}
	// Filters only when they help (owner, 25 Nov mockup): one per kind that has items, and none when there is one kind.
	tab.Filters = []crewDashboardsTabFilter{}
	for _, kind := range crewDashboardsTabKinds {
		if counts[kind.key] > 0 {
			tab.Filters = append(tab.Filters, crewDashboardsTabFilter{Key: kind.key, Label: kind.label, Count: counts[kind.key], Hint: kind.hint})
		}
	}
	if len(tab.Filters) > 1 {
		tab.Filters = append([]crewDashboardsTabFilter{{Key: "all", Label: "All", Count: counts["artifact"]}}, tab.Filters...)
	} else {
		tab.Filters = []crewDashboardsTabFilter{}
	}
	switch {
	case !owner && onMac:
		tab.Note = crewDashboardsMacTeammateNote + " " + crewDashboardsTeammateNote
	case !owner:
		tab.Note = crewDashboardsTeammateNote
	case onMac:
		tab.Note = crewDashboardsMacOwnerNote
	}
	if len(tab.Items) == 0 {
		// Nothing to open: no lines about items that are not there, and one line for a teammate.
		tab.Intro, tab.Note, tab.PutOnline = "", "", false
		tab.Empty = &crewDashboardsTabEmpty{Line: crewPersonShortName(t.OwnerID) + " hasn't made any pages in this project yet."}
		if owner {
			// The Dashboards tab (owner, 9 Nov mock): one line and "Ask the Crew", which opens Main with this draft.
			tab.Empty = &crewDashboardsTabEmpty{Title: "Nothing here yet", Line: "Ask the project to make a report, proposal or demo.",
				Ask: "Make an artifact for this project from its results."}
		}
	}
	elapsed := time.Since(started)
	logOnChange("dashboards_tab_read|"+t.ProjectID+"|"+claims.UserID+"|"+filter, "[CREW_DASHBOARDS] project=%s event=tab_read viewer=%s kind=%s read_shared=%t rows=%d items=%d", t.ProjectID, claims.UserID, filter, readShared, len(rows), len(tab.Items))
	if elapsed >= crewPanelSlowLog {
		log.Printf("[CREW_DASHBOARDS] project=%s event=tab_slow viewer=%s kind=%s read_shared=%t rows=%d items=%d ms=%d", t.ProjectID, claims.UserID, filter, readShared, len(rows), len(tab.Items), elapsed.Milliseconds())
	}
	return tab, true
}

// crewDashboardsGroup is the heading an item sits under: Today, This week (the last seven days) or Older.
func crewDashboardsGroup(updated, now time.Time) string {
	switch {
	case updated.IsZero():
		return "Older"
	case updated.Year() == now.Year() && updated.YearDay() == now.YearDay():
		return "Today"
	case now.Sub(updated) < 7*24*time.Hour:
		return "This week"
	}
	return "Older"
}

// handleCrewTeamDashboardsTab is GET /crew-teams/{project}/dashboards-tab?kind=all|dashboard|artifact|motion|sidebar.
func (api *StreamingAPI) handleCrewTeamDashboardsTab(w http.ResponseWriter, r *http.Request) {
	tab, ok := api.crewDashboardsTabFor(w, r, r.URL.Query().Get("kind"))
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, tab)
}

// crewTeamProjectDashboards lists, for the left menu, the dashboards of the online projects in this Team
// (owner, 4 Dec: a project in a Team shows its dashboards to the Team's people, who are its Users). Each is read as the
// caller through the dashboard service, so a project the caller cannot read lists nothing; refusals are logged.
func (api *StreamingAPI) crewTeamProjectDashboards(r *http.Request, t crewTeam, filter string) []crewDashboardsTabItem {
	items := []crewDashboardsTabItem{}
	user := GetUserIDFromContext(r.Context())
	skipped := 0
	defer func() {
		logOnChange("team_projects_listed|"+t.ProjectID+"|"+user+"|"+filter, "[CREW_DASHBOARDS] project=%s event=team_projects_listed user=%s filter=%s projects=%d skipped=%d listed=%d", t.ProjectID, user, filter, len(t.Projects), skipped, len(items))
	}()
	for _, p := range t.Projects {
		if p.ProjectID == "" || p.ProjectID == t.ProjectID {
			continue
		}
		root := crewProjectRootByID(p.ProjectID)
		reason := ""
		if !crewLivesOnServer(p.ProjectID) {
			reason = "not_on_server"
		} else if root == "" {
			reason = "no_folder"
		}
		if reason != "" {
			skipped++
			logOnChange("team_project_dashboards|"+t.ProjectID+"|"+p.ProjectID+"|"+user, "[CREW_DASHBOARDS] project=%s event=team_project_skipped member=%s reason=%q", t.ProjectID, p.ProjectID, reason)
			continue
		}
		rows, status, code, _ := api.fetchCrewTeamDashboardRows(r, crewTeam{ProjectID: p.ProjectID}, root, true)
		if status != 0 || code != "" {
			skipped++
			logOnChange("team_project_dashboards|"+t.ProjectID+"|"+p.ProjectID+"|"+user, "[CREW_DASHBOARDS] project=%s event=team_project_skipped member=%s status=%d reason=%q", t.ProjectID, p.ProjectID, status, code)
			continue
		}
		name := crewTeamProjectName(p.ProjectID)
		for _, row := range rows {
			key, label := crewDashboardKind(row)
			if filter == "sidebar" {
				if key != "dashboard" && key != "motion" {
					continue
				}
			} else if key != filter {
				continue
			}
			var updated time.Time
			if row.UpdatedAt > 0 {
				updated = time.Unix(row.UpdatedAt, 0)
			}
			items = append(items, crewDashboardsTabItem{ID: row.ID, Title: row.Title, Path: row.Path, Workspace: root, Space: t.onlineSpaceOf(p.ProjectID), Kind: key, Line: label + " · from " + name, Who: "Everyone in the Team", Group: crewDashboardsGroup(updated, time.Now()), updated: updated})
		}
	}
	return items
}
