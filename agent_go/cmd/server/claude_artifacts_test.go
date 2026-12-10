package server

import (
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// #6851: Claude's own Artifact tool publishes to the Claude account the chat runs on. Only the person's own login
// may get it; a teammate's or the company's account never does.
func TestClaudeArtifactsOnlyOnOwnLogin(t *testing.T) {
	account := func(scope, owner string) *storedProviderConnection {
		return &storedProviderConnection{ProviderConnection: apicontract.ProviderConnection{Provider: "claude-code", Scope: scope, OwnerUserID: owner}}
	}
	for _, tc := range []struct {
		name        string
		account     *storedProviderConnection
		personalMac bool
		want        bool
	}{
		{"own account", account("user", "alice"), false, true},
		{"teammate's account", account("user", "bob"), false, false},
		{"teammate's account on a Mac", account("user", "bob"), true, false},
		{"company account", account("global", ""), false, false},
		{"server default", nil, false, false},
		{"Mac app sign-in", nil, true, true},
	} {
		if got, reason := claudeChatOnOwnLogin("alice", tc.account, tc.personalMac); got != tc.want {
			t.Errorf("%s: got %v (%s), want %v", tc.name, got, reason, tc.want)
		}
	}
}
