package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// When others ask: when someone other than an agent's own person asks it, the turn names who is asking and adds only
// the person's own optional rule for the agent (owner, 22 Nov: no default limits; the owner's written rule is the only
// layer). No separate threads, tool or secret changes, or restarts come from it. The rule is kept in the server's
// agent registry row, the one place for every Crew kind; a Mac agent gets it with each message (withAgentRuleArgs).

// crewTeamAgentRule is one agent's settings for other people's asks, set only by the agent's own person.
type crewTeamAgentRule struct {
	Features         string `json:"features,omitempty"`
	Responsibilities string `json:"responsibilities,omitempty"`
	WhenOthersAsk    string `json:"when_others_ask,omitempty"`
	// ChatShare: what teammates see of this agent's chat (crew_team_chat_private.go). Unset is Live chat.
	ChatShare string `json:"chat_share,omitempty"`
	// Audience and People: one-off migration (owner, 12 Dec): an agent once limited to picked people ("chosen") is read as
	// Private (crew_team_agent_audience.go). Delete once every server has moved. Team always means the whole Team.
	Audience string   `json:"audience,omitempty"`
	People   []string `json:"people,omitempty"`
}

// whenOthersAskMaxRunes bounds the rule: it is added to every such turn's instructions.
const whenOthersAskMaxRunes = 1000

// agentRule reads the rule from this person's registered agent.
func (t crewTeam) agentRule(person, key string) crewTeamAgentRule {
	if a, ok := t.registeredAgent(person, key); ok {
		return a.Rule
	}
	return crewTeamAgentRule{}
}

// crewTeamAgentRuleFor reads the rule for one of person's agents from any chat key a turn or a call names; empty when
// the Crew has no Team record here (on a Mac the rule arrives with the call).
func crewTeamAgentRuleFor(ctx context.Context, project, person, key string) crewTeamAgentRule {
	if project == "" || person == "" || IsLocalMode() {
		return crewTeamAgentRule{}
	}
	t, err := readCrewTeam(project)
	if err != nil {
		return crewTeamAgentRule{}
	}
	return t.agentRule(person, crewTeamRuleKey(ctx, t, person, strings.TrimSpace(key)))
}

// withAgentRuleArgs adds the agent person's rule to a call that runs another person's message on a Mac (or a
// published copy): the Mac frames the turn with it.
func withAgentRuleArgs(ctx context.Context, args map[string]any, project, person, key string) map[string]any {
	rule := crewTeamAgentRuleFor(ctx, project, person, key)
	args["when_others_ask"] = rule.WhenOthersAsk
	return args
}

// errWhenOthersAskTooLong refuses a rule over the limit, with what to do instead.
var errWhenOthersAskTooLong = fmt.Errorf("keep the rule under %d characters", whenOthersAskMaxRunes)

// errCrewTeamLimitsNeeded: a shared agent keeps its limits (#4715); it is set to Only me before they are cleared.
var errCrewTeamLimitsNeeded = errors.New("a shared agent needs limits: change them, or make it private first")

// errCrewChatShareUnknown refuses anything but the known choices.
var errCrewChatShareUnknown = errors.New("choose what teammates see of the chat: whole or summaries")

// setCrewTeamAgentRule saves the person's own rule and/or Teammates see for one of their agents (nil leaves that part
// as it is). Only the agent's own person may (crewTeamOwnAgent).
func setCrewTeamAgentRule(ctx context.Context, project, person, key string, text *string, chatShare *string) (crewTeamAgentRule, error) {
	return saveCrewAgentRule(ctx, project, person, key, text, chatShare, nil, nil)
}
func saveCrewAgentRule(ctx context.Context, project, person, key string, text, chatShare, features, responsibilities *string) (crewTeamAgentRule, error) {
	if chatShare != nil && crewChatShareName(*chatShare) == "" {
		return crewTeamAgentRule{}, errCrewChatShareUnknown
	}
	if text != nil {
		trimmed := strings.TrimSpace(*text)
		if len([]rune(trimmed)) > whenOthersAskMaxRunes {
			return crewTeamAgentRule{}, errWhenOthersAskTooLong
		}
		text = &trimmed
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return crewTeamAgentRule{}, err
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return crewTeamAgentRule{}, err
	}
	defer unlock()
	t, stored, err := crewTeamOwnAgent(ctx, project, person, key)
	if err != nil {
		return crewTeamAgentRule{}, err
	}
	rule := t.agentRule(person, stored)
	before := rule
	if features != nil {
		rule.Features = strings.TrimSpace(*features)
	}
	if responsibilities != nil {
		rule.Responsibilities = strings.TrimSpace(*responsibilities)
	}
	if text != nil {
		if *text == "" && rule.WhenOthersAsk != "" && t.agentInTeam(person, stored) {
			return crewTeamAgentRule{}, errCrewTeamLimitsNeeded
		}
		rule.WhenOthersAsk = *text
	}
	if chatShare != nil {
		rule.ChatShare = *chatShare
	}
	if err = updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) { a.Rule = rule }); err != nil {
		return crewTeamAgentRule{}, err
	}
	log.Printf("[CREW_TEAM] project=%s event=agent_rule user=%s agent=%s has_features=%t has_responsibilities=%t has_rule=%t chat_share=%q revision=%d", project, logUsernameForUserID(person), stored, rule.Features != "", rule.Responsibilities != "", rule.WhenOthersAsk != "", rule.ChatShare, t.Revision)
	if chatShare != nil {
		publishCrewPanelChanged(project) // a teammate's open tab shows the chat, the note or the private line at once
	}
	if !reflect.DeepEqual(rule, before) {
		noteCrewTeamAgentChanged(project, person, stored)
	}
	return rule, nil
}

// crewTeamAgentRuleChange is one change to one of the caller's own agents' Team settings, from its Sharing card, a
// tool or the agent's own chat (POST /crew-teams/{project}/agent-rule). Nil leaves that part as it is. in_team is the
// Shared with team switch (crew_team_in_team.go), always with the whole Team; purpose is the agent's current purpose, sent by its own chat when it shares itself.
type crewTeamAgentRuleChange struct {
	Key              string  `json:"agent_key"`
	InTeam           *bool   `json:"in_team,omitempty"`
	Features         *string `json:"features,omitempty"`
	Responsibilities *string `json:"responsibilities,omitempty"`
	WhenOthersAsk    *string `json:"when_others_ask,omitempty"`
	ChatShare        *string `json:"chat_share,omitempty"`
	// Share is only_me (Private) or team; ChatLevel is "whole" or "summaries". Older callers' ChatLevel "private" and
	// KeepChatPrivate true are share only_me (owner, 10 Dec, #6898); KeepChatPrivate false is whole.
	Share           *string `json:"share,omitempty"`
	ChatLevel       *string `json:"chat_level,omitempty"`
	KeepChatPrivate *bool   `json:"keep_chat_private,omitempty"`
	Purpose         *string `json:"purpose,omitempty"`
}

func (c crewTeamAgentRuleChange) empty() bool {
	return c.InTeam == nil && c.Features == nil && c.Responsibilities == nil && c.WhenOthersAsk == nil && c.ChatShare == nil && c.Share == nil && c.ChatLevel == nil && c.KeepChatPrivate == nil && c.Purpose == nil
}

// sharingOnly reports whether a change is only how the agent is shared: Private or Team, and what they see.
func (c crewTeamAgentRuleChange) sharingOnly() bool {
	return !c.empty() && c.Features == nil && c.Responsibilities == nil && c.WhenOthersAsk == nil && c.Purpose == nil
}

// errCrewShareUnknown refuses a share other than the two choices.
var errCrewShareUnknown = errors.New("choose only_me or team")

// applyCrewTeamAgentRule saves one change in a fixed order: the purpose first (sharing checks it), Only me before the
// limits (a shared agent keeps its limits), whether the chat is private before the agent is shared (Only me -> Team with a
// private chat never shows the chat, even briefly), then sharing.
func applyCrewTeamAgentRule(ctx context.Context, project, person string, in crewTeamAgentRuleChange) error {
	if in.Features != nil && len([]rune(*in.Features)) > 200 || in.Responsibilities != nil && len([]rune(*in.Responsibilities)) > 320 {
		return errors.New("use at most 200 characters for features and 320 for responsibilities")
	}
	project, person, in.Key = crewTeamProjectRecordTarget(ctx, project, person, in.Key)
	// Private is Only me (owner, 10 Dec, #6898).
	private := in.ChatLevel != nil && *in.ChatLevel == "private" || in.KeepChatPrivate != nil && *in.KeepChatPrivate || in.ChatShare != nil && *in.ChatShare == crewChatShareAgent
	if private {
		onlyMe := crewShareOnlyMe
		in.Share, in.ChatLevel, in.KeepChatPrivate, in.ChatShare = &onlyMe, nil, nil, nil
	}
	if in.Share != nil {
		inTeam := true
		switch strings.TrimSpace(*in.Share) {
		case crewShareOnlyMe:
			inTeam = false
		case crewShareTeam:
			// Normalize any legacy "write" value to readable unless the change also asks to keep it private.
			if t, stored, err := crewTeamOwnAgent(ctx, project, person, in.Key); err == nil && in.KeepChatPrivate == nil && t.Agents[stored].Rule.ChatShare == crewChatShareWrite {
				live := crewChatShareLive
				in.ChatShare = &live
			}
		default:
			return errCrewShareUnknown
		}
		in.InTeam = &inTeam
	}
	if in.ChatLevel != nil {
		mapped, ok := crewChatShareFromLevel(*in.ChatLevel)
		if !ok {
			return errCrewChatShareUnknown
		}
		in.ChatShare = &mapped
	} else if in.KeepChatPrivate != nil {
		live := crewChatShareLive
		in.ChatShare = &live
	}
	if in.Purpose != nil {
		if err := setCrewTeamAgentPurpose(ctx, project, person, in.Key, *in.Purpose); err != nil {
			return err
		}
	}
	if in.InTeam != nil && !*in.InTeam {
		if err := setCrewTeamAgentChoice(ctx, project, person, in.Key, false); err != nil {
			return err
		}
	}
	if in.Features != nil || in.Responsibilities != nil || in.WhenOthersAsk != nil || in.ChatShare != nil {
		if _, err := saveCrewAgentRule(ctx, project, person, in.Key, in.WhenOthersAsk, in.ChatShare, in.Features, in.Responsibilities); err != nil {
			return err
		}
	}
	if in.InTeam != nil && *in.InTeam {
		if err := setCrewTeamAgentChoice(ctx, project, person, in.Key, true); err != nil {
			return err
		}
	}
	return nil
}

// handleCrewTeamAgentRule is POST /crew-teams/{project}/agent-rule (crewTeamAgentRuleChange).
func handleCrewTeamAgentRule(w http.ResponseWriter, r *http.Request, project, person string) {
	var in crewTeamAgentRuleChange
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in) != nil || in.empty() {
		externalError(w, 400, "invalid_agent", "Choose your agent and give what to change: how it is shared, its purpose or its limits.")
		return
	}
	if t, err := readCrewTeam(project); err == nil {
		person = crewTeamRuleActor(t, person, in.Key)
	}
	// An online project's agent changed from a Team that includes the project is saved on the project's own record
	// (#4940, #6102); the reply reads it back from there.
	targetProject, person, key := crewTeamProjectRecordTarget(r.Context(), project, person, in.Key)
	in.Key = key
	refuse := func(err error) {
		var setup crewTeamNeedsSetupError
		switch {
		case errors.As(err, &setup):
			externalError(w, 409, "needs_setup", setup.Error())
		case errors.Is(err, errCrewTeamAgentNotYours):
			externalError(w, 403, "agent_not_yours", "Only the agent's own person changes its Team settings. Choose one of your own agents.")
		case errors.Is(err, errCrewShareUnknown):
			externalError(w, 400, "invalid_share", "Choose how it is shared: only_me (Private) or team.")
		case errors.Is(err, errWhenOthersAskTooLong):
			externalError(w, 400, "rule_too_long", "Keep the limits under 1000 characters.")
		case errors.Is(err, errCrewTeamLimitsNeeded):
			externalError(w, 409, "limits_needed", "A shared agent needs limits. Change them, or make it private first.")
		case errors.Is(err, errCrewChatShareUnknown):
			externalError(w, 400, "invalid_chat_share", "Choose what teammates see: whole or summaries (chat_level).")
		default:
			externalError(w, 409, "agent_update_failed", "It was not saved. Try again.")
		}
	}
	if err := applyCrewTeamAgentRule(r.Context(), targetProject, person, in); err != nil {
		refuse(err)
		return
	}
	t, stored, err := crewTeamOwnAgent(r.Context(), targetProject, person, in.Key)
	if err != nil {
		refuse(err)
		return
	}
	reg := t.Agents[stored]
	rule := reg.Rule
	inTeam := t.agentInTeam(person, stored)
	externalJSON(w, map[string]any{"in_team": inTeam, "when_others_ask": rule.WhenOthersAsk, "has_rule": rule.WhenOthersAsk != "", "chat_share": rule.ChatShare, "chat_level": crewChatShareLevel(rule.ChatShare), "share": crewShareMode(inTeam, rule.ChatShare), "keep_chat_private": crewChatSharePrivate(rule.ChatShare), "purpose": reg.Purpose, "tab": reg.Tab})
}

// setOwnAgentTeam is an agent's own Team settings from its chat (set_my_agent_identity): its purpose, limits and how
// it is shared, in one change. On a Mac the Team record is on the company server, reached through this Crew's Mac
// online connection; the agent is its Mac tab.
func (api *StreamingAPI) setOwnAgentTeam(ctx context.Context, user, chatKey string, in crewTeamAgentRuleChange) error {
	project := crewResourceProjectID(chatKey)
	if !IsLocalMode() {
		in.Key = chatKey
		return applyCrewTeamAgentRule(ctx, project, user, in)
	}
	b, err := crewroot.ReadSync(project)
	if err != nil || b == nil || b.Side != "local" {
		return fmt.Errorf("turn on this project's Team first (it needs Remote Control on)")
	}
	c, err := desktopConnectionFor(user, b.ConnectionID)
	if err != nil {
		return err
	}
	tab := macSharedAgentTab(project, chatKey)
	if tab == "" {
		return fmt.Errorf("choose one of this project's agents")
	}
	in.Key = macSharedAgentChatKey(b.PeerProjectID, tab)
	return crewTeamRemoteJSON(ctx, user, c, http.MethodPost, "/api/crew-teams/"+url.PathEscape(b.PeerProjectID)+"/agent-rule", in, nil)
}

// askerIsNotAgentOwner names who asks this turn when it is someone other than the agent's own person (ownerID), from
// what every entry point already records on the turn: another person's message to a shared Mac agent (Team, Ask from
// my agent, AgentBridge, MCP, website), a guest's call or Ask (functions, shared links and dashboards, webhooks), an
// agent message from another person's agent, a Slack bot route's sender, or another person's own turn in this Crew
// (WhatsApp included). The owner's own turns and their own schedules name nobody. It only adds an instruction.
func askerIsNotAgentOwner(ctx context.Context, req *QueryRequest, userID, ownerID string) (askerID, askerName, owner, ownerName string, ok bool) {
	owner = firstNonEmptyTrimmed(ownerID, userID)
	if req == nil || owner == "" {
		return "", "", "", "", false
	}
	switch ask := turnSharedAsk(ctx, req); {
	case ask != nil && strings.TrimSpace(ask.Sender) != "":
		askerID, askerName = ask.Sender, ask.SenderName
	case strings.TrimSpace(req.SharedAgentSender) != "":
		askerID = req.SharedAgentSender
	case strings.TrimSpace(req.CrewGuestCaller) != "":
		askerID = req.CrewGuestCaller
	case strings.TrimSpace(req.AskedBy) != "":
		askerID = req.AskedBy
	case req.BotPlatform != "" && strings.TrimSpace(req.BotUserEmail) != "":
		askerID, askerName = req.BotUserEmail, req.BotUserName
		if record := directoryUserFor("", "", req.BotUserEmail); record != nil {
			askerID = record.ID
		}
	case req.BotPlatform != "" && strings.TrimSpace(req.BotUserID) != "" && GetUserFromContext(ctx) != nil && GetUserFromContext(ctx).Provider == "bot_route":
		askerID, askerName = req.BotPlatform+":"+req.BotUserID, req.BotUserName
	default:
		askerID = userID
	}
	askerID = strings.TrimSpace(askerID)
	if askerID == "" || sanitizeUserIDForPath(askerID) == sanitizeUserIDForPath(owner) {
		return "", "", "", "", false
	}
	return askerID, whenOthersAskResolvedName(askerID, askerName, false), owner, whenOthersAskResolvedName(owner, "", true), true
}

// whenOthersAskResolvedName never leaks shareOwnerLabel's "unknown" fallback into the prompt note (#6026).
// On local Mac, the local owner ("default") resolves from saved desktop connections or falls back to "your owner".
func whenOthersAskResolvedName(userID, explicit string, isOwner bool) string {
	if name := strings.TrimSpace(explicit); name != "" && !strings.EqualFold(name, "unknown") {
		return name
	}
	if short := strings.TrimSpace(crewPersonShortName(userID)); short != "" && !strings.EqualFold(short, "unknown") {
		return short
	}
	if isOwner {
		if IsLocalMode() {
			if connections, err := readDesktopConnections(userID); err == nil {
				for _, connection := range connections {
					name := firstNonEmptyTrimmed(connection.User.Username, strings.SplitN(connection.User.Email, "@", 2)[0])
					if name != "" && !strings.EqualFold(name, "unknown") {
						return name
					}
				}
			}
		}
		return "your owner"
	}
	return "a teammate"
}

// turnSharedAsk is the turn's message to a shared Mac agent from another person, kept on the request or its context.
func turnSharedAsk(ctx context.Context, req *QueryRequest) *crewMacSharedAsk {
	if req != nil && req.sharedAsk != nil {
		return req.sharedAsk
	}
	ask, _ := ctx.Value(crewMacSharedAskKey{}).(*crewMacSharedAsk)
	return ask
}

// whenOthersAskNote names who is asking (it is not the agent's own person), then the owner's own rule on the next
// line when set. It adds no default limits (owner, 22 Nov): the agent helps them as it helps its owner, and only the
// owner's written rule narrows that. An instruction to the agent, on a Mac agent's turn and a server agent's alike.
func whenOthersAskNote(askerName, ownerName, rule string) string {
	note := fmt.Sprintf("[%s is asking, not %s.]", askerName, ownerName)
	if rule = strings.TrimSpace(rule); rule != "" {
		note += "\n" + ownerName + "'s limits when teammates ask: " + rule
	}
	return note
}

// whenOthersAskSent remembers the note last given for each session (the conversation the agent resumes, the agent
// and the asker), so it is said once per thread
// and again only when the owner's setting or rule changes (owner, 16 Nov). It lives in memory: after a restart the
// first turn says it again.
var whenOthersAskSent = struct {
	mu   sync.Mutex
	last map[string]string
}{last: map[string]string{}}

// whenOthersAskSentKeep bounds whenOthersAskSent; past it the lines are forgotten and each note is said once more.
const whenOthersAskSentKeep = 4096

// forgetWhenOthersAskSent makes the next turn of this session say its note again.
func forgetWhenOthersAskSent(sessionID string) {
	whenOthersAskSent.mu.Lock()
	defer whenOthersAskSent.mu.Unlock()
	for key := range whenOthersAskSent.last {
		if strings.HasPrefix(key, sessionID+"\x00") {
			delete(whenOthersAskSent.last, key)
		}
	}
}

// whenOthersAskSentState returns first, changed or skipped for this thread's note and remembers it.
func whenOthersAskSentState(threadKey, note string) string {
	whenOthersAskSent.mu.Lock()
	defer whenOthersAskSent.mu.Unlock()
	previous, seen := whenOthersAskSent.last[threadKey]
	if !seen && len(whenOthersAskSent.last) >= whenOthersAskSentKeep {
		// Sessions that never close would otherwise keep their lines forever; forgetting only repeats a note once.
		clear(whenOthersAskSent.last)
	}
	whenOthersAskSent.last[threadKey] = note
	switch {
	case !seen:
		return "first"
	case previous != note:
		return "changed"
	}
	return "skipped"
}

// whenOthersAskForTurn is this turn's note ("" for the agent's own person, or when this thread already has it) and
// logs one line per such turn.
func whenOthersAskForTurn(ctx context.Context, req *QueryRequest, userID, ownerID, agentKey, sessionID string) string {
	askerID, askerName, owner, ownerName, ok := askerIsNotAgentOwner(ctx, req, userID, ownerID)
	if !ok {
		return ""
	}
	rule := ""
	// A Mac turn gets the owner's rule with the ask from the server. On the server the stored rule is the rule, for
	// every ask (a published or Team ask carries none).
	if ask := turnSharedAsk(ctx, req); IsLocalMode() && ask != nil && ask.Sender != "" {
		rule = ask.WhenOthersAsk // the Mac sent the owner's rule with this turn
	} else {
		rule = crewTeamAgentRuleFor(ctx, crewResourceProjectID(agentKey), owner, agentKey).WhenOthersAsk
	}
	note := whenOthersAskNote(askerName, ownerName, rule)
	sent := whenOthersAskSentState(sessionID+"\x00"+agentKey+"\x00"+askerID, note)
	log.Printf("[WHEN_OTHERS_ASK] agent=%s asker=%s asker_name=%q owner=%s owner_name=%q custom=%t sent=%s", agentKey, logUsernameForUserID(askerID), askerName, logUsernameForUserID(owner), ownerName, strings.TrimSpace(rule) != "", sent)
	if sent == "skipped" {
		note = ""
	}
	return note
}

// crewTeamAgentUse is one app or secret (by name) the Crew's agents use; Personal marks the owner's own sign-in.
type crewTeamAgentUse = apicontract.TeamAgentUse

// crewTeamUses lists what the Crew's agents use from its owner, names only,
// marking the apps from the owner's own Vault (their own sign-ins).
func crewTeamUses(ctx context.Context, t crewTeam) ([]crewTeamAgentUse, string) {
	root := crewProjectRootByID(t.ProjectID)
	out := []crewTeamAgentUse{}
	if IsLocalMode() || root == "" {
		return out, ""
	}
	catalog := crewTeamVaultDisplayFor(t.OwnerID)
	note := ""
	if catalog == nil {
		note = "Connected app names will appear when Vault responds."
	}
	seen := map[string]bool{}
	if catalog != nil {
		selected, chosenOnly, _ := projectAppSelection(ctx, root)
		for _, server := range catalog.servers {
			name := firstNonEmptyTrimmed(server.Label, vaultServerName(server.ID))
			if projectVaultAppInUse(ctx, selected, chosenOnly, server.ID) && !seen["app:"+name] {
				seen["app:"+name] = true
				out = append(out, crewTeamAgentUse{Name: name, Kind: "app", Personal: catalog.personal[server.ID]})
			}
		}
	}
	if names, err := productSelectedGlobalSecrets(ctx, crewProfileID, root); err == nil && names != nil {
		for _, name := range *names {
			short := vaultSecretShortName(name)
			if !seen["secret:"+short] {
				seen["secret:"+short] = true
				out = append(out, crewTeamAgentUse{Name: short, Kind: "secret"})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b crewTeamAgentUse) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, note
}

// crewTeamRowUses is what one agent row shows: the owner's own sign-ins only to the owner, on their own agents.
func crewTeamRowUses(all []crewTeamAgentUse, rowOwner, crewOwner, viewer string) []crewTeamAgentUse {
	out := []crewTeamAgentUse{}
	for _, use := range all {
		if use.Personal && (viewer != rowOwner || rowOwner != crewOwner) {
			continue
		}
		out = append(out, use)
	}
	return out
}

// crewTeamWhenOthersLine is the row's fixed line: to the agent's person, that it has no limits unless they write a
// rule; to anyone else, a summary with the owner's rule.
func crewTeamWhenOthersLine(rule crewTeamAgentRule, rowOwnerName string, yours bool) string {
	if yours {
		if rule.WhenOthersAsk != "" {
			return fmt.Sprintf("It helps teammates as it helps you, following your rule: %q", rule.WhenOthersAsk)
		}
		return "It helps teammates as it helps you, with your files, tools and signed-in apps, personal ones included. Add a rule if you want limits."
	}
	line := fmt.Sprintf("It works as %s.", rowOwnerName)
	if rule.WhenOthersAsk != "" {
		line += fmt.Sprintf(" %s's rule: %q", rowOwnerName, rule.WhenOthersAsk)
	}
	return line
}
