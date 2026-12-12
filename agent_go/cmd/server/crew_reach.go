package server

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// crewReach is what an agent inside a Crew may list and start a message or function call to: its own
// Crew, that Crew's Team, any Crew saved in linked_projects (one-way, agents-only, optionally narrowed
// to specific agents via linked_project_agents, re-checked for live access), any Crew tagged with # in
// the current turn (with their agents and Team agents), and any specific single agent admitted for this
// turn via # project -> agent drill-down.
// The person's other Crews and other Teams stay hidden and refused; other people's shared agents and Relays are unchanged.
type crewReach struct {
	roots                 map[string]bool            // this Crew, all-agents linked_projects, and this turn's #-referenced Crews
	projects              map[string]bool            // their project IDs, each one's paired copy (Mac or server) and the Team a home belongs to
	scopedProjects        map[string]map[string]bool // scoped linked_projects (keyed by canonical root and project ID) -> lowercased allowed agent IDs
	machineProjects       map[string]bool            // cross-machine links ("ssh:<connID>:<projectID>" or "device:<deviceID>:<projectID>")
	scopedMachineProjects map[string]map[string]bool // scoped cross-machine links -> lowercased allowed agent selectors
	turnAgents            map[string]bool            // one-turn single-agent targets/IDs admitted via # drill-down (lowercased)
}

// crewReachNote is the one refusal line.
const crewReachNote = "This agent isn't in this project, its Team, or a linked project. Link its project (or tag it with # in your message for one turn), or ask from that project."

type turnReachRefsKey struct{}
type turnAgentRefsKey struct{}

// withTurnReachReferences attaches the current turn's authorized #project references
// so crewReachFrom admits those projects for this turn only.
func withTurnReachReferences(ctx context.Context, paths []string) context.Context {
	if len(paths) == 0 {
		return ctx
	}
	return context.WithValue(ctx, turnReachRefsKey{}, slices.Clone(paths))
}

func turnReachReferences(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	refs, _ := ctx.Value(turnReachRefsKey{}).([]string)
	return refs
}

// withTurnAgentReferences attaches the current turn's server-verified single-agent
// targets/IDs admitted via # project -> agent drill-down (without granting reach to
// the rest of that project).
func withTurnAgentReferences(ctx context.Context, targets []string) context.Context {
	if len(targets) == 0 {
		return ctx
	}
	return context.WithValue(ctx, turnAgentRefsKey{}, slices.Clone(targets))
}

func turnAgentReferences(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	refs, _ := ctx.Value(turnAgentRefsKey{}).([]string)
	return refs
}

// crewReachFrom is the reach of the Crew at here. nil means no limit: outside a Crew (MCP).
func crewReachFrom(ctx context.Context, here string) (*crewReach, error) {
	here = strings.TrimSpace(here)
	if here == "" {
		return nil, nil
	}
	savedLinks, err := readSavedLinkedProjectConfigs(ctx, here)
	if err != nil {
		return nil, err
	}
	savedMachineLinks, err := readSavedLinkedMachineProjects(ctx, here)
	if err != nil {
		return nil, err
	}
	if IsLocalMode() {
		owner := ""
		if claims := GetUserFromContext(ctx); claims != nil && strings.TrimSpace(claims.UserID) != "" {
			owner = claims.UserID
		} else if crewOwner, ok := crewProjectOwnerID(here); ok && crewOwner != "" {
			owner = crewOwner
		} else {
			owner = GetDefaultUserID()
		}
		savedMachineLinks = maybeAutoMigrateSSHLinks(ctx, owner, here, savedMachineLinks, false)
		if mirrored := mirroredUnifiedMachineLinksFor(ctx, owner, crewProjectIDOfRoot(here)); len(mirrored) > 0 {
			seenKeys := make(map[string]bool, len(savedMachineLinks))
			for _, m := range savedMachineLinks {
				seenKeys[m.reachKey()] = true
			}
			for _, m := range mirrored {
				if !seenKeys[m.reachKey()] {
					seenKeys[m.reachKey()] = true
					savedMachineLinks = append(savedMachineLinks, m)
				}
			}
		}
	}
	roots := make([]string, 0, 1+len(savedLinks)+len(turnReachReferences(ctx)))
	roots = append(roots, here)
	r := &crewReach{
		roots:                 map[string]bool{},
		projects:              map[string]bool{},
		scopedProjects:        map[string]map[string]bool{},
		machineProjects:       map[string]bool{},
		scopedMachineProjects: map[string]map[string]bool{},
		turnAgents:            map[string]bool{},
	}
	for _, saved := range savedMachineLinks {
		allowed, reason := savedLinkedMachineProjectAccessible(ctx, here, saved)
		if !allowed {
			log.Printf("[CREW_LINK] event=saved_machine_link_skipped source=%s target=%s reason=%s", canonicalCrewWorkspaceRoot(here), saved.reachKey(), reason)
			continue
		}
		key := saved.reachKey()
		if saved.Side == linkedMachineSideSSH {
			logOnChange("crew_reach_ssh_fallback|"+canonicalCrewWorkspaceRoot(here)+"|"+key, "[CREW_REACH] event=machine_ssh_link source=%s target=%s reason=offline_fallback", canonicalCrewWorkspaceRoot(here), key)
		}
		if len(saved.Agents) == 0 {
			r.machineProjects[key] = true
			// The linked Mac project's Team is this machine project's Team too (#7028).
			if saved.Side == linkedMachineSideDevice && saved.Team != nil && saved.Team.ID != "" {
				r.projects[saved.Team.ID] = true
			}
			continue
		}
		allowSet := make(map[string]bool, len(saved.Agents))
		for _, id := range saved.Agents {
			if clean := strings.ToLower(strings.TrimSpace(id)); clean != "" {
				allowSet[clean] = true
			}
		}
		if len(allowSet) == 0 {
			r.machineProjects[key] = true
			continue
		}
		r.scopedMachineProjects[key] = allowSet
	}
	for _, saved := range savedLinks {
		resolved, allowed, reason := savedLinkedProjectAccessible(ctx, here, saved.Root)
		if !allowed {
			log.Printf("[CREW_LINK] event=saved_link_skipped source=%s target=%s reason=%s", canonicalCrewWorkspaceRoot(here), saved.Root, reason)
			continue
		}
		if len(saved.Agents) == 0 {
			roots = append(roots, resolved)
			continue
		}
		allowSet := make(map[string]bool, len(saved.Agents))
		for _, id := range saved.Agents {
			if clean := strings.ToLower(strings.TrimSpace(id)); clean != "" {
				allowSet[clean] = true
			}
		}
		if len(allowSet) == 0 {
			roots = append(roots, resolved)
			continue
		}
		canonical := canonicalCrewWorkspaceRoot(resolved)
		if canonical != "" {
			r.scopedProjects[canonical] = allowSet
			if id := crewProjectIDOfRoot(canonical); id != "" {
				r.scopedProjects[id] = allowSet
				if pair, e := crewroot.ReadSync(id); e == nil && pair != nil && pair.PeerProjectID != "" {
					r.scopedProjects[pair.PeerProjectID] = allowSet
				}
			}
		}
	}
	for _, turnRef := range turnReachReferences(ctx) {
		if side, scopeID, targetProjectID, ok := parseLinkedMachineTarget(turnRef); ok {
			if key := linkedMachineReachKey(side, scopeID, targetProjectID); key != "" {
				r.machineProjects[key] = true
			}
			continue
		}
		roots = append(roots, turnRef)
	}

	for _, root := range roots {
		root = canonicalCrewWorkspaceRoot(root)
		if root == "" {
			continue
		}
		r.roots[root] = true
		id := crewProjectIDOfRoot(root)
		if id == "" {
			continue
		}
		r.projects[id] = true
		if pair, e := crewroot.ReadSync(id); e == nil && pair != nil {
			r.projects[pair.PeerProjectID] = true
		}
		// The Teams an online project joined are its Team too (#3664).
		for _, t := range crewTeamsJoinedBy(id) {
			r.projects[t.ProjectID] = true
		}
	}
	for _, target := range turnAgentReferences(ctx) {
		if clean := strings.ToLower(strings.TrimSpace(target)); clean != "" {
			r.turnAgents[clean] = true
		}
	}
	return r, nil
}

// crewReachCaller is the Crew a caller works in, or "" when the reach does not apply: watchers, workflow steps and
// connections from outside a Crew. A Crew tab that sends through AgentBridge keeps its Crew.
func crewReachCaller(caller triggerLinkCaller) string {
	if caller.ConditionJob != "" || caller.Stamp.Type != triggerCallerCrew && caller.BridgeHosted == nil {
		return ""
	}
	return strings.TrimSpace(caller.Path)
}

func (r *crewReach) crew(path, id string) bool {
	return r.roots[canonicalCrewWorkspaceRoot(path)] || id != "" && r.projects[id]
}

func (r *crewReach) scopedAllowSet(path, id string) map[string]bool {
	if r == nil || len(r.scopedProjects) == 0 {
		return nil
	}
	if canonical := canonicalCrewWorkspaceRoot(path); canonical != "" {
		if set := r.scopedProjects[canonical]; len(set) > 0 {
			return set
		}
	}
	if id = strings.TrimSpace(id); id != "" {
		if set := r.scopedProjects[id]; len(set) > 0 {
			return set
		}
	}
	return nil
}

func (r *crewReach) hasScopedProject(path, id string) bool {
	return len(r.scopedAllowSet(path, id)) > 0
}

func (r *crewReach) allowsScopedAgent(path, id string, candidates ...string) bool {
	allow := r.scopedAllowSet(path, id)
	if len(allow) == 0 {
		return false
	}
	for _, c := range candidates {
		if clean := strings.ToLower(strings.TrimSpace(c)); clean != "" && allow[clean] {
			return true
		}
	}
	return false
}

func (r *crewReach) allowsMachineAgent(side, scopeID, projectID string, candidates ...string) bool {
	if r == nil {
		return false
	}
	key := linkedMachineReachKey(side, scopeID, projectID)
	if key == "" {
		return false
	}
	if r.machineProjects[key] {
		return true
	}
	allow := r.scopedMachineProjects[key]
	if len(allow) == 0 {
		return false
	}
	return machineSelectorMatchesAllowSet(allow, projectID, candidates)
}

func (r *crewReach) allowsTurnAgent(candidates ...string) bool {
	if r == nil || len(r.turnAgents) == 0 {
		return false
	}
	for _, c := range candidates {
		if clean := strings.ToLower(strings.TrimSpace(c)); clean != "" && r.turnAgents[clean] {
			return true
		}
	}
	return false
}

func directoryRowAgentCandidates(row map[string]any) []string {
	return append([]string{
		stringField(row["chat_id"]),
		stringField(row["agent_id"]),
		stringField(row["target"]),
		stringField(row["id"]),
		stringField(row["agent_name"]),
	}, agentDirectoryAddresses(row)...)
}

// places says whether any of ids names a Crew, and whether one of them is in reach.
func (r *crewReach) places(ids ...string) (placed, in bool) {
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			placed = true
			if r.projects[id] {
				return true, true
			}
		}
	}
	return placed, false
}

// namedAgentCrews are the Crews a registered agent works in: a Crew tab, an app chat (and its Mac copy), or a native
// chat joined to a Crew.
func namedAgentCrews(a namedMessageAgent, terminals map[string]string) []string {
	out := []string{terminals[a.ID]}
	if a.Hosted != nil {
		out = append(out, a.Hosted.Project)
	}
	if a.Attachment != nil && a.Attachment.RuntimeInfo != nil {
		out = append(out, a.Attachment.RuntimeInfo.CrewID, a.Attachment.RuntimeInfo.TeamProject)
	}
	return out
}

// keepsRow decides a directory row other than a Crew's own row. appCrews maps this Mac's app chat names to their Crew.
// The person's agents in no Crew (their own CLI chats) stay.
func (r *crewReach) keepsRow(row map[string]any, named map[string]namedMessageAgent, terminals, appCrews map[string]string) bool {
	switch stringField(row["kind"]) {
	case "crew", "crew_agent":
		return true // Crew rows are decided where they are built; crew_agent rows are other people's shared Crews
	}
	candidates := directoryRowAgentCandidates(row)
	if r.allowsTurnAgent(candidates...) {
		return true
	}
	team := stringField(row["team_project_id"])
	if team != "" && (r.projects[team] || row["yours"] != true) {
		if r.projects[team] {
			return true
		}
		return r.allowsScopedAgent("", team, candidates...)
	}
	if row["yours"] != true {
		return true
	}
	// Cross-machine linked projects (Mac <-> SSH machine): explicit opt-in via linked_machine_projects.
	target := firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"]))
	if connID, inner, ok := splitDesktopAgentNetworkAddress(target); ok {
		if crewID := stringField(row["crew_id"]); crewID != "" {
			if r.allowsMachineAgent(linkedMachineSideSSH, connID, crewID, append(candidates, inner)...) {
				logOnChange("crew_reach_ssh_admit|"+connID+"|"+crewID, "[CREW_REACH] event=admitted side=ssh connection=%s project=%s reason=offline_fallback", connID, crewID)
				return true
			}
		}
		if stringField(row["connection_kind"]) == desktopConnectionKindSSH {
			return false
		}
	}
	deviceID := stringField(row["device_id"])
	deviceCrewID := stringField(row["crew_id"])
	deviceTab := stringField(row["device_tab"])
	deviceSession := stringField(row["conversation_id"])
	if a, ok := named[stringField(row["agent_id"])]; ok && a.Attachment != nil && a.Attachment.DeliveryRoute == appAgentDeliveryRoute {
		if deviceID == "" {
			deviceID = a.Attachment.DeviceID
		}
		if deviceSession == "" {
			deviceSession = a.Attachment.SessionID
		}
		if a.Attachment.RuntimeInfo != nil {
			if deviceCrewID == "" {
				deviceCrewID = a.Attachment.RuntimeInfo.CrewID
			}
			if deviceTab == "" {
				deviceTab = a.Attachment.RuntimeInfo.TeamTab
			}
		}
	}
	if deviceID != "" && deviceCrewID != "" {
		extra := machineDeviceAgentCandidates(stringField(row["owner_id"]), deviceCrewID, deviceTab, deviceSession)
		if _, inner, isNet := splitDesktopAgentNetworkAddress(target); isNet {
			extra = append(extra, inner)
		}
		if r.allowsMachineAgent(linkedMachineSideDevice, deviceID, deviceCrewID, append(candidates, extra...)...) {
			return true
		}
		// On a single-user SSH machine, a remote Mac chat is never admitted by accidental project ID collision.
		if IsLocalMode() && deviceID != desktopMachineID() {
			return false
		}
	}
	// The person's own agent in a Team out of reach still shows when its own project is linked (#3663).
	ids := []string{team, stringField(row["crew_id"]), appCrews[stringField(row["agent_name"])]}
	if a, ok := named[stringField(row["agent_id"])]; ok {
		ids = append(ids, namedAgentCrews(a, terminals)...)
	}
	placed, in := r.places(ids...)
	if in || (!placed && stringField(row["crew_name"]) == "") {
		return true
	}
	for _, id := range ids {
		if id != "" && r.allowsScopedAgent("", id, candidates...) {
			return true
		}
	}
	return false
}

// allowsTarget is keepsRow for a resolved message or function target. team is the Team that admitted a Team agent.
func (r *crewReach) allowsTarget(ctx context.Context, userID string, target triggerTarget, team string) bool {
	targetCandidates := []string{target.NamedAgentID, target.TeamAgentID}
	if target.Hosted != nil {
		targetCandidates = append(targetCandidates, target.Hosted.Chat)
		if target.Hosted.Profile != "" && target.Hosted.Project != "" && target.Hosted.Chat != "" {
			owner := firstNonEmptyTrimmed(target.CrewOwner, userID)
			targetCandidates = append(targetCandidates, bridgeChatAddress(owner, target.Hosted.Profile, target.Hosted.Project, target.Hosted.Chat))
		}
	}
	if target.Chat != nil {
		targetCandidates = append(targetCandidates, target.Chat.Key, target.Chat.ID, target.Chat.TeamAgentID)
	}
	if r.allowsTurnAgent(targetCandidates...) {
		return true
	}
	if team != "" {
		return r.projects[team] || r.allowsScopedAgent("", team, targetCandidates...)
	}
	if target.NamedAgentID != "" {
		if target.ShareOwnerUserID != "" && target.ShareOwnerUserID != userID {
			return true // another person's shared agent follows its sharing
		}
		a, err := namedAgentByID(ctx, userID, target.NamedAgentID)
		if err != nil {
			return true // delivery admission refuses an unknown agent
		}
		namedCandidates := append(targetCandidates, a.ID, a.Name, "agent:"+a.Name)
		if a.Hosted != nil {
			namedCandidates = append(namedCandidates, a.Hosted.Chat, bridgeChatAddress(a.UserID, a.Hosted.Profile, a.Hosted.Project, a.Hosted.Chat))
		}
		if r.allowsTurnAgent(namedCandidates...) {
			return true
		}
		if a.Attachment != nil && a.Attachment.DeliveryRoute == appAgentDeliveryRoute && a.Attachment.DeviceID != "" && a.Attachment.RuntimeInfo != nil && a.Attachment.RuntimeInfo.CrewID != "" {
			deviceCandidates := append(namedCandidates, machineDeviceAgentCandidates(userID, a.Attachment.RuntimeInfo.CrewID, a.Attachment.RuntimeInfo.TeamTab, a.Attachment.SessionID)...)
			if r.allowsMachineAgent(linkedMachineSideDevice, a.Attachment.DeviceID, a.Attachment.RuntimeInfo.CrewID, deviceCandidates...) {
				return true
			}
			if IsLocalMode() && a.Attachment.DeviceID != desktopMachineID() {
				return false
			}
		}
		terminals, _ := terminalCrewMemberships()
		crewIDs := namedAgentCrews(a, terminals)
		placed, in := r.places(crewIDs...)
		if in || !placed {
			return true
		}
		for _, id := range crewIDs {
			if id != "" && r.allowsScopedAgent("", id, namedCandidates...) {
				return true
			}
		}
		return false
	}
	if target.Kind != triggerCallerCrew || strings.TrimSpace(target.Path) == "" || r.crew(target.Path, target.CrewID) {
		return true
	}
	if r.allowsScopedAgent(target.Path, target.CrewID, targetCandidates...) {
		return true
	}
	if crewProjectOwnedByCaller(userID, target.Path) {
		return false
	}
	t, err := readCrewTeam(target.CrewID)
	return err != nil || !crewTeamAgentsVisible(t, userID) // another Team's Crew needs a link; shared Crews follow their sharing
}

// requireNetworkReach: on the Mac, a Crew agent starts a network message only to an agent its own list shows.
func (api *StreamingAPI) requireNetworkReach(ctx context.Context, owner string, caller triggerLinkCaller, address string) error {
	here := crewReachCaller(caller)
	if reach, _ := crewReachFrom(ctx, here); reach == nil {
		return nil
	}
	claims := GetUserFromContext(ctx)
	if claims == nil {
		claims = &UserClaims{UserID: owner}
	}
	directory, err := listAgentDirectory(withDirectoryThisCrew(ctx, here), claims, api)
	if err != nil {
		return err
	}
	rows, _ := directory["agents"].([]map[string]any)
	for _, row := range rows {
		if stringField(row["target"]) == address || stringField(row["id"]) == address || slices.Contains(agentDirectoryAddresses(row), address) {
			return nil
		}
	}
	log.Printf("[CREW_LINK] event=refused caller=%s target=%s reason=outside_reach", here, address)
	return fmt.Errorf("%s", crewReachNote)
}
