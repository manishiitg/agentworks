package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

// Native adapters and verified live-session discovery call this same path.
// New chats get their own stable address, never another folder chat's inbox.
// Existing chats keep their exact saved login, even if the default changed.
func autoConnectChat(ctx context.Context, root string, o *options, req agentworksclient.LocalBridgeRequest, cwd string) error {
	if autoAttachDisabled() || autoAttachRead(root, autoAttachKey(req.Provider, cwd)).Off {
		return nil
	}
	if _, err := uuid.Parse(req.SessionID); err != nil || req.HostKey == "" {
		return nil
	}
	if req.Provider != "claude" && req.Provider != "codex" && req.Provider != "muse" && req.Provider != "cursor" && req.Provider != "pi" {
		return nil
	}
	if req.Provider == "pi" {
		record, err := piSessionForHost(root, req.HostKey, req.SessionID)
		if err != nil || record.Mode != "tui" {
			return nil
		}
	}
	var err error
	if err = ensureLocalBridge(ctx, root, o); err != nil {
		return err
	}
	status := req
	status.Action, status.RefreshRoute = "connection", false
	out, err := agentworksclient.CallLocalBridge(ctx, root, status)
	if err != nil {
		return err
	}
	if out.Stopped {
		return nil
	}
	if out.Attached && !out.Offline {
		if (req.Provider == "codex" || req.Provider == "claude") && out.HostKey != req.HostKey {
			remote := ""
			if req.Provider == "claude" {
				remote = refreshNativeRoute(req.Provider, req.SessionID, req.HostKey, "")
				if remote == "" {
					return fmt.Errorf("waiting to verify this Claude chat's current process")
				}
			} else {
				remote, err = codexDesktopSocket()
				if err != nil {
					return err
				}
				var coreErr error
				if runtime.GOOS == "windows" {
					coreErr = windowsCodexDesktopHasCore(ctx, remote, req.HostKey)
				} else if host, err := codexDesktopProcessHost(ctx, remote); err != nil || host != req.HostKey {
					coreErr = errors.New("not this chat's desktop core")
				}
				if coreErr != nil || !codexDesktopOwnerReady(ctx, remote, req.SessionID) {
					return fmt.Errorf("waiting to verify this chat's current desktop process")
				}
			}
			// Renew only this exact saved lease through the existing attach path.
			// Messaging continues to accept one process key, never either key.
			req.Action, req.Automatic, req.ReuseIdentity = "attach", true, true
			req.AttachmentID, req.NativeRemote = out.Attachment.ID, remote
			renewed, err := agentworksclient.CallLocalBridge(ctx, root, req)
			if err != nil {
				return err
			}
			if !renewed.Attached || renewed.Stopped {
				return fmt.Errorf("this chat's connection could not be renewed")
			}
			log.Printf("[BRIDGE-RECOVERY] outcome=process_rebound agent=%s attachment=%s", renewed.Attachment.AgentName, renewed.Attachment.ID)
		}
		if req.Provider == "pi" {
			return activatePiSession(ctx, root, req.HostKey, req.SessionID, out.Attachment.ID)
		}
		return nil
	}
	if out.Attachment.ID != "" {
		if reason := reconnectOffline(ctx, root, req); reason != "" {
			return fmt.Errorf("%s", reason)
		}
		return nil
	}
	cfg, path, err := o.connection(false)
	if err != nil {
		if strings.Contains(err.Error(), "sign in first") {
			return nil
		}
		return err
	}
	if cfg.Token == "" && cfg.RefreshToken == "" && cfg.Server != agentworksclient.LocalAppServer {
		return nil
	}
	name, _, err := proposedAgentIdentity(req.Provider, req.SessionID, cwd)
	if err != nil {
		return err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	req.Action, req.AgentName, req.ConfigPath = "attach", name, path
	req.Automatic, req.Setup, req.OwnAttach = true, false, req.Provider == "codex"
	req.DefaultName = true // a name this chat already has wins over the made-up one (helper and server keep it)
	req.WorkspaceDir = cwd // presence context only; never a file/terminal grant
	if req.NativeRemote == "" {
		req.NativeRemote = discoverNativeRemote(req.Provider, req.SessionID, req.HostKey)
	}
	out, err = agentworksclient.CallLocalBridge(ctx, root, req)
	if err == nil && out.Attached && req.Provider == "pi" {
		return activatePiSession(ctx, root, req.HostKey, req.SessionID, out.Attachment.ID)
	}
	if err == nil && out.Attached && !out.Offline && (req.Provider == "claude" || req.Provider == "codex") {
		o.teamJoinNote, o.teamJoinContext = autoJoinTeamFolder(ctx, root, req, cfg.Server, cwd, strings.TrimSpace(out.Attachment.Purpose) != "")
		if req.Provider == "claude" {
			if syncNote := autoSyncClaudeTeamBundle(ctx, o); syncNote != "" {
				if o.teamJoinNote != "" {
					o.teamJoinNote += "\n" + syncNote
				} else {
					o.teamJoinNote = syncNote
				}
				if o.teamJoinContext != "" {
					o.teamJoinContext += "\n" + syncNote
				} else {
					o.teamJoinContext = syncNote
				}
			}
		}
	}
	return err
}

// autoJoinTeamFolder (#2820, #8077): a new Claude Code or Codex chat joins a Team on its own, as if the person had asked.
// Started inside a Crew's folder on this Mac, it joins that Crew's Team. Anywhere else the server picks its person's
// Team: their one Team, or a list to choose from when they are in several (the chat asks them once). Joined chats are
// Team-visible by default (owner, 14 Dec; Team, not Shared, owner 15 Dec #8192). note is the one line the person sees;
// modelLine goes to the model only: an agent with no purpose yet saves its own after its first real exchange (#8192).
func autoJoinTeamFolder(ctx context.Context, root string, req agentworksclient.LocalBridgeRequest, server, cwd string, hasPurpose bool) (note, modelLine string) {
	project, _ := teamProjectForFolder(server, cwd)
	join := agentworksclient.LocalBridgeRequest{Action: "crew_join", Provider: req.Provider, SessionID: req.SessionID, HostKey: req.HostKey, Arguments: map[string]any{"project": project, "automatic": true}}
	out, err := agentworksclient.CallLocalBridge(ctx, root, join)
	if err == nil && out.Error != "" {
		err = errors.New(out.Error)
	}
	if err != nil {
		log.Printf("[TEAM_TERMINAL_AGENT] outcome=auto_join_skipped provider=%s by=%s reason=%s", req.Provider, autoJoinBy(project), strings.Join(strings.Fields(err.Error()), " "))
		return "", ""
	}
	var joined struct {
		Outcome string   `json:"outcome"`
		Project string   `json:"project"`
		Name    string   `json:"name"`
		InTeam  bool     `json:"in_team"`
		Teams   []string `json:"teams"`
	}
	if json.Unmarshal(out.Result, &joined) != nil {
		return "", ""
	}
	if joined.Outcome == "choose" && len(joined.Teams) > 1 {
		log.Printf("[TEAM_TERMINAL_AGENT] outcome=auto_join_choose provider=%s teams=%d", req.Provider, len(joined.Teams))
		line := "AgentWorks: this chat is not in a Team yet, and the person is in several: " + strings.Join(joined.Teams, ", ") + ". Ask them once which Team this chat should join (or none), then use the AgentWorks join tool with that name. Don't ask again in this chat."
		return line, line
	}
	if joined.Outcome != "join" || joined.Project == "" {
		return "", ""
	}
	log.Printf("[TEAM_TERMINAL_AGENT] outcome=auto_join provider=%s by=%s project=%s in_team=%t has_purpose=%t name_purpose_ask=%t", req.Provider, autoJoinBy(project), joined.Project, joined.InTeam, hasPurpose, joined.InTeam && !hasPurpose)
	if !joined.InTeam {
		return "", ""
	}
	note = "AgentWorks: this chat joined the " + firstNonEmpty(joined.Name, "project's") + " Team (Share with Team on so teammates can ask it; Pairing is off). Type /agentworks pair to share the chat live, or /agentworks private to keep it to yourself."
	return note, note + teamPurposeAsk(joined.Project, hasPurpose)
}

// teamPurposeAsk (#8192): a chat that joined its Team without a purpose saves its own after its first real exchange,
// with the existing purpose save, so teammates see what it is for instead of its made-up address. Model context only.
func teamPurposeAsk(project string, hasPurpose bool) string {
	if hasPurpose {
		return ""
	}
	return "\nAfter your first real exchange in this chat, without asking, save a purpose for this agent: 3-5 plain words (40 characters max) saying what people can ask it, from the actual work. Use team_sync with team_action=agent_rule, project=" + project + " and only purpose (leave sharing as it is). Then tell the person in one short line what you saved and that they can ask you to change it. Do this once."
}

func autoJoinBy(folderProject string) string {
	if folderProject != "" {
		return "folder"
	}
	return "person"
}

// teamProjectForFolder is the server project a folder belongs to and that project's folder on this Mac: the deepest
// Crew folder containing cwd, mapped to its Team's project on this attachment's server, or the Crew itself when that
// server is this Mac's own app.
func teamProjectForFolder(server, cwd string) (string, string) {
	if cwd == "" || server == "" {
		return "", ""
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", ""
	}
	folders, err := localCrewFolders()
	if err != nil {
		return "", ""
	}
	server = strings.TrimRight(server, "/")
	uri, _ := url.Parse(server)
	loopback := uri != nil && uri.Hostname() == "localhost"
	if ip := net.ParseIP(uriHost(uri)); ip != nil {
		loopback = ip.IsLoopback()
	}
	best, project := "", ""
	for _, f := range folders {
		rootDir, err := filepath.EvalSymlinks(f.Root)
		if err != nil || len(rootDir) <= len(best) {
			continue
		}
		if rel, err := filepath.Rel(rootDir, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		candidate := ""
		if f.Binding != nil {
			if f.Binding.Side == "local" && strings.TrimRight(f.Binding.PeerServer, "/") == server {
				candidate = f.Binding.PeerProjectID
			}
		} else if loopback {
			candidate = f.ID
		}
		if candidate != "" {
			best, project = rootDir, candidate
		}
	}
	return project, best
}

func uriHost(uri *url.URL) string {
	if uri == nil {
		return ""
	}
	return uri.Hostname()
}

// A provider restart changes its process key while the native conversation
// remains the same. Recheck saved chats without waiting for a person to type.
// Absence is a local discovery result, not a reason to call the server again.
func savedChatReconnector(root string, o *options, discover func(context.Context, string, *options, ...agentworksclient.AgentAttachment) ([]liveAgentSession, error)) func(context.Context, []agentworksclient.AgentAttachment) {
	type retry struct {
		next   time.Time
		delay  time.Duration
		absent bool
	}
	attempts := map[string]retry{} // memory only; the helper runs one recovery at a time
	return func(ctx context.Context, saved []agentworksclient.AgentAttachment) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		probe := *o
		probe.attachedOnly = true
		live, err := discover(ctx, root, &probe, saved...)
		if err != nil || ctx.Err() != nil {
			return
		}
		for _, attachment := range saved {
			var found *liveAgentSession
			for i := range live {
				if live[i].provider == attachment.Provider && live[i].session == attachment.SessionID && live[i].autoConnectable() {
					found = &live[i]
					break
				}
			}
			state := attempts[attachment.ID]
			if found == nil {
				if !state.absent {
					log.Printf("[BRIDGE-RECOVERY] outcome=still_absent agent=%s attachment=%s", attachment.AgentName, attachment.ID)
				}
				attempts[attachment.ID] = retry{absent: true}
				continue
			}
			if time.Now().Before(state.next) {
				continue
			}
			req := agentworksclient.LocalBridgeRequest{Provider: found.provider, SessionID: found.session, HostKey: found.host, NativeRemote: found.remote, AttachmentID: attachment.ID}
			err := autoConnectChat(ctx, root, o, req, found.cwd)
			if err == nil {
				req.Action = "connection"
				var status agentworksclient.LocalBridgeReply
				status, err = agentworksclient.CallLocalBridge(ctx, root, req)
				if err == nil && (!status.Attached || status.Offline || status.Stopped) {
					err = fmt.Errorf("saved chat remains disconnected")
				}
			}
			if err != nil {
				req.Action = "connection"
				if status, e := agentworksclient.CallLocalBridge(ctx, root, req); e == nil && status.Stopped {
					delete(attempts, attachment.ID)
					continue // explicit disconnect or the server's replaced-attachment refusal
				}
				delay := min(max(state.delay*2, 30*time.Second), 10*time.Minute)
				attempts[attachment.ID] = retry{next: time.Now().Add(delay), delay: delay}
				log.Printf("[BRIDGE-RECOVERY] outcome=refused agent=%s attachment=%s retry_in=%s", attachment.AgentName, attachment.ID, delay)
				continue
			}
			delete(attempts, attachment.ID)
			log.Printf("[BRIDGE-RECOVERY] outcome=reconnected agent=%s attachment=%s", attachment.AgentName, attachment.ID)
		}
	}
}

// A lifecycle operation connects the currently verified live chats once. No
// directory polling, plugin installation, hook approval or extra-network join.
func connectLiveChats(ctx context.Context, o *options) {
	root, err := piBridgeRoot()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	sessions, err := discoverLiveAgents(ctx, root, o)
	if err != nil {
		fmt.Fprintln(o.stderr, "AgentWorks chat discovery:", err)
		return
	}
	for _, s := range sessions {
		if ctx.Err() != nil {
			return
		}
		if !s.autoConnectable() {
			log.Printf("[BRIDGE-RECOVERY] event=auto_connect_skipped provider=claude session=%s reason=sdk_session", s.session)
			continue
		}
		if err := autoConnectChat(ctx, root, o, agentworksclient.LocalBridgeRequest{Provider: s.provider, SessionID: s.session, HostKey: s.host, NativeRemote: s.remote}, s.cwd); err != nil {
			fmt.Fprintf(o.stderr, "AgentWorks could not connect one %s chat: %v\n", s.provider, err)
		}
	}
}

func pluginAutoConnect(root string, o *options) func(context.Context, agentworksclient.LocalBridgeRequest) error {
	return func(ctx context.Context, req agentworksclient.LocalBridgeRequest) error {
		cwd, _ := os.Getwd()
		return autoConnectChat(ctx, root, o, req, cwd)
	}
}
