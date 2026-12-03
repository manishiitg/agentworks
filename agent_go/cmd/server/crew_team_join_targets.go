package server

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Accepting a Team invite into a project already on this Mac (owner, 1 Dec, #5277): people often work in a project
// before a Team exists, then get invited. Join still makes the Team's own project; "Use my project" links one of the
// person's projects instead. The Team's shared folders sync into its folder (everything else stays private), and its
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

// crewTeamJoinTargets lists the person's projects on this Mac for "Use my project", ones already in a Team or online
// included with the reason they can't be used.
func (api *StreamingAPI) crewTeamJoinTargets(ctx context.Context, claims *UserClaims, team string) ([]crewTeamJoinTarget, error) {
	records, err := defaultProjectOwners().All()
	if err != nil {
		return nil, err
	}
	out := []crewTeamJoinTarget{}
	for _, record := range records {
		if record.Product != crewProfileID || record.OwnerID != claims.UserID || strings.TrimSpace(record.ProjectID) == "" {
			continue
		}
		target, err := api.crewTeamJoinTarget(ctx, claims, record.ProjectID)
		if err != nil {
			log.Printf("[TEAM_JOIN] local_project=%s event=target_skipped reason=%q", record.ProjectID, err)
			continue
		}
		if target.CanJoin {
			target.Use = "Use " + target.Name
			target.Confirm = fmt.Sprintf("Use %s for the Team %s? The Team's shared folders sync into %s; your other files stay on this Mac.", target.Name, firstNonEmptyTrimmed(team, "this Team"), target.Folder)
			if target.AgentCount > 0 {
				target.Confirm += fmt.Sprintf(" Your %d agents stay Only me until you share them.", target.AgentCount)
			}
			if strings.TrimSpace(target.chatInstructions) != "" {
				target.Confirm += " The Team's chat instructions replace this project's; yours are kept in a backup file."
			}
		}
		out = append(out, target)
	}
	slices.SortFunc(out, func(a, b crewTeamJoinTarget) int {
		if a.CanJoin != b.CanJoin {
			if a.CanJoin {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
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
