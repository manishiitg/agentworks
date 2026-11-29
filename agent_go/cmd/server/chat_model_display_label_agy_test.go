package server

import (
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

// An Antigravity chat's model label names the app, so the composer drops it like "Claude", not "agy-cli".
func TestChatModelDisplayLabelNamesAntigravity(t *testing.T) {
	if got := providerDisplayLabel("agy-cli"); got != "Antigravity" {
		t.Fatalf("providerDisplayLabel(agy-cli) = %q, want Antigravity", got)
	}
	if got := chatModelDisplayLabel(agentprofiles.RuntimePolicy{}, "agy-cli", "gemini-4-neon-high"); !strings.HasPrefix(got, "Antigravity · ") {
		t.Fatalf("chatModelDisplayLabel = %q, want it to start with \"Antigravity · \"", got)
	}
}
