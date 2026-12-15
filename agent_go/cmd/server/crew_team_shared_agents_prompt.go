package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// "Shared agents on your Team" (#8197, owner 15 Dec 10:39): the last part of every Crew agent's instructions lists
// the Team's agents with "Let the Team ask it" on, so an agent knows whom it may ask. Paired and private chats are
// never listed, nor the agent itself. Sorted by name, and fixed for a session (sharedAgentsForTurn).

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

// currentSharedAgents is the Team's shared agents for the Crew chat chatKey of owner, without the agent itself: from the
// Team record on the server, or from the Team read a Mac caches from its server. ok=false when the chat is in no Team
// or the Team can't be read now.
func currentSharedAgents(ctx context.Context, owner, chatKey string) (agents []crewTeamSharedAgent, team string, ok bool) {
	project := crewResourceProjectID(chatKey)
	if project == "" {
		return nil, "", false
	}
	var all []crewTeamSharedAgent
	self := map[string]bool{}
	if IsLocalMode() {
		b, err := crewroot.ReadSync(project)
		if err != nil || b == nil || b.Side != "local" || b.PeerProjectID == "" {
			return nil, "", false
		}
		c, err := desktopConnectionFor(owner, b.ConnectionID)
		if err != nil {
			return nil, "", false
		}
		status, _, err := cachedDesktopTeamStatus(ctx, owner, c, b.PeerProjectID)
		if err != nil {
			return nil, "", false
		}
		t := status.team
		team, all = t.ProjectID, t.SharedAgents
		// The read carries only the caller's own agents: the one in this chat is this agent.
		tab := macDefaultTab
		if _, side, found := strings.Cut(chatKey, codeChatSideMarker); found {
			tab = side
		}
		for id, a := range t.Agents {
			if a.ChatKey == chatKey || a.Tab == tab || macSharedAgentChatKey(project, a.Tab) == chatKey {
				self[id] = true
			}
		}
	} else {
		t, found := readCrewServerTeamCached(project)
		if !found || !t.On {
			joined := crewTeamsJoinedBy(project)
			if len(joined) == 0 {
				return nil, "", false
			}
			t = joined[0]
		}
		team, all = t.ProjectID, crewTeamSharedAgents(t)
		for id, a := range t.Agents {
			if a.ChatKey == chatKey {
				self[id] = true
			}
		}
	}
	for _, a := range all {
		if !self[a.ID] && a.Name != "" {
			agents = append(agents, a)
		}
	}
	return agents, team, true
}

// The list is part of the system prompt, so it never changes inside a session (owner, 15 Dec: keep running agents'
// prompt cache). A session takes it once when it starts (again after its coding CLI restarts); a share, unshare or
// purpose edit during the session reaches the agent once, as a "Team update" line in its next turn's context. The
// snapshot and what the agent was told are kept per session on disk, so a server restart tells nothing twice.
type sharedAgentsSession struct {
	Prompt []crewTeamSharedAgent `json:"prompt"`
	Seen   []crewTeamSharedAgent `json:"seen"`
}

var sharedAgentsSessionLocks sync.Map

func sharedAgentsSessionFile(sessionID string) (string, error) {
	state, err := crewroot.StateRoot()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(sessionID))
	return filepath.Join(state, "shared-agents-seen", hex.EncodeToString(sum[:16])+".json"), nil
}

// forgetSharedAgentsSession makes the session's next turn take a fresh list (its coding CLI starts again).
func forgetSharedAgentsSession(sessionID string) {
	if file, err := sharedAgentsSessionFile(sessionID); err == nil && sessionID != "" {
		_ = os.Remove(file)
	}
}

// sharedAgentsUpdateLines are what changed between what the agent was told and now, one line each.
func sharedAgentsUpdateLines(seen, now []crewTeamSharedAgent) (lines []string, added, removed int) {
	label := func(a crewTeamSharedAgent) string {
		if a.Owner != "" {
			return promptLine(a.Name) + " (" + promptLine(a.Owner) + ")"
		}
		return promptLine(a.Name)
	}
	before := map[string]crewTeamSharedAgent{}
	for _, a := range seen {
		before[a.ID] = a
	}
	after := map[string]bool{}
	for _, a := range now {
		after[a.ID] = true
		old, known := before[a.ID]
		switch {
		case !known:
			added++
			line := "Team update: " + label(a) + " is now shared"
			if a.Purpose != "" {
				line += ": " + promptLine(a.Purpose)
			}
			lines = append(lines, line+".")
		case old.Purpose != a.Purpose || old.Name != a.Name:
			lines = append(lines, "Team update: "+label(a)+" now helps with: "+promptLine(firstNonEmptyTrimmed(a.Purpose, "(no purpose yet)"))+".")
		}
	}
	for _, a := range seen {
		if !after[a.ID] {
			removed++
			lines = append(lines, "Team update: "+label(a)+" is no longer shared.")
		}
	}
	if len(lines) > 5 {
		lines = append(lines[:5], fmt.Sprintf("Team update: %d more changes to the shared agents; search by topic to find them.", len(lines)-5))
	}
	return lines, added, removed
}

// sharedAgentsForTurn is the session's fixed section and, when the Team's list changed since the agent was last told,
// one turn-context note with the changes.
func sharedAgentsForTurn(ctx context.Context, owner, chatKey, sessionID string) (section, note string) {
	now, team, ok := currentSharedAgents(ctx, owner, chatKey)
	project := crewResourceProjectID(chatKey)
	if sessionID == "" {
		section, _ = sharedAgentsPromptSection(now, nil)
		return section, ""
	}
	file, err := sharedAgentsSessionFile(sessionID)
	if err != nil {
		section, _ = sharedAgentsPromptSection(now, nil)
		return section, ""
	}
	lock, _ := sharedAgentsSessionLocks.LoadOrStore(sessionID, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	var saved sharedAgentsSession
	raw, readErr := os.ReadFile(file)
	known := readErr == nil && json.Unmarshal(raw, &saved) == nil
	switch {
	case !known && !ok:
		return "", ""
	case !known:
		saved = sharedAgentsSession{Prompt: now, Seen: now}
		section, count := sharedAgentsPromptSection(now, nil)
		log.Printf("[CREW_TEAM] event=shared_agents_prompt project=%s team=%s agent=%s session=%s count=%d", project, team, chatKey, sessionID, count)
		writeSharedAgentsSession(file, saved)
		return section, ""
	}
	section, _ = sharedAgentsPromptSection(saved.Prompt, nil)
	if !ok {
		return section, ""
	}
	lines, added, removed := sharedAgentsUpdateLines(saved.Seen, now)
	if len(lines) == 0 {
		return section, ""
	}
	saved.Seen = now
	writeSharedAgentsSession(file, saved)
	log.Printf("[CREW_TEAM] event=shared_agents_update project=%s team=%s agent=%s session=%s added=%d removed=%d lines=%d", project, team, chatKey, sessionID, added, removed, len(lines))
	return section, strings.Join(lines, "\n")
}

func writeSharedAgentsSession(file string, s sharedAgentsSession) {
	raw, err := json.Marshal(s)
	if err != nil {
		return
	}
	if err = os.MkdirAll(filepath.Dir(file), 0o700); err == nil {
		err = os.WriteFile(file, raw, 0o600)
	}
	if err != nil {
		log.Printf("[CREW_TEAM] event=shared_agents_session_unsaved reason=%q", err.Error())
	}
}
