package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Every Team agent has one server-issued ID. Visibility and rules live on that
// agent's registry row. Native chat keys are resolved only at transport boundaries.

// The default agent is an optional role on the owner's saved physical agent. A bare
// project address or a deterministic member name must not fabricate that role.
func crewTeamDefaultAgent(t crewTeam, person, key string) bool {
	return crewTeamDefaultAgentCtx(context.Background(), t, person, key)
}

func crewTeamDefaultAgentCtx(ctx context.Context, t crewTeam, person, key string) bool {
	if person != t.OwnerID {
		return false
	}
	return crewTeamDefaultAgentWithKey(t, person, key, crewOwnerDefaultAgentKeyCtx(ctx, t.ProjectID))
}

// The request resolves the default agent once; comparisons inside row loops perform no reads.
func crewTeamDefaultAgentWithKey(t crewTeam, person, key, main string) bool {
	if person != t.OwnerID {
		return false
	}
	return main != "" && (key == main || key == macDefaultTab || key == t.ProjectID)
}

// agentInTeam uses the saved choice, then the person's join default for a new agent.
func (t crewTeam) agentInTeam(person, key string) bool {
	if crewFunctionTabKey(key) {
		return false
	}
	if a, ok := t.registeredAgent(person, key); ok {
		return a.InTeam
	}
	if strings.HasPrefix(key, crewTeamAgentIDPrefix) {
		return false
	}
	if _, onMac := t.memberMac(person); onMac {
		return false
	}
	if _, tab, ok := strings.Cut(key, codeChatSideMarker); crewMachineTab(key) || ok && crewMachineTab(tab) {
		return false // a chat on a linked SSH machine is Only me until shared
	}
	if _, project := crewTeamMemberProjectID(person); project {
		return false // an online project's agent is Only me until shared
	}
	return true
}

// seesAgent: the viewer may see, watch and hear about this person's agent. Their own always; someone else's only
// while both are in the Team (Team on) and the agent is In team.
func (t crewTeam) seesAgent(viewer, person, key string) bool {
	if viewer == "" || person == "" {
		return false
	}
	return viewer == person || t.member(viewer) && t.member(person) && t.agentInTeam(person, key)
}

// crewAgentInTeam is the same answer for a server agent by its chat key, from the Crew's Team record. A Crew with no
// Team record shares nothing by choice, so nothing of anyone's is hidden by it.
func crewAgentInTeam(project, person, chatKey string) bool {
	t, err := readCrewTeam(project)
	if err != nil {
		return os.IsNotExist(err)
	}
	return t.agentInTeam(person, strings.TrimSpace(chatKey))
}

// crewTeamAgentOnMac: this person's agents in the Crew work on a Mac (the owner's Mac Crew, or a member who chose
// "Add to my Mac").
func crewTeamAgentOnMac(t crewTeam, person string) bool {
	if person == t.OwnerID {
		return crewRelayTwin(t.ProjectID)
	}
	_, onMac := t.memberMac(person)
	return onMac
}

// crewTeamOwnerDefaultKey is the chat key the website uses for the Crew owner's default agent.
func crewTeamOwnerDefaultKey(ctx context.Context, t crewTeam) string {
	return crewOwnerDefaultAgentKeyCtx(ctx, t.ProjectID)
}

// crewTeamAgentKey resolves an internal native binding to its registry ID.
func crewTeamAgentKey(ctx context.Context, t crewTeam, person, key string) string {
	if a, ok := t.registeredAgent(person, key); ok {
		return a.ID
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if !crewTeamAgentOnMac(t, person) {
		return key
	}
	if key == t.ProjectID || person == t.OwnerID && key == crewTeamOwnerDefaultKey(ctx, t) {
		return macDefaultTab
	}
	rest, ok := strings.CutPrefix(key, t.ProjectID+codeChatSideMarker)
	if !ok {
		return ""
	}
	if person != t.OwnerID {
		rest = strings.TrimPrefix(rest, "mac-"+sanitizeUserIDForPath(person)+"-") // the Team tab's row key for it
	}
	if rest == "mac-main" || rest == macDefaultTab {
		return macDefaultTab
	}
	if crewMacTabID(rest) {
		return rest
	}
	return ""
}

// errCrewTeamAgentNotYours: the agent is not one of the caller's own in this Team (or they are not in it).
var errCrewTeamAgentNotYours = errors.New("choose one of your own agents in this Team")

// crewTeamNeedsSetupError: an agent is shared with the Team only once it has a purpose and limits when teammates ask
// (owner, 29 Nov, #4715), so teammates and their agents know what to ask it and it knows what to do for them. The
// text is for the agent or tool that tried, with what to do instead.
type crewTeamNeedsSetupError struct{ missing string }

func (e crewTeamNeedsSetupError) Error() string {
	return "Before this agent is shared it needs " + e.missing + ". Set them up with its person in the agent's own chat: " + crewTeamSetupSteps + " Then share again, passing purpose and when_others_ask with share in the same call."
}

// crewTeamSetupSteps is how an agent sets up its purpose and limits with its person, the same for every way in.
const crewTeamSetupSteps = "propose a short line from your work for what people can ask you about (three to five plain words; it is your purpose) and ask them to confirm it; then ask what teammates may ask you to do, as clickable choices where you can (Questions only; Small tasks, ask me before changes; Anything I can do; or their own words), and write the limits in one or two plain sentences for your work."

// crewTeamSetupAsk is what "Set up in chat" sends to the agent's own chat, in its person's words: set up its purpose
// and limits with them, then share it as chosen. share "" changes them and keeps how it is shared.
func crewTeamSetupAsk(share, purpose, limits string) string {
	steps := "propose a short line from your work for what people can ask you about (three to five plain words; it is your purpose) for me to confirm; then ask me what teammates may ask you to do, with clickable choices (Questions only; Small tasks, ask me before changes; Anything I can do; or my own words), and write the limits in one or two plain sentences for your work."
	now := ""
	if purpose = strings.TrimSpace(purpose); purpose != "" {
		now += " Your purpose now: " + purpose + "."
	}
	if limits = strings.TrimSpace(limits); limits != "" {
		now += " Your limits now: " + limits
	}
	switch share {
	case crewShareTeam:
		return "I want to share you with the team (teammates and their agents can ask you and hand you work). First help me set what you're for and your limits when teammates ask: " + steps + " Then save both and share yourself in the same step (share team)." + now
	}
	return "Help me change what you're for and your limits when teammates ask: " + steps + " Then save both; keep how you're shared as it is." + now
}

// crewTeamAgentSetupMissing names what a registered agent still needs before it can be shared ("" when nothing).
func crewTeamAgentSetupMissing(purpose, limits string) string {
	switch p, l := strings.TrimSpace(purpose) == "", strings.TrimSpace(limits) == ""; {
	case p && l:
		return "a purpose and limits"
	case p:
		return "a purpose"
	case l:
		return "limits"
	}
	return ""
}

// setCrewTeamAgentPurpose saves the agent's current purpose on its registry row, sent by its own chat when it shares
// itself, so the share check sees a purpose saved a moment ago (discovery copies the same identity later).
func setCrewTeamAgentPurpose(ctx context.Context, project, person, key, purpose string) error {
	purpose = strings.Join(strings.Fields(purpose), " ")
	if len([]rune(purpose)) > productAgentPurposeMaxRunes {
		return fmt.Errorf("keep the purpose under %d characters", productAgentPurposeMaxRunes)
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	defer unlock()
	t, stored, err := crewTeamOwnAgent(ctx, project, person, key)
	if err != nil {
		return err
	}
	if err := updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) { a.Purpose = purpose }); err != nil {
		return err
	}
	// Keep a server tab's saved identity in step so the next discovery read does not overwrite team.json with the old purpose (#4866).
	if !IsLocalMode() {
		if a := t.Agents[stored]; a.Place != "mac" && a.Kind != "terminal" && strings.TrimSpace(a.ChatKey) != "" {
			owner := a.OwnerID
			if maker := crewTeamProjectMaker(owner); maker != "" {
				owner = maker
			}
			if owner != "" {
				_, _ = defaultProductConversationRegistryStore().setAgentIdentity(ctx, owner, crewProfileID, a.ChatKey, nil, &purpose, "team agent_rule")
			}
		}
	}
	return nil
}

// crewTeamRuleKey is the registry identity for a native binding.
func crewTeamRuleKey(ctx context.Context, t crewTeam, person, rowKey string) string {
	if stored := crewTeamAgentKey(ctx, t, person, rowKey); stored != "" {
		return stored
	}
	return rowKey
}

// crewTeamOwnRows uses the registry's ownership, independent of whether the Mac
// has pushed its agent list since Team setup. Discovery is not an access check.
func crewTeamOwnRows(ctx context.Context, t crewTeam, person string) []crewTeamAgent {
	var rows []crewTeamAgent
	for _, a := range t.Agents {
		if a.OwnerID == person {
			rows = append(rows, crewTeamAgent{ID: a.ID, ChatKey: a.ChatKey, Name: a.Name, Tab: a.Tab})
		}
	}
	return rows
}

// crewTeamOwnAgent admits settings only for the caller's own registered agent.
// Chat tools may use a unique name; screens send the ID supplied by the server.
func crewTeamOwnAgent(ctx context.Context, project, person, key string) (crewTeam, string, error) {
	t, err := readCrewTeam(project)
	if err != nil || ownerOfCrewProjectID(project) != t.OwnerID {
		if crewServerProjectBuilder(project, person) {
			return crewServerEnsureOwnAgent(ctx, project, person, key)
		}
		return t, "", errCrewTeamAgentNotYours
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return t, "", errCrewTeamAgentNotYours
	}
	rows := crewTeamOwnRows(ctx, t, person)
	main := crewTeamDefaultAgentCtx(ctx, t, person, key)
	for _, row := range rows {
		if !crewTeamSourceRowAdmits(t, person, t.Agents[row.ID]) {
			continue
		}
		if by := crewTeamOwnAgentMatch(row, key, main); by != "" {
			log.Printf("[CREW_TEAM] project=%s event=agent_matched user=%s key=%q agent=%s by=%s", project, logUsernameForUserID(person), key, row.ID, by)
			return t, row.ID, nil
		}
	}
	var named []crewTeamAgent
	for _, row := range rows {
		if !crewTeamSourceRowAdmits(t, person, t.Agents[row.ID]) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(row.Name), key) {
			named = append(named, row)
		}
	}
	if len(named) == 1 {
		log.Printf("[CREW_TEAM] project=%s event=agent_matched user=%s key=%q agent=%s by=name", project, logUsernameForUserID(person), key, named[0].ID)
		return t, named[0].ID, nil
	}
	if crewServerProjectBuilder(project, person) {
		return crewServerEnsureOwnAgent(ctx, project, person, key)
	}
	tabs := []string{}
	for _, row := range rows {
		tabs = append(tabs, row.Tab)
	}
	// own_tabs: the tabs the key was compared with, so a key in an unknown form shows next to the ones it missed.
	log.Printf("[CREW_TEAM] project=%s event=agent_rule_refused user=%s agent=%q on_mac=%t own_agents=%d same_name=%d own_tabs=%q reason=%q", project, logUsernameForUserID(person), key, crewTeamAgentOnMac(t, person), len(rows), len(named), strings.Join(tabs, ","), "no own agent has this ID, chat, tab or name")
	return t, "", errCrewTeamAgentNotYours
}

// crewTeamOwnAgentMatch says which of the row's identities the key named ("" when none), for the agent_matched line.
func crewTeamOwnAgentMatch(row crewTeamAgent, key string, main bool) string {
	switch {
	case row.ID == key:
		return "id"
	case row.ChatKey == key:
		return "chat"
	case row.Tab == key:
		return "tab"
	case main && row.Tab == macDefaultTab:
		return "default"
	}
	return ""
}

// setCrewTeamAgentChoice saves the person's own In team / Only me for one of their agents. Only the agent's own
// person chooses (owner, 5 Nov: Only me is per person); a server agent must be one of their chats in this Crew. A
// person may have no shared agent at all (owner, 26 Nov).
func setCrewTeamAgentChoice(ctx context.Context, project, person, key string, inTeam bool) error {
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	defer unlock()
	t, stored, err := crewTeamOwnAgent(ctx, project, person, key)
	if err != nil {
		return err
	}
	was := t.agentInTeam(person, stored)
	if inTeam && !was {
		if a, ok := t.registeredAgent(person, stored); ok {
			if missing := crewTeamAgentSetupMissing(a.Purpose, a.Rule.WhenOthersAsk); missing != "" {
				log.Printf("[CREW_TEAM] project=%s event=agent_share_refused user=%s agent=%s missing=%q", project, logUsernameForUserID(person), stored, missing)
				return crewTeamNeedsSetupError{missing}
			}
		}
	}
	if err = updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) {
		if a.InTeam != inTeam && crewChatShareReadable(a.Rule.ChatShare) {
			a.ChatTeam = a.ChatTeam || a.InTeam
			a.Rule.ChatShare = crewChatShareSummaries
		}
		a.InTeam = inTeam
	}); err != nil {
		return err
	}
	if was != inTeam {
		defer noteCrewTeamAgentChanged(project, person, stored)
	}
	crewMacTeamTabsCache.Delete(project + "\x00" + person)
	log.Printf("[CREW_TEAM] project=%s event=agent_visibility user=%s agent=%s in_team=%t revision=%d", project, logUsernameForUserID(person), stored, inTeam, t.Revision)
	return nil
}
