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

// agentRelationship is this chat's live parent/worker link, read from the same registry as "Where you sit". It drives
// the one-line relationship reminder (chat_rules_reminder.go) without another registry read.
type agentRelationship struct {
	ParentName string // set when this chat is a worker of a named parent
	Workers    int    // this chat's active (not archived) workers
}

// agentPlacePrompt is the "Where you sit" section for one agent, or "" when it sits alone at the top.
func agentPlacePrompt(document productConversationRegistryDocument, profileID, projectID, conversationKey string) string {
	prompt, _ := agentPlace(document, profileID, projectID, conversationKey)
	return prompt
}

// agentPlace is agentPlacePrompt plus the chat's parent/worker link.
func agentPlace(document productConversationRegistryDocument, profileID, projectID, conversationKey string) (string, agentRelationship) {
	var rel agentRelationship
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
				rel.ParentName = parent.Name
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
	// Every active chat under this one is named, with its purpose (worker-parent-awareness spec, owner 14 Dec: the
	// chats past a cap were the ones a parent forgot); archived ones still work but are only counted.
	children := []string{}
	archived := 0
	for entryKey, identity := range document.Agents {
		key, ok := strings.CutPrefix(entryKey, strings.TrimSpace(profileID)+"/")
		if !ok || key == conversationKey || strings.TrimSpace(identity.ForkedFrom) != conversationKey {
			continue
		}
		child, ok := identityOf(key)
		if !ok || child.Name == "" {
			continue
		}
		if identity.Unpinned {
			archived++
			continue
		}
		tags := []string{}
		if identity.workerOn() {
			rel.Workers++
			tags = append(tags, "your worker")
		}
		if purpose := strings.TrimSpace(identity.Purpose); purpose != "" {
			tags = append(tags, purpose)
		}
		if len(tags) > 0 {
			child.Name += " (" + strings.Join(tags, " — ") + ")"
		}
		children = append(children, child.Name)
	}
	switch {
	case len(children) > 0 && archived > 0:
		lines = append(lines, fmt.Sprintf("Chats under you: %s, and %d archived. They are yours to direct.", agentPlaceQuotedNames(children), archived))
	case len(children) > 0:
		lines = append(lines, fmt.Sprintf("Chats under you: %s. They are yours to direct.", agentPlaceQuotedNames(children)))
	case archived > 0:
		lines = append(lines, fmt.Sprintf("Chats under you: %d archived. They are yours to direct.", archived))
	}
	if len(lines) == 0 {
		return "", rel
	}
	return "\n### Where you sit\n\nIn your person's left menu. " + strings.Join(lines, " ") + " Read \"Where you sit\" in the crew-agents skill for what each part means.\n", rel
}

// agentPlaceNameList names up to agentPlaceNamesMax peers in a stable order, then how many more there are.
func agentPlaceNameList(names []string) string {
	sort.Strings(names)
	more := 0
	if len(names) > agentPlaceNamesMax {
		more = len(names) - agentPlaceNamesMax
		names = names[:agentPlaceNamesMax]
	}
	out := agentPlaceQuotedNames(names)
	if more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	return out
}

// agentPlaceQuotedNames names every agent, quoted, in a stable order.
func agentPlaceQuotedNames(names []string) string {
	sort.Strings(names)
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = fmt.Sprintf("%q", name)
	}
	return strings.Join(quoted, ", ")
}

// reminderLine is the one-line parent/worker reminder and the role it names, or "" for a chat with neither.
func (rel agentRelationship) reminderLine() (string, string) {
	switch {
	case rel.ParentName != "":
		return fmt.Sprintf("You are the worker of %q %s: report to it and ask it first.", rel.ParentName, relationshipReminderMarker), "worker"
	case rel.Workers == 1:
		return "You have 1 worker " + relationshipReminderMarker + ": answer its questions yourself; bring only owner decisions to the person.", "parent"
	case rel.Workers > 1:
		return fmt.Sprintf("You have %d workers %s: answer their questions yourself; bring only owner decisions to the person.", rel.Workers, relationshipReminderMarker), "parent"
	}
	return "", ""
}
