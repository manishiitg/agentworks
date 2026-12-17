package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"

	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

const (
	continuedAccessModeAsk         = "ask"
	continuedAccessModeCollaborate = "collaborate"
	continuedAccessModeCustom      = "custom"

	continuedAccessGrantNone  = "none"
	continuedAccessGrantAsk   = "ask"
	continuedAccessGrantRead  = "read"
	continuedAccessGrantReply = "reply"
)

type continuedAccessState struct {
	inTeam     bool
	people     []string
	pairAccess *crewPairAccess
	shared     bool
	askPeople  []string
}

// applyContinuedAccess applies a reviewed Run-online access choice to a newly continued
// online agent (#8781, PLAT-746-2504). It validates server mode, online Team space,
// active maker membership, exact raw side chat ID, current eligible audience, and fresh
// private state under the Team record lock. Exact replays are idempotent; manual Share
// or Pair edits are never overwritten.
func applyContinuedAccess(project, maker, chatID, mode string, grants map[string]string) error {
	project = strings.TrimSpace(project)
	maker = strings.TrimSpace(maker)
	mode = strings.TrimSpace(mode)
	refuse := func(agentID, reason, msg string) error {
		log.Printf("[CREW_TEAM] event=continued_access project=%s agent=%s maker=%s chat=%q mode=%q outcome=refused reason=%s",
			project, agentID, logUsernameForUserID(maker), chatID, mode, reason)
		return errors.New(msg)
	}
	if IsLocalMode() {
		return refuse("", "server_only", "Online access can only be applied on the server.")
	}
	if project == "" || maker == "" {
		return refuse("", "invalid_arguments", "Project and maker are required.")
	}
	if chatID == "" || strings.TrimSpace(chatID) != chatID || strings.ContainsAny(chatID, ":/\\ \t\r\n") || strings.Contains(chatID, "..") {
		return refuse("", "invalid_chat_id", "A raw side chat ID is required.")
	}
	chatKey := project + codeChatSideMarker + chatID
	if !ordinaryProjectChatKey(project, chatKey) || hiddenFromTabStrip(chatKey) || crewFunctionTabKey(chatKey) {
		return refuse("", "invalid_chat_id", "Only an ordinary side chat can receive continued access.")
	}
	switch mode {
	case continuedAccessModeAsk, continuedAccessModeCollaborate:
		if len(grants) > 0 {
			return refuse("", "preset_grants_not_allowed", "Preset access modes do not accept per-person grants.")
		}
	case continuedAccessModeCustom:
	default:
		return refuse("", "invalid_mode", "Choose ask, collaborate, or custom access.")
	}
	if !crewLivesOnServer(project) {
		return refuse("", "not_online_project", "Only online server projects support continued access.")
	}

	dir, err := crewTeamDir(project)
	if err != nil {
		return refuse("", "team_dir_unavailable", "The online project's sharing record is unavailable.")
	}
	ctx := context.Background()
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return refuse("", "lock_failed", "Could not lock the online project's sharing record.")
	}
	defer unlock()
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	defer mu.Unlock()

	if onlineProjectSpace(project) != onlineSpaceTeam {
		return refuse("", "own_space", errOnlineSpaceRule{space: onlineSpaceMine}.Error())
	}
	if !crewTeamAccountActive(maker) || !crewServerProjectMaker(project, maker) {
		return refuse("", "not_project_maker", "Only an active member of this online project can set access for its agent.")
	}
	t, err := readCrewTeam(project)
	if err != nil || t.OwnerID == "" || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) {
		return refuse("", "team_unavailable", "The online project's sharing record is unavailable.")
	}

	var reg crewTeamRegisteredAgent
	matches := 0
	for _, a := range t.Agents {
		if a.ID != "" && a.OwnerID == maker && a.ChatKey == chatKey && a.Tab == chatID && a.Kind != "terminal" {
			reg = a
			matches++
		}
	}
	if matches != 1 {
		return refuse("", "agent_not_found", "The continued agent is not registered for this maker and chat.")
	}

	rec, found, err := defaultProductConversationRegistryStore().lookupEntry(ctx, maker, crewProfileID, chatKey)
	if err != nil || !found || rec.SessionID == "" || canonicalCrewWorkspaceRoot(rec.WorkspacePath) != canonicalCrewWorkspaceRoot(crewProjectRootByID(project)) {
		return refuse(reg.ID, "chat_not_found", "The continued agent's conversation is not bound to this online project.")
	}

	eligible := crewContinuedAccessEligiblePeople(t, project, maker)
	if len(eligible) == 0 {
		return refuse(reg.ID, "no_eligible_people", "There are no other active people in this online project to share with.")
	}

	want, reason, err := buildContinuedAccessState(project, mode, eligible, grants)
	if err != nil {
		return refuse(reg.ID, reason, err.Error())
	}

	if reg.AccessEdited {
		return refuse(reg.ID, "manual_edit", "This agent's sharing was already changed manually.")
	}
	if reg.ContinuedAccess {
		if sameContinuedAccess(reg, want) {
			log.Printf("[CREW_TEAM] event=continued_access project=%s agent=%s maker=%s chat=%s mode=%s outcome=idempotent_replay",
				project, reg.ID, logUsernameForUserID(maker), chatID, mode)
			return nil
		}
		return refuse(reg.ID, "already_applied", "Continued access was already applied with a different setting.")
	}
	if !reg.private() || !reg.Rule.empty() {
		return refuse(reg.ID, "not_fresh_private", "Continued access can only be applied to a fresh private agent.")
	}

	reg.InTeam = want.inTeam
	reg.People = slices.Clone(want.people)
	reg.PairAccess = cloneCrewPairAccess(want.pairAccess)
	reg.Shared = want.shared
	reg.AskPeople = slices.Clone(want.askPeople)
	reg.ContinuedAccess = true
	t.Agents[reg.ID] = reg
	t.Revision++
	if err := writeCrewTeamFileAtomic(dir, t); err != nil {
		return refuse(reg.ID, "write_failed", "Could not save the online agent's access.")
	}
	crewMacTeamTabsCache.Delete(project + "\x00" + maker)
	publishCrewPanelChanged(project)
	go pushCrewTeamRecordChanged(t)
	go crewServerNotifyLinkedTeams(project)
	log.Printf("[CREW_TEAM] event=continued_access project=%s agent=%s maker=%s chat=%s mode=%s outcome=applied pair=%s people=%d shared=%t ask_people=%d",
		project, reg.ID, logUsernameForUserID(maker), chatID, mode, reg.audience(), len(reg.People), reg.Shared, len(reg.AskPeople))
	return nil
}

// crewContinuedAccessEligiblePeople returns the exact sorted, active user IDs in this online project
// (excluding maker and excluding unrelated Teams), matching continuedScope: projectAgentAudience and
// crewServerProjectAudiencePeople (linked Mac Teams via crewTeamsJoinedBy), plus t.On members when on.
func crewContinuedAccessEligiblePeople(t crewTeam, project, maker string) []string {
	out := []string{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || id == maker || !crewTeamAccountActive(id) || slices.Contains(out, id) {
			return
		}
		out = append(out, id)
	}
	for _, id := range projectAgentAudience(project) {
		add(id)
	}
	for _, id := range crewServerProjectAudiencePeople(project) {
		add(id)
	}
	if t.On {
		add(t.OwnerID)
		for _, p := range t.peopleRows() {
			if !p.Invited {
				add(p.UserID)
			}
		}
	}
	slices.Sort(out)
	return out
}

func buildContinuedAccessState(_, mode string, eligible []string, grants map[string]string) (continuedAccessState, string, error) {
	switch mode {
	case continuedAccessModeAsk:
		return continuedAccessState{shared: true}, "", nil
	case continuedAccessModeCollaborate:
		return continuedAccessState{inTeam: true}, "", nil
	case continuedAccessModeCustom:
		eligibleSet := make(map[string]bool, len(eligible))
		for _, id := range eligible {
			eligibleSet[id] = true
		}
		var askPeople, pairPeople []string
		pairLevels := map[string]string{}
		for id, level := range grants {
			if id == "" || strings.TrimSpace(id) != id || !eligibleSet[id] {
				return continuedAccessState{}, "ineligible_person", fmt.Errorf("person %q is not an eligible current member of this project; review access again", id)
			}
			switch level {
			case continuedAccessGrantNone:
			case continuedAccessGrantAsk:
				askPeople = append(askPeople, id)
			case continuedAccessGrantRead:
				pairPeople = append(pairPeople, id)
				pairLevels[id] = "view"
			case continuedAccessGrantReply:
				pairPeople = append(pairPeople, id)
				pairLevels[id] = "type"
			default:
				return continuedAccessState{}, "invalid_grant_level", fmt.Errorf("invalid access level %q; choose none, ask, read, or reply", level)
			}
		}
		for _, id := range eligible {
			if _, ok := grants[id]; !ok {
				return continuedAccessState{}, "stale_membership", errors.New("project membership changed since access was reviewed; review access again")
			}
		}
		slices.Sort(askPeople)
		slices.Sort(pairPeople)
		if len(askPeople) > crewTeamAudienceMaxPeople || len(pairPeople) > crewTeamAudienceMaxPeople {
			return continuedAccessState{}, "too_many_people", errCrewTeamAudiencePerson
		}
		return continuedAccessState{
			inTeam:     false,
			people:     pairPeople,
			pairAccess: canonicalContinuedPairAccess(pairPeople, pairLevels),
			shared:     false,
			askPeople:  askPeople,
		}, "", nil
	default:
		return continuedAccessState{}, "invalid_mode", errors.New("choose ask, collaborate, or custom access")
	}
}

func canonicalContinuedPairAccess(people []string, levels map[string]string) *crewPairAccess {
	if len(people) == 0 {
		return nil
	}
	hasView, hasType := false, false
	for _, id := range people {
		if levels[id] == "view" {
			hasView = true
		} else {
			hasType = true
		}
	}
	if !hasView {
		// All chosen people can reply: matches pairAccessForSave's canonical nil representation.
		return nil
	}
	out := &crewPairAccess{Default: "view"}
	if hasType {
		out.People = map[string]string{}
		for _, id := range people {
			if levels[id] == "type" {
				out.People[id] = "type"
			}
		}
	}
	return out
}

func cloneCrewPairAccess(in *crewPairAccess) *crewPairAccess {
	if in == nil {
		return nil
	}
	out := &crewPairAccess{Default: in.Default}
	if len(in.People) > 0 {
		out.People = maps.Clone(in.People)
	}
	return out
}

func sameContinuedAccess(a crewTeamRegisteredAgent, want continuedAccessState) bool {
	if a.InTeam != want.inTeam || a.Shared != want.shared {
		return false
	}
	gotPeople := slices.Clone(a.People)
	slices.Sort(gotPeople)
	if !slices.Equal(gotPeople, want.people) {
		return false
	}
	gotAsk := slices.Clone(a.AskPeople)
	slices.Sort(gotAsk)
	if !slices.Equal(gotAsk, want.askPeople) {
		return false
	}
	return equalPairAccess(a.PairAccess, want.pairAccess)
}

func equalPairAccess(a, b *crewPairAccess) bool {
	norm := func(p *crewPairAccess) (string, map[string]string) {
		if p == nil {
			return "type", nil
		}
		if p.Default == "type" && len(p.People) == 0 {
			return "type", nil
		}
		return p.Default, p.People
	}
	da, pa := norm(a)
	db, pb := norm(b)
	return da == db && maps.Equal(pa, pb)
}

// crewAgentMessageQueuedTurnRecheck rechecks cross-person agent_message turns right before a queued
// turn starts (#8781): if the sender's ask/Team/project access was revoked while the ask waited in
// the conversation queue, refuse this turn before execution without affecting other queued turns.
func (api *StreamingAPI) crewAgentMessageQueuedTurnRecheck(ctx context.Context, turn queuedConversationTurn) error {
	if IsLocalMode() {
		return nil
	}
	stamp := queuedTurnDisplayAttribution(turn.SessionID, turn)
	if stamp["source"] != "agent_message" {
		return nil
	}
	inboxID, _ := stamp["agent_message_inbox"].(string)
	msgID, _ := stamp["message_id"].(string)
	sender := firstNonEmptyTrimmed(stringField(stamp["sender_user_id"]), turn.Request.AskedBy, turn.Request.SharedAgentSender)
	crossPerson := turn.Request.AgentMessageFromOtherPerson || (sender != "" && sender != turn.UserID && inboxID != "")
	if !crossPerson {
		return nil
	}
	if inboxID != "" && msgID != "" {
		if store, err := readAgentMessageSnapshot(ctx); err == nil {
			for _, conv := range store.Conversations {
				if conv.ID != inboxID {
					continue
				}
				for _, m := range conv.Messages {
					if m.ID != msgID {
						continue
					}
					if err := api.recheckAgentMessageAdmission(ctx, conv, m); err != nil {
						log.Printf("[AGENT_MESSAGE] event=queued_recheck session=%s turn=%s inbox=%s message=%s sender=%s outcome=refused reason=%q",
							turn.SessionID, turn.ID, inboxID, msgID, logUsernameForUserID(sender), err.Error())
						return fmt.Errorf("this queued ask could not run because its sender's access changed: %w", err)
					}
					return nil
				}
			}
		}
	}
	// Fallback when no stored conversation/message is present: still recheck server project ask access.
	key := strings.TrimSpace(turn.Request.AgentProfileConversationKey)
	if key == "" {
		return nil
	}
	project := crewResourceProjectID(key)
	if !crewLivesOnServer(project) {
		return nil
	}
	allowed, reason := crewServerQueuedAskAllowed(ctx, project, turn.UserID, key, turn.SessionID, sender)
	if !allowed {
		log.Printf("[AGENT_MESSAGE] event=queued_recheck project=%s session=%s turn=%s maker=%s sender=%s outcome=refused reason=%s",
			project, turn.SessionID, turn.ID, logUsernameForUserID(turn.UserID), logUsernameForUserID(sender), reason)
		return fmt.Errorf("this queued ask could not run because its sender's access changed (%s)", reason)
	}
	return nil
}

func crewServerQueuedAskAllowed(ctx context.Context, project, maker, key, session, sender string) (bool, string) {
	maker, sender = strings.TrimSpace(maker), strings.TrimSpace(sender)
	switch {
	case sender == "":
		return false, "no_sender"
	case sender == maker:
		return true, "maker"
	case key == "" || session == "":
		return false, "no_chat"
	case !crewTeamAccountActive(sender) || !crewTeamAccountActive(maker):
		return false, "account_inactive"
	}
	rec, _, found, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, maker, crewProfileID, key)
	if err != nil || !found || rec.SessionID != session {
		return false, "binding_changed"
	}
	if crewServerOrgAskAdmits(project, maker, key, sender) {
		return true, "org_bot_ask"
	}
	if onlineProjectSpace(project) != onlineSpaceTeam {
		return false, "own_space"
	}
	if crewServerAskAdmits(project, maker, key, sender) {
		return true, "project_ask"
	}
	for _, jt := range crewTeamsJoinedBy(project) {
		if !crewTeamReachOpen(jt, sender) {
			continue
		}
		if reg, ok := jt.registeredAgent(crewTeamProjectMakerID(project, maker), key); ok && crewTeamReachRow(jt, sender, reg) {
			return true, "linked_team_ask"
		}
	}
	if t, err := readCrewTeam(project); err == nil && crewTeamReachOpen(t, sender) {
		if reg, ok := t.registeredAgent(maker, key); ok && crewTeamReachRow(t, sender, reg) {
			return true, "team_ask"
		}
	}
	return false, "not_shared"
}
