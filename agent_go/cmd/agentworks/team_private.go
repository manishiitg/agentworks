package main

import (
	"context"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

// personPrivateCommand is the person's own "/agentworks private" (#8077): native chats join their Team visible to
// teammates by default, and this keeps one chat to its person. "/agentworks private off" shares it with the Team again.
// It changes only this chat's own Team row, through the same rule the app's Private switch uses.
func personPrivateCommand(ctx context.Context, root string, o *options, req agentworksclient.LocalBridgeRequest, words []string) string {
	// Private: nobody else works in this chat (pair only_me) and the Team can't ask it; "off" lets the Team ask it
	// again (#8197: Pair and Share are separate; Pair is changed in the app or by asking the agent).
	share := "only_me"
	args := map[string]any{"team_action": "agent_rule", "pair": "only_me", "share": false}
	switch {
	case len(words) == 2:
	case len(words) == 3 && strings.EqualFold(words[2], "off"):
		share, args = "team", map[string]any{"team_action": "agent_rule", "share": true}
	default:
		return "Use /agentworks private to keep this chat to yourself, or /agentworks private off to share it with your Team again."
	}
	call := req
	call.Action = "team_sync"
	call.Arguments = args
	out, err := bridgeCall(ctx, root, o, call)
	if err == nil && out.Error != "" {
		err = errString(out.Error)
	}
	if err != nil {
		hookLog(root, "event=private provider=%s session=%s share=%s outcome=refused", req.Provider, req.SessionID, share)
		if strings.Contains(err.Error(), "Join a project") {
			return "This chat isn't in a Team, so it is already private."
		}
		return "AgentWorks could not change this chat's sharing: " + err.Error()
	}
	hookLog(root, "event=private provider=%s session=%s share=%s outcome=saved", req.Provider, req.SessionID, share)
	if share == "team" {
		return "Your Team can ask this chat's agent again (they don't see the chat)."
	}
	return "This chat is now private: nobody else works in it and teammates can't ask it. Type /agentworks private off to let the Team ask it again."
}

type errString string

func (e errString) Error() string { return string(e) }
