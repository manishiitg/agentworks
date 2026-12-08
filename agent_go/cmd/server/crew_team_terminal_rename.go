package server

import (
	"log"
	"os"
	"path/filepath"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// crewTeamTerminalFollowNamed keeps one Team row per native chat (#6242). agentworks attach NEW-NAME renames the
// chat's named agent in place (owner, 8 Dec), so its row stays bound and only shows the new name. A row moves to
// another named agent only when the chat comes back as a new one (after agentworks detach removed the old agent).
// Same person, same provider and native session only: a row never moves between people or chats, and its sharing
// choices stay as they were.
//
// source is auto when the CLI chose the name (automatic reconnect, bare attach). The server keeps such a chat on the
// name it already has (sessionAgentName), so an automatic attach that still moves a row is logged with its reason.
func crewTeamTerminalFollowNamed(named namedMessageAgent, source string) {
	if named.Hosted != nil || named.Attachment == nil || named.Attachment.SessionID == "" || (named.Attachment.Provider != "claude" && named.Attachment.Provider != "codex") {
		return
	}
	root, err := crewroot.StateRoot()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		return
	}
	session, provider := named.Attachment.SessionID, named.Attachment.Provider
	name := firstNonEmptyTrimmed(named.Label, named.Name)
	type hit struct {
		project, id, from string
		bound             bool
	}
	var hits []hit
	bound, moved := 0, 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, err := readCrewTeam(entry.Name())
		if err != nil {
			continue
		}
		for _, row := range t.Agents {
			if row.Kind != "terminal" || row.Terminal == nil || row.OwnerID != named.UserID {
				continue
			}
			if row.Terminal.NamedAgentID == named.ID {
				bound++
				if row.Name != name {
					hits = append(hits, hit{project: t.ProjectID, id: row.ID, from: row.Name, bound: true})
				}
			} else if row.ChatKey == session && row.Terminal.Provider == provider {
				moved++
				hits = append(hits, hit{project: t.ProjectID, id: row.ID, from: row.Name})
			}
		}
	}
	for _, h := range hits {
		if !h.bound && (bound > 0 || moved > 1) {
			// The new name already has its own Team row, or the chat is listed twice: moving would give one named
			// agent two rows. The person leaves the extra one.
			log.Printf("[TEAM_TERMINAL_AGENT] project=%s agent=%s session=%s event=rename_skipped reason=already_joined named_agent=%s", h.project, h.id, session, named.ID)
			continue
		}
		err := updateCrewTeamRegisteredAgent(h.project, named.UserID, h.id, func(row *crewTeamRegisteredAgent) {
			if row.Terminal == nil {
				return
			}
			if row.Terminal.NamedAgentID != named.ID {
				if row.ChatKey != session || row.Terminal.Provider != provider {
					return
				}
				row.Terminal.NamedAgentID, row.Terminal.AttachmentID = named.ID, named.Attachment.ID
			}
			row.Name = name
		})
		outcome := "updated"
		if err != nil {
			outcome = "failed"
		}
		reason := ""
		if source == "auto" && !h.bound {
			reason = " reason=no_current_name_for_chat" // the chat's earlier name no longer holds it (detached or replaced)
		}
		log.Printf("[TEAM_TERMINAL_AGENT] project=%s agent=%s session=%s event=renamed from=%q to=%q named_agent=%s rebound=%t source=%s outcome=%s%s", h.project, h.id, session, h.from, name, named.ID, !h.bound, source, outcome, reason)
	}
}

// supersededSessionAgents are a person's earlier records for a native chat that now runs under another one (#6242):
// renames before 8 Dec made a new record per name, and those older records still point at the same chat. The
// directory lists the chat once, under its current name (online first, then the most recently online). Display only.
func supersededSessionAgents(agents []namedMessageAgent, userID string) map[string]bool {
	current := map[string]namedMessageAgent{}
	out := map[string]bool{}
	for _, a := range agents {
		if a.UserID != userID || a.Hosted != nil || a.Attachment == nil || a.Attachment.SessionID == "" || a.Attachment.DeliveryRoute == appAgentDeliveryRoute {
			continue
		}
		key := a.Attachment.Provider + "\x00" + a.Attachment.SessionID
		previous, seen := current[key]
		if !seen {
			current[key] = a
			continue
		}
		if on, previousOn := namedAgentOnline(a), namedAgentOnline(previous); on && !previousOn || on == previousOn && a.LastOnlineAt.After(previous.LastOnlineAt) {
			out[previous.ID] = true
			current[key] = a
		} else {
			out[a.ID] = true
		}
	}
	for id := range out {
		logOnChange("directory_superseded|"+userID+"|"+id, "[AGENT_DIRECTORY] event=superseded_name account=%s agent=%s", userID, id)
	}
	return out
}

// crewTeamTerminalSameChat: a terminal row of the same native chat, whichever name it was joined under.
func crewTeamTerminalSameChat(row crewTeamRegisteredAgent, named namedMessageAgent) bool {
	return row.Kind == "terminal" && row.Terminal != nil && named.Attachment != nil && row.ChatKey == named.Attachment.SessionID && row.Terminal.Provider == named.Attachment.Provider
}
