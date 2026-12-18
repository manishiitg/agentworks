package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Card follow-up (#8197, owner 15 Dec 09:53–09:54): per-person "When <person> asks" lines next to the general limits,
// the agent's "Questions you can ask" (its examples), and "Only these questions": when on, other people and their
// agents may send it only a listed question; its own person and the people paired with it are unaffected. The server
// enforces it at send, laptop and online agents alike (the rule lives on the Team record).

// crewTeamQuestionBlank marks a value the asker fills in ("Status of ___?").
var crewTeamQuestionBlank = regexp.MustCompile(`_{3,}|…`)

// forAsker is the limits for one asker: the general limits plus that person's own line.
func (r crewTeamAgentRule) forAsker(asker string) string {
	text := strings.TrimSpace(r.WhenOthersAsk)
	if line := strings.TrimSpace(r.WhenAsks[strings.TrimSpace(asker)]); line != "" {
		text = strings.TrimSpace(text + "\nWhen " + whenOthersAskResolvedName(asker, "", false) + " asks: " + line)
	}
	return text
}

func normalizeQuestion(s string) string {
	s = strings.ToLower(strings.Join(strings.Fields(s), " "))
	return strings.TrimRight(s, " ?.!")
}

// crewTeamQuestionMatches: text is one of the questions word for word (case, spaces and the end mark aside), a blank
// in a question standing for any value.
func crewTeamQuestionMatches(questions []string, text string) bool {
	got := normalizeQuestion(text)
	if got == "" {
		return false
	}
	for _, q := range questions {
		want := normalizeQuestion(q)
		if want == "" {
			continue
		}
		if !crewTeamQuestionBlank.MatchString(want) {
			if got == want {
				return true
			}
			continue
		}
		parts := crewTeamQuestionBlank.Split(want, -1)
		for i := range parts {
			parts[i] = regexp.QuoteMeta(parts[i])
		}
		if regexp.MustCompile("^" + strings.Join(parts, ".+") + "$").MatchString(got) {
			return true
		}
	}
	return false
}

// crewTeamQuestionsOnlyLine is the refusal: what the asker can send instead.
func crewTeamQuestionsOnlyLine(name string, questions []string) string {
	quoted := make([]string, 0, len(questions))
	for _, q := range questions {
		if q = strings.TrimSpace(q); q != "" {
			quoted = append(quoted, fmt.Sprintf("%q", q))
		}
	}
	if len(quoted) == 0 {
		return name + " answers only its listed questions, and none are listed yet. Ask its person to add some."
	}
	return name + " answers only its listed questions. Send exactly one of these (fill in any ___): " + strings.Join(quoted, ", ")
}

// crewTeamQuestionsOnlyAdmits checks a message to a Team agent against its "Only these questions" switch.
// Its own person (or online-project maker) and full-pair teammates who can type (canPairType) are exempt;
// Share-only and View-only teammates must match a listed question (#8197, #8510).
func crewTeamQuestionsOnlyAdmits(userID string, target triggerTarget, message string) error {
	if IsLocalMode() {
		return nil
	}
	var a crewTeamRegisteredAgent
	var logProject, logAgent string
	id := strings.TrimSpace(target.TeamAgentID)
	if id != "" {
		project := firstNonEmptyTrimmed(target.TeamProjectID, target.CrewID)
		t, ok := crewTeamOfAgent(project, id)
		if !ok {
			if read, err := readCrewTeam(project); err == nil {
				if _, found := read.Agents[id]; found {
					t, ok = read, true
				}
			}
		}
		if !ok {
			return nil
		}
		a = t.withProjectRecord(t.Agents[id])
		logProject, logAgent = t.ProjectID, id
	} else if target.Hosted != nil && target.Hosted.Profile == crewProfileID && crewLivesOnServer(target.Hosted.Project) {
		reg, ok := crewServerProjectAgent(target.Hosted.Project, target.ShareOwnerUserID, target.Hosted.Chat)
		if !ok {
			return nil
		}
		a = reg
		logProject, logAgent = target.Hosted.Project, reg.ID
	} else {
		return nil
	}
	if !a.Rule.QuestionsOnly || userID == "" || userID == a.OwnerID || userID == crewTeamProjectMaker(a.OwnerID) || a.canPairType(userID) {
		return nil
	}
	if crewTeamQuestionMatches(a.Examples, message) {
		log.Printf("[CREW_TEAM] event=questions_only project=%s agent=%s caller=%s outcome=allowed questions=%d", logProject, logAgent, logUsernameForUserID(userID), len(a.Examples))
		return nil
	}
	log.Printf("[CREW_TEAM] event=questions_only project=%s agent=%s caller=%s outcome=refused questions=%d reason=questions_only", logProject, logAgent, logUsernameForUserID(userID), len(a.Examples))
	return admissionRefused(crewTeamQuestionsOnlyLine(firstNonEmptyTrimmed(a.Name, a.Tab, "This agent"), a.Examples))
}

// errWhenAsksPerson refuses a per-person line for someone the agent does not reach.
var errWhenAsksPerson = errors.New("choose people in this Team, or people this agent is shared with, for When <person> asks")

// crewAgentReachesPerson: a Team member, or (Online Agents v1, #9057) an active company member on the agent's ask or
// pairing lists. Per-person lines and pairing for people outside the Team build on this one check.
func crewAgentReachesPerson(t crewTeam, a crewTeamRegisteredAgent, person string) bool {
	person = strings.TrimSpace(person)
	if person == "" {
		return false
	}
	if t.member(person) {
		return true
	}
	if !featureflags.On("online_agents_v1") {
		return false
	}
	listed := slices.Contains(a.AskPeople, person) || slices.Contains(a.OrgAskPeople, person) || slices.Contains(a.People, person)
	return listed && crewTeamAccountActive(person)
}

// resolveWhenAsks turns names or user IDs into people the agent reaches. "" text removes that person's line.
func resolveWhenAsks(t crewTeam, a crewTeamRegisteredAgent, in map[string]string) (map[string]string, error) {
	labels := crewTeamPersonLabels(t)
	out := map[string]string{}
	for who, line := range in {
		who = strings.TrimSpace(who)
		id := ""
		if crewAgentReachesPerson(t, a, who) {
			id = who
		} else {
			for person, label := range labels {
				if strings.EqualFold(label, who) || strings.EqualFold(crewPersonShortName(person), who) {
					id = person
					break
				}
			}
		}
		if id == "" {
			return nil, errWhenAsksPerson
		}
		line = strings.TrimSpace(line)
		if len([]rune(line)) > whenOthersAskMaxRunes {
			return nil, errWhenOthersAskTooLong
		}
		out[id] = line
	}
	return out, nil
}

// saveCrewAgentAskRules saves per-person lines (merged; "" removes one) and the Only these questions switch.
func saveCrewAgentAskRules(ctx context.Context, project, person, key string, whenAsks map[string]string, questionsOnly *bool) error {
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
	lines, err := resolveWhenAsks(t, t.Agents[stored], whenAsks)
	if err != nil {
		return err
	}
	rule := t.agentRule(person, stored)
	before := rule
	if len(lines) > 0 {
		merged := map[string]string{}
		for who, line := range rule.WhenAsks {
			merged[who] = line
		}
		for who, line := range lines {
			if line == "" {
				delete(merged, who)
			} else {
				merged[who] = line
			}
		}
		rule.WhenAsks = merged
		if len(merged) == 0 {
			rule.WhenAsks = nil
		}
	}
	if questionsOnly != nil {
		rule.QuestionsOnly = *questionsOnly
	}
	if err = updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) { a.Rule = rule }); err != nil {
		return err
	}
	log.Printf("[CREW_TEAM] project=%s event=agent_ask_rules user=%s agent=%s when_asks=%d questions_only=%t", project, logUsernameForUserID(person), stored, len(rule.WhenAsks), rule.QuestionsOnly)
	if !reflect.DeepEqual(rule, before) {
		noteCrewTeamAgentChanged(project, person, stored)
	}
	return nil
}

// crewTeamWhenAsksView is the per-person lines as the card shows them, by name.
func crewTeamWhenAsksView(t crewTeam, rule crewTeamAgentRule) []apicontract.TeamWhenAsk {
	if len(rule.WhenAsks) == 0 {
		return nil
	}
	labels := crewTeamPersonLabels(t)
	out := make([]apicontract.TeamWhenAsk, 0, len(rule.WhenAsks))
	for id, line := range rule.WhenAsks {
		name := labels[id]
		if name == "" || name == "unknown" {
			name = whenOthersAskResolvedName(id, "", false)
		}
		out = append(out, apicontract.TeamWhenAsk{UserID: id, Name: name, Line: line})
	}
	slices.SortFunc(out, func(a, b apicontract.TeamWhenAsk) int { return strings.Compare(a.Name, b.Name) })
	return out
}
