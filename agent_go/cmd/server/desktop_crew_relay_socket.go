package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// The Mac keeps one connection per saved server for every Crew it offers to
// the website (relay twins and paired Crews edited here). It pushes events and
// Crew state and answers commands; sleep, wake and network changes reconnect.
func (api *StreamingAPI) startDesktopCrewChats() context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	if !IsLocalMode() {
		return cancel
	}
	go func() {
		workers := map[string]context.CancelFunc{}
		defer func() {
			for _, stop := range workers {
				stop()
			}
		}()
		for {
			followSavedConnections(GetDefaultUserID())
			api.syncMacRemoteServerRelayPeriodic(ctx, GetDefaultUserID())
			live := map[string]bool{}
			for _, crew := range desktopRelayCrews("") {
				live[crew.connection] = true
			}
			// A joined server Crew may have no downloaded copy or sync binding.
			// Keep the existing desktop socket for exact attached sessions too;
			// the server still admits each native read from its Crew registry.
			if root, err := agentworksclient.DefaultLocalBridgeRoot(); err == nil {
				probe, cancel := context.WithTimeout(ctx, 3*time.Second)
				attached, err := agentworksclient.CallLocalBridge(probe, root, agentworksclient.LocalBridgeRequest{Action: "attachments"})
				cancel()
				if err == nil {
					connections, _ := readDesktopConnections(GetDefaultUserID())
					for _, s := range attached.AgentStates {
						if s.ServerClosed || s.ID == "" || (s.Provider != "claude" && s.Provider != "codex") {
							continue
						}
						for _, connection := range connections {
							if s.Server != "" && strings.TrimRight(s.Server, "/") == strings.TrimRight(connection.Server, "/") {
								live[connection.ID] = true
							}
						}
					}
				}
			}
			for id := range live {
				if workers[id] == nil {
					child, stop := context.WithCancel(ctx)
					workers[id] = stop
					log.Printf("[CREW_RELAY] desktop connection=%s start: a project or attached terminal needs reach", id)
					go api.runDesktopCrewRelay(child, id)
				}
			}
			for id, stop := range workers {
				if !live[id] {
					// The Mac stops reaching this server when no Crew on it has Reach on; say so, it is otherwise silent.
					log.Printf("[CREW_RELAY] desktop connection=%s stop: no project or attached terminal needs reach", id)
					stop()
					delete(workers, id)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
	return cancel
}

// followSavedConnections moves a Crew whose saved server connection was removed onto the one connection now saved
// for that same server; signing in again otherwise left it retrying a dead connection forever, off the phone and
// unsyncable (PLAT-856-509). The server still checks the pair against the new connection's account. With no
// connection, or several, for that server the Crew is left as it is.
func followSavedConnections(owner string) {
	connections, err := readDesktopConnections(owner)
	if err != nil {
		return
	}
	saved := map[string]bool{}
	byServer := map[string][]string{}
	for _, c := range connections {
		saved[c.ID] = true
		server := strings.TrimSuffix(c.Server, "/")
		byServer[server] = append(byServer[server], c.ID)
	}
	state, err := workflowCLIStateRoot()
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(filepath.Join(state, "crew-sync"))
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !ok || strings.Contains(id, "-files") {
			continue
		}
		b, e := crewroot.ReadSync(id)
		if e != nil || b == nil || b.Side != "local" || b.ConnectionID == "" || saved[b.ConnectionID] {
			continue
		}
		current := byServer[strings.TrimSuffix(b.PeerServer, "/")]
		if len(current) != 1 {
			continue
		}
		old := b.ConnectionID
		b.ConnectionID = current[0]
		if e = crewroot.WriteSync(id, *b); e != nil {
			log.Printf("[CREW_RELAY] project=%s could not follow connection %s to %s: %v", id, old, current[0], e)
			continue
		}
		log.Printf("[CREW_RELAY] project=%s pair=%s followed removed connection=%s to connection=%s", id, b.PairID, old, current[0])
	}
}

type desktopRelayCrew struct {
	crewRelayCrew
	connection string
}

// desktopRelayLeftOut remembers why a paired Crew is not offered, so the reason is logged once per change, not on
// every 15s offer check.
var desktopRelayLeftOut sync.Map // local Crew id -> reason

// desktopRelayRetryUnavailable is how long a Crew the server could not admit waits before it is offered again.
const desktopRelayRetryUnavailable = 2 * time.Minute

func logDesktopRelayLeftOut(local, peer, reason string) {
	if previous, ok := desktopRelayLeftOut.Swap(local, reason); ok && previous == reason {
		return
	}
	log.Printf("[CREW_RELAY] desktop left out project=%s peer=%s reason=%q", local, peer, reason)
}

// desktopRelayCrews lists the Crews this Mac offers, optionally for one connection.
func desktopRelayCrews(connection string) []desktopRelayCrew {
	state, err := workflowCLIStateRoot()
	if err != nil {
		return nil
	}
	entries, _ := os.ReadDir(filepath.Join(state, "crew-sync"))
	var out []desktopRelayCrew
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !ok || strings.Contains(id, "-files") {
			continue
		}
		b, e := crewroot.ReadSync(id)
		if e != nil || b == nil || b.Side != "local" {
			continue
		}
		// A Crew that was moved online is no longer offered by this Mac.
		reason := ""
		switch {
		case b.Editing != "local":
			reason = "editing on " + firstNonEmptyTrimmed(b.Editing, "unknown")
		case b.ConnectionID == "":
			reason = "no connection"
		case b.PeerProjectID != "" && readCrewTeamState(id).MemberOf == b.PeerProjectID && crewTeamRefusedForbidden(b.PeerProjectID):
			reason = "team access refused (403)"
		}
		if reason != "" {
			logDesktopRelayLeftOut(id, b.PeerProjectID, reason)
			continue
		}
		desktopRelayLeftOut.Delete(id)
		if connection != "" && b.ConnectionID != connection {
			continue
		}
		out = append(out, desktopRelayCrew{crewRelayCrew{Project: b.PeerProjectID, Pair: b.PairID}, b.ConnectionID})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out
}

func (api *StreamingAPI) runDesktopCrewRelay(ctx context.Context, connectionID string) {
	wait := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := api.desktopCrewRelaySession(ctx, connectionID)
		if time.Since(started) > time.Minute {
			wait = time.Second
		}
		if ctx.Err() != nil {
			return
		}
		desktopRelayLastDrop.Store(connectionID, fmt0(err)) // told to the server in the next hello (#6567)
		log.Printf("[CREW_RELAY] desktop connection=%s drop reason=%q retry_in=%s", connectionID, fmt0(err), wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if wait *= 2; wait > 30*time.Second {
			wait = 30 * time.Second
		}
	}
}

// desktopRelayLastDrop is the error that ended each connection's previous socket, sent once in the next hello so the
// server can tell a Mac that cannot reach it at all (#6567).
var desktopRelayLastDrop sync.Map // connection id -> reason

// desktopRelayLive holds the saved connections with an open relay socket now: while it is open that server tells this
// Mac of its Teams' changes (crew_team_push.go), so their timed check can be slow.
var desktopRelayLive sync.Map // connection id -> true

func fmt0(err error) string {
	if err == nil {
		return "closed"
	}
	return err.Error()
}

// localCrewForPeer maps a twin's server project back to the local Crew.
func localCrewForPeer(peer, pair string) string {
	state, err := workflowCLIStateRoot()
	if err != nil {
		return ""
	}
	entries, _ := os.ReadDir(filepath.Join(state, "crew-sync"))
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !ok {
			continue
		}
		if b, e := crewroot.ReadSync(id); e == nil && b != nil && b.Side == "local" && b.PeerProjectID == peer && b.PairID == pair {
			return id
		}
	}
	return ""
}

func (api *StreamingAPI) desktopCrewRelaySession(ctx context.Context, connectionID string) error {
	owner := GetDefaultUserID()
	connection, err := desktopConnectionFor(owner, connectionID)
	if err != nil {
		return err
	}
	server, err := url.Parse(connection.Server)
	if err != nil {
		return err
	}
	server.Scheme = map[string]string{"https": "wss", "http": "ws"}[server.Scheme]
	server.Path = strings.TrimSuffix(server.Path, "/") + "/api/crew-relay/connect"
	conn, response, err := websocket.DefaultDialer.DialContext(ctx, server.String(), http.Header{"Authorization": {"Bearer " + connection.Token}})
	if response != nil {
		if token := response.Header.Get("X-Renewed-Token"); token != "" {
			_ = saveRenewedDesktopToken(owner, connection, token)
		}
	}
	if err != nil {
		return err
	}
	session, stop := context.WithCancel(ctx)
	defer stop()
	defer conn.Close()
	// Stopping (app quit, last Crew removed) closes the socket now, not after the read timeout.
	go func() {
		<-session.Done()
		_ = conn.Close()
	}()
	conn.SetReadLimit(crewChatMaxReply + 64<<10)
	var writeMu sync.Mutex
	send := func(msg crewRelayMessage) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return conn.WriteJSON(msg)
	}
	offered := func() ([]crewRelayCrew, map[string]string) {
		var crews []crewRelayCrew
		pairs := map[string]string{}
		for _, crew := range desktopRelayCrews(connectionID) {
			crews = append(crews, crew.crewRelayCrew)
			pairs[crew.Project] = crew.Pair
		}
		return crews, pairs
	}
	crews, pairs := offered()
	appVersion := desktopRelayAppVersion()
	lastDrop, _ := desktopRelayLastDrop.LoadAndDelete(connectionID)
	lastDropReason, _ := lastDrop.(string)
	if err = send(crewRelayMessage{Type: "hello", DeviceID: desktopRelayDeviceID(connection.ID), MacName: desktopMacDisplayName(), AppVersion: appVersion, Platform: runtime.GOOS, Crews: crews, LastDrop: lastDropReason, MacActive: boolPtr(desktopUserActiveOnMac(session))}); err != nil {
		return err
	}
	log.Printf("[CREW_RELAY] desktop connect connection=%s crews=%d machine_kind=%s version=%q", connectionID, len(crews), currentMachineKind(), appVersion)
	desktopRelayLive.Store(connectionID, true)
	defer desktopRelayLive.Delete(connectionID)
	defer desktopUpdatePolicies.Delete(connectionID)
	// A reconnect may follow a brief offline window: force an immediate full Team sync round
	// to pull missed changes and clear any saved offline error (#5886).
	crewTeamWakeFor("", true)
	// A team.changed note sent while this Mac was away is lost, and the Team round above doesn't send chats. A chat the
	// server pruned (Only me) and that was then shared again stayed off the server until its next turn, so a View only
	// reader got not_synced (#8541). Each shared chat's copy is checked now, as team.changed does; the server's status
	// answer still decides which chats it wants.
	for _, crew := range crews {
		if local := crewLocalCopyOf(crew.Project); local != "" {
			log.Printf("[AGENT_OFFLINE_COPY] project=%s local=%s event=reconnect_sync_queued", crew.Project, local)
			api.queueCrewOfflineAppProject(owner, local)
		}
	}
	var pairsMu sync.Mutex
	followers := &desktopRelayFollowers{api: api, send: send, active: map[string]*desktopRelayFollower{}}
	go func() {
		ping := time.NewTicker(15 * time.Second)
		defer ping.Stop()
		heartbeat := time.NewTicker(time.Minute)
		defer heartbeat.Stop()
		// This Mac's decision lines and screen errors, sent to this server every few seconds (desktop_client_log.go).
		logs := time.NewTicker(10 * time.Second)
		defer logs.Stop()
		logSeq := desktopClientLogSeq(connectionID)
		turns, stopTurns := api.runtimeCoordinator.WatchTurns()
		defer stopTurns()
		current := func() map[string]string {
			pairsMu.Lock()
			defer pairsMu.Unlock()
			out := make(map[string]string, len(pairs))
			for project, pair := range pairs {
				out[project] = pair
			}
			return out
		}
		busy := newDesktopRelayBusy(api, send)
		busy.refresh(session, current(), "connect")
		busy.prime()
		busy.reportAll(session, false)
		for {
			select {
			case <-session.Done():
				return
			case <-turns.Wake():
				busy.changed(session, turns.Take(), current)
			case <-logs.C:
				lines, next := desktopClientLogsFor(connectionID, logSeq)
				if len(lines) == 0 || send(crewRelayMessage{Type: "log", Logs: lines}) == nil {
					if next > logSeq {
						logSeq = next
						desktopClientLogMarkSent(connectionID, next)
					}
				}
			case <-heartbeat.C:
				busy.refresh(session, current(), "heartbeat")
				busy.sweep()
				busy.reportAll(session, true)
			case <-ping.C:
				if send(crewRelayMessage{Type: "ping", MacActive: boolPtr(desktopUserActiveOnMac(session))}) != nil {
					_ = conn.Close()
					return
				}
				// A Crew added or removed since the last hello is offered again.
				next, nextPairs := offered()
				pairsMu.Lock()
				changed := len(nextPairs) != len(pairs)
				for project, pair := range nextPairs {
					changed = changed || pairs[project] != pair
				}
				pairs = nextPairs
				pairsMu.Unlock()
				if changed {
					_ = send(crewRelayMessage{Type: "hello", DeviceID: desktopRelayDeviceID(connection.ID), MacName: desktopMacDisplayName(), AppVersion: appVersion, Platform: runtime.GOOS, Crews: next})
					busy.refresh(session, current(), "crews_changed")
					busy.reportAll(session, false)
				}
			}
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(crewRelayDropAfter))
		var msg crewRelayMessage
		if err := conn.ReadJSON(&msg); err != nil {
			return err
		}
		pairsMu.Lock()
		pair := pairs[msg.Project]
		pairsMu.Unlock()
		local := ""
		if pair != "" {
			local = localCrewForPeer(msg.Project, pair)
		}
		switch msg.Type {
		case "command":
			if msg.Call == nil {
				continue
			}
			call := *msg.Call
			go func() {
				callCtx, done := context.WithTimeout(context.WithoutCancel(session), 55*time.Second)
				defer done()
				result := crewChatResult{ID: call.ID, Status: 403, Body: json.RawMessage(`{"error":"This Mac does not offer that project."}`)}
				if call.Operation == "native_terminal_read" || call.Operation == "native_terminal_status" {
					// Exact attached-session reads need no Crew folder or sync pair.
					// The saved server connection and helper tuple are checked locally.
					result = api.desktopNativeTerminalRead(callCtx, connection, call)
				} else if local != "" {
					result = api.runDesktopCrewChat(callCtx, local, pair, call)
					result.ID = call.ID
				}
				_ = send(crewRelayMessage{Type: "ack", Project: msg.Project, Result: &result})
			}()
		case "refused":
			if local != "" && msg.State == "not_owner" {
				api.repairDesktopCrewTwin(session, local, pair, connectionID)
			}
			if local != "" && (msg.State == "not_owner" || msg.State == "unavailable") {
				go api.dropDeletedCrewTeam(session, owner, connectionID, local, msg.Project)
			}
			if msg.State == "unavailable" {
				// The server could not admit it (for example its settings are unreadable there). Forget it as
				// offered after a pause, so a ping offers it again: a repaired Crew is reached without a
				// reconnect, and a still-broken one is retried every few minutes, not on every ping.
				project := msg.Project
				time.AfterFunc(desktopRelayRetryUnavailable, func() {
					pairsMu.Lock()
					delete(pairs, project)
					pairsMu.Unlock()
				})
				log.Printf("[CREW_RELAY] desktop refused project=%s local=%s reason=unavailable retry_in=%s", project, local, desktopRelayRetryUnavailable)
			}
			if msg.State == "other_mac" {
				// Forget it as offered: the next ping offers it again, so this computer takes over once the other is gone.
				pairsMu.Lock()
				delete(pairs, msg.Project)
				pairsMu.Unlock()
				log.Printf("[CREW_RELAY] project=%s not reached from this computer: another of your computers serves it", msg.Project)
			}
		case "update.policy":
			desktopUpdatePolicySet(connectionID, connection.Name, msg)
		case "team.changed":
			// Someone's change to a Team's shared files or record landed on the server: hard-evict Team proxy reads
			// (preserving avatars) so pair_start/pair_stop/agent-forks never serve a stale SWR frame (#5974),
			// drop cached monitor snapshots (#5962), and wake both the Team tab and top-bar Team monitor at once.
			clearCrewTeamRefusal(msg.Project)
			invalidateDesktopProxyCacheScoped(owner, connectionID, true, "/api/crew-teams/", "/api/crews/", "/api/crew-dashboards", "/api/header-summary")
			markDesktopAgentNetworkCacheStale(owner, connectionID)
			invalidateCrewTeamMonitorCache(owner, connectionID)
			if msg.State != crewTeamNoteComments {
				crewTeamWakeFor(msg.Project, true)
			}
			livefeed.Default.Publish(livefeed.Sessions, "")
			if local := crewLocalCopyOf(msg.Project); local != "" {
				markCrewAccessCacheStale(local, msg.Project)
				publishCrewPanelChanged(local)
				if msg.State == crewTeamNoteComments {
					publishReportChanged(crewProjectRootByID(local)) // the maker's own open page shows them too
					go api.sendAskedTeamComments(owner, local)       // and its agent gets those tagged for it (#8970)
				}
				if msg.State == "team" {
					// The Team record changed (an agent switched to Full chat, say): its chat goes to the server now,
					// not after its next turn, so Fork and the offline copy work at once.
					api.queueCrewOfflineAppProject(owner, local)
				}
			}
		case "team.busy":
			// Team presence (including Mac online/offline transitions) or an explicit activity post changed:
			// evict this project's Team proxy reads and monitor cache so paired chats reflect offline/online immediately (#5974).
			if msg.Project != "" {
				invalidateDesktopProxyCacheScoped(owner, connectionID, true, "/api/crew-teams/"+msg.Project+"/")
			} else {
				markDesktopProxyCacheStale(owner, connectionID, "/api/crew-teams/")
			}
			refreshCrewTeamMonitorBackground(owner, connectionID)
			noteCrewTeamBusy(msg.Project)
		case "resume":
			if local != "" && msg.Conversation != "" {
				followers.watch(session, msg.Project, local, pair, msg.Conversation, msg.Since)
			}
		}
	}
}

// A follower pushes one conversation's new events while someone is viewing it.
type desktopRelayFollower struct {
	until time.Time
}

type desktopRelayFollowers struct {
	sync.Mutex
	api    *StreamingAPI
	send   func(crewRelayMessage) error
	active map[string]*desktopRelayFollower
}

const (
	desktopRelayCoalesceWindow = 35 * time.Millisecond
	desktopRelayFallbackPoll   = 2 * time.Second
	desktopRelayUnresolvedPoll = 500 * time.Millisecond
)

func (f *desktopRelayFollowers) watch(ctx context.Context, project, local, pair, conversation string, since int) {
	key := project + "/" + conversation
	f.Lock()
	if follower := f.active[key]; follower != nil {
		follower.until = time.Now().Add(6 * time.Minute)
		f.Unlock()
		return
	}
	follower := &desktopRelayFollower{until: time.Now().Add(6 * time.Minute)}
	f.active[key] = follower
	f.Unlock()
	go func() {
		defer func() {
			f.Lock()
			delete(f.active, key)
			f.Unlock()
		}()
		var subSession string
		var sub *events.Subscriber
		var subCh <-chan events.Event
		unsubscribe := func() {
			if sub != nil && f.api.eventStore != nil {
				f.api.eventStore.Unsubscribe(subSession, sub)
			}
			sub, subSession, subCh = nil, "", nil
		}
		defer unsubscribe()
		ensureSubscribed := func() {
			if sub != nil || f.api.eventStore == nil {
				return
			}
			if sid := f.api.desktopCrewConversationSessionID(ctx, local, pair, conversation); sid != "" {
				subSession = sid
				sub = f.api.eventStore.Subscribe(sid)
				subCh = sub.Ch
			}
		}
		ensureSubscribed()
		lastStatusKey := ""
		for ctx.Err() == nil {
			f.Lock()
			expired := time.Now().After(follower.until)
			f.Unlock()
			if expired {
				return
			}
			result := f.api.runDesktopCrewChat(ctx, local, pair, crewChatCall{ID: "follow", Operation: "events", ConversationID: conversation, Query: url.Values{"since": {strconv.Itoa(since)}, "limit": {"200"}}})
			if result.Status == 409 || result.Status == 403 {
				return
			}
			if result.Status == 200 {
				var envelope struct {
					LastProcessedIndex         int                                   `json:"last_processed_index"`
					Events                     []json.RawMessage                     `json:"events"`
					SessionStatus              string                                `json:"session_status,omitempty"`
					DisplayStatus              apicontract.SessionDisplayStatusValue `json:"display_status,omitempty"`
					HasRunningBackgroundAgents bool                                  `json:"has_running_background_agents,omitempty"`
					IsSyntheticTurn            bool                                  `json:"is_synthetic_turn,omitempty"`
					CanSteer                   bool                                  `json:"can_steer,omitempty"`
					RuntimeState               *apicontract.RuntimeSnapshot          `json:"runtime_state,omitempty"`
				}
				if json.Unmarshal(result.Body, &envelope) == nil {
					phase := ""
					fgBusy := false
					waitingForUser := false
					if envelope.RuntimeState != nil {
						phase = string(envelope.RuntimeState.Phase)
						fgBusy = envelope.RuntimeState.ForegroundTurn.Busy
						waitingForUser = envelope.RuntimeState.WaitingForUser
					}
					statusKey := envelope.SessionStatus + "|" + string(envelope.DisplayStatus) + "|" + phase + "|" + strconv.FormatBool(fgBusy) + "|" + strconv.FormatBool(waitingForUser) + "|" + strconv.FormatBool(envelope.HasRunningBackgroundAgents) + "|" + strconv.FormatBool(envelope.CanSteer)
					if envelope.LastProcessedIndex > since && len(envelope.Events) > 0 {
						if f.send(crewRelayMessage{Type: "event", Project: project, Conversation: conversation, Seq: envelope.LastProcessedIndex, Event: result.Body}) != nil {
							return
						}
						if envelope.SessionStatus != "" {
							lastStatusKey = statusKey
						}
					} else if envelope.SessionStatus != "" && statusKey != lastStatusKey {
						// Forward terminal or lifecycle status transitions even when 0 new events arrived (#8958).
						statusBody, _ := json.Marshal(apicontract.SSEStatusMessage{
							SessionStatus:              envelope.SessionStatus,
							DisplayStatus:              envelope.DisplayStatus,
							HasRunningBackgroundAgents: envelope.HasRunningBackgroundAgents,
							IsSyntheticTurn:            envelope.IsSyntheticTurn,
							CanSteer:                   envelope.CanSteer,
							RuntimeState:               envelope.RuntimeState,
						})
						if f.send(crewRelayMessage{Type: "status", Project: project, Conversation: conversation, Seq: since, Event: statusBody}) != nil {
							return
						}
						lastStatusKey = statusKey
					}
					if envelope.LastProcessedIndex > since {
						since = envelope.LastProcessedIndex
					}
				}
			}
			ensureSubscribed()
			waitFor := desktopRelayFallbackPoll
			if sub == nil {
				waitFor = desktopRelayUnresolvedPoll
			}
			waitTimer := time.NewTimer(waitFor)
			select {
			case <-ctx.Done():
				waitTimer.Stop()
				return
			case _, ok := <-subCh:
				waitTimer.Stop()
				if !ok {
					sub, subSession, subCh = nil, "", nil
					continue
				}
				// Coalesce rapid bursts over a short window so user messages, tool steps,
				// and replies push within ~35 ms instead of waiting for a 700 ms poll (#5070).
				coalesce := time.NewTimer(desktopRelayCoalesceWindow)
			drain:
				for {
					select {
					case <-ctx.Done():
						coalesce.Stop()
						return
					case _, ok := <-subCh:
						if !ok {
							sub, subSession, subCh = nil, "", nil
							break drain
						}
					case <-coalesce.C:
						break drain
					}
				}
				coalesce.Stop()
			case <-waitTimer.C:
			}
		}
	}()
}

// desktopCrewLastLine is the last line of the main chat's latest reply (or the
// person's last message), for the phone's Crew list.
func (api *StreamingAPI) desktopCrewLastLine(ctx context.Context, local, pair string) string {
	return api.desktopCrewConversationLastLine(ctx, local, pair, "")
}

// desktopCrewConversationLastLine is the last line of one local Crew conversation's
// latest reply (main chat when conversation is empty).
func (api *StreamingAPI) desktopCrewConversationLastLine(ctx context.Context, local, pair, conversation string) string {
	lastLine, _, _ := api.desktopCrewConversationSummary(ctx, local, pair, conversation)
	return lastLine
}

// desktopCrewConversationSummary reads the latest durable messages once and returns the preview
// line, any ```next card question/summary prompt, and whether a ```next block is present (#6881, #6892).
func (api *StreamingAPI) desktopCrewConversationSummary(ctx context.Context, local, pair, conversation string) (string, string, bool) {
	if local == "" {
		return "", "", false
	}
	result := api.runDesktopCrewChat(ctx, local, pair, crewChatCall{
		ID:             "last-line",
		Operation:      "events",
		ConversationID: conversation,
		Query:          url.Values{"view": {"messages"}, "durable_chat": {"1"}, "limit": {"6"}},
	})
	if result.Status != 200 {
		return "", "", false
	}
	return crewEventsSummary(result.Body)
}

func stripNextFenceBlock(raw string) string {
	var out strings.Builder
	pos := 0
	for pos < len(raw) {
		idx := strings.Index(raw[pos:], "```")
		if idx < 0 {
			out.WriteString(raw[pos:])
			break
		}
		start := pos + idx
		afterTicks := start + 3
		if afterTicks+4 <= len(raw) && strings.EqualFold(raw[afterTicks:afterTicks+4], "next") {
			out.WriteString(raw[pos:start])
			nl := strings.IndexByte(raw[afterTicks+4:], '\n')
			if nl < 0 {
				break
			}
			searchFrom := afterTicks + 4 + nl + 1
			closeIdx := strings.Index(raw[searchFrom:], "```")
			if closeIdx < 0 {
				break
			}
			pos = searchFrom + closeIdx + 3
			continue
		}
		out.WriteString(raw[pos:afterTicks])
		pos = afterTicks
	}
	return out.String()
}

func isEmptyMarkdownLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return true
	}
	if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
		return true
	}
	if len(trimmed) >= 3 && (strings.Trim(trimmed, "-") == "" || strings.Trim(trimmed, "*") == "" || strings.Trim(trimmed, "_") == "") {
		return true
	}
	return false
}

func crewEventPreviewText(raw string) string {
	cleaned := strings.TrimSpace(stripNextFenceBlock(raw))
	if cleaned == "" {
		return ""
	}
	parts := make([]string, 0, 4)
	totalRunes := 0
	for _, line := range strings.Split(cleaned, "\n") {
		if isEmptyMarkdownLine(line) {
			continue
		}
		trimmed := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			trimmed = strings.TrimSpace(trimmed[2:])
		}
		if isEmptyMarkdownLine(trimmed) {
			continue
		}
		parts = append(parts, trimmed)
		totalRunes += len([]rune(trimmed)) + 1
		if totalRunes >= 280 {
			break
		}
	}
	joined := strings.TrimSpace(strings.Join(parts, " "))
	if runes := []rune(joined); len(runes) > 280 {
		return strings.TrimSpace(string(runes[:279])) + "…"
	}
	return joined
}

func crewEventsLastLine(raw []byte) string {
	lastLine, _, _ := crewEventsSummary(raw)
	return lastLine
}

func crewEventsSummary(raw []byte) (string, string, bool) {
	var envelope struct {
		Events []struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		} `json:"events"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return "", "", false
	}
	for idx, kinds := range [][]string{{"unified_completion", "conversation_end", "agent_end", "llm_generation_end", "assistant_message"}, {"user_message"}} {
		for i := len(envelope.Events) - 1; i >= 0; i-- {
			event := envelope.Events[i]
			if !slices.Contains(kinds, event.Type) {
				continue
			}
			var data any
			if json.Unmarshal(event.Data, &data) == nil {
				if text := crewEventText(data, 0); text != "" {
					var nextPrompt string
					var hasNext bool
					if idx == 0 {
						question, summary, ok := extractNextFenceCard(text)
						hasNext = ok
						nextPrompt = firstNonEmptyTrimmed(question, summary)
					}
					if preview := crewEventPreviewText(text); preview != "" {
						return preview, nextPrompt, hasNext
					}
					if hasNext {
						return "", nextPrompt, true
					}
				}
			}
		}
	}
	return "", "", false
}

func crewEventText(value any, depth int) string {
	object, ok := value.(map[string]any)
	if !ok || depth > 3 {
		return ""
	}
	for _, key := range []string{"final_result", "content", "display_content", "message", "text"} {
		if text, ok := object[key].(string); ok && strings.TrimSpace(text) != "" {
			return text
		}
	}
	for _, key := range []string{"data", "result", "response"} {
		if text := crewEventText(object[key], depth+1); text != "" {
			return text
		}
	}
	return ""
}

// As base64 in JSON this is about 6.7 MB; it must stay under crewChatMaxReply (8 MB).
const crewRelayMaxFile = 5 << 20

// desktopCrewFile returns one file of the Crew's folder for its owner's phone
// (load on tap). os.Root refuses ".." and symlinks that leave the folder.
func (api *StreamingAPI) desktopCrewFile(ctx context.Context, claims *UserClaims, project string, call crewChatCall) crewChatResult {
	fail := func(code int, message string) crewChatResult {
		body, _ := json.Marshal(map[string]string{"error": message})
		return crewChatResult{ID: call.ID, Status: code, Body: body}
	}
	roots, err := api.crewSyncRoots(ctx, claims, project)
	if err != nil {
		return fail(403, "This project is unavailable on your Mac.")
	}
	rel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+call.Path)), "/")
	baseDir := roots.Files
	if attachment, ok := crewSharedChatAttachmentPath(call.Path); ok {
		rel = attachment
		// Chat uploads live in roots.Resources (.agentworks/uploads for custom-folder Crews, #5051).
		if roots.Resources != "" {
			baseDir = roots.Resources
		}
	} else if roots.SeparateFiles() {
		// Reply cards name files relative to the Crew's files, with "_files/" in front when they live
		// in a chosen folder (crew_file_snapshots.go); accept them exactly as the card gives them.
		rel = strings.TrimPrefix(rel, crewroot.FilesSegment+"/")
	}
	if rel == "" || rel == "." {
		return fail(400, "Choose a file.")
	}
	openRel := func(dir string) (*os.File, error) {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return root.Open(rel)
	}
	file, err := openRel(baseDir)
	if err != nil && baseDir != roots.Files {
		file, err = openRel(roots.Files)
	}
	if err != nil {
		return fail(404, "That file is not in this project's folder.")
	}
	defer file.Close()
	info, err := file.Stat()
	// Only regular files: a FIFO or device would block the read and hold the command.
	if err != nil || !info.Mode().IsRegular() {
		return fail(404, "That file is not in this project's folder.")
	}
	if info.Size() > crewRelayMaxFile {
		return fail(413, "This file is too large to open from your phone. Open it on your Mac.")
	}
	data, err := io.ReadAll(io.LimitReader(file, crewRelayMaxFile+1))
	if err != nil {
		return fail(500, "Could not read the file on your Mac.")
	}
	body, _ := json.Marshal(map[string]any{"path": rel, "size": len(data), "content_base64": data})
	return crewChatResult{ID: call.ID, Status: 200, Body: body}
}

// desktopCrewChanges returns read-only Git status or one file's unified diff for the Crew's folder
// on its owner's Mac (for the mobile Changes tab). Only status and diff are permitted.
func (api *StreamingAPI) desktopCrewChanges(ctx context.Context, claims *UserClaims, project string, call crewChatCall) crewChatResult {
	fail := func(code int, message string) crewChatResult {
		body, _ := json.Marshal(map[string]string{"error": message})
		return crewChatResult{ID: call.ID, Status: code, Body: body}
	}
	roots, err := api.crewSyncRoots(ctx, claims, project)
	if err != nil {
		return fail(403, "This project is unavailable on your Mac.")
	}
	op := strings.TrimSpace(call.Query.Get("op"))
	if op == "" {
		op = "status"
	}
	if op != "status" && op != "diff" {
		return fail(400, "Only status and diff are available from your phone.")
	}
	q := url.Values{}
	q.Set("workspace_path", roots.Virtual)
	q.Set("op", op)
	if op == "diff" {
		if repo := call.Query.Get("repo"); repo != "" {
			q.Set("repo", repo)
		}
		if file := call.Query.Get("file"); file != "" {
			q.Set("file", file)
		}
	}
	req, err := http.NewRequestWithContext(context.WithValue(ctx, UserContextKey, claims), http.MethodGet, "http://localhost/api/workspace-git?"+q.Encode(), nil)
	if err != nil {
		return fail(500, "Could not inspect changes on your Mac.")
	}
	capture := &internalResponseCapture{}
	api.handleWorkspaceGit(capture, req)
	status := capture.status
	if status == 0 {
		status = http.StatusOK
	}
	data := capture.body.Bytes()
	if len(data) > crewRelayMaxFile {
		return fail(413, "This diff is too large to open from your phone. Open it on your Mac.")
	}
	if !json.Valid(data) {
		return fail(status, "Could not read changes on your Mac.")
	}
	return crewChatResult{ID: call.ID, Status: status, Body: data}
}

// repairDesktopCrewTwin forgets a Crew's online copy that the server says belongs to another account, so the twin
// loop pairs the Crew again for the account this Mac is signed in with (PLAT-856-509). The pairing and its file
// record are kept as .bak; the Crew's files and chats on this Mac are untouched, and nothing is sent to the old copy.
func (api *StreamingAPI) repairDesktopCrewTwin(ctx context.Context, local, pair, connection string) {
	b, err := crewroot.ReadSync(local)
	if err != nil || b == nil || b.Side != "local" || b.Editing != "local" || b.PendingAction != "" || b.PairID != pair {
		return
	}
	// A member's working copy belongs to the owner's online copy; a refusal means the server no longer takes it here.
	teamState := readCrewTeamState(local)
	if teamState.MemberOf != "" {
		log.Printf("[CREW_TEAM_LOCAL] project=%s event=member_pair_refused", local)
		return
	}
	// A Team's home is never re-paired on its own: a new copy would cut every teammate off from it (#2916). Keep the
	// pairing and wait; the server offers it again on the next ping.
	if teamState.TeamOn {
		log.Printf("[CREW_RELAY] project=%s repair_skipped reason=team_home old_pair=%s server_project=%s", local, pair, b.PeerProjectID)
		return
	}
	state, err := workflowCLIStateRoot()
	if err != nil {
		return
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	dir := filepath.Join(state, "crew-sync")
	for _, name := range []string{local + "-files.json", local + ".json"} {
		path := filepath.Join(dir, name)
		if _, e := os.Stat(path); e != nil {
			continue
		}
		if e := os.Rename(path, path+"."+stamp+".bak"); e != nil {
			log.Printf("[CREW_RELAY] project=%s could not repair twin: %v", local, e)
			return
		}
	}
	log.Printf("[CREW_RELAY] project=%s repaired twin for connection=%s old_pair=%s old_server_project=%s", local, connection, pair, b.PeerProjectID)
	// Pair it again now, on the connection it already used. If that fails, the Crew shows Offline until its owner turns
	// Reach on again.
	owner := GetDefaultUserID()
	saved, err := desktopConnectionFor(owner, connection)
	if err != nil {
		log.Printf("[CREW_RELAY] project=%s stays offline: connection %s unavailable", local, connection)
		return
	}
	_, manifest, ok := api.resolveExternalWorkspace(ctx, &UserClaims{UserID: owner, Username: owner}, local)
	if !ok {
		log.Printf("[CREW_RELAY] project=%s stays offline: Project unavailable", local)
		return
	}
	if err := api.createDesktopCrewRelayTwin(ctx, owner, saved, local, manifest.displayTitle()); err != nil {
		log.Printf("[CREW_RELAY] twin project=%s failed: %v", local, err)
	}
}
