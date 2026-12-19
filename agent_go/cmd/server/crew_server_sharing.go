package server

import (
	"context"
	"log"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Canonical agent sharing for server projects (#8197: independent Pair and Share choices per agent). Stored in the
// server project's own team.json, keyed by (maker, ChatKey). That one record governs both builders of the project and
// any linked Mac Teams that have the project in their Users.

func crewServerProjectBuilder(project, user string) bool {
	return crewServerProjectBuilderWithTeamSet(project, user, nil)
}

// crewServerProjectBuilderWithTeamSet answers crewServerProjectBuilder from a request-scoped Team snapshot, so a loop
// over many projects or agents does not rescan every Team folder per check (#9121). The snapshot answers for any user.
func crewServerProjectBuilderWithTeamSet(project, user string, teamSet *crewCallerTeamProjectSet) bool {
	if IsLocalMode() || strings.TrimSpace(project) == "" || strings.TrimSpace(user) == "" || !crewLivesOnServer(project) || !crewTeamAccountActive(user) {
		return false
	}
	root := crewProjectRootByID(project)
	return root != "" && crewSeatBuilderWithTeamSet(root, user, teamSet)
}

// crewServerProjectHasPerson says whether user is an active member of this online project
// (owner, co-owner, User, company Team, or linked Mac Team via crewTeamsJoinedBy).
func crewServerProjectHasPerson(project, user string) bool {
	user = strings.TrimSpace(user)
	if IsLocalMode() || strings.TrimSpace(project) == "" || user == "" || !crewLivesOnServer(project) || !crewTeamAccountActive(user) {
		return false
	}
	return slices.Contains(projectAgentAudience(project), user) || crewServerProjectAudienceAllows(project, user)
}

// crewServerOnlineTeamMember says whether user is an active member of an online Team project (including via company
// Team or linked Mac Team, when team.json has On=false or does not exist yet). Used for read-only Team tab / terminal-agents
// admission without widening write, folder, or builder permissions.
func crewServerOnlineTeamMember(project, user string) bool {
	if onlineProjectSpace(project) != onlineSpaceTeam {
		return false
	}
	return crewServerProjectHasPerson(project, user)
}

// crewServerProjectAudiencePeople are the active people a Pair on an agent in a server project may include: active builders (main owner + co-owners) plus active members of every linked Team.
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
	if rec, ok := crewOwnerRecord(project); ok {
		for _, id := range rec.Users {
			add(id)
		}
		for _, id := range crewCompanyTeamUserIDs(rec) {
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
	a, found := crewServerProjectAgent(project, maker, chatKey)
	if !found {
		return false, crewTeamAgentRule{}, false
	}
	return a.pairedWithWholeTeam(), a.Rule, true
}

// crewServerCoOwnerRule returns an online agent's one Team value (onlineAgentInTeam) and its saved rule.
func crewServerCoOwnerRule(project, maker, chatKey string) (bool, crewTeamAgentRule) {
	inTeam, rule, registered := crewServerProjectRule(project, maker, chatKey)
	return onlineAgentInTeam(project, maker, chatKey, inTeam, registered), rule
}

// crewServerCoOwnerAdmits says whether viewer (an active builder of project) works in maker's agent chatKey: they are
// paired with it (Whole Team or one of its chosen people, #8197) in a Team project, so they read and type in it.
func crewServerCoOwnerAdmits(project, maker, chatKey, viewer string) (bool, crewTeamAgentRule) {
	if viewer == "" || maker == "" || sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(maker) {
		return false, crewTeamAgentRule{}
	}
	if !crewServerProjectBuilder(project, viewer) || !crewServerProjectBuilder(project, maker) {
		return false, crewTeamAgentRule{}
	}
	a, ok := crewServerProjectAgent(project, maker, chatKey)
	if !ok || onlineProjectSpace(project) != onlineSpaceTeam {
		return false, a.Rule
	}
	return a.canRead(viewer), a.Rule
}

// crewServerAskAdmits says whether viewer may ask maker's registered online agent chatKey:
// either via Organization › Bots (verified online agent with OrgShared=true for any active org member, #8828),
// or as an active member of the online Team project whose saved agent admits viewer (Shared, AskPeople, or Pair canRead).
// Never grants chat read or typing.
func crewServerAskAdmits(project, maker, chatKey, viewer string) bool {
	if crewServerOrgAskAdmits(project, maker, chatKey, viewer) {
		return true
	}
	if IsLocalMode() || project == "" || maker == "" || chatKey == "" || viewer == "" ||
		sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(maker) ||
		!crewLivesOnServer(project) || onlineProjectSpace(project) != onlineSpaceTeam {
		return false
	}
	if !crewTeamAccountActive(viewer) || !crewTeamAccountActive(maker) {
		return false
	}
	if !crewServerProjectMaker(project, maker) || !crewServerProjectHasPerson(project, viewer) {
		return false
	}
	a, ok := crewServerProjectAgent(project, maker, chatKey)
	if !ok || a.ID == "" || a.Kind == "terminal" || hiddenFromTabStrip(a.ChatKey) || crewFunctionTabKey(a.ChatKey) {
		return false
	}
	return a.canBeAsked(viewer)
}

// crewServerExplicitAskOrChosen narrows crewServerAskAdmits for non-builder project members on standalone online
// projects (t.On == false): admits OrgShared, explicit Share, AskPeople, or chosen Pair grants, without widening
// Whole-Team Pair-only chats into seat-share asks (preserving User seat boundaries in TestServerCoOwnersReachEachOthersAgents).
func crewServerExplicitAskOrChosen(project, maker, chatKey, viewer string) bool {
	if crewServerOrgAskAdmits(project, maker, chatKey, viewer) {
		return true
	}
	if !crewServerAskAdmits(project, maker, chatKey, viewer) {
		return false
	}
	a, ok := crewServerProjectAgent(project, maker, chatKey)
	if !ok {
		return false
	}
	viewer = strings.TrimSpace(viewer)
	return a.Shared || slices.Contains(a.AskPeople, viewer) || (!a.pairExpiredNow() && slices.Contains(a.People, viewer))
}

// crewServerProjectAgent is maker's saved agent chatKey on the server project's own record.
func crewServerProjectAgent(project, maker, chatKey string) (crewTeamRegisteredAgent, bool) {
	if IsLocalMode() || project == "" || maker == "" || chatKey == "" || !crewLivesOnServer(project) {
		return crewTeamRegisteredAgent{}, false
	}
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return crewTeamRegisteredAgent{}, false
	}
	return t.registeredAgent(maker, chatKey)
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

// crewServerRegisterNewAgent registers a newly created agent tab on a server project in team.json (starting Only me
// per #8197).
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
	// No initial choice: the registry starts new agents Only me (#8197).
	tab := crewAgentKeyTab(chatKey)
	if tab == "" {
		tab = macDefaultTab
	}
	agent := crewTeamAgent{
		Tab:     tab,
		Name:    firstNonEmptyTrimmed(strings.TrimSpace(name), "Agent"),
		Place:   "server",
		ChatKey: chatKey,
	}
	err = assignCrewTeamAgentIDsWithDefault(t, []crewTeamAgentsPerson{{UserID: maker, Agents: []crewTeamAgent{agent}}}, crewOwnerDefaultAgentKey(project))
	log.Printf("[ONLINE_SPACE] event=new_agent project=%s chat=%q maker=%s space=%s in_team=%t saved=%t reason=new_agent", project, chatKey, maker, onlineProjectSpace(project), crewTeamNewAgentInTeam(t, maker, nil), err == nil)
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
	// An older agent never saved stays its maker's only (onlineAgentInTeam: it waits to move to their own space,
	// #7878); only an agent registered when it is made starts Team.
	private := false
	match.initialInTeam = &private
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
// project when its own Team is off, using the canonical agent sharing model.
func crewServerTeamTabFor(ctx context.Context, t crewTeam, viewer string, setups crewTabSetupSource, defaultKey string, out *crewTeamTabReply) {
	root := crewProjectRootByID(t.ProjectID)
	if root == "" {
		return
	}
	// The panel shows the full project audience, including linked Mac Team members.
	audienceIDs := slices.Clone(projectAgentAudience(t.ProjectID))
	for _, id := range crewServerProjectAudiencePeople(t.ProjectID) {
		if !slices.Contains(audienceIDs, id) {
			audienceIDs = append(audienceIDs, id)
		}
	}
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
		name := crewPersonShortName(id)
		active, activeLabel := teamActiveForProject(t.ProjectID, id, false)
		presence := crewTeamPersonPresence(t, crewTeamAgentsPerson{
			UserID: id,
			Name:   name,
			Owner:  id == t.OwnerID,
		}, viewer)
		out.People = append(out.People, crewTeamTabPerson{
			UserAvatarFields: avatarFieldsFor(id, t.ProjectID),
			UserID:           id,
			Name:             name,
			Note:             apicontract.TeamTabPersonNote(note),
			Active:           active,
			ActiveLabel:      activeLabel,
			You:              id == viewer,
			Presence:         presence,
		})
	}
	// Share without Pair (#8396): the chat directory below intentionally admits
	// only readable chats. Use the registered card, never a private chat's title,
	// session, watch key or activity. This does not grant any chat access.
	if onlineProjectSpace(t.ProjectID) == onlineSpaceTeam {
		for _, card := range t.Agents {
			if !card.canBeAsked(viewer) || card.canRead(viewer) || card.OwnerID == viewer ||
				card.ID == "" || card.ChatKey == "" || card.Kind == "terminal" ||
				hiddenFromTabStrip(card.ChatKey) || crewFunctionTabKey(card.ChatKey) ||
				!crewServerProjectMaker(t.ProjectID, card.OwnerID) {
				continue
			}
			owner := crewPersonShortName(card.OwnerID)
			name := firstNonEmptyTrimmed(card.Name, "Agent")
			avatar := avatarFieldsFor(card.OwnerID, t.ProjectID)
			address := bridgeChatAddress(card.OwnerID, crewProfileID, t.ProjectID, card.ChatKey)
			out.Agents = append(out.Agents, crewTeamTabAgent{
				UserAvatarFields: avatar, ID: card.ID, Key: card.ID, Name: name, OwnerID: card.OwnerID, OwnerName: owner,
				Place: apicontract.SidebarProjectLocationServer, Online: true, InTeam: true, Shared: card.Shared, CanMessage: true,
				ChatPrivateLine: crewChatPrivateLine(card.OwnerID), Address: address, Purpose: card.Purpose,
				Examples: card.Examples, Icon: card.Rule.Icon, WhenOthersAsk: card.Rule.WhenOthersAsk, QuestionsOnly: card.Rule.QuestionsOnly, Uses: []crewTeamAgentUse{},
			})
			out.Reachable = append(out.Reachable, crewTeamPanelReach{TeamReachableAgent: crewTeamReachableAgent{
				UserAvatarFields: avatar, Team: t.ProjectID, ID: card.ID, Kind: "agent", Name: name, PersonID: card.OwnerID,
				Person: owner, Place: "server", Online: true, Address: address, Purpose: card.Purpose, Examples: card.Examples, Icon: card.Rule.Icon,
			}})
			logOnChange("server_ask_card|"+t.ProjectID+"|"+viewer+"|"+card.ID, "[CREW_TEAM] event=server_ask_card project=%s viewer=%s agent=%s chat_readable=false", t.ProjectID, viewer, card.ID)
		}
	}

	// Users' Team chats open through Project agents, not the builders' Pair directory.
	// Non-builder Team members (e.g. company-Team-only users) do not run the builder Pair directory below, so they
	// also see paired project agents owned by builders here.
	viewerIsBuilder := crewServerProjectBuilder(t.ProjectID, viewer)
	pairNow := crewPairNow()
	for _, reg := range t.Agents {
		if !reg.canReadAt(viewer, pairNow) || !strings.HasPrefix(reg.ChatKey, t.ProjectID+codeChatSideMarker) || (viewerIsBuilder && crewServerProjectBuilder(t.ProjectID, reg.OwnerID)) {
			continue
		}
		binding, _, ok := projectPairedAgentFor(ctx, t, t.ProjectID, reg.ChatKey)
		if !ok {
			continue
		}
		ownerName := crewPersonShortName(binding.StorageUser)
		avatar := avatarFieldsFor(binding.StorageUser, t.ProjectID)
		address := bridgeChatAddress(binding.StorageUser, crewProfileID, t.ProjectID, reg.ChatKey)
		canWrite := reg.canPairTypeAt(viewer, pairNow) && reg.Kind != "terminal"
		pairedRow := crewTeamTabAgent{
			UserAvatarFields: avatar,
			ID:               reg.ID,
			Kind:             reg.Kind,
			Key:              reg.ID,
			WatchKey:         reg.ChatKey,
			Name:             firstNonEmptyTrimmed(binding.Title, reg.Name, "Agent"),
			Detail:           ownerName,
			InTeam:           true,
			OwnerID:          binding.StorageUser,
			OwnerName:        ownerName,
			Mine:             false,
			Place:            apicontract.SidebarProjectLocationServer,
			Online:           true,
			Tab:              crewAgentKeyTab(reg.ChatKey),
			Audience:         apicontract.TeamAudience(reg.audienceAt(pairNow)),
			Shared:           reg.Shared,
			OrgShared:        reg.OrgShared,
			CanMessage:       reg.canBeAsked(viewer),
			Address:          address,
			Uses:             []crewTeamAgentUse{},
			WhenOthersAsk:    reg.Rule.WhenOthersAsk,
			Icon:             reg.Rule.Icon,
			HasRule:          reg.Rule.WhenOthersAsk != "",
			WhenOthersLine:   crewTeamWhenOthersLine(reg.Rule, ownerName, false),
			Purpose:          reg.Purpose,
			Examples:         reg.Examples,
			QuestionsOnly:    reg.Rule.QuestionsOnly,
			ChatInvited:      true,
			CanPairWrite:     canWrite,
			PairExpiresAt:    reg.activePairExpiresAt(pairNow),
			PlaceLabel:       crewServerAgentPlaceLabel,
		}
		if canWrite {
			pairedRow.Pair = t.pairViewForViewer(reg.ID, viewer, pairNow)
			pairedRow.PresenceCount = len(crewChatPresence.snapshotFor(t.ProjectID, reg.ID, viewer))
		}
		out.Agents = append(out.Agents, pairedRow)
		out.Reachable = append(out.Reachable, crewTeamPanelReach{
			ProjectTab: crewAgentKeyTab(reg.ChatKey),
			TeamReachableAgent: crewTeamReachableAgent{
				UserAvatarFields: avatar,
				Team:             t.ProjectID, ID: reg.ID, Kind: "agent", Name: binding.Title,
				PersonID: binding.StorageUser, Person: ownerName,
				Place: "server", Online: true, Audience: reg.audienceAt(pairNow),
				Address:      address,
				Icon:         reg.Rule.Icon,
				ChatReadable: reg.canReadAt(viewer, pairNow),
			},
		})
	}

	// 1. Viewer's own agents (never auto-register unconfigured agents on read so existing co-owner visibility stays intact).
	ownAgents := memberTeamAgentsWithDefault(ctx, t, viewer, viewer, defaultKey)
	viewerName := crewPersonShortName(viewer)
	var orgLookup orgAudienceLookup
	for _, a := range ownAgents {
		reg, registered := t.registeredAgent(viewer, a.ChatKey)
		id := a.ChatKey
		if registered {
			id = reg.ID
		}
		space := onlineProjectSpace(t.ProjectID)
		row := crewTeamTabAgent{
			UserAvatarFields: avatarFieldsFor(viewer, t.ProjectID),
			ID:               id,
			Kind:             reg.Kind,
			Key:              id,
			WatchKey:         a.ChatKey,
			Name:             a.Name,
			OwnerID:          viewer,
			OwnerName:        viewerName,
			Mine:             true,
			Place:            apicontract.SidebarProjectLocationServer,
			Online:           true,
			Tab:              a.Tab,
			CanChange:        space != onlineSpaceMine,
			Fixed:            onlineSpaceFixedLine(space),
			Address:          bridgeChatAddress(viewer, crewProfileID, t.ProjectID, a.ChatKey),
			Uses:             []crewTeamAgentUse{},
			Purpose:          a.Purpose,
			Examples:         a.Examples,
			CanSetPurpose:    true,
			Activity:         apicontract.TeamActivityStatus(a.Activity),
			StatusLabel:      a.StatusLabel,
			PlaceLabel:       crewServerAgentPlaceLabel,
		}
		applyTeamCardRule(&row, t, reg.Rule, viewerName)
		row.Audience = apicontract.TeamAudienceOnlyMe
		row.CanOrgShare = !IsLocalMode() && crewLivesOnServer(t.ProjectID) && row.Kind != "terminal" && row.Place != apicontract.SidebarProjectLocationMac && crewServerProjectBuilder(t.ProjectID, viewer)
		hasAskPeople := false
		if registered {
			row.OrgShared = reg.OrgShared
			row.OrgAskTeams = orgLookup.teamsView(reg.OrgAskTeams)
			row.OrgAskPeople = orgLookup.peopleView(reg.OrgAskPeople)
			if space == onlineSpaceTeam {
				row.Audience, row.Shared = apicontract.TeamAudience(reg.audience()), reg.Shared
				row.AskPeople = crewAskPeopleView(t, reg.OwnerID, reg.AskPeople)
				hasAskPeople = len(reg.AskPeople) > 0
			}
		}
		// Like the Team tab, this is display state, not permission to open a conversation.
		row.InTeam = row.Audience != apicontract.TeamAudienceOnlyMe || row.Shared || reg.hasOrgAsk() || hasAskPeople
		if !row.InTeam {
			row.NotSharedLine = crewTeamNotSharedLine(false)
		}
		if registered && space == onlineSpaceTeam {
			row.PairExpiresAt = reg.activePairExpiresAt(pairNow)
		}
		if reg.Kind != "terminal" && row.Audience != apicontract.TeamAudienceOnlyMe {
			row.Pair = t.pairViewFor(id, pairNow)
			row.CanPairWrite = row.Pair != nil
			if row.Pair != nil {
				row.People = row.Pair.People
				row.PairAccess = cloneCrewPairAccess(reg.PairAccess)
				row.PresenceCount = len(crewChatPresence.snapshotFor(t.ProjectID, id, viewer))
			}
		}
		row.Setup = setups.setup(t, a, viewer, viewer, false)
		out.Agents = append(out.Agents, row)
	}

	// 2. Other builders' visible agents (owner + co-owners), matching crewOwnerChatRecords & crewSeatReaches.
	if !viewerIsBuilder {
		return
	}
	tabs, err := crewOwnerChatRecords(ctx, viewer, crewProfileID, t.ProjectID, root)
	if err != nil {
		return
	}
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
		if !admitted {
			continue
		}
		ownerName := crewPersonShortName(tab.OwnerID)
		name := crewDirectoryChatName(tab)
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
			InTeam:           true,
			OwnerID:          tab.OwnerID,
			OwnerName:        ownerName,
			Mine:             false,
			Place:            apicontract.SidebarProjectLocationServer,
			Online:           true,
			Tab:              crewAgentKeyTab(tab.Record.ConversationKey),
			Audience:         apicontract.TeamAudience(reg.audience()),
			Shared:           reg.Shared,
			OrgShared:        reg.OrgShared,
			CanMessage:       reg.canBeAsked(viewer),
			Address:          address,
			Uses:             []crewTeamAgentUse{},
			WhenOthersAsk:    rule.WhenOthersAsk,
			Icon:             reg.Rule.Icon,
			HasRule:          rule.WhenOthersAsk != "",
			WhenOthersLine:   crewTeamWhenOthersLine(rule, ownerName, false),
			Purpose:          tab.Identity.Purpose,
			Examples:         tab.Identity.Examples,
			ChatInvited:      true,
			CanPairWrite:     reg.canPairType(viewer),
			PairExpiresAt:    reg.activePairExpiresAt(pairNow),
			Activity:         apicontract.TeamActivityStatus(activity),
			PlaceLabel:       crewServerAgentPlaceLabel,
		}
		if row.CanPairWrite {
			row.Pair = t.pairViewForViewer(id, viewer, pairNow)
			row.PresenceCount = len(crewChatPresence.snapshotFor(t.ProjectID, id, viewer))
		}
		out.Agents = append(out.Agents, row)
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
				Audience:         reg.audience(),
				Address:          address,
				Icon:             reg.Rule.Icon,
				ChatReadable:     true,
			},
		})
	}
}

// crewServerPairAgent resolves a server-project agent (by registered ID or ChatKey) for pair-send and chat-presence.
func crewServerPairAgent(ctx context.Context, project, caller, agentID string) (crewTeam, crewTeamRegisteredAgent, string, bool) {
	isBuilder := crewServerProjectBuilder(project, caller)
	if !isBuilder && !crewServerOnlineTeamMember(project, caller) {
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
	if !isBuilder {
		return crewTeam{}, crewTeamRegisteredAgent{}, "", false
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
