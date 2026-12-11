package server

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
)

// Sharing an Artifact with the Team (owner, 25 Nov): an Artifact is one static page, so its Team copy is a plain
// self-contained HTML file in the Team's shared folder, under artifacts/. The Team's folder sync carries it to every
// teammate, whose Artifacts page lists it under From the Team. No links, data or permissions of its own: being in the
// Team is the access, as for every file in that folder.
const dashboardTeamAction = "team_share"

// dashboardTeamMaxBytes keeps one shared page within what a shared folder holds per file.
const dashboardTeamMaxBytes = crewSharedFileMaxBytes

var (
	dashboardTeamName  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,79}\.html$`)
	dashboardTeamMeta  = regexp.MustCompile(`(?i)<meta\s+name="agentworks-(artifact|shared-by|code|project)"\s+content="([^"]*)"`)
	dashboardTeamTitle = regexp.MustCompile(`(?is)<title>(.*?)</title>`)
)

var errDashboardTeamNotArtifact = dashboardFailure(409, "Only Artifacts can be shared with the Team: a dashboard shows live project data that a copy can't carry. Share the project, or make the page an Artifact.")

func errDashboardTeamTooLarge(size int) error {
	return dashboardFailure(413, fmt.Sprintf("With its images this page is %d MiB; a Team copy may be at most %d MiB. Use smaller images and share again.", size>>20, dashboardTeamMaxBytes>>20))
}

func (api *StreamingAPI) handleDashboardTeamShare(w http.ResponseWriter, r *http.Request, claims *UserClaims, target dashboardTarget, mode, id string) {
	if target.Kind != "crew" {
		externalError(w, 409, "crew_only", "Sharing with the Team is for projects.")
		return
	}
	if !target.Edit || !dashboardAuthoringAllowed(claims, &target) {
		externalError(w, 403, "forbidden", "Only people who build this project can share its pages with the Team.")
		return
	}
	if id == "" || (mode != "on" && mode != "off") {
		externalError(w, 400, "invalid_arguments", "Choose the page by its dashboard_id and mode on or off.")
		return
	}
	roots, found, err := crewStorageRoots(target.Root)
	if err != nil || !found {
		externalError(w, 409, "project_unavailable", "This project's files can't be reached right now.")
		return
	}
	refused := func(err error) {
		log.Printf("[DASHBOARD_TEAM] event=refused mode=%s actor=%s project=%s dashboard=%s reason=%q", mode, sanitizeUserIDForPath(claims.UserID), target.ID, id, err)
		dashboardError(w, err)
	}
	if mode == "off" {
		place, err := crewTeamArtifactsPlaceFor(roots.ID, roots.Files)
		if err == nil && place.ReadOnly {
			err = dashboardFailure(409, "This project is on its owner's computer. Stop sharing the page from there.")
		}
		if err != nil {
			refused(err)
			return
		}
		// This project's own page, else the copy someone else shared that the owner takes out of the Team.
		copied, own := place.own(roots.ID, id)
		for _, a := range place.list() {
			if !own && a.ID == id {
				copied = a
			}
		}
		if copied.Path != "" {
			err = place.remove(copied.Path)
		}
		if err == nil && (own || copied.Path == "") {
			err = setDashboardTeamChoice(roots.ID, id, dashboardTeamStopped)
		}
		if err != nil {
			refused(err)
			return
		}
		log.Printf("[DASHBOARD_TEAM] event=stopped actor=%s project=%s dashboard=%s had_copy=%t", sanitizeUserIDForPath(claims.UserID), target.ID, id, copied.Path != "")
		externalJSON(w, map[string]any{"dashboard_id": id, "team_shared": false})
		return
	}
	place, by, err := dashboardTeamDestination(r.Context(), claims, roots.ID, roots.Files)
	if err != nil {
		refused(err)
		return
	}
	rel, size, err := writeDashboardTeamCopy(r.Context(), target, roots.ID, id, by, place)
	if err == nil {
		err = setDashboardTeamChoice(roots.ID, id, "")
	}
	if err != nil {
		refused(err)
		return
	}
	log.Printf("[DASHBOARD_TEAM] event=shared actor=%s project=%s dashboard=%s bytes=%d", sanitizeUserIDForPath(claims.UserID), target.ID, id, size)
	externalJSON(w, map[string]any{"dashboard_id": id, "team_shared": true, "path": rel, "note": "A copy is in the Team's shared folder; teammates see it under From the Team, and its link opens for them, once it syncs. Later saves refresh the copy by themselves."})
}

// dashboardTeamMark is what a Team copy says about itself.
type dashboardTeamMark struct{ ID, Title, By, Code, Project string }

// dashboardTeamStamp names the page, its title, its link's code and who shared it inside the copy, so the copy
// explains itself and /d/<code> finds it.
func dashboardTeamStamp(page string, mark dashboardTeamMark) string {
	stamp := ""
	for _, field := range [][2]string{{"artifact", mark.ID}, {"shared-by", mark.By}, {"code", mark.Code}, {"project", mark.Project}} {
		if field[1] != "" {
			stamp += `<meta name="agentworks-` + field[0] + `" content="` + html.EscapeString(field[1]) + `">`
		}
	}
	title := mark.Title
	if !dashboardTeamTitle.MatchString(page) && title != "" {
		stamp += "<title>" + html.EscapeString(title) + "</title>"
	}
	if at := strings.Index(strings.ToLower(page), "<head>"); at >= 0 {
		return page[:at+6] + stamp + page[at+6:]
	}
	return stamp + page
}

// crewTeamArtifact is one page in the Team's shared artifacts/ folder: ID is its file's name, Artifact and Project
// the page it is a copy of.
type crewTeamArtifact struct {
	ID, Title, By, Path, Artifact, Code, Project string
	Updated                                      time.Time
}

// readStamp reads the copy's own mark; the first of each wins, which is the one the share wrote at the top.
func (a *crewTeamArtifact) readStamp(head []byte) {
	fields := map[string]*string{"artifact": &a.Artifact, "shared-by": &a.By, "code": &a.Code, "project": &a.Project}
	for _, m := range dashboardTeamMeta.FindAllSubmatch(head, -1) {
		if field := fields[strings.ToLower(string(m[1]))]; field != nil && *field == "" {
			*field = html.UnescapeString(string(m[2]))
		}
	}
	if m := dashboardTeamTitle.FindSubmatch(head); m != nil {
		a.Title = strings.TrimSpace(html.UnescapeString(string(bytes.TrimSpace(m[1]))))
	}
}

type dashboardTeamRoots struct{ ID, Files string }

func crewTeamArtifacts(roots dashboardTeamRoots) []crewTeamArtifact {
	place, err := crewTeamArtifactsPlaceFor(roots.ID, roots.Files)
	if err != nil {
		return nil
	}
	return place.list()
}

// crewTeamArtifactPage reads one Team copy for the Artifacts page to show.
func crewTeamArtifactPage(roots dashboardTeamRoots, name string) ([]byte, error) {
	if !dashboardTeamName.MatchString(name) {
		return nil, dashboardFailure(400, "That is not a Team page.")
	}
	place, err := crewTeamArtifactsPlaceFor(roots.ID, roots.Files)
	if err != nil {
		return nil, err
	}
	for _, dir := range place.Dirs {
		page, err := place.read(path.Join(dir, name))
		if err == nil || !errors.Is(err, os.ErrNotExist) {
			return page, err
		}
	}
	return nil, dashboardFailure(404, "This page is no longer shared with the Team.")
}
