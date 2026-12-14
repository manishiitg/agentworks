package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// Sharing is one switch per chat (owner, 12 Dec, #7509; replaces Whole chat / Summaries only of 1 Dec): Team or
// Private. Team means listed in the Team panel and readable by teammates (Catch up, handoff context, fork, team_sync
// search, read_agent_chat); Private means only its person. Live pair messaging is a separate start/stop session in
// crew_team_pair_sessions.go.
const (
	crewShareOnlyMe = "only_me"
	crewShareTeam   = "team"
)

// crewShareMode is who can see and ask the agent, from its saved In team and Shared (#8179: shared only with the
// agent-sharing flag on).
func crewShareMode(inTeam, shared bool) string {
	switch {
	case !inTeam:
		return crewShareOnlyMe
	case shared && agentSharingOn():
		return crewShareShared
	}
	return crewShareTeam
}

// crewAgentPersonName is the person an agent is shared by; an online project's agent by the person who made it.
func crewAgentPersonName(owner string) string {
	return crewPersonShortName(firstNonEmptyTrimmed(crewTeamProjectMaker(owner), owner))
}

// crewChatPrivateLine is what a refused read of a Private chat says.
func crewChatPrivateLine(person string) string {
	return crewAgentPersonName(person) + " keeps this chat private. Ask " + crewAgentPersonName(person) + " instead."
}

// anyChatLimit: some agent in this Team is Private, so a relay or session read must check whose chat it is.
func (t crewTeam) anyChatLimit() bool {
	for _, a := range t.Agents {
		if !a.InTeam {
			return true
		}
	}
	return false
}

// crewChatRefusal is a read of a Private chat: whose agent and which.
type crewChatRefusal struct {
	project, person, agent string
}

// refuse logs the read and answers with the line the screen shows.
func (c *crewChatRefusal) refuse(w http.ResponseWriter, viewer string) {
	code, line := "chat_private", crewChatPrivateLine(c.person)
	log.Printf("[CREW_TEAM] project=%s event=member_watch_refused reason=%s user=%s of=%s agent=%s", c.project, code, logUsernameForUserID(viewer), logUsernameForUserID(c.person), c.agent)
	externalError(w, http.StatusForbidden, code, line)
}

// crewMacAnyConversation resolves whose Mac agent this conversation belongs to (including Private tabs) so
// crewMacChatLimit can refuse a Team member's read of a Private Mac chat with chat_private.
func crewMacAnyConversation(ctx context.Context, project, conversation string) (string, string) {
	for _, person := range crewMacPeople(project) {
		for _, tab := range personMacTabs(ctx, person, project) {
			if tab.ConversationID == conversation {
				return person, tab.Tab
			}
		}
	}
	return "", ""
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
	person, tab := crewMacAnyConversation(r.Context(), project, conversation)
	viewer := GetUserIDFromContext(r.Context())
	if person == "" || person == viewer {
		return nil
	}
	if t.pairAllowsByOwnerTab(person, tab, viewer, time.Now().UTC()) {
		return nil
	}
	if !t.agentInTeam(person, tab) {
		return &crewChatRefusal{project: project, person: person, agent: tab}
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
		if !t.agentInTeam(owner, key) {
			return &crewChatRefusal{project: project, person: owner, agent: key}
		}
	}
	return nil
}
