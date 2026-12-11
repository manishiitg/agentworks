package server

import (
	"context"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// The panel receives only runtime labels from the ordinary directory projection,
// never the helper's owner-status, organization, paths or account data.
type crewTeamPanelRuntime = apicontract.TeamPanelRuntime

type crewTeamPanelRuntimeKey struct {
	api         *StreamingAPI
	owner, chat string
}
type crewTeamPanelRuntimeEntry struct {
	labels  crewTeamPanelRuntime
	expires time.Time
}

var crewTeamPanelRuntimeCache = struct {
	sync.Mutex
	entries map[crewTeamPanelRuntimeKey]crewTeamPanelRuntimeEntry
}{entries: map[crewTeamPanelRuntimeKey]crewTeamPanelRuntimeEntry{}}

func crewTeamPanelRuntimeFor(ctx context.Context, viewer string, out *crewTeamTabReply) {
	crewTeamPanelRuntimeForTeam(ctx, out.Team, viewer, out)
}

// crewTeamPanelRuntimeForTeam uses the caller's already-loaded live crewTeam
// record instead of re-decoding team.json on cache misses (#7004) and batches
// own terminal claims via crewTeamTerminalLookup (#7065).
func crewTeamPanelRuntimeForTeam(ctx context.Context, team crewTeam, viewer string, out *crewTeamTabReply) {
	api := runningServerAPI
	if api == nil {
		return
	}
	rows := []map[string]interface{}{}
	targets := []*crewTeamPanelRuntime{}
	keys := []crewTeamPanelRuntimeKey{}
	agentIDs := []string{}
	now := time.Now()
	cache := &crewTeamPanelRuntimeCache
	cache.Lock()
	for key, entry := range cache.entries {
		if !now.Before(entry.expires) {
			delete(cache.entries, key)
		}
	}
	add := func(owner, chat, agentID string, row map[string]interface{}, target *crewTeamPanelRuntime) {
		key := crewTeamPanelRuntimeKey{api: api, owner: owner, chat: chat}
		if entry, ok := cache.entries[key]; ok {
			*target = entry.labels
			return
		}
		rows = append(rows, row)
		targets = append(targets, target)
		keys = append(keys, key)
		agentIDs = append(agentIDs, agentID)
	}
	// Audience is freshly resolved by /tab before this function. Cache only the
	// four display strings: a cached label never creates a row or admits a viewer.
	for i := range out.Reachable {
		row := &out.Reachable[i]
		owner, chat := row.PersonID, row.Address
		for _, agent := range out.Agents {
			if agent.ID == row.ID {
				owner, chat = agent.OwnerID, agent.Key
				break
			}
		}
		add(owner, chat, row.ID, map[string]interface{}{"id": row.Address}, &row.TeamPanelRuntime)
	}
	for i := range out.Agents {
		row := &out.Agents[i]
		if !row.Mine {
			continue
		}
		add(row.OwnerID, row.Key, row.ID, map[string]interface{}{"id": row.Address, "chat_id": row.Key, "yours": true, "team_agent_id": row.ID}, &row.TeamPanelRuntime)
	}
	cache.Unlock()
	if len(rows) == 0 {
		return
	}
	var knownTeam *crewTeam
	hasTeam := team.ProjectID != ""
	if hasTeam {
		knownTeam = &team
	}
	// The shared helper may read manifests/providers per row. Streaming /tab
	// refreshes reuse labels for 30 seconds, never repeating that work per chunk.
	admitted := make([]crewTeamReachableAgent, 0, len(out.Reachable))
	for _, row := range out.Reachable {
		admitted = append(admitted, row.TeamReachableAgent)
	}
	api.annotateAgentRuntimeInfoFromReachWithTeamLabelsOnly(ctx, viewer, rows, admitted, knownTeam)
	// Own terminal rows are not in the other-members reach set. Match only the
	// already-admitted own registry row through the canonical current terminal binding (including a same-session reattach).
	if hasTeam {
		var ownTerminals []crewTeamRegisteredAgent
		for _, row := range rows {
			id, _ := row["team_agent_id"].(string)
			if registered, ok := team.Agents[id]; ok && registered.OwnerID == viewer && registered.Terminal != nil {
				ownTerminals = append(ownTerminals, registered)
			}
		}
		if len(ownTerminals) > 0 {
			var termLookup *crewTeamTerminalLookup
			if scope := crewTeamRequestScopeFrom(ctx, viewer); scope != nil && scope.termLookup != nil {
				termLookup = scope.termLookup
			} else {
				termLookup = &crewTeamTerminalLookup{}
				termLookup.preloadForTerminals(ctx, ownTerminals)
			}
			for _, row := range rows {
				id, _ := row["team_agent_id"].(string)
				registered, ok := team.Agents[id]
				if !ok || registered.OwnerID != viewer || registered.Terminal == nil {
					continue
				}
				if named, err := currentCrewTeamTerminalWithLookup(ctx, team, registered, func() (string, bool) { return crewMacPairForTeam(registered.OwnerID, team) }, termLookup); err == nil {
					projectAgentHelper(row, named)
				}
			}
		}
	}

	expires := time.Now().Add(30 * time.Second)
	cache.Lock()
	defer cache.Unlock()
	for i, row := range rows {
		labels := crewTeamPanelRuntime{}
		labels.ClientBuild, _ = row["client_build"].(string)
		labels.UpdateNeeded, _ = row["update_needed"].(bool)
		labels.CLI, _ = row["cli"].(string)
		labels.Engine, _ = row["engine"].(string)
		labels.ModelID, _ = row["model_id"].(string)
		labels.ReasoningEffort, _ = row["reasoning_effort"].(string)
		// A teammate's terminal chat has no directory runtime row for this viewer;
		// its Team record still names the program (Claude Code or Codex), only that.
		if labels.CLI == "" && labels.Engine == "" && hasTeam {
			if registered, ok := team.Agents[agentIDs[i]]; ok && registered.Terminal != nil {
				labels.CLI = providerAccountProductName(registered.Terminal.Provider)
			}
		}
		*targets[i] = labels
		cache.entries[keys[i]] = crewTeamPanelRuntimeEntry{labels: labels, expires: expires}
	}
}
