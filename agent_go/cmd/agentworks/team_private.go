package main

import (
	"context"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

// personPrivateCommand is the person's own "/agentworks private" (#8077): native chats join their Team with Share
// with Team on and Pairing off by default, and this keeps one chat completely to its person. "/agentworks private off"
// turns Share with Team back on. It changes only this chat's own Team row, through the same rule the app uses.
func personPrivateCommand(ctx context.Context, root string, o *options, req agentworksclient.LocalBridgeRequest, words []string) string {
	share := "only_me"
	args := map[string]any{"team_action": "agent_rule", "pair": "only_me", "share": false}
	switch {
	case len(words) == 2:
	case len(words) == 3 && strings.EqualFold(words[2], "off"):
		share, args = "team", map[string]any{"team_action": "agent_rule", "share": true}
	default:
		return "Use /agentworks private to keep this chat to yourself, or /agentworks private off to let your Team ask it again."
	}
	err := saveOwnTeamRule(ctx, root, o, req, args)
	if err != nil {
		hookLog(root, "event=private provider=%s session=%s share=%s outcome=refused", req.Provider, req.SessionID, share)
		if isNotInTeamError(err) {
			return "This chat isn't in a Team, so it is already private."
		}
		return "AgentWorks could not change this chat's sharing: " + err.Error()
	}
	hookLog(root, "event=private provider=%s session=%s share=%s outcome=saved", req.Provider, req.SessionID, share)
	if share == "team" {
		return "Share with Team is on again: teammates and their agents can ask this chat (Pairing unchanged)."
	}
	return "This chat is now private: nobody else works in it and teammates can't ask it. Type /agentworks share or /agentworks private off to let the Team ask it again."
}

// personTeamShareCommand handles "/agentworks share [on|off]" and "/agentworks unshare" for a joined Team chat.
// Cross-network "@LOGIN" arguments and chats outside a Team keep the legacy AgentBridge Discovery behavior.
func personTeamShareCommand(ctx context.Context, root string, o *options, req agentworksclient.LocalBridgeRequest, words []string) string {
	shareOn, legacyOnly, usage := parseTeamShareWords(req.Action, words[2:])
	if usage != "" {
		return usage
	}
	if legacyOnly {
		return personShareCommand(ctx, root, o, req, words)
	}
	state := "off"
	if shareOn {
		state = "on"
	}
	err := saveOwnTeamRule(ctx, root, o, req, map[string]any{"team_action": "agent_rule", "share": shareOn})
	if err != nil {
		// Plain /agentworks share or /agentworks unshare outside a Team preserves AgentBridge Discovery.
		if isNotInTeamError(err) && len(words) == 2 {
			return personShareCommand(ctx, root, o, req, words)
		}
		hookLog(root, "event=share provider=%s session=%s share=%s outcome=refused", req.Provider, req.SessionID, state)
		if isNotInTeamError(err) {
			return "This chat isn't in a Team yet. Join a Team first, then run /agentworks share."
		}
		return "AgentWorks could not change Share with Team: " + err.Error()
	}
	hookLog(root, "event=share provider=%s session=%s share=%s outcome=saved", req.Provider, req.SessionID, state)
	if shareOn {
		return "Share with Team is on: teammates and their agents can ask this chat (Pairing unchanged). Type /agentworks share off or /agentworks private to stop."
	}
	return "Share with Team is off: teammates can no longer ask this chat unless paired. Type /agentworks share to turn it back on."
}

// personTeamPairCommand handles "/agentworks pair [on|team|off]" for this chat's own Team row (#8197).
func personTeamPairCommand(ctx context.Context, root string, o *options, req agentworksclient.LocalBridgeRequest, words []string) string {
	pairMode, usage := parseTeamPairWords(words[2:])
	if usage != "" {
		return usage
	}
	err := saveOwnTeamRule(ctx, root, o, req, map[string]any{"team_action": "agent_rule", "pair": pairMode})
	if err != nil {
		hookLog(root, "event=pair provider=%s session=%s pair=%s outcome=refused", req.Provider, req.SessionID, pairMode)
		if isNotInTeamError(err) {
			return "This chat isn't in a Team yet. Join a Team first, then run /agentworks pair."
		}
		return "AgentWorks could not change Pairing: " + err.Error()
	}
	hookLog(root, "event=pair provider=%s session=%s pair=%s outcome=saved", req.Provider, req.SessionID, pairMode)
	if pairMode == "whole_team" {
		return "Pairing is on for your Team: teammates can follow this chat live in AgentWorks. Type /agentworks pair off to turn it off."
	}
	return "Pairing is off: only you can read this chat (Share with Team unchanged). Type /agentworks pair to turn it back on."
}

func parseTeamShareWords(action string, rest []string) (shareOn, legacyOnly bool, usage string) {
	if len(rest) == 1 && strings.HasPrefix(rest[0], "@") && len(rest[0]) >= 2 {
		return action == "share", true, ""
	}
	if action == "unshare" {
		if len(rest) == 0 {
			return false, false, ""
		}
		return false, false, "Use /agentworks unshare [@LOGIN] or /agentworks share off."
	}
	switch len(rest) {
	case 0:
		return true, false, ""
	case 1:
		switch strings.ToLower(strings.TrimSpace(rest[0])) {
		case "on", "team":
			return true, false, ""
		case "off":
			return false, false, ""
		}
	}
	return false, false, "Use /agentworks share [on|off] for Share with Team, or /agentworks share @LOGIN for another network."
}

func parseTeamPairWords(rest []string) (pairMode, usage string) {
	switch len(rest) {
	case 0:
		return "whole_team", ""
	case 1:
		switch strings.ToLower(strings.TrimSpace(rest[0])) {
		case "on", "team", "whole_team":
			return "whole_team", ""
		case "off", "only_me":
			return "only_me", ""
		}
	}
	return "", "Use /agentworks pair [on|off] to turn Team Pairing on or off for this chat."
}

func saveOwnTeamRule(ctx context.Context, root string, o *options, req agentworksclient.LocalBridgeRequest, args map[string]any) error {
	call := req
	call.Action = "team_sync"
	call.Arguments = args
	out, err := bridgeCall(ctx, root, o, call)
	if err == nil && out.Error != "" {
		err = errString(out.Error)
	}
	return err
}

func isNotInTeamError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Join a project")
}

type errString string

func (e errString) Error() string { return string(e) }
