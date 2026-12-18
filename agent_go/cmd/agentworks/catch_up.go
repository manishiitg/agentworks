package main

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

// Multi-Team Catch Up CLI parity (#8986), backed by the exact same /api/external/v1/call
// server handlers as /api/external/v1/mcp.

func catchUpCommand(o *options) *cobra.Command {
	var team, since, format string
	var includeQuiet bool
	var offset int
	cmd := &cobra.Command{
		Use:   "catch-up",
		Short: "Catch up across all your Teams in one pure-read call",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := o.client()
			if err != nil {
				return err
			}
			args := map[string]any{
				"team":          team,
				"since":         since,
				"include_quiet": includeQuiet,
				"format":        format,
			}
			if offset > 0 {
				args["offset"] = offset
			}
			raw, err := client.Call(cmd.Context(), "catch_up", args)
			if err != nil {
				return err
			}
			if o.jsonOutput || format == "json" {
				return o.output(raw)
			}
			var decoded struct {
				Markdown string `json:"markdown"`
			}
			if json.Unmarshal(raw, &decoded) == nil && decoded.Markdown != "" {
				_, err = fmt.Fprintln(o.stdout, decoded.Markdown)
				return err
			}
			return o.output(raw)
		},
	}
	cmd.Flags().StringVar(&team, "team", "all", "Team name/ID, project name/ID, or \"all\"")
	cmd.Flags().StringVar(&since, "since", "unread", "Time window: unread, today, or 7d")
	cmd.Flags().BoolVar(&includeQuiet, "include-quiet", false, "Include quiet Teams explicitly")
	cmd.Flags().StringVar(&format, "format", "markdown", "Output format: markdown or json")
	cmd.Flags().IntVar(&offset, "offset", 0, "Optional active-Team page offset")
	return cmd
}

func readChatCommand(o *options) *cobra.Command {
	var since, cursor string
	var limit int
	cmd := &cobra.Command{
		Use:   "read-chat CHAT_ID",
		Short: "Read up to 30 scrubbed turns from one readable non-private Team chat",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, positional []string) error {
			client, err := o.client()
			if err != nil {
				return err
			}
			args := map[string]any{
				"chat_id": positional[0],
				"limit":   limit,
			}
			if since != "" {
				args["since"] = since
			}
			if cursor != "" {
				args["cursor"] = cursor
			}
			raw, err := client.Call(cmd.Context(), "read_chat", args)
			if err != nil {
				return err
			}
			return o.output(raw)
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "Optional lower time bound (e.g. 24h, 7d, RFC3339)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Optional next_cursor from a previous read-chat page")
	cmd.Flags().IntVar(&limit, "limit", 30, "Turns per call (max 30)")
	return cmd
}

func workspaceMapCommand(o *options) *cobra.Command {
	var team string
	cmd := &cobra.Command{
		Use:   "workspace-map",
		Short: "List your admitted Teams, teammates, and shared agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := o.client()
			if err != nil {
				return err
			}
			args := map[string]any{}
			if team != "" {
				args["team"] = team
			}
			raw, err := client.Call(cmd.Context(), "workspace_map", args)
			if err != nil {
				return err
			}
			return o.output(raw)
		},
	}
	cmd.Flags().StringVar(&team, "team", "", "Optional Team name/ID filter")
	return cmd
}
