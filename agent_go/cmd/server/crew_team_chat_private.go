package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// What teammates see of an agent's chat (owner, 6 Nov; Pair split into its own session 30 Nov, #5108;
// Summaries only added 1 Dec, #5143):
// Share controls who can ask this agent (Only me / Team) and what teammates see of the chat:
//   - "" (Whole chat): readable, catch-up, fork, synced to server, in team digest
//   - "summaries" (Summaries only): ask only, no open/read/fork, synced to server ONLY for daily team digest
//   - "agent": ask only, no server copy, excluded from digest and catch-up. Not offered any more (owner, 10 Dec, #6898:
//     Private is Only me); agents saved with it before keep it until their person changes them.
//
// Live pair messaging is a separate start/stop session in crew_team_pair_sessions.go.
const (
	crewChatShareLive      = ""
	crewChatShareSummaries = "summaries"
	crewChatShareAgent     = "agent"
	crewChatShareWrite     = "write" // legacy value in older team.json; treated as readable
)

func crewChatShareReadable(chatShare string) bool {
	return chatShare == crewChatShareLive || chatShare == crewChatShareWrite
}

// crewChatShareSummariesOnly: chat is kept on the server for the daily team digest only;
// teammates cannot open, read, or fork it (#5143).
func crewChatShareSummariesOnly(chatShare string) bool {
	return chatShare == crewChatShareSummaries
}

// crewChatShareDigestible: chat is synced to the server and included in the daily team digest
// (Whole chat or Summaries only; never Private).
func crewChatShareDigestible(chatShare string) bool {
	return crewChatShareReadable(chatShare) || crewChatShareSummariesOnly(chatShare)
}

// crewChatShareLevel returns the Share card option value ("whole", "summaries", or "private").
func crewChatShareLevel(chatShare string) string {
	switch chatShare {
	case crewChatShareSummaries:
		return "summaries"
	case crewChatShareAgent:
		return "private"
	default:
		return "whole"
	}
}

// crewChatShareFromLevel maps Share card / tool values to the stored Rule.ChatShare value.
func crewChatShareFromLevel(level string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "whole", "whole_chat", "live":
		return crewChatShareLive, true
	case "summaries", "summaries_only":
		return crewChatShareSummaries, true
	case "private", "agent":
		return crewChatShareAgent, true
	default:
		return "", false
	}
}

// crewChatShareOptions name the chat shares, as the share choice shows them.
type crewChatShareOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

var crewChatShareOptions = []crewChatShareOption{
	{crewChatShareLive, "Whole chat"},
	{crewChatShareSummaries, "Summaries only"},
	{crewChatShareAgent, "Private"},
}

// Sharing is two switches (owner, 1 Dec; Pair split out into its own session #5108): who can ask the agent
// (Private or Team). A shared agent can always be asked; its chat is readable by default
// (read, catch up, fork, also while its Mac is off), and a private chat keeps no copy on the server.
// Saved as the two existing fields: shared with the Team (InTeam) and Rule.ChatShare.
const (
	crewShareOnlyMe = "only_me"
	crewShareTeam   = "team"
)

// crewShareMode is who can ask the agent, from its two saved fields.
func crewShareMode(inTeam bool, _ string) string {
	if !inTeam {
		return crewShareOnlyMe
	}
	return crewShareTeam
}

// crewChatSharePrivate: "Keep my chat private" is on.
func crewChatSharePrivate(chatShare string) bool { return chatShare == crewChatShareAgent }

// crewChatShareName is a share's plain name, as the choice shows it; "" when it is not one of the two.
func crewChatShareName(share string) string {
	for _, option := range crewChatShareOptions {
		if option.Value == share {
			return option.Label
		}
	}
	return ""
}

// crewAgentPersonName is the person an agent is shared by; an online project's agent by the person who made it.
func crewAgentPersonName(owner string) string {
	return crewPersonShortName(firstNonEmptyTrimmed(crewTeamProjectMaker(owner), owner))
}

// crewChatPrivateLine is what a teammate sees in place of the chat, and what a refused read says.
func crewChatPrivateLine(person string) string {
	return crewAgentPersonName(person) + " shares this agent, not the chat. Ask it what it's working on, how to do something, or hand it a task."
}

// crewChatSummariesOnlyLine is what a teammate sees when an agent is shared as Summaries only (#5143).
func crewChatSummariesOnlyLine(person string) string {
	return crewAgentPersonName(person) + " shares this agent for summaries only, not the chat. Ask it what it's working on, or check the team digest."
}

// agentChatShare is what other people in the Team see of this agent's chat. The key is any name of the agent
// (crewTeamRuleKey); there is one rule per registered agent.
func (t crewTeam) agentChatShare(ctx context.Context, person, key string) string {
	return t.agentRule(person, crewTeamRuleKey(ctx, t, person, strings.TrimSpace(key))).ChatShare
}

func (t crewTeam) anyChatLimit() bool {
	for _, a := range t.Agents {
		if !a.InTeam || !crewChatShareReadable(a.Rule.ChatShare) || a.Rule.Audience == crewTeamAudienceChosen {
			return true
		}
	}
	return false
}

// crewChatRefusal is a read of a non-readable chat: whose agent, which, and whether it is summaries_only.
type crewChatRefusal struct {
	project, person, agent string
	summariesOnly          bool
}

// refuse logs the read and answers with the line the screen shows.
func (c *crewChatRefusal) refuse(w http.ResponseWriter, viewer string) {
	code, line := "chat_private", crewChatPrivateLine(c.person)
	if c.summariesOnly {
		code, line = "summaries_only", crewChatSummariesOnlyLine(c.person)
	}
	log.Printf("[CREW_TEAM] project=%s event=member_watch_refused reason=%s user=%s of=%s agent=%s", c.project, code, logUsernameForUserID(viewer), logUsernameForUserID(c.person), c.agent)
	externalError(w, http.StatusForbidden, code, line)
}

// crewMacChatLimit is set when the caller is not the person of the Mac agent this relay conversation belongs to and that
// person limits its chat. It stands before the relay's reads and the Mac-off reads (crewMacOffRead).
func (api *StreamingAPI) crewMacChatLimit(r *http.Request, project, conversation string) *crewChatRefusal {
	t, err := readCrewTeam(project)
	if os.IsNotExist(err) || err == nil && !t.anyChatLimit() {
		return nil
	}
	if err != nil {
		return &crewChatRefusal{project: project, person: ownerOfCrewProjectID(project), agent: conversation}
	}
	person, tab := crewMacTeamConversation(r.Context(), project, conversation)
	viewer := GetUserIDFromContext(r.Context())
	if person == "" || person == viewer {
		return nil
	}
	if t.pairAllowsByOwnerTab(person, tab, viewer, time.Now().UTC()) {
		return nil
	}
	inTeam := t.agentInTeam(person, tab)
	share := t.agentChatShareFor(r.Context(), viewer, person, tab)
	if !inTeam || !crewChatShareReadable(share) {
		return &crewChatRefusal{project: project, person: person, agent: tab, summariesOnly: inTeam && crewChatShareSummariesOnly(share)}
	}
	return nil
}

// crewSessionChatPrivate is a refusal when this server chat is Hidden for the caller.
func (api *StreamingAPI) crewSessionChatPrivate(r *http.Request, session string) *crewChatRefusal {
	return api.crewSessionChatLimit(r, session)
}

// crewSessionChatLimit is the same as crewMacChatLimit for a chat kept on this server: an agent of a Crew on the server, a
// member's server agent, or the server's own chat of a Mac agent it answers for. A teammate's own thread with the agent
// stays theirs; another person's thread with it is the agent's conversation.
func (api *StreamingAPI) crewSessionChatLimit(r *http.Request, session string) *crewChatRefusal {
	caller := GetUserIDFromContext(r.Context())
	if IsLocalMode() || caller == "" || strings.TrimSpace(session) == "" {
		return nil
	}
	owner := api.crewSessionRecordedOwner(session)
	if owner == "" || owner == caller {
		return nil
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(r.Context(), productConversationRegistryPath(owner))
	if err != nil {
		return nil // the read's own check cannot place this chat either and refuses it
	}
	for _, record := range doc.Entries {
		if record.SessionID != session || record.ProfileID != crewProfileID {
			continue
		}
		project := crewResourceProjectID(record.ConversationKey)
		t, err := readCrewTeam(project)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return &crewChatRefusal{project: project, person: owner, agent: record.ConversationKey}
		}
		if !t.anyChatLimit() {
			continue
		}
		key := record.ConversationKey
		if crewTeamAgentOnMac(t, owner) {
			key = firstNonEmptyTrimmed(crewMacAgentTabForKey(project, key), key)
		}
		if t.pairAllowsByOwnerKey(r.Context(), owner, key, caller, time.Now().UTC()) {
			continue
		}
		inTeam := t.agentInTeam(owner, key)
		share := t.agentChatShareFor(r.Context(), caller, owner, key)
		if !inTeam || !crewChatShareReadable(share) {
			return &crewChatRefusal{project: project, person: owner, agent: key, summariesOnly: inTeam && crewChatShareSummariesOnly(share)}
		}
	}
	return nil
}
