package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// crewTeamReachableAgent is one agent the viewer may discover and message as a Team member (PLAT-746-1034, owner
// 15 Nov: In team is an AgentBridge audience, the owner plus the Team's current members). The same rows feed bridge
// discovery, message admission and the right panel's Agents list, so they cannot disagree.
type crewTeamReachableAgent = apicontract.TeamReachableAgent

// crewTeamReachableAgents is the one answer to "which agents can this person reach in their Teams": for every Team
// that is on, whose owner is current, and where the viewer is the owner or a joined member (never only invited), the
// other people's registered agents that are In team. Only-me agents are never included. Every
// discovery and every send rechecks this at that moment, so leaving a Team ends access at once.
func crewTeamReachableAgents(ctx context.Context, viewer string) []crewTeamReachableAgent {
	out := []crewTeamReachableAgent{}
	if viewer == "" || !crewTeamAskerActive(viewer) {
		return out
	}
	root, err := crewroot.StateRoot()
	if err != nil {
		return out
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, err := readCrewTeam(entry.Name())
		if err != nil || !crewTeamReachOpen(t, viewer) {
			continue
		}
		out = append(out, crewTeamReachableIn(ctx, t, viewer)...)
	}
	return out
}

// crewTeamReachOpen: the Team is on, its owner current and active, and the viewer is in it (owner or joined member)
// with an active account: a disabled teammate's tokens and agents reach nothing, on every reach and offline-copy path.
func crewTeamReachOpen(t crewTeam, viewer string) bool {
	return t.On && crewTeamMemberCurrent(t, viewer) && t.OwnerID != "" && ownerOfCrewProjectID(t.ProjectID) == t.OwnerID && crewTeamAccountActive(t.OwnerID)
}

// crewTeamOwnerReach: the viewer is the current, active owner of this Team record, whether or not the Team is on.
// The viewer is always the server-derived caller (publishedAsker of the sending endpoint): the person's own agents
// carry that person's ID, while another person's agent, or a guest asking through a published agent, does not.
func crewTeamOwnerReach(t crewTeam, viewer string) bool {
	return viewer != "" && viewer == t.OwnerID && ownerOfCrewProjectID(t.ProjectID) == t.OwnerID && crewTeamAccountActive(t.OwnerID)
}

// crewTeamRowAudience is who a registered agent row answers besides its own person (owner, 15 Nov: "only me, chosen
// people or the whole team"): only_me while the Team is off or the row is not In team, otherwise the row's
// whole_team or chosen choice. Only me is In team off, not a third stored value.
func crewTeamRowAudience(t crewTeam, a crewTeamRegisteredAgent) string {
	if !t.On || !a.InTeam {
		return "only_me"
	}
	return a.Rule.audienceName()
}

// crewTeamSourceRowAdmits is the one admission for a person's own source agent (nonrecursive):
// the row's own person whatever the Team or audience (Team off and only_me included) while they are the primary owner
// or a saved person on the Team; anyone else exactly as crewTeamReachRow. viewer is always the server-derived caller, never a request field. Access comes from this row
// only, never from another home's default agent.
func crewTeamSourceRowAdmits(t crewTeam, viewer string, row crewTeamRegisteredAgent) bool {
	// Team off keeps people saved; removing the maker from the Team ends their own row's copy.
	saved := viewer == t.OwnerID || slices.ContainsFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == viewer && !p.Invited }) || crewServerProjectBuilder(t.ProjectID, viewer)
	if viewer != "" && viewer == row.OwnerID && saved && crewTeamAccountActive(viewer) {
		return true
	}
	// An online project's agent, changed by the person who made it (crewTeamRuleActor).
	if project, ok := crewTeamMemberProjectID(viewer); ok && viewer == row.OwnerID && t.hasProject(project) {
		return true
	}
	// The maker's own agent in an online project the Team uses (owner project:<id>/<maker>). Live 2 Dec: its maker could
	// not ask it at all, because discovery leaves a maker's own rows out and this check only matched OwnerID == viewer.
	if viewer != "" && crewTeamProjectMaker(row.OwnerID) == viewer && saved && crewTeamAccountActive(viewer) {
		if project, ok := crewTeamMemberProjectID(row.OwnerID); ok && t.hasProject(project) {
			return true
		}
	}
	return crewTeamReachRow(t, viewer, row)
}

// crewTeamReachRow is the one per-row admission check (nonrecursive): the Team is open to the viewer, and the row is
// someone else's, In team (for this viewer: the whole Team or chosen people including them), owned by a current active
// member. Discovery and every send use it. A terminal row's
// transport check is applied separately: a changed binding refuses, while a valid disconnected stream is offline.
func crewTeamReachRow(t crewTeam, viewer string, row crewTeamRegisteredAgent) bool {
	if _, isProject := crewTeamMemberProjectID(row.OwnerID); isProject {
		maker := crewTeamProjectMaker(row.OwnerID)
		if maker == "" || maker == viewer {
			return false // an online project's agent is its maker's; the bare project identity owns none
		}
		if !crewTeamReachOpen(t, viewer) || !crewTeamMemberCurrent(t, row.OwnerID) {
			return false
		}
		// The project's own record decides (#4940, #6102): active Team membership (above) AND its rule.
		row = t.withProjectRecord(row)
		return row.InTeam && row.Rule.chosen(viewer)
	}
	return crewTeamReachOpen(t, viewer) && row.InTeam && row.Rule.chosen(viewer) && row.OwnerID != "" && row.OwnerID != viewer && crewTeamMemberCurrent(t, row.OwnerID)
}

// crewTeamReachableIn is one Team's reachable agents for the viewer.
func crewTeamReachableIn(ctx context.Context, t crewTeam, viewer string) []crewTeamReachableAgent {
	return crewTeamReachableFrom(ctx, t, viewer, nil)
}

// crewTeamReachableFrom is crewTeamReachableIn over an already-read discovery (people), so a reader that has it (the
// Team tab, the header's live view) applies the same rows without a second discovery. nil reads it here.
func crewTeamReachableFrom(ctx context.Context, t crewTeam, viewer string, people []crewTeamAgentsPerson) []crewTeamReachableAgent {
	out := []crewTeamReachableAgent{}
	if !crewTeamReachOpen(t, viewer) {
		return out // every caller gets the gate, not only crewTeamReachableAgents
	}
	if people == nil {
		people = teamAgentsByPersonWithDefault(ctx, t, viewer, crewOwnerDefaultAgentKeyCtx(ctx, t.ProjectID))
	}
	var termLookup *crewTeamTerminalLookup
	if scope := crewTeamRequestScopeFrom(ctx, viewer); scope != nil && scope.termLookup != nil {
		termLookup = scope.termLookup
	} else {
		var reachTerminals []crewTeamRegisteredAgent
		for _, p := range people {
			if p.UserID == viewer || !crewTeamMemberCurrent(t, p.UserID) {
				continue
			}
			for _, a := range p.Agents {
				if registered, ok := t.Agents[a.ID]; a.ID != "" && ok && registered.OwnerID == p.UserID && registered.Kind == "terminal" && crewTeamReachRow(t, viewer, registered) {
					reachTerminals = append(reachTerminals, registered)
				}
			}
		}
		termLookup = &crewTeamTerminalLookup{}
		termLookup.preloadForTerminals(ctx, reachTerminals)
	}
	for _, p := range people {
		if p.UserID == viewer || !crewTeamMemberCurrent(t, p.UserID) {
			continue
		}
		personStart := len(out)
		var meta []teamReachHierarchyMeta
		for _, a := range p.Agents {
			registered, ok := t.Agents[a.ID]
			if a.ID == "" || !ok || registered.OwnerID != p.UserID || !crewTeamReachRow(t, viewer, registered) {
				continue
			}
			registered = t.withProjectRecord(registered) // chat level, audience and readable as the project's record has them

			online, address := !crewTeamAgentOnMac(t, p.UserID) || p.MacOn || a.PlaceServer, crewTeamAgentBridgeAddress(registered.OwnerID, a.ID)
			since := time.Time{}
			if !online {
				since = crewPersonMacOffSince(p.UserID, t.ProjectID)
			}
			if registered.Kind == "terminal" {
				named, err := currentCrewTeamTerminalWithLookup(ctx, t, registered, func() (string, bool) { return crewMacPairForTeam(registered.OwnerID, t) }, termLookup)
				if err != nil {
					continue
				} // rebound is refused, never ordinary offline
				online = namedAgentOnline(named)
				address = "agent:" + shareOwnerLabel(registered.OwnerID) + "/" + named.Name
				since = namedAgentOffSince(named, online)
			}
			row := crewTeamReachableAgent{UserAvatarFields: avatarFieldsFor(p.UserID, t.ProjectID), Team: t.ProjectID, TeamName: t.Name, ID: a.ID, Kind: "agent", Purpose: a.Purpose, Examples: a.Examples, Name: firstNonEmptyTrimmed(a.Name, "Agent"), PersonID: p.UserID, Person: p.Name, Place: a.Place, MachineKind: a.MachineKind, MachineName: a.MachineName,
				Online: online, OfflineSince: since, Activity: a.Activity, ChatShare: registered.Rule.ChatShare, Audience: crewTeamRowAudience(t, registered), Address: address, TaskState: crewAgentRequestState(ctx, registered)}
			row.ChatReadable = crewTeamChatReadable(t, registered)
			row.Terminal = registered.Kind == "terminal"
			if project, isProject := crewTeamMemberProjectID(p.UserID); isProject {
				row.OnlineProject, row.Person = project, crewTeamProjectAgentPerson(p.Name, p.UserID)
			}
			if !online {
				row.OfflineLine = crewTeamOfflineLine(row)
			}
			out = append(out, row)
			meta = append(meta, teamReachHierarchyMeta{scope: p.UserID, tab: a.Tab, parentTab: a.forkedFrom, worker: a.worker})
		}
		if parents, workers := annotateTeamReachableHierarchy(out[personStart:], meta); parents > 0 || workers > 0 {
			logOnChange("team_reach_hierarchy|"+t.ProjectID+"|"+viewer+"|"+p.UserID, "[TEAM_AGENT_REACH] project=%s viewer=%s owner=%s event=hierarchy rows=%d parents=%d workers=%d", t.ProjectID, viewer, p.UserID, len(meta), parents, workers)
		}
	}
	return out
}

type teamReachHierarchyMeta struct {
	scope     string
	tab       string
	parentTab string
	worker    bool
}

// annotateTeamReachableHierarchy populates parent, children, worker, and workers over already-admitted Team rows
// (#5823). Parents and children are resolved strictly within the admitted rows of the same owner scope so Only-me or
// non-chosen agents are never leaked.
func annotateTeamReachableHierarchy(rows []crewTeamReachableAgent, meta []teamReachHierarchyMeta) (parentsCount, workersCount int) {
	if len(rows) == 0 || len(rows) != len(meta) {
		return 0, 0
	}
	type scopeTab struct{ scope, tab string }
	nameByKey := make(map[scopeTab]string, len(rows))
	for i, m := range meta {
		if m.tab != "" && rows[i].Name != "" {
			nameByKey[scopeTab{m.scope, m.tab}] = rows[i].Name
		}
	}
	childrenByParent := map[scopeTab][]string{}
	workersByParent := map[scopeTab][]string{}
	for i, m := range meta {
		if m.parentTab == "" {
			continue
		}
		parentKey := scopeTab{m.scope, m.parentTab}
		parentName, admitted := nameByKey[parentKey]
		if !admitted {
			continue
		}
		rows[i].Parent = parentName
		parentsCount++
		if m.worker {
			rows[i].Worker = true
			workersCount++
		}
		if rows[i].Name != "" {
			if !slices.Contains(childrenByParent[parentKey], rows[i].Name) {
				childrenByParent[parentKey] = append(childrenByParent[parentKey], rows[i].Name)
			}
			if rows[i].Worker && !slices.Contains(workersByParent[parentKey], rows[i].Name) {
				workersByParent[parentKey] = append(workersByParent[parentKey], rows[i].Name)
			}
		}
	}
	for i, m := range meta {
		if m.tab == "" {
			continue
		}
		key := scopeTab{m.scope, m.tab}
		if kids := childrenByParent[key]; len(kids) > 0 {
			slices.Sort(kids)
			rows[i].Children = kids
		}
		if workers := workersByParent[key]; len(workers) > 0 {
			slices.Sort(workers)
			rows[i].Workers = workers
		}
	}
	return parentsCount, workersCount
}

// crewTeamOwnSourceRows are the viewer's own source agents in one Team, admitted by crewTeamSourceRowAdmits (Only me
// and Team off included, while the viewer is a saved maker). They are never part of discovery (a person's own agents
// are listed as their own elsewhere); admission uses them so the maker's own source address
// reaches its own copy. No Home or default agent access comes from these rows.
func crewTeamOwnSourceRows(ctx context.Context, t crewTeam, viewer string) []crewTeamReachableAgent {
	if viewer == "" || !crewTeamAccountActive(viewer) {
		return nil
	}
	ids := []string{}
	for id, registered := range t.Agents {
		if (registered.OwnerID == viewer || crewTeamProjectMaker(registered.OwnerID) == viewer) && crewTeamSourceRowAdmits(t, viewer, registered) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	listed, macOn := map[string]crewTeamAgent{}, false
	for _, p := range teamAgentsByPersonWithDefault(ctx, t, viewer, crewOwnerDefaultAgentKeyCtx(ctx, t.ProjectID)) {
		if p.UserID == viewer {
			macOn = p.MacOn
		}
		if p.UserID == viewer || crewTeamProjectMaker(p.UserID) == viewer {
			for _, a := range p.Agents {
				listed[a.ID] = a
			}
		}
	}
	onMac := crewTeamAgentOnMac(t, viewer)
	var ownTerminals []crewTeamRegisteredAgent
	for _, id := range ids {
		if registered := t.Agents[id]; registered.Kind == "terminal" {
			ownTerminals = append(ownTerminals, registered)
		}
	}
	termLookup := &crewTeamTerminalLookup{}
	termLookup.preloadForTerminals(ctx, ownTerminals)
	out := []crewTeamReachableAgent{}
	var meta []teamReachHierarchyMeta
	for _, id := range ids {
		registered := t.Agents[id]
		// Not listed now (Team off for a member, Mac metadata missing): treat the source as away so the copy answers.
		a, isListed := listed[id]
		online, address := isListed && (!onMac || macOn || a.PlaceServer), crewTeamAgentBridgeAddress(viewer, id)
		since := time.Time{}
		if !online {
			since = crewPersonMacOffSince(viewer, t.ProjectID)
		}
		if registered.Kind == "terminal" {
			named, err := currentCrewTeamTerminalWithLookup(ctx, t, registered, func() (string, bool) { return crewMacPairForTeam(registered.OwnerID, t) }, termLookup)
			if err != nil {
				continue
			}
			online = namedAgentOnline(named)
			address = "agent:" + shareOwnerLabel(viewer) + "/" + named.Name
			since = namedAgentOffSince(named, online)
		}
		row := crewTeamReachableAgent{UserAvatarFields: avatarFieldsFor(viewer, t.ProjectID), Team: t.ProjectID, TeamName: t.Name, ID: id, Kind: "agent", Purpose: a.Purpose, Examples: a.Examples, Name: firstNonEmptyTrimmed(a.Name, registered.Name, "Agent"), PersonID: viewer, Place: registered.Place,
			Online: online, OfflineSince: since, Activity: a.Activity, ChatShare: registered.Rule.ChatShare, Audience: crewTeamRowAudience(t, registered), Address: address, TaskState: crewAgentRequestState(ctx, registered)}
		row.ChatReadable = crewTeamChatReadable(t, registered)
		row.Terminal = registered.Kind == "terminal"
		if project, isProject := crewTeamMemberProjectID(registered.OwnerID); isProject {
			// An online project's agent runs on the server around the clock, as its project identity.
			row.Online, row.OfflineSince, row.PersonID, row.OnlineProject = true, time.Time{}, registered.OwnerID, project
			row.Address = crewTeamAgentBridgeAddress(registered.OwnerID, id)
			row.Purpose = firstNonEmptyTrimmed(row.Purpose, registered.Purpose)
		}
		if !row.Online {
			row.OfflineLine = crewTeamOfflineLine(row)
		}
		out = append(out, row)
		meta = append(meta, teamReachHierarchyMeta{scope: registered.OwnerID, tab: a.Tab, parentTab: a.forkedFrom, worker: a.worker})
	}
	annotateTeamReachableHierarchy(out, meta)
	return out
}

// GET /api/crew-team-reach: the signed-in person's reachable Team agents (draft read endpoint for the panel and the
// bridge directory; PLAT-746-1034).
func (api *StreamingAPI) handleCrewTeamReach(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" || claims.Scope != "" {
		externalError(w, 401, "unauthenticated", "Sign in to see your Team's agents.")
		return
	}
	agents := crewTeamReachableAgents(r.Context(), claims.UserID)
	if previous, ok := crewTeamReachLogged.Swap(claims.UserID, len(agents)); !ok || previous != len(agents) {
		log.Printf("[TEAM_AGENT_REACH] caller=%s event=discover via=read team_agents=%d", claims.UserID, len(agents))
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, map[string]any{"agents": agents})
}

var crewTeamReachLogged sync.Map

// namedAgentOffSince is when an offline AgentBridge agent was last live (zero while online), never earlier than server
// start, so a just-restarted server counts every agent as recently away rather than long gone (#3194).
func namedAgentOffSince(a namedMessageAgent, online bool) time.Time {
	if online {
		return time.Time{}
	}
	if a.LastOnlineAt.After(crewServerStartedAt) {
		return a.LastOnlineAt
	}
	return crewServerStartedAt
}

// crewTeamOfflineLine is what people see under an offline agent (#3194): Away first, then how long, and the asker's
// choice. Nothing answers for an offline agent; the asker waits or reads its chat.
func crewTeamOfflineLine(row crewTeamReachableAgent) string {
	off := time.Since(row.OfflineSince)
	if off < crewTeamAwayGrace {
		return "Away · asks wait for it"
	}
	line := "Offline for " + crewTeamOfflineFor(off)
	if row.ChatReadable {
		return line + " · asker chooses: wait, or read its chat"
	}
	return line + " · asks wait for it"
}

// The right panel does not maintain a second audience: decorate only rows from
// the same reach answer used by bridge discovery and message admission.
type crewTeamPanelReach = apicontract.TeamPanelReachableAgent

// crewTeamPanelReachFrom projects reach rows already resolved in this request; nil resolves them.
func crewTeamPanelReachFrom(ctx context.Context, t crewTeam, viewer string, people []crewTeamAgentsPerson, reachRows []crewTeamReachableAgent) []crewTeamPanelReach {
	return crewTeamPanelReachFromWithDetail(ctx, t, viewer, people, reachRows, crewTeamLiveDetail{})
}

func crewTeamPanelReachFromWithDetail(ctx context.Context, t crewTeam, viewer string, people []crewTeamAgentsPerson, reachRows []crewTeamReachableAgent, detail crewTeamLiveDetail) []crewTeamPanelReach {
	out := []crewTeamPanelReach{}
	if !crewTeamReachOpen(t, viewer) {
		return out
	}
	preview := detail.preview
	if preview == nil {
		preview = crewTeamAgentMessagePreviews(ctx, t, crewTeamActivityPostsForCtx(ctx, t, viewer))
	}
	workContext := detail.workContext
	if workContext == nil {
		workContext = crewTeamAgentWorkContexts(ctx, t, viewer)
	}
	overlaps := detail.overlaps
	if overlaps == nil {
		overlaps = crewTeamComputeOverlaps(ctx, t, people, viewer, workContext)
	}
	byID := map[string]crewTeamAgent{}
	for _, person := range people {
		for _, agent := range person.Agents {
			byID[agent.ID] = agent
		}
	}
	if reachRows == nil {
		reachRows = crewTeamReachableFrom(ctx, t, viewer, people)
	}
	for _, row := range reachRows {
		projected := crewTeamPanelReach{TeamReachableAgent: row}
		if agent, ok := byID[row.ID]; ok {
			projected.SidebarMessagePreview = preview(row.PersonID, agent)
			projected.WorkContext = workContext(row.PersonID, agent)
			projected.Overlaps = overlaps[row.ID]
		}
		out = append(out, projected)
	}
	return out
}
