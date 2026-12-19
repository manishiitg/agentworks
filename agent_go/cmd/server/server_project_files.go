package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A Mac project's agent reads and writes the files of a project on a server the
// person is signed in to (#3663). It calls that server's own project file tools
// (the public workspace and files action families) as the signed-in person, so
// the server's owner/co-owner/shared checks decide.
// The saved connection's token is added here, in this process; it never reaches
// the agent's env, files or MCP config. Only the Mac project's own owner gets the
// tool: a teammate's turn on this Mac never uses the owner's server sign-in.

const serverProjectFilesToolName = "server_project_files"

// callServerTool runs one of a server's external tools as the person signed in through conn.
func callServerTool(ctx context.Context, owner string, conn desktopConnection, tool string, args map[string]any) (map[string]any, error) {
	if conn.Kind == desktopConnectionKindSSH && tool == "files" && args["action"] == "write" {
		var out map[string]any
		ctx = context.WithValue(ctx, crewTeamTimeoutKey{}, 55*time.Second)
		err := crewTeamRemoteJSON(ctx, owner, conn, http.MethodPost, "/api/external/v1/call", map[string]any{"name": tool, "arguments": args}, &out)
		return out, err
	}
	payload, err := json.Marshal(map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(conn.Server, "/")+"/api/external/v1/call", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+conn.Token)
	client := desktopHTTPClient()
	client.Timeout = 55 * time.Second
	started := time.Now()
	res, err := client.Do(req)
	if err != nil {
		log.Printf("[SERVER_PROJECT_CALL] server=%s tool=%s crew=%v -> unreachable (%s)", conn.Name, tool, args["crew_id"], time.Since(started).Round(time.Millisecond))
		return nil, fmt.Errorf("%s could not be reached; try again", conn.Name)
	}
	defer res.Body.Close()
	if renewed := res.Header.Get("X-Renewed-Token"); owner != "" && renewed != "" {
		if err := saveRenewedDesktopToken(owner, conn, renewed); err != nil {
			log.Printf("[SERVER_PROJECT_CALL] server=%s keep renewed sign-in: %v", conn.Name, err)
		}
	}
	var body map[string]any
	_ = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&body)
	log.Printf("[SERVER_PROJECT_CALL] server=%s tool=%s action=%v crew=%v path=%v -> %d (%s)", conn.Name, tool, args["action"], args["crew_id"], args["path"], res.StatusCode, time.Since(started).Round(time.Millisecond))
	if res.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("your sign-in to %s has expired; sign in again from Settings", conn.Name)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s refused: %s", conn.Name, externalErrorMessage(body, res.Status))
	}
	return body, nil
}

func desktopConnectionsOf(owner string) ([]desktopConnection, error) {
	desktopConnectionsMu.Lock()
	defer desktopConnectionsMu.Unlock()
	return readDesktopConnections(owner)
}

// pickServerConnection finds the saved server by its name, address or ID; with one saved server, it is the default.
func pickServerConnection(conns []desktopConnection, server string) (desktopConnection, error) {
	if len(conns) == 0 {
		return desktopConnection{}, fmt.Errorf("this Mac is not signed in to a server; sign in from Settings, then try again")
	}
	server = strings.TrimSpace(server)
	if server == "" {
		if len(conns) == 1 {
			return conns[0], nil
		}
		return desktopConnection{}, fmt.Errorf("this Mac is signed in to several servers (%s); pass server", serverConnectionNames(conns))
	}
	want := strings.ToLower(strings.TrimRight(server, "/"))
	for _, c := range conns {
		host := ""
		if u, err := url.Parse(c.Server); err == nil {
			host = strings.ToLower(u.Host)
		}
		if strings.EqualFold(c.Name, server) || c.ID == server || strings.ToLower(strings.TrimRight(c.Server, "/")) == want || (host != "" && host == want) {
			return c, nil
		}
	}
	return desktopConnection{}, fmt.Errorf("no saved server called %q; this Mac is signed in to: %s", server, serverConnectionNames(conns))
}

func serverConnectionNames(conns []desktopConnection) string {
	names := make([]string, 0, len(conns))
	for _, c := range conns {
		names = append(names, c.Name)
	}
	return strings.Join(names, ", ")
}

// registerServerProjectFilesTool adds server_project_files to a Mac project's chat for its own owner.
func (api *StreamingAPI) registerServerProjectFilesTool(registrar definitionToolRegistrar, gate *productToolGate, userID, sessionID, workspacePath string) error {
	if !IsLocalMode() || userID == "" || workspacePath == "" {
		return nil
	}
	roots, found, err := crewStorageRoots(workspacePath)
	if err != nil || !found || roots.Owner != userID {
		return nil
	}
	forward := []string{"path", "depth", "glob", "offset", "limit", "query", "match_case", "whole_word", "regex", "content", "content_base64", "expected_revision", "request_id"}
	execute := func(ctx context.Context, args map[string]interface{}) (string, error) {
		conns, err := desktopConnectionsOf(userID)
		if err != nil {
			return "", fmt.Errorf("cannot read this Mac's server sign-ins: %v", err)
		}
		action := strings.TrimSpace(stringToolArg(args, "action"))
		server := stringToolArg(args, "server")
		out := func(value any) (string, error) {
			encoded, err := json.MarshalIndent(value, "", "  ")
			return string(encoded), err
		}
		if action == "move_to_team" {
			if api.anotherPersonsTurn(sessionID, userID) {
				return "", fmt.Errorf("use your own chat to move an agent")
			}
			c, e := pickServerConnection(conns, server)
			if e != nil {
				return "", e
			}
			project := stringToolArg(args, "project")
			if c.Kind == desktopConnectionKindSSH || !validDirectRemoteProjectID(project) {
				return "", fmt.Errorf("choose your own online project")
			}
			in := onlineMoveInput{Chat: stringToolArg(args, "chat_id"), Review: stringToolArg(args, "review_key")}
			in.Fresh, _ = args["start_fresh"].(bool)
			raw, _ := json.Marshal(args["add_items"])
			if json.Unmarshal(raw, &in.Add) != nil {
				return "", fmt.Errorf("choose items from the review")
			}
			var result map[string]any
			if err := crewTeamRemoteJSON(ctx, userID, c, http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/move-online-agent", in, &result); err != nil {
				return "", err
			}
			return out(result)
		}
		if action == "projects" {
			targets := conns
			if strings.TrimSpace(server) != "" {
				c, err := pickServerConnection(conns, server)
				if err != nil {
					return "", err
				}
				targets = []desktopConnection{c}
			}
			if len(targets) == 0 {
				return "", fmt.Errorf("this Mac is not signed in to a server; sign in from Settings, then try again")
			}
			servers := []map[string]any{}
			for _, c := range targets {
				entry := map[string]any{"server": c.Name}
				if c.Kind == desktopConnectionKindSSH {
					entry["machine_id"] = c.ID
					items, err := fetchSSHConnectionProjects(ctx, userID, c)
					if err != nil {
						entry["error"] = "Reconnect this machine in Settings."
					} else {
						projects := []map[string]any{}
						for _, item := range items {
							if q := strings.TrimSpace(stringToolArg(args, "query")); q != "" && !strings.Contains(strings.ToLower(item.Name+" "+item.ID), strings.ToLower(q)) {
								continue
							}
							projects = append(projects, map[string]any{"project": item.ID, "name": item.Name})
						}
						entry["projects"] = projects
					}
					servers = append(servers, entry)
					continue
				}
				list := map[string]any{"action": "list"}
				if q := strings.TrimSpace(stringToolArg(args, "query")); q != "" {
					list["query"] = q // servers refuse an empty query
				}
				body, err := callServerTool(ctx, userID, c, "workspace", list)
				if err != nil {
					entry["error"] = err.Error()
				} else {
					projects := []map[string]any{}
					items, _ := body["workspaces"].([]any)
					for _, item := range items {
						if p, ok := item.(map[string]any); ok {
							projects = append(projects, map[string]any{"project": p["id"], "name": p["name"], "owner": p["owner_name"], "yours": p["owned_by_caller"], "mode": p["mode"]})
						}
					}
					entry["projects"] = projects
				}
				servers = append(servers, entry)
			}
			return out(map[string]any{"servers": servers})
		}
		if action == "create_project" || action == "mine_space" {
			c, err := pickServerConnection(conns, server)
			if err != nil {
				return "", err
			}
			if api.anotherPersonsTurn(sessionID, userID) {
				return "", fmt.Errorf("choose an online space from your own turn")
			}
			space := strings.TrimSpace(stringToolArg(args, "space"))
			if action == "mine_space" || space == "mine" {
				if c.Kind == desktopConnectionKindSSH {
					return "", fmt.Errorf("Choose a company server, not a personal machine")
				}
				method := http.MethodGet
				var input any
				if action == "create_project" {
					method = http.MethodPost
					input = map[string]string{"name": continueOnlineProjectName(ctx, workspacePath, roots)}
				}
				source, via := roots.ID, "mac"
				binding, readErr := crewroot.ReadSync(roots.ID)
				if readErr != nil {
					return "", fmt.Errorf("check this project’s server connection before choosing Just me")
				}
				if binding != nil {
					_, pair, linked, bindErr := api.desktopCrewChatBinding(ctx, roots.ID)
					if bindErr != nil || linked.ID != c.ID || pair.PeerProjectID == "" {
						return "", fmt.Errorf("use this project's signed-in Team server for Just me")
					}
					source, via = pair.PeerProjectID, "team"
				}
				var result mineSpaceView
				if err := crewTeamRemoteJSON(ctx, userID, c, method, "/api/online-spaces/mine/"+url.PathEscape(source)+"?via="+via, input, &result); err != nil {
					return "", err
				}
				return out(result)
			}
			if space != "team" {
				return "", fmt.Errorf("Choose Just me or Team before creating an online project")
			}
			return api.createOnlineProjectFromMac(ctx, userID, roots.ID, c, stringToolArg(args, "name"))
		}
		if action == "continue_access_draft" {
			if api.anotherPersonsTurn(sessionID, userID) {
				return "", fmt.Errorf("only the project's owner can draft online access, from their own turn")
			}
			self, err := api.codeChatsFor(ctx, userID, sessionID, workspacePath)
			if err != nil {
				return "", err
			}
			result, err := api.continueAccessDraftTool(ctx, userID, roots.ID, self.Self.Key, args)
			if err != nil {
				return "", err
			}
			return out(result)
		}
		// Continue online (#4520, v3): plan shows what code found, propose saves this chat's agent's changes as the plan
		// card (the person moves it from the card, in code); answer replies to the online agent during the handoff.
		if action == "continue_on_machine" || action == "prepare_agent" || action == "move_chat_timer" || action == "continue_online_plan" || action == "continue_online_propose" || action == "continue_online_status" || action == "continue_online_answer" {
			if api.anotherPersonsTurn(sessionID, userID) {
				return "", fmt.Errorf("only the project's owner moves a chat online, from their own turn")
			}
			if action == "continue_online_status" {
				state := stringToolArg(args, "setup_state")
				if state == "ready" {
					if gaps := api.onlineSetupGaps(ctx, userID, sessionID, stringToolArg(args, "project"), stringToolArg(args, "chat_id")); len(gaps) > 0 {
						return "", fmt.Errorf("not ready yet: %s. Ask the online agent to fix this with action=continue_online_answer, then report ready again. If it can't be fixed there, report setup_state=missing and tell the person exactly what to do", strings.Join(gaps, "; "))
					}
				}
				if err := recordContinueSetup(userID, sessionID, roots.ID, stringToolArg(args, "project"), stringToolArg(args, "chat_id"), state); err != nil {
					return "", err
				}
				dest, tab := stringToolArg(args, "project"), stringToolArg(args, "chat_id")
				result := api.finishContinuationReview(ctx, userID, sessionID, roots.ID, dest, tab)
				api.afterWatchTransfer(ctx, userID, sessionID, roots.ID, dest, tab, result)
				return out(result)
			}
			if action == "continue_online_answer" {
				result, err := api.continueOnlineAnswer(ctx, userID, sessionID, roots.ID, stringToolArg(args, "project"), stringToolArg(args, "chat_id"), stringToolArg(args, "message"))
				if err != nil {
					return "", err
				}
				return out(result)
			}
			self, err := api.codeChatsFor(ctx, userID, sessionID, workspacePath)
			if err != nil {
				return "", err
			}
			src := continueSource{userID, roots.ID, self.Self.Key}
			var pick *continuePick
			if action == "continue_on_machine" || action == "continue_online_plan" || action == "continue_online_propose" {
				pick, err = src.resolve(server, action)
				if err != nil {
					return "", err
				}
				if pick == nil && (action == "continue_on_machine" || server != "" || stringToolArg(args, "project") != "") {
					project := strings.TrimSpace(stringToolArg(args, "project"))
					c, err := desktopConnectionFor(userID, strings.TrimSpace(server))
					if err != nil || c.Kind != desktopConnectionKindSSH || !validDirectRemoteProjectID(project) {
						return "", fmt.Errorf("use the picker reference, or an exact personal machine ID and linked project")
					}
					pick = &continuePick{place: continuePlace{Kind: "ssh", Connection: c.ID, Project: project}}
				}
				if pick == nil {
					space := stringToolArg(args, "space")
					if space != "team" && space != "mine" {
						return "", fmt.Errorf("ask Just me or Team first, then pass space=mine or space=team")
					}
					pick = &continuePick{place: continuePlace{Kind: "server", Space: space}}
				}
				if pick != nil {
					ctx = context.WithValue(ctx, continuePickKey{}, pick)
				}
				if action == "continue_on_machine" {
					action = "continue_online_propose"
				}
			}
			if action == "prepare_agent" {
				target := strings.TrimSpace(stringToolArg(args, "project"))
				slug := strings.TrimSpace(stringToolArg(args, "install_company_skill"))
				var report map[string]any
				switch {
				case target == "here":
					if slug != "" {
						return "", fmt.Errorf("use the Company skills installer in this project")
					}
					report, err = api.checkCurrentMachine(ctx, userID, roots.ID, self.Self.Key)
				case isLinkedMachineTarget(target):
					report, err = api.prepareLinkedDestination(ctx, userID, workspacePath, roots.ID, self.Self.Key, target, slug)
				default:
					c, pickErr := pickServerConnection(conns, server)
					if pickErr != nil {
						return "", pickErr
					}
					report, err = api.prepareOnlineAgent(ctx, userID, roots.ID, self.Self.Key, c, target, slug)
				}
				if err != nil {
					return "", err
				}
				return out(report)
			}
			if action == "move_chat_timer" {
				id := strings.TrimSpace(stringToolArg(args, "schedule_id"))
				moved, err := api.moveChatTimer(ctx, userID, sessionID, roots.ID, self.Self.Key, id, nil)
				if err != nil {
					log.Printf("[AGENT_DESTINATION] event=timer_refused project=%s actor=%s reason=transfer_incomplete", roots.ID, userID)
					return "", err
				}
				log.Printf("[AGENT_DESTINATION] event=timer_moved project=%s actor=%s schedule=%s destination_schedule=%s", roots.ID, userID, id, moved)
				return out(map[string]any{"source_paused": true, "destination_schedule_id": moved})
			}
			var result map[string]any
			if action == "continue_online_plan" {
				result, err = api.continueOnlinePlanTool(ctx, userID, roots.ID, self.Self.Key, self.Self.Name)
			} else {
				changes, _ := args["changes"].([]any)
				alsoUsed, _ := args["also_used"].([]any)
				unusedSetup, _ := args["unused_setup"].([]any)
				missingSetup, _ := args["missing_setup"].([]any)
				result, err = api.continueOnlinePropose(ctx, userID, sessionID, roots.ID, self.Self.Key, self.Self.Name, stringToolArg(args, "handoff_note"), changes, alsoUsed, unusedSetup, missingSetup, args["keep_ai_account"] == true)
			}
			if err != nil {
				return "", err
			}
			if pick != nil && action == "continue_online_propose" {
				continuePicks.CompareAndDelete(src, pick)
			}
			return out(result)
		}
		if action == "create_agent" {
			project, name := strings.TrimSpace(stringToolArg(args, "project")), strings.TrimSpace(stringToolArg(args, "name"))
			if project == "" || name == "" {
				return "", fmt.Errorf("pass project (its ID from action=projects) and name")
			}
			c, err := pickServerConnection(conns, server)
			if err != nil {
				return "", err
			}
			// The server's own chat-tab action, as you: its owner and co-owners may open agents there.
			body, err := callServerTool(ctx, userID, c, "workspace", map[string]any{"action": "open_chat", "workspace_id": crewProfileID + ":" + project, "name": name})
			if err != nil {
				return "", err
			}
			body["server"] = c.Name
			// The server's "next" names its own MCP tool (workspace action=ask), which a Mac chat does not have.
			delete(body, "next")
			body["note"] = "The agent runs in that project on the server, 24/7. Hand it work with messages action=ask; its address is on its row in team_sync agents."
			return out(body)
		}
		if action != "list" && action != "search" && action != "read" && action != "write" {
			return "", fmt.Errorf("action must be projects, mine_space, create_project, create_agent, prepare_agent, continue_access_draft, continue_on_machine, continue_online_plan, continue_online_propose, continue_online_answer, continue_online_status, list, search, read or write")
		}
		project := strings.TrimSpace(stringToolArg(args, "project"))
		if project == "" {
			return "", fmt.Errorf("pass project: its ID from action=projects")
		}
		c, err := pickServerConnection(conns, server)
		if err != nil {
			return "", err
		}
		// The server's public files family picks its project file member from crew_id.
		request := map[string]any{"action": action, "crew_id": project}
		for _, key := range forward {
			if value, ok := args[key]; ok && value != nil {
				request[key] = value
			}
		}
		if c.Kind == desktopConnectionKindSSH {
			if action != "write" || api.anotherPersonsTurn(sessionID, userID) {
				return "", fmt.Errorf("only an active handoff can send a missing file to a machine")
			}
			continueOnlineCards.Lock()
			plan := continueOnlineCards.plans[continueOnlineCardKey(userID, sessionID)]
			allowed := plan != nil && plan.Machine && plan.Status == "moved" && plan.Done != nil && plan.macProject == roots.ID && plan.ProjectID == project && plan.conn.ID == c.ID
			continueOnlineCards.Unlock()
			if !allowed {
				return "", fmt.Errorf("choose the machine and project from the current handoff")
			}
			c, err = handoffMachine(ctx, userID, roots.ID, c.ID, project)
			if err != nil {
				return "", err
			}
		}
		body, err := callServerTool(ctx, userID, c, "files", request)
		if err != nil {
			return "", err
		}
		body["server"] = c.Name
		return out(body)
	}
	parameters := map[string]interface{}{
		"type": "object", "required": []any{"action"}, "properties": map[string]interface{}{
			"review_key":     map[string]interface{}{"type": "string", "description": "move_to_team only: first omit for review with project and chat_id. Show the Team audience, history and item choices. Only after explicit approval send the returned key with exactly the approved add_items. Never move sign-ins."},
			"add_items":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Approved move_to_team item IDs only. Omit to leave all out."},
			"start_fresh":    map[string]interface{}{"type": "boolean", "description": "move_to_team: omit for shared earlier conversation; true to start fresh."},
			"space":          map[string]interface{}{"type": "string", "enum": []any{"mine", "team"}, "description": "Required for create_project and continue_online_plan/propose without a picker reference. Use the same space for both calls. Ask Just me (mine) or Team (team). Never infer consent to share."},
			"action":         map[string]interface{}{"type": "string", "enum": []any{"projects", "move_to_team", "mine_space", "create_project", "create_agent", "prepare_agent", "continue_access_draft", "continue_on_machine", "continue_online_plan", "continue_online_propose", "continue_online_answer", "continue_online_status", "move_chat_timer", "list", "search", "read", "write"}, "description": "projects lists the server projects you can open; mine_space checks for your Just me project without creating it; create_project with space=mine creates or reuses it, space=team creates a Team project (name); continue_access_draft: drafts a reviewed custom online access summary for this Mac chat from the owner's request (request_id, access_request verbatim, access_default=none|ask|read|reply, optional access_exceptions=[{name,level}]); resolves against live linked Team/project members, rejects unknown/ambiguous names or broader projects, and never grants access; continue_on_machine: only when the person explicitly asks to continue this chat in a project linked to this Mac project on a specific personal SSH machine, after prepare_agent. Pass the machine_id from projects as server, the project ID and handoff_note. Uses the same plan and review as continue_online_propose. For a machine, pass the same server and project to continue_online_plan first. Branches, setup and files are reviewed before sending; history is recent conversation text. Keep the machine’s own AI account. Only the person can select setup and opt in to moving timed messages on the review card. Never include credentials in the handoff. Never use a device link as the connection. prepare_agent compares this chat with project before create_agent or after setup. Use project=here for this computer, a linked machine workspace_path for a machine, or a server project ID. A device link checks agent reach only; run here on that device to check its own setup. Missing apps and keys are project-only comparisons, not permission to copy personal credentials. Unknown checks are not readiness. create_agent makes a named agent in a server project you own or co-own (project, name); continue_online_plan shows what moving this chat online would take; continue_online_propose saves your changes and handoff note (changes, handoff_note) and returns auto_started. Setup choices and schedules always wait for the person on the card; continue_online_status reports a confirmed setup reply to this Mac chat (project, chat_id, setup_state); continue_online_answer answers the online agent's question during the handoff (project, chat_id, message); list, search, read and write work on one project's files."},
			"access_request": map[string]interface{}{"type": "string", "description": "continue_access_draft: the owner's custom access request verbatim. Drafts a review only; never grants access."},
			"access_default": map[string]interface{}{"type": "string", "enum": []any{"none", "ask", "read", "reply"}, "description": "continue_access_draft: default access level for eligible teammates not listed in access_exceptions."},
			"access_exceptions": map[string]interface{}{"type": "array", "description": "continue_access_draft: named teammate exceptions to access_default, resolved live against the linked Team and online project.", "items": map[string]interface{}{"type": "object", "required": []any{"name", "level"}, "properties": map[string]interface{}{
				"name":  map[string]interface{}{"type": "string", "description": "Teammate display name or email from this project's linked Team."},
				"level": map[string]interface{}{"type": "string", "enum": []any{"none", "ask", "read", "reply"}},
			}}},
			"install_company_skill": map[string]interface{}{"type": "string", "description": "prepare_agent only: on explicit request, install and enable one missing Company skill slug in the destination project and verify it. Omit for checks only."},
			"schedule_id":           map[string]interface{}{"type": "string", "description": "move_chat_timer: only after this chat has continued online and the person requests the move. Choose one movable_timer_ids or movable_pr_watch_ids entry from continue_online_plan. A reporting PR Watcher starts a new history and requires the same GitHub login and PR head. The Mac timer stays disabled for its history. Paused timers stay paused online. Never for Watchers or workflow timers."},
			"keep_ai_account":       map[string]interface{}{"type": "boolean", "description": "continue_online_propose: require the same server-backed AI account and carry the model and effort. Use when the plan verifies the same route or the person requires it. A mismatch stops the move; never retry without it unless the person chooses another account."},
			"unused_setup":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "continue_online_propose: omit_id values from review for clearly unrelated items only. Leave out if uncertain. No schedules, extra logins or jobs."},
			"missing_setup":         map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": continuationChecks}, "description": "continue_online_propose: required categories not covered by the plan or existing destination access. Names only; no values."},
			"handoff_note":          map[string]interface{}{"type": "string", "description": "continue_online_propose: your note for the online agent: the task, where it stands, decisions made, what is next, and keys or access it will need (names only, never values)."},
			"changes": map[string]interface{}{"type": "array", "description": "continue_online_propose: your changes to the plan, each with a reason.", "items": map[string]interface{}{"type": "object", "required": []any{"path", "action", "reason"}, "properties": map[string]interface{}{
				"path":   map[string]interface{}{"type": "string", "description": "A line from continue_online_plan (a repository, <repo>/<file> or a copied file), or for add a file on this Mac."},
				"action": map[string]interface{}{"type": "string", "enum": []any{"drop", "keep", "add"}},
				"reason": map[string]interface{}{"type": "string", "description": "One short line the person sees on the card."},
			}}},
			"also_used": map[string]interface{}{"type": "array", "description": "continue_online_propose: what else this chat used here that the online agent needs, beyond the plan's also_used: a .env file, a login file or folder in the home folder, or an exported variable ($NAME). Paths and names only. It only adds: every item starts ticked and only the person unticks one; never drop an also line.", "items": map[string]interface{}{"type": "object", "required": []any{"source"}, "properties": map[string]interface{}{
				"source": map[string]interface{}{"type": "string", "description": "A .env path, ~/<login file or folder>, or $NAME."},
				"why":    map[string]interface{}{"type": "string", "description": "One short line the person sees."},
			}}},
			"setup_state":       map[string]interface{}{"type": "string", "enum": []any{"ready", "missing"}, "description": "Only after the destination replies to the setup check."},
			"chat_id":           map[string]interface{}{"type": "string", "description": "continue_online_answer: the online agent's chat_id from the message about its question."},
			"message":           map[string]interface{}{"type": "string", "description": "continue_online_answer: your answer to the online agent."},
			"name":              map[string]interface{}{"type": "string", "description": "create_project: the new online project's name, named for its job. create_agent: the new agent's name."},
			"server":            map[string]interface{}{"type": "string", "description": "Saved server name, or the exact pick: reference from Continue online for plan, propose or continue_on_machine (it supplies the project)."},
			"project":           map[string]interface{}{"type": "string", "description": "Project ID from action=projects (create_agent, list, search, read, write) or from the message about the online agent's question (continue_online_answer)."},
			"path":              map[string]interface{}{"type": "string", "description": "Project-relative file path (read, write) or folder to start from (list, search)."},
			"glob":              map[string]interface{}{"type": "string", "description": "Optional name pattern for list and search, e.g. **/*.md."},
			"depth":             map[string]interface{}{"type": "integer", "minimum": 1, "maximum": 8},
			"query":             map[string]interface{}{"type": "string", "description": "search: text to find inside files. projects: filter by name."},
			"match_case":        map[string]interface{}{"type": "boolean"},
			"whole_word":        map[string]interface{}{"type": "boolean"},
			"regex":             map[string]interface{}{"type": "boolean"},
			"offset":            map[string]interface{}{"type": "integer", "minimum": 0},
			"limit":             map[string]interface{}{"type": "integer", "minimum": 1, "maximum": 200},
			"content":           map[string]interface{}{"type": "string", "description": "write: UTF-8 text, at most 2 MiB."},
			"content_base64":    map[string]interface{}{"type": "string", "description": "write: a binary file as base64, at most 11 MiB."},
			"expected_revision": map[string]interface{}{"type": "string", "description": "write: refuse if the file changed since this revision (from read)."},
			"request_id":        map[string]interface{}{"type": "string", "description": "write: reuse only to retry the identical write. continue_access_draft: exact browser UUID from the owner's custom access prompt."},
		}}
	description := "Read and write the files of a project on a server this Mac is signed in to, as you. action=projects lists the server projects you can open; then list, search, read or write one project's files by its ID. The server decides access: its owner and co-owners may write any editable file, people it is shared with only under shared/<their id>/. Private areas (chats, databases, hidden folders) stay closed. create_project makes a new project on the server, owned by you, with this project's Team in its Users, so the Team's people and agents can use it and its agents run 24/7; then hand it the job with messages (its default agent). When the person asks to continue this chat online, call continue_online_plan, review what code found, then continue_online_propose once with your changes (if any) and a handoff note: if you changed nothing and no GitHub key is missing, the move starts by itself on the card; otherwise the plan card waits for the person's click. Answer any question from the online agent with continue_online_answer."
	gate.Declare(serverProjectFilesToolName)
	return registrar.RegisterCustomTool(serverProjectFilesToolName, description, parameters, execute, "code_chat_tools")
}

// createOnlineProjectFromMac makes a new project on the server for this Mac project's Team (owner, 26 Nov, #4087): the
// person owns it and the Team goes into its Users, all through the server's own tools as
// the signed-in person, so the server's checks decide. Nothing is copied from the Mac.
func (api *StreamingAPI) createOnlineProjectFromMac(ctx context.Context, userID, macProject string, c desktopConnection, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("pass name: what the new online project is called, named for its job")
	}
	// A project has a name and no description (#4046); Main's purpose is set on its own chat.
	spec := map[string]any{"name": name}
	key := "mac-online-" + macProject + "-" + strings.ToLower(strings.Join(strings.Fields(name), "-"))
	if len(key) > 128 {
		key = key[:128]
	}
	created, err := callServerTool(ctx, userID, c, "workspace", map[string]any{"action": "create", "kind": "crew", "spec": spec, "idempotency_key": key})
	if err != nil {
		return "", err
	}
	id, _ := created["id"].(string)
	if id == "" {
		id, _ = created["crew_id"].(string)
	}
	if id == "" {
		return "", fmt.Errorf("%s did not say which project it created; check its Projects page", c.Name)
	}
	madeName, _ := created["name"].(string)
	out := map[string]any{"server": c.Name, "project": id, "name": firstNonEmptyTrimmed(madeName, name), "owner": "you"}
	// On the server the Team is keyed by the Team's server copy (the pairing's peer), not by this Mac project's ID.
	team := ""
	if _, binding, _, bindErr := api.desktopCrewChatBinding(ctx, macProject); bindErr == nil {
		team = binding.PeerProjectID
	}
	if team == "" {
		out["team"] = "not added: this Mac project's Team is not on the server yet"
		out["note"] = "The project was made, but this project's Team is not in its Users yet. Turn the Team on (Team panel), then add it from the project's People list (Team tab, Add a Team you're in)."
	} else if err := crewTeamRemoteJSON(ctx, userID, c, http.MethodPost, "/api/crew-teams/"+url.PathEscape(id)+"/people",
		crewPeopleChange{Level: "team_add", Team: team, Confirm: true}, nil); err != nil {
		log.Printf("[SERVER_PROJECT_CALL] event=online_team_link_refused mac_project=%s project=%s team=%s reason=people_change_failed", macProject, id, team)
		out["team"] = "not added: " + err.Error()
		out["note"] = "The project was made, but this project's Team is not in its Users yet. Turn the Team on (Team panel), then add it from the project's People list (Team tab, Add a Team you're in)."
	} else {
		out["team"] = "in its Users"
		out["note"] = "Everyone in this project's Team can use it now. Hand it the job with messages ask to its default agent (team_sync agents lists it); it builds and test-runs it there. Keys it needs are added to that project's own vault."
	}
	log.Printf("[SERVER_PROJECT_CALL] server=%s event=online_project_created mac_project=%s project=%s team_added=%t", c.Name, macProject, id, out["team"] == "in its Users")
	return func() (string, error) { b, err := json.MarshalIndent(out, "", "  "); return string(b), err }()
}
