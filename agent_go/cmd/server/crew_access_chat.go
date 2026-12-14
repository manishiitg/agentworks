package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// crewAccessChatAction is the rest of a Mac Crew's Access page from its owner's own chat (owner, 3 Nov: everything on
// the screen also works from chat): the ways in, and who can message each agent. It reuses the screen's own paths:
// macAgentRows and pushMacSharedAgents, so the server's checks are the same.
func (api *StreamingAPI) crewAccessChatAction(ctx context.Context, project, action string, args map[string]any) (string, error) {
	out := func(value any) (string, error) {
		data, _ := json.Marshal(value)
		return string(data), nil
	}
	claims, binding, connection, err := api.desktopCrewChatBinding(ctx, project)
	if err != nil || binding.Mode != "relay" {
		if action == "links" && IsLocalMode() {
			if activeURL, method, ok := directRemote.ActiveURL(); ok && directRemote.AllowsProject(project) {
				link := strings.TrimRight(activeURL, "/") + "/projects/" + project
				return out(map[string]any{
					"mode":    "direct",
					"method":  method,
					"website": link,
					"phone":   link + " (scan the one-time QR code in Remote Control -> QR for phone on this Mac to sign in; direct links are QR-only)",
					"note":    "Direct tunnel on this Mac (no server). Nothing is kept online; reachable only while this Mac is awake.",
				})
			}
		}
		return "", fmt.Errorf("Turn on Remote Control first (manage_crew_sync reach_on)")
	}
	if action == "links" {
		link := binding.PeerServer + "/projects/" + binding.PeerProjectID
		return out(map[string]any{
			"website":           link,
			"phone":             link + " (open it on the phone, or scan the code in Share, Remote Control, QR for phone)",
			"chatgpt_or_claude": "Add " + binding.PeerServer + "/api/external/v1/mcp as a connector in ChatGPT or Claude, sign in, then say \"ask my project to…\".",
			"slack":             "Share, Slack, Connect sets it up; signing in to Slack is the person's own click.",
		})
	}
	rows, err := api.macAgentRows(ctx, claims, project)
	if err != nil {
		return "", err
	}
	shared := readMacSharedAgents(project)
	if action == "agents" {
		// In team is the Team record's (crew_team_in_team.go), read from the server.
		team, teamErr := liveCrewTeam(project)
		list := []map[string]any{}
		for _, row := range rows {
			item := map[string]any{"agent": row.Name, "purpose": row.Purpose, "in_team": false}
			if at := slices.IndexFunc(shared, func(agent macSharedAgent) bool { return agent.Tab == row.Tab }); at >= 0 {
				agent := shared[at]
				rule := team.agentRule(team.OwnerID, agent.Tab)
				item["in_team"] = teamErr == nil && team.On && team.agentInTeam(team.OwnerID, agent.Tab)
				item["when_others_ask"] = rule.WhenOthersAsk
				if agent.Address != "" {
					item["address_for_their_agents"] = "agent:" + agent.Address
				}
			}
			list = append(list, item)
		}
		return out(map[string]any{"agents": list})
	}
	name := strings.TrimSpace(externalArg(args, "agent"))
	at := slices.IndexFunc(rows, func(row macAgentRow) bool { return strings.EqualFold(row.Name, name) || row.Tab == name })
	if at < 0 {
		names := []string{}
		for _, row := range rows {
			names = append(names, row.Name)
		}
		return "", fmt.Errorf("No agent named %q. This project's agents: %s", name, strings.Join(names, ", "))
	}
	tab := rows[at].Tab
	next := slices.DeleteFunc(slices.Clone(shared), func(agent macSharedAgent) bool { return agent.Tab == tab })
	existing := macSharedAgent{Tab: tab}
	if at := slices.IndexFunc(shared, func(agent macSharedAgent) bool { return agent.Tab == tab }); at >= 0 {
		existing = shared[at]
	}
	// share / unshare is Team / Private (owner, 5 Nov): the owner's own choice in the Team record on the server. A share
	// carries the agent's purpose and the person's limits in the same change (a purpose lets teammates ask it, #7509).
	share := action == "share"
	change := crewTeamAgentRuleChange{InTeam: &share, FromChat: true}
	if share && agentSharingOn() {
		// share here already meant "their agents can message it": that is Shared now (#8179).
		mode := crewShareShared
		change = crewTeamAgentRuleChange{Share: &mode, FromChat: true}
	}
	if value, ok := args["when_others_ask"].(string); ok && share {
		change.WhenOthersAsk = &value
	}
	if purpose := strings.TrimSpace(rows[at].Purpose); share && purpose != "" {
		change.Purpose = &purpose
	}
	if err = api.setOwnAgentTeam(ctx, claims.UserID, macSharedAgentChatKey(project, tab), change); err != nil {
		return "", err
	}
	if !share {
		return api.crewAccessChatAction(ctx, project, "agents", nil)
	}
	existing.Audience = "team"
	next = append(next, existing)
	if _, _, err = api.pushMacSharedAgents(ctx, claims, project, binding, connection, rows, next); err != nil {
		return "", err
	}
	return api.crewAccessChatAction(ctx, project, "agents", nil)
}
