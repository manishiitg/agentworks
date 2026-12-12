package server

import (
	"context"
	"log"
	"strings"
	"sync"

	"github.com/manishiitg/mcpagent/toolguard"
)

// A plan turn changes nothing until the person approves the plan (#5382): no issues, commits,
// messages, file or data changes through AgentWorks, whatever the coding app's own plan mode does. Each app's
// mode is a first line (agy's permission requests are refused in its adapter, Claude and Cursor enforce their
// own); this guard refuses AgentWorks tools that change things for every app's plan turn, on the server.

// nativePlanTurns holds the chat sessions whose running turn is a plan turn.
var nativePlanTurns sync.Map

// teammateBtwTurns holds chat sessions running a teammate read-only BTW side-check (#7215).
// Every tool call (MCP, custom, and virtual — read or write) is refused so the fork can only
// answer from the already-authorized conversation history, with zero access to owner files,
// shell commands, secrets, or other chats.
var teammateBtwTurns sync.Map

// markTeammateBtwTurn locks a session into zero-tool teammate-BTW enforcement until the returned func runs.
func markTeammateBtwTurn(sessionID string) func() {
	teammateBtwTurns.Store(sessionID, true)
	return func() { teammateBtwTurns.Delete(sessionID) }
}

// inTeammateBtwTurn reports whether the calling bridge session (or its :vt: virtual-tool scope) is a teammate BTW turn.
func inTeammateBtwTurn(sessionID string) (string, bool) {
	base := strings.TrimSpace(sessionID)
	if i := strings.Index(base, ":vt:"); i >= 0 {
		base = base[:i]
	}
	if base == "" {
		return "", false
	}
	_, found := teammateBtwTurns.Load(base)
	return base, found
}

// teammateBtwToolGuard refuses every tool call during a teammate BTW side-check (#7215).
func teammateBtwToolGuard(_ context.Context, call toolguard.Call) toolguard.Decision {
	session, active := inTeammateBtwTurn(call.SessionID)
	if !active {
		return toolguard.Decision{}
	}
	log.Printf("[TEAMMATE_BTW] event=tool_refused session=%s tool=%s kind=%s server=%s reason=teammate_btw_no_tools", session, call.Tool, call.Kind, call.Server)
	return toolguard.Decision{
		Stub:    true,
		IsError: true,
		Result:  "Teammate side-check (/btw) is strictly read-only from the already-shared conversation history: no tools, files, commands, or external lookups are allowed.",
	}
}

// markNativePlanTurn records a plan turn for its session until the returned func ends it.
func markNativePlanTurn(sessionID string) func() {
	nativePlanTurns.Store(sessionID, true)
	return func() { nativePlanTurns.Delete(sessionID) }
}

// clearNativePlanTurn lifts a session's active plan-turn guard early (for example,
// when the person explicitly approves a plan card mid-turn and the coding app
// leaves plan mode in the same turn, #6446). Returns true when a guard was cleared.
func clearNativePlanTurn(sessionID string) bool {
	base := strings.TrimSpace(sessionID)
	if i := strings.Index(base, ":vt:"); i >= 0 {
		base = base[:i]
	}
	if base == "" {
		return false
	}
	_, loaded := nativePlanTurns.LoadAndDelete(base)
	return loaded
}

// inNativePlanTurn: the calling bridge session (or its virtual-tool scope, session:vt:<trace>) runs a plan turn.
func inNativePlanTurn(sessionID string) (string, bool) {
	base := strings.TrimSpace(sessionID)
	if i := strings.Index(base, ":vt:"); i >= 0 {
		base = base[:i]
	}
	if base == "" {
		return "", false
	}
	_, found := nativePlanTurns.Load(base)
	return base, found
}

// planReadTools are AgentWorks tools that only read or only find and describe other tools.
var planReadTools = map[string]bool{
	"search_tools": true, "get_api_spec": true, "read_skill": true, "chat_history_read": true,
	"agent_status": true, "wait_for_background_tasks": true, "author_chat_visual": true, "help": true,
	"list_server_apps": true, "web_search": true, "web_fetch": true,
}

// planReadWords mark a tool or action that reads: one of them as a word of the name is enough.
var planReadWords = map[string]bool{
	"list": true, "get": true, "read": true, "query": true, "describe": true, "search": true, "status": true,
	"history": true, "catalog": true, "summary": true, "discover": true, "check": true, "inspect": true,
	"view": true, "find": true, "show": true, "info": true, "lookup": true, "browse": true, "brief": true,
}

// planBrowserReads are browser commands that look at pages without acting on them.
var planBrowserReads = map[string]bool{
	"status": true, "skills": true, "snapshot": true, "screenshot": true, "get": true, "tab": true,
	"open": true, "scroll": true, "wait": true, "console": true, "errors": true, "back": true, "forward": true,
}

func planReadName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return false
	}
	for _, word := range strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == '-' || r == '.' || r == ' ' }) {
		if planReadWords[word] {
			return true
		}
	}
	return false
}

func planArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

// unwrapGuardTool is the AgentWorks tool a call runs: without a server prefix, and the tool inside a call_tool.
func unwrapGuardTool(tool string, args map[string]any) (string, map[string]any) {
	tool = strings.TrimSpace(tool)
	if _, upstream, prefixed := strings.Cut(tool, "__"); prefixed {
		tool = upstream
	}
	if tool != "call_tool" {
		return tool, args
	}
	inner := planArg(args, "tool_name")
	if inner == "" {
		inner = planArg(args, "name")
	}
	innerArgs, _ := args["arguments"].(map[string]any)
	if inner == "" || inner == "call_tool" {
		return "", innerArgs
	}
	return unwrapGuardTool(inner, innerArgs)
}

// planToolReads decides an AgentWorks (custom or virtual) tool: it reads, so it runs in a plan turn.
func planToolReads(tool string, args map[string]any) bool {
	tool, args = unwrapGuardTool(tool, args)
	if tool == "" {
		return false
	}
	switch tool {
	case "browser":
		return planBrowserReads[strings.ToLower(planArg(args, "command"))] || strings.HasPrefix(planArg(args, "action"), "connections_list")
	}
	if planReadTools[tool] {
		return true
	}
	if action := planArg(args, "action"); action != "" {
		return planReadName(action)
	}
	return planReadName(tool)
}

// nativePlanToolGuard refuses a plan turn's tool calls that change things. Every other session is untouched.
func nativePlanToolGuard(ctx context.Context, call toolguard.Call) toolguard.Decision {
	session, planning := inNativePlanTurn(call.SessionID)
	if !planning {
		return toolguard.Decision{}
	}
	refuse := func(reason string) toolguard.Decision {
		log.Printf("[PLAN_MODE] session=%s action=refused tool=%s kind=%s server=%s reason=%s", session, call.Tool, call.Kind, call.Server, reason)
		return toolguard.Decision{Stub: true, IsError: true, Result: "Plan mode: " + call.Tool + " can change things, so it waits until the person approves the plan. In this turn only read and write the plan; put this step in the plan instead."}
	}
	if call.Kind == toolguard.KindMCP {
		if watcherSlackToolAllowed(call.Tool) {
			return toolguard.Decision{}
		}
		if call.Annotations != nil {
			annotations, found, err := call.Annotations(ctx)
			if err == nil && found && annotations.ReadOnlyHint != nil {
				if *annotations.ReadOnlyHint {
					return toolguard.Decision{}
				}
				return refuse("plan_turn_app_tool_writes")
			}
		}
		if planReadName(call.Tool) {
			return toolguard.Decision{}
		}
		return refuse("plan_turn_app_tool_not_read_only")
	}
	if planToolReads(call.Tool, call.Args) {
		return toolguard.Decision{}
	}
	return refuse("plan_turn_tool_changes")
}

// workerToolGuard refuses a worker turn's ways to ask the person (worker_chats.go): its questions go to its parent.
func workerToolGuard(_ context.Context, call toolguard.Call) toolguard.Decision {
	if call.Kind == toolguard.KindMCP {
		return toolguard.Decision{}
	}
	w, worker := workerTurnOf(call.SessionID)
	if !worker {
		return toolguard.Decision{}
	}
	tool, args := unwrapGuardTool(call.Tool, call.Args)
	_, personTarget := agentTeamTarget(planArg(args, "target"))
	switch {
	case tool == "human_feedback", tool == "ping_person", planArg(args, "action") == "ping_person",
		(tool == "messages" || tool == "send_message") && personTarget:
	default:
		return toolguard.Decision{}
	}
	log.Printf("[WORKER] event=refused session=%s tool=%s route=guard reason=worker_ask_parent", call.SessionID, tool)
	return toolguard.Decision{Stub: true, IsError: true, Result: workerRefusal(w)}
}

// serverToolGuard is the process's one tool guard: teammate BTW (strictly zero-tool), a Watcher check's limits, a worker turn's, then a plan turn's.
func serverToolGuard(ctx context.Context, call toolguard.Call) toolguard.Decision {
	if decision := teammateBtwToolGuard(ctx, call); decision.Stub {
		return decision
	}
	if decision := watcherReadGuard(ctx, call); decision.Stub {
		return decision
	}
	if decision := workerToolGuard(ctx, call); decision.Stub {
		return decision
	}
	return nativePlanToolGuard(ctx, call)
}

func init() { toolguard.Set(serverToolGuard) }
