package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Accepting a Team invite into a project already on this Mac (owner, 1 Dec, #5277): people often work in a project
// before a Team exists, then get invited. Since 7 Dec the invite asks where the Team lives: "Choose a folder…" on one
// of the person's projects links that project instead of making the Team's own. The Team's shared folders sync into its folder (everything else stays private), and its
// existing agents start Only me, because their chats were never meant for the Team.

// crewTeamJoinAgent is one of the linked project's existing agents, saved Only me on the Team.
type crewTeamJoinAgent struct {
	Tab  string `json:"tab"`
	Name string `json:"name"`
}

type crewTeamJoinTarget struct {
	ProjectID        string `json:"project_id"`
	Name             string `json:"name"`
	Folder           string `json:"folder,omitempty"`
	AgentCount       int    `json:"agent_count"`
	CanJoin          bool   `json:"can_join"`
	Reason           string `json:"reason,omitempty"`
	Confirm          string `json:"confirm,omitempty"`
	Use              string `json:"use,omitempty"`
	agents           []crewTeamJoinAgent
	skillRoot        string
	chatInstructions string
}

// crewTeamJoinTarget is the same check for the list and right before linking: the saved Team and online state on
// this Mac decide, not the picker.
func (api *StreamingAPI) crewTeamJoinTarget(ctx context.Context, claims *UserClaims, project string) (crewTeamJoinTarget, error) {
	out := crewTeamJoinTarget{ProjectID: project}
	if !IsLocalMode() || ownerOfCrewProjectID(project) != claims.UserID {
		return out, fmt.Errorf("Choose one of your own projects on this Mac.")
	}
	_, manifest, ok := api.resolveExternalWorkspace(ctx, claims, project)
	if !ok {
		return out, fmt.Errorf("This project could not be opened. Pick another project.")
	}
	out.Name = firstNonEmptyTrimmed(manifest.Title, manifest.Label, project)
	out.chatInstructions = manifest.ChatInstructions
	roots, err := api.crewSyncRoots(ctx, claims, project)
	if err != nil {
		return out, err
	}
	out.Folder, out.skillRoot = roots.Files, filepath.Join(roots.Resources, "skills")
	state := readCrewTeamState(project)
	team, err := readCrewTeam(project)
	if err != nil && !os.IsNotExist(err) {
		return out, fmt.Errorf("This project's Team settings could not be checked.")
	}
	switch binding, err := crewroot.ReadSync(project); {
	case err != nil:
		return out, fmt.Errorf("This project's online setup could not be checked.")
	case state.TeamOn || state.MemberOf != "" || team.On:
		out.Reason = "Already in a Team"
	case binding != nil:
		out.Reason = "Already online. Turn Run online off for it first."
	}
	tabs, main, err := api.macCrewAgents(ctx, claims, project)
	if err != nil {
		return out, err
	}
	if main.ConversationKey != "" && main.CanWrite {
		out.agents = append(out.agents, crewTeamJoinAgent{Tab: macDefaultTab, Name: firstNonEmptyTrimmed(main.Name, "Main")})
	}
	for _, tab := range tabs {
		if _, id, ok := strings.Cut(tab.ConversationKey, codeChatSideMarker); ok {
			out.agents = append(out.agents, crewTeamJoinAgent{Tab: id, Name: tab.Name})
		}
	}
	out.AgentCount, out.CanJoin = len(out.agents), out.Reason == ""
	return out, nil
}

// crewTeamJoinProjectAt finds the person's own project whose folder is exactly the chosen folder (owner, 7 Dec:
// "Choose a folder…" links a project that is already there, otherwise the Team's project is made there).
func (api *StreamingAPI) crewTeamJoinProjectAt(ctx context.Context, claims *UserClaims, folder string) string {
	if !IsLocalMode() || !filepath.IsAbs(folder) {
		return ""
	}
	want := crewTeamSameFolderKey(folder)
	records, err := defaultProjectOwners().All()
	if err != nil {
		log.Printf("[TEAM_JOIN] event=folder_project_lookup_failed reason=%q", err)
		return ""
	}
	for _, record := range records {
		if record.Product != crewProfileID || record.OwnerID != claims.UserID || strings.TrimSpace(record.ProjectID) == "" {
			continue
		}
		roots, err := api.crewSyncRoots(ctx, claims, record.ProjectID)
		if err == nil && roots.Files != "" && crewTeamSameFolderKey(roots.Files) == want {
			return record.ProjectID
		}
	}
	return ""
}

func crewTeamSameFolderKey(folder string) string {
	folder = filepath.Clean(folder)
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		folder = real
	}
	return folder
}

// previewCrewTeamJoinFolder answers what joining into a chosen folder will do, before the invite is accepted: link the
// project already there, or make the Team's project there. A folder that can't take the Team is refused in plain
// words and the invite stays open.
func (api *StreamingAPI) previewCrewTeamJoinFolder(w http.ResponseWriter, r *http.Request, claims *UserClaims, connectionID, project, folder string) {
	team := firstNonEmptyTrimmed(r.URL.Query().Get("name"), "this Team")
	refuse := func(code, reason, message string) {
		log.Printf("[TEAM_JOIN] project=%s event=folder_preview_refused reason=%s", project, reason)
		externalError(w, 400, code, message)
	}
	machineLabel := machineDisplayLabel(currentMachineKind(), desktopMacDisplayName())
	if !filepath.IsAbs(folder) {
		refuse("invalid_folder", "not_absolute", "Choose a folder on "+machineLabel+".")
		return
	}
	c, err := desktopConnectionFor(claims.UserID, connectionID)
	if err != nil {
		externalError(w, 409, "team_connection_required", err.Error())
		return
	}
	shared := crewTeamJoinShared(r, claims.UserID, c, project)
	moveNotice := crewTeamJoinMoveNotice(r.Context(), claims.UserID, c, project, team)
	if local := api.crewTeamJoinProjectAt(r.Context(), claims, folder); local != "" {
		target, err := api.crewTeamJoinTarget(r.Context(), claims, local)
		if err == nil && !target.CanJoin {
			err = fmt.Errorf("%s: %s", target.Name, target.Reason)
		}
		if err == nil {
			if copy := crewTeamMemberCopy(project); copy != "" && copy != local {
				err = fmt.Errorf("This Team already has a project on %s. Open that project instead", machineLabel)
			}
		}
		if err == nil && shared != nil {
			if _, err = crewTeamJoinFolderOK(target.Folder, shared); err != nil {
				err = fmt.Errorf("%s: %s", target.Name, err)
			}
		}
		if err != nil {
			refuse("invalid_project", "project_cannot_join", strings.TrimSuffix(err.Error(), ".")+".")
			return
		}
		confirm := fmt.Sprintf("%s joins the Team %s. The Team's shared folders sync into it; your other files stay on %s.", target.Name, team, machineLabel)
		if target.AgentCount > 0 {
			confirm += fmt.Sprintf(" Your %d agents stay Private until you share them.", target.AgentCount)
		}
		if strings.TrimSpace(target.chatInstructions) != "" {
			confirm += " The Team's chat instructions replace this project's; yours are kept in a backup file."
		}
		log.Printf("[TEAM_JOIN] project=%s local_project=%s event=folder_preview kind=link agents=%d place=mac machine_kind=%s", project, local, target.AgentCount, currentMachineKind())
		reply := map[string]any{"kind": "link", "folder": target.Folder, "project_id": local, "name": target.Name, "confirm": confirm, "use": "Join with this project"}
		if moveNotice != "" {
			reply["move_notice"] = moveNotice
		}
		externalJSON(w, reply)
		return
	}
	// Only check a folder that exists: the preview must not make one.
	if info, err := os.Stat(folder); err == nil && info.IsDir() {
		if _, err := crewTeamJoinFolderOK(folder, shared); err != nil {
			refuse("invalid_folder", "folder_cannot_join", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".")
			return
		}
	}
	log.Printf("[TEAM_JOIN] project=%s event=folder_preview kind=new place=mac machine_kind=%s", project, currentMachineKind())
	reply := map[string]any{"kind": "new", "folder": filepath.Clean(folder), "confirm": fmt.Sprintf("The Team's project %s is made in this folder. Files already there stay as they are.", team), "use": "Join here"}
	if moveNotice != "" {
		reply["move_notice"] = moveNotice
	}
	externalJSON(w, reply)
}

// backupCrewTeamJoinInstructions keeps the linked project's own chat instructions as a file in its folder: the Team's
// setup replaces them on the first sync.
func backupCrewTeamJoinInstructions(root, project, chatInstructions string) (string, error) {
	if strings.TrimSpace(chatInstructions) == "" {
		return "", nil
	}
	for n := 1; n < 100; n++ {
		name := "CHAT_INSTRUCTIONS (before team).md"
		if n > 1 {
			name = fmt.Sprintf("CHAT_INSTRUCTIONS (before team %d).md", n)
		}
		f, err := os.OpenFile(filepath.Join(root, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(chatInstructions)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			log.Printf("[TEAM_JOIN] local_project=%s event=instructions_backup_saved", project)
		}
		return name, err
	}
	return "", fmt.Errorf("too many instruction backups in this folder")
}
