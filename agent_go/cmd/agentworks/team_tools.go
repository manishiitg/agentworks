package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// All native chat/MCP join calls carry only a Crew selector. The existing
// resolver/helper supplies the exact attached session, never a model-chosen ID.
func addTerminalTeamTools(s *server.MCPServer, root, provider, host string, resolve chatResolver) {
	if provider != "claude" && provider != "codex" {
		return
	}
	handler := func(action string) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			session, err := resolve(ctx, req)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			args := req.GetArguments()
			project, _ := args["project"].(string)
			project = strings.TrimSpace(project)
			if project == "" && (action == "crew_join" || action == "crew_leave") {
				// No name given: the project whose folder this chat runs in, the same match a new chat started there
				// joins by itself (#2820). The person is never asked for an ID (#6242).
				if project, _ = folderProjectForSession(ctx, root, provider, session, host); project == "" {
					log.Printf("[TEAM_TERMINAL_AGENT] outcome=folder_join_unmatched provider=%s action=%s", provider, action)
					return mcp.NewToolResultError("This chat's folder isn't one of your projects on this Mac. Ask the person which project to join, by its name."), nil
				}
				log.Printf("[TEAM_TERMINAL_AGENT] outcome=folder_join provider=%s action=%s project=%s", provider, action, project)
			}
			payload := map[string]any{"project": project}
			if action == "team_sync" {
				for _, key := range []string{"team_action", "need", "button", "helper", "in_team", "share", "chat_level", "keep_chat_private", "audience", "chosen_people", "when_others_ask", "purpose"} {
					if value, ok := args[key]; ok {
						payload[key] = value
					}
				}
			}
			out, err := agentworksclient.CallLocalBridge(ctx, root, agentworksclient.LocalBridgeRequest{Action: action, Provider: provider, SessionID: session, HostKey: host, Arguments: payload})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if out.Error != "" || !out.Attached || len(out.Result) == 0 {
				text := out.Error
				if text == "" {
					text = "Connect this exact session to AgentWorks first."
				}
				if action == "crew_join" {
					// Say which saved login has this Crew instead of leaving the agent to guess.
					if hint := crewLoginHint(ctx, project, out.OwnServer); hint != "" {
						text += " " + hint
					}
				}
				return mcp.NewToolResultError(text), nil
			}
			var result any
			if json.Unmarshal(out.Result, &result) != nil {
				return mcp.NewToolResultError("The project returned an invalid reply."), nil
			}
			raw, _ := json.MarshalIndent(result, "", "  ")
			return mcp.NewToolResultText(string(raw)), nil
		}
	}
	for _, operation := range []string{"join", "leave"} {
		description := "Join this chat to a project's Team, only when the person asks. Leave project empty to join the project whose folder this chat runs in; otherwise pass the project's name as the person said it. Never ask the person for an ID. The reply gives the local folder (or copy=null when the files are on the server; never guess a path) and the project instructions to read."
		if operation == "leave" {
			description = "Leave this project from this exact attached session, only when the person asks (project empty: the project whose folder this chat runs in). Removes its project listing, not files or the AgentBridge attachment."
		}
		agentworksclient.AddPluginAction(s, mcp.NewTool(operation, mcp.WithDescription(description), mcp.WithString("project", mcp.Description("The project's name as the person said it; empty for the project whose folder this chat runs in. Never a filesystem path."))), handler("crew_"+operation))
	}
	agentworksclient.AddPluginAction(s, mcp.NewTool("team_sync", mcp.WithDescription("The project's Team for this joined chat. work_brief (start of a session): your unfinished tasks (my_tasks) and requests waiting on your person; work_answer (need, button, optional helper) answers one for your person. Tasks themselves are messages (see the messaging actions). agent_rule changes this chat's own sharing when the person asks: share (only_me or team), chat_level (whole, summaries or private), purpose and when_others_ask (both needed to share with the team), audience (whole_team or chosen) with chosen_people; agent_visibility (in_team) only shares or hides it. Only this chat, never another agent."),
		mcp.WithString("project", mcp.Required()), mcp.WithString("team_action", mcp.Required(), mcp.Enum("work_brief", "work_answer", "agent_rule", "agent_visibility")), mcp.WithString("need"), mcp.WithString("button"), mcp.WithString("helper"),
		mcp.WithBoolean("in_team"), mcp.WithString("share", mcp.Enum("only_me", "team")), mcp.WithString("chat_level", mcp.Enum("whole", "summaries", "private")), mcp.WithString("purpose"), mcp.WithString("when_others_ask"), mcp.WithString("audience", mcp.Enum("whole_team", "chosen")), mcp.WithArray("chosen_people", mcp.WithStringItems())), handler("team_sync"))
}

func init() {
	// The Codex Team card offers to join the project whose folder the chat runs in (#6242).
	agentworksclient.TeamFolderProject = func(ctx context.Context, root, provider, session, host string) string {
		_, name := folderProjectForSession(ctx, root, provider, session, host)
		return name
	}
}

// folderProjectForSession is the project whose folder this chat runs in, on this chat's own AgentWorks server, and
// that folder's name ("" when none). The folder is this plugin server's working folder, as for attaching
// (chat_tools.go); the server still checks the join.
func folderProjectForSession(ctx context.Context, root, provider, session, host string) (string, string) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", ""
	}
	out, err := agentworksclient.CallLocalBridge(ctx, root, agentworksclient.LocalBridgeRequest{Action: "connection", Provider: provider, SessionID: session, HostKey: host})
	if err != nil || !out.Attached || out.OwnServer == "" {
		return "", ""
	}
	project, folder := teamProjectForFolder(out.OwnServer, cwd)
	if project == "" {
		return "", ""
	}
	return project, filepath.Base(folder)
}
