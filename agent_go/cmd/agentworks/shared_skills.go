package main

import (
	"fmt"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/spf13/cobra"
)

// Resolve only the calling process. A path, project or account supplied by an
// agent must never select someone else's attachment.
func sharedSkillsCommand(o *options) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		root, err := agentworksclient.DefaultLocalBridgeRoot()
		if err != nil {
			return err
		}
		own, _, err := ownAgentSession(cmd.Context(), root, o)
		if err != nil || own.host == "" || own.session == "" || (own.provider != "codex" && own.provider != "claude") {
			return fmt.Errorf("use this command inside your connected Claude Code or Codex chat")
		}
		params := map[string]any{}
		if len(args) > 0 {
			params["guide_id"] = args[0]
		}
		if len(args) > 1 {
			params["guide_file"] = args[1]
		}
		out, err := agentworksclient.CallLocalBridge(cmd.Context(), root, agentworksclient.LocalBridgeRequest{Action: "shared_guidance", Provider: own.provider, SessionID: own.session, HostKey: own.host, Arguments: params})
		if err != nil {
			return err
		}
		if out.Error != "" || !out.Attached || len(out.Result) == 0 {
			return fmt.Errorf("could not read shared skills; check this chat's AgentWorks connection and list the available skills again")
		}
		_, err = fmt.Fprintln(o.stdout, string(out.Result))
		return err
	}
}
