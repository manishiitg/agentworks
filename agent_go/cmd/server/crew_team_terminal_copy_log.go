package server

import (
	"fmt"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"log"
)

// Use the Crew's saved source Mac, never this caller's other computer. This
// guidance is returned only after the ordinary Crew/attachment admission, and
// only to the Team's owner joining from a chat that is not on that Mac (#6242).
func crewTerminalCopyUnavailable(team crewTeam) string {
	name := firstNonEmptyTrimmed(team.Name, "this project")
	kind, host := crewMachineForProject(team.ProjectID)
	if isLinuxMachineKind(kind) {
		if host != "" {
			return fmt.Sprintf("You own %s and it lives on %s. Start this chat on %s, or sign in as another Team member.", name, host, host)
		}
		return fmt.Sprintf("You own %s and it lives on your Linux machine. Start this chat there, or sign in as another Team member.", name)
	}
	if binding, err := crewroot.ReadSync(team.ProjectID); err == nil && binding != nil && binding.MacName != "" {
		return fmt.Sprintf("You own %s and it lives on %s. Start this chat on that Mac, or sign this Mac in as another Team member.", name, binding.MacName)
	}
	return fmt.Sprintf("You own %s and it lives on another Mac. Start this chat on that Mac, or sign this Mac in as another Team member.", name)
}

// Fixed reason codes only: no local path, payload, journal text or error body.
func logCrewTerminalCopyRequest(project, request, outcome, reason string) {
	if !crewTeamIdentifier.MatchString(project) {
		project = ""
	}
	if !crewTeamIdentifier.MatchString(request) {
		request = ""
	}
	log.Printf("[TEAM_TERMINAL_AGENT] event=copy_request project=%s request=%s outcome=%s reason=%s", project, request, outcome, reason)
}
