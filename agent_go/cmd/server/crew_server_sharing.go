package server

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Unified 4-level agent sharing for server projects (owner, 30 Nov, #4940).
// Every agent in a server project has one canonical sharing rule (Only me, Agent only, Full chat, Chat together +
// Who + purpose & limits) stored in the server project's own team.json, keyed by (maker, ChatKey). That one rule
// governs both co-owners of the project and any linked Mac Teams that have the project in their Users.

func crewServerProjectBuilder(project, user string) bool {
	if IsLocalMode() || strings.TrimSpace(project) == "" || strings.TrimSpace(user) == "" || !crewLivesOnServer(project) || !crewTeamAccountActive(user) {
		return false
	}
	root := crewProjectRootByID(project)
	return root != "" && crewSeatBuilder(root, user)
}

// crewServerProjectAudiencePeople are the active people an agent in a server project may be shared with when
// audience is "chosen": active builders (main owner + co-owners) plus active members of every linked Team.
func crewServerProjectAudiencePeople(project string) []string {
	if IsLocalMode() || strings.TrimSpace(project) == "" || !crewLivesOnServer(project) {
		return nil
	}
	out := []string{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && crewTeamAccountActive(id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	add(ownerOfCrewProjectID(project))
	if root := crewProjectRootByID(project); root != "" {
		for _, id := range crewCoOwnersOnly(root) {
			add(id)
		}
	}
	for _, jt := range crewTeamsJoinedBy(project) {
		add(jt.OwnerID)
		for _, id := range crewTeamJoinedPeople(jt) {
			add(id)
		}
	}
	return out
}

func crewServerProjectAudienceAllows(project, userID string) bool {
	return slices.Contains(crewServerProjectAudiencePeople(project), strings.TrimSpace(userID))
}

func readCrewServerTeamCached(project string) (crewTeam, bool) {
	if strings.TrimSpace(project) == "" {
		return crewTeam{}, false
	}
	state, err := crewroot.StateRoot()
	if err != nil {
		return crewTeam{}, false
	}
	return readCrewTeamUnchanged(filepath.Join(state, "team-folders", project, "team.json"), project)
}

// crewServerProjectRule returns the canonical rule saved on the server project's team.json for (maker, chatKey).
func crewServerProjectRule(project, maker, chatKey string) (inTeam bool, rule crewTeamAgentRule, registered bool) {
	if IsLocalMode() || project == "" || maker == "" || chatKey == "" || !crewLivesOnServer(project) {
		return false, crewTeamAgentRule{}, false
	}
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return false, crewTeamAgentRule{}, false
	}
	a, found := t.registeredAgent(maker, chatKey)
	if !found {
		return false, crewTeamAgentRule{}, false
	}
	return a.InTeam, a.Rule, true
}

// crewServerCoOwnerRule returns the effective rule for co-owners of a server project:
// saved canonical rule if registered, else Full chat (preserving visibility for existing unconfigured agents).
func crewServerCoOwnerRule(project, maker, chatKey string) (bool, crewTeamAgentRule) {
	if inTeam, rule, registered := crewServerProjectRule(project, maker, chatKey); registered {
		return inTeam, rule
	}
	return true, crewTeamAgentRule{ChatShare: crewChatShareLive}
}

// crewServerCoOwnerAdmits says whether viewer (an active builder of project) may see/reach maker's agent chatKey.
func crewServerCoOwnerAdmits(project, maker, chatKey, viewer string) (bool, crewTeamAgentRule) {
	if viewer == "" || maker == "" || sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(maker) {
		return false, crewTeamAgentRule{}
	}
	if !crewServerProjectBuilder(project, viewer) || !crewServerProjectBuilder(project, maker) {
		return false, crewTeamAgentRule{}
	}
	inTeam, rule := crewServerCoOwnerRule(project, maker, chatKey)
	if !inTeam || !rule.chosen(viewer) {
		return false, rule
	}
	return true, rule
}

// crewServerLinkedTeamRule returns the canonical sharing for a linked Mac Team reading a server project's agent.
// Unconfigured agents remain Only me for linked Teams until their maker explicitly shares them (in_team=true).
func crewServerLinkedTeamRule(project, maker, chatKey string) (inTeam bool, rule crewTeamAgentRule, hasCanonical bool) {
	inTeam, rule, registered := crewServerProjectRule(project, maker, chatKey)
	if !registered {
		return false, crewTeamAgentRule{}, false
	}
	return inTeam, rule, true
}

// crewServerProjectSharedInLabel names who agent sharing in this server project reaches (co-owners and/or linked Teams).
// Empty for a solo server project with no co-owners and no linked Teams.
func crewServerProjectSharedInLabel(project string) string {
	if IsLocalMode() || !crewLivesOnServer(project) {
		return ""
	}
	parts := []string{}
	if root := crewProjectRootByID(project); root != "" && len(crewCoOwnersOnly(root)) > 0 {
		parts = append(parts, "Co-owners")
	}
	for _, jt := range crewTeamsJoinedBy(project) {
		if name := strings.TrimSpace(crewTeamDisplayName(jt)); name != "" {
			parts = append(parts, name+" Team")
		}
	}
	return strings.Join(parts, " · ")
}

// crewServerRegisterNewAgent registers a newly created agent tab on a server project in team.json with the new-agent default
// so new server-project agents follow the same default as Mac Teams (owner, 1 Dec: Team, Summaries only).
func crewServerRegisterNewAgent(ctx context.Context, project, maker, chatKey, name string) {
	if IsLocalMode() || project == "" || maker == "" || chatKey == "" || !crewLivesOnServer(project) {
		return
	}
	if hiddenFromTabStrip(chatKey) || crewFunctionTabKey(chatKey) {
		return
	}
	owner := ownerOfCrewProjectID(project)
	if owner == "" {
		return
	}
	t, err := readCrewTeamOrNew(project, owner)
	if err != nil {
		return
	}
	if _, exists := t.registeredAgent(maker, chatKey); exists {
		return
	}
	onlyMe := crewTeamDefaultInTeam(nil) // new agents start shared with the Team, chat Summaries only (owner, 1 Dec)
	tab := crewAgentKeyTab(chatKey)
	if tab == "" {
		tab = macDefaultTab
	}
	agent := crewTeamAgent{
		initialInTeam: &onlyMe,
		Tab:           tab,
		Name:          firstNonEmptyTrimmed(strings.TrimSpace(name), "Agent"),
		Place:         "server",
		ChatKey:       chatKey,
	}
	_ = assignCrewTeamAgentIDsWithDefault(t, []crewTeamAgentsPerson{{UserID: maker, Agents: []crewTeamAgent{agent}}}, crewOwnerDefaultAgentKey(project))
}

// crewServerEnsureOwnAgent ensures a server-project builder's agent is registered in the project's team.json
// so POST /agent-rule can update it on first edit even if it was an existing unconfigured agent.
func crewServerEnsureOwnAgent(ctx context.Context, project, person, key string) (crewTeam, string, error) {
	owner := ownerOfCrewProjectID(project)
	if owner == "" {
		return crewTeam{}, "", errCrewTeamAgentNotYours
	}
	t, err := readCrewTeamOrNew(project, owner)
	if err != nil {
		return crewTeam{}, "", errCrewTeamAgentNotYours
	}
	if a, ok := t.registeredAgent(person, key); ok {
		return t, a.ID, nil
	}
	defaultKey := crewOwnerDefaultAgentKey(project)
	agents := memberTeamAgentsWithDefault(ctx, t, person, person, defaultKey)
	var match *crewTeamAgent
	var named []crewTeamAgent
	for i := range agents {
		a := &agents[i]
		if a.ID == key || a.ChatKey == key || a.Tab == key {
			match = a
			break
		}
		if strings.EqualFold(strings.TrimSpace(a.Name), strings.TrimSpace(key)) {
			named = append(named, *a)
		}
	}
	if match == nil && len(named) == 1 {
		match = &named[0]
	}
	if match == nil {
		return t, "", errCrewTeamAgentNotYours
	}
	// Preserve existing unconfigured agent's co-owner state (Full chat) before the requested rule change is applied.
	existingShared := true
	match.initialInTeam = &existingShared
	people := []crewTeamAgentsPerson{{UserID: person, Agents: []crewTeamAgent{*match}}}
	if err := assignCrewTeamAgentIDsWithDefault(t, people, defaultKey); err != nil {
		return t, "", err
	}
	t, err = readCrewTeam(project)
	if err != nil {
		return t, "", err
	}
	return t, people[0].Agents[0].ID, nil
}

// crewServerTeamTabFor populates /api/crew-teams/{project}/tab for an active builder (owner or co-owner) of a server
// project when its own Team is off, using the unified 4-level sharing model.
func crewServerTeamTabFor(ctx context.Context, t crewTeam, viewer string, setups crewTabSetupSource, defaultKey string, out *crewTeamTabReply) {
	root := crewProjectRootByID(t.ProjectID)
	if root == "" {
		return
	}
	audienceIDs := crewServerProjectAudiencePeople(t.ProjectID)
	for _, id := range audienceIDs {
		note := ""
		switch {
		case id == t.OwnerID:
			note = "owner"
		case id == viewer:
			note = "you"
		case containsID(crewCoOwnersOnly(root), id):
			note = "co-owner"
		default:
			note = "Team"
		}
		out.People = append(out.People, crewTeamTabPerson{
			UserAvatarFields: avatarFieldsFor(id, t.ProjectID),
			UserID:           id,
			Name:             crewPersonShortName(id),
			Note:             apicontract.TeamTabPersonNote(note),
			You:              id == viewer,
		})
	}
	out.SharedIn = crewServerProjectSharedInLabel(t.ProjectID)

	// 1. Viewer's own agents (never auto-register unconfigured agents on read so existing co-owner visibility stays intact).
	ownAgents := memberTeamAgentsWithDefault(ctx, t, viewer, viewer, defaultKey)
	viewerName := crewPersonShortName(viewer)
	for _, a := range ownAgents {
		reg, registered := t.registeredAgent(viewer, a.ChatKey)
		id := a.ChatKey
		inTeam := true
		rule := crewTeamAgentRule{ChatShare: crewChatShareLive}
		if registered {
			id = reg.ID
			inTeam = reg.InTeam
			rule = reg.Rule
		}
		chatShare := rule.ChatShare
		if chatShare == "" {
			chatShare = crewChatShareLive
		}
		row := crewTeamTabAgent{
			UserAvatarFields: avatarFieldsFor(viewer, t.ProjectID),
			ID:               id,
			Kind:             reg.Kind,
			Key:              id,
			WatchKey:         a.ChatKey,
			Name:             a.Name,
			InTeam:           inTeam,
			OwnerID:          viewer,
			OwnerName:        viewerName,
			Mine:             true,
			Place:            apicontract.SidebarProjectLocationServer,
			Tab:              a.Tab,
			CanChange:        true,
			Address:          bridgeChatAddress(viewer, crewProfileID, t.ProjectID, a.ChatKey),
			Uses:             []crewTeamAgentUse{},
			WhenOthersAsk:    rule.WhenOthersAsk,
			HasRule:          rule.WhenOthersAsk != "",
			CanEditRule:      true,
			WhenOthersLine:   crewTeamWhenOthersLine(rule, viewerName, true),
			Purpose:          a.Purpose,
			Examples:         a.Examples,
			CanSetPurpose:    true,
			ChatShare:        chatShare,
			Audience:         apicontract.TeamPairScope(rule.audienceName()),
			People:           crewServerAudiencePeople(rule),
			NeedsSetup:       inTeam && crewTeamAgentSetupMissing(a.Purpose, rule.WhenOthersAsk) != "",
			Activity:         apicontract.TeamActivityStatus(a.Activity),
			StatusLabel:      a.StatusLabel,
			PlaceLabel:       crewServerAgentPlaceLabel,
		}
		if !inTeam {
			row.NotSharedLine = crewTeamNotSharedLine(false)
		}
		pairNow := time.Now().UTC()
		if reg.Kind != "terminal" {
			row.Pair = t.pairViewFor(id, pairNow)
			row.CanPairWrite = row.Pair != nil
			if row.CanPairWrite {
				row.PresenceCount = len(crewChatPresence.snapshotFor(t.ProjectID, id, viewer))
			}
		}
		row.Setup = setups.setup(t, a, viewer, viewer, false)
		out.Agents = append(out.Agents, row)
	}

	// 2. Other builders' visible agents (owner + co-owners), matching crewOwnerChatRecords & crewSeatReaches.
	tabs, err := crewOwnerChatRecords(ctx, viewer, crewProfileID, t.ProjectID, root)
	if err != nil {
		return
	}
	pairNow := time.Now().UTC()
	out.PairRequests = append(t.pendingPairRequestsForOwner(viewer, pairNow), crewJoinedPairRequestsForMaker(t.ProjectID, viewer, t, pairNow)...)
	for _, tab := range tabs {
		if tab.OwnerID == viewer || hiddenFromTabStrip(tab.Record.ConversationKey) || crewFunctionTabKey(tab.Record.ConversationKey) {
			continue
		}
		reg, registered := t.registeredAgent(tab.OwnerID, tab.Record.ConversationKey)
		id := tab.Record.ConversationKey
		if registered && reg.ID != "" {
			id = reg.ID
		}
		admitted, rule := crewServerCoOwnerAdmits(t.ProjectID, tab.OwnerID, tab.Record.ConversationKey, viewer)
		paired := t.pairAllows(id, viewer, pairNow)
		if !admitted && !paired {
			continue
		}
		ownerName := crewPersonShortName(tab.OwnerID)
		name := crewDirectoryChatName(tab)
		chatShare := rule.ChatShare
		if chatShare == "" {
			chatShare = crewChatShareLive
		}
		address := bridgeChatAddress(tab.OwnerID, crewProfileID, t.ProjectID, tab.Record.ConversationKey)
		activity := ""
		if crewServerChatRunning(tab.Record.SessionID) {
			activity = "running"
		}
		row := crewTeamTabAgent{
			UserAvatarFields: avatarFieldsFor(tab.OwnerID, t.ProjectID),
			ID:               id,
			Kind:             reg.Kind,
			Key:              id,
			WatchKey:         tab.Record.ConversationKey,
			Name:             name,
			Detail:           ownerName,
			InTeam:           admitted,
			OwnerID:          tab.OwnerID,
			OwnerName:        ownerName,
			Mine:             false,
			Place:            apicontract.SidebarProjectLocationServer,
			Tab:              crewAgentKeyTab(tab.Record.ConversationKey),
			Fixed:            "Shared",
			Address:          address,
			Uses:             []crewTeamAgentUse{},
			WhenOthersAsk:    rule.WhenOthersAsk,
			HasRule:          rule.WhenOthersAsk != "",
			WhenOthersLine:   crewTeamWhenOthersLine(rule, ownerName, false),
			Purpose:          tab.Identity.Purpose,
			Examples:         tab.Identity.Examples,
			ChatShare:        chatShare,
			CanPairWrite:     paired && reg.Kind != "terminal",
			Activity:         apicontract.TeamActivityStatus(activity),
			PlaceLabel:       crewServerAgentPlaceLabel,
		}
		if row.CanPairWrite {
			row.Pair = t.pairViewFor(id, pairNow)
			row.PresenceCount = len(crewChatPresence.snapshotFor(t.ProjectID, id, viewer))
		} else if admitted && reg.Kind != "terminal" {
			row.PairRequest = t.pairRequestForTeammate(id, viewer, pairNow)
		}
		if chatShare == crewChatShareAgent && !paired {
			row.ChatPrivateLine = crewChatPrivateLine(tab.OwnerID)
		}
		out.Agents = append(out.Agents, row)
		if admitted {
			out.Reachable = append(out.Reachable, crewTeamPanelReach{
				TeamReachableAgent: crewTeamReachableAgent{
					Purpose:          tab.Identity.Purpose,
					Examples:         tab.Identity.Examples,
					UserAvatarFields: avatarFieldsFor(tab.OwnerID, t.ProjectID),
					Team:             t.ProjectID,
					ID:               id,
					Kind:             "agent",
					Name:             name,
					PersonID:         tab.OwnerID,
					Person:           ownerName,
					Place:            "server",
					Online:           true,
					Activity:         activity,
					ChatShare:        chatShare,
					Audience:         rule.audienceName(),
					Address:          address,
					ChatReadable:     crewChatShareReadable(chatShare),
				},
			})
		}
	}
}

func crewServerAudiencePeople(rule crewTeamAgentRule) []crewTeamAudiencePerson {
	if rule.Audience != crewTeamAudienceChosen || len(rule.People) == 0 {
		return nil
	}
	out := make([]crewTeamAudiencePerson, 0, len(rule.People))
	for _, id := range rule.People {
		out = append(out, crewTeamAudiencePerson{UserID: id, Name: crewPersonShortName(id)})
	}
	return out
}

// crewServerPairAgent resolves a server-project agent (by registered ID or ChatKey) for pair-send and chat-presence.
func crewServerPairAgent(ctx context.Context, project, caller, agentID string) (crewTeam, crewTeamRegisteredAgent, string, bool) {
	if !crewServerProjectBuilder(project, caller) {
		return crewTeam{}, crewTeamRegisteredAgent{}, "", false
	}
	t, _ := readCrewTeam(project)
	if t.ProjectID == "" {
		t.ProjectID = project
		t.OwnerID = ownerOfCrewProjectID(project)
	}
	if a, ok := t.Agents[agentID]; ok && a.ID != "" {
		return t, a, a.OwnerID, true
	}
	root := crewProjectRootByID(project)
	if root == "" {
		return crewTeam{}, crewTeamRegisteredAgent{}, "", false
	}
	tabs, err := crewOwnerChatRecords(ctx, caller, crewProfileID, project, root)
	if err != nil {
		return crewTeam{}, crewTeamRegisteredAgent{}, "", false
	}
	for _, tab := range tabs {
		if tab.Record.ConversationKey == agentID {
			inTeam, rule := crewServerCoOwnerRule(project, tab.OwnerID, tab.Record.ConversationKey)
			a := crewTeamRegisteredAgent{
				ID:      tab.Record.ConversationKey,
				OwnerID: tab.OwnerID,
				Tab:     crewAgentKeyTab(tab.Record.ConversationKey),
				ChatKey: tab.Record.ConversationKey,
				Name:    crewDirectoryChatName(tab),
				InTeam:  inTeam,
				Rule:    rule,
			}
			if reg, ok := t.registeredAgent(tab.OwnerID, tab.Record.ConversationKey); ok {
				a = reg
			}
			return t, a, tab.OwnerID, true
		}
	}
	return crewTeam{}, crewTeamRegisteredAgent{}, "", false
}

// crewServerSyncLinkedTeamRule mirrors a canonical rule change on server project's team.json into any linked Team's
// existing registered row (keeping its agent_id stable) and notifies panels to refresh.
func crewServerSyncLinkedTeamRule(project, maker, chatKey string, inTeam bool, rule crewTeamAgentRule) {
	if IsLocalMode() || project == "" || maker == "" || chatKey == "" || !crewLivesOnServer(project) {
		return
	}
	memberID := crewTeamProjectMakerID(project, maker)
	for _, jt := range crewTeamsJoinedBy(project) {
		a, ok := jt.registeredAgent(memberID, chatKey)
		if !ok || a.ID == "" {
			continue
		}
		_ = updateCrewTeamRegisteredAgent(jt.ProjectID, memberID, a.ID, func(reg *crewTeamRegisteredAgent) {
			reg.InTeam = inTeam
			reg.Rule = rule
		})
		publishCrewPanelChanged(jt.ProjectID)
	}
	publishCrewPanelChanged(project)
}
