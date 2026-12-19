package server

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Comments on an Artifact's Team copy (#7175) live on the Team's server, by project and the copy's path, so everyone in
// the Team reads and writes the same ones. The maker is who shared the copy: its file's author there. The maker's own
// Mac shows them on the page itself and sends them to the page's agent; nobody else's action reaches that agent.
const (
	artifactTeamRoot      = "team:" // an artifact_comments root naming a Team's project, never a workspace folder
	artifactTeamCommentID = "t-"
)

// errNoTeamComments: the Team's server has no such copy yet, or is too old to keep comments.
var errNoTeamComments = &wf.FileError{Status: 404, Code: "comments_unavailable", Message: "This page takes no comments from the Team yet."}

// crewTeamArtifactCopy is the Team's copy of that name now and its original maker (who first shared it);
// rel is "" when there is none. Subsequent edits by other Team writers never reassign the maker (#7599).
func crewTeamArtifactCopy(t crewTeam, id string) (rel, maker string, err error) {
	if !dashboardTeamName.MatchString(id + ".html") {
		return "", "", nil
	}
	l, err := openCrewTeamLedgerReadOnly(t.ProjectID, false)
	if err != nil {
		return "", "", err
	}
	defer l.db.Close()
	latestAuthor := ""
	for _, dir := range crewTeamArtifactDirs(t.Folder.Folders) {
		err = l.db.QueryRow(`SELECT path,author FROM versions WHERE folder=? AND path=? AND hash IS NOT NULL`, l.folder, path.Join(dir, id+".html")).Scan(&rel, &latestAuthor)
		if !errors.Is(err, sql.ErrNoRows) {
			break
		}
		err = nil
	}
	if err != nil || rel == "" {
		return "", "", err
	}
	if recorded, ok := lookupArtifactTeamMaker(t.ProjectID, rel); ok {
		return rel, recorded, nil
	}
	// Pre-existing Team copy shared before maker pinning: derive the original sharer from the earliest
	// non-delete ledger event since the last delete of this path, falling back to versions.author.
	maker = latestAuthor
	var firstAuthor string
	if e := l.db.QueryRow(`SELECT COALESCE(NULLIF(author,''), actor) FROM events WHERE folder=? AND path=? AND hash IS NOT NULL AND ordinal > COALESCE((SELECT MAX(ordinal) FROM events WHERE folder=? AND path=? AND hash IS NULL), -1) ORDER BY ordinal ASC LIMIT 1`, l.folder, rel, l.folder, rel).Scan(&firstAuthor); e == nil && strings.TrimSpace(firstAuthor) != "" {
		maker = firstAuthor
	}
	if maker != "" {
		recordArtifactTeamMakers(t.ProjectID, []string{rel}, maker)
	}
	return rel, maker, nil
}

func lookupArtifactTeamMaker(project, rel string) (string, bool) {
	store, err := openArtifactCommentStore()
	if err != nil {
		return "", false
	}
	defer store.Close()
	var maker string
	if err := store.db.QueryRow(`SELECT maker FROM artifact_team_makers WHERE project=? AND path=?`, project, rel).Scan(&maker); err != nil || strings.TrimSpace(maker) == "" {
		return "", false
	}
	return maker, true
}

// recordArtifactTeamMakers pins the original sharer of a newly shared Team artifact copy (#7599).
// INSERT OR IGNORE ensures a teammate re-saving the file never becomes its maker.
func recordArtifactTeamMakers(project string, paths []string, actor string) {
	actor = strings.TrimSpace(actor)
	if len(paths) == 0 || actor == "" {
		return
	}
	store, err := openArtifactCommentStore()
	if err != nil {
		log.Printf("[ARTIFACT_COMMENTS] event=team_maker_not_noted project=%s copies=%d reason=%q", project, len(paths), err)
		return
	}
	defer store.Close()
	for _, rel := range paths {
		if _, err := store.db.Exec(`INSERT OR IGNORE INTO artifact_team_makers(project,path,maker) VALUES(?,?,?)`, project, rel, actor); err != nil {
			log.Printf("[ARTIFACT_COMMENTS] event=team_maker_not_noted project=%s copy=%s reason=%q", project, rel, err)
		}
	}
}

// dropArtifactTeamComments takes a Team copy's comments and pinned maker with it when the copy leaves the Team's folder.
func dropArtifactTeamComments(project string, paths []string) {
	if len(paths) == 0 {
		return
	}
	store, err := openArtifactCommentStore()
	if err != nil {
		log.Printf("[ARTIFACT_COMMENTS] event=team_comments_kept project=%s copies=%d reason=%q", project, len(paths), err)
		return
	}
	defer store.Close()
	for _, rel := range paths {
		if _, err := store.db.Exec(`DELETE FROM artifact_comments WHERE root=? AND dashboard=?`, artifactTeamRoot+project, rel); err != nil {
			log.Printf("[ARTIFACT_COMMENTS] event=team_comments_kept project=%s copy=%s reason=%q", project, rel, err)
		}
		if _, err := store.db.Exec(`DELETE FROM artifact_team_makers WHERE project=? AND path=?`, project, rel); err != nil {
			log.Printf("[ARTIFACT_COMMENTS] event=team_maker_kept project=%s copy=%s reason=%q", project, rel, err)
		}
	}
}

func crewTeamArtifactPath(rel string) bool {
	return path.Base(path.Dir(rel)) == "artifacts" && dashboardTeamName.MatchString(path.Base(rel))
}

// handleCrewTeamArtifactComments is /crew-teams/{project}/artifact-comments/{copy} on the Team's server.
func (api *StreamingAPI) handleCrewTeamArtifactComments(w http.ResponseWriter, r *http.Request) {
	answerCrewTeamArtifactComments(w, r, mux.Vars(r)["project"], mux.Vars(r)["copy"])
}

func answerCrewTeamArtifactComments(w http.ResponseWriter, r *http.Request, project, id string) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, claims, write := r.Context(), GetUserFromContext(r.Context()), r.Method == http.MethodPost
	if claims == nil || claims.UserID == "" {
		externalError(w, 401, "authentication_required", "sign in to see this page's comments")
		return
	}
	refuse := func(status int, code, reason, message string) {
		logOnChange("artifact_team_comments|"+project+"|"+id+"|"+claims.UserID+"|"+reason, "[ARTIFACT_COMMENTS] event=refused team_project=%s copy=%s user=%s write=%t reason=%s", project, id, claims.UserID, write, reason)
		externalError(w, status, code, message)
	}
	rel, maker := "", ""
	if t, err := readCrewTeam(project); err == nil {
		if rel, maker, err = crewTeamArtifactCopy(t, id); err != nil {
			refuse(409, "team_folder_unavailable", "folder_unreadable", "The Team's shared folder can't be read right now.")
			return
		}
	}
	if _, err := crewTeamRequestAuthorize(r, claims, project, firstNonEmptyTrimmed(rel, "."), write, true); err != nil {
		refuse(403, "team_folder_forbidden", "no_access", err.Error())
		return
	}
	if _, online := crewTeamMemberProjectID(claims.UserID); online && write || claims.Provider == "bot_route" {
		refuse(403, "team_folder_forbidden", "not_a_person", "Only the Team's people comment on its pages.")
		return
	}
	if rel == "" {
		refuse(404, "copy_missing", "copy_missing", "This page is no longer shared with the Team.")
		return
	}
	root, made := artifactTeamRoot+project, maker == claims.UserID
	if write {
		change, ok := decodeArtifactCommentChange(w, r)
		if !ok {
			return
		}
		comment, err := changeArtifactTeamComments(ctx, root, rel, claims.UserID, made, change)
		if err != nil {
			log.Printf("[ARTIFACT_COMMENTS] event=refused action=%s team_project=%s copy=%s user=%s maker=%t comment=%s reason=%q", change.Action, project, rel, claims.UserID, made, comment, err)
			if wf.StatusCode(err) == 404 {
				externalError(w, 404, "comment_missing", err.Error())
				return
			}
			dashboardError(w, err)
			return
		}
		log.Printf("[ARTIFACT_COMMENTS] event=changed action=%s team_project=%s copy=%s user=%s maker=%t comment=%s", change.Action, project, rel, claims.UserID, made, comment)
		pushCrewTeamNote(project, crewTeamNoteComments, 0, false, true)
	}
	comments, err := listArtifactComments(ctx, root, rel)
	if err != nil {
		dashboardError(w, err)
		return
	}
	for i := range comments {
		if !made || comments[i].Status != artifactCommentNew {
			omitPinPreview(&comments[i])
		}
		comments[i].CanResolve = made || comments[i].By == claims.UserID
	}
	logOnChange("artifact_team_comments|"+project+"|"+id+"|"+claims.UserID, "[ARTIFACT_COMMENTS] event=listed team_project=%s copy=%s user=%s comments=%d maker=%t", project, rel, claims.UserID, len(comments), made)
	externalJSON(w, artifactCommentsPage{Comments: comments, Me: claims.UserID, Builder: made})
}

// changeArtifactTeamComments applies one change on the Team's server. The maker's Mac also says which comments its agent
// has (sent, or unsent when it refused them) and what the agent answered.
func changeArtifactTeamComments(ctx context.Context, root, rel, user string, maker bool, change artifactCommentChange) (string, error) {
	switch change.Action {
	case "sent", "unsent", "answer":
		if !maker {
			return change.Comment, dashboardFailure(403, artifactCommentsMakerSends)
		}
	case "send":
		return change.Comment, dashboardFailure(409, "Open this page in its own project to send comments to its agent.")
	default:
		return applyArtifactCommentChange(ctx, root, rel, user, maker, change)
	}
	if change.Action == "answer" {
		name := []rune(firstNonEmptyTrimmed(change.Agent, "The agent"))
		_, err := changeArtifactComment(ctx, root, rel, change.Comment, func(c *artifactComment) error {
			return replyToArtifactComment(c, artifactCommentReply{ByName: string(name[:min(len(name), 80)]), Agent: true, Text: change.Text}, false)
		})
		return change.Comment, err
	}
	from, to := []string{artifactCommentNew, artifactCommentAsked}, artifactCommentSent
	if change.Action == "unsent" {
		from, to = []string{artifactCommentSent}, artifactCommentAsked
	}
	return strings.Join(change.IDs, ","), moveArtifactComments(ctx, root, rel, change.IDs, from, to)
}

// artifactTeamPage is a Team copy as this Mac reaches it: the Team's synced folder here and the copy's name in it.
type artifactTeamPage struct {
	team crewTeamLocal
	copy string
}

// artifactTeamPageOf is the Team copy of one of this Mac's own pages, for the person who builds the project. Tests
// replace it.
var artifactTeamPageOf = func(claims *UserClaims, target dashboardTarget, id string) (artifactTeamPage, bool) {
	if !IsLocalMode() || target.Kind != "crew" || !dashboardAuthoringAllowed(claims, &target) {
		return artifactTeamPage{}, false
	}
	roots, found, err := crewStorageRoots(target.Root)
	if err != nil || !found {
		return artifactTeamPage{}, false
	}
	team, ok := crewTeamCopyHere(roots.ID)
	if !ok {
		return artifactTeamPage{}, false
	}
	copied, ok := crewTeamArtifactsPlace{Files: team.Root, Dirs: team.artifactDirs()}.own(roots.ID, id)
	return artifactTeamPage{team, copied.ID}, ok
}

// ask reads the copy's comments from the Team's server, after making change there when there is one.
func (p artifactTeamPage) ask(ctx context.Context, change *artifactCommentChange) (artifactCommentsPage, error) {
	var page artifactCommentsPage
	c, err := desktopConnectionFor(GetDefaultUserID(), p.team.Connection)
	if err != nil {
		return page, dashboardFailure(409, "Sign in to the Team's server to see its comments.")
	}
	ctx, cancel := context.WithTimeout(withCrewTeamCaller(ctx, "artifact_comments"), 6*time.Second)
	defer cancel()
	method, input := http.MethodGet, any(nil)
	if change != nil {
		method, input = http.MethodPost, change
	}
	route := "/api/crew-teams/" + url.PathEscape(p.team.Project) + "/artifact-comments/" + url.PathEscape(p.copy) + "?folder_id=" + url.QueryEscape(p.team.FolderID)
	err = crewTeamRemoteJSON(ctx, GetDefaultUserID(), c, method, route, input, &page)
	var refused *crewRemoteHTTPError
	switch {
	case err == nil:
		return page, nil
	case errors.As(err, &refused) && (refused.Status == 404 || refused.Status == 405) && refused.Code != "comment_missing":
		err = errNoTeamComments
	case errors.As(err, &refused) && refused.Status != 401:
		err = &wf.FileError{Status: refused.Status, Code: refused.Code, Message: refused.Message}
	default:
		err = dashboardFailure(409, "The Team's comments can't be reached right now. Try again in a moment.")
	}
	action := "list"
	if change != nil {
		action = change.Action
	}
	logOnChange("artifact_team_ask|"+p.team.Project+"|"+p.copy+"|"+action, "[ARTIFACT_COMMENTS] event=team_refused action=%s team_project=%s copy=%s reason=%q", action, p.team.Project, p.copy, err)
	return page, err
}

// withTeam adds the Team copy's comments to this page's own, as the person who builds it sees both.
func (p artifactTeamPage) withTeam(page, team artifactCommentsPage) artifactCommentsPage {
	for _, c := range team.Comments {
		if c.By == team.Me {
			c.By = page.Me
		}
		for i := range c.Replies {
			if c.Replies[i].By == team.Me {
				c.Replies[i].By = page.Me
			}
		}
		page.Comments = append(page.Comments, c)
	}
	slices.SortStableFunc(page.Comments, func(a, b artifactComment) int { return int(a.CreatedAt - b.CreatedAt) })
	return page
}

// handleDashboardByCodeComments is /dashboards/by-code/{code}/comments: the comments on the Team copy that link opens.
func (api *StreamingAPI) handleDashboardByCodeComments(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	claims, code := GetUserFromContext(r.Context()), strings.TrimSpace(mux.Vars(r)["code"])
	if claims == nil || claims.UserID == "" {
		externalError(w, 401, "authentication_required", "sign in to see this page's comments")
		return
	}
	if artifactShareCode.MatchString(code) {
		serveArtifactGrant(w, r, code, false, true)
		return
	}
	source, copied, ok := teamArtifactByCode(claims, code)
	if !ok {
		logOnChange("artifact_team_code|"+code+"|"+claims.UserID, "[ARTIFACT_COMMENTS] event=refused code=%q user=%s reason=no_team_copy", code, claims.UserID)
		dashboardError(w, errNoTeamComments)
		return
	}
	if isDirectTunnelRequest(r) && !directRemote.AllowsProject(source.project) {
		writeDirectTunnelProjectForbidden(w, r, source.project)
		return
	}
	if source.team == nil {
		t, err := readCrewTeam(source.project)
		if err != nil {
			dashboardError(w, errNoTeamComments)
			return
		}
		// The live folder, so the Team's server answers here as it does a Mac that names it.
		here := r.Clone(r.Context())
		query := here.URL.Query()
		query.Set("folder_id", t.Folder.ID)
		here.URL.RawQuery = query.Encode()
		answerCrewTeamArtifactComments(w, here, source.project, copied.ID)
		return
	}
	var change *artifactCommentChange
	if r.Method == http.MethodPost {
		got, ok := decodeArtifactCommentChange(w, r)
		if !ok {
			return
		}
		change = &got
	}
	page, err := artifactTeamPage{*source.team, copied.ID}.ask(r.Context(), change)
	if err != nil {
		dashboardError(w, err)
		return
	}
	externalJSON(w, page)
}

// teamArtifactByCode is the Team copy a link's code opens for this person.
func teamArtifactByCode(claims *UserClaims, code string) (crewTeamArtifactSource, crewTeamArtifact, bool) {
	if claims.Provider == "bot_route" || !dashboardReadPurposeAllowed(claims) || !validDashboardShortCode(code) {
		return crewTeamArtifactSource{}, crewTeamArtifact{}, false
	}
	for _, source := range crewTeamArtifactSources(claims) {
		for _, a := range source.place.list() {
			if a.Code == code {
				return source, a, true
			}
		}
	}
	return crewTeamArtifactSource{}, crewTeamArtifact{}, false
}

// noteAskedTeamComments tells a Mac that just connected which Teams' pages its person made have comments tagged for the
// agent: the note sent when each was written is lost on a Mac that was off or reconnecting (#9181).
func noteAskedTeamComments(sock *crewMacSocket) {
	projects, err := askedTeamCommentProjects(sock.owner)
	sent := 0
	for _, project := range projects {
		if sock.send != nil && sock.send(crewRelayMessage{Type: "team.changed", Project: project, State: crewTeamNoteComments}) == nil {
			sent++
		}
	}
	if err != nil || len(projects) > 0 {
		log.Printf("[ARTIFACT_COMMENTS] event=asked_noted_on_connect user=%s device=%s projects=%d sent=%d err=%v", sanitizeUserIDForPath(sock.owner), sock.device, len(projects), sent, err)
	}
}

// askedTeamCommentProjects are the Teams with a comment waiting for the agent on a page this person made.
func askedTeamCommentProjects(maker string) ([]string, error) {
	store, err := openArtifactCommentStore()
	if err != nil {
		return nil, err
	}
	defer store.Close()
	rows, err := store.db.Query(`SELECT DISTINCT m.project FROM artifact_team_makers m JOIN artifact_comments c ON c.root=?||m.project AND c.dashboard=m.path WHERE m.maker=? AND c.status=?`, artifactTeamRoot, maker, artifactCommentAsked)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []string{}
	for rows.Next() {
		var project string
		if err := rows.Scan(&project); err != nil {
			return projects, err
		}
		projects = append(projects, project)
	}
	return projects, rows.Err()
}

// Team members hand a comment to the page's agent by tagging it (#8970). Their Team's server can't reach that agent, so
// the maker's Mac, told of every Team comment, sends the tagged ones on its own pages' Team copies, as the maker. One
// sweep per project at a time; a note that arrives during one runs one more after it.
var askedTeamSweeps sync.Map // local project -> *atomic.Bool (another sweep wanted)

func (api *StreamingAPI) sendAskedTeamComments(owner, project string) {
	again := &atomic.Bool{}
	if running, busy := askedTeamSweeps.LoadOrStore(project, again); busy {
		running.(*atomic.Bool).Store(true)
		return
	}
	defer askedTeamSweeps.Delete(project)
	for {
		again.Store(false)
		api.sweepAskedTeamComments(owner, project)
		if !again.Load() {
			return
		}
	}
}

func (api *StreamingAPI) sweepAskedTeamComments(owner, project string) {
	root := crewProjectRootByID(project)
	if root == "" || owner == "" {
		return
	}
	roots, found, err := crewStorageRoots(root)
	if err != nil || !found {
		return
	}
	team, ok := crewTeamCopyHere(roots.ID)
	if !ok {
		return
	}
	claims := &UserClaims{UserID: owner, Username: owner}
	ctx := context.WithValue(context.Background(), UserContextKey, claims)
	target := dashboardTarget{Root: root, Kind: "crew", ID: project, Edit: true}
	pages, sent := 0, 0
	for _, copied := range (crewTeamArtifactsPlace{Files: team.Root, Dirs: team.artifactDirs()}).list() {
		if copied.Project != roots.ID || copied.Artifact == "" {
			continue
		}
		theirs, err := (artifactTeamPage{team, copied.ID}).ask(ctx, nil)
		if err != nil || !theirs.Builder || !slices.ContainsFunc(theirs.Comments, func(c artifactComment) bool { return c.Status == artifactCommentAsked }) {
			continue
		}
		pages++
		page, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "get", ID: copied.Artifact, Guard: dashboardFileGuard(claims)})
		if err != nil || page.Dashboard == nil {
			log.Printf("[ARTIFACT_COMMENTS] event=team_asked_skipped project=%s dashboard=%s reason=page_unavailable", project, copied.Artifact)
			continue
		}
		n, err := api.sendArtifactComments(ctx, claims, target, *page.Dashboard, nil)
		if err != nil {
			log.Printf("[ARTIFACT_COMMENTS] event=team_asked_waiting project=%s dashboard=%s reason=%q", project, copied.Artifact, err)
			continue
		}
		sent += n
		publishReportChanged(root)
	}
	if pages > 0 {
		log.Printf("[ARTIFACT_COMMENTS] event=team_asked_swept project=%s pages=%d sent=%d", project, pages, sent)
	}
}
