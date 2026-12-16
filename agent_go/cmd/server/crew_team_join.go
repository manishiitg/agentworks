package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// "Add to my Mac" for a Team invite (owner, 5 Nov, the decisions log): this Mac accepts the invite on the server and
// syncs the team's shared folder to a folder the person picks once, ~/AgentWorks/<Crew>/team unless they choose
// another. The server stays the authority; the binding only names where the files go.

// crewTeamJoining keeps the sync loop from making its own app folder while a join is choosing one.
var crewTeamJoining sync.Map

func crewTeamJoinKey(connection, project string) string { return connection + "\x00" + project }

// crewTeamDefaultJoinFolder is ~/AgentWorks/<Crew name>, with the name made safe for a folder: the shared files keep
// the Crew's own layout inside it (team/…, code/…).
func crewTeamDefaultJoinFolder(name string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	clean := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == 0 || r < 32 {
			return '-'
		}
		return r
	}, strings.TrimSpace(name))
	clean = strings.Trim(clean, ". ")
	if clean == "" {
		clean = "Shared work"
	}
	// Two Teams can share a name. A folder that already holds a Crew belongs to the other one: joining into it was
	// refused after the server had recorded this Mac, so the member's agents never reached the second Team.
	folder := filepath.Join(home, "AgentWorks", clean)
	for n := 2; n < 100; n++ {
		if _, err := os.Lstat(filepath.Join(folder, ".agentworks")); os.IsNotExist(err) {
			break
		}
		folder = filepath.Join(home, "AgentWorks", fmt.Sprintf("%s (%d)", clean, n))
	}
	return folder, nil
}

// crewTeamJoinFolderOK: an absolute folder outside the app's private state. It may hold the person's own files when
// the Team shares named folders (owner, 10 Nov): only those folders and the setup file sync into this folder (Team
// skills sync under .agentworks/skills/), so each must be absent or empty and everything else stays on this Mac,
// untouched and never uploaded. If the shared folders are not known yet, require a new or empty folder.
func crewTeamJoinFolderOK(folder string, shared *crewTeamFolder) (string, error) {
	if !filepath.IsAbs(folder) {
		return "", fmt.Errorf("choose a folder on %s", machineDisplayLabel(currentMachineKind(), desktopMacDisplayName()))
	}
	folder = filepath.Clean(folder)
	if state, err := crewroot.StateRoot(); err == nil {
		if rel, err := filepath.Rel(state, folder); err == nil && !strings.HasPrefix(rel, "..") {
			return "", fmt.Errorf("choose a folder outside the app's own data")
		}
	}
	info, err := os.Lstat(folder)
	switch {
	case os.IsNotExist(err):
		return folder, os.MkdirAll(folder, 0o755)
	case err != nil:
		return "", err
	case !info.IsDir() || info.Mode()&os.ModeSymlink != 0:
		return "", fmt.Errorf("choose a folder, not a file or link")
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return folder, nil
	}
	if shared == nil || len(shared.Folders) == 0 {
		return "", fmt.Errorf("the shared folders are not known yet; choose an empty folder so your other files stay untouched")
	}
	for _, rel := range append(slices.Clone(shared.Folders), crewTeamSetupFile) {
		path := filepath.Join(folder, filepath.FromSlash(rel))
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("this folder already has %s, which the team uses; choose another folder", rel)
		}
		if inside, err := os.ReadDir(path); err != nil {
			return "", err
		} else if len(inside) > 0 {
			return "", fmt.Errorf("this folder already has files in %s/, which the team shares; choose a folder without %s/ or move those files first", rel, rel)
		}
	}
	return folder, nil
}

// crewTeamJoinShared is what the Team shares, from the invite (or the Team, when already a member); nil if unknown.
// repos is the Team's code, so the person's project with the same code is suggested first.
func crewTeamJoinShared(r *http.Request, user string, c desktopConnection, project string) (shared *crewTeamFolder, repos []string) {
	var list struct {
		Invites []crewTeamInvite `json:"invites"`
	}
	if crewTeamRemoteJSON(r.Context(), user, c, http.MethodGet, "/api/crew-teams", nil, &list) == nil {
		for _, invite := range list.Invites {
			if invite.ProjectID == project && invite.CanAddToMac {
				return &invite.Folder, crewTeamCleanRepos(invite.Repos)
			}
		}
	}
	var team crewTeam
	if crewTeamRemoteJSON(r.Context(), user, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &team) == nil && team.Folder.shared() {
		return &team.Folder, crewTeamCleanRepos(team.Repos)
	}
	return nil, nil
}

func (api *StreamingAPI) handleDesktopCrewTeamJoin(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	api.joinCrewTeamOnMac(w, r)
}

// joinCrewTeamOnMac is called only by the desktop gate or an admitted own chat.
func (api *StreamingAPI) joinCrewTeamOnMac(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	connectionID, project := mux.Vars(r)["connection"], mux.Vars(r)["project"]
	if r.Method == http.MethodPost {
		var finish func()
		w, r, finish = startCrewTeamJoin(w, r, project)
		defer finish()
	}
	if !crewTeamClientID(project) {
		externalError(w, 400, "invalid_team", "Choose a team invite.")
		return
	}
	if r.Method == http.MethodGet {
		// Where the Team lives is required (owner, 7 Dec): the screen shows New folder's path, and a chosen folder is
		// previewed here so the server says whether it links a project or makes the Team's project there.
		if chosen := strings.TrimSpace(r.URL.Query().Get("folder")); chosen != "" {
			api.previewCrewTeamJoinFolder(w, r, claims, connectionID, project, chosen)
			return
		}
		folder, err := crewTeamDefaultJoinFolder(r.URL.Query().Get("name"))
		if err != nil {
			externalError(w, 409, "folder_unavailable", err.Error())
			return
		}
		reply := map[string]any{"folder": folder}
		// Join into a project you already have (#7510): the person's projects, the one with the Team's code first.
		if r.URL.Query().Get("projects") == "1" {
			c, cErr := desktopConnectionFor(claims.UserID, connectionID)
			if cErr != nil {
				externalError(w, 409, "team_connection_required", cErr.Error())
				return
			}
			_, repos := crewTeamJoinShared(r, claims.UserID, c, project)
			projects := api.crewTeamJoinProjects(r.Context(), claims, repos)
			suggested, blocked := false, 0
			for _, p := range projects {
				suggested = suggested || p.SameCode && p.CanJoin
				if !p.CanJoin {
					blocked++
				}
			}
			log.Printf("[TEAM_JOIN] project=%s person=%s connection=%s event=existing_list_shown projects=%d cannot_join=%d team_repos=%d suggested=%t", project, claims.UserID, connectionID, len(projects), blocked, len(repos), suggested)
			reply["projects"] = projects
		}
		if c, cErr := desktopConnectionFor(claims.UserID, connectionID); cErr == nil {
			if moveNotice := crewTeamJoinMoveNotice(r.Context(), claims.UserID, c, project, r.URL.Query().Get("name")); moveNotice != "" {
				reply["move_notice"] = moveNotice
			}
		}
		externalJSON(w, reply)
		return
	}
	var input crewTeamJoinChoice
	machineLabel := machineDisplayLabel(currentMachineKind(), desktopMacDisplayName())
	if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&input) != nil {
		externalError(w, 400, "invalid_request", "Choose where the team's folder goes on "+machineLabel+".")
		return
	}
	c, err := desktopConnectionFor(claims.UserID, connectionID)
	if err != nil {
		externalError(w, 409, "team_connection_required", err.Error())
		return
	}
	// A retry after an interrupted join (#8644, owner 16 Dec: "reuse an existing workspace on retry, never duplicate or
	// move it"): this Mac already has the Team's copy, so Join opens it instead of making a second folder.
	if local := crewTeamMemberCopy(project); local != "" && (input.LocalProject == "" || input.LocalProject == local) {
		var team crewTeam
		if err := crewTeamRemoteJSON(r.Context(), claims.UserID, c, http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/invite", map[string]bool{"accept": true}, &team); err != nil {
			_ = crewTeamRemoteJSON(r.Context(), claims.UserID, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &team)
		}
		log.Printf("[TEAM_JOIN] request_id=%s project=%s person=%s local_project=%s event=join_reused place=mac machine_kind=%s", crewTeamJoinRequestID(r.Context()), project, claims.UserID, local, currentMachineKind())
		go api.crewTeamJoinSetup(r.Context(), claims, c, project, team.Name, local, false)
		externalJSON(w, map[string]any{"team": team, "project_id": local, "where": "mac", "reused": true})
		return
	}
	// A place is required (owner, 7 Dec): New folder, a chosen folder, or one of the person's projects.
	input.Folder = strings.TrimSpace(input.Folder)
	mode := crewTeamJoinMode(input)
	if !input.New && input.Folder == "" && input.LocalProject == "" {
		log.Printf("[TEAM_JOIN] request_id=%s project=%s person=%s event=join_refused place=mac machine_kind=%s reason=folder_required", crewTeamJoinRequestID(r.Context()), project, claims.UserID, currentMachineKind())
		externalError(w, 400, "folder_required", "Choose where the Team lives on "+machineLabel+": New folder, or Choose a folder.")
		return
	}
	if input.New {
		input.Folder = ""
	}
	// A chosen folder that is one of the person's projects links that project (the former "Use my project").
	if input.LocalProject == "" && input.Folder != "" {
		if input.LocalProject = api.crewTeamJoinProjectAt(r.Context(), claims, input.Folder); input.LocalProject != "" {
			mode = "existing_project"
		}
	}
	// Use my project (#5277): the project's own folder takes the Team's shared folders.
	var target *crewTeamJoinTarget
	if input.LocalProject != "" {
		t, err := api.crewTeamJoinTarget(r.Context(), claims, input.LocalProject)
		if err == nil && !t.CanJoin {
			err = fmt.Errorf("%s", t.Reason)
		}
		if err == nil {
			if copy := crewTeamMemberCopy(project); copy != "" && copy != input.LocalProject {
				err = fmt.Errorf("This Team already has a project on %s. Open that project instead", machineLabel)
			}
		}
		if err != nil {
			log.Printf("[TEAM_JOIN] request_id=%s project=%s person=%s local_project=%s event=target_refused mode=%s reason=%q", crewTeamJoinRequestID(r.Context()), project, claims.UserID, input.LocalProject, mode, err)
			externalError(w, 409, "invalid_project", strings.TrimSuffix(err.Error(), ".")+".")
			return
		}
		target, input.Folder = &t, t.Folder
	}
	// Check the chosen folder before accepting: a refused folder keeps the invite open, so the person picks another
	// on the same card instead of having joined with no folder. A linked project's folder is never empty; it is
	// checked against the Team's shared folders once they are known (below).
	shared, repos := crewTeamJoinShared(r, claims.UserID, c, project)
	// suggested: the chosen project has the Team's code, so it was the one the list suggested first.
	suggested := target != nil && crewReposOverlap(crewFolderRepos(target.Folder), repos)
	if input.Folder != "" && (target == nil || shared != nil) {
		if _, err := crewTeamJoinFolderOK(input.Folder, shared); err != nil {
			if target != nil {
				err = fmt.Errorf("%s: %s", target.Name, err)
			}
			log.Printf("[TEAM_JOIN] request_id=%s project=%s person=%s event=join_refused mode=%s reason=invalid_folder", crewTeamJoinRequestID(r.Context()), project, claims.UserID, mode)
			externalError(w, 400, "invalid_folder", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".")
			return
		}
	}
	key := crewTeamJoinKey(c.ID, project)
	kind := "new"
	if target != nil {
		kind = "existing"
	}
	event := "new_folder"
	if target != nil {
		event = "existing_chosen"
	} else if !input.New {
		event = "folder_chosen"
	}
	log.Printf("[TEAM_JOIN] request_id=%s project=%s person=%s event=%s target=%s local_project=%s mode=%s suggested=%t", crewTeamJoinRequestID(r.Context()), project, claims.UserID, event, kind, input.LocalProject, mode, suggested)
	crewTeamJoining.Store(key, true)
	defer crewTeamJoining.Delete(key)
	var team crewTeam
	if err = crewTeamRemoteJSON(r.Context(), claims.UserID, c, http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/invite", map[string]bool{"accept": true}, &team); err != nil &&
		// Already a member (they accepted on the web): Add to my Mac moves their working copy here.
		crewTeamRemoteJSON(r.Context(), claims.UserID, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &team) != nil {
		externalError(w, 409, "invite_failed", err.Error())
		return
	}
	out := map[string]any{"team": team}
	// Every member gets the shared folder once the owner has chosen one (owner, 5 Nov).
	if team.Folder.ID != "" {
		folder := input.Folder
		if folder == "" {
			if folder, err = crewTeamDefaultJoinFolder(team.Name); err != nil {
				externalError(w, 409, "folder_unavailable", err.Error())
				return
			}
		}
		folder, err = crewTeamJoinFolderOK(folder, &team.Folder)
		if err != nil {
			externalError(w, 400, "invalid_folder", "Joined the team, but "+err.Error()+". Pick another folder in the team's Sync view.")
			return
		}
		dir, err := crewTeamLocalDir(claims.UserID, c, project, team.Folder.ID)
		if err == nil {
			err = os.MkdirAll(dir, 0o700)
		}
		if err == nil {
			b := crewTeamLocal{SkillRoot: filepath.Join(folder, ".agentworks", "skills"), FolderID: team.Folder.ID, Connection: c.ID, Project: project, RemoteUser: c.User.ID, Client: uuid.NewString(),
				Root: folder, Status: "pending", Mounted: true}
			if target != nil {
				// Only the Team's shared folders and skills sync; the project's own files stay on this Mac.
				b.SkillRoot, b.LocalProject, b.ProtectPrivate = target.skillRoot, target.ProjectID, true
			}
			if err == nil {
				err = b.reconcileMounts(team.Folder)
			}
			if err == nil {
				err = saveCrewTeamLocal(dir, b)
			}
		}
		if err != nil {
			externalError(w, 500, "folder_unavailable", "Joined the team, but its folder could not be set up on this Mac: "+err.Error())
			return
		}
		out["folder"] = folder
	}
	// One working copy (owner, 5 Nov): after Add to my Mac this member's agents in this Crew work on this Mac.
	folder, _ := out["folder"].(string)
	backup := ""
	if target != nil {
		if backup, err = backupCrewTeamJoinInstructions(target.Folder, target.ProjectID, target.chatInstructions); err != nil {
			externalError(w, 500, "backup_failed", "Joined the team, but your chat instructions could not be backed up, so the project was not linked: "+err.Error())
			return
		}
	}
	local, moveNotice, err := api.addCrewTeamToMacChosenWithNotice(r.Context(), claims, c, project, team, folder, target)
	if err != nil {
		log.Printf("[CREW_TEAM_LOCAL] project=%s event=member_copy_failed place=mac machine_kind=%s reason=%q", project, currentMachineKind(), err)
		externalError(w, 409, "mac_copy_failed", "Joined the team, but its project could not be set up on "+machineLabel+": "+err.Error())
		return
	}
	out["project_id"], out["where"] = local, "mac"
	out["notice"] = crewTeamJoinedNotice(team.Name, folder)
	if target != nil {
		out["notice"] = crewTeamLinkedNotice(target.Name, team.Name, len(target.agents), backup)
	}
	if moveNotice != "" {
		out["move_notice"] = moveNotice
	}
	log.Printf("[TEAM_JOIN] request_id=%s project=%s person=%s local_project=%s event=joined mode=%s suggested=%t place=mac machine_kind=%s", crewTeamJoinRequestID(r.Context()), project, claims.UserID, local, mode, suggested, currentMachineKind())
	log.Printf("[CREW_TEAM_LOCAL] project=%s event=joined_on_mac folder_set=%t place=mac machine_kind=%s", project, out["folder"] != nil, currentMachineKind())
	go api.crewTeamJoinSetup(r.Context(), claims, c, project, team.Name, local, false)
	externalJSON(w, out)
}

func crewTeamJoinMoveNotice(ctx context.Context, user string, c desktopConnection, project, fallbackTeamName string) string {
	var team crewTeam
	if err := crewTeamRemoteJSON(ctx, user, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &team); err != nil {
		return ""
	}
	if team.Where != "mac" {
		return ""
	}
	if local := crewTeamMemberCopy(project); local != "" {
		if b, err := crewroot.ReadSync(local); err == nil && b != nil && b.Editing == "local" {
			return ""
		}
	}
	prevMachine := sanitizeMachineName(team.MachineName)
	if prevMachine == "" {
		if isLinuxMachineKind(team.MachineKind) {
			prevMachine = "your other machine"
		} else {
			prevMachine = "your Mac"
		}
	}
	return crewTeamMoveNotice(firstNonEmptyTrimmed(team.Name, fallbackTeamName), desktopMacDisplayName(), prevMachine)
}

// crewTeamJoinMode names the person's choice in the join logs: one-tap Join makes a new folder, or the Team joins a
// project they already have (also when a chosen folder turns out to be one); "folder" is a chosen empty folder.
func crewTeamJoinMode(input crewTeamJoinChoice) string {
	switch {
	case input.LocalProject != "":
		return "existing_project"
	case input.New:
		return "new_folder"
	}
	return "folder"
}

// Both the screen and the chat submit the same choice to the join handler: where the shared folder goes.
type crewTeamJoinChoice struct {
	Folder string `json:"folder"`
	// New makes the Team's project in ~/AgentWorks/<Team> (the "New folder" choice).
	New bool `json:"new,omitempty"`
	// LocalProject links a project already on this Mac instead of making a new one (#5277).
	LocalProject string `json:"local_project,omitempty"`
}

func crewTeamLinkedNotice(project, team string, agents int, backup string) string {
	line := fmt.Sprintf("%s is now in the Team %s. The Team's shared folders sync into it; your other files stay on %s.", project, team, machineDisplayLabel(currentMachineKind(), desktopMacDisplayName()))
	if agents > 0 {
		line += fmt.Sprintf(" Your %d existing agents stay Only me until you share them.", agents)
	}
	if backup != "" {
		line += fmt.Sprintf(" The Team's chat instructions replace this project's; yours are saved in %q.", backup)
	}
	return line
}
