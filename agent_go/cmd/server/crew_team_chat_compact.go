package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// crewTeamChatCompactWriter trims a Team view for an agent's chat: the screen's writer picker (own_agents) and the
// prompt sent to the writer are dropped, so a chat call costs a few hundred bytes instead of ~15 KB (Ask the team
// returned both on every poll, 2 Dec). The screen keeps calling without it and gets the full view.
type crewTeamChatCompactWriter struct {
	http.ResponseWriter
	buf    bytes.Buffer
	status int
}

func (w *crewTeamChatCompactWriter) WriteHeader(status int) { w.status = status }

func (w *crewTeamChatCompactWriter) Write(b []byte) (int, error) { return w.buf.Write(b) }

func (w *crewTeamChatCompactWriter) flush() {
	out := w.buf.Bytes()
	var view map[string]any
	if w.status < 400 && json.Unmarshal(out, &view) == nil {
		delete(view, "own_agents")
		delete(view, "prompt")
		for _, key := range []string{"ask", "run"} {
			if inner, ok := view[key].(map[string]any); ok {
				delete(inner, "prompt")
			}
		}
		if trimmed, err := json.Marshal(view); err == nil {
			out = append(trimmed, '\n')
		}
	}
	if w.status != 0 {
		w.ResponseWriter.WriteHeader(w.status)
	}
	_, _ = w.ResponseWriter.Write(out)
}

// crewTeamChatAgentKeep are the Team tab row fields an agent's chat uses; the rest (avatars, watch keys, screen
// tones, can_* buttons, repeated help lines) serve the screen. The chat reply was ~210 KB for 64 agents (2 Dec).
var crewTeamChatAgentKeep = []string{"key", "name", "title", "kind", "owner_name", "mine", "in_team", "chat_share", "when_others_ask", "online", "online_project", "place", "status_label", "detail", "activity", "purpose", "features", "responsibilities", "examples", "uses", "address", "needs_setup", "last_message", "last_message_at"}

// crewTeamChatAgents trims the Team tab for chat: one row per agent with the fields above, the work context as one
// line, and the screen's other copies of the same agents (live, reachable, team.agents) dropped.
func crewTeamChatAgents(data []byte) []byte {
	var view map[string]any
	if json.Unmarshal(data, &view) != nil {
		return data
	}
	for _, key := range []string{"reachable", "can_switch", "can_leave", "can_add_folder", "can_remove_folder", "help", "help_ask", "asks", "intro"} {
		delete(view, key)
	}
	if team, ok := view["team"].(map[string]any); ok {
		view["team"] = map[string]any{"project_id": team["project_id"], "name": team["name"], "on": team["on"], "owner_name": team["owner_name"]}
	}
	if people, ok := view["people"].([]any); ok {
		slim := make([]map[string]any, 0, len(people))
		for _, p := range people {
			if r, ok := p.(map[string]any); ok {
				slim = append(slim, map[string]any{"name": r["name"], "note": r["note"], "active": r["active_label"], "you": r["you"]})
			}
		}
		view["people"] = slim
	}
	working := []string{}
	if live, ok := view["live"].(map[string]any); ok {
		rows, _ := live["agents"].([]any)
		for _, row := range rows {
			if r, ok := row.(map[string]any); ok {
				working = append(working, strings.TrimSpace(stringField(r["name"])+" ("+stringField(r["person"])+"): "+stringField(r["activity"])))
			}
		}
		delete(view, "live")
	}
	view["working_now"] = working
	rows, _ := view["agents"].([]any)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		r, ok := row.(map[string]any)
		if !ok {
			continue
		}
		slim := map[string]any{}
		for _, key := range crewTeamChatAgentKeep {
			if v, ok := r[key]; ok && v != nil && v != "" && v != false {
				if list, isList := v.([]any); isList && len(list) == 0 {
					continue
				}
				slim[key] = v
			}
		}
		if r["needs_setup"] == true && r["setup"] != nil {
			slim["setup"] = r["setup"]
		}
		if line := crewTeamChatWorkLine(r["work_context"]); line != "" {
			slim["work"] = line
		}
		out = append(out, slim)
	}
	view["agents"] = out
	if trimmed, err := json.Marshal(view); err == nil {
		return trimmed
	}
	return data
}

func crewTeamChatWorkLine(v any) string {
	wc, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	parts := []string{}
	if branch := stringField(wc["branch"]); branch != "" {
		parts = append(parts, stringField(wc["repo"])+" "+branch)
	}
	if issue := stringField(wc["issue_ref"]); issue != "" {
		parts = append(parts, "issue "+issue)
	}
	if pr, ok := wc["pr_number"].(float64); ok && pr > 0 {
		parts = append(parts, fmt.Sprintf("PR #%d %s", int(pr), stringField(wc["pr_state"])))
	}
	return strings.TrimSpace(strings.Join(parts, ", "))
}

// crewTeamChatRecentPage is how many Team folder changes one chat read of recent returns, newest first.
const crewTeamChatRecentPage = 30

// crewTeamChatRecent pages the Team folder's change list for chat and keeps who changed which file when; the chunk
// hashes and raw user IDs serve sync, not the agent (72 events were ~22 KB, 2 Dec).
func crewTeamChatRecent(data []byte, offset int) []byte {
	var view struct {
		Events   []map[string]any `json:"events"`
		Revision any              `json:"revision"`
	}
	if json.Unmarshal(data, &view) != nil {
		return data
	}
	total := len(view.Events)
	offset = max(0, min(offset, total))
	end := min(total, offset+crewTeamChatRecentPage)
	events := make([]map[string]any, 0, end-offset)
	for _, e := range view.Events[offset:end] {
		events = append(events, map[string]any{"path": e["path"], "kind": e["kind"], "revision": e["revision"], "author": e["author"], "time": e["time"]})
	}
	reply := map[string]any{"events": events, "revision": view.Revision, "total": total}
	if end < total {
		reply["next_offset"] = end
	}
	if trimmed, err := json.Marshal(reply); err == nil {
		return trimmed
	}
	return data
}
