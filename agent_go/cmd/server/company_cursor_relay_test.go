package server

import "testing"

// The relay passes only the calls a Cursor turn needs: the team repository rules (a refused read failed every
// Cursor tool, #5678), never calls that would show one Mac user's Cursor chats to another.
func TestCursorRelayAllowsTeamReposButNotChats(t *testing.T) {
	for path, want := range map[string]bool{
		"aiserver.v1.DashboardService/GetTeamReposOrEmptyIfNotInTeam": true,
		"agent.v1.AgentService/RunSSE":                                true,
		"aiserver.v1.AiService/AvailableModels":                       true,
		"aiserver.v1.AiService/GetConversationSummary":                false,
		"agent.v1.AgentService/ListAgents":                            false,
	} {
		if got := cursorRelayAllowed(path); got != want {
			t.Errorf("cursorRelayAllowed(%q) = %v, want %v", path, got, want)
		}
	}
}
