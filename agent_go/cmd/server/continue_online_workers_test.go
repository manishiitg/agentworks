package server

import (
	"slices"
	"testing"
	"time"
)

// Online Agents v1 §8: the main agent's workers that were active in the last 14 days move with it and sit under the new
// online main agent. Idle workers, chats with "worker" turned off and other chats stay on the Mac.
func TestMoveTakesActiveWorkers(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	main := "mac" + codeChatSideMarker + "main"
	off := false
	doc := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{}, Agents: map[string]ProductAgentIdentity{}}
	add := func(tab string, identity ProductAgentIdentity, ago time.Duration) {
		key := "mac" + codeChatSideMarker + tab
		entry := productConversationRegistryEntryKey(crewProfileID, key)
		doc.Entries[entry] = ProductConversationRecord{ConversationKey: key, SessionID: tab}
		doc.Agents[entry] = identity
		_ = ago
	}
	ago := map[string]time.Duration{"a": time.Hour, "b": 13 * 24 * time.Hour, "idle": 20 * 24 * time.Hour, "off": time.Hour, "other": time.Hour}
	add("a", ProductAgentIdentity{Name: "Tests", ForkedFrom: main}, 0)
	add("b", ProductAgentIdentity{Name: "Docs", ForkedFrom: main}, 0)
	add("idle", ProductAgentIdentity{Name: "Old", ForkedFrom: main}, 0)
	add("off", ProductAgentIdentity{Name: "Fork", ForkedFrom: main, Worker: &off}, 0)
	add("other", ProductAgentIdentity{Name: "Else", ForkedFrom: "mac" + codeChatSideMarker + "x"}, 0)
	got := activeWorkersOf(doc, main, now, func(r ProductConversationRecord) time.Time { return now.Add(-ago[r.SessionID]) })
	names := []string{}
	for _, w := range got {
		names = append(names, w.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"Docs", "Tests"}) {
		t.Fatalf("workers = %v, want Docs and Tests", names)
	}

	// Online side: a moved worker sits under the person's own new main chat in the same project, never another's.
	online := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{productConversationRegistryEntryKey(crewProfileID, "p"+codeChatSideMarker+"m"): {}}}
	if parent, ok := continuedWorkerParent(online, "p", "p"+codeChatSideMarker+"m"); !ok || parent != "p"+codeChatSideMarker+"m" {
		t.Fatal("own main chat refused as parent")
	}
	for _, bad := range []string{"q" + codeChatSideMarker + "m", "p" + codeChatSideMarker + "someone-else", ""} {
		if _, ok := continuedWorkerParent(online, "p", bad); ok {
			t.Fatalf("parent %q accepted", bad)
		}
	}
}
