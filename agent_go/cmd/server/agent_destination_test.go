package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// #7535: a teammate's job, a workflow or a dedicated chat is not part of
// the owner's move, even if the saved source tab matches.
func TestDestinationInventoryOnlySourceChat(t *testing.T) {
	chat := "p" + codeChatSideMarker + "a"
	watch := &conditiontrigger.Config{}
	manifest := productProjectManifest{ID: "p", Schedules: []productschedule.Schedule{
		{ChatKey: chat, Enabled: true},
		{ChatKey: chat, Condition: watch},
		{ChatKey: chat, RunAs: "member", Enabled: true},
		{ChatKey: chat, Isolated: true},
		{ChatKey: chat, WorkflowID: "flow"},
		{ChatKey: "p" + codeChatSideMarker + "b", Condition: watch},
		{Enabled: true, Condition: watch},
	}}
	if got := chatAutomationInventory(manifest, chat); got != (agentAutomationInventory{Schedules: 1, PausedWatchers: 1}) {
		t.Fatalf("side chat: %+v", got)
	}
	if got := chatAutomationInventory(manifest, "p"); got != (agentAutomationInventory{Watchers: 1}) {
		t.Fatalf("main chat: %+v", got)
	}
}

// A provider being offered is not proof of the same account. Neither local
// nor remote account identifiers belong in the plan passed to the agent.
func TestDestinationProviderIsNotAccountMatch(t *testing.T) {
	needs := requirementsFromChat(ProductConversationRecord{Provider: "codex-cli", ConnectionID: "private-source"})
	place := aiPlaceView{Reachable: true, Tools: []aiPlaceToolView{
		{Provider: "claude-code", State: "yours"},
		{Provider: "codex-cli", State: "company", AccountID: "private-target"},
	}}
	report := agentDestinationReport{Source: needs, ProviderState: destinationProviderState(place, needs.Provider)}
	data, err := json.Marshal(report)
	if err != nil || strings.Contains(string(data), "private-") || report.SameAccountVerified || report.ProviderState != "company" {
		t.Fatal("incorrect destination scope")
	}
	place.Reachable = false
	if destinationProviderState(place, needs.Provider) != "unreachable" {
		t.Fatal("stale provider advertised while offline")
	}
}

// #7535: moving a chat must not switch between personal and company billing
// or select an unrelated login of the same provider.
func TestDestinationAccountRoute(t *testing.T) {
	yes := true
	needs := agentRequirements{Provider: "codex-cli", Model: "chosen"}
	company := providerAccountView{ProviderConnection: ProviderConnection{ID: "global:codex-cli", Provider: needs.Provider}, Relation: "server", Usable: true, Configured: &yes}
	personal := providerAccountView{ProviderConnection: ProviderConnection{ID: "own-login", Provider: needs.Provider, AuthMethod: providerAuthServerLogin}, Relation: "own", Usable: true, Configured: &yes}
	other := personal
	other.AuthMethod = "cli_login"
	blocked := personal
	blocked.AllowedModels = []string{"different"}
	unknown := company
	unknown.Configured = nil
	for _, tc := range []struct {
		route        string
		views        []providerAccountView
		want, reason string
	}{
		{"company", []providerAccountView{other, company}, company.ID, "same_server_route"},
		{"personal", []providerAccountView{company, other, personal}, personal.ID, "same_server_route"},
		{"company", []providerAccountView{company, personal}, "", "route_changed"},
		{"personal", []providerAccountView{company, other}, "", "account_missing"},
		{"personal", []providerAccountView{blocked}, "", "model_not_allowed"},
		{"company", []providerAccountView{unknown}, "", "not_verified"},
		{"", []providerAccountView{company, personal}, "", "no_shared_route"},
	} {
		if id, reason := matchDestinationAccount(tc.route, needs, tc.views); id != tc.want || reason != tc.reason {
			t.Errorf("route %s want %s, got %s / %s", tc.route, tc.reason, id, reason)
		}
	}
}
