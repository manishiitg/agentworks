package server

import (
	"strings"
	"testing"
)

// #8529 access rule: the Other AI apps place reaches exactly one chat through its own address, only for the person who
// owns it, and is on only once that address is registered. A co-owner gets no setup details for someone else's agent.
func TestCrewShareMCPPlaceIsOneOwnChatByAddress(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","email":"owner@example.com","can_create":true,"products":["work"]},{"id":"other","username":"other","email":"other@example.com","can_create":true,"products":["work"]}]}`)
	crewOwnerTabsFixture(t, env, "other")
	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	ctx := internalBotRequestContext(t.Context(), "owner")
	record, err := ensureCrewOwnerNamedTab(ctx, "owner", profile, "beta")
	if err != nil {
		t.Fatal(err)
	}
	key := record.ConversationKey
	address := bridgeChatAddress("owner", crewProfileID, "beta", key)

	enabled, action, why := crewShareMCPPlace(ctx, "owner", "beta", key)
	if enabled || !strings.Contains(action, address) || why == "" {
		t.Fatalf("unregistered own chat: enabled=%t action=%q why=%q", enabled, action, why)
	}
	if enabled, action, why := crewShareMCPPlace(ctx, "other", "beta", key); enabled || action != "" || why == "" {
		t.Fatalf("a co-owner got setup for the owner's agent: enabled=%t action=%q", enabled, action)
	}
	if enabled, action, _ := crewShareMCPPlace(ctx, "owner", "beta", key+":btw"); enabled || action != "" {
		t.Fatalf("a copy chat was offered: enabled=%t action=%q", enabled, action)
	}

	// The first message from the person's AI app registers the address (resolveBridgeMessageAgent); then it is on.
	if _, err := env.api.registerHostedBridgeChat(ctx, "owner", hostedBridgeBinding{Profile: crewProfileID, Project: "beta", Chat: key}); err != nil {
		t.Fatal(err)
	}
	if enabled, action, _ := crewShareMCPPlace(ctx, "owner", "beta", key); !enabled || !strings.Contains(action, address) {
		t.Fatalf("registered own chat: enabled=%t action=%q", enabled, action)
	}
	if enabled, action, _ := crewShareMCPPlace(ctx, "other", "beta", key); enabled || action != "" {
		t.Fatalf("registration exposed the owner's agent to a co-owner: enabled=%t action=%q", enabled, action)
	}

	// #8557: the server delivers to the owner's Mac agent only from their own Crew agents or Team panel, never from
	// their other AI apps (macSharedAudience reason=owner), so the place gives no address; the owner connects on the Mac.
	const macKey = "beta:chat:mac-notes"
	agents := crewTeamAgentFixtures("beta", map[string]map[string]bool{"owner": {macKey: false}})
	var macID string
	for id, a := range agents {
		a.Place = "mac"
		agents[id], macID = a, id
	}
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "beta", OwnerID: "owner", On: true, SharingModel: crewTeamSharingModel, Agents: agents}); err != nil {
		t.Fatal(err)
	}
	if enabled, action, _ = crewShareMCPPlace(ctx, "owner", "beta", macKey); enabled || action != "" || macID == "" {
		t.Fatalf("own Mac agent got a server address its AI apps can't use: enabled=%t action=%q", enabled, action)
	}
	if enabled, action, _ := crewShareMCPPlace(ctx, "other", "beta", macKey); enabled || action != "" {
		t.Fatalf("a co-owner got setup for the owner's Mac agent: enabled=%t action=%q", enabled, action)
	}
}
