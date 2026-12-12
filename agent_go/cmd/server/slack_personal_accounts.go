package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
)

const slackAccountNotice = "Messages sent with your Slack show as from you. In online projects, your personal Slack is only used on your own turns (your chats, schedules, Watchers, and own-agent messages) — teammates and project Users cannot read or send messages as you through it."

// Slack uses the existing sealed personal MCP login and explicit attachment
// index. No tokens are copied into a product, tool reply or chat.
func isPersonalSlack(server placeMCPServer) bool {
	return server.Catalog == "Slack" && server.URL == "https://mcp.slack.com/mcp" && server.OAuth != nil && server.OAuth.AuthURL == "https://slack.com/oauth/v2_user/authorize" && server.OAuth.TokenURL == "https://slack.com/api/oauth.v2.user.access"
}

type slackAccountRow struct {
	personalConnectionPermissions
	ID         string `json:"id"`
	Owner      string `json:"owner"`
	Label      string `json:"label"`
	TeamName   string `json:"team_name,omitempty"`
	TeamDomain string `json:"team_domain,omitempty"`
	UserName   string `json:"user_name,omitempty"`
	Selected   bool   `json:"selected"`
	// ChatSelected marks the workspace the asked-about chat uses instead of the project's (#7326).
	ChatSelected bool `json:"chat_selected,omitempty"`
	// DefaultForAll marks the caller's all-projects default personal Slack workspace (#7447).
	DefaultForAll bool `json:"default_for_all,omitempty"`
	Connected     bool `json:"connected"`
	// Mine marks the caller's own account; others appear only when added here.
	Mine bool `json:"mine"`
	// Problem is why the account last failed to connect, in Slack's own words; empty once it connects again.
	Problem string `json:"problem,omitempty"`
}

type slackAccountsResponse struct {
	Accounts   []slackAccountRow `json:"accounts"`
	CanConnect bool              `json:"can_connect"`
	Notice     string            `json:"notice"`
	// SignInReady is false while the deployment's default Slack sign-in app is not set up.
	SignInReady bool `json:"sign_in_ready"`
	// RedirectURI is the OAuth callback URL needed when connecting a workspace with its own Slack app.
	RedirectURI string `json:"redirect_uri,omitempty"`
	// ChatConnectionID is the asked-about chat's own Slack workspace (#7326); "" means the chat follows the project.
	ChatConnectionID string `json:"chat_connection_id,omitempty"`
	// DefaultConnectionID is the caller's all-projects default personal Slack workspace (#7447).
	DefaultConnectionID string `json:"default_connection_id,omitempty"`
	// ProjectOff is true when the caller turned personal Slack off in this project (#7447).
	ProjectOff bool `json:"project_off,omitempty"`
	// ProjectOverride is true when this project uses a non-default personal Slack workspace (#7447).
	ProjectOverride bool `json:"project_override,omitempty"`
}

func personalSlackServer(owner, id string) (placeMCPServer, error) {
	servers, err := listPlaceMCPServers(owner)
	if err != nil {
		return placeMCPServer{}, err
	}
	for _, server := range servers {
		if server.Name == id && isPersonalSlack(server) {
			return server, nil
		}
	}
	return placeMCPServer{}, fmt.Errorf("Choose a saved Slack account from this item's Slack settings.")
}

// slackSignInReady reports whether people can sign in to Slack: the
// deployment's Slack sign-in app is set up, or the catalog brings its own.
func (api *StreamingAPI) slackSignInReady() bool { return api.signInAppReady("slack") }

// signInAppReady: the server has the sign-in app for this provider set up (an unlisted provider counts as ready).
func (api *StreamingAPI) signInAppReady(key string) bool {
	for _, group := range api.mcpAppGroups() {
		if group.Key == key {
			return group.Configured
		}
	}
	return true
}

func (api *StreamingAPI) handlePersonalSlackAccounts(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	args := map[string]interface{}{"action": "list_saved"}
	workspace := r.URL.Query().Get("workspace_path")
	if session := strings.TrimSpace(r.URL.Query().Get("session_id")); session != "" {
		args["session_id"] = session
	}
	if r.Method == http.MethodPost {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&args) != nil {
			writeAgentProfileError(w, 400, "Choose a Slack account and action.")
			return
		}
		workspace, _ = args["workspace_path"].(string)
	}
	result, err := api.personalSlackOperation(r, workspace, args)
	if err != nil {
		writeAgentProfileError(w, 403, err.Error())
		return
	}
	writeAgentProfileJSON(w, 200, result)
}

func (api *StreamingAPI) registerPersonalSlackAccountTool(reg definitionToolRegistrar, workspace, sessionID string) error {
	return reg.RegisterCustomTool("manage_slack_account", "Manage personal Slack workspaces saved in your Vault, separate from the item’s bot. Connect once and your default Slack workspace works across all your projects automatically; each project uses at most one at a time, and one chat can use another of your own (attach/detach with scope chat: only the turns you type in this chat; schedules and Watchers keep the project's). list_saved: saved workspaces, your all-projects default, and the one active here. connect: connect a new workspace, returning a sign-in link. attach/detach: select or switch this item to a saved workspace, or turn it off here. set_default: make a saved workspace your default across all projects. use_default: reset this project to your all-projects default. project_off/project_on: turn personal Slack off or back on for just this project. reconnect: sign in again. refresh: load the workspace's tools again without signing in. disconnect: remove the saved workspace everywhere. "+slackAccountNotice, map[string]interface{}{"type": "object", "additionalProperties": false, "required": []string{"action"}, "properties": map[string]interface{}{
		"action":           map[string]interface{}{"type": "string", "enum": []string{"list_saved", "connect", "attach", "detach", "set_default", "use_default", "project_off", "project_on", "reconnect", "refresh", "disconnect"}},
		"connection_id":    map[string]interface{}{"type": "string", "description": "Exact saved account ID returned by list_saved."},
		"connection_owner": map[string]interface{}{"type": "string", "description": "Owner returned by list_saved; omit for your own account."},
		"label":            map[string]interface{}{"type": "string", "description": "Name for a new Slack account, for example Work Slack."},
		"scope":            map[string]interface{}{"type": "string", "enum": []string{"project", "chat"}, "description": "attach/detach only: project (default) or chat, for this chat only."},
	}}, func(ctx context.Context, args map[string]interface{}) (string, error) {
		r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
		// The chat is always the one this tool runs in, never one named in the arguments.
		delete(args, "session_id")
		if strings.TrimSpace(sessionID) != "" {
			args["session_id"] = sessionID
		}
		result, err := api.personalSlackOperation(r, workspace, args)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(result)
		return string(raw), err
	}, "mcp_server_tools")
}

// slackSendSideTools are the only tools of a personal Slack account that someone other than its owner may use: send a
// message or DM as the owner, and look people up. Everything else (read, history, search of channels, DMs, files and
// canvases) is the owner's alone, and any tool not named here is treated the same way.
var slackSendSideTools = map[string]bool{
	"slack_send_message":         true,
	"slack_send_message_draft":   true,
	"slack_schedule_message":     true,
	"slack_search_users":         true,
	"slack_read_user_profile":    true,
	"slack_get_user_profile":     true,
	"slack_lookup_user_by_email": true,
}

// personalSlackToolAllowed is the whole rule: the account's owner may use every tool, anyone else only the send side.
func personalSlackToolAllowed(caller, owner, tool string) bool {
	return (caller != "" && caller == owner) || slackSendSideTools[strings.ToLower(strings.TrimSpace(tool))]
}

// personalSlackCallError is the plain refusal for a read-side tool called by someone who does not own the account.
const personalSlackCallError = "Only the person who connected this Slack can read or search it. You can send messages with it and look people up."

// guardPersonalSlackCall decides one tool call on a personal Slack account that is added to the item (owner decision
// 2026-10-16, the decisions log): its owner may use every tool; anyone else only the send-side tools. It returns an error
// for a refused call and logs the attempt or the refusal. Calls on any other server pass unchanged.
func (api *StreamingAPI) guardPersonalSlackCall(ctx context.Context, session, server, tool string) error {
	if strings.TrimSpace(tool) == "" || !isOwnerScopedMCPName(server) && !strings.HasPrefix(strings.ToLower(server), "slack") {
		return nil
	}
	root := api.mcpProjectRoot(ctx, session)
	attachments, _ := placeMCPAttachmentsFor(root)
	for _, a := range attachments {
		if a.Scope != "user" || server != placeMCPInternalName(a.Owner, a.Server) && !strings.EqualFold(server, a.Server) {
			continue
		}
		if _, err := personalSlackServer(a.Owner, a.Server); err != nil {
			continue
		}
		caller := mcpCaller(ctx)
		if caller == "" && session != "" && api.eventStore != nil {
			caller = api.mcpSessionPerson(session)
		}
		if personalSlackToolAllowed(caller, a.Owner, tool) {
			log.Printf("[SLACK_ACCOUNTS] account=%s owner=%s item=%s caller=%s session=%s tool=%s event=tool_attempt", a.Server, a.Owner, root, caller, session, tool)
			continue
		}
		log.Printf("[SLACK_ACCOUNTS] account=%s owner=%s item=%s caller=%s session=%s tool=%s event=tool_refused reason=not_account_owner", a.Server, a.Owner, root, caller, session, tool)
		return fmt.Errorf("%s", personalSlackCallError)
	}
	return nil
}

// Resolution logs a send attempt, not delivery. Slack's reply determines delivery.
func (api *StreamingAPI) logPersonalSlackCall(ctx context.Context, session, server, tool, stage string) {
	if strings.TrimSpace(tool) == "" || !isOwnerScopedMCPName(server) && !strings.HasPrefix(strings.ToLower(server), "slack") {
		return
	}
	root := api.mcpProjectRoot(ctx, session)
	attachments, _ := placeMCPAttachmentsFor(root)
	for _, a := range attachments {
		if a.Scope != "user" || server != placeMCPInternalName(a.Owner, a.Server) && !strings.EqualFold(server, a.Server) {
			continue
		}
		if _, err := personalSlackServer(a.Owner, a.Server); err != nil {
			continue
		}
		caller := mcpCaller(ctx)
		if caller == "" && session != "" && api.eventStore != nil {
			caller = api.mcpSessionPerson(session)
		}
		log.Printf("[SLACK_ACCOUNTS] account=%s owner=%s item=%s caller=%s session=%s tool=%s event=tool_%s", a.Server, a.Owner, root, caller, session, tool, stage)
	}
}
