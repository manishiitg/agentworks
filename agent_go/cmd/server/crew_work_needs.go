package server

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Needs-you cards (#2853, owner 16 Nov): an agent asks one person in its Team for
// something with up to three buttons it picks. The card stays pinned in the Team
// panel until that person clicks or the agent withdraws it. A click is the
// person's answer: it goes back to the asking agent as a message from them, and
// "Ask my agent" hands the request to one of the person's own agents instead.
// Only the person asked can answer. Since #2965 each card is a request thread
// addressed to the person, and the click is the reply in that thread.
const crewWorkAskAgentButton = "Ask my agent"

// crewWorkDismissButton closes any Needs-you card without answering it (owner, 5 Dec): a card
// otherwise waits for one of the asker's own buttons. The asker is told, so it stops waiting.
const crewWorkDismissButton = "Dismiss"

// A handover (#7449): a teammate's agent hands work to a person with these two buttons. "Start with my agent" hands it
// to one of the person's own agents, like Ask my agent; "Not now" closes it like Dismiss, and the person's note goes
// back to the sender. The receiver always decides: nothing starts by itself.
const (
	crewWorkStartButton  = "Start with my agent"
	crewWorkNotNowButton = "Not now"
)

// crewWorkSpecialButtons are the buttons the server acts on; an agent's spelling is normalised to these.
var crewWorkSpecialButtons = []string{crewWorkAskAgentButton, crewWorkStartButton, crewWorkNotNowButton, crewWorkDismissButton}

// crewWorkHandsToAgent: the buttons that hand a request to one of the person's own agents.
func crewWorkHandsToAgent(button string) bool {
	button = strings.TrimSpace(button)
	return strings.EqualFold(button, crewWorkAskAgentButton) || strings.EqualFold(button, crewWorkStartButton)
}

// crewWorkHandover: a request sent as a handover (it offers Start with my agent).
func crewWorkHandover(buttons []string) bool {
	return slices.ContainsFunc(buttons, func(b string) bool { return strings.EqualFold(b, crewWorkStartButton) })
}

func crewWorkNotNowText(name, title, note string) string {
	if note = strings.TrimSpace(note); note == "" {
		note = "no note"
	}
	return fmt.Sprintf("%s: not now — %s\n\n(About %q.) Tell your person. Don't hand it to %s again unless your person asks.", name, note, title, name)
}

func crewWorkDismissing(button string, buttons []string) bool {
	return strings.EqualFold(strings.TrimSpace(button), crewWorkDismissButton) && !slices.ContainsFunc(buttons, func(b string) bool { return strings.EqualFold(b, crewWorkDismissButton) })
}

func crewWorkDismissText(name, title string) string {
	return fmt.Sprintf("%s dismissed %q without an answer. Stop waiting on it; ask again only if it still matters.", name, title)
}

type crewWorkRefusal struct{ code, text string }

func (r crewWorkRefusal) Error() string { return r.text }

type crewWorkNeed = apicontract.TeamNeed

// crewWorkNeedsView is the Team panel's pinned cards: the requests still waiting on the viewer, newest first.
func crewWorkNeedsView(team crewTeam, viewer string) []*crewWorkNeed {
	return crewWorkNeedsViewCtx(context.Background(), team, viewer)
}

func crewWorkNeedsViewCtx(ctx context.Context, team crewTeam, viewer string) []*crewWorkNeed {
	return crewWorkNeedsFromRequests(agentTeamRequests(ctx, team, viewer), viewer)
}

// crewWorkNeedsFromRequests keeps only the requests to the viewer: a card is for the person asked, not
// for every Team member or the viewer's other accounts (owner, 19 Nov).
func crewWorkNeedsFromRequests(requests []agentTeamRequest, viewer string) []*crewWorkNeed {
	waiting := []*crewWorkNeed{}
	for _, r := range requests {
		if !r.ForMe {
			continue
		}
		waiting = append(waiting, &crewWorkNeed{ID: r.MessageID, Line: r.Title, Message: needMessage(r.Title, r.Text), Link: r.Ref, For: r.For, ForMe: r.ForMe, Buttons: r.Buttons, Agent: r.Agent, Person: r.Person, Mine: r.personID != "" && r.personID == viewer, State: "waiting", At: r.At, Links: r.links, Files: r.files, Replies: r.replies})
	}
	slices.SortFunc(waiting, func(a, b *crewWorkNeed) int { return b.At.Compare(a.At) })
	return waiting
}

// crewWorkNeedFor resolves who is asked: a current member of the Team, by first name, name or user ID.
func crewWorkNeedFor(team crewTeam, who string) (string, error) {
	who = strings.ToLower(strings.TrimSpace(who))
	if who == "" {
		return "", fmt.Errorf("Say which person you need (their name, as the Team panel shows it)")
	}
	found := []string{}
	for id, label := range crewTeamPersonLabels(team) {
		if !team.member(id) || !crewTeamAccountActive(id) {
			continue
		}
		if who == strings.ToLower(id) || who == strings.ToLower(label) || who == strings.ToLower(crewPersonShortName(id)) || who == strings.ToLower(shareOwnerLabel(id)) {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", fmt.Errorf("Nobody called %s is in this Team. Use a name from the Team panel", who)
	}
	return "", fmt.Errorf("More than one person matches %s. Use their full name", who)
}

func crewWorkNeedButtons(raw []string) ([]string, error) {
	out := []string{}
	for _, b := range raw {
		b = strings.TrimSpace(b)
		if b == "" {
			continue
		}
		if at := slices.IndexFunc(crewWorkSpecialButtons, func(s string) bool { return strings.EqualFold(s, b) }); at >= 0 {
			b = crewWorkSpecialButtons[at]
		}
		if utf8.RuneCountInString(b) > 24 || strings.ContainsAny(b, "\r\n") {
			return nil, fmt.Errorf("Keep each button to a few words (up to 24 characters)")
		}
		if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, b) }) {
			out = append(out, b)
		}
	}
	if len(out) == 0 || len(out) > 3 {
		return nil, fmt.Errorf("Give one to three short buttons, for example Approve, Not now, %s", crewWorkAskAgentButton)
	}
	return out, nil
}

// crewWorkAnswerHelper picks the person's own agent for an "Ask my agent" or "Start with my agent" answer:
// the one named, else their only one. With several it returns the list to choose from. Only the person's
// own agents can take it, never a teammate's.
func crewWorkAnswerHelper(ctx context.Context, team crewTeam, person string, in crewWorkInput) (*crewTeamReachableAgent, map[string]any, error) {
	if !crewWorkHandsToAgent(in.Button) {
		return nil, nil, nil
	}
	refuse := func(reason string, err error) (*crewTeamReachableAgent, map[string]any, error) {
		if strings.EqualFold(strings.TrimSpace(in.Button), crewWorkStartButton) {
			log.Printf("[TEAM_HANDOVER] event=start outcome=refused reason=%s project=%s request=%s person=%s helper=%q", reason, team.ProjectID, in.Need, person, in.Helper)
		}
		return nil, nil, err
	}
	rows := crewTeamOwnSourceRows(ctx, team, person)
	pick := func(ref string) *crewTeamReachableAgent {
		for i := range rows {
			if ref != "" && (rows[i].ID == ref || strings.EqualFold(rows[i].Name, ref)) {
				return &rows[i]
			}
		}
		return nil
	}
	if ref := strings.TrimSpace(in.Helper); ref != "" {
		if row := pick(ref); row != nil {
			return row, nil, nil
		}
		return refuse("not_own_agent", fmt.Errorf("Choose one of your own agents in this Team"))
	}
	switch len(rows) {
	case 0:
		return refuse("no_own_agent", fmt.Errorf("None of your agents is in this Team yet, so there is nobody to hand this to. Answer with another button, or add one of your agents to the Team"))
	case 1:
		return &rows[0], nil, nil
	}
	choose := []map[string]any{}
	for _, row := range rows {
		choose = append(choose, map[string]any{"id": row.ID, "name": row.Name, "online": row.Online})
	}
	return nil, map[string]any{"choose_agent": choose, "note": "Choose which of your agents handles this request."}, nil
}

// needMessage is a request's text for its card, without the title it starts with (a title defaults to the first line).
func needMessage(title, text string) string {
	text, title = strings.TrimSpace(text), strings.TrimSpace(title)
	if title != "" {
		text = strings.TrimSpace(strings.TrimPrefix(text, title))
	}
	return text
}
