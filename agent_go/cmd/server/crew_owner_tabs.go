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
	"sync/atomic"
	"time"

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
	return crewOwnerTabPeopleWithTeamSet(caller, workspace, nil)
}

func crewOwnerTabPeopleWithTeamSet(caller, workspace string, teamSet *crewCallerTeamProjectSet) []string {
	if !isCrewProjectPath(workspace) || !crewProjectOwnedByCallerWithTeamSet(caller, workspace, teamSet) {
		return nil
	}
	owner, ok := crewProjectOwnerID(workspace)
	if !ok {
		return nil
	}
	return append([]string{owner}, crewCoOwnerIDsWithTeamSet(workspace, teamSet)...)
}

var crewOwnerTabBatch = struct {
	fullBuilds     atomic.Int64
	keyDirect      atomic.Int64
	sessionDirect  atomic.Int64
	scheduleReused atomic.Int64
	lastLogNano    atomic.Int64
}{}

const crewOwnerTabLogInterval = 10 * time.Minute

func maybeLogCrewOwnerTabBatch() {
	now := time.Now().UnixNano()
	last := crewOwnerTabBatch.lastLogNano.Load()
	if last != 0 && now-last < int64(crewOwnerTabLogInterval) {
		return
	}
	if !crewOwnerTabBatch.lastLogNano.CompareAndSwap(last, now) {
		return
	}
	if last == 0 {
		return
	}
	fb := crewOwnerTabBatch.fullBuilds.Swap(0)
	kd := crewOwnerTabBatch.keyDirect.Swap(0)
	sd := crewOwnerTabBatch.sessionDirect.Swap(0)
	sr := crewOwnerTabBatch.scheduleReused.Swap(0)
	if fb == 0 && kd == 0 && sd == 0 && sr == 0 {
		return
	}
	log.Printf("[CREW_OWNER_TABS] event=batch full_builds=%d key_direct=%d session_direct=%d schedule_reused=%d", fb, kd, sd, sr)
}

func crewOwnerChatPeopleFor(caller, workspace string) []string {
	return crewOwnerChatPeopleForWithTeamSet(caller, workspace, nil)
}

func crewOwnerChatPeopleForWithTeamSet(caller, workspace string, teamSet *crewCallerTeamProjectSet) []string {
	people := crewOwnerTabPeopleWithTeamSet(caller, workspace, teamSet)
	// A User lists only their own chats (crew_setup_lock.go); the owner's newest chat opened for them and was refused.
	if len(people) == 0 || crewIsProjectUserWithTeamSet(workspace, caller, teamSet) {
		return []string{caller}
	}
	return people
}

// Listing/reading an online project chat is not authority to address its agent.
// Keep action lookups (including AgentBridge, seat grants and automation) on
// their existing Pair checks. Only explicit view paths use the co-owner rule.
type crewTabScope uint8

const (
	crewAgentTabs crewTabScope = iota
	crewViewTabs
)

func crewRecordBuilder(rec projectOwnerRecord, id string) bool {
	return id != "" && (id == rec.OwnerID || (containsID(rec.CoOwners, id) && !containsID(rec.Users, id))) && crewTeamAccountActive(id)
}

// crewCoOwnerReadPeerIDs returns the other active project builders (owner + co-owners)
// whose direct online project chats viewer may read view-only without Pair (#8491).
// Applies regardless of whether team.json has On true or false.
func crewCoOwnerReadPeerIDs(project, viewer string) []string {
	if IsLocalMode() || project == "" || viewer == "" {
		return nil
	}
	rec, ok := crewOwnerRecord(project)
	if !ok || rec.MineFor != "" || rec.Product != crewProfileID || rec.ProjectID != project || !crewRecordLivesOnServer(rec) {
		return nil
	}
	if !crewRecordBuilder(rec, viewer) {
		return nil
	}
	var out []string
	add := func(id string) {
		if id != "" && id != viewer && crewRecordBuilder(rec, id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	add(rec.OwnerID)
	for _, id := range rec.CoOwners {
		add(id)
	}
	return out
}

// #8491: use the current project roles, not a saved Pair or a rewritten
// audience. Both people must build this exact online project. A Member's
// personal thread, a Mac relay and internal scratch tabs do not qualify.
func crewCoOwnerReadsChat(project, owner, viewer string, record ProductConversationRecord) bool {
	key := record.ConversationKey
	if IsLocalMode() || viewer == owner || viewer == "" || owner == "" || record.ProfileID != crewProfileID ||
		(key != project && !ordinaryProjectChatKey(project, key)) || hiddenFromTabStrip(key) || crewOfflineCopyHomeKey(project, key) {
		return false
	}
	rec, ok := crewOwnerRecordAt(record.WorkspacePath)
	if !ok || rec.MineFor != "" || rec.Product != crewProfileID || rec.ProjectID != project || !crewRecordLivesOnServer(rec) {
		return false
	}
	if !crewRecordBuilder(rec, owner) || !crewRecordBuilder(rec, viewer) {
		return false
	}
	logOnChange("co_owner_read|"+project+"|"+key+"|"+viewer, "[CREW_TEAM] event=co_owner_chat_read project=%s tab=%s owner=%s viewer=%s", project, key, owner, viewer)
	return true
}

func crewChatReadAdmitted(ctx context.Context, project, owner, chatKey, viewer string) bool {
	if viewer == "" || owner == "" {
		return false
	}
	if viewer == owner {
		return true
	}
	if !IsLocalMode() && crewLivesOnServer(project) {
		if admitted, _ := crewServerCoOwnerAdmits(project, owner, chatKey, viewer); admitted {
			return true
		}
	}
	return crewTeamPairAllowsFor(ctx, project, owner, chatKey, viewer)
}

func (scope crewTabScope) visible(ctx context.Context, caller, person, project, workspace string, record ProductConversationRecord) bool {
	if strings.TrimSpace(record.SessionID) == "" {
		return false
	}
	if canonicalCrewWorkspaceRoot(record.WorkspacePath) != canonicalCrewWorkspaceRoot(workspace) {
		return false
	}
	// Tabs left by the removed offline copies stay hidden until the one-off cleanup removes them (#3194).
	if crewOfflineCopyHomeKey(project, record.ConversationKey) {
		return false
	}
	return (scope == crewViewTabs && crewCoOwnerReadsChat(project, person, caller, record)) ||
		crewChatReadAdmitted(ctx, project, person, record.ConversationKey, caller)
}

func crewOwnerChatRecords(ctx context.Context, caller, profile, project, workspace string) ([]crewOwnerChat, error) {
	return crewOwnerChatRecordsWithTeamSet(ctx, caller, profile, project, workspace, nil)
}

func crewOwnerChatRecordsWithTeamSet(ctx context.Context, caller, profile, project, workspace string, teamSet *crewCallerTeamProjectSet) ([]crewOwnerChat, error) {
	return crewAgentTabs.records(ctx, caller, profile, project, workspace, teamSet)
}

func (scope crewTabScope) records(ctx context.Context, caller, profile, project, workspace string, teamSet *crewCallerTeamProjectSet) ([]crewOwnerChat, error) {
	crewOwnerTabBatch.fullBuilds.Add(1)
	maybeLogCrewOwnerTabBatch()
	people := crewOwnerChatPeopleForWithTeamSet(caller, workspace, teamSet)
	store := defaultProductConversationRegistryStore()
	out := []crewOwnerChat{}
	// One session is one tab. A project-wide session ID ("code:project:<id>") can sit in two
	// owners' registries (one from use before becoming a co-owner); the main owner, listed first, keeps it.
	claimed := map[string]bool{}
	for _, person := range people {
		entries, err := store.projectChatsAndIdentities(ctx, person, profile, project)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			record := entry.Record
			if !scope.visible(ctx, caller, person, project, workspace, record) {
				continue
			}
			if record.SessionID != "" && claimed[record.SessionID] {
				continue
			}
			claimed[record.SessionID] = true
			out = append(out, crewOwnerChat{record, entry.Identity, person})
		}
	}
	return out, nil
}

func (scope crewTabScope) hasSession(ctx context.Context, caller, person, profile, project, workspace, session string, doc productConversationRegistryDocument) bool {
	for entryKey, record := range doc.Entries {
		if record.SessionID != session || !isProjectChatEntryKey(profile, project, entryKey) {
			continue
		}
		if scope.visible(ctx, caller, person, project, workspace, record) {
			return true
		}
	}
	return false
}

func crewTabForKey(ctx context.Context, caller, profile, key, workspace string) (crewOwnerChat, bool, error) {
	return crewAgentTabs.forKey(ctx, caller, profile, key, workspace)
}

func (scope crewTabScope) forKey(ctx context.Context, caller, profile, key, workspace string) (crewOwnerChat, bool, error) {
	project := strings.TrimSpace(crewResourceProjectID(key))
	if project == "" || strings.Contains(project, ":") {
		return crewOwnerChat{}, false, fmt.Errorf("project id is required")
	}
	entryKey := productConversationRegistryEntryKey(profile, key)
	if !isProjectChatEntryKey(profile, project, entryKey) {
		return crewOwnerChat{}, false, nil
	}
	crewOwnerTabBatch.keyDirect.Add(1)
	maybeLogCrewOwnerTabBatch()
	people := crewOwnerChatPeopleFor(caller, workspace)
	store := defaultProductConversationRegistryStore()
	var priorDocs []productConversationRegistryDocument
	for idx, person := range people {
		path := productConversationRegistryPath(person)
		mu := productConversationRegistryMutex(path)
		mu.RLock()
		doc, err := store.directoryReadDocument(ctx, path)
		mu.RUnlock()
		if err != nil {
			return crewOwnerChat{}, false, err
		}
		if record, exists := doc.Entries[entryKey]; exists && record.ConversationKey == key && scope.visible(ctx, caller, person, project, workspace, record) {
			// Preserve main-owner session precedence when a shared session sits in multiple owners' registries.
			claimedByEarlier := false
			for prevIdx, prevDoc := range priorDocs {
				if scope.hasSession(ctx, caller, people[prevIdx], profile, project, workspace, record.SessionID, prevDoc) {
					claimedByEarlier = true
					break
				}
			}
			if !claimedByEarlier {
				defaultKey, err := store.projectDefaultAgentKey(ctx, record.WorkspacePath)
				if err != nil {
					return crewOwnerChat{}, false, err
				}
				record.IsDefaultAgent = record.ConversationKey == defaultKey
				return crewOwnerChat{
					Record:   copyDirectoryConversation(record),
					Identity: copyDirectoryIdentity(doc.Agents[entryKey]),
					OwnerID:  person,
				}, true, nil
			}
		}
		if idx < len(people)-1 {
			priorDocs = append(priorDocs, doc)
		}
	}
	return crewOwnerChat{}, false, nil
}

func crewTabWriteError(ctx context.Context, caller, profile, key, workspace string) error {
	tab, found, err := crewViewTabs.forKey(ctx, caller, profile, key, workspace)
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
	tab, found, err := crewViewTabs.forKey(ctx, caller, profile.ID, conversation.ConversationKey, conversation.WorkspacePath)
	if err != nil || !found {
		return caller, crewOwnerDisplayName(caller), true
	}
	return tab.OwnerID, crewOwnerDisplayName(tab.OwnerID), tab.OwnerID == caller
}

// crewSessionTabView grants observation, never session control or messaging.
func (api *StreamingAPI) crewSessionTabView(r *http.Request, session string) bool {
	if privateAskSession(session) {
		return false
	}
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
		project := crewResourceProjectID(record.ConversationKey)
		if !crewProjectOwnedByCaller(owner, workspace) {
			return false
		}
		// Allow paired outsiders (online_agents_v1, #9057/#9151) to read ONLY their paired agent's session;
		// crewTeamPairAllowsFor enforces exact per-agent Pairing, active account, flag, and expiry.
		if !crewProjectOwnedByCaller(caller, workspace) {
			if !crewTeamPairAllowsFor(r.Context(), project, owner, record.ConversationKey, caller) {
				return false
			}
		} else if !crewCoOwnerReadsChat(project, owner, caller, record) && !crewChatReadAdmitted(r.Context(), project, owner, record.ConversationKey, caller) {
			return false
		}
		if token := GetUserFromContext(r.Context()).AccessToken; token != nil && (!token.AllowsCrew(firstNonEmptyTrimmed(record.ResourceID, project)) || !token.Allows("crews:read")) {
			return false
		}
		return true
	}
	return false
}

// crewPeerConversationNotStarted reports a server project builder's unstarted chat
// (no durable journal rows yet) that the caller may read view-only as a fellow
// builder (#8491, #8602). Keeping it distinct from a missing/unauthorized session
// lets GET /events and SSE return an empty 200 instead of 404 while preserving
// identical builder-only read boundaries (never Members, non-builders, or private
// non-project chats).
func crewPeerConversationNotStarted(r *http.Request, sessionID, workspacePath string) bool {
	caller := GetUserIDFromContext(r.Context())
	if IsLocalMode() || caller == "" || strings.TrimSpace(sessionID) == "" {
		return false
	}
	token := GetUserFromContext(r.Context()).AccessToken
	if token != nil && !token.Allows("crews:read") {
		return false
	}
	store := defaultProductConversationRegistryStore()
	checkPeer := func(peer string, projects map[string]string) bool {
		path := productConversationRegistryPath(peer)
		mu := productConversationRegistryMutex(path)
		mu.RLock()
		doc, err := store.directoryReadDocument(r.Context(), path)
		mu.RUnlock()
		if err != nil {
			return false
		}
		for _, record := range doc.Entries {
			if record.SessionID != sessionID || record.ProfileID != crewProfileID {
				continue
			}
			project := crewResourceProjectID(record.ConversationKey)
			wantWorkspace, ok := projects[project]
			if !ok {
				continue
			}
			if wantWorkspace != "" && canonicalCrewWorkspaceRoot(record.WorkspacePath) != canonicalCrewWorkspaceRoot(wantWorkspace) {
				continue
			}
			if token != nil && !token.AllowsCrew(firstNonEmptyTrimmed(record.ResourceID, project)) {
				continue
			}
			if !crewCoOwnerReadsChat(project, peer, caller, record) {
				continue
			}
			logOnChange("peer_unstarted_read|"+project+"|"+record.ConversationKey+"|"+caller,
				"[CREW_TEAM] event=peer_unstarted_read project=%s tab=%s owner=%s viewer=%s",
				project, record.ConversationKey, logUsernameForUserID(peer), logUsernameForUserID(caller))
			return true
		}
		return false
	}

	workspacePath = strings.TrimSpace(workspacePath)
	if workspacePath != "" {
		if !isCrewProjectPath(workspacePath) {
			return false
		}
		rec, ok := crewOwnerRecordAt(workspacePath)
		if !ok || rec.MineFor != "" || rec.Product != crewProfileID || rec.ProjectID == "" || !crewRecordLivesOnServer(rec) {
			return false
		}
		if token != nil && !token.AllowsCrew(rec.ProjectID) {
			return false
		}
		peers := crewCoOwnerReadPeerIDs(rec.ProjectID, caller)
		if len(peers) == 0 {
			return false
		}
		projects := map[string]string{rec.ProjectID: workspacePath}
		for _, peer := range peers {
			if checkPeer(peer, projects) {
				return true
			}
		}
		return false
	}

	records, err := defaultProjectOwners().All()
	if err != nil {
		return false
	}
	peerProjects := map[string]map[string]string{}
	for _, rec := range records {
		if rec.MineFor != "" || rec.Product != crewProfileID || rec.ProjectID == "" || !crewRecordLivesOnServer(rec) {
			continue
		}
		if token != nil && !token.AllowsCrew(rec.ProjectID) {
			continue
		}
		if !crewRecordBuilder(rec, caller) {
			continue
		}
		for _, peer := range crewCoOwnerReadPeerIDs(rec.ProjectID, caller) {
			if peerProjects[peer] == nil {
				peerProjects[peer] = map[string]string{}
			}
			peerProjects[peer][rec.ProjectID] = ""
		}
	}
	for peer, projects := range peerProjects {
		if checkPeer(peer, projects) {
			return true
		}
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
	tabs, err := crewViewTabs.records(ctx, caller, profile, manifest.ID, workspace, nil)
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
	store := defaultProductConversationRegistryStore()
	for entryKey, record := range doc.Entries {
		if record.SessionID != session || !isSideChatConversationKey(record.ConversationKey) || !isCrewProjectPath(record.WorkspacePath) {
			continue
		}
		project := strings.TrimSpace(crewResourceProjectID(record.ConversationKey))
		if project == "" || strings.Contains(project, ":") {
			return "", false
		}
		crewOwnerTabBatch.sessionDirect.Add(1)
		maybeLogCrewOwnerTabBatch()
		people := crewOwnerChatPeopleFor(caller, record.WorkspacePath)
		if len(people) == 1 && people[0] == caller {
			if isProjectChatEntryKey(record.ProfileID, project, entryKey) && crewViewTabs.visible(ctx, caller, caller, project, record.WorkspacePath, record) {
				return caller, true
			}
			continue
		}
		for _, person := range people {
			personDoc := doc
			if person != caller {
				pPath := productConversationRegistryPath(person)
				pMu := productConversationRegistryMutex(pPath)
				pMu.RLock()
				var pErr error
				personDoc, pErr = store.directoryReadDocument(ctx, pPath)
				pMu.RUnlock()
				if pErr != nil {
					return "", false
				}
			}
			if crewViewTabs.hasSession(ctx, caller, person, record.ProfileID, project, record.WorkspacePath, session, personDoc) {
				return person, true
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
