package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/spf13/cobra"
)

// pluginForkCommand names the chat this Claude chat was forked from (#3357). The Claude plugin
// keeps the chat's own session ID with its conversation; a fork copies that, so on start the
// plugin sees an ID that is not its own and asks here which AgentWorks name the original holds.
// The plugin then tells the person and the model that this copy is a separate chat, so the agent
// does not attach it under the name it read in the copied history (#4145 refuses that while the
// original chat is open). It only reads local attachments; it never attaches or renames.
func pluginForkCommand(o *options) *cobra.Command {
	var from string
	cmd := &cobra.Command{Use: "fork PROVIDER", Short: "Name the chat this native chat was forked from", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if args[0] != "claude" || from == "" {
			return nil
		}
		root, err := agentworksclient.DefaultLocalBridgeRoot()
		if err != nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Second)
		defer cancel()
		own, _, err := ownAgentSession(ctx, root, o)
		if err != nil || own.provider != args[0] || own.session == "" || own.session == from {
			return nil
		}
		list, err := agentworksclient.CallLocalBridge(ctx, root, agentworksclient.LocalBridgeRequest{Action: "attachments"})
		if err != nil {
			return nil
		}
		var reply struct {
			Original string `json:"original,omitempty"`
			Own      string `json:"own,omitempty"`
		}
		for _, a := range list.AgentStates {
			if a.Provider != args[0] {
				continue
			}
			switch a.SessionID {
			case from:
				reply.Original = a.AgentName
			case own.session:
				reply.Own = a.AgentName
			}
		}
		hookLog(root, "event=fork provider=%s session=%s from=%s original=%q own=%q", args[0], own.session, from, reply.Original, reply.Own)
		return json.NewEncoder(o.stdout).Encode(reply)
	}}
	cmd.Flags().StringVar(&from, "from", "", "session ID the chat's saved history names")
	return cmd
}
