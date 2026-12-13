package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// A Mac project's chats on linked SSH machines (owner, 9 Dec, #6758): the Mac already holds each machine's connection,
// so it lists those chats with its own for the phone, the website and the Team, and passes what they ask of one on to
// its machine. They work while this Mac is on and the machine is reachable.

// crewMachineTabPattern is a machine chat's tab id on this Mac's project: "ssh-", eight characters naming the machine
// project, and the tab's id there. A new tab of this Mac's own never starts like that.
var crewMachineTabPattern = regexp.MustCompile(`^ssh-[0-9a-f]{8}-`)

func crewMachineTab(tab string) bool { return crewMachineTabPattern.MatchString(tab) }

func crewMachineTabPrefix(connection, project string) string {
	sum := sha256.Sum256([]byte(connection + "/" + project))
	return "ssh-" + hex.EncodeToString(sum[:])[:8] + "-"
}

// crewMachineProject is one machine project linked to a Mac project, with its chats as the machine last listed them.
type crewMachineProject struct {
	ConnectionID string            `json:"connection_id"`
	ProjectID    string            `json:"project_id"`
	MachineName  string            `json:"machine_name"`
	Chats        []crewMachineChat `json:"chats"`
}

type crewMachineChat struct {
	Tab            string `json:"tab"` // its id on the machine
	ConversationID string `json:"conversation_id"`
	SessionID      string `json:"session_id,omitempty"`
	Name           string `json:"name"`
	Purpose        string `json:"purpose,omitempty"`
	ForkedFrom     string `json:"forked_from,omitempty"` // the parent's tab id on the machine
	Worker         bool   `json:"worker,omitempty"`
	Pinned         bool   `json:"pinned"`
	Position       int    `json:"position,omitempty"`
	LastMessageAt  string `json:"last_message_at,omitempty"`
}

func (m crewMachineProject) prefix() string { return crewMachineTabPrefix(m.ConnectionID, m.ProjectID) }

// rows are the machine's chats as tabs of this Mac's project.
func (m crewMachineProject) rows(project string) []AgentProfileSideChat {
	base := project + codeChatSideMarker + m.prefix()
	out := make([]AgentProfileSideChat, 0, len(m.Chats))
	for _, chat := range m.Chats {
		row := AgentProfileSideChat{ConversationKey: base + chat.Tab, ConversationID: chat.ConversationID, Name: firstNonEmptyTrimmed(chat.Name, "Agent"), Purpose: chat.Purpose,
			Pinned: chat.Pinned, Position: chat.Position, CanWrite: true, MachineName: m.MachineName}
		if chat.ForkedFrom != "" {
			row.ForkedFrom, row.Worker = base+chat.ForkedFrom, chat.Worker
		}
		row.LastMessageAt = chat.LastMessageAt
		out = append(out, row)
	}
	return out
}

const crewMachineChatsFresh = 10 * time.Second

type crewMachineChatsState struct {
	mu               sync.Mutex
	loaded           bool
	reading          bool
	refreshAfterRead bool
	readAt           time.Time
	projects         []crewMachineProject
}

var crewMachineChatsStates sync.Map // Mac project -> *crewMachineChatsState

// The last list is kept on disk: a machine that is unreachable after an app restart still has its chats, and the Team
// doesn't drop their sharing as if they were deleted.
func crewMachineChatsPath(project string) (string, error) {
	shared, err := macSharedAgentsPath(project)
	return strings.TrimSuffix(shared, "-agents.json") + "-machine-chats.json", err
}

// crewMachineProjects are this Mac project's linked machine projects with their chats, from the last read; an old one
// is read again in the background. The first ever waits briefly.
func (api *StreamingAPI) crewMachineProjects(ctx context.Context, owner, project string) []crewMachineProject {
	if !IsLocalMode() || project == "" {
		return nil
	}
	v, _ := crewMachineChatsStates.LoadOrStore(project, &crewMachineChatsState{})
	state := v.(*crewMachineChatsState)
	state.mu.Lock()
	if !state.loaded {
		state.loaded = true
		if path, err := crewMachineChatsPath(project); err == nil {
			if raw, err := os.ReadFile(path); err == nil {
				_ = json.Unmarshal(raw, &state.projects)
			}
		}
	}
	first := state.readAt.IsZero() && len(state.projects) == 0
	start := !state.reading && time.Since(state.readAt) >= crewMachineChatsFresh
	if start {
		state.reading = true
	}
	current := state.projects
	state.mu.Unlock()
	if !start {
		return current
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		read, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		read = context.WithValue(read, UserContextKey, &UserClaims{UserID: owner, Username: owner})
		next := readCrewMachineProjects(read, owner, project, current)
		state.mu.Lock()
		changed := !reflect.DeepEqual(state.projects, next)
		state.projects, state.reading, state.readAt = next, false, time.Now()
		again := state.refreshAfterRead
		state.refreshAfterRead = false
		state.mu.Unlock()
		if changed {
			if path, err := crewMachineChatsPath(project); err == nil {
				if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
					err = fsutil.WriteJSONAtomic(path, next, 0o600)
				}
				if err != nil {
					log.Printf("[CREW_PLACE] project=%s event=machine_chats_not_saved reason=%q", project, err)
				}
			}
			publishCrewPanelChanged(project)
			// A new, renamed or removed chat there changes the Team's list too, as one of this Mac's own does.
			follow, stop := context.WithTimeout(context.Background(), 30*time.Second)
			defer stop()
			api.refreshMacSharedPurposes(follow, project)
			api.queueCrewOfflineMachineChats(owner, project, current, next)
		}
		if again {
			api.refreshContinuedMachineChats(owner, project)
		}
	}()
	if !first {
		return current
	}
	select {
	case <-done:
	case <-time.After(4 * time.Second):
	case <-ctx.Done():
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.projects
}

// A continuation can only land where this project's sidebar already reads chats.
// Always resolve current links, not cached rows retained during an outage.
type machineChatTarget struct {
	connection desktopConnection
	link       savedLinkedMachineProject
}

func linkedChatDestination(targets []machineChatTarget, connection, project string) bool {
	return slices.ContainsFunc(targets, func(t machineChatTarget) bool { return t.connection.ID == connection && t.link.ProjectID == project })
}

func machineChatTargets(ctx context.Context, owner, project string) ([]machineChatTarget, error) {
	linked, err := readSavedLinkedMachineProjects(ctx, crewProjectRootByID(project))
	if err != nil {
		logOnChange("machine_chats|"+project, "[CREW_PLACE] project=%s event=machine_chats_kept reason=links_unreadable", project)
		return nil, err
	}
	var out []machineChatTarget
	for _, link := range linked {
		var (
			connection desktopConnection
			connErr    error
		)
		switch link.Side {
		case linkedMachineSideSSH:
			connection, connErr = desktopConnectionFor(owner, link.ConnectionID)
		case linkedMachineSideDevice:
			var ok bool
			connection, ok = sshConnectionForDeviceID(owner, link.DeviceID)
			if !ok {
				continue
			}
		default:
			continue
		}
		logKey := "machine_chats|" + project + "|" + link.ProjectID
		if connErr != nil || connection.Kind != desktopConnectionKindSSH {
			logOnChange(logKey, "[CREW_PLACE] project=%s event=machine_chats_left_out target_project=%s connection=%s reason=not_connected", project, link.ProjectID, firstNonEmptyTrimmed(link.ConnectionID, link.DeviceID))
			continue
		}
		out = append(out, machineChatTarget{connection, link})
	}
	return out, nil
}

func (api *StreamingAPI) refreshContinuedMachineChats(owner, project string) {
	v, _ := crewMachineChatsStates.LoadOrStore(project, &crewMachineChatsState{})
	state := v.(*crewMachineChatsState)
	state.mu.Lock()
	state.readAt = time.Time{}
	reading := state.reading
	state.refreshAfterRead = reading
	state.mu.Unlock()
	if !reading {
		api.crewMachineProjects(context.Background(), owner, project)
	}
}

// readCrewMachineProjects lists the linked machine projects' chats now. A machine that doesn't answer keeps its last
// list; one whose link or connection is gone is left out.
func readCrewMachineProjects(ctx context.Context, owner, project string, previous []crewMachineProject) []crewMachineProject {
	targets, err := machineChatTargets(ctx, owner, project)
	if err != nil {
		return previous
	}
	var out []crewMachineProject
	for _, target := range targets {
		connection, link := target.connection, target.link
		logKey := "machine_chats|" + project + "|" + link.ProjectID
		entry := crewMachineProject{ConnectionID: connection.ID, ProjectID: link.ProjectID, MachineName: sshConnectionDisplayName(connection)}
		var listed []AgentProfileSideChat
		err = crewTeamRemoteJSON(ctx, owner, connection, http.MethodGet, "/api/agent-profiles/"+crewProfileID+"/side-chats?project_id="+url.QueryEscape(link.ProjectID), nil, &listed)
		if err != nil {
			if at := slices.IndexFunc(previous, func(p crewMachineProject) bool {
				return p.ConnectionID == connection.ID && p.ProjectID == link.ProjectID
			}); at >= 0 {
				entry.Chats = previous[at].Chats
			}
			logOnChange(logKey, "[CREW_PLACE] project=%s event=machine_chats_kept target_project=%s machine=%q chats=%d reason=%q", project, link.ProjectID, entry.MachineName, len(entry.Chats), err)
			out = append(out, entry)
			continue
		}
		prefix := entry.prefix()
		for _, row := range listed {
			id, ok := strings.CutPrefix(row.ConversationKey, link.ProjectID+codeChatSideMarker)
			if !ok || !row.CanWrite || row.IsDefaultAgent || row.ConversationID == "" || !crewMacTabID(prefix+id) {
				continue
			}
			parent, _ := strings.CutPrefix(row.ForkedFrom, link.ProjectID+codeChatSideMarker)
			if parent == row.ForkedFrom {
				parent = "" // a fork of something that isn't one of this machine's tabs stands on its own
			}
			entry.Chats = append(entry.Chats, crewMachineChat{Tab: id, ConversationID: row.ConversationID, SessionID: row.SessionID, Name: row.Name, Purpose: strings.TrimSpace(row.Purpose),
				ForkedFrom: parent, Worker: row.Worker && parent != "", Pinned: row.Pinned, Position: row.Position, LastMessageAt: row.LastMessageAt})
		}
		logOnChange(logKey, "[CREW_PLACE] project=%s event=machine_chats_listed target_project=%s machine=%q chats=%d", project, link.ProjectID, entry.MachineName, len(entry.Chats))
		out = append(out, entry)
		tellMachineItsTeam(ctx, owner, project, link, connection)
	}
	return out
}

// crewMachineRows are the project's machine chats as tabs of this Mac's project.
func (api *StreamingAPI) crewMachineRows(ctx context.Context, owner, project string) []AgentProfileSideChat {
	var out []AgentProfileSideChat
	for _, machine := range api.crewMachineProjects(ctx, owner, project) {
		out = append(out, machine.rows(project)...)
	}
	return out
}

// crewMachineChatFor is the machine chat a relayed call is about, by its tab or its conversation. missing: the call
// names a machine tab that isn't one of this project's any more, so it must not open a new chat on this Mac instead.
func (api *StreamingAPI) crewMachineChatFor(ctx context.Context, owner, project string, call crewChatCall) (machine crewMachineProject, chat crewMachineChat, found, missing bool) {
	byTab := crewMachineTab(call.Tab)
	if !byTab && (call.Tab != "" || call.ConversationID == "") {
		return
	}
	for _, machine := range api.crewMachineProjects(ctx, owner, project) {
		prefix := machine.prefix()
		for _, chat := range machine.Chats {
			if byTab && call.Tab == prefix+chat.Tab || !byTab && call.ConversationID == chat.ConversationID {
				return machine, chat, true, false
			}
		}
	}
	return machine, chat, false, byTab
}

// crewMachineCall is one relayed call this Mac passes to a machine, for the machine's own project and tab. Shared is
// set when it is another person's message to a chat this Mac shares: this Mac decided that they may.
type crewMachineCall struct {
	Project     string          `json:"project"`
	PeerProject string          `json:"peer_project"`
	Call        crewChatCall    `json:"call"`
	Shared      *macSharedAgent `json:"shared,omitempty"`
}

func (api *StreamingAPI) callCrewMachine(ctx context.Context, owner, project, peer string, machine crewMachineProject, chat crewMachineChat, call crewChatCall) crewChatResult {
	fail := func(status int, message, reason string) crewChatResult {
		log.Printf("[CREW_PLACE] project=%s event=machine_call_failed target_project=%s machine=%q operation=%s tab=%s status=%d reason=%q", project, machine.ProjectID, machine.MachineName, call.Operation, chat.Tab, status, reason)
		body, _ := json.Marshal(map[string]string{"error": message})
		return crewChatResult{ID: call.ID, Status: status, Body: body}
	}
	in := crewMachineCall{Project: machine.ProjectID, PeerProject: peer, Call: call}
	if call.Operation == "agent_ask" || call.Operation == "agent_read" || call.Operation == "agent_answer" {
		agent, ok := sharedChatOfThisMac(project, machine.prefix()+chat.Tab)
		if !ok {
			return fail(http.StatusForbidden, "This agent isn't shared.", "not_shared")
		}
		agent.Tab = chat.Tab
		in.Shared = &agent
	}
	// The tab always goes with it, so the machine never takes a call for another of its chats.
	in.Call.Tab = chat.Tab
	connection, err := desktopConnectionFor(owner, machine.ConnectionID)
	if err != nil {
		return fail(http.StatusServiceUnavailable, machine.MachineName+" is not connected to your Mac.", "not_connected")
	}
	var result crewChatResult
	if err = crewTeamRemoteJSON(context.WithValue(ctx, crewTeamTimeoutKey{}, 55*time.Second), owner, connection, http.MethodPost, "/api/crew-machine-chat", in, &result); err != nil {
		var refused *crewRemoteHTTPError
		if errors.As(err, &refused) {
			if refused.Status == http.StatusNotFound || refused.Status == http.StatusMethodNotAllowed {
				return fail(http.StatusConflict, "Update AgentWorks on "+machine.MachineName+" to use this chat from here.", "machine_needs_update")
			}
			return fail(refused.Status, firstNonEmptyTrimmed(refused.Message, machine.MachineName+" could not do this."), err.Error())
		}
		return fail(http.StatusServiceUnavailable, "Can't reach "+machine.MachineName+" from your Mac. Try again.", err.Error())
	}
	result.ID = call.ID
	if call.Operation == "send" || call.Operation == "resolve" || call.Operation == "pair_send" || call.Operation == "agent_ask" || result.Status >= 400 {
		log.Printf("[CREW_PLACE] project=%s event=machine_call target_project=%s machine=%q operation=%s tab=%s status=%d", project, machine.ProjectID, machine.MachineName, call.Operation, chat.Tab, result.Status)
	}
	return result
}

// handleCrewMachineChat runs on the machine: one call the person's Mac passes on for this machine's own project.
func (api *StreamingAPI) handleCrewMachineChat(w http.ResponseWriter, r *http.Request) {
	// Only the Mac's own SSH connection reaches this machine's private socket.
	if !IsLocalMode() || !isUnixSocketRequest(r) {
		log.Printf("[CREW_PLACE] event=machine_call_refused reason=not_over_ssh")
		externalError(w, http.StatusForbidden, "forbidden", "Open this chat from your own computer.")
		return
	}
	if !desktopConnectionGate(w, r) {
		return
	}
	var in crewMachineCall
	if json.NewDecoder(io.LimitReader(r.Body, crewChatMaxReply)).Decode(&in) != nil || in.Project == "" || !crewMacTabID(in.Call.Tab) {
		externalError(w, http.StatusBadRequest, "invalid_call", "This request is not valid.")
		return
	}
	claims := &UserClaims{UserID: GetDefaultUserID(), Username: GetDefaultUserID()}
	if _, err := api.crewSyncRoots(r.Context(), claims, in.Project); err != nil {
		log.Printf("[CREW_PLACE] project=%s event=machine_call_refused operation=%s reason=%q", in.Project, in.Call.Operation, err)
		externalError(w, http.StatusForbidden, "forbidden", "This project is not available on this machine.")
		return
	}
	if !slices.Contains(crewMachineOperations, in.Call.Operation) {
		log.Printf("[CREW_PLACE] project=%s event=machine_call_refused operation=%s reason=not_for_machine_chats", in.Project, in.Call.Operation)
		externalError(w, http.StatusBadRequest, "invalid_call", "This action is not available for a chat on this machine.")
		return
	}
	ctx := context.WithValue(r.Context(), UserContextKey, claims)
	if in.Call.Operation == crewMachineHistoryOperation {
		externalJSON(w, crewMachineChatHistory(ctx, claims.UserID, in.Project, in.Call))
		return
	}
	if in.Shared != nil {
		ctx = context.WithValue(ctx, crewMachineSharedKey{}, in.Shared)
	}
	result := api.runLocalCrewChat(ctx, claims, in.Project, in.PeerProject, desktopConnection{}, in.Call)
	if len(result.Body) == 0 {
		result.Body = json.RawMessage("{}")
	}
	externalJSON(w, result)
}

// crewMachineOperations are the calls about one chat; the project's lists stay the Mac's own.
var crewMachineOperations = []string{crewMachineHistoryOperation, "resolve", "send", "upload", "skills", "events", "status", "queue", "cancel", "answer", "file", "changes",
	"chat_context_get", "chat_context_set", "agent_ask", "agent_read", "agent_answer",
	"pair_send", "pair_queue", "pair_cancel_queued", "pair_answer", "pair_stop", "pair_skills", "pair_tasks", "pair_stop_task"}

// crewMachineHistoryOperation is the person's Mac reading a whole chat here, for the copy its Team keeps (#6791).
const crewMachineHistoryOperation = "history"

// crewMachineChatHistory is one of this machine's chats as saved: its messages only.
func crewMachineChatHistory(ctx context.Context, user, project string, call crewChatCall) crewChatResult {
	refused := func(status int, reason string) crewChatResult {
		log.Printf("[CREW_PLACE] project=%s event=machine_call_refused operation=%s tab=%s reason=%q", project, call.Operation, call.Tab, reason)
		return crewChatResult{ID: call.ID, Status: status, Body: json.RawMessage(`{"error":"This chat could not be read."}`)}
	}
	record, ok, err := defaultProductConversationRegistryStore().lookupEntry(ctx, user, crewProfileID, project+codeChatSideMarker+call.Tab)
	if err != nil || !ok {
		return refused(http.StatusNotFound, "chat_not_found")
	}
	raw, err := ReadChatHistoryConversation(user, record.SessionID, record.WorkspacePath)
	if err != nil {
		return refused(http.StatusNotFound, "history_unreadable")
	}
	var saved struct {
		Session string            `json:"session_id"`
		History []json.RawMessage `json:"conversation_history"`
	}
	if json.Unmarshal(raw, &saved) != nil || saved.Session != record.SessionID {
		return refused(http.StatusConflict, "history_changed")
	}
	body, err := json.Marshal(saved)
	if err != nil {
		return refused(http.StatusInternalServerError, "history_unreadable")
	}
	return crewChatResult{ID: call.ID, Status: http.StatusOK, Body: body}
}

// crewMachineSharedKey carries the sharing this machine's Mac already checked (a *macSharedAgent).
type crewMachineSharedKey struct{}

// sharedChatOfThisMac is one of this Mac project's chats as its Team may message it.
func sharedChatOfThisMac(project, tab string) (macSharedAgent, bool) {
	for _, shared := range readMacSharedAgents(project) {
		if shared.Tab == tab {
			return shared, true
		}
	}
	// A Team member's working copy (crew_team_where.go): the server decided who may message its agents (Team, not
	// Only me); its own shared list is the owner's concept and stays empty here.
	if readCrewTeamState(project).MemberOf != "" {
		return macSharedAgent{Tab: tab, Audience: "team"}, true
	}
	return macSharedAgent{}, false
}
