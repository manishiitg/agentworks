package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// Sharing an agent is one choice of two (owner, 10 Dec, #6870): Private (only its person) or Team (teammates read its
// chat and ask it, everyone on the team or the people its person picks). It is saved as InTeam on the agent's row.
// Live pairing is a separate start/stop session in crew_team_pair_sessions.go and works on a Private agent too.
const (
	crewShareOnlyMe = "only_me" // shown as Private
	crewShareTeam   = "team"
)

// crewShareMode is the choice as the screens and tools name it.
func crewShareMode(inTeam bool) string {
	if inTeam {
		return crewShareTeam
	}
	return crewShareOnlyMe
}

// crewAgentPersonName is the person an agent is shared by; an online project's agent by the person who made it.
func crewAgentPersonName(owner string) string {
	return crewPersonShortName(firstNonEmptyTrimmed(crewTeamProjectMaker(owner), owner))
}

// crewChatPrivateLine is what a teammate sees in place of the chat, and what a refused read says.
func crewChatPrivateLine(person string) string {
	return "This agent is private to " + crewAgentPersonName(person) + " now."
}

// agentReadableFor says whether viewer may read and ask this agent, by any of its names (crewTeamRuleKey): it is
// shared with the Team and the viewer is among its chosen people.
func (t crewTeam) agentReadableFor(ctx context.Context, viewer, person, key string) bool {
	key = crewTeamRuleKey(ctx, t, person, strings.TrimSpace(key))
	return t.agentInTeam(person, key) && (viewer == person || t.agentRule(person, key).chosen(viewer))
}

func (t crewTeam) anyChatLimit() bool {
	for _, a := range t.Agents {
		if !a.InTeam || a.Rule.Audience == crewTeamAudienceChosen {
			return true
		}
	}
	return false
}

// crewChatRefusal is a read of a private chat: whose agent and which.
type crewChatRefusal struct {
	project, person, agent string
}

// refuse logs the read and answers with the line the screen shows.
func (c *crewChatRefusal) refuse(w http.ResponseWriter, viewer string) {
	log.Printf("[CREW_TEAM] project=%s event=member_watch_refused reason=chat_private user=%s of=%s agent=%s", c.project, logUsernameForUserID(viewer), logUsernameForUserID(c.person), c.agent)
	externalError(w, http.StatusForbidden, "chat_private", crewChatPrivateLine(c.person))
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
	if !t.agentReadableFor(r.Context(), viewer, person, tab) {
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
		if !t.agentReadableFor(r.Context(), caller, owner, key) {
			return &crewChatRefusal{project: project, person: owner, agent: key}
		}
	}
	return nil
}
