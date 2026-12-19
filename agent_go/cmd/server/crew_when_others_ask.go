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
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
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
	// Icon is one emoji or a small picture (crew_agent_icon.go).
	Icon string `json:"icon,omitempty"`
	// WhenAsks are per-person lines ("When <person> asks: …") by user ID, added to that person's asks only (#8197).
	WhenAsks map[string]string `json:"when_asks,omitempty"`
	// QuestionsOnly: others may send only a listed question (its examples); its person and pairs are unaffected.
	QuestionsOnly bool `json:"questions_only,omitempty"`
	// ChatShare: one-off migration (owner, 12 Dec, #7509): the old Whole chat / Summaries only / Agent only level, read
	// only to collapse it to Team (withoutChosenAudience). Delete once every server has moved.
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
	sender, _ := args["sender_id"].(string)
	args["when_others_ask"] = rule.forAsker(sender)
	return args
}

// errWhenOthersAskTooLong refuses a rule over the limit, with what to do instead.
var errWhenOthersAskTooLong = fmt.Errorf("keep the rule under %d characters", whenOthersAskMaxRunes)

// saveCrewAgentRule saves the person's own card and limits for one of their agents (nil leaves a part as it is). Only
// the agent's own person may (crewTeamOwnAgent).
func saveCrewAgentRule(ctx context.Context, project, person, key string, text, features, responsibilities, icon *string) (crewTeamAgentRule, error) {
	if icon != nil {
		clean, err := cleanAgentIcon(*icon)
		if err != nil {
			return crewTeamAgentRule{}, err
		}
		icon = &clean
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
		rule.WhenOthersAsk = *text
	}
	if icon != nil {
		rule.Icon = *icon
	}
	if err = updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) { a.Rule = rule }); err != nil {
		return crewTeamAgentRule{}, err
	}
	log.Printf("[CREW_TEAM] project=%s event=agent_rule user=%s agent=%s has_features=%t has_responsibilities=%t has_rule=%t icon=%s revision=%d", project, logUsernameForUserID(person), stored, rule.Features != "", rule.Responsibilities != "", rule.WhenOthersAsk != "", agentIconKind(rule.Icon), t.Revision)
	if !reflect.DeepEqual(rule, before) {
		noteCrewTeamAgentChanged(project, person, stored)
	}
	return rule, nil
}

// crewTeamAgentRuleChange is one change to one of the caller's own agents' Team settings, from its Sharing card, a
// tool or the agent's own chat (POST /crew-teams/{project}/agent-rule). Nil leaves that part as it is. Pair is who
// works in its chat (#8197): only_me, chosen (with People) or whole_team (setCrewTeamAgentAudience); Share turns "Let
// the Team ask it" on or off (setCrewTeamAgentShare); purpose is the agent's current purpose, sent by its own chat. FromChat marks a change from the agent's own chat,
// which fills its own card in that turn, so the reply asks for no card draft.
type crewTeamAgentRuleChange struct {
	Key              string                              `json:"agent_key"`
	AccessChanges    []apicontract.TeamShareAccessChange `json:"access_changes,omitempty"`
	AskPeople        *[]string                           `json:"ask_people,omitempty"`
	People           []string                            `json:"people,omitempty"`
	Features         *string                             `json:"features,omitempty"`
	Responsibilities *string                             `json:"responsibilities,omitempty"`
	WhenOthersAsk    *string                             `json:"when_others_ask,omitempty"`
	Icon             *string                             `json:"icon,omitempty"`
	PairAccess       *crewPairAccess                     `json:"pair_access,omitempty"`
	Pair             *string                             `json:"pair,omitempty"`
	PairTimer        *string                             `json:"pair_timer,omitempty"`
	Share            *bool                               `json:"share,omitempty"`
	OrgShared        *bool                               `json:"org_shared,omitempty"`
	OrgAskTeams      *[]string                           `json:"org_ask_teams,omitempty"`
	OrgAskPeople     *[]string                           `json:"org_ask_people,omitempty"`
	Purpose          *string                             `json:"purpose,omitempty"`
	// WhenAsks: per-person lines by name or user ID ("" removes one); QuestionsOnly: the Only these questions switch.
	WhenAsks      map[string]string `json:"when_asks,omitempty"`
	QuestionsOnly *bool             `json:"questions_only,omitempty"`
	FromChat      bool              `json:"from_chat,omitempty"`
}

func (c crewTeamAgentRuleChange) hasRawSharing() bool {
	return c.Pair != nil || len(c.People) > 0 || c.PairAccess != nil || c.PairTimer != nil || c.Share != nil || c.AskPeople != nil || c.OrgShared != nil || c.OrgAskTeams != nil || c.OrgAskPeople != nil
}

func (c crewTeamAgentRuleChange) empty() bool {
	return c.Features == nil && c.Responsibilities == nil && c.WhenOthersAsk == nil && c.Icon == nil && len(c.AccessChanges) == 0 && c.AskPeople == nil && c.Pair == nil && c.PairTimer == nil && c.Share == nil && c.OrgShared == nil && c.OrgAskTeams == nil && c.OrgAskPeople == nil && c.Purpose == nil && c.WhenAsks == nil && c.QuestionsOnly == nil
}

// sharingOnly reports whether a change is only its Pair, Share, Ask, or Org Ask settings.
func (c crewTeamAgentRuleChange) sharingOnly() bool {
	return !c.empty() && c.Features == nil && c.Responsibilities == nil && c.WhenOthersAsk == nil && c.Icon == nil && c.Purpose == nil && c.WhenAsks == nil && c.QuestionsOnly == nil
}

// errCrewShareUnknown refuses a pair other than the three choices.
var errCrewShareUnknown = errors.New("choose only_me, chosen or whole_team for pair")

// applyCrewTeamAgentRule validates the full patch first so invalid fields never leave partial writes,
// then saves in a fixed order: purpose first, Only me and Share off before limits, then pairing,
// Team Share on, and Organization Ask audiences atomically.
func applyCrewTeamAgentRule(ctx context.Context, project, person string, in crewTeamAgentRuleChange) error {
	if in.Features != nil && len([]rune(*in.Features)) > 200 || in.Responsibilities != nil && len([]rune(*in.Responsibilities)) > 320 {
		return errors.New("use at most 200 characters for features and 320 for responsibilities")
	}
	if in.Purpose != nil && len([]rune(strings.Join(strings.Fields(*in.Purpose), " "))) > productAgentPurposeMaxRunes {
		return fmt.Errorf("keep the purpose under %d characters", productAgentPurposeMaxRunes)
	}
	if in.WhenOthersAsk != nil && len([]rune(strings.TrimSpace(*in.WhenOthersAsk))) > whenOthersAskMaxRunes {
		return errWhenOthersAskTooLong
	}
	if in.Icon != nil {
		if _, err := cleanAgentIcon(*in.Icon); err != nil {
			return err
		}
	}
	project, person, in.Key = crewTeamProjectRecordTarget(ctx, project, person, in.Key)
	if len(in.AccessChanges) > 0 && in.hasRawSharing() {
		return errShareAmbiguousChange
	}
	if len(in.AccessChanges) > 0 {
		if _, err := planCrewTeamAccessChanges(ctx, project, person, in.Key, in.AccessChanges); err != nil {
			return err
		}
	}
	share := ""
	if in.Pair != nil {
		share = strings.TrimSpace(*in.Pair)
		if share != crewTeamAudienceOnlyMe && share != crewTeamAudienceChosen && share != crewTeamAudienceWholeTeam {
			return errCrewShareUnknown
		}
	}
	if in.PairAccess != nil && (!crewPairAccessEnabled() || share == "") {
		return errPairAccess
	}
	if ((share != "" && share != crewTeamAudienceOnlyMe) || (in.Share != nil && *in.Share)) && onlineProjectSpace(project) == onlineSpaceMine {
		return errOnlineSpaceRule{space: onlineSpaceMine}
	}
	if err := validateCrewTeamAskPeoplePatch(ctx, project, person, in.Key, in.AskPeople); err != nil {
		return err
	}
	if _, err := validateCrewTeamOrgAskPatch(ctx, project, person, in.Key, in.OrgShared, in.OrgAskTeams, in.OrgAskPeople); err != nil {
		return err
	}
	timerAction, err := validateCrewPairTimerRequest(share, in.PairTimer)
	if err != nil {
		reason := "invalid_pair_timer"
		if errors.Is(err, errCrewPairTimerDisabled) {
			reason = "pair_timer_disabled"
		}
		logTeamShareDecision("refused", project, in.Key, person, share, crewPairAccessLogLabel(in.PairAccess), "", reason)
		return err
	}
	if in.Purpose != nil {
		if err := setCrewTeamAgentPurpose(ctx, project, person, in.Key, *in.Purpose); err != nil {
			return err
		}
	}
	if share == crewTeamAudienceOnlyMe || timerAction == crewPairTimerEnd {
		if share == crewTeamAudienceOnlyMe {
			if err := saveCrewTeamPairWithTimer(ctx, project, person, in.Key, share, nil, nil, timerAction); err != nil {
				return err
			}
		} else {
			if err := applyCrewTeamPairTimer(ctx, project, person, in.Key, timerAction); err != nil {
				return err
			}
		}
	}
	if in.Share != nil && !*in.Share {
		if err := setCrewTeamAgentShare(ctx, project, person, in.Key, false); err != nil {
			return err
		}
	}
	if in.Features != nil || in.Responsibilities != nil || in.WhenOthersAsk != nil || in.Icon != nil {
		if _, err := saveCrewAgentRule(ctx, project, person, in.Key, in.WhenOthersAsk, in.Features, in.Responsibilities, in.Icon); err != nil {
			return err
		}
	}
	if in.WhenAsks != nil || in.QuestionsOnly != nil {
		if err := saveCrewAgentAskRules(ctx, project, person, in.Key, in.WhenAsks, in.QuestionsOnly); err != nil {
			return err
		}
	}
	if share != "" && share != crewTeamAudienceOnlyMe {
		if err := saveCrewTeamPairWithTimer(ctx, project, person, in.Key, share, in.People, in.PairAccess, timerAction); err != nil {
			return err
		}
	} else if timerAction != "" && timerAction != crewPairTimerEnd && share == "" {
		if err := applyCrewTeamPairTimer(ctx, project, person, in.Key, timerAction); err != nil {
			return err
		}
	}
	if len(in.AccessChanges) > 0 {
		if err := applyCrewTeamAccessChanges(ctx, project, person, in.Key, in.AccessChanges); err != nil {
			return err
		}
	}
	if in.Share != nil && *in.Share {
		if err := setCrewTeamAgentShare(ctx, project, person, in.Key, true); err != nil {
			return err
		}
	}
	if in.AskPeople != nil {
		if err := setCrewTeamAgentAskPeople(ctx, project, person, in.Key, *in.AskPeople); err != nil {
			return err
		}
	}
	if in.OrgShared != nil || in.OrgAskTeams != nil || in.OrgAskPeople != nil {
		if err := setCrewTeamAgentOrgAsk(ctx, project, person, in.Key, in.OrgShared, in.OrgAskTeams, in.OrgAskPeople); err != nil {
			return err
		}
	}
	return nil
}

// crewTeamRuleErrorReason maps agent-rule and share-access errors to stable machine reason codes
// for structured refusal logs (never raw err.Error() free text, #9088).
func crewTeamRuleErrorReason(err error) string {
	var spaceRule errOnlineSpaceRule
	switch {
	case errors.As(err, &spaceRule):
		return "online_space_rule"
	case errors.Is(err, errOrgShareOnlineOnly):
		return "online_only_org_share"
	case errors.Is(err, errOrgAskFeatureOff):
		return "feature_off"
	case errors.Is(err, errOrgAskInvalidAudience):
		return "invalid_org_ask_audience"
	case errors.Is(err, errOrgAskOnly):
		return "org_ask_only"
	case errors.Is(err, errShareAmbiguousChange):
		return "ambiguous_share_change"
	case errors.Is(err, errShareTeamAccessApplies):
		return "team_access_applies"
	case errors.Is(err, errCrewTeamNotActive):
		return "team_not_active"
	case errors.Is(err, errCrewTeamAgentNotYours):
		return "agent_not_yours"
	case errors.Is(err, errPairAccess):
		return "invalid_pair_access"
	case errors.Is(err, errCrewPairTimerDisabled):
		return "pair_timer_disabled"
	case errors.Is(err, errCrewPairTimerInvalid):
		return "invalid_pair_timer"
	case errors.Is(err, errCrewPairSessionExpired):
		return "pair_expired"
	case errors.Is(err, errCrewShareUnknown):
		return "invalid_pair"
	case errors.Is(err, errCrewTeamAudiencePerson):
		return "invalid_people"
	case errors.Is(err, errCrewPairTerminal):
		return "terminal_agent"
	case errors.Is(err, errWhenAsksPerson):
		return "invalid_people"
	case errors.Is(err, errWhenOthersAskTooLong):
		return "rule_too_long"
	default:
		return "agent_update_failed"
	}
}

// handleCrewTeamAgentRule is POST /crew-teams/{project}/agent-rule (crewTeamAgentRuleChange).
func handleCrewTeamAgentRule(w http.ResponseWriter, r *http.Request, project, person string) {
	var in crewTeamAgentRuleChange
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in) != nil || in.empty() {
		externalError(w, 400, "invalid_agent", "Choose your agent and give what to change: who works in its chat (pair), whether the Team can ask it (share), its purpose or its limits.")
		return
	}
	caller, owner := person, ""
	if t, err := readCrewTeam(project); err == nil {
		person, owner = crewTeamRuleActor(t, person, in.Key), t.OwnerID
	}
	// An online project's agent changed from a Team that includes the project is saved on the project's own record
	// (#4940, #6102); the reply reads it back from there.
	targetProject, person, key := crewTeamProjectRecordTarget(r.Context(), project, person, in.Key)
	in.Key = key
	refuse := func(err error) {
		log.Printf("[CREW_TEAM] project=%s event=agent_rule_refused agent=%q caller=%s resolved_person=%s owner=%s from_chat=%t reason=%s", targetProject, in.Key, logUsernameForUserID(caller), logUsernameForUserID(person), logUsernameForUserID(owner), in.FromChat, crewTeamRuleErrorReason(err))
		var spaceRule errOnlineSpaceRule
		switch {
		case errors.As(err, &spaceRule):
			externalError(w, 409, "online_space_rule", spaceRule.Error())
		case errors.Is(err, errOrgShareOnlineOnly):
			externalError(w, 400, "online_only_org_share", err.Error())
		case errors.Is(err, errOrgAskFeatureOff):
			externalError(w, 403, "feature_off", err.Error())
		case errors.Is(err, errOrgAskInvalidAudience):
			externalError(w, 400, "invalid_org_ask_audience", err.Error())
		case errors.Is(err, errOrgAskOnly):
			externalError(w, 400, "org_ask_only", err.Error())
		case errors.Is(err, errShareAmbiguousChange):
			externalError(w, 400, "ambiguous_share_change", err.Error())
		case errors.Is(err, errShareTeamAccessApplies):
			externalError(w, 400, "team_access_applies", err.Error())
		case errors.Is(err, errCrewTeamNotActive):
			externalError(w, 409, "team_not_active", err.Error())
		case errors.Is(err, errCrewTeamAgentNotYours):
			externalError(w, 403, "agent_not_yours", "Only the agent's own person changes its Team settings. Choose one of your own agents.")
		case errors.Is(err, errPairAccess):
			externalError(w, 400, "invalid_pair_access", err.Error())
		case errors.Is(err, errCrewPairTimerDisabled):
			externalError(w, 403, "pair_timer_disabled", "Timed chat sharing is not enabled on this server.")
		case errors.Is(err, errCrewPairTimerInvalid):
			externalError(w, 400, "invalid_pair_timer", err.Error())
		case errors.Is(err, errCrewPairSessionExpired):
			externalError(w, 409, "pair_expired", "This shared session ended.")
		case errors.Is(err, errCrewShareUnknown):
			externalError(w, 400, "invalid_pair", "Choose who works in this chat with you: pair=only_me, chosen (with people) or whole_team.")
		case errors.Is(err, errCrewTeamAudiencePerson):
			externalError(w, 400, "invalid_people", "Choose people who are in this Team.")
		case errors.Is(err, errCrewPairTerminal):
			externalError(w, 400, "terminal_agent", "A terminal agent pairs with the whole Team or only you.")
		case errors.Is(err, errWhenAsksPerson):
			externalError(w, 400, "invalid_people", "Choose people who are in this Team for a When <person> asks line.")
		case errors.Is(err, errWhenOthersAskTooLong):
			externalError(w, 400, "rule_too_long", "Keep the limits under 1000 characters.")
		default:
			externalError(w, 409, "agent_update_failed", "It was not saved. Try again.")
		}
	}
	if err := applyCrewTeamAgentRule(r.Context(), targetProject, person, in); err != nil {
		refuse(err)
		return
	}
	t, stored, err := crewTeamOwnAgent(r.Context(), targetProject, person, in.Key)
	if err != nil && (in.OrgShared != nil || in.OrgAskTeams != nil || in.OrgAskPeople != nil || len(in.AccessChanges) > 0) && !IsLocalMode() && crewLivesOnServer(targetProject) && person == ownerOfCrewProjectID(targetProject) {
		if loaded, readErr := readCrewTeam(targetProject); readErr == nil {
			for id, a := range loaded.Agents {
				if id != "" && (id == in.Key || a.ChatKey == in.Key || a.Tab == in.Key) {
					t, stored, err = loaded, id, nil
					break
				}
			}
		}
	}
	if err != nil {
		refuse(err)
		return
	}
	reconcileClaudeMirrorsForTeamAgent(r.Context(), targetProject, person, stored)
	now := crewPairNow()
	reg := t.withProjectRecord(t.Agents[stored])
	rule := reg.Rule
	askPeople := crewAskPeopleView(t, reg.OwnerID, reg.AskPeople)
	if askPeople == nil {
		askPeople = []apicontract.TeamAudiencePerson{}
	}
	orgTeams := orgAskTeamsView(reg.OrgAskTeams)
	if orgTeams == nil {
		orgTeams = []apicontract.TeamOrgAudienceTeam{}
	}
	orgPeople := orgAskPeopleView(reg.OrgAskPeople)
	if orgPeople == nil {
		orgPeople = []apicontract.TeamAudiencePerson{}
	}
	pair := reg.audienceAt(now)
	pairExpiresAt := reg.activePairExpiresAt(now)
	// Let the Team / Organization / named teammates ask turned on with no card yet: the screen asks the chat's own backend to draft
	// the card in one side call (POST /sessions/{id}/agent-card, #8197, #8828, #8903, #9008), with no turn in the chat.
	batchAsk := accessChangesHasAskGrant(in.AccessChanges)
	turnedOnTeamAsk := reg.Shared && ((in.Share != nil && *in.Share) || batchAsk)
	turnedOnNamedAsk := len(reg.AskPeople) > 0 && ((in.AskPeople != nil && len(*in.AskPeople) > 0) || batchAsk)
	turnedOnOrgAsk := reg.hasOrgAsk() && ((in.OrgShared != nil && *in.OrgShared) || (in.OrgAskTeams != nil && len(*in.OrgAskTeams) > 0) || (in.OrgAskPeople != nil && len(*in.OrgAskPeople) > 0) || batchAsk)
	draft := (turnedOnTeamAsk || turnedOnNamedAsk || turnedOnOrgAsk) && !in.FromChat && (strings.TrimSpace(reg.Purpose) == "" || strings.TrimSpace(rule.WhenOthersAsk) == "")
	out := apicontract.TeamAgentRuleResponse{
		Pair:             apicontract.TeamAudience(pair),
		PairAccess:       reg.PairAccess,
		PairTimerEnabled: crewPairTimerEnabled(),
		PairExpiresAt:    pairExpiresAt,
		People:           t.pairViewFor(stored, now),
		Share:            reg.Shared,
		AskPeople:        askPeople,
		OrgShared:        reg.OrgShared,
		OrgAskTeams:      orgTeams,
		OrgAskPeople:     orgPeople,
		WhenOthersAsk:    rule.WhenOthersAsk,
		HasRule:          rule.WhenOthersAsk != "",
		Purpose:          reg.Purpose,
		Tab:              reg.Tab,
		QuestionsOnly:    rule.QuestionsOnly,
		WhenAsks:         crewTeamWhenAsksView(t, rule),
		DraftCard:        draft,
	}
	log.Printf("[CREW_TEAM] project=%s event=agent_rule_saved user=%s agent=%s pair=%s people=%d shared=%t ask_people=%d org_shared=%t org_teams=%d org_people=%d has_purpose=%t has_rule=%t draft_card=%t from_chat=%t", targetProject, logUsernameForUserID(person), stored, pair, len(reg.People), reg.Shared, len(reg.AskPeople), reg.OrgShared, len(reg.OrgAskTeams), len(reg.OrgAskPeople), strings.TrimSpace(reg.Purpose) != "", rule.WhenOthersAsk != "", draft, in.FromChat)
	externalJSON(w, out)
}

// setOwnAgentTeam is an agent's own Team settings from its chat (set_my_agent_identity): its purpose, limits and how
// it is shared, in one change. On a Mac the Team record is on the company server, reached through this Crew's Mac
// online connection; the agent is its Mac tab.
func (api *StreamingAPI) setOwnAgentTeam(ctx context.Context, user, chatKey string, in crewTeamAgentRuleChange) error {
	project := crewResourceProjectID(chatKey)
	if !IsLocalMode() {
		in.Key = chatKey
		if err := applyCrewTeamAgentRule(ctx, project, user, in); err != nil {
			return err
		}
		if _, stored, err := crewTeamOwnAgent(ctx, project, user, chatKey); err == nil {
			reconcileClaudeMirrorsForTeamAgent(ctx, project, user, stored)
		}
		return nil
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
		if featureflags.On("online_agents_v1") {
			// v1 §9: the same matching as Watchers. A match only picks the guidance line; it never makes the sender
			// the owner, who alone may change the agent's instructions, limits or sharing.
			if who, method := resolvePlaceSender(ctx, req.BotPlatform, req.BotUserID, ""); who != "" && sanitizeUserIDForPath(who) != sanitizeUserIDForPath(owner) {
				askerID = who
			} else if who != "" {
				log.Printf("[PLACE_IDENTITY] event=owner_match_ignored place=%s external=%s method=%s reason=owner_needs_sign_in", req.BotPlatform, req.BotUserID, method)
			}
		}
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
		agentKey = askThreadParent(agentKey, sessionID)
		rule = crewTeamAgentRuleFor(ctx, crewResourceProjectID(agentKey), owner, agentKey).forAsker(askerID)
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
