package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/spf13/cobra"
)

// loginsUseCommand makes a saved named login the default without a browser sign-in. New chats, hooks and the agent's
// own agentworks calls use the default login, so a Mac whose default is the wrong account can switch to an account it
// already has saved. The previous default is kept as a named login and attached chats keep their own account.
func loginsUseCommand(o *options) *cobra.Command {
	return &cobra.Command{Use: "use NAME", Args: cobra.ExactArgs(1), Short: "Make a saved named login the default, without signing in again", Long: "Makes the saved login NAME the default login, which new Claude Code, Codex and other chats on this computer use. No browser sign-in is needed. The previous default is kept as a named login (named after its account when its server can tell), so you can switch back with agentworks logins use. Chats that are already connected keep their own login; move one with agentworks attach --on LOGIN. It never shows credentials or file paths.", RunE: func(cmd *cobra.Command, args []string) error {
		return o.useLogin(cmd.Context(), strings.TrimSpace(args[0]))
	}}
}

func (o *options) useLogin(ctx context.Context, name string) error {
	if o.configPath != "" || o.getenv("AGENTWORKS_CONFIG") != "" {
		return errors.New("logins use changes the default login; it cannot be combined with --config or AGENTWORKS_CONFIG")
	}
	logins, _ := agentworksclient.ListLogins() // agentworks logins reports loading errors
	saved := savedLoginNames(logins)
	if name == agentworksclient.DefaultLoginName {
		return fmt.Errorf("default is already the default login. Choose a named login: %s", saved)
	}
	var target *agentworksclient.LoginInfo
	for i := range logins {
		if logins[i].Name == name && logins[i].Path != "" {
			target = &logins[i]
		}
	}
	if target == nil {
		return fmt.Errorf("there is no saved login named %q. Saved named logins: %s. Save one with agentworks login --name NAME", name, saved)
	}
	next, err := agentworksclient.LoadConfig(target.Path)
	if err != nil || next.Server == "" {
		return fmt.Errorf("the saved login %s cannot be read; sign in to it again with agentworks login --name %s", name, name)
	}
	if next.Token == "" && next.RefreshToken == "" {
		return fmt.Errorf("the saved login %s is signed out; sign in to it again with agentworks login --name %s", name, name)
	}
	defaultPath, err := agentworksclient.DefaultConfigPath()
	if err != nil {
		return errors.New("cannot locate the default login on this computer")
	}
	current, err := agentworksclient.LoadConfig(defaultPath)
	if err != nil {
		return errors.New("the default login cannot be read; check access to your AgentWorks settings folder")
	}
	if sameSavedLogin(current, next) {
		return fmt.Errorf("%s is already the default login", name)
	}
	keptAs, keptChats := "", 0
	if current.Server != "" && (current.Token != "" || current.RefreshToken != "") {
		created := false
		for _, l := range logins {
			if l.Name == agentworksclient.DefaultLoginName || l.Path == "" {
				continue
			}
			if cfg, e := agentworksclient.LoadConfig(l.Path); e == nil && sameSavedLogin(cfg, current) {
				keptAs = l.Name // already saved under a name: do not save it twice
				break
			}
		}
		if keptAs == "" {
			keptAs = agentworksclient.FreeLoginName(previousLoginAccount(ctx, defaultPath, current, next))
			// The account lookup may have renewed the default login's access; keep the latest copy.
			if latest, e := agentworksclient.LoadConfig(defaultPath); e == nil && sameSavedLogin(latest, current) {
				current = latest
			}
			path, e := agentworksclient.LoginPath(keptAs)
			if e == nil {
				e = agentworksclient.SaveLoginIfSameServer(path, current)
			}
			if e != nil {
				return errors.New("could not keep the current default login under a name, so nothing was changed; check access to your AgentWorks settings folder")
			}
			created = true
		}
		keptPath, _ := agentworksclient.LoginPath(keptAs)
		keptChats, err = keepAttachedChats(ctx, defaultPath, keptPath)
		if err != nil {
			if created {
				_ = os.Remove(keptPath)
			}
			return err
		}
	}
	if err = agentworksclient.SaveConfig(defaultPath, next); err != nil {
		return errors.New("could not save the new default login; check access to your AgentWorks settings folder")
	}
	log.Printf("[CLI_LOGIN] event=use from=%s to=%s kept_chats=%d", firstNonEmpty(keptAs, "none"), name, keptChats)
	note := "New chats on this computer use " + name + " now. Chats that are already connected keep their own login; move one with agentworks attach --on " + name + " (or type /agentworks attach --on " + name + " in that chat)."
	if keptAs != "" {
		note += " The previous default is kept as " + keptAs + "; switch back with agentworks logins use " + keptAs + "."
	}
	if o.jsonOutput {
		out := map[string]any{"default": name, "server": next.Server, "kept_chats": keptChats, "note": note}
		if keptAs != "" {
			out["previous_kept_as"] = keptAs
		}
		return o.output(out)
	}
	_, err = fmt.Fprintf(o.stdout, "The default login is now %s (%s).\n%s\n", name, next.Server, note)
	return err
}

func savedLoginNames(logins []agentworksclient.LoginInfo) string {
	var names []string
	for _, l := range logins {
		if l.Name != agentworksclient.DefaultLoginName {
			names = append(names, l.Name)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// sameSavedLogin is true when two saved logins are the same connection (the same renewable credential on the same
// server). Refresh credentials stay fixed on the server, so a copy under another name is the same login.
func sameSavedLogin(a, b agentworksclient.Config) bool {
	sa, e1 := agentworksclient.ValidateServer(a.Server)
	sb, e2 := agentworksclient.ValidateServer(b.Server)
	if e1 != nil || e2 != nil || sa != sb {
		return false
	}
	if a.RefreshToken != "" || b.RefreshToken != "" {
		return a.RefreshToken == b.RefreshToken
	}
	return a.Token != "" && a.Token == b.Token
}

// previousLoginAccount is what the previous default is kept as: its account name when its server tells (the way the
// Mac app names a previous default), else its server's name when it signs in to another server, else "previous".
func previousLoginAccount(ctx context.Context, path string, cfg, next agentworksclient.Config) string {
	if client, err := agentworksclient.New(cfg.Server, cfg.Token); err == nil {
		if cfg.RefreshToken != "" {
			client.WithTokenProvider(agentworksclient.ConfigTokenProvider(cfg.Server, path))
		}
		call, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if raw, err := client.Call(call, "messages", map[string]any{"action": "list_agents"}); err == nil {
			var who struct {
				SignedInAs string `json:"signed_in_as"`
			}
			if json.Unmarshal(raw, &who) == nil && strings.TrimSpace(who.SignedInAs) != "" {
				account, _, _ := strings.Cut(strings.TrimSpace(who.SignedInAs), "@")
				return account
			}
		}
	}
	a, e1 := agentworksclient.ValidateServer(cfg.Server)
	b, e2 := agentworksclient.ValidateServer(next.Server)
	if e1 == nil && e2 == nil && a != b {
		return agentworksclient.ServerLoginName(cfg.Server)
	}
	return "previous"
}

// keepAttachedChats moves the local helper's chats from the default login onto the kept copy, so they keep their own
// account after the default changes. With no helper running there is nothing to move.
func keepAttachedChats(ctx context.Context, from, to string) (int, error) {
	root, err := agentworksclient.DefaultLocalBridgeRoot()
	if err != nil {
		return 0, nil
	}
	if _, err = agentworksclient.CallLocalBridge(ctx, root, agentworksclient.LocalBridgeRequest{Action: "ping"}); err != nil {
		return 0, nil
	}
	if from, err = filepath.Abs(from); err == nil {
		to, err = filepath.Abs(to)
	}
	if err != nil {
		return 0, errors.New("cannot locate the saved logins on this computer")
	}
	out, err := agentworksclient.CallLocalBridge(ctx, root, agentworksclient.LocalBridgeRequest{Action: "keep_login", ConfigPath: filepath.Clean(from), NewConfigPath: filepath.Clean(to)})
	if err != nil || !out.LoginKept {
		return 0, errors.New("the AgentWorks helper on this computer is older than this CLI, so nothing was changed. Run agentworks update, then try again")
	}
	return out.KeptChats, nil
}
