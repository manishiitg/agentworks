package server

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectinstructions"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// "Shared agents on your Team" (#8197, owner 15 Dec 10:39): the last part of every Crew agent's instructions lists
// the Team's agents with "Let the Team ask it" on, so an agent knows whom it may ask. Paired and private chats are
// never listed, nor the agent itself. Built from saved settings only and sorted by name, so the text, and with it the
// cached prompt prefix, changes only when an agent is shared or unshared or its purpose is edited.

const sharedAgentsPromptMax = 15

// crewTeamSharedAgent is one shared agent as the prompt names it. The server sends the list with a Team read
// (viewLedger), since a Mac has no Team record or people directory of its own.
type crewTeamSharedAgent struct {
	ID      string `json:"id"`
	OwnerID string `json:"owner_id"`
	Name    string `json:"name"`
	Owner   string `json:"owner,omitempty"`
	Purpose string `json:"purpose,omitempty"`
}

// crewTeamSharedAgents are the Team's current agents with Share on, sorted by name, then owner, then ID.
func crewTeamSharedAgents(t crewTeam) []crewTeamSharedAgent {
	if !t.On {
		return nil
	}
	var out []crewTeamSharedAgent
	var labels map[string]string
	for id, a := range t.Agents {
		a = t.withProjectRecord(a)
		owner := a.OwnerID
		if _, isProject := crewTeamMemberProjectID(owner); isProject {
			owner = crewTeamProjectMaker(owner) // the bare project identity owns no agent
			if owner == "" {
				continue
			}
		}
		if !a.Shared || !crewTeamMemberCurrent(t, a.OwnerID) {
			continue
		}
		if labels == nil {
			labels = crewTeamPersonLabels(t)
		}
		name := firstNonEmptyTrimmed(a.Name, a.Tab)
		label := labels[owner]
		if label == "" || label == "unknown" {
			label = crewPersonShortName(owner)
		}
		if label == "unknown" {
			label = ""
		}
		out = append(out, crewTeamSharedAgent{ID: id, OwnerID: a.OwnerID, Name: name, Owner: label, Purpose: strings.TrimSpace(a.Purpose)})
	}
	slices.SortFunc(out, func(x, y crewTeamSharedAgent) int {
		if c := strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
			return c
		}
		if c := strings.Compare(x.Owner, y.Owner); c != 0 {
			return c
		}
		return strings.Compare(x.ID, y.ID)
	})
	return out
}

// sharedAgentsPromptSection is the prompt text for agents, leaving out the IDs in self. Empty when none is left.
func sharedAgentsPromptSection(agents []crewTeamSharedAgent, self map[string]bool) (string, int) {
	var lines []string
	for _, a := range agents {
		if self[a.ID] || a.Name == "" {
			continue
		}
		line := "- " + promptLine(a.Name)
		if a.Owner != "" {
			line += " (" + promptLine(a.Owner) + ")"
		}
		if a.Purpose != "" {
			line += ": " + promptLine(a.Purpose)
		}
		lines = append(lines, line)
	}
	count := len(lines)
	if count == 0 {
		return "", 0
	}
	if count > sharedAgentsPromptMax {
		lines = append(lines[:sharedAgentsPromptMax], fmt.Sprintf("and %d more: search by topic", count-sharedAgentsPromptMax))
	}
	return "## Shared agents on your Team\nAsk one of these only when the work needs what it knows.\n" + strings.Join(lines, "\n"), count
}

func promptLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// sharedAgentsForChat is the section for the Crew chat chatKey of owner: from the Team record on the server, or from
// the Team read a Mac caches from its server. ""/"" when the chat is in no Team or the Team can't be read now.
func sharedAgentsForChat(ctx context.Context, owner, chatKey string) (section, key string) {
	project := crewResourceProjectID(chatKey)
	if project == "" {
		return "", ""
	}
	var agents []crewTeamSharedAgent
	self := map[string]bool{}
	team := ""
	if IsLocalMode() {
		b, err := crewroot.ReadSync(project)
		if err != nil || b == nil || b.Side != "local" || b.PeerProjectID == "" {
			return "", ""
		}
		c, err := desktopConnectionFor(owner, b.ConnectionID)
		if err != nil {
			return "", ""
		}
		status, _, err := cachedDesktopTeamStatus(ctx, owner, c, b.PeerProjectID)
		if err != nil {
			return "", ""
		}
		t := status.team
		team, agents = t.ProjectID, t.SharedAgents
		// The read carries only the caller's own agents: the one in this chat is this agent.
		tab := macDefaultTab
		if _, side, ok := strings.Cut(chatKey, codeChatSideMarker); ok {
			tab = side
		}
		for id, a := range t.Agents {
			if a.ChatKey == chatKey || a.Tab == tab || macSharedAgentChatKey(project, a.Tab) == chatKey {
				self[id] = true
			}
		}
	} else {
		t, ok := readCrewServerTeamCached(project)
		if !ok || !t.On {
			joined := crewTeamsJoinedBy(project)
			if len(joined) == 0 {
				return "", ""
			}
			t = joined[0]
		}
		team, agents = t.ProjectID, crewTeamSharedAgents(t)
		for id, a := range t.Agents {
			if a.ChatKey == chatKey {
				self[id] = true
			}
		}
	}
	section, count := sharedAgentsPromptSection(agents, self)
	if section != "" {
		key = projectinstructions.Key(section)
	}
	short := key
	if len(short) > 12 {
		short = short[:12]
	}
	logOnChangeEvery("shared_agents_prompt|"+chatKey, logOnChangeSteady,
		"[CREW_TEAM] event=shared_agents_prompt project=%s team=%s agent=%s count=%d key=%s changed=true", project, team, chatKey, count, short)
	return section, key
}
