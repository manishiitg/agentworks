package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A project on an SSH machine is linked to the person's Mac project, whose Team lives on their company's server. The
// machine keeps only the link, so the Mac tells it which Team that is (#7028): an agent there then reads the same Team
// as the person's agents on the Mac. The company's server still decides what the person may see.

// linkedMachineTeam is the Team of the Mac project a machine project is linked to; an empty ID means it has none.
type linkedMachineTeam struct {
	ID     string `json:"id"`
	Server string `json:"server"`
}

// linkedMachineTeamOf is this Mac project's Team, as its linked machines should know it.
func linkedMachineTeamOf(owner, project string) (linkedMachineTeam, error) {
	b, err := crewroot.ReadSync(project)
	if err != nil || b == nil || b.Side != "local" {
		return linkedMachineTeam{}, err
	}
	c, err := desktopConnectionFor(owner, b.ConnectionID)
	if err != nil {
		return linkedMachineTeam{}, err
	}
	return linkedMachineTeam{ID: b.PeerProjectID, Server: c.Server}, nil
}

// linkMachineBack saves this Mac project on the machine's project: the link's other side, with the project's Team.
func linkMachineBack(ctx context.Context, owner string, machine desktopConnection, sourceProject, sourceWorkspace, machineProject string) error {
	device := desktopMachineID()
	if device == "" || strings.TrimSpace(sourceProject) == "" {
		return errors.New("this computer has no machine ID")
	}
	body := map[string]any{
		"workspace_path":        formatLinkedMachineTarget(linkedMachineSideDevice, device, sourceProject),
		"machine_name":          desktopMachineDisplayName(),
		"project_name":          readProjectDisplayName(ctx, sourceWorkspace, sourceProject),
		"remote_workspace_path": canonicalCrewWorkspaceRoot(sourceWorkspace),
		"merge_agents":          true,
		"skip_link_back":        true,
	}
	// A Team that can't be read now leaves what the machine already knows.
	if team, err := linkedMachineTeamOf(owner, sourceProject); err == nil {
		body["team"] = team
	} else {
		log.Printf("[CREW_LINK] event=machine_team_unknown conn=%s target_project=%s source_project=%s reason=%q", machine.ID, machineProject, sourceProject, err)
	}
	bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return crewTeamRemoteJSON(bounded, owner, machine, http.MethodPost, "/api/crews/"+url.PathEscape(machineProject)+"/linked-projects", body, nil)
}

var linkedMachineTeamsSent sync.Map // Mac project and machine project -> linkedMachineTeam

// tellMachineItsTeam sends a linked machine project its Mac project's Team once after the app starts, and again when
// the Team changes.
func tellMachineItsTeam(ctx context.Context, owner, project string, link savedLinkedMachineProject, machine desktopConnection) {
	if !link.LinkedBack {
		return
	}
	team, err := linkedMachineTeamOf(owner, project)
	if err != nil {
		return
	}
	key := project + "|" + link.reachKey()
	if sent, ok := linkedMachineTeamsSent.Load(key); ok && sent == team {
		return
	}
	if err = linkMachineBack(ctx, owner, machine, project, crewProjectRootByID(project), link.ProjectID); err != nil {
		logOnChange("machine_team|"+key, "[CREW_LINK] event=machine_team_not_sent source_project=%s target_project=%s team=%s reason=%q", project, link.ProjectID, team.ID, err)
		return
	}
	linkedMachineTeamsSent.Store(key, team)
	logOnChange("machine_team|"+key, "[CREW_LINK] event=machine_team_sent source_project=%s target_project=%s team=%s", project, link.ProjectID, team.ID)
}

// machineProjectTeam is the Team of the Mac project this machine's project is linked to, and this machine's own
// sign-in to that Team's server. An empty Team means it is linked to none.
func machineProjectTeam(ctx context.Context, owner, project, workspace string) (string, desktopConnection, error) {
	links, err := readSavedLinkedMachineProjects(ctx, workspace)
	if err != nil {
		return "", desktopConnection{}, err
	}
	team := linkedMachineTeam{}
	for _, link := range links {
		if link.Side != linkedMachineSideDevice || link.Team == nil || link.Team.ID == "" {
			continue
		}
		if team.ID != "" && team.ID != link.Team.ID {
			log.Printf("[TEAM_SYNC] project=%s event=machine_team_refused reason=several_teams", project)
			return "", desktopConnection{}, fmt.Errorf("This project is linked to more than one Team. Pass project with the Team's ID from status")
		}
		team = *link.Team
	}
	if team.ID == "" {
		logOnChange("machine_project_team|"+project, "[TEAM_SYNC] project=%s event=machine_team_none links=%d", project, len(links))
		return "", desktopConnection{}, nil
	}
	connections, err := readDesktopConnections(owner)
	if err != nil {
		return "", desktopConnection{}, err
	}
	for _, c := range connections {
		if strings.EqualFold(strings.TrimRight(c.Server, "/"), strings.TrimRight(team.Server, "/")) {
			logOnChange("machine_project_team|"+project, "[TEAM_SYNC] project=%s event=machine_team team=%s connection=%s", project, team.ID, c.ID)
			return team.ID, c, nil
		}
	}
	log.Printf("[TEAM_SYNC] project=%s event=machine_team_refused team=%s reason=not_signed_in", project, team.ID)
	return "", desktopConnection{}, fmt.Errorf("This project's Team is on %s. Connect this machine to it in Connected servers, then try again", team.Server)
}
