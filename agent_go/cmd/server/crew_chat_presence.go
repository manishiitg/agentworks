package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Live presence ("Here now") for shared Crew chats (#4863). Kept purely in memory on the server and driven by active
// SSE subscribers (events/stream) on both Mac relay streams and server chat streams; a short leave grace prevents
// flicker on quick reconnects.

type crewChatPresencePerson = apicontract.ChatPresencePerson
type crewChatPresencePayload = apicontract.ChatPresencePayload

type crewChatPresenceEntry struct {
	person crewChatPresencePerson
	count  int
	timer  *time.Timer
}

type crewChatPresenceSub struct {
	userID string
	ch     chan []crewChatPresencePerson
}

type crewChatPresenceRoom struct {
	entries map[string]*crewChatPresenceEntry
	subs    map[*crewChatPresenceSub]struct{}
}

type crewChatPresenceHub struct {
	mu         sync.Mutex
	rooms      map[string]*crewChatPresenceRoom
	leaveGrace time.Duration
}

var crewChatPresence = &crewChatPresenceHub{
	rooms:      map[string]*crewChatPresenceRoom{},
	leaveGrace: 2 * time.Second,
}

func crewChatPresenceKey(project, agentID string) string {
	project, agentID = crewChatPresenceRoomFor(strings.TrimSpace(project), strings.TrimSpace(agentID))
	return project + "\x00" + agentID
}

// crewChatPresenceRoomFor is the one room for a chat (#6102). An online project's chat seen through a Team that includes
// the project is the project's own room: its row on the project's record, or its chat key when the record has none
// (crewServerPairAgent names such a chat by its key too). The project's builders and the Team's members then see each
// other in the same "here" list.
func crewChatPresenceRoomFor(project, agentID string) (string, string) {
	if IsLocalMode() || project == "" || agentID == "" {
		return project, agentID
	}
	t, ok := crewTeamProjectRecordRaw(project)
	if !ok {
		return project, agentID
	}
	a, ok := t.Agents[agentID]
	online, isProject := crewTeamMemberProjectID(a.OwnerID)
	maker := crewTeamProjectMaker(a.OwnerID)
	if !ok || !isProject || maker == "" || online == project || a.ChatKey == "" || !t.hasProject(online) {
		return project, agentID
	}
	room := a.ChatKey
	if canon, saved := crewTeamProjectRecordAgent(online, maker, a.ChatKey); saved && canon.ID != "" {
		room = canon.ID
	}
	logOnChange("chat_presence_room|"+project+"|"+agentID, "[CREW_TEAM] project=%s event=presence_room agent=%s room_project=%s room=%s reason=%q", project, agentID, online, room, "online project chat uses the project's room")
	return online, room
}

func (h *crewChatPresenceHub) join(project, agentID string, person crewChatPresencePerson) (<-chan []crewChatPresencePerson, func()) {
	roomProject, roomAgent := crewChatPresenceRoomFor(strings.TrimSpace(project), strings.TrimSpace(agentID))
	key := roomProject + "\x00" + roomAgent
	if strings.TrimSpace(project) == "" || strings.TrimSpace(agentID) == "" || strings.TrimSpace(person.UserID) == "" {
		return nil, func() {}
	}
	sub := &crewChatPresenceSub{userID: person.UserID, ch: make(chan []crewChatPresencePerson, 4)}
	h.mu.Lock()
	room := h.rooms[key]
	if room == nil {
		room = &crewChatPresenceRoom{entries: map[string]*crewChatPresenceEntry{}, subs: map[*crewChatPresenceSub]struct{}{}}
		h.rooms[key] = room
	}
	entry := room.entries[person.UserID]
	changed := false
	entered := false
	if entry == nil {
		entry = &crewChatPresenceEntry{person: person, count: 1}
		room.entries[person.UserID] = entry
		changed = true
		entered = true
	} else {
		if entry.timer != nil {
			entry.timer.Stop()
			entry.timer = nil
		}
		entry.count++
		if entry.person != person {
			entry.person = person
			changed = true
		}
	}
	room.subs[sub] = struct{}{}
	// Always send the initial snapshot to the joining subscriber, and broadcast if the room changed.
	if changed {
		h.broadcastLocked(room)
	} else {
		h.pushSubLocked(room, sub)
	}
	h.mu.Unlock()
	if entered {
		publishCrewPanelChanged(roomProject)
	}

	var once sync.Once
	leave := func() {
		once.Do(func() {
			exited := false
			h.mu.Lock()
			room := h.rooms[key]
			if room == nil {
				h.mu.Unlock()
				return
			}
			delete(room.subs, sub)
			entry := room.entries[person.UserID]
			if entry == nil {
				if len(room.entries) == 0 && len(room.subs) == 0 {
					delete(h.rooms, key)
				}
				h.mu.Unlock()
				return
			}
			entry.count--
			if entry.count > 0 {
				h.mu.Unlock()
				return
			}
			grace := h.leaveGrace
			if grace <= 0 {
				delete(room.entries, person.UserID)
				exited = true
				if len(room.entries) == 0 && len(room.subs) == 0 {
					delete(h.rooms, key)
				} else {
					h.broadcastLocked(room)
				}
				h.mu.Unlock()
				if exited {
					publishCrewPanelChanged(roomProject)
				}
				return
			}
			userID := person.UserID
			entry.timer = time.AfterFunc(grace, func() {
				removed := false
				h.mu.Lock()
				r := h.rooms[key]
				if r != nil {
					if e := r.entries[userID]; e != nil && e.count == 0 {
						delete(r.entries, userID)
						removed = true
						if len(r.entries) == 0 && len(r.subs) == 0 {
							delete(h.rooms, key)
						} else {
							h.broadcastLocked(r)
						}
					}
				}
				h.mu.Unlock()
				if removed {
					publishCrewPanelChanged(roomProject)
				}
			})
			h.mu.Unlock()
		})
	}
	return sub.ch, leave
}

func (h *crewChatPresenceHub) userPresentInProject(project, userID string) bool {
	project = strings.TrimSpace(project)
	userID = strings.TrimSpace(userID)
	if project == "" || userID == "" {
		return false
	}
	prefix := project + "\x00"
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, room := range h.rooms {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if room.entries[userID] != nil {
			return true
		}
	}
	return false
}

func (h *crewChatPresenceHub) snapshotFor(project, agentID, excludeUserID string) []crewChatPresencePerson {
	key := crewChatPresenceKey(project, agentID)
	h.mu.Lock()
	defer h.mu.Unlock()
	room := h.rooms[key]
	if room == nil {
		return []crewChatPresencePerson{}
	}
	return roomSnapshot(room, excludeUserID)
}

func roomSnapshot(room *crewChatPresenceRoom, excludeUserID string) []crewChatPresencePerson {
	out := make([]crewChatPresencePerson, 0, len(room.entries))
	for uid, e := range room.entries {
		if uid == excludeUserID {
			continue
		}
		out = append(out, e.person)
	}
	slices.SortFunc(out, func(a, b crewChatPresencePerson) int {
		if (a.Role == "owner") != (b.Role == "owner") {
			if a.Role == "owner" {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.UserID, b.UserID)
	})
	return out
}

func (h *crewChatPresenceHub) pushSubLocked(room *crewChatPresenceRoom, sub *crewChatPresenceSub) {
	snap := roomSnapshot(room, sub.userID)
	select {
	case sub.ch <- snap:
	default:
		select {
		case <-sub.ch:
		default:
		}
		select {
		case sub.ch <- snap:
		default:
		}
	}
}

func (h *crewChatPresenceHub) broadcastLocked(room *crewChatPresenceRoom) {
	for sub := range room.subs {
		h.pushSubLocked(room, sub)
	}
}

func crewPresencePersonFor(t crewTeam, a crewTeamRegisteredAgent, viewer string) crewChatPresencePerson {
	owner := a.OwnerID
	if maker := crewTeamProjectMaker(owner); maker != "" {
		owner = maker
	}
	role := "watching"
	switch {
	case viewer == owner:
		role = "owner"
	case a.Kind != "terminal" && t.pairAllows(a.ID, viewer, crewPairNow()):
		role = "can_message"
	}
	av := avatarFieldsFor(viewer, t.ProjectID)
	return crewChatPresencePerson{
		UserID:      viewer,
		Name:        firstNonEmptyTrimmed(crewPersonShortName(viewer), viewer),
		AvatarURL:   av.AvatarURL,
		AvatarIcon:  av.AvatarIcon,
		AvatarColor: av.AvatarColor,
		Role:        role,
	}
}

// crewMacStreamPresence resolves (project, agentID, person) for a Mac relay SSE subscriber.
func crewMacStreamPresence(r *http.Request, project, generation string) (string, crewChatPresencePerson, bool) {
	if IsLocalMode() || strings.TrimSpace(project) == "" || strings.TrimSpace(generation) == "" {
		return "", crewChatPresencePerson{}, false
	}
	viewer := GetUserIDFromContext(r.Context())
	if watch, ok := r.Context().Value(crewMacTeamWatchKey{}).(crewMacTeamWatch); ok && watch.viewer != nil {
		viewer = watch.viewer.UserID
	}
	if viewer == "" {
		return "", crewChatPresencePerson{}, false
	}
	t, err := readCrewTeam(project)
	if err != nil || !t.On {
		return "", crewChatPresencePerson{}, false
	}
	person, tab := crewMacTeamConversation(r.Context(), project, generation)
	if person == "" {
		return "", crewChatPresencePerson{}, false
	}
	a, ok := t.registeredAgent(person, tab)
	if !ok || a.ID == "" {
		return "", crewChatPresencePerson{}, false
	}
	return a.ID, crewPresencePersonFor(t, a, viewer), true
}

// crewServerStreamPresence resolves (project, agentID, person) for a server-side Crew SSE subscriber.
func (api *StreamingAPI) crewServerStreamPresence(r *http.Request, sessionID string) (string, string, crewChatPresencePerson, bool) {
	if IsLocalMode() || strings.TrimSpace(sessionID) == "" {
		return "", "", crewChatPresencePerson{}, false
	}
	viewer := GetUserIDFromContext(r.Context())
	if viewer == "" {
		return "", "", crewChatPresencePerson{}, false
	}
	owner := api.crewSessionRecordedOwner(sessionID)
	if owner == "" {
		return "", "", crewChatPresencePerson{}, false
	}
	registryPath := productConversationRegistryPath(owner)
	registryMu := productConversationRegistryMutex(registryPath)
	registryMu.RLock()
	doc, err := defaultProductConversationRegistryStore().directoryReadDocument(r.Context(), registryPath)
	registryMu.RUnlock()
	if err != nil {
		return "", "", crewChatPresencePerson{}, false
	}
	for _, record := range doc.Entries {
		if record.SessionID != sessionID || record.ProfileID != crewProfileID {
			continue
		}
		project := crewResourceProjectID(record.ConversationKey)
		if project == "" {
			continue
		}
		t, err := readCrewTeam(project)
		if err == nil && t.On {
			if a, ok := t.registeredAgent(owner, record.ConversationKey); ok && a.ID != "" {
				return project, a.ID, crewPresencePersonFor(t, a, viewer), true
			}
		} else if !IsLocalMode() && crewLivesOnServer(project) {
			// On an online project with Team off, any paired participant (including a non-builder
			// Team member or User without own chats) still joins the registered chat's presence room (#8602).
			if err == nil {
				if a, ok := t.registeredAgent(owner, record.ConversationKey); ok && a.ID != "" &&
					(viewer == owner || (crewProjectPeopleHas(project, viewer) && (a.pairedWithWholeTeam() || t.chatInvite(a.ID, viewer, crewPairNow())))) {
					return project, a.ID, crewPresencePersonFor(t, a, viewer), true
				}
			}
			if crewServerProjectBuilder(project, viewer) {
				if st, sa, _, found := crewServerPairAgent(r.Context(), project, viewer, record.ConversationKey); found {
					return project, sa.ID, crewPresencePersonFor(st, sa, viewer), true
				}
			}
		}
		if err != nil || !t.On {
			// Online project joined to another Team: check joining Teams too.
			for _, jt := range crewTeamsJoinedBy(project) {
				makerID := crewTeamProjectMakerID(project, owner)
				if a, ok := jt.registeredAgent(makerID, record.ConversationKey); ok && a.ID != "" {
					return jt.ProjectID, a.ID, crewPresencePersonFor(jt, a, viewer), true
				}
			}
			continue
		}
		// Online project joined to another Team: check joining Teams too.
		for _, jt := range crewTeamsJoinedBy(project) {
			makerID := crewTeamProjectMakerID(project, owner)
			if a, ok := jt.registeredAgent(makerID, record.ConversationKey); ok && a.ID != "" {
				return jt.ProjectID, a.ID, crewPresencePersonFor(jt, a, viewer), true
			}
		}
	}
	return "", "", crewChatPresencePerson{}, false
}

// handleCrewTeamChatPresence is GET /api/crew-teams/{project}/chat-presence?agent_id=<id>.
// Returns the teammates currently watching this chat (excluding the caller), so both the Mac app's own header and the
// website header stay in sync.
func (api *StreamingAPI) handleCrewTeamChatPresence(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := strings.TrimSpace(mux.Vars(r)["project"])
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	caller := ""
	if claims != nil {
		caller = claims.UserID
	}
	refuse := func(code, message string) {
		logOnChangeEvery(
			"chat_presence_refused:"+project+"\x00"+agentID+"\x00"+caller,
			logOnChangeSteady,
			"[CHAT_PRESENCE] event=refused project=%s agent=%s caller=%s reason=%s",
			project, agentID, caller, code,
		)
		externalErrorWithReason(w, http.StatusForbidden, code, code, message)
	}
	if !crewChatWebsiteClaims(claims) {
		refuse("chat_signin_required", "Sign in to see who is in this chat.")
		return
	}
	if project == "" || agentID == "" {
		externalError(w, http.StatusBadRequest, "invalid_agent", "Choose an agent first.")
		return
	}
	t, err := readCrewTeam(project)
	var a crewTeamRegisteredAgent
	var ok bool
	if err == nil && t.On && t.member(claims.UserID) {
		a, ok = t.Agents[agentID]
		if !ok {
			// Also accept a tab/chat key or name for the caller's own agent.
			if stored := crewTeamAgentKey(r.Context(), t, claims.UserID, agentID); stored != "" {
				a, ok = t.Agents[stored]
			}
		}
	} else if st, sa, _, found := crewServerPairAgent(r.Context(), project, claims.UserID, agentID); found {
		t, a, ok = st, sa, true
	} else if err == nil {
		if ca, found := resolveCollaboratorAgent(t, agentID); found && crewPairChosenOutsider(t, ca, claims.UserID) {
			a, ok = ca, true
		} else {
			refuse("team_forbidden", "This Team is not available to you.")
			return
		}
	} else {
		refuse("team_forbidden", "This Team is not available to you.")
		return
	}
	if !ok {
		externalJSON(w, crewChatPresencePayload{People: []crewChatPresencePerson{}})
		return
	}
	owner := a.OwnerID
	if maker := crewTeamProjectMaker(owner); maker != "" {
		owner = maker
	}
	if claims.UserID != owner {
		paired := t.chatInvite(a.ID, claims.UserID, crewPairNow())
		if !paired && !a.pairedWithWholeTeam() {
			refuse("chat_private", crewChatPrivateLine(owner))
			return
		}
	}
	people := crewChatPresence.snapshotFor(project, a.ID, claims.UserID)
	externalJSON(w, crewChatPresencePayload{People: people})
}

func marshalCrewPresenceJSON(people []crewChatPresencePerson) []byte {
	if people == nil {
		people = []crewChatPresencePerson{}
	}
	data, _ := json.Marshal(crewChatPresencePayload{People: people})
	return data
}
