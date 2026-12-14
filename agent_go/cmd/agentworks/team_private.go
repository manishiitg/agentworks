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
	share := "only_me"
	switch {
	case len(words) == 2:
	case len(words) == 3 && strings.EqualFold(words[2], "off"):
		share = "team"
	default:
		return "Use /agentworks private to keep this chat to yourself, or /agentworks private off to share it with your Team again."
	}
	call := req
	call.Action = "team_sync"
	call.Arguments = map[string]any{"team_action": "agent_rule", "share": share}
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
		return "This chat is shared with your Team again: teammates can see it and ask it for help."
	}
	return "This chat is now private: teammates no longer see it or ask it. Type /agentworks private off to share it again."
}

type errString string

func (e errString) Error() string { return string(e) }
