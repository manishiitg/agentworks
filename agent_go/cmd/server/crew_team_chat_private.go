package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// Pair ("Work together in this chat": Only me, Chosen people or Whole Team) controls who reads a chat and types in it
// (#8197, crew_team_agent_audience.go). Share ("Let the Team ask it") is separate and lets teammates ask without
// reading the chat. Online project co-owners also see each other’s project chats (#8491).

// crewAgentPersonName is the person an agent is shared by; an online project's agent by the person who made it.
func crewAgentPersonName(owner string) string {
	return crewPersonShortName(firstNonEmptyTrimmed(crewTeamProjectMaker(owner), owner))
}

// crewChatPrivateLine is what a refused read of a Private chat says.
func crewChatPrivateLine(person string) string {
	return crewAgentPersonName(person) + " keeps this chat private. Ask " + crewAgentPersonName(person) + " instead."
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
	viewer := GetUserIDFromContext(r.Context())
	t, err := readCrewTeam(project)
	// A stopped Team has no Mac roster to search. Treat it like a missing
	// Team before an unresolved conversation can look like the viewer's own.
	if os.IsNotExist(err) || (err == nil && !t.On) {
		if viewer != "" && viewer != ownerOfCrewProjectID(project) {
			return &crewChatRefusal{project: project, person: ownerOfCrewProjectID(project), agent: conversation}
		}
		return nil
	}
	if err != nil {
		return &crewChatRefusal{project: project, person: ownerOfCrewProjectID(project), agent: conversation}
	}
	person, tab := crewMacAnyConversation(r.Context(), project, conversation)
	if person == "" || person == viewer {
		return nil
	}
	if t.pairAllowsByOwnerTab(person, tab, viewer, time.Now().UTC()) {
		return nil
	}
	return &crewChatRefusal{project: project, person: person, agent: tab}
}

// crewSessionChatPrivate is a refusal when this server chat is Hidden for the caller.
func (api *StreamingAPI) crewSessionChatPrivate(r *http.Request, session string) *crewChatRefusal {
	return api.crewSessionChatLimit(r, session)
}

// crewSessionChatLimit is the same as crewMacChatLimit for a chat kept on this server: an agent of a Crew on the server, a
// member's server agent, or the server's own chat of a Mac agent it answers for. A teammate's own thread with the agent
// stays theirs; another person's thread with it is the agent's conversation.
func (api *StreamingAPI) crewSessionChatLimit(r *http.Request, session string) *crewChatRefusal {
	return api.crewSessionLimitFor(r, session, crewViewTabs)
}

func (api *StreamingAPI) crewSessionLimitFor(r *http.Request, session string, scope crewTabScope) *crewChatRefusal {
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
	now := time.Now().UTC()
	for _, record := range doc.Entries {
		if record.SessionID != session || record.ProfileID != crewProfileID {
			continue
		}
		project := crewResourceProjectID(record.ConversationKey)
		if scope == crewViewTabs && crewCoOwnerReadsChat(project, owner, caller, record) {
			continue
		}
		t, err := readCrewTeam(project)
		if os.IsNotExist(err) {
			if crewJoinedTeamPairAllows(project, owner, record.ConversationKey, caller, now) {
				continue
			}
			return &crewChatRefusal{project: project, person: owner, agent: record.ConversationKey}
		}
		if err != nil {
			return &crewChatRefusal{project: project, person: owner, agent: record.ConversationKey}
		}
		key := record.ConversationKey
		if crewTeamAgentOnMac(t, owner) {
			key = firstNonEmptyTrimmed(crewMacAgentTabForKey(project, key), key)
		}
		if t.pairAllowsByOwnerKey(r.Context(), owner, key, caller, now) ||
			(key != record.ConversationKey && t.pairAllowsByOwnerKey(r.Context(), owner, record.ConversationKey, caller, now)) {
			continue
		}
		if crewLivesOnServer(project) {
			if admitted, _ := crewServerCoOwnerAdmits(project, owner, record.ConversationKey, caller); admitted {
				continue
			}
		}
		return &crewChatRefusal{project: project, person: owner, agent: key}
	}
	return nil
}
