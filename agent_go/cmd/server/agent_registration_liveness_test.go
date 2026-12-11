package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #2980: one tab had three hosted registrations, and unattached development
// names persisted for weeks. Keep message history but back up expired names.
func TestAgentRegistrationExpiryAndHostedBindingIdentity(t *testing.T) {
	_ = newTriggerLinkEnv(t)
	now := time.Now().UTC()
	binding := hostedBridgeBinding{Profile: crewProfileID, Project: "alpha", Chat: "alpha:chat:one"}
	first := namedMessageAgent{ID: "first", UserID: "owner", Name: "old-alias", Hosted: &binding, CreatedAt: now.Add(-30 * 24 * time.Hour)}
	second := first
	second.ID = "second"
	second.Name = "new-alias"
	store := agentMessageStore{Agents: []namedMessageAgent{
		{ID: "abandoned", UserID: "owner", Name: "old-dev", CreatedAt: now.Add(-30 * 24 * time.Hour)},
		{ID: "recent", UserID: "owner", Name: "new-dev", CreatedAt: now},
		{ID: "attached", UserID: "owner", CreatedAt: now.Add(-30 * 24 * time.Hour), Attachment: &namedAgentAttachment{SessionID: "native-session"}}, first, second,
	}, Conversations: []agentConversation{{ID: "history", Messages: []agentMessage{{Text: "kept"}}}}}
	if err := expireAbandonedAgentRegistrations(t.Context(), &store, now); err != nil {
		t.Fatal(err)
	}
	if len(store.Agents) != 4 || len(store.Conversations) != 1 {
		t.Fatalf("wrong expiry: %v", store.Agents)
	}
	mb, err := currentAgentMailbox()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(mb.path), "registration-backups", now.UTC().Format("20060102T150405.000000000")+".json")
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "abandoned") {
		t.Fatal("expired registration was not backed up", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("registration backup permissions", err)
	}
	got, ok, err := existingHostedBridgeRegistration(store, "owner", binding, "new-alias")
	if err != nil || !ok || got.ID != "first" {
		t.Fatalf("registration created a second identity for one binding: %v %v %v", got, ok, err)
	}
	if len(uniqueHostedAgents(store.Agents)) != 3 {
		t.Fatal("same tab listed twice")
	}
	// Dedup runs after sharing checks, never hide an admitted alias because the
	// canonical/older registration itself was not shared with this caller.
	rows := []map[string]interface{}{{"agent_id": "second"}}
	if len(uniqueHostedDirectoryRows(rows, store.Agents)) != 1 {
		t.Fatal("private alias suppressed admitted alias")
	}
	a := namedMessageAgent{ID: "unused", Attachment: &namedAgentAttachment{DeliveryRoute: appAgentDeliveryRoute}}
	if appAgentListed(a) {
		t.Fatal("unused idle app chat listed")
	}
	a.Attachment.RuntimeInfo = &agentRuntimeInfo{Activity: "Idle", ChatOpen: true}
	if !appAgentListed(a) {
		t.Fatal("idle open chat vanished")
	}
	a.CreatedAt = now.Add(-30 * 24 * time.Hour)
	if !namedAgentDiscoverable(a, now) || namedAgentOnline(a) {
		t.Fatal("idle current tab must list offline without a connected stream")
	}
}

// #7020: a connected laptop wake stream keeps historical Claude/Codex attachments wakeable,
// but native CLI sessions idle for more than 24h must drop out of list_agents discovery unless
// they hold an active direct socket stream.
func TestNativeWakeAgentStaleDiscoveryCutoff(t *testing.T) {
	now := time.Now().UTC()
	stale := namedMessageAgent{
		ID:           "native-stale-7020",
		UserID:       "owner",
		Name:         "claude-workspace-deadbeef",
		CreatedAt:    now.Add(-10 * 24 * time.Hour),
		LastOnlineAt: now, // bumped by wake stream
		Attachment: &namedAgentAttachment{
			ID:               "att-stale-7020",
			Provider:         "claude",
			SessionID:        "sess-stale-7020",
			DeliveryContract: 2,
			DeliveryRoute:    "claude_session",
			Activity:         "working",
			ActivityAt:       now.Add(-48 * time.Hour),
		},
	}
	recent := stale
	recent.ID = "native-recent-7020"
	recent.Attachment = &namedAgentAttachment{
		ID:               "att-recent-7020",
		Provider:         "codex",
		SessionID:        "sess-recent-7020",
		DeliveryContract: 2,
		DeliveryRoute:    "codex_desktop",
		ActivityAt:       now.Add(-2 * time.Hour),
	}

	agentLiveEvents.Lock()
	agentLiveEvents.wakeable[stale.ID] = &agentLiveStream{attachmentID: stale.Attachment.ID}
	agentLiveEvents.wakeable[recent.ID] = &agentLiveStream{attachmentID: recent.Attachment.ID}
	agentLiveEvents.Unlock()
	t.Cleanup(func() {
		agentLiveEvents.Lock()
		delete(agentLiveEvents.wakeable, stale.ID)
		delete(agentLiveEvents.wakeable, recent.ID)
		delete(agentLiveEvents.online, stale.ID)
		agentLiveEvents.Unlock()
	})

	if namedAgentDiscoverable(stale, now) {
		t.Fatal("wakeable native CLI session idle >24h must not be discoverable")
	}
	if !namedAgentOnline(stale) {
		t.Fatal("stale wakeable native CLI session must remain directly deliverable by exact name")
	}
	if !namedAgentDiscoverable(recent, now) {
		t.Fatal("wakeable native CLI session active within 24h must stay discoverable")
	}

	// An active direct socket stream overrides the 24h idle cutoff.
	agentLiveEvents.Lock()
	agentLiveEvents.online[stale.ID] = &agentLiveStream{attachmentID: stale.Attachment.ID}
	agentLiveEvents.Unlock()
	if !namedAgentDiscoverable(stale, now) {
		t.Fatal("native CLI session with an active direct socket stream must stay discoverable")
	}
}
