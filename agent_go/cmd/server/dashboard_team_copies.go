package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// Team copies that keep themselves (owner, 11 Dec, #7062): an Artifact made in a Mac chat the whole Team can read is
// copied to the Team on save; once a Team copy exists every later save refreshes it and deleting the page removes it.
// A chat that is Only me, Private, Summaries only, for chosen people or only pairing never copies by itself: its maker
// presses Share with the Team. Stop sharing is remembered, so a later save does not bring the copy back.

// crewTeamArtifactsPlace is where one project's Team copies are: the folder on this computer that holds the Team's
// files, and the artifacts folders inside it (new copies go in the first).
type crewTeamArtifactsPlace struct {
	Files    string
	Dirs     []string
	ReadOnly bool // the server's own store of a Mac project's Team: only the folder sync writes it
}

const dashboardTeamNoFolder = "This project has no Team with a shared folder. Turn on its Team first (Team › Share), then share the page."

// crewTeamArtifactsPlaceFor finds it: the Mac's synced copy of the Team folder, else the project's own Team here.
func crewTeamArtifactsPlaceFor(project, files string) (crewTeamArtifactsPlace, error) {
	if b, ok := crewTeamCopyHere(project); ok {
		if dirs := b.artifactDirs(); len(dirs) > 0 {
			return crewTeamArtifactsPlace{Files: b.Root, Dirs: dirs}, nil
		}
	}
	t, err := readCrewTeam(project)
	if err != nil || !t.On || len(t.Folder.Folders) == 0 {
		return crewTeamArtifactsPlace{}, dashboardFailure(409, dashboardTeamNoFolder)
	}
	place := crewTeamArtifactsPlace{Files: files, Dirs: crewTeamArtifactDirs(t.Folder.Folders)}
	if crewRelayTwin(project) {
		place.ReadOnly = true
		if place.Files, err = crewTeamFilesRoot(project); err != nil {
			return crewTeamArtifactsPlace{}, err
		}
	}
	return place, nil
}

// crewTeamArtifactDirs are the artifacts folders of these shared folders, team/ first.
func crewTeamArtifactDirs(folders []string) []string {
	out := []string{}
	for _, folder := range folders {
		if crewTeamUnder(folder, "skills") {
			continue
		}
		if folder == "team" {
			out = slices.Insert(out, 0, "team/artifacts")
			continue
		}
		out = append(out, path.Join(folder, "artifacts"))
	}
	return out
}

// crewTeamCopiesHere are this Mac's synced copies of its Teams' folders.
func crewTeamCopiesHere() []crewTeamLocal {
	root, err := crewroot.StateRoot()
	if err != nil || !IsLocalMode() {
		return nil
	}
	records, _ := filepath.Glob(filepath.Join(root, "team-working", crewTransferDigest(GetDefaultUserID()), "*", "binding.json"))
	out := []crewTeamLocal{}
	for _, record := range records {
		if b, err := readCrewTeamLocal(filepath.Dir(record)); err == nil && b.Root != "" && b.Downloaded {
			out = append(out, b)
		}
	}
	return out
}

// crewTeamCopyHere is the synced Team folder of one Mac project: the copy of the Team its online pair names.
func crewTeamCopyHere(project string) (crewTeamLocal, bool) {
	if !IsLocalMode() || project == "" {
		return crewTeamLocal{}, false
	}
	pair, err := crewroot.ReadSync(project)
	if err != nil || pair == nil || pair.Side != "local" || pair.PeerProjectID == "" {
		return crewTeamLocal{}, false
	}
	best, found := crewTeamLocal{}, false
	for _, b := range crewTeamCopiesHere() {
		// A changed shared folder leaves its earlier copy's record behind; the one that synced last is current.
		if b.Project == pair.PeerProjectID && b.Connection == pair.ConnectionID && (!found || b.LastSynced > best.LastSynced) {
			best, found = b, true
		}
	}
	return best, found
}

// artifactDirs are the artifacts folders in this copy, by where the shared folders are on this computer.
func (b crewTeamLocal) artifactDirs() []string {
	remotes := []string{"team"}
	add := func(remote string) {
		if remote != "" && remote != "." && !slices.Contains(remotes, remote) {
			remotes = append(remotes, remote)
		}
	}
	for _, mounts := range []map[string]crewTeamMount{b.Mounts, b.OwnedPaths} {
		for _, m := range mounts {
			add(m.Remote)
		}
	}
	for rel := range b.Files {
		if dir := path.Dir(rel); path.Base(dir) == "artifacts" && dashboardTeamName.MatchString(path.Base(rel)) {
			add(path.Dir(dir))
		}
	}
	slices.Sort(remotes[1:])
	local := []string{}
	for _, remote := range remotes {
		rel := b.diskRel(remote)
		if rel == "" || crewTeamUnder(remote, "skills") {
			continue
		}
		if info, err := os.Stat(filepath.Join(b.Root, filepath.FromSlash(rel))); err == nil && info.IsDir() {
			local = append(local, path.Join(rel, "artifacts"))
		}
	}
	return local
}

// crewTeamOnItsServer is a Mac project's Team as its server has it now, and the person this Mac is signed in as there.
func crewTeamOnItsServer(ctx context.Context, project string) (crewTeam, UserInfo, error) {
	pair, err := crewroot.ReadSync(project)
	if err != nil || pair == nil || pair.Side != "local" {
		return crewTeam{}, UserInfo{}, dashboardFailure(409, dashboardTeamNoFolder)
	}
	c, err := desktopConnectionFor(GetDefaultUserID(), pair.ConnectionID)
	if err != nil {
		return crewTeam{}, UserInfo{}, dashboardFailure(409, "Sign in to this project's Team server first, then share the page.")
	}
	var team crewTeam
	if err = crewTeamRemoteJSON(withCrewTeamCaller(ctx, "artifact_share"), GetDefaultUserID(), c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(pair.PeerProjectID), nil, &team); err != nil {
		return crewTeam{}, c.User, dashboardFailure(409, "This project's Team can't be reached right now. Try again in a moment.")
	}
	return team, c.User, nil
}

// forTeam is the place new copies go in this Mac's copy, as the server shares it now.
func (b crewTeamLocal) forTeam(team crewTeam) (crewTeamArtifactsPlace, error) {
	if team.On && team.FolderAccess && team.Folder.ID == b.FolderID {
		for _, remote := range crewTeamArtifactDirs(team.Folder.Folders) {
			if dir := b.diskRel(remote); dir != "" {
				return crewTeamArtifactsPlace{Files: b.Root, Dirs: []string{dir}}, nil
			}
		}
	}
	return crewTeamArtifactsPlace{}, dashboardFailure(409, dashboardTeamNoFolder)
}

// dashboardTeamDestination is where a newly shared page goes, and the name of who shares it.
func dashboardTeamDestination(ctx context.Context, claims *UserClaims, project, files string) (crewTeamArtifactsPlace, string, error) {
	by := firstNonEmptyTrimmed(claims.Username, claims.Email, claims.UserID)
	if b, ok := crewTeamCopyHere(project); ok {
		team, person, err := crewTeamOnItsServer(ctx, project)
		if err != nil {
			return crewTeamArtifactsPlace{}, "", err
		}
		place, err := b.forTeam(team)
		return place, dashboardTeamPerson(person, by), err
	}
	place, err := crewTeamArtifactsPlaceFor(project, files)
	if err == nil && place.ReadOnly {
		err = dashboardFailure(409, "This project is on its owner's computer. Share the page from there.")
	}
	return place, by, err
}

// dashboardTeamPerson is a Mac's person as the Team knows them; this computer's own account is just "user".
func dashboardTeamPerson(person UserInfo, fallback string) string {
	return strings.SplitN(firstNonEmptyTrimmed(person.Username, person.Email, fallback), "@", 2)[0]
}

func (p crewTeamArtifactsPlace) list() []crewTeamArtifact {
	out := []crewTeamArtifact{}
	files, err := os.OpenRoot(p.Files)
	if err != nil {
		return out
	}
	defer files.Close()
	for _, dir := range p.Dirs {
		folder, err := files.Open(dir)
		if err != nil {
			continue
		}
		entries, _ := folder.ReadDir(-1)
		folder.Close()
		for _, entry := range entries {
			if entry.Type().IsRegular() && dashboardTeamName.MatchString(entry.Name()) {
				out = append(out, readCrewTeamArtifact(files, dir, entry))
			}
		}
	}
	return out
}

func readCrewTeamArtifact(files *os.Root, dir string, entry os.DirEntry) crewTeamArtifact {
	a := crewTeamArtifact{ID: strings.TrimSuffix(entry.Name(), ".html"), Path: path.Join(dir, entry.Name())}
	if info, err := entry.Info(); err == nil {
		a.Updated = info.ModTime()
	}
	f, err := files.Open(a.Path)
	if err == nil {
		head, _ := io.ReadAll(io.LimitReader(f, 8<<10))
		f.Close()
		a.readStamp(head)
	}
	if a.Title == "" {
		a.Title = a.ID
	}
	return a
}

// own is this project's Team copy of one of its pages. Copies made before the stamp named its project are known by
// their file name.
func (p crewTeamArtifactsPlace) own(project, id string) (crewTeamArtifact, bool) {
	for _, a := range p.list() {
		if a.ownedBy(project, id) {
			return a, true
		}
	}
	return crewTeamArtifact{}, false
}

func (a crewTeamArtifact) ownedBy(project, id string) bool {
	if a.Project == "" {
		return a.ID == id
	}
	return a.Project == project && a.Artifact == id
}

func (p crewTeamArtifactsPlace) read(rel string) ([]byte, error) {
	files, err := os.OpenRoot(p.Files)
	if err != nil {
		return nil, err
	}
	defer files.Close()
	return files.ReadFile(rel)
}

func (p crewTeamArtifactsPlace) remove(rel string) error {
	files, err := os.OpenRoot(p.Files)
	if err != nil {
		return err
	}
	defer files.Close()
	if err = files.Remove(rel); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

var dashboardTeamMu sync.Mutex // one Team copy is written or removed at a time

// writeDashboardTeamCopy saves the page as it is now as its Team copy: over its own earlier copy, else as a new file
// that never replaces another person's page of the same name.
func writeDashboardTeamCopy(ctx context.Context, target dashboardTarget, project, id, by string, place crewTeamArtifactsPlace) (string, int, error) {
	dashboardTeamMu.Lock()
	defer dashboardTeamMu.Unlock()
	got, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: target.Root, Action: "get", ID: id})
	if err != nil {
		return "", 0, err
	}
	if got.Dashboard == nil || got.Snapshot == nil || !got.Snapshot.Artifact || got.Snapshot.Motion {
		return "", 0, errDashboardTeamNotArtifact
	}
	_, codes, err := registerDashboardQuestionResourcesWithCodes(ctx, []dashboardQuestionDiscovery{{target, *got.Dashboard, map[string]any{}}})
	if err != nil {
		return "", 0, err
	}
	page, err := dashboards.SelfContained(got.Snapshot.Files)
	if err != nil {
		return "", 0, err
	}
	rel := path.Join(place.Dirs[0], id+".html")
	if earlier, ok := place.own(project, id); ok {
		rel = earlier.Path
		if by == "" {
			by = earlier.By
		}
	}
	files, err := os.OpenRoot(place.Files)
	if err != nil {
		return "", 0, err
	}
	defer files.Close()
	if _, ok := place.own(project, id); !ok {
		if _, err := files.Lstat(rel); err == nil {
			rel = path.Join(place.Dirs[0], id+"-"+codes[0]+".html")
		}
	}
	if !dashboardTeamName.MatchString(path.Base(rel)) {
		return "", 0, dashboardFailure(400, "That is not a page of this project.")
	}
	page = dashboardTeamStamp(page, dashboardTeamMark{ID: id, Title: got.Snapshot.Title, By: by, Code: codes[0], Project: project})
	if len(page) > dashboardTeamMaxBytes {
		return "", 0, errDashboardTeamTooLarge(len(page))
	}
	if err = files.MkdirAll(path.Dir(rel), 0o755); err == nil {
		err = files.WriteFile(rel, []byte(page), 0o644)
	}
	return rel, len(page), err
}

// What the person chose for one page, kept outside the Team's folder: stopped sharing it, or deleted it while shared
// (Undo then brings the Team copy back too).
const (
	dashboardTeamStopped = "stopped"
	dashboardTeamDeleted = "deleted"
)

var dashboardTeamChoicesMu sync.Mutex

func dashboardTeamChoicesPath(project string) (string, error) {
	if project == "" || project != filepath.Base(project) || project == "." || project == ".." {
		return "", dashboardFailure(400, "invalid project")
	}
	root, err := crewroot.StateRoot()
	return filepath.Join(root, "artifact-team", project+".json"), err
}

func dashboardTeamChoice(project, id string) string {
	file, err := dashboardTeamChoicesPath(project)
	if err != nil {
		return ""
	}
	choices := map[string]string{}
	if raw, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(raw, &choices)
	}
	return choices[id]
}

func setDashboardTeamChoice(project, id, choice string) error {
	dashboardTeamChoicesMu.Lock()
	defer dashboardTeamChoicesMu.Unlock()
	file, err := dashboardTeamChoicesPath(project)
	if err != nil {
		return err
	}
	choices := map[string]string{}
	if raw, err := os.ReadFile(file); err == nil {
		if err = json.Unmarshal(raw, &choices); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if choices[id] == choice {
		return nil
	}
	if choice == "" {
		delete(choices, id)
	} else {
		choices[id] = choice
	}
	if err = os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSONAtomic(file, choices, 0o600)
}

// dashboardTeamCopyAfter runs after one of the project's pages was saved, restored, deleted or brought back.
func (api *StreamingAPI) dashboardTeamCopyAfter(ctx context.Context, claims *UserClaims, target dashboardTarget, action, id string) {
	if target.Kind != "crew" || id == "" {
		return
	}
	roots, found, err := crewStorageRoots(target.Root)
	if err != nil || !found {
		return
	}
	place, err := crewTeamArtifactsPlaceFor(roots.ID, roots.Files)
	if err != nil || place.ReadOnly {
		return
	}
	project, choice := roots.ID, dashboardTeamChoice(roots.ID, id)
	copied, shared := place.own(project, id)
	failed := func(event string, err error) {
		log.Printf("[DASHBOARD_TEAM] event=%s_failed project=%s dashboard=%s action=%s reason=%q", event, project, id, action, err)
	}
	refresh := func(event string, place crewTeamArtifactsPlace) {
		rel, size, err := writeDashboardTeamCopy(ctx, target, project, id, dashboardTeamSavedName(claims), place)
		if err != nil {
			failed(event, err)
			return
		}
		log.Printf("[DASHBOARD_TEAM] event=%s project=%s dashboard=%s action=%s path=%s bytes=%d", event, project, id, action, rel, size)
	}
	switch {
	case action == "delete":
		if !shared {
			return
		}
		if err := place.remove(copied.Path); err != nil {
			failed("remove", err)
			return
		}
		if err := setDashboardTeamChoice(project, id, dashboardTeamDeleted); err != nil {
			failed("remove", err)
		}
		log.Printf("[DASHBOARD_TEAM] event=removed project=%s dashboard=%s reason=page_deleted", project, id)
	case choice == dashboardTeamStopped:
		log.Printf("[DASHBOARD_TEAM] event=not_copied project=%s dashboard=%s action=%s reason=stopped_sharing", project, id, action)
	case shared:
		refresh("refreshed", place)
	case action == "undelete":
		if choice == dashboardTeamDeleted {
			refresh("brought_back", place)
			_ = setDashboardTeamChoice(project, id, "")
		}
	default:
		if choice == dashboardTeamDeleted {
			_ = setDashboardTeamChoice(project, id, "") // a new page of that name
		}
		if _, ok := crewTeamCopyHere(project); ok {
			// Asking the Team's server whose chat this is must not hold up the save.
			go api.dashboardTeamAutoShare(context.WithoutCancel(ctx), claims, target, project, id)
		}
	}
}

// dashboardTeamSavedName is the name a server save stamps; a Mac's own account has no Team name, so "" keeps the copy's.
func dashboardTeamSavedName(claims *UserClaims) string {
	if IsLocalMode() || claims == nil {
		return ""
	}
	return firstNonEmptyTrimmed(claims.Username, claims.Email, claims.UserID)
}

// dashboardTeamAutoShare copies a page to the Team when the chat that saved it is one the whole Team reads.
func (api *StreamingAPI) dashboardTeamAutoShare(ctx context.Context, claims *UserClaims, target dashboardTarget, project, id string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	got, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: target.Root, Action: "get", ID: id})
	if err != nil || got.Snapshot == nil || !got.Snapshot.Artifact || got.Snapshot.Motion {
		return // live dashboards and motion pages stay with the project
	}
	session, _ := ctx.Value(common.ChatSessionIDKey).(string)
	tab, reason := "", ""
	if session == "" {
		reason = "not_from_a_chat"
	} else if key, _, err := crewOwnChatForSession(ctx, claims, project, session); err != nil {
		reason = "not_a_project_chat"
	} else {
		tab = crewMacAgentTabForKey(project, key)
	}
	var team crewTeam
	var person UserInfo
	if reason == "" {
		if team, person, err = crewTeamOnItsServer(ctx, project); err != nil {
			reason = "team_unreachable"
		} else {
			reason = crewTeamTabNotForWholeTeam(team, person.ID, tab)
		}
	}
	b, here := crewTeamCopyHere(project)
	var place crewTeamArtifactsPlace
	if reason == "" {
		if place, err = b.forTeam(team); err != nil || !here {
			reason = "no_shared_folder"
		}
	}
	if reason != "" {
		log.Printf("[DASHBOARD_TEAM] event=not_copied project=%s dashboard=%s session=%s tab=%s reason=%s", project, id, session, tab, reason)
		return
	}
	rel, size, err := writeDashboardTeamCopy(ctx, target, project, id, dashboardTeamPerson(person, ""), place)
	if err != nil {
		log.Printf("[DASHBOARD_TEAM] event=auto_share_failed project=%s dashboard=%s session=%s reason=%q", project, id, session, err)
		return
	}
	log.Printf("[DASHBOARD_TEAM] event=auto_shared project=%s dashboard=%s session=%s tab=%s path=%s bytes=%d", project, id, session, tab, rel, size)
	publishCrewPanelChanged(project)
}

// crewTeamTabNotForWholeTeam is why the whole Team can't read this agent's chat, or "" when it can. The server's view
// carries only the person's own agents.
func crewTeamTabNotForWholeTeam(team crewTeam, person, tab string) string {
	if !team.On || !team.member(person) {
		return "team_off"
	}
	for _, agent := range team.Agents {
		if tab == "" || agent.OwnerID != person || agent.Tab != tab {
			continue
		}
		switch {
		case !agent.InTeam:
			return "only_me"
		case agent.Rule.Audience == crewTeamAudienceChosen:
			return "chosen_people"
		case !crewChatShareReadable(agent.Rule.ChatShare):
			return "chat_not_whole"
		}
		return ""
	}
	return "agent_not_in_team"
}

type crewTeamArtifactSource struct {
	project string
	place   crewTeamArtifactsPlace
	team    *crewTeamLocal // on a Mac, the synced copy
}

// crewTeamArtifactSources are the Team folders this person reads: on a Mac its synced copies, which are there with
// every other Mac off; on a server the stores of the Teams they are in.
func crewTeamArtifactSources(claims *UserClaims) []crewTeamArtifactSource {
	out := []crewTeamArtifactSource{}
	if IsLocalMode() {
		for _, b := range crewTeamCopiesHere() {
			out = append(out, crewTeamArtifactSource{crewTeamLocalCrew(b), crewTeamArtifactsPlace{Files: b.Root, Dirs: b.artifactDirs()}, &b})
		}
		return out
	}
	root, err := crewroot.StateRoot()
	if err != nil {
		return out
	}
	entries, _ := os.ReadDir(filepath.Join(root, "team-folders"))
	for _, entry := range entries {
		if !entry.IsDir() || !crewTeamClaims(claims, entry.Name(), false) {
			continue
		}
		t, err := readCrewTeam(entry.Name())
		if err != nil || !t.On || !t.edits(claims.UserID) || ownerOfCrewProjectID(t.ProjectID) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) {
			continue
		}
		if files, err := crewTeamFilesRoot(t.ProjectID); err == nil {
			out = append(out, crewTeamArtifactSource{t.ProjectID, crewTeamArtifactsPlace{Files: files, Dirs: crewTeamArtifactDirs(t.Folder.Folders), ReadOnly: true}, nil})
		}
	}
	return out
}

// answerTeamArtifactByCode opens /d/<code> from a Team copy the caller's Teams hold; false when none does.
func (api *StreamingAPI) answerTeamArtifactByCode(w http.ResponseWriter, r *http.Request, claims *UserClaims, code string) bool {
	if claims.Provider == "bot_route" || !dashboardReadPurposeAllowed(claims) {
		return false
	}
	for _, source := range crewTeamArtifactSources(claims) {
		for _, a := range source.place.list() {
			if a.Code != code {
				continue
			}
			if isDirectTunnelRequest(r) && !directRemote.AllowsProject(source.project) {
				writeDirectTunnelProjectForbidden(w, r, source.project)
				return true
			}
			page, err := source.place.read(a.Path)
			if err != nil {
				log.Printf("[DASHBOARD_LINK] event=refused code=%s user=%s project=%s reason=team_copy_unreadable err=%q", code, claims.UserID, source.project, err)
				continue
			}
			log.Printf("[DASHBOARD_LINK] event=opened_team_copy code=%s user=%s project=%s artifact=%s bytes=%d", code, claims.UserID, source.project, a.ID, len(page))
			externalJSON(w, map[string]any{"team_copy": true, "title": a.Title, "shared_by": a.By, "updated_at": a.Updated.UTC().Format(time.RFC3339), "html": string(page)})
			return true
		}
	}
	return false
}

// handleDashboardByCodeTeam is /dashboards/by-code/{code}/team, the Share with the Team button on an Artifact's link:
// GET says whether this person can share it and whether it is shared; POST {mode} is the same share as everywhere.
func (api *StreamingAPI) handleDashboardByCodeTeam(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims, code := GetUserFromContext(r.Context()), strings.TrimSpace(mux.Vars(r)["code"])
	if claims == nil || claims.UserID == "" {
		externalError(w, 401, "authentication_required", "sign in to share this page")
		return
	}
	none := func() {
		if r.Method == http.MethodGet {
			externalJSON(w, map[string]any{"can_share": false, "shared": false})
			return
		}
		log.Printf("[DASHBOARD_TEAM] event=refused code=%q user=%s reason=not_shareable", code, claims.UserID)
		externalError(w, 404, "not_found", "This page can't be shared with the Team from here.")
	}
	resource, ok := dashboardResourceByCode(r.Context(), code)
	if !ok {
		none()
		return
	}
	resolved, err := api.resolveDashboardQuestionResource(r.Context(), claims, resource, "")
	if err != nil || !resolved.Capability.CanView || resolved.Target.Kind != "crew" || !resolved.Target.Edit || !dashboardAuthoringAllowed(claims, &resolved.Target) || !resolved.Snapshot.Artifact || resolved.Snapshot.Motion {
		none()
		return
	}
	if isDirectTunnelRequest(r) && !directRemote.AllowsProject(resolved.Target.ID) {
		writeDirectTunnelProjectForbidden(w, r, resolved.Target.ID)
		return
	}
	if r.Method == http.MethodPost {
		var args struct {
			Mode string `json:"mode"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&args) != nil {
			externalError(w, 400, "invalid_arguments", "invalid share request")
			return
		}
		api.handleDashboardTeamShare(w, r, claims, resolved.Target, args.Mode, resource.Dashboard)
		return
	}
	roots, found, err := crewStorageRoots(resolved.Target.Root)
	if err != nil || !found {
		none()
		return
	}
	place, err := crewTeamArtifactsPlaceFor(roots.ID, roots.Files)
	if err != nil || place.ReadOnly {
		none()
		return
	}
	_, shared := place.own(roots.ID, resource.Dashboard)
	externalJSON(w, map[string]any{"can_share": true, "shared": shared})
}

func dashboardResourceByCode(ctx context.Context, code string) (dashboardQuestionResource, bool) {
	if !validDashboardShortCode(code) {
		return dashboardQuestionResource{}, false
	}
	dashboardQuestionRegistryMu.Lock()
	defer dashboardQuestionRegistryMu.Unlock()
	var registry dashboardQuestionRegistry
	if readDashboardQuestionJSON(ctx, dashboardQuestionRegistryPath, &registry) != nil {
		return dashboardQuestionResource{}, false
	}
	at := slices.IndexFunc(registry.Resources, func(resource dashboardQuestionResource) bool { return resource.Code == code && !resource.Removed })
	if at < 0 {
		return dashboardQuestionResource{}, false
	}
	return registry.Resources[at], true
}
