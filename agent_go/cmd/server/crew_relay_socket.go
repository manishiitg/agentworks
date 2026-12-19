package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// One connection per Mac carries every Crew it offers to the website: the Mac
// pushes events and Crew state, the server sends commands. Identity is the
// connection's sign-in, never the device ID (PLAT-856-509, contract §2).

type crewRelayCrew struct {
	Project string `json:"project"`
	Pair    string `json:"pair"`
	Title   string `json:"title,omitempty"`
}

type crewRelayMessage struct {
	Type                 string                       `json:"type"`
	DeviceID             string                       `json:"device_id,omitempty"`
	MacName              string                       `json:"mac_name,omitempty"`
	AppVersion           string                       `json:"app_version,omitempty"` // the Mac app's version, in hello
	LastDrop             string                       `json:"last_drop,omitempty"`   // in hello: the error that ended this Mac's previous connection (#6567)
	Platform             string                       `json:"platform,omitempty"`    // the desktop app's OS ("darwin", "windows", "linux"), in hello
	Crews                []crewRelayCrew              `json:"crews,omitempty"`
	Project              string                       `json:"project,omitempty"`
	Conversation         string                       `json:"conversation,omitempty"`
	TabID                string                       `json:"tab_id,omitempty"`
	Seq                  int                          `json:"seq,omitempty"`
	Since                int                          `json:"since,omitempty"`
	Event                json.RawMessage              `json:"event,omitempty"`
	State                string                       `json:"state,omitempty"`
	AgentName            string                       `json:"agent_name,omitempty"`
	Outcome              string                       `json:"outcome,omitempty"`
	TurnCount            int                          `json:"turn_count,omitempty"`
	CostUSD              float64                      `json:"cost_usd,omitempty"`
	LastLine             string                       `json:"last_line,omitempty"`
	Prompt               string                       `json:"prompt,omitempty"`                  // waiting approval/question or ```next card question (#6892)
	MacActive            *bool                        `json:"mac_active,omitempty"`              // true while user is actively using their Mac (#6881)
	HasNextSteps         bool                         `json:"has_next_steps,omitempty"`          // true when a finished reply carries a ```next card (#6881)
	NextCard             *apicontract.RuntimeNextCard `json:"next_card,omitempty"`               // structured ```next card for paired-mac runtime_state (#7443)
	AgentMessageOnlyTurn bool                         `json:"agent_message_only_turn,omitempty"` // true for automated/background turns that shouldn't buzz mobile (#6881)
	At                   string                       `json:"at,omitempty"`
	Call                 *crewChatCall                `json:"call,omitempty"`
	Result               *crewChatResult              `json:"result,omitempty"`
	Logs                 []string                     `json:"logs,omitempty"` // "log": the Mac's decision lines and screen errors (desktop_client_log.go)
	UpdateNudge          bool                         `json:"update_nudge,omitempty"`    // "update.policy": this server nudges Macs to update (#8071)
	MinAppVersion        string                       `json:"min_app_version,omitempty"` // "update.policy": the oldest Mac app this server supports
}

type crewMacSocket struct {
	version             string // the Mac app version it said in hello ("" from older apps)
	app                 string // "Mac app", "Windows app", "Linux app"; "Desktop app" from apps that don't say
	kind                string // normalized machine kind ("mac", "linux", "windows")
	owner, device, name string
	claims              *UserClaims
	send                func(crewRelayMessage) error
	close               func()
	mu                  sync.Mutex
	twins               map[string]string // project -> pair
	pending             map[string]chan crewChatResult
	dispatched          map[string]chan struct{}
	lastSeen            time.Time
	macActive           bool
	macActiveAt         time.Time
	consecutiveTimeouts int
	lastTimeoutAt       time.Time
}

// crewUserActiveOnMac reports whether any live Mac relay socket owned by user recently reported active Mac use (#6881).
func crewUserActiveOnMac(user string) bool {
	if user == "" {
		return false
	}
	now := time.Now()
	crewMacSockets.Lock()
	defer crewMacSockets.Unlock()
	for _, sock := range crewMacSockets.byDevice {
		if sock.owner != user {
			continue
		}
		sock.mu.Lock()
		active := sock.macActive && !sock.macActiveAt.IsZero() && now.Sub(sock.macActiveAt) < crewMacActiveTTL
		sock.mu.Unlock()
		if active {
			return true
		}
	}
	return false
}

var crewRelayDeadSocketTimeoutThreshold = 3

// recordCommandTimeout tracks distinct sequential command timeout waves on a
// relay socket (parallel calls started before the previous timeout share one
// wave so a single busy burst never drops a healthy Mac). Once consecutive
// timeout waves without an intervening ack reach the threshold, the half-open
// socket is unregistered and closed so the Mac reconnects cleanly (#6375).
func (sock *crewMacSocket) recordCommandTimeout(started time.Time) (int, bool) {
	if sock == nil {
		return 0, false
	}
	threshold := crewRelayDeadSocketTimeoutThreshold
	if threshold <= 0 {
		threshold = 3
	}
	sock.mu.Lock()
	if !sock.lastTimeoutAt.IsZero() && started.Before(sock.lastTimeoutAt) {
		count := sock.consecutiveTimeouts
		sock.mu.Unlock()
		return count, false
	}
	sock.consecutiveTimeouts++
	sock.lastTimeoutAt = time.Now()
	count := sock.consecutiveTimeouts
	shouldClose := count >= threshold
	sock.mu.Unlock()
	if shouldClose {
		sock.unregister()
		if sock.close != nil {
			sock.close()
		}
	}
	return count, shouldClose
}

var crewMacSockets = struct {
	sync.Mutex
	byDevice map[string]*crewMacSocket
}{byDevice: map[string]*crewMacSocket{}}

const crewRelayDropAfter = 45 * time.Second

// crewRelayAdmit is the access rule for one Crew a Mac offers: the caller's own
// website sign-in, the actual owner of the twin, and the twin's pair.
func (api *StreamingAPI) crewRelayAdmit(ctx context.Context, claims *UserClaims, crew crewRelayCrew) error {
	if !crewChatWebsiteClaims(claims) {
		return fmt.Errorf("not the owner's website sign-in")
	}
	if crew.Project == "" || crew.Pair == "" {
		return fmt.Errorf("missing project or pair")
	}
	b, err := crewroot.ReadSync(crew.Project)
	// A Team member's Mac offers their working copy with the pair the server recorded for them (crew_team_where.go).
	// On a Crew that lives on the server there is no owner's binding: the member's pair alone admits their Mac.
	if t, e := readCrewTeam(crew.Project); e == nil && err == nil && (b == nil || b.Side == "server") && ownerOfCrewProjectID(crew.Project) == t.OwnerID {
		if pair, ok := t.memberMac(claims.UserID); ok {
			if pair != crew.Pair {
				return fmt.Errorf("not this member's pair")
			}
			return nil
		}
		if t.member(claims.UserID) && claims.UserID != t.OwnerID {
			return fmt.Errorf("member not on their Mac")
		}
	}
	if err := api.crewRelayOwnerGate(ctx, claims, crew.Project); err != nil {
		// Only a confirmed account mismatch may ask the Mac to re-pair.
		// Missing settings or a failed workspace read must not create copies
		// repeatedly under the SAME owner (PLAT-746-972). A lookup that fails
		// or disagrees, as during a deploy's startup, is "unavailable" (#2916).
		if owner, confirmed := crewRelayConfirmedOwner(crew.Project); confirmed && owner != claims.UserID {
			return fmt.Errorf("not the owner")
		}
		return fmt.Errorf("Project unavailable: %w", err)
	}
	if err != nil || b == nil || b.Side != "server" || b.PairID != crew.Pair {
		return fmt.Errorf("not this project's pair")
	}
	return nil
}

// crewRelayConfirmedOwner names a Crew's owner only when the ownership record and the Crew's own folder both read
// and agree. A refusal built on it tells the Mac to start a new online copy, so a half-read state never counts (#2916).
func crewRelayConfirmedOwner(project string) (string, bool) {
	if route, ok := remoteRouteByID(project); ok {
		return route.OwnerID, true
	}
	record := ownerOfCrewProjectID(project)
	roots, found, err := crewStorageRoots(crewProjectRootByID(project))
	confirmed := record != "" && err == nil && found && roots.ID == project && roots.Owner == record
	key := "crew_relay_owner_unconfirmed|" + project
	if !confirmed {
		logOnChange(key, "[CREW_RELAY] project=%s owner_unconfirmed record_owner=%s folder_owner=%s folder_found=%t err=%v", project, record, roots.Owner, found, err)
	} else {
		logOnChangeLast.Delete(key)
	}
	return record, confirmed
}

// crewRelayRegister admits a Mac's connection. A second connection from the same
// person and Mac replaces the first; another account can never displace it.
func (api *StreamingAPI) crewRelayRegister(ctx context.Context, claims *UserClaims, hello crewRelayMessage, send func(crewRelayMessage) error, closeConn func()) (*crewMacSocket, error) {
	if !crewChatWebsiteClaims(claims) {
		return nil, fmt.Errorf("Open AgentWorks on your Mac with your own sign-in.")
	}
	if hello.Type != "hello" || hello.DeviceID == "" || len(hello.DeviceID) > 128 {
		return nil, fmt.Errorf("invalid hello")
	}
	sock := &crewMacSocket{owner: claims.UserID, device: hello.DeviceID, name: hello.MacName, kind: normalizeMachineKind(hello.Platform), version: crewMacAppVersion(hello.AppVersion), app: crewDesktopAppName(hello.Platform), claims: claims, send: send, close: closeConn, twins: map[string]string{}, pending: map[string]chan crewChatResult{}, dispatched: map[string]chan struct{}{}, lastSeen: time.Now()}
	api.crewRelayOffer(ctx, sock, hello.Crews)
	key := claims.UserID + "/" + hello.DeviceID
	crewMacSockets.Lock()
	old := crewMacSockets.byDevice[key]
	crewMacSockets.byDevice[key] = sock
	crewMacSockets.Unlock()
	if old != nil && old.close != nil {
		// Two computers with one saved connection share its device ID and knock each other off; name both.
		log.Printf("[CREW_RELAY] replace owner=%s device=%s old_mac=%q new_mac=%q", sanitizeUserIDForPath(claims.UserID), hello.DeviceID, old.name, sock.name)
		old.mu.Lock()
		for project := range old.twins {
			if crewRelayStreams.clearRunning(old.owner, project) {
				go publishCrewPanelChanged(project)
				go pushCrewTeamBusy(project)
			}
		}
		old.mu.Unlock()
		old.close()
	}
	crewDesktopAppSeen(claims.UserID, sock.app)
	crewLinkRecordMacError(claims.UserID, hello.DeviceID, hello.LastDrop)
	log.Printf("[CREW_RELAY] connect owner=%s device=%s mac=%q machine_kind=%s app_version=%q app=%q crews=%d", sanitizeUserIDForPath(claims.UserID), hello.DeviceID, sock.name, firstNonEmptyTrimmed(sock.kind, "unknown"), sock.version, sock.app, len(sock.twins))
	crewRelayUpdatePolicy(sock)
	sock.mu.Lock()
	clearCrewMacTabsBackoff(sock.owner, "reconnect")
	for project := range sock.twins {
		publishCrewPanelChanged(project)
	}
	sock.mu.Unlock()
	api.deliverCrewMacWaitingAll(sock)
	go noteAskedTeamComments(sock)
	return sock, nil
}

func (api *StreamingAPI) crewRelayOffer(ctx context.Context, sock *crewMacSocket, crews []crewRelayCrew) {
	twins := map[string]string{}
	for _, crew := range crews {
		if err := api.crewRelayAdmit(ctx, sock.claims, crew); err != nil {
			crewRelayRefusedLog(sock, crew.Project, err.Error())
			// The online copy is not this account's (the Mac signed in again as someone else, or it was removed):
			// tell the Mac, which starts a new online copy for this account. The old one is never touched.
			if sock.send != nil {
				// Any other refusal (settings unreadable, member not on their Mac) is told too: the Mac stops
				// treating the Crew as served and offers it again on its next ping, so a repaired Crew is
				// reached without a reconnect.
				state := "unavailable"
				if err.Error() == "not the owner" {
					state = "not_owner"
				}
				_ = sock.send(crewRelayMessage{Type: "refused", Project: crew.Project, State: state})
			}
			continue
		}
		// One Mac serves a Crew: a second computer with a copied setup offers the same pair, and would get its messages.
		if other := crewMacSocketServing(sock, crew.Project, crew.Pair); other != "" {
			log.Printf("[CREW_RELAY] refused owner=%s device=%s mac=%q project=%s reason=%q serving_mac=%q", sock.owner, sock.device, sock.name, crew.Project, "served by another Mac", other)
			if sock.send != nil {
				_ = sock.send(crewRelayMessage{Type: "refused", Project: crew.Project, State: "other_mac"})
			}
			continue
		}
		twins[crew.Project] = crew.Pair
		// A pair made before Macs were named learns its Mac from the Mac that offers it, so lists group it there.
		if b, e := crewroot.ReadSync(crew.Project); e == nil && b != nil && ownerOfCrewProjectID(crew.Project) == sock.owner &&
			((b.MacID == "" && sock.device != "") || (b.MachineKind == "" && sock.kind != "")) {
			if b.MacID == "" && sock.device != "" {
				b.MacID, b.MacName = sock.device, sock.name
			}
			if b.MachineKind == "" && sock.kind != "" {
				b.MachineKind = sock.kind
			}
			if e = crewroot.WriteSync(crew.Project, *b); e == nil {
				log.Printf("[CREW_RELAY] named mac owner=%s device=%s project=%s machine_kind=%s", sock.owner, sock.device, crew.Project, firstNonEmptyTrimmed(b.MachineKind, "unknown"))
			}
		}
	}
	sock.mu.Lock()
	for project := range sock.twins {
		publishCrewPanelChanged(project)
	}
	previous := sock.twins
	sock.twins = twins
	for project := range twins {
		publishCrewPanelChanged(project)
		// A Mac that starts serving a Team's Crew is online for its people, and is told who else is (crew_team_push.go).
		if _, had := previous[project]; !had {
			crewTeamBusySent.Delete(crewTeamBusySentKey(project, sock))
			go pushCrewTeamBusy(project)
		}
	}
	sock.mu.Unlock()
}

func (sock *crewMacSocket) unregister() {
	key := sock.owner + "/" + sock.device
	crewMacSockets.Lock()
	current := crewMacSockets.byDevice[key] == sock
	if current {
		delete(crewMacSockets.byDevice, key)
	}
	crewMacSockets.Unlock()
	sock.mu.Lock()
	for project := range sock.twins {
		crewMacLastHeard.Store(project, sock.lastSeen)
		crewMacPersonLastHeard.Store(sock.owner+"/"+project, sock.lastSeen)
		// A replaced socket's chats were cleared when its replacement arrived, which reports them afresh.
		if current {
			crewRelayStreams.clearRunning(sock.owner, project)
			go pushCrewTeamBusy(project) // this person's Mac is offline for the Team now
		}
		publishCrewPanelChanged(project)
	}
	for id, result := range sock.pending {
		select {
		case result <- crewChatResult{ID: id, Status: 503, Body: json.RawMessage(`{"error":"Your Mac disconnected. Reopen the chat to check whether your message arrived before sending it again."}`)}:
		default:
		}
	}
	sock.mu.Unlock()
}

// crewMacAppVersion keeps a plausible version string only ("1.25.148"), never anything else a Mac might send.
func crewMacAppVersion(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if len(v) == 0 || len(v) > 32 || strings.Trim(v, "0123456789.") != "" {
		return ""
	}
	return v
}

// crewMacSocketServing is the name of another live connection of this Mac's owner, from a different computer, that
// already serves this Crew pair ("" when none).
func crewMacSocketServing(sock *crewMacSocket, project, pair string) string {
	if pair == "" {
		return ""
	}
	crewMacSockets.Lock()
	defer crewMacSockets.Unlock()
	for _, other := range crewMacSockets.byDevice {
		if other == sock || other.owner != sock.owner || other.device == sock.device {
			continue
		}
		other.mu.Lock()
		offered, seen := other.twins[project], other.lastSeen
		other.mu.Unlock()
		if offered == pair && time.Since(seen) <= crewRelayDropAfter {
			return firstNonEmptyTrimmed(other.name, other.device)
		}
	}
	return ""
}

// crewMacSocketFor routes a twin's commands only to a connection of its owner
// that offered this pair. An old link without a pair is never live: without
// this, an unoffered project ("") matches any live socket of the owner and a
// leftover copy looks on (owner, 12 Nov).
func crewMacSocketFor(owner, project, pair string) *crewMacSocket {
	if pair == "" {
		return nil
	}
	crewMacSockets.Lock()
	defer crewMacSockets.Unlock()
	var best *crewMacSocket
	var bestSeen time.Time
	for _, sock := range crewMacSockets.byDevice {
		if sock.owner != owner {
			continue
		}
		sock.mu.Lock()
		offered, seen := sock.twins[project], sock.lastSeen
		sock.mu.Unlock()
		if offered == pair && time.Since(seen) <= crewRelayDropAfter && seen.After(bestSeen) {
			best, bestSeen = sock, seen
		}
	}
	return best
}

// crewMacDisplayIdentity follows the currently admitted physical connection,
// not a device ID saved before the desktop added its machine identity. This is
// display metadata only; exact owner/project/pair admission remains unchanged.
func crewMacDisplayIdentity(owner, project, pair, savedDevice, savedName string) (string, string) {
	if sock := crewMacSocketFor(owner, project, pair); sock != nil {
		return sock.device, firstNonEmptyTrimmed(sock.name, savedName)
	}
	return savedDevice, savedName
}

// crewMacLastHeard is when a Crew's Mac was last heard from before its connection closed (the Mac online card's
// "Last seen"), kept only while this server runs.
var crewMacLastHeard sync.Map

// crewMacPersonLastHeard is the same per person ("<owner>/<project>"): in a Team each member's Mac goes off on its own.
var crewMacPersonLastHeard sync.Map

// crewServerStartedAt bounds "offline since" when this server has not heard a Mac since it started (#3194).
var crewServerStartedAt = time.Now()

// crewPersonMacOffSince is when this person's Mac for this Crew was last heard from, never earlier than server start.
func crewPersonMacOffSince(owner, project string) time.Time {
	at, _ := crewMacPersonLastHeard.Load(owner + "/" + project)
	if seen, _ := at.(time.Time); seen.After(crewServerStartedAt) {
		return seen
	}
	return crewServerStartedAt
}

// crewMacOffSince is when the Crew's Mac was last heard from while it is offline; zero when unknown.
func crewMacOffSince(project string) time.Time {
	at, _ := crewMacLastHeard.Load(project)
	seen, _ := at.(time.Time)
	return seen
}

// crewMacLastSeen is when the twin's Mac was last heard from; zero if not since the server started.
func crewMacLastSeen(owner, project, pair string) time.Time {
	if sock := crewMacSocketFor(owner, project, pair); sock != nil {
		sock.mu.Lock()
		defer sock.mu.Unlock()
		return sock.lastSeen
	}
	return time.Time{}
}

// crewRelayHandle applies one message from a Mac. Anything about a Crew the
// connection did not offer, or that it may not offer, is dropped and logged.
func (api *StreamingAPI) crewRelayHandle(ctx context.Context, sock *crewMacSocket, msg crewRelayMessage) {
	sock.mu.Lock()
	sock.lastSeen = time.Now()
	if msg.MacActive != nil {
		sock.macActive = *msg.MacActive
		sock.macActiveAt = time.Now()
	}
	pair, offered := sock.twins[msg.Project]
	sock.mu.Unlock()
	switch msg.Type {
	case "ping":
		_ = sock.send(crewRelayMessage{Type: "pong"})
		return
	case "hello":
		sock.mu.Lock()
		sock.consecutiveTimeouts = 0
		sock.lastTimeoutAt = time.Time{}
		sock.mu.Unlock()
		api.crewRelayOffer(ctx, sock, msg.Crews)
		api.deliverCrewMacWaitingAll(sock)
		return
	case "log":
		crewRelayMacLog(sock, msg.Logs)
		return
	case "ack":
		if msg.Result == nil {
			return
		}
		sock.mu.Lock()
		sock.consecutiveTimeouts = 0
		sock.lastTimeoutAt = time.Time{}
		result := sock.pending[msg.Result.ID]
		sock.mu.Unlock()
		if result != nil {
			select {
			case result <- *msg.Result:
			default:
			}
		}
		return
	}
	if !offered {
		crewRelayRefusedLog(sock, msg.Project, "not offered by this connection")
		return
	}
	switch msg.Type {
	case "running":
		// The Mac's own report that a turn started or ended in one of its chats (desktop_crew_relay_socket.go).
		if msg.Conversation != "" && (msg.State == "running" || msg.State == "waiting" || msg.State == "idle") {
			crewRelayStreams.setTurnStateWithMeta(sock.owner, msg.Project, msg.Conversation, msg.State, crewRelayTurnMeta{
				tabID:                msg.TabID,
				agentName:            msg.AgentName,
				outcome:              msg.Outcome,
				lastLine:             msg.LastLine,
				prompt:               msg.Prompt,
				turnCount:            msg.TurnCount,
				costUSD:              msg.CostUSD,
				macActive:            msg.MacActive,
				hasNextSteps:         msg.HasNextSteps,
				nextCard:             msg.NextCard,
				agentMessageOnlyTurn: msg.AgentMessageOnlyTurn,
			})
		}
	case "event":
		if msg.Conversation != "" && json.Valid(msg.Event) {
			crewRelayStreams.append(sock.owner, msg.Project, msg.Conversation, crewRelayBatch{Kind: "event", Seq: msg.Seq, Body: msg.Event})
		}
	case "status":
		if msg.Conversation != "" && json.Valid(msg.Event) {
			crewRelayStreams.pushStatus(sock.owner, msg.Project, msg.Conversation, msg.Seq, msg.Event)
		}
	case "state":
		if owner := ownerOfCrewProjectID(msg.Project); owner != "" && owner != sock.owner {
			return // the Crew's Mac state is its owner's Mac; a member's Mac reports through its own agents
		}
		defer publishCrewPanelChanged(msg.Project)
		saveCrewMacState(msg.Project, crewMacState{State: apicontract.SidebarMacStateValue(msg.State), LastLine: msg.LastLine, At: msg.At})
		if msg.State == "working" {
			crewRelaySubmissions.working(sock.owner, msg.Project)
		}
	case "crew.removed":
		defer publishCrewPanelChanged(msg.Project)
		sock.mu.Lock()
		delete(sock.twins, msg.Project)
		sock.mu.Unlock()
		clearCrewMacOwnerTabsCache(sock.owner, msg.Project)
		log.Printf("[CREW_RELAY] removed owner=%s device=%s project=%s pair=%s", sock.owner, sock.device, msg.Project, pair)
	default:
		log.Printf("[CREW_RELAY] refused owner=%s device=%s project=%s reason=%q", sock.owner, sock.device, msg.Project, "unknown message "+msg.Type)
	}
}

// crewRelayCommand sends one command and waits for the Mac's result.
func (sock *crewMacSocket) command(ctx context.Context, project string, call crewChatCall) (crewChatResult, bool, error) {
	call.ID = uuid.NewString()
	result := make(chan crewChatResult, 1)
	sock.mu.Lock()
	sock.pending[call.ID] = result
	sock.mu.Unlock()
	defer func() {
		sock.mu.Lock()
		delete(sock.pending, call.ID)
		sock.mu.Unlock()
	}()
	started := time.Now()
	if err := sock.send(crewRelayMessage{Type: "command", Project: project, Call: &call}); err != nil {
		return crewChatResult{}, false, err
	}
	select {
	case got := <-result:
		crewLinkRecordReply(sock.owner, sock.device, time.Since(started), len(got.Body))
		return got, true, nil
	case <-ctx.Done():
		// A reply that never came took at least this long: it counts toward the Mac's link rating (#6567).
		crewLinkRecordReply(sock.owner, sock.device, time.Since(started), 0)
		return crewChatResult{}, true, ctx.Err()
	}
}

func (api *StreamingAPI) handleCrewRelayConnect(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(claims) {
		externalError(w, 403, "mac_chat_forbidden", "Open AgentWorks on your Mac with your own sign-in.")
		return
	}
	upgrader := websocket.Upgrader{ReadBufferSize: 8192, WriteBufferSize: 8192}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(crewChatMaxReply + 64<<10)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hello crewRelayMessage
	if err = conn.ReadJSON(&hello); err != nil {
		return
	}
	var writeMu sync.Mutex
	send := func(msg crewRelayMessage) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return conn.WriteJSON(msg)
	}
	sock, err := api.crewRelayRegister(r.Context(), claims, hello, send, func() { _ = conn.Close() })
	if err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
		return
	}
	defer sock.unregister()
	reason := "closed"
	for {
		_ = conn.SetReadDeadline(time.Now().Add(crewRelayDropAfter))
		var msg crewRelayMessage
		if err := conn.ReadJSON(&msg); err != nil {
			reason = err.Error()
			break
		}
		api.crewRelayHandle(r.Context(), sock, msg)
	}
	log.Printf("[CREW_RELAY] drop owner=%s device=%s reason=%q", sanitizeUserIDForPath(sock.owner), sock.device, reason)
	crewLinkRecordDrop(sock.owner, sock.device)
}

// The last Crew state a Mac reported, kept on disk so a Mac that is off still
// shows where it stood (canonical wire DTO in pkg/apicontract).
type crewMacState = apicontract.SidebarMacCrewState

func crewMacStatePath(project string) (string, error) {
	p, err := crewSyncManifestPath(project)
	if err != nil {
		return "", err
	}
	return p + ".mac-state", nil
}

func saveCrewMacState(project string, state crewMacState) {
	if state.State != "working" && state.State != "idle" && state.State != "waiting" {
		return
	}
	if len(state.LastLine) > 280 {
		state.LastLine = state.LastLine[:280]
	}
	if p, err := crewMacStatePath(project); err == nil {
		_ = os.MkdirAll(filepath.Dir(p), 0700)
		_ = fsutil.WriteJSONAtomic(p, state, 0600)
	}
}

func readCrewMacState(project string) *crewMacState {
	p, err := crewMacStatePath(project)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(p)
	var state crewMacState
	if err != nil || json.Unmarshal(raw, &state) != nil {
		return nil
	}
	return &state
}

// Recent events per conversation (contract §3): the last 1,000 batches or 8 MB,
// kept 24 hours after the last one. Viewers read the cache; the Mac pays nothing extra.
type crewRelayBatch struct {
	Kind string
	Seq  int
	Body json.RawMessage
}

type crewRelayStream struct {
	batches        []crewRelayBatch
	bytes          int
	evictedThrough int
	last           time.Time
	// running: a turn is going in this chat (its latest lifecycle event is a start); since is when that event arrived.
	running bool
	// waiting: the agent stopped to ask its person something (a question or an approval), from the Mac's report.
	waiting bool
	since   time.Time
	// activityAt is the last actual activity report, separate from the start of a wait.
	activityAt time.Time
	// finishedAt/finishedOutcome record the most recent natural turn finish (running/waiting -> idle),
	// never fabricated on disconnect, so mobile Recently finished shows cross-project Mac completions (#4973).
	finishedAt      time.Time
	finishedOutcome string
	tabID           string
	agentName       string
	lastLine        string
	turnCount       int
	costUSD         float64
	hasNextSteps     bool
	nextCard         *apicontract.RuntimeNextCard
	silentCompletion bool
	subs             map[chan crewRelayBatch]struct{}
}

type crewRelayTurnMeta struct {
	tabID                string
	agentName            string
	outcome              string
	lastLine             string
	prompt               string
	turnCount            int
	costUSD              float64
	macActive            *bool
	hasNextSteps         bool
	nextCard             *apicontract.RuntimeNextCard
	agentMessageOnlyTurn bool
}

const crewRelayFinishedRetention = 24 * time.Hour

func clampCrewRelayText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes-1]) + "…"
}

func normalizeCrewRelayOutcome(outcome string) string {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "failed", "error":
		return "failed"
	case "stopped", "canceled", "cancelled":
		return "stopped"
	default:
		return "completed"
	}
}

type crewRelayStreamSet struct {
	sync.Mutex
	streams map[string]*crewRelayStream
}

// Bound replay payloads across all chats, in addition to each chat cap.
const crewRelayReplayBytes = 64 << 20

var crewRelayStreams = &crewRelayStreamSet{streams: map[string]*crewRelayStream{}}

func (s *crewRelayStreamSet) get(key string) *crewRelayStream {
	stream := s.streams[key]
	if stream == nil {
		stream = &crewRelayStream{subs: map[chan crewRelayBatch]struct{}{}}
		s.streams[key] = stream
	}
	return stream
}

// setTurnState records a Mac's own word on one of its chats (running, waiting or idle), so teammates see the agent
// working or waiting for its person without anyone having it open (a chat's events reach the server only while
// someone watches it).
func (s *crewRelayStreamSet) setTurnState(owner, project, conversation, state string) {
	s.setTurnStateWithMeta(owner, project, conversation, state, crewRelayTurnMeta{})
}

func (s *crewRelayStreamSet) setTurnStateWithMeta(owner, project, conversation, state string, meta crewRelayTurnMeta) {
	s.Lock()
	now := time.Now()
	stream := s.get(owner + "/" + project + "/" + conversation)
	stream.last = now
	stream.activityAt = now
	if tabID := strings.TrimSpace(meta.tabID); tabID != "" && (tabID == macDefaultTab || crewMacTabID(tabID)) {
		stream.tabID = tabID
	}
	if name := clampCrewRelayText(meta.agentName, 120); name != "" {
		stream.agentName = name
	}
	if line := clampCrewRelayText(meta.lastLine, 280); line != "" {
		stream.lastLine = line
	}
	if meta.turnCount > 0 {
		stream.turnCount = meta.turnCount
	}
	if meta.costUSD > 0 {
		stream.costUSD = meta.costUSD
	}
	prevState := "idle"
	if stream.waiting {
		prevState = "waiting"
	} else if stream.running {
		prevState = "running"
	}
	running, waiting := state == "running", state == "waiting"
	changed := stream.running != running || stream.waiting != waiting
	if running || waiting {
		stream.finishedAt = time.Time{}
		stream.finishedOutcome = ""
		stream.silentCompletion = meta.agentMessageOnlyTurn
		if running && !meta.agentMessageOnlyTurn {
			stream.hasNextSteps = false
			stream.nextCard = nil
		}
	} else if state == "idle" && (prevState == "running" || prevState == "waiting") {
		stream.finishedAt = now
		stream.finishedOutcome = normalizeCrewRelayOutcome(meta.outcome)
		stream.silentCompletion = meta.agentMessageOnlyTurn
		if meta.nextCard != nil || !meta.agentMessageOnlyTurn {
			stream.nextCard = cloneNextCard(meta.nextCard)
			stream.hasNextSteps = meta.hasNextSteps || meta.nextCard != nil
		}
	}
	if changed {
		stream.running, stream.waiting, stream.since = running, waiting, now
		fanoutCrewRelayBatchLocked(stream, crewRelayTurnStatusBatch(project, conversation, state, stream.finishedOutcome, crewRelayLastSeq(stream.batches)))
	}
	resolvedAgentName := stream.agentName
	resolvedTabID := stream.tabID
	s.Unlock()
	if changed {
		if state == "idle" {
			crewRelaySubmissions.clearConversation(owner, project, conversation)
		}
		if meta.agentName == "" {
			meta.agentName = resolvedAgentName
		}
		if meta.tabID == "" {
			meta.tabID = resolvedTabID
		}
		log.Printf("[CREW_RELAY] turn owner=%s project=%s conversation=%s state=%s", sanitizeUserIDForPath(owner), project, conversation, state)
		logCrewRCStatus(owner, project, conversation, state)
		go publishCrewPanelChanged(project)
		go livefeed.Default.PublishProject(livefeed.Sessions, project)
		go pushCrewTeamBusy(project)
		go notifyMacRelayTurn(owner, project, conversation, prevState, state, meta)
	}
}

// crewRelayTurnStatusPayload builds the SSE status payload for a Mac-relayed turn transition or disconnect (#8958).
func crewRelayTurnStatusPayload(project, conversation, state, outcome string) []byte {
	sessionID := crewChatSessionID(project, conversation)
	msg := apicontract.SSEStatusMessage{
		SessionStatus: "inactive",
		DisplayStatus: apicontract.SessionDisplayIdle,
		RuntimeState: &apicontract.RuntimeSnapshot{
			SessionID: sessionID,
			Phase:     apicontract.RuntimePhaseIdle,
		},
	}
	switch state {
	case "running":
		msg.SessionStatus = "running"
		msg.DisplayStatus = apicontract.SessionDisplayBusy
		msg.RuntimeState.Phase = apicontract.RuntimePhaseRunning
		msg.RuntimeState.ForegroundTurn.Busy = true
	case "waiting":
		msg.SessionStatus = "waiting"
		msg.DisplayStatus = apicontract.SessionDisplayIdle
		msg.RuntimeState.Phase = apicontract.RuntimePhaseWaiting
		msg.RuntimeState.WaitingForUser = true
	case "idle":
		switch outcome {
		case "failed":
			msg.SessionStatus = "error"
			msg.RuntimeState.Phase = apicontract.RuntimePhaseFailed
		case "stopped":
			msg.SessionStatus = "stopped"
			msg.RuntimeState.Phase = apicontract.RuntimePhaseCanceled
		case "disconnected":
			msg.SessionStatus = "inactive"
			msg.RuntimeState.Phase = apicontract.RuntimePhaseIdle
		default:
			msg.SessionStatus = "completed"
			msg.RuntimeState.Phase = apicontract.RuntimePhaseCompleted
		}
	}
	body, _ := json.Marshal(msg)
	return body
}

func crewRelayTurnStatusBatch(project, conversation, state, outcome string, seq int) crewRelayBatch {
	return crewRelayBatch{Kind: "status", Seq: seq, Body: crewRelayTurnStatusPayload(project, conversation, state, outcome)}
}

func fanoutCrewRelayBatchLocked(stream *crewRelayStream, batch crewRelayBatch) {
	for sub := range stream.subs {
		select {
		case sub <- batch:
		default: // a stalled viewer resumes from its last event number
		}
	}
}

// pushStatus fans out a Mac-relayed SSE status update (e.g., terminal session_status with 0 new events) to open viewers (#8958).
func (s *crewRelayStreamSet) pushStatus(owner, project, conversation string, seq int, body json.RawMessage) {
	s.Lock()
	stream := s.get(owner + "/" + project + "/" + conversation)
	stream.last = time.Now()
	var parsed apicontract.SSEStatusMessage
	panelChanged := false
	if json.Unmarshal(body, &parsed) == nil && parsed.SessionStatus != "" {
		nextRunning := parsed.SessionStatus == "running"
		nextWaiting := parsed.SessionStatus == "waiting"
		if parsed.RuntimeState != nil {
			if parsed.RuntimeState.WaitingForUser {
				nextRunning, nextWaiting = false, true
			} else if parsed.RuntimeState.Phase == apicontract.RuntimePhaseRunning {
				nextRunning = parsed.RuntimeState.ForegroundTurn.Busy || nextRunning
			} else if parsed.RuntimeState.Phase == apicontract.RuntimePhaseIdle || parsed.RuntimeState.Phase == apicontract.RuntimePhaseCompleted || parsed.RuntimeState.Phase == apicontract.RuntimePhaseFailed || parsed.RuntimeState.Phase == apicontract.RuntimePhaseCanceled {
				nextRunning, nextWaiting = false, false
			}
		}
		if nextRunning != stream.running || nextWaiting != stream.waiting {
			stream.running, stream.waiting, stream.since = nextRunning, nextWaiting, stream.last
			panelChanged = true
		}
		if !nextRunning && !nextWaiting {
			crewRelaySubmissions.clearConversation(owner, project, conversation)
		}
	}
	if seq <= 0 {
		seq = crewRelayLastSeq(stream.batches)
	}
	fanoutCrewRelayBatchLocked(stream, crewRelayBatch{Kind: "status", Seq: seq, Body: body})
	s.Unlock()
	if panelChanged {
		go publishCrewPanelChanged(project)
		go livefeed.Default.PublishProject(livefeed.Sessions, project)
	}
}

// clearRunning: the Mac that reported these chats is gone, so none of them is working any more (a turn it never
// reported the end of would otherwise show a teammate's agent working forever).
func (s *crewRelayStreamSet) clearRunning(owner, project string) bool {
	s.Lock()
	prefix, clearedCount := owner+"/"+project+"/", 0
	now := time.Now()
	for key, stream := range s.streams {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		conv := strings.TrimPrefix(key, prefix)
		wasActive := stream.running || stream.waiting
		if wasActive {
			stream.running, stream.waiting, stream.since = false, false, now
			clearedCount++
		}
		if wasActive || len(stream.subs) > 0 {
			fanoutCrewRelayBatchLocked(stream, crewRelayTurnStatusBatch(project, conv, "idle", "disconnected", crewRelayLastSeq(stream.batches)))
		}
	}
	s.Unlock()
	if clearedCount > 0 {
		crewRelaySubmissions.clearProject(owner, project)
		log.Printf("[CREW_RELAY] event=stream_settled_on_disconnect owner=%s project=%s streams=%d", sanitizeUserIDForPath(owner), project, clearedCount)
	}
	return clearedCount > 0
}

// clearNextCard drops any cached next-steps card for a relayed Mac chat (e.g. after mobile/web dismisses it).
func (s *crewRelayStreamSet) clearNextCard(owner, project, conversation string) bool {
	if owner == "" || project == "" || conversation == "" {
		return false
	}
	s.Lock()
	defer s.Unlock()
	stream := s.streams[owner+"/"+project+"/"+conversation]
	if stream == nil || (!stream.hasNextSteps && stream.nextCard == nil) {
		return false
	}
	stream.hasNextSteps = false
	stream.nextCard = nil
	stream.activityAt = time.Now()
	return true
}

type crewRelayActiveTurn struct {
	project         string
	conversation    string
	running         bool
	waiting         bool
	since           time.Time
	activityAt      time.Time
	finishedAt      time.Time
	finishedOutcome string
	agentName       string
	lastLine        string
	turnCount       int
	costUSD         float64
	hasNextSteps     bool
	nextCard         *apicontract.RuntimeNextCard
	silentCompletion bool
}

// activeForOwner returns live running/waiting and recently finished (24h) relayed Mac turns belonging strictly to owner,
// so mobile Active, Needs-you, and Recently finished views reflect cross-project Mac work without opening each chat (#4936, #4973).
func (s *crewRelayStreamSet) activeForOwner(owner string) []crewRelayActiveTurn {
	if owner == "" {
		return nil
	}
	s.Lock()
	defer s.Unlock()
	now := time.Now()
	prefix := owner + "/"
	var out []crewRelayActiveTurn
	for key, stream := range s.streams {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		live := stream.running || stream.waiting
		recentlyFinished := !live && !stream.finishedAt.IsZero() && now.Sub(stream.finishedAt) <= crewRelayFinishedRetention
		if !live && !recentlyFinished {
			continue
		}
		rest := strings.TrimPrefix(key, prefix)
		project, conversation, ok := strings.Cut(rest, "/")
		if !ok || project == "" || conversation == "" {
			continue
		}
		out = append(out, crewRelayActiveTurn{
			project:         project,
			conversation:    conversation,
			running:         stream.running,
			waiting:         stream.waiting,
			since:           stream.since,
			activityAt:      stream.activityAt,
			finishedAt:      stream.finishedAt,
			finishedOutcome: stream.finishedOutcome,
			agentName:       stream.agentName,
			lastLine:        stream.lastLine,
			turnCount:       stream.turnCount,
			costUSD:         stream.costUSD,
			hasNextSteps:     stream.hasNextSteps,
			nextCard:         cloneNextCard(stream.nextCard),
			silentCompletion: stream.silentCompletion,
		})
	}
	return out
}

func (s *crewRelayStreamSet) append(owner, project, conversation string, batch crewRelayBatch) {
	s.Lock()
	defer s.Unlock()
	for key, stream := range s.streams {
		if len(stream.subs) == 0 && time.Since(stream.last) > 24*time.Hour {
			delete(s.streams, key)
		}
	}
	stream := s.get(owner + "/" + project + "/" + conversation)
	if batch.Kind == "event" && len(stream.batches) > 0 && batch.Seq <= crewRelayLastSeq(stream.batches) {
		return // already cached; a resumed Mac may resend
	}
	stream.batches = append(stream.batches, batch)
	stream.bytes += len(batch.Body)
	stream.last = time.Now()
	if batch.Kind == "event" {
		if now, known := crewRelayBatchRunning(batch.Body); known {
			stream.activityAt = stream.last
			if now != stream.running {
				stream.running, stream.waiting, stream.since = now, false, stream.last
				// The Team tab reads this state: tell it the moment an agent starts or stops working.
				go publishCrewPanelChanged(project)
			}
		}
	}
	dropped := 0
	for len(stream.batches)-dropped > 1000 || stream.bytes > 8<<20 {
		stream.bytes -= len(stream.batches[dropped].Body)
		if b := stream.batches[dropped]; b.Kind == "event" && b.Seq > stream.evictedThrough {
			stream.evictedThrough = b.Seq
		}
		stream.batches[dropped] = crewRelayBatch{}
		dropped++
	}
	if dropped > 0 {
		// PLAT-746-876: a sliced-off prefix still retains its payloads in
		// the backing array. Clear it and detach the kept replay window.
		stream.batches = append([]crewRelayBatch(nil), stream.batches[dropped:]...)
	}
	s.trimReplay(crewRelayReplayBytes)
	for sub := range stream.subs {
		select {
		case sub <- batch:
		default: // a stalled viewer resumes from its last event number
		}
	}
}

// trimReplay drops the least recently updated replay payloads, not the live
// subscription or turn state. Called with the set lock held.
func (s *crewRelayStreamSet) trimReplay(limit int) {
	total := 0
	for _, stream := range s.streams {
		total += stream.bytes
	}
	for total > limit {
		var oldest *crewRelayStream
		for _, stream := range s.streams {
			if stream.bytes > 0 && (oldest == nil || stream.last.Before(oldest.last)) {
				oldest = stream
			}
		}
		if oldest == nil {
			return
		}
		for i, batch := range oldest.batches {
			if batch.Kind == "event" && batch.Seq > oldest.evictedThrough {
				oldest.evictedThrough = batch.Seq
			}
			oldest.batches[i] = crewRelayBatch{}
		}
		total -= oldest.bytes
		oldest.batches, oldest.bytes = nil, 0
	}
}

// forget drops every cached chat of one Crew, so nothing of it is served after its online copy is removed.
func (s *crewRelayStreamSet) forget(owner, project string) {
	s.Lock()
	defer s.Unlock()
	for key := range s.streams {
		if strings.HasPrefix(key, owner+"/"+project+"/") {
			delete(s.streams, key)
		}
	}
	clearCrewMacOwnerTabsCache(owner, project)
}

func crewRelayLastSeq(batches []crewRelayBatch) int {
	for i := len(batches) - 1; i >= 0; i-- {
		if batches[i].Kind == "event" {
			return batches[i].Seq
		}
	}
	return 0
}

// subscribe returns cached batches after since and a channel for new ones.
func (s *crewRelayStreamSet) subscribe(owner, project, conversation string, since int) ([]crewRelayBatch, bool, chan crewRelayBatch, func()) {
	s.Lock()
	defer s.Unlock()
	key := owner + "/" + project + "/" + conversation
	stream := s.get(key)
	var replay []crewRelayBatch
	gap := since > 0 && (len(stream.batches) > 0 || since < stream.evictedThrough)
	for _, batch := range stream.batches {
		if batch.Seq > since || batch.Kind != "event" && batch.Seq >= since {
			replay = append(replay, batch)
		}
		if batch.Kind == "event" && batch.Seq <= since {
			gap = false
		}
	}
	sub := make(chan crewRelayBatch, 64)
	stream.subs[sub] = struct{}{}
	return replay, gap, sub, func() {
		s.Lock()
		delete(stream.subs, sub)
		s.Unlock()
	}
}

// Message states for messages sent from the website (contract §4).
type crewRelaySubmissionSet struct {
	sync.Mutex
	latest map[string]struct{ conversation, submission string }
}

var crewRelaySubmissions = &crewRelaySubmissionSet{latest: map[string]struct{ conversation, submission string }{}}

func crewRelayMessageState(owner, project, conversation, submission, state, reason string) {
	if submission == "" {
		return
	}
	body, _ := json.Marshal(map[string]string{"submission_id": submission, "conversation": conversation, "state": state, "at": time.Now().UTC().Format(time.RFC3339), "reason": reason})
	crewRelayStreams.Lock()
	seq := crewRelayLastSeq(crewRelayStreams.get(owner + "/" + project + "/" + conversation).batches)
	crewRelayStreams.Unlock()
	crewRelayStreams.append(owner, project, conversation, crewRelayBatch{Kind: "message_state", Seq: seq, Body: body})
	crewRelaySubmissions.Lock()
	if state == "received" {
		crewRelaySubmissions.latest[owner+"/"+project] = struct{ conversation, submission string }{conversation, submission}
	} else if state != "sent" {
		delete(crewRelaySubmissions.latest, owner+"/"+project)
	}
	crewRelaySubmissions.Unlock()
	log.Printf("[CREW_RELAY] message owner=%s project=%s conversation=%s submission=%s state=%s", owner, project, conversation, submission, state)
}

func (s *crewRelaySubmissionSet) working(owner, project string) {
	s.Lock()
	latest, ok := s.latest[owner+"/"+project]
	s.Unlock()
	if ok {
		crewRelayMessageState(owner, project, latest.conversation, latest.submission, "working", "")
	}
}

func (s *crewRelaySubmissionSet) clearConversation(owner, project, conversation string) {
	s.Lock()
	if latest, ok := s.latest[owner+"/"+project]; ok && (conversation == "" || latest.conversation == conversation) {
		delete(s.latest, owner+"/"+project)
	}
	s.Unlock()
}

func (s *crewRelaySubmissionSet) clearProject(owner, project string) {
	s.Lock()
	delete(s.latest, owner+"/"+project)
	s.Unlock()
}

func crewRelaySince(r *http.Request) int {
	value := r.Header.Get("Last-Event-ID")
	if value == "" {
		value = r.URL.Query().Get("since")
	}
	since, _ := strconv.Atoi(value)
	return since
}

// crewRelayMacLog writes a Mac's decision lines and screen errors into this server's log as [MAC_LOG], with who sent
// them and their app version, so one log explains both ends. A line about a project this Mac does not offer here is
// dropped (the Mac sends only its own projects' lines; this keeps it so).
func crewRelayMacLog(sock *crewMacSocket, lines []string) {
	sock.mu.Lock()
	offered := make(map[string]bool, len(sock.twins))
	for project := range sock.twins {
		offered[project] = true
	}
	sock.mu.Unlock()
	for i, line := range lines {
		if i >= desktopClientLogBatch {
			break
		}
		// The Mac's own username= is its local account; the server names the person from the connection (user=).
		line = strings.NewReplacer("\n", " ", "\r", " ", "username=", "mac_username=").Replace(line)
		if len(line) > desktopClientLogMax {
			line = line[:desktopClientLogMax]
		}
		if m := desktopClientLogProject.FindStringSubmatch(line); m != nil && m[1] != missingServerLogContextValue && !offered[m[1]] {
			continue
		}
		if project, summary, ok := parseForwardedScreenError(line); ok {
			logOnChange(
				"mac_screen_error|"+sock.device+"|"+summary.Detail+"|"+summary.Signature,
				"[MAC_LOG] user=%s device=%s mac=%q app_version=%q [CLIENT_EVENT] project=%s kind=screen_error detail=%s reason=%s origin=%s route=%s component=%s frame=%s sig=%s",
				logUsernameForUserID(sock.owner), sock.device, sock.name, sock.version,
				logContextValue(project), summary.Detail, summary.Reason, summary.Origin, summary.Route, summary.Component, summary.Frame, summary.Signature,
			)
			continue
		}
		log.Printf("[MAC_LOG] user=%s device=%s mac=%q app_version=%q %s", logUsernameForUserID(sock.owner), sock.device, sock.name, sock.version, line)
	}
}

// crewRelayRefusedLog logs a refused project once per hour per Mac, project and reason: a Mac re-offers a refused
// project on every ping, which filled the log with the same line every two minutes.
func crewRelayRefusedLog(sock *crewMacSocket, project, reason string) {
	key := "relay_refused|" + sock.device + "|" + project + "|" + reason
	if v, ok := logOnChangeLast.Load(key); ok && time.Since(v.(logOnChangeEntry).at) < time.Hour {
		return
	}
	logOnChangeLast.Store(key, logOnChangeEntry{at: time.Now()})
	log.Printf("[CREW_RELAY] refused owner=%s device=%s mac=%q app_version=%q project=%s reason=%q", sock.owner, sock.device, sock.name, sock.version, project, reason)
}
