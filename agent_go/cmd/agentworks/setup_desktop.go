package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type desktopSetupApp struct {
	Provider string                `json:"provider"`
	Outcome  string                `json:"outcome"`
	Cleanup  []claudePluginCleanup `json:"cleanup,omitempty"`
}

// The packaged Mac app uses the same setup implementation as Connect. Never
// trust provider hooks, log in, or select a native session on the person's behalf.
// Linux too (#8192): an SSH machine the Mac app connects runs this after each install or upgrade, so Claude Code and
// Codex chats started there (from Claude Desktop, claude.ai or a terminal) join the Team like chats on the Mac.
func setupDesktopCommand(o *options) *cobra.Command {
	var disable bool
	var only []string
	cmd := &cobra.Command{Use: "desktop", Hidden: true, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		o.setupBatch = true
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			return json.NewEncoder(o.stdout).Encode(map[string]any{"apps": []desktopSetupApp{}})
		}
		cleanups := map[string][]claudePluginCleanup{}
		apps := setupDesktopApps(cmd.Context(), disable, only, codingAppInstalled, hooksPluginInstalled, func(ctx context.Context, provider string, hooks bool) error {
			child := *o
			child.stdout, child.stderr, child.stdin = io.Discard, io.Discard, strings.NewReader("")
			child.setupBatch = true
			child.pluginCleanup = nil
			if !hooks {
				return removeDesktopHooks(ctx, &child, provider)
			}
			args := []string{provider, "--hooks"}
			setup := setupCommand(&child)
			setup.SetArgs(args)
			err := setup.ExecuteContext(ctx)
			cleanups[provider] = child.pluginCleanup
			return err
		})
		for i := range apps {
			apps[i].Cleanup = cleanups[apps[i].Provider]
		}
		return json.NewEncoder(o.stdout).Encode(map[string]any{"apps": apps})
	}}
	cmd.Flags().BoolVar(&disable, "disable", false, "Remove native hooks, keeping the tools and provider trust choices")
	cmd.Flags().StringSliceVar(&only, "only", nil, "Set up only these apps (claude, codex); the others answer current")
	return cmd
}

// only (#8077): the app asks again on each start for an app that was not installed last time, so Claude Code or Codex
// installed after AgentWorks is set up without waiting for the next app update; the apps already set up answer current.
func setupDesktopApps(ctx context.Context, disable bool, only []string, installed, hooked func(string) bool, setup func(context.Context, string, bool) error) []desktopSetupApp {
	apps := []desktopSetupApp{}
	for _, provider := range []string{"claude", "codex"} {
		if len(only) > 0 && !slices.Contains(only, provider) {
			apps = append(apps, desktopSetupApp{Provider: provider, Outcome: "current"})
			continue
		}
		outcome := "not_installed"
		if installed(provider) || (disable && hooked(provider)) {
			run, cancel := context.WithTimeout(ctx, 3*time.Minute)
			err := setup(run, provider, !disable)
			cancel()
			outcome = "installed"
			if disable {
				outcome = "removed"
			}
			if err != nil {
				outcome = "failed"
			}
		}
		apps = append(apps, desktopSetupApp{Provider: provider, Outcome: outcome})
	}
	return apps
}

// Turn off needs no network download and removes only our full hook package.
// Provider trust, other plugins, tools-only installs and current chats stay alone.
func removeDesktopHooks(ctx context.Context, o *options, provider string) error {
	if provider == "claude" {
		if !hooksPluginInstalled(provider) {
			return nil
		}
		return runPluginSteps(ctx, o, provider, [][]string{{"plugin", "uninstall", "agentworks@agentworks", "--scope", "user"}})
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if err = codexHomeError(); err != nil {
		return err
	}
	return removeCodexPluginVariant(codexHomeDir(home), o, "agentworks-codex")
}
