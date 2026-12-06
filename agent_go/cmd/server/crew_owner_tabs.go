package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

// Tab control belongs to the person whose registry holds the conversation.
// Owners share the Crew and can observe every owner's tabs; they never adopt
// another owner's conversation to type into it. Messages keep their own sender.

func crewOwnerDefaultChatKey(project, user string) string {
	sum := sha256.Sum256([]byte(sanitizeUserIDForPath(user)))
	return project + codeChatSideMarker + "owner-" + hex.EncodeToString(sum[:8])
}

type crewOwnerChat struct {
	Record   ProductConversationRecord
	Identity ProductAgentIdentity
	OwnerID  string
}

func crewOwnerTabPeople(caller, workspace string) []string {
	if !isCrewProjectPath(workspace) || !crewProjectOwnedByCaller(caller, workspace) {
		return nil
	}
	owner, ok := crewProjectOwnerID(workspace)
	if !ok {
		return nil
	}
	return append([]string{owner}, crewCoOwnerIDs(workspace)...)
}

func crewOwnerChatRecords(ctx context.Context, caller, profile, project, workspace string) ([]crewOwnerChat, error) {
	people := crewOwnerTabPeople(caller, workspace)
	// A User lists only their own chats (crew_setup_lock.go); the owner's newest chat opened for them and was refused.
	if len(people) == 0 || crewIsProjectUser(workspace, caller) {
		people = []string{caller}
	}
	store := defaultProductConversationRegistryStore()
	out := []crewOwnerChat{}
	// One session is one tab. A project-wide session ID ("code:project:<id>") can sit in two
	// owners' registries (one from use before becoming a co-owner); the main owner, listed first, keeps it.
	claimed := map[string]bool{}
	for _, person := range people {
		records, err := store.projectChats(ctx, person, profile, project)
		if err != nil {
			return nil, err
		}
		identities, err := store.agentIdentities(ctx, person, profile, project)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			if canonicalCrewWorkspaceRoot(record.WorkspacePath) != canonicalCrewWorkspaceRoot(workspace) {
				continue
			}
			if record.SessionID != "" && claimed[record.SessionID] {
				continue
			}
			// Tabs left by the removed offline copies stay hidden until the one-off cleanup removes them (#3194).
			if crewOfflineCopyHomeKey(project, record.ConversationKey) {
				continue
			}
			// Only me / Chosen people: another person who builds this Crew does not see the agent unless admitted or paired.
			if person != caller {
				if !IsLocalMode() && crewLivesOnServer(project) {
					admitted, _ := crewServerCoOwnerAdmits(project, person, record.ConversationKey, caller)
					if !admitted && !crewTeamPairAllowsFor(ctx, project, person, record.ConversationKey, caller) {
						continue
					}
				} else if !crewAgentInTeam(project, person, record.ConversationKey) && !crewTeamPairAllowsFor(ctx, project, person, record.ConversationKey, caller) {
					continue
				}
			}
			claimed[record.SessionID] = true
			out = append(out, crewOwnerChat{record, identities[record.ConversationKey], person})
		}
	}
	return out, nil
}

func crewTabForKey(ctx context.Context, caller, profile, key, workspace string) (crewOwnerChat, bool, error) {
	project := crewResourceProjectID(key)
	tabs, err := crewOwnerChatRecords(ctx, caller, profile, project, workspace)
	if err != nil {
		return crewOwnerChat{}, false, err
	}
	for _, tab := range tabs {
		if tab.Record.ConversationKey == key {
			return tab, true, nil
		}
	}
	return crewOwnerChat{}, false, nil
}

func crewTabWriteError(ctx context.Context, caller, profile, key, workspace string) error {
	tab, found, err := crewTabForKey(ctx, caller, profile, key, workspace)
	if err != nil {
		return err
	}
	if found && tab.OwnerID != caller {
		return fmt.Errorf("%s controls this tab. You can view it, use your own tab, or send its agent a message.", crewOwnerDisplayName(tab.OwnerID))
	}
	return nil
}

func crewConversationTabAccess(ctx context.Context, caller string, profile agentprofiles.Profile, conversation ProductConversationRecord) (string, string, bool) {
	people := crewOwnerTabPeople(caller, conversation.WorkspacePath)
	if len(people) == 0 {
		return "", "", true
	}
	tab, found, err := crewTabForKey(ctx, caller, profile.ID, conversation.ConversationKey, conversation.WorkspacePath)
	if err != nil || !found {
		return caller, crewOwnerDisplayName(caller), true
	}
	return tab.OwnerID, crewOwnerDisplayName(tab.OwnerID), tab.OwnerID == caller
}

// crewSessionTabView: the caller may read this chat as another person's tab; a chat its person keeps private
// (crew_team_chat_private.go) is listed but not read.
func (api *StreamingAPI) crewSessionTabView(r *http.Request, session string) bool {
	return api.crewSessionTabPeer(r, session) && api.crewSessionChatPrivate(r, session) == nil
}

// crewSessionRecordedOwner is who the running or saved session records as its owner.
func (api *StreamingAPI) crewSessionRecordedOwner(session string) string {
	owner := ""
	if active, ok := api.getActiveSession(session); ok {
		owner = active.UserID
	}
	if owner == "" && api.eventStore != nil {
		owner = api.eventStore.GetSessionOwner(session)
	}
	if owner == "" && api.eventStore != nil {
		owner, _ = api.eventStore.DurableChatOwner(session)
	}
	return owner
}

// Session views use the same owner roster as the tab list, including after a
// restart. Only actual Builder tabs qualify; unrelated private chats stay out.
// Control asks this one: a private chat is still another person's tab, never the caller's to control.
func (api *StreamingAPI) crewSessionTabPeer(r *http.Request, session string) bool {
	if tab, _, ok := api.goalTabForSession(r.Context(), session); ok {
		return !tab.CanWrite
	}
	caller := GetUserIDFromContext(r.Context())
	if tabOwner, found := crewTabOwnerForSession(r.Context(), caller, session); found {
		return tabOwner != caller
	}
	owner := api.crewSessionRecordedOwner(session)
	if caller == "" || owner == "" || owner == caller {
		return false
	}
	path := productConversationRegistryPath(owner)
	mu := productConversationRegistryMutex(path)
	mu.RLock()
	doc, err := defaultProductConversationRegistryStore().directoryReadDocument(r.Context(), path)
	mu.RUnlock()
	if err != nil {
		return false
	}
	if crewTeamWatchesSession(r, doc, caller, session) {
		return true
	}
	for _, record := range doc.Entries {
		// Side tabs of a Crew's builders; on a Crew on the server every chat, Main included (owner, 21 Nov: co-owners
		// see all chats in the Crew).
		if record.SessionID != session || (!isSideChatConversationKey(record.ConversationKey) && !(record.ProfileID == crewProfileID && crewLivesOnServer(crewResourceProjectID(record.ConversationKey)))) {
			continue
		}
		workspace := record.WorkspacePath
		if !crewProjectOwnedByCaller(caller, workspace) || !crewProjectOwnedByCaller(owner, workspace) {
			return false
		}
		if !crewAgentInTeam(crewResourceProjectID(record.ConversationKey), owner, record.ConversationKey) {
			return false
		}
		if token := GetUserFromContext(r.Context()).AccessToken; token != nil && (!token.AllowsCrew(record.ResourceID) || !token.Allows("crews:read")) {
			return false
		}
		return true
	}
	return false
}

// crewTeamWatchesSession: a Team is a shared room (owner, 5 Nov): the Crew's owner and every joined member watch a
// joined member's own agent (their Main and side tabs, not Only me), read only, from the website and from the owner's
// Mac app through its saved sign-in. Without this the owner's Mac read a member's chat as 404: an empty chat stuck on
// "Reconnecting…". The listed tabs (crewTeamMacMemberTabs) decide, the same rule as their tab lists and notifications.
func crewTeamWatchesSession(r *http.Request, doc productConversationRegistryDocument, viewer, session string) bool {
	for _, record := range doc.Entries {
		if record.SessionID != session || record.ProfileID != crewProfileID {
			continue
		}
		project := crewResourceProjectID(record.ConversationKey)
		t, err := readCrewTeam(project)
		if err != nil || !t.On || !t.member(viewer) || !crewTeamAccountActive(viewer) || ownerOfCrewProjectID(project) != t.OwnerID {
			return false
		}
		if token := GetUserFromContext(r.Context()).AccessToken; token != nil && (!token.AllowsCrew(project) || !token.Allows("crews:read")) {
			return false
		}
		return slices.ContainsFunc(crewTeamMacMemberTabs(r.Context(), project, viewer), func(tab AgentProfileSideChat) bool { return tab.SessionID == session })
	}
	return false
}

func (api *StreamingAPI) crewSessionCanControl(r *http.Request, session string) bool {
	if tab, _, allowed := api.goalTabForSession(r.Context(), session); allowed {
		return tab.CanWrite
	}
	if _, _, registered := api.goalSessionRecord(r.Context(), session); registered {
		return false
	}
	if owner, found := crewTabOwnerForSession(r.Context(), GetUserIDFromContext(r.Context()), session); found {
		return owner == GetUserIDFromContext(r.Context())
	}
	if active, ok := api.getActiveSession(session); ok && isCrewProjectPath(active.WorkspacePath) {
		return active.UserID == GetUserIDFromContext(r.Context())
	}
	if api.eventStore != nil {
		owner := api.eventStore.GetSessionOwner(session)
		if owner == "" {
			owner, _ = api.eventStore.DurableChatOwner(session)
		}
		if owner != "" && owner != GetUserIDFromContext(r.Context()) {
			return !api.crewSessionTabPeer(r, session)
		}
	}
	return true
}

func crewQueryTabWriteError(ctx context.Context, caller, profile, workspace, session string) error {
	if len(crewOwnerTabPeople(caller, workspace)) == 0 {
		return nil
	}
	product, _, ok := projectProductForPath(workspace)
	if !ok || product.ProfileID != profile {
		return nil
	}
	raw, found, err := readFileFromWorkspace(ctx, strings.TrimSuffix(workspace, "/")+"/product.json")
	if err != nil || !found {
		return err
	}
	var manifest productProjectManifest
	if err = json.Unmarshal([]byte(raw), &manifest); err != nil {
		return err
	}
	tabs, err := crewOwnerChatRecords(ctx, caller, profile, manifest.ID, workspace)
	if err != nil {
		return err
	}
	for _, tab := range tabs {
		if tab.Record.SessionID == session && tab.OwnerID != caller {
			return fmt.Errorf("%s controls this tab. Use your own tab or send its agent a message.", crewOwnerDisplayName(tab.OwnerID))
		}
	}
	return nil
}

// crewTabOwnerForSession answers from the caller's own tab list: when one of the caller's Crew tabs
// holds this session, that tab's owner controls it. The first writer recorded for a shared
// project-wide session ID is not the tab owner (PLAT-856).
func crewTabOwnerForSession(ctx context.Context, caller, session string) (string, bool) {
	if caller == "" || strings.TrimSpace(session) == "" {
		return "", false
	}
	path := productConversationRegistryPath(caller)
	mu := productConversationRegistryMutex(path)
	mu.RLock()
	doc, err := defaultProductConversationRegistryStore().directoryReadDocument(ctx, path)
	mu.RUnlock()
	if err != nil {
		return "", false
	}
	for _, record := range doc.Entries {
		if record.SessionID != session || !isSideChatConversationKey(record.ConversationKey) || !isCrewProjectPath(record.WorkspacePath) {
			continue
		}
		tabs, err := crewOwnerChatRecords(ctx, caller, record.ProfileID, crewResourceProjectID(record.ConversationKey), record.WorkspacePath)
		if err != nil {
			return "", false
		}
		for _, tab := range tabs {
			if tab.Record.SessionID == session {
				return tab.OwnerID, true
			}
		}
	}
	return "", false
}

// claimCrewMainSession keeps a Crew's own main session ("<profile>:project:<crew id>", made at creation for its main
// owner) recorded under that main owner. The ID is the same for everyone, so a person who used the Crew before its owner
// could otherwise be recorded as its owner, and the main owner's turns would be saved and authorized under the wrong
// person (PLAT-856). Only the main owner's own turn moves the record; nobody else can take it.
func (api *StreamingAPI) claimCrewMainSession(sessionID, userID string) {
	_, crewID, ok := strings.Cut(strings.TrimSpace(sessionID), ":project:")
	if !ok || crewID == "" || strings.Contains(crewID, ":") || strings.TrimSpace(userID) == "" {
		return
	}
	records, err := defaultProjectOwners().All()
	if err != nil {
		return
	}
	for _, record := range records {
		if record.ProjectID != crewID || sanitizeUserIDForPath(record.OwnerID) != sanitizeUserIDForPath(userID) {
			continue
		}
		owner, err := api.eventStore.DurableChatOwner(sessionID)
		if err != nil || owner == "" || owner == userID {
			return
		}
		if err := api.eventStore.ReassignDurableChatOwner(sessionID, userID); err != nil {
			log.Printf("[CREW_MAIN_SESSION] could not record main owner for %s: %v", sessionID, err)
			return
		}
		log.Printf("[CREW_MAIN_SESSION] %s recorded under its main owner %s (was %s)", sessionID, userID, owner)
		return
	}
}
