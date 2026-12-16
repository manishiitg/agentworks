package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/publication"
)

// One Team tab on the Mac app and the website (owner, 6 Nov: "why two different ui"): its folder picker and sizes go
// through the server for every viewer. The server reads where the Crew is: a Crew on the server from its own folder,
// a Mac Crew from its owner's Mac over the Mac online relay while it is on. Off, the sizes come from the Team's store
// here and the screen says the Mac is off.

const crewTeamMacOffFolders = "Your Mac is offline, so its folders can't be listed. Open the Mac app, or type a folder name:"

// crewTeamTabRefusalReason classifies why crewTeamForTab refused a request so
// clients can stop polling on steady refusals (not_team_project, not_team_member,
// owner_inactive, owner_mismatch) while keeping polling active on transient
// read failures (team_read_failed) (#5871).
func crewTeamTabRefusalReason(err error, owner string, t crewTeam) string {
	switch {
	case os.IsNotExist(err):
		return "not_team_project"
	case err != nil:
		return "team_read_failed"
	case !crewTeamAccountActive(owner):
		return "owner_inactive"
	case t.OwnerID != owner:
		return "owner_mismatch"
	case !t.On:
		return "not_team_project"
	default:
		return "not_team_member"
	}
}

// crewTeamForTab is the Team the caller may open on the Team tab: its owner and anyone in the Team (the /tab check).
func crewTeamForTab(w http.ResponseWriter, r *http.Request, write bool) (crewTeam, *UserClaims, bool) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, write) {
		caller := ""
		if claims != nil {
			caller = claims.UserID
		}
		logOnChange("tab_refused|"+project+"|"+caller+"|account_mismatch", "[CREW_TEAM] project=%s event=tab_refused user=%s reason=account_mismatch", project, caller)
		externalErrorWithReason(w, 403, "team_forbidden", "account_mismatch", "Use your own account to open this team.")
		return crewTeam{}, nil, false
	}
	owner := ownerOfCrewProjectID(project)
	t, err := readCrewTeamOrNewCtx(r.Context(), project, claims.UserID)
	serverReader := !write && (crewServerProjectBuilder(project, claims.UserID) || crewServerOnlineTeamMember(project, claims.UserID))
	if serverReader && os.IsNotExist(err) && owner != "" {
		t, err = crewTeam{ProjectID: project, OwnerID: owner, People: []crewTeamPerson{}}, nil
	}
	if serverReader && err == nil && t.OwnerID != owner && owner != "" {
		t.OwnerID = owner
	}
	if err != nil || (!crewTeamCanManage(t, claims.UserID) && !serverReader) || t.OwnerID != owner || !crewTeamAccountActive(owner) {
		reason := crewTeamTabRefusalReason(err, owner, t)
		// err names why the Team could not be read (it was only read_err=true, and stayed unexplained for days).
		logOnChange("tab_refused|"+project+"|"+claims.UserID+"|"+reason, "[CREW_TEAM] project=%s event=tab_refused user=%s reason=%s read_err=%t err=%q can_manage=%t server_reader=%t owner_match=%t owner_active=%t", project, claims.UserID, reason, err != nil, crewTeamErrText(err), err == nil && crewTeamCanManage(t, claims.UserID), serverReader, t.OwnerID == owner, crewTeamAccountActive(owner))
		externalErrorWithReason(w, 403, "team_forbidden", reason, "The Team tab is for people in this project's Team. Ask its owner to add you.")
		return crewTeam{}, nil, false
	}
	return t, claims, true
}

// crewTeamFolderListing is one folder of a Crew's files (rel, "" for the Crew itself) as the picker shows it: its
// subfolders the Team may share, and the size of that selected folder (rel).
func crewTeamFolderListing(root, rel string) (apicontract.TeamFolderListing, int, error) {
	folder := root
	if rel != "" {
		var err error
		if folder, err = crewTeamFolderPath(root, rel); err != nil {
			return apicontract.TeamFolderListing{}, 400, err
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return apicontract.TeamFolderListing{}, 409, fmt.Errorf("This folder is unavailable.")
	}
	folders := []string{}
	for _, entry := range entries {
		p := filepath.ToSlash(filepath.Join(rel, entry.Name()))
		if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 && crewTeamAllowed(p+"/file.txt") && !crewTeamPrivatePath(p+"/file.txt") && !publication.ExcludedDirectory(p) {
			folders = append(folders, p)
		}
	}
	var count, bytes int64
	switch {
	case rel != "":
		count, bytes = crewTeamShareSize(root, crewTeamFolder{Folders: []string{rel}})
	}
	return apicontract.TeamFolderListing{Folders: folders, Path: rel, Files: count, Bytes: bytes}, 200, nil
}

// crewTeamTooBigLine is the one line that refuses sharing more than the Team's limits ("" when it fits).
func crewTeamTooBigLine(what string, count, bytes int64) string {
	switch {
	case count > crewTeamMaxFiles:
		return fmt.Sprintf("%s has %d files; the Team can share at most %d. Share folders instead.", what, count, crewTeamMaxFiles)
	case bytes > crewTeamMaxBytes:
		return fmt.Sprintf("%s is %.1f GB; the Team can share at most %d GB. Share folders instead.", what, float64(bytes)/(1<<30), crewTeamMaxBytes>>30)
	}
	return ""
}

// handleCrewTeamFolders is GET /crew-teams/{project}/folders?path=, the Team tab's folder picker and sizes.
func (api *StreamingAPI) handleCrewTeamFolders(w http.ResponseWriter, r *http.Request) {
	t, claims, ok := crewTeamForTab(w, r, false)
	if !ok {
		return
	}
	if !crewTeamCanManage(t, claims.UserID) && !crewServerProjectBuilder(t.ProjectID, claims.UserID) {
		logOnChange("folders_refused|"+t.ProjectID+"|"+claims.UserID+"|not_team_member", "[CREW_TEAM] project=%s event=folders_refused user=%s reason=not_team_member", t.ProjectID, claims.UserID)
		externalErrorWithReason(w, 403, "team_forbidden", "not_team_member", "Only project builders can browse project folders.")
		return
	}
	rel := strings.Trim(strings.TrimSpace(r.URL.Query().Get("path")), "/")
	w.Header().Set("Cache-Control", "no-store")
	if !crewRelayTwin(t.ProjectID) {
		roots, found, err := crewStorageRoots(crewProjectRootByID(t.ProjectID))
		if err != nil || !found {
			externalError(w, 409, "folder_unavailable", "This project's folder is unavailable.")
			return
		}
		out, status, err := crewTeamFolderListing(roots.Files, rel)
		if err != nil {
			externalError(w, status, "invalid_folder", err.Error())
			return
		}
		externalJSON(w, out)
		return
	}
	result := crewChatResult{Status: http.StatusServiceUnavailable}
	if pair, ok := crewMacPairForTeam(t.OwnerID, t); ok {
		result = callCrewMacPair(r.Context(), t.OwnerID, t.ProjectID, pair, crewChatCall{Operation: "team_folders", Path: rel}, 20*time.Second)
	}
	switch result.Status {
	case http.StatusOK:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(result.Body)
	case http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		externalJSON(w, crewTeamStoreListing(t, rel))
	default:
		externalError(w, result.Status, "invalid_folder", crewRelayErrorText(result.Body, "This folder is unavailable."))
	}
}

// crewTeamStoreListing is a Mac Crew's listing while its Mac is off: no folders, the size as the Team's store here
// keeps it, and the line that says why.
func crewTeamStoreListing(t crewTeam, rel string) apicontract.TeamFolderListing {
	var count, bytes int64
	if s, err := readCrewTeamCurrentState(t.ProjectID); err == nil && rel != "" {
		for name, v := range s.held(t.Folder) {
			if !crewTeamUnder(name, rel) {
				continue
			}
			count++
			bytes += v.File.Size
		}
	}
	return apicontract.TeamFolderListing{Folders: []string{}, Path: rel, Files: count, Bytes: bytes, Offline: crewTeamMacOffFolders}
}

func crewRelayErrorText(body []byte, fallback string) string {
	var out struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &out) == nil && strings.TrimSpace(out.Error) != "" {
		return out.Error
	}
	return fallback
}

// desktopCrewTeamFolders is the Mac side of the listing above, for this Mac's own paired Crew (project is local).
func (api *StreamingAPI) desktopCrewTeamFolders(ctx context.Context, claims *UserClaims, project string, call crewChatCall) crewChatResult {
	reply := func(status int, v any) crewChatResult {
		data, _ := json.Marshal(v)
		return crewChatResult{ID: call.ID, Status: status, Body: data}
	}
	roots, err := api.crewSyncRoots(ctx, claims, project)
	if err != nil {
		return reply(409, map[string]string{"error": "This project's folder is unavailable on the Mac."})
	}
	out, status, err := crewTeamFolderListing(roots.Files, strings.Trim(call.Path, "/"))
	if err != nil {
		return reply(status, map[string]string{"error": err.Error()})
	}
	return reply(200, out)
}

func crewTeamErrText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
