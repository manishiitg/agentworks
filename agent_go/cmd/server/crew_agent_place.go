package server

import (
	"fmt"
	"sort"
	"strings"
)

// Where an agent sits in its person's left menu, told to the agent itself (#5592, owner 5 Dec: "if a person is
// grouping or moving an agent, that means something"). The parent it sits under leads its area, its group
// holds its peers, and the chats under it are its own to direct. The line is part of the agent's role section, so
// a move or regroup reaches the agent as the usual instructions-changed diff on its next turn, with no extra turn.

const agentPlaceNamesMax = 8

// agentPlacePrompt is the "Where you sit" section for one agent, or "" when it sits alone at the top.
func agentPlacePrompt(document productConversationRegistryDocument, profileID, projectID, conversationKey string) string {
	identityOf := func(key string) (ProductAgentIdentity, bool) {
		entryKey := productConversationRegistryEntryKey(profileID, key)
		record, found := document.Entries[entryKey]
		identity := document.Agents[entryKey]
		if !found && identity.Name == "" {
			return identity, false
		}
		identity.Name = firstNonEmptyTrimmed(identity.Name, record.Title)
		return identity, true
	}
	self := document.Agents[productConversationRegistryEntryKey(profileID, conversationKey)]
	var lines []string
	if parentKey := strings.TrimSpace(self.ForkedFrom); parentKey != "" {
		if parent, ok := identityOf(parentKey); ok && parent.Name != "" {
			if self.workerOn() {
				lines = append(lines, fmt.Sprintf("You sit under %q: you are its worker, so it is who you report to and your questions go to it, not to the person.", parent.Name))
			} else {
				lines = append(lines, fmt.Sprintf("You sit under %q, which leads your area: check with it first about its work; your questions go to the person.", parent.Name))
			}
		}
	}
	// A chat under another follows its parent's group in the menu, so its group is the top one's.
	groups := document.AgentGroups[productConversationRegistryEntryKey(profileID, projectID)]
	top := conversationKey
	for range 10 {
		next := strings.TrimSpace(document.Agents[productConversationRegistryEntryKey(profileID, top)].ForkedFrom)
		if next == "" || next == top {
			break
		}
		top = next
	}
	if group := groups[top]; group != "" {
		peers := []string{}
		for key, in := range groups {
			if in != group || key == top {
				continue
			}
			if peer, ok := identityOf(key); ok && peer.Name != "" {
				if peer.Unpinned {
					peer.Name += " (archived)"
				}
				peers = append(peers, peer.Name)
			}
		}
		if len(peers) == 0 {
			lines = append(lines, fmt.Sprintf("You are in the group %q, with no other agents yet.", group))
		} else {
			lines = append(lines, fmt.Sprintf("You are in the group %q with %s: they are your peers, so check with them first on work that touches theirs.", group, agentPlaceNameList(peers)))
		}
	}
	children := []string{}
	for entryKey, identity := range document.Agents {
		key, ok := strings.CutPrefix(entryKey, strings.TrimSpace(profileID)+"/")
		if !ok || key == conversationKey || strings.TrimSpace(identity.ForkedFrom) != conversationKey {
			continue
		}
		child, ok := identityOf(key)
		if !ok || child.Name == "" {
			continue
		}
		// An archived chat still works and can be messaged; marked so it is not handed new work by default.
		switch {
		case identity.workerOn() && identity.Unpinned:
			child.Name += " (your worker, archived)"
		case identity.workerOn():
			child.Name += " (your worker)"
		case identity.Unpinned:
			child.Name += " (archived)"
		}
		children = append(children, child.Name)
	}
	if len(children) > 0 {
		lines = append(lines, fmt.Sprintf("Chats under you: %s. They are yours to direct.", agentPlaceNameList(children)))
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n### Where you sit\n\nIn your person's left menu. " + strings.Join(lines, " ") + " Read \"Where you sit\" in the crew-agents skill for what each part means.\n"
}

// agentPlaceNameList names up to agentPlaceNamesMax agents in a stable order, then how many more there are.
func agentPlaceNameList(names []string) string {
	sort.Strings(names)
	more := 0
	if len(names) > agentPlaceNamesMax {
		more = len(names) - agentPlaceNamesMax
		names = names[:agentPlaceNamesMax]
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = fmt.Sprintf("%q", name)
	}
	out := strings.Join(quoted, ", ")
	if more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	return out
}
