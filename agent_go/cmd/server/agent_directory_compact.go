package server

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const agentDirectoryMaxBytes = 20_000
const agentDirectoryMaxRows = 20

// Tool presentation only. The full admitted directory remains the source for
// address resolution and the browser. Never clip an address into a new target.
// offset pages through the matches (#3364): an agent can list everyone it may
// message, 20 rows at a time, following next_offset.
func compactAgentDirectory(ctx context.Context, user string, directory map[string]any, query string, offset int) map[string]any {
	all, _ := directory["agents"].([]map[string]any)
	// #3666: projects (a Crew or Goal) are called through their functions or Ask, never messaged as a chat.
	// They get their own section so the agent count covers agents only.
	rows, projectRows := []map[string]any{}, []map[string]any{}
	for _, row := range all {
		if agentDirectoryProjectKind(stringField(row["kind"])) {
			projectRows = append(projectRows, row)
		} else {
			rows = append(rows, row)
		}
	}
	you := agentDirectoryYouLabel(user)
	counts := map[string]int{}
	teams := map[string]int{}
	owners := map[string]int{}
	for _, row := range rows {
		kind := stringField(row["kind"])
		switch kind {
		case "team_agent", "connected_agent", "crew_agent", "mac_agent":
		default:
			kind = "other"
		}
		counts[kind]++
		if team := stringField(row["team_name"]); team != "" {
			teams[team]++
		}
		owner := strings.TrimSpace(stringField(row["owner"]))
		if owner == "" && row["yours"] == true {
			owner = you
		}
		if owner != "" {
			owners[owner]++
		}
	}
	total := len(rows)
	filtered := map[string]any{"agents": rows, "projects": projectRows}
	filterAgentDirectory(filtered, query)
	rows, _ = filtered["agents"].([]map[string]any)
	projectRows, _ = filtered["projects"].([]map[string]any)
	matched := len(rows)
	// Rank from the caller's existing threads only; never other people's traffic
	// or message text. Admission has already removed unavailable contacts.
	frequency := map[string]int{}
	if strings.TrimSpace(query) == "" {
		if store, err := readAgentMessageSnapshot(ctx); err == nil {
			frequency = agentDirectoryContactFrequency(store, user)
		}
		sort.SliceStable(rows, func(i, j int) bool {
			return frequency[stringField(rows[i]["agent_id"])] > frequency[stringField(rows[j]["agent_id"])]
		})
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(rows) {
		offset = len(rows)
	}
	rows = rows[offset:]
	out := map[string]any{
		"agents": []map[string]any{}, "total": total, "matched": matched,
		"counts_by_kind": counts, "teams": []map[string]any{}, "owners": []map[string]any{},
		"hint": "More agents: call again with offset=next_offset, or use query=<agent name, owner, feature, or Team> (filtered queries also include examples, responsibilities, and when_others_ask). Copy the exact target from a returned row; never shorten or guess it. Product IDs are not peer addresses.",
	}
	projects := []map[string]any{}
	for _, row := range projectRows {
		if len(projects) == agentDirectoryMaxRows {
			break
		}
		item := map[string]any{}
		for _, field := range []string{"id", "kind", "crew_id", "workflow_id", "name", "owner", "presence", "delivery_mode"} {
			if value := stringField(row[field]); value != "" {
				if field == "id" || field == "crew_id" || field == "workflow_id" {
					item[field] = value
				} else {
					item[field] = directoryText(value, 160)
				}
			}
		}
		if description := stringField(row["description"]); description != "" {
			item["description"] = directoryText(description, 240)
		}
		if functions := agentDirectoryFunctionNames(row["functions"]); len(functions) > 0 {
			item["functions"] = functions
		}
		projects = append(projects, item)
	}
	out["projects"], out["project_count"] = projects, len(projectRows)
	if len(projectRows) > 0 {
		out["projects_hint"] = "Projects are not agents: call their functions or Ask them; never message them as a chat."
	}
	// A Team summary is bounded too, including hostile/oversized labels.
	names := make([]string, 0, len(teams))
	for name := range teams {
		names = append(names, name)
	}
	sort.Strings(names)
	groups := []map[string]any{}
	for _, name := range names {
		if len(groups) == agentDirectoryMaxRows {
			break
		}
		groups = append(groups, map[string]any{"name": directoryText(name, 80), "count": teams[name]})
	}
	out["teams"], out["team_count"] = groups, len(names)
	ownerNames := make([]string, 0, len(owners))
	for name := range owners {
		ownerNames = append(ownerNames, name)
	}
	sort.Slice(ownerNames, func(i, j int) bool {
		if owners[ownerNames[i]] != owners[ownerNames[j]] {
			return owners[ownerNames[i]] > owners[ownerNames[j]]
		}
		return ownerNames[i] < ownerNames[j]
	})
	ownerSummary := []map[string]any{}
	for _, name := range ownerNames {
		if len(ownerSummary) == agentDirectoryMaxRows {
			break
		}
		ownerSummary = append(ownerSummary, map[string]any{"name": directoryText(name, 80), "count": owners[name]})
	}
	out["owners"], out["owner_count"] = ownerSummary, len(ownerNames)
	if directory["network_error"] != nil {
		out["network_error"] = "Some network agents could not be loaded. Try again."
	}
	// #3666: your own agents carried no owner, so an agent read the owners it saw as the only people and missed
	// its own person's agents. Name them, and say which account "you" is.
	out["you"] = you
	out["hint"] = stringField(out["hint"]) + " Rows with yours=true belong to your own person (" + you + "); every other owner is a separate person. parent/children show nested hierarchy (a child is a sub-agent under its parent supervisor, both yours and admitted across Teams), worker=true marks a worker whose questions go to its parent on parent-started turns, workers lists its child workers, and group is a left-menu group (siblings with the same parent or same group are working equals); layout only, not access. Before asking an agent what it already did or decided, use agent_status (for yours=true or can_read_chat=true) or read_agent_chat / messages action=history (for can_read_chat=true) to read without interrupting it."
	kept := []map[string]any{}
	// consumed counts the rows this page used up, shown or not, so next_offset
	// never skips or repeats an agent.
	consumed := 0
	for _, row := range rows {
		if len(kept) == agentDirectoryMaxRows {
			break
		}
		item := map[string]any{}
		// No nested chat inventories, tools, transcripts or runtime metadata. A
		// focused status request supplies details without repeating the inventory.
		for _, field := range []string{"id", "target", "agent_id", "agent_name", "kind", "name", "label", "owner", "owner_id", "team_name", "team_project_id", "crew_name", "group", "parent", "worker", "presence", "delivery_mode", "online", "hidden", "activity", "activity_source", "activity_reason", "last_active_label", "current_task", "yours", "published", "can_read_chat", "can_message"} {
			if value, ok := row[field]; ok {
				switch v := value.(type) {
				case string:
					if field == "id" || field == "target" || field == "agent_id" || field == "agent_name" || field == "owner_id" {
						item[field] = v
					} else {
						item[field] = directoryText(v, 160)
					}
				case bool:
					item[field] = v
				}
			}
		}
		if children := agentDirectoryBoundedStrings(row["children"], 10, 80); len(children) > 0 {
			item["children"] = children
		}
		if workers := agentDirectoryBoundedStrings(row["workers"], 10, 80); len(workers) > 0 {
			item["workers"] = workers
		}
		if item["yours"] == true && strings.TrimSpace(stringField(item["owner"])) == "" {
			item["owner"] = you
		}
		// #3666: what it is and where it runs, in the same words for every row.
		for field, value := range agentDirectoryRuntime(row) {
			item[field] = value
		}
		if purpose := stringField(row["purpose"]); purpose != "" {
			item["purpose"] = directoryText(purpose, 240)
		}
		if features := stringField(row["features"]); features != "" {
			item["features"] = directoryText(features, 240)
		}
		if strings.TrimSpace(query) != "" {
			if responsibilities := stringField(row["responsibilities"]); responsibilities != "" {
				item["responsibilities"] = directoryText(responsibilities, 360)
			}
			if examples := agentDirectoryBoundedStrings(row["examples"], 6, 120); len(examples) > 0 {
				item["examples"] = examples
			}
			if limits := stringField(row["when_others_ask"]); limits != "" {
				item["when_others_ask"] = directoryText(limits, 240)
			}
		}
		out["agents"] = append(kept, item)
		out["returned"], out["truncated"], out["next_offset"] = len(kept)+1, true, matched
		raw, _ := json.Marshal(out)
		if len(raw) >= agentDirectoryMaxBytes {
			if len(kept) > 0 {
				break // the page is full; this agent starts the next one
			}
			consumed++ // one oversized row alone: omitted intact, never clipped
			continue
		}
		kept = append(kept, item)
		consumed++
	}
	next := offset + consumed
	out["agents"], out["returned"], out["truncated"] = kept, len(kept), next < matched
	delete(out, "next_offset")
	if next < matched {
		out["next_offset"] = next
	}
	if offset > 0 {
		out["offset"] = offset
	}
	raw, _ := json.Marshal(out)
	log.Printf("[AGENTBRIDGE] event=directory user=%s total=%d matched=%d offset=%d returned=%d bytes=%d searched=%t", user, total, matched, offset, len(kept), len(raw), strings.TrimSpace(query) != "")
	return out
}

// agentDirectoryRuntime is the program, model, how it runs (app chat, attached terminal or server agent) and where
// (this Mac, a teammate's Mac or the server). A field it cannot tell is left out, never guessed.
func agentDirectoryRuntime(row map[string]any) map[string]any {
	out := map[string]any{}
	if program := agentDirectoryProgramName(stringField(row["cli"])); program != "" {
		out["program"] = program
	}
	if model := strings.TrimSpace(stringField(row["model_id"])); model != "" {
		if effort := strings.TrimSpace(stringField(row["reasoning_effort"])); effort != "" {
			model += " · " + effort + " effort"
		}
		out["model"] = directoryText(model, 120)
	}
	place, provider := stringField(row["place"]), strings.ToLower(stringField(row["provider"]))
	yours, network := row["yours"] == true, strings.HasPrefix(stringField(row["id"]), "network:")
	switch {
	case row["terminal"] == true || (provider != "" && provider != "agentworks"):
		out["runs_as"] = "terminal (attached)"
	case place == "server":
		out["runs_as"] = "server agent"
	case place == "mac" || (yours && !network && IsLocalMode()):
		out["runs_as"] = "app chat"
	}
	switch {
	case place == "server":
		out["runs_on"] = "server"
	case yours && !network && IsLocalMode():
		out["runs_on"] = "this Mac"
	case place == "mac":
		if owner := strings.TrimSpace(stringField(row["owner"])); owner != "" && !yours {
			out["runs_on"] = directoryText(owner, 80) + "'s Mac"
		} else {
			out["runs_on"] = "your Mac"
		}
	}
	return out
}

// agentDirectoryProgramName gives every row the program's product name, whichever spelling registered it.
func agentDirectoryProgramName(cli string) string {
	switch strings.ToLower(strings.TrimSpace(cli)) {
	case "":
		return ""
	case "claude", "claude-code", "claude code":
		return "Claude Code"
	case "codex", "codex-cli":
		return "Codex"
	case "cursor", "cursor-cli", "cursor agent":
		return "Cursor"
	case "agy", "agy-cli", "antigravity":
		return "Antigravity"
	case "muse", "muse-cli":
		return "Muse"
	case "pi", "pi-cli":
		return "Pi"
	}
	return directoryText(strings.TrimSpace(cli), 40)
}

func agentDirectoryProjectKind(kind string) bool {
	return kind == "crew" || kind == "goal"
}

func agentDirectoryBoundedStrings(raw any, maxItems, maxBytes int) []string {
	out := []string{}
	add := func(name string) {
		if name = strings.TrimSpace(name); name != "" && len(out) < maxItems {
			out = append(out, directoryText(name, maxBytes))
		}
	}
	switch list := raw.(type) {
	case []string:
		for _, item := range list {
			add(item)
		}
	case []any:
		for _, item := range list {
			if text, ok := item.(string); ok {
				add(text)
			}
		}
	}
	return out
}

// agentDirectoryFunctionNames keeps only a project's function names (at most 10); call details come from the function.
func agentDirectoryFunctionNames(raw any) []string {
	names := []string{}
	add := func(name string) {
		if name = strings.TrimSpace(name); name != "" && len(names) < 10 {
			names = append(names, directoryText(name, 80))
		}
	}
	switch list := raw.(type) {
	case []map[string]any:
		for _, f := range list {
			add(stringField(f["name"]))
		}
	case []any:
		for _, f := range list {
			if m, ok := f.(map[string]any); ok {
				add(stringField(m["name"]))
			}
		}
	}
	return names
}

// agentDirectoryYouLabel is "you", with the account names this person is signed in as: on a Mac, each saved
// network sign-in (the name teammates see); on a server, the account's own username.
func agentDirectoryYouLabel(user string) string {
	names := []string{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name != "" && name != "unknown" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if IsLocalMode() {
		if connections, err := readDesktopConnections(user); err == nil {
			for _, connection := range connections {
				add(firstNonEmptyTrimmed(connection.User.Username, strings.SplitN(connection.User.Email, "@", 2)[0]))
			}
		}
	} else {
		add(shareOwnerLabel(user))
	}
	if len(names) == 0 {
		return "you"
	}
	return "you (" + strings.Join(names, ", ") + ")"
}

func directoryText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

func agentDirectoryContactFrequency(store agentMessageStore, user string) map[string]int {
	counts := map[string]int{}
	for _, conversation := range store.Conversations {
		for side, end := range conversation.Endpoints {
			if end.UserID != user {
				continue
			}
			peer := conversation.Endpoints[1-side].NamedAgentID
			if peer == "" {
				continue
			}
			for _, message := range conversation.Messages {
				if message.From == side && !serverAuthoredKind(message.Kind) {
					counts[peer]++
				}
			}
		}
	}
	return counts
}
