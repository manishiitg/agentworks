package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server"
)

var machineCmd = &cobra.Command{
	Use:   "machine",
	Short: "Manage this machine's connection to an AgentWorks company server",
}

func init() {
	var serverURL string
	var machineName string

	joinCmd := &cobra.Command{
		Use:   "join",
		Short: "Join this Linux machine to a company server via browser approval (no inbound SSH)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if serverURL == "" {
				return fmt.Errorf("--server https://<your-company-server> is required")
			}
			return server.RunRemoteMachineJoin(cmd.Context(), serverURL, machineName, cmd.OutOrStdout())
		},
	}
	joinCmd.Flags().StringVar(&serverURL, "server", "", "Company AgentWorks server URL (https://...)")
	joinCmd.Flags().StringVar(&machineName, "name", "", "Display name for this machine (defaults to hostname)")

	machineCmd.AddCommand(joinCmd)
}
