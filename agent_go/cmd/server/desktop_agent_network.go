package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// Stable across title changes and login renewal; different chats/devices never
// silently compete for an address. The directory carries the readable label.
func desktopAppAgentName(device, conversation string) string {
	sum := sha256.Sum256([]byte(device + "\x00" + conversation))
	return fmt.Sprintf("app-%x", sum[:16])
}

type desktopAppAgentRegistration struct {
	Name       string `json:"agent_name"`
	ID         string `json:"agent_id"`
	Attachment string `json:"attachment_id"`
}

func registerDesktopAppAgent(ctx context.Context, owner string, connection desktopConnection, record ProductConversationRecord) (desktopAppAgentRegistration, error) {
	var out desktopAppAgentRegistration
	device := desktopMachineID()
	if device == "" || record.ConversationID == "" {
		return out, fmt.Errorf("this app chat has no stable identity")
	}
	// Every caller resolved this exact record from the app's current owned
	// open-tab inventory; never infer this from a device heartbeat or activity.
	info := agentRuntimeInfo{ChatOpen: true}
	if record.runtimeInfo != nil {
		info = *record.runtimeInfo
		info.ChatOpen = true
	}
	record.runtimeInfo = &info
	args := map[string]any{"action": "register", "agent_name": desktopAppAgentName(device, record.ConversationID), "device_id": device, "device_name": desktopMachineDisplayName(), "conversation_id": record.ConversationID, "label": record.Title, "purpose": cleanAgentPurpose(record.Description), "chat_open": true, "runtime_info": record.runtimeInfo}
	if record.agentExamples != nil {
		args["examples"] = record.agentExamples
	}

	if record.runtimeInfo != nil {
		info := *record.runtimeInfo
		// This assertion belongs to the registration envelope. Older servers
		// accept extra envelope fields but reject unknown runtime_info keys,
		// so a Mac-first rollout must not put it inside that strict payload.
		info.ChatOpen = false
		if binding, err := crewroot.ReadSync(record.ResourceID); err == nil && binding != nil && binding.Side == "local" && binding.ConnectionID == connection.ID {
			info.TeamProject = binding.PeerProjectID
		}
		args["runtime_info"] = &info
	}
	err := crewTeamRemoteJSON(ctx, owner, connection, http.MethodPost, "/api/external/v1/agents/app", args, &out)
	if err == nil && (out.ID == "" || out.Name != args["agent_name"] || out.Attachment == "") {
		err = fmt.Errorf("the server did not register this app chat")
	}
	return out, err
}

const (
	desktopAgentNetworkFreshTTL       = 15 * time.Second
	desktopAgentNetworkStaleTTL       = 5 * time.Minute
	desktopAgentNetworkStaleErrTTL    = 5 * time.Minute
	desktopAgentNetworkFailBackoff    = 30 * time.Second
	desktopAgentNetworkMaxFailBackoff = 5 * time.Minute
	desktopAgentNetworkTimeout        = 4 * time.Second
	desktopAgentNetworkSlowLogMS      = 200
)

func desktopAgentNetworkBackoffForFailures(failures int) time.Duration {
	if failures <= 1 {
		return desktopAgentNetworkFailBackoff
	}
	d := desktopAgentNetworkFailBackoff
	for i := 1; i < failures && d < desktopAgentNetworkMaxFailBackoff; i++ {
		d *= 2
	}
	if d > desktopAgentNetworkMaxFailBackoff {
		return desktopAgentNetworkMaxFailBackoff
	}
	return d
}

// desktopAgentNetworkConnSkipReason returns a non-empty reason when a remote
// agent-directory fetch must return immediately without dialing: unready SSH
// tunnel (not online / no active socket without an online relay), relay server
// cooldown, or connection unreachable cooldown (#7049).
func desktopAgentNetworkConnSkipReason(owner string, connection desktopConnection) (reason, state string) {
	if connection.Kind == desktopConnectionKindSSH {
		if srvConn, _, useRelay := resolveRemoteMachineRelay(owner, connection); useRelay {
			if desktopProxyInCooldown(srvConn.ID) {
				return "relay_cooldown", "relay"
			}
		} else {
			st, _ := sshTunnels.Status(connection.ID)
			if st == "" {
				st = "offline"
			}
			if sshTunnels.ActiveSocket(connection.ID) == "" || st != "online" {
				return "tunnel_not_ready", st
			}
		}
	}
	if desktopProxyInCooldown(connection.ID) {
		return "cooldown", ""
	}
	return "", ""
}

func desktopAgentNetworkFetchReason(ctxErr, err error) string {
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(ctxErr, context.Canceled) || errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, errSSHConnectionNotReady):
		return "tunnel_not_ready"
	default:
		return "request_failed"
	}
}

func desktopHasRemoteConnections(owner string) bool {
	if !IsLocalMode() {
		return false
	}
	connections, err := readDesktopConnections(owner)
	return err != nil || len(connections) > 0
}

type desktopAgentNetworkCacheEntry struct {
	owner      string
	connID     string
	rows       []map[string]interface{}
	teamPeople []map[string]interface{}
	freshUntil time.Time
	staleUntil time.Time
	errUntil   time.Time
}

var desktopAgentNetworkCache = struct {
	sync.Mutex
	entries    map[string]desktopAgentNetworkCacheEntry
	failUntil  map[string]time.Time
	failCount  map[string]int
	gen        map[string]uint64
	refreshing map[string]bool
	flight     singleflight.Group
}{
	entries:    map[string]desktopAgentNetworkCacheEntry{},
	failUntil:  map[string]time.Time{},
	failCount:  map[string]int{},
	gen:        map[string]uint64{},
	refreshing: map[string]bool{},
}

func invalidateDesktopAgentNetworkCache(owner, connID string) {
	desktopAgentNetworkCache.Lock()
	defer desktopAgentNetworkCache.Unlock()
	for k, e := range desktopAgentNetworkCache.entries {
		if (owner == "" || e.owner == owner) && (connID == "" || e.connID == connID) {
			delete(desktopAgentNetworkCache.entries, k)
		}
	}
	matchKey := func(k string) bool {
		parts := strings.SplitN(k, "\x00", 3)
		if len(parts) < 2 {
			return owner == "" && connID == ""
		}
		return (owner == "" || parts[0] == owner) && (connID == "" || parts[1] == connID)
	}
	for k := range desktopAgentNetworkCache.failUntil {
		if matchKey(k) {
			delete(desktopAgentNetworkCache.failUntil, k)
		}
	}
	for k := range desktopAgentNetworkCache.failCount {
		if matchKey(k) {
			delete(desktopAgentNetworkCache.failCount, k)
		}
	}
	if owner != "" && connID != "" {
		desktopAgentNetworkCache.gen[owner+"\x00"+connID]++
	} else {
		for k := range desktopAgentNetworkCache.gen {
			if (owner == "" || strings.HasPrefix(k, owner+"\x00")) && (connID == "" || strings.HasSuffix(k, "\x00"+connID)) {
				desktopAgentNetworkCache.gen[k]++
			}
		}
		if connID != "" {
			desktopAgentNetworkCache.gen["*\x00"+connID]++
		}
	}
}

// markDesktopAgentNetworkCacheStale expires freshness for matching cached
// network directory entries without deleting their rows or wiping failure
// backoff (#7608). Used on team.changed so the next read serves immediately
// (SWR) and refreshes asynchronously instead of blocking on WAN/SSH latency.
func markDesktopAgentNetworkCacheStale(owner, connID string) {
	desktopAgentNetworkCache.Lock()
	defer desktopAgentNetworkCache.Unlock()
	for k, e := range desktopAgentNetworkCache.entries {
		if (owner == "" || e.owner == owner) && (connID == "" || e.connID == connID) {
			e.freshUntil = time.Time{}
			desktopAgentNetworkCache.entries[k] = e
		}
	}
}

func resetDesktopAgentNetworkCacheForTest() {
	desktopAgentNetworkCache.Lock()
	desktopAgentNetworkCache.entries = map[string]desktopAgentNetworkCacheEntry{}
	desktopAgentNetworkCache.failUntil = map[string]time.Time{}
	desktopAgentNetworkCache.failCount = map[string]int{}
	desktopAgentNetworkCache.gen = map[string]uint64{}
	desktopAgentNetworkCache.refreshing = map[string]bool{}
	desktopAgentNetworkCache.Unlock()
}

func cloneNetworkAgentRows(rows []map[string]interface{}) []map[string]interface{} {
	if len(rows) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, len(rows))
	for i, row := range rows {
		cp := make(map[string]interface{}, len(row))
		for k, v := range row {
			cp[k] = v
		}
		out[i] = cp
	}
	return out
}

func fetchDesktopAgentNetworkRowsForConnection(ctx context.Context, owner string, connection desktopConnection) ([]map[string]interface{}, error) {
	rows, _, err := fetchDesktopAgentNetworkDataForConnection(ctx, owner, connection)
	return rows, err
}

func fetchDesktopAgentNetworkDataForConnection(ctx context.Context, owner string, connection desktopConnection) ([]map[string]interface{}, []map[string]interface{}, error) {
	if skipReason, skipState := desktopAgentNetworkConnSkipReason(owner, connection); skipReason != "" {
		logOnChange("agent_dir_remote_cd|"+connection.ID, "[AGENT_DIRECTORY] event=remote_fetch_skipped conn=%s reason=%s state=%s failures=0 has_fallback=false", connection.ID, skipReason, skipState)
		return nil, nil, errSSHConnectionNotReady
	}
	var directory struct {
		Agents     []map[string]interface{} `json:"agents"`
		TeamPeople []map[string]interface{} `json:"team_people"`
	}
	start := time.Now()
	read, done := context.WithTimeout(ctx, desktopAgentNetworkTimeout)
	// #6845: scope=local prevents an SSH machine from fanning back out to its own
	// remote connections (double-hop); network_rows=1 omits crew/function rows this
	// caller discards anyway. Older servers safely ignore network_rows=1.
	err := crewTeamRemoteJSON(read, owner, connection, http.MethodGet, "/api/agent-directory?view=message&scope=local&network_rows=1", nil, &directory)
	readErr := read.Err()
	done()
	elapsedMS := time.Since(start).Milliseconds()
	if err != nil {
		log.Printf("[AGENT_DIRECTORY] event=remote_fetch conn=%s ms=%d rows=0 reason=%s", connection.ID, elapsedMS, desktopAgentNetworkFetchReason(readErr, err))
		return nil, nil, err
	}
	rows := make([]map[string]interface{}, 0, len(directory.Agents))
	thisMac := desktopMachineID()
	ownMacCopies := 0
	for _, row := range directory.Agents {
		target, _ := row["target"].(string)
		if target == "" {
			target, _ = row["id"].(string)
		}
		if !strings.HasPrefix(target, "agent:") || (row["agent_id"] == nil && row["scope"] != "everyone") {
			continue
		}
		// This Mac registers its own app chats on the server; the local
		// directory already lists them, so the server copy would show twice.
		if thisMac != "" && row["yours"] == true && stringField(row["device_id"]) == thisMac {
			ownMacCopies++
			continue
		}
		cp := make(map[string]interface{}, len(row)+2)
		for key, value := range row {
			cp[key] = value
		}
		if stringField(cp["kind"]) == "team_agent" && strings.TrimSpace(stringField(cp["owner_id"])) == "" {
			logOnChange("net_team_missing_owner_id|"+connection.ID+"|"+stringField(cp["agent_id"]), "[AGENT_REF] event=network_team_row_missing_owner_id conn=%s agent=%s reason=owner_id_missing", connection.ID, stringField(cp["agent_id"]))
		}
		address := "network:" + connection.ID + ":" + target
		networkLabel := connection.Server
		if connection.Kind == desktopConnectionKindSSH {
			networkLabel = sshConnectionDisplayName(connection)
		}
		cp["id"], cp["target"], cp["network"] = address, address, networkLabel
		cp["connection_id"] = connection.ID
		if connection.Kind != "" {
			cp["connection_kind"] = connection.Kind
		}
		cp["reach"] = "messages action=send(target=<this exact id>, message=…); read replies using the returned inbox_id"
		rows = append(rows, cp)
	}
	if ownMacCopies > 0 {
		logOnChange("net_own_mac_copies|"+connection.ID, "[AGENT_DIRECTORY] event=remote_own_device_rows_dropped conn=%s device=%s count=%d reason=same_device", connection.ID, thisMac, ownMacCopies)
	}
	teamPeople := make([]map[string]interface{}, 0, len(directory.TeamPeople))
	for _, person := range directory.TeamPeople {
		uid := strings.TrimSpace(stringField(person["user_id"]))
		if uid == "" {
			continue
		}
		cp := make(map[string]interface{}, len(person)+1)
		for key, value := range person {
			cp[key] = value
		}
		cp["connection_id"] = connection.ID
		teamPeople = append(teamPeople, cp)
	}
	if elapsedMS >= desktopAgentNetworkSlowLogMS {
		log.Printf("[AGENT_DIRECTORY] event=remote_fetch conn=%s ms=%d rows=%d reason=slow", connection.ID, elapsedMS, len(rows))
	}
	return rows, teamPeople, nil
}

func desktopAgentNetworkRowsForConnection(ctx context.Context, owner string, connection desktopConnection) ([]map[string]interface{}, bool) {
	rows, _, ok := desktopAgentNetworkDataForConnection(ctx, owner, connection)
	return rows, ok
}

func desktopAgentNetworkDataForConnection(ctx context.Context, owner string, connection desktopConnection) ([]map[string]interface{}, []map[string]interface{}, bool) {
	rows, people, ok, _ := desktopAgentNetworkDataForConnectionWithMode(ctx, owner, connection)
	return rows, people, ok
}

func desktopAgentNetworkDataForConnectionWithMode(ctx context.Context, owner string, connection desktopConnection) ([]map[string]interface{}, []map[string]interface{}, bool, string) {
	cacheKey := strings.Join([]string{owner, connection.ID, connection.Server, connection.User.ID}, "\x00")
	scopeKey := owner + "\x00" + connection.ID
	wildKey := "*\x00" + connection.ID
	now := time.Now()

	desktopAgentNetworkCache.Lock()
	entry, found := desktopAgentNetworkCache.entries[cacheKey]
	if found && now.Before(entry.freshUntil) {
		rows := cloneNetworkAgentRows(entry.rows)
		people := cloneNetworkAgentRows(entry.teamPeople)
		desktopAgentNetworkCache.Unlock()
		return rows, people, true, "fresh"
	}
	desktopAgentNetworkCache.Unlock()

	// Check tunnel readiness and unreachable proxy cooldown outside the cache lock (#7049).
	connSkipReason, connSkipState := desktopAgentNetworkConnSkipReason(owner, connection)

	desktopAgentNetworkCache.Lock()
	entry, found = desktopAgentNetworkCache.entries[cacheKey]
	if found && now.Before(entry.freshUntil) {
		rows := cloneNetworkAgentRows(entry.rows)
		people := cloneNetworkAgentRows(entry.teamPeople)
		desktopAgentNetworkCache.Unlock()
		return rows, people, true, "fresh"
	}
	inFailBackoff := now.Before(desktopAgentNetworkCache.failUntil[cacheKey])
	failures := desktopAgentNetworkCache.failCount[cacheKey]
	if found && now.Before(entry.staleUntil) {
		rows := cloneNetworkAgentRows(entry.rows)
		people := cloneNetworkAgentRows(entry.teamPeople)
		shouldRefresh := !desktopAgentNetworkCache.refreshing[cacheKey] && connSkipReason == "" && !inFailBackoff
		if shouldRefresh {
			desktopAgentNetworkCache.refreshing[cacheKey] = true
		}
		startGen := desktopAgentNetworkCache.gen[scopeKey]
		wildGen := desktopAgentNetworkCache.gen[wildKey]
		desktopAgentNetworkCache.Unlock()
		if !shouldRefresh && (connSkipReason != "" || inFailBackoff) {
			skipReason := connSkipReason
			if skipReason == "" {
				skipReason = "backoff"
			}
			logOnChange("agent_dir_remote_cd|"+connection.ID, "[AGENT_DIRECTORY] event=remote_fetch_skipped conn=%s reason=%s state=%s failures=%d has_fallback=true", connection.ID, skipReason, connSkipState, failures)
		}
		if shouldRefresh {
			go func() {
				defer func() {
					desktopAgentNetworkCache.Lock()
					delete(desktopAgentNetworkCache.refreshing, cacheKey)
					desktopAgentNetworkCache.Unlock()
				}()
				fetched, fetchedPeople, err := fetchDesktopAgentNetworkDataForConnection(context.Background(), owner, connection)
				storeNow := time.Now()
				desktopAgentNetworkCache.Lock()
				if desktopAgentNetworkCache.gen[scopeKey] == startGen && desktopAgentNetworkCache.gen[wildKey] == wildGen {
					if err != nil {
						nextFailures := desktopAgentNetworkCache.failCount[cacheKey] + 1
						desktopAgentNetworkCache.failCount[cacheKey] = nextFailures
						desktopAgentNetworkCache.failUntil[cacheKey] = storeNow.Add(desktopAgentNetworkBackoffForFailures(nextFailures))
					} else {
						desktopAgentNetworkCache.entries[cacheKey] = desktopAgentNetworkCacheEntry{
							owner:      owner,
							connID:     connection.ID,
							rows:       cloneNetworkAgentRows(fetched),
							teamPeople: cloneNetworkAgentRows(fetchedPeople),
							freshUntil: storeNow.Add(desktopAgentNetworkFreshTTL),
							staleUntil: storeNow.Add(desktopAgentNetworkStaleTTL),
							errUntil:   storeNow.Add(desktopAgentNetworkStaleErrTTL),
						}
						delete(desktopAgentNetworkCache.failUntil, cacheKey)
						delete(desktopAgentNetworkCache.failCount, cacheKey)
					}
				}
				desktopAgentNetworkCache.Unlock()
			}()
		}
		return rows, people, true, "swr"
	}
	hasErrFallback := found && now.Before(entry.errUntil)
	fallbackRows := []map[string]interface{}(nil)
	fallbackPeople := []map[string]interface{}(nil)
	if hasErrFallback {
		fallbackRows = cloneNetworkAgentRows(entry.rows)
		fallbackPeople = cloneNetworkAgentRows(entry.teamPeople)
	}
	desktopAgentNetworkCache.Unlock()

	skipReason := connSkipReason
	if skipReason == "" && inFailBackoff {
		skipReason = "backoff"
	}
	if skipReason != "" {
		logOnChange("agent_dir_remote_cd|"+connection.ID, "[AGENT_DIRECTORY] event=remote_fetch_skipped conn=%s reason=%s state=%s failures=%d has_fallback=%t", connection.ID, skipReason, connSkipState, failures, hasErrFallback)
		if hasErrFallback {
			return fallbackRows, fallbackPeople, true, "skip"
		}
		return nil, nil, false, "skip"
	}

	type fetchOutcome struct {
		rows       []map[string]interface{}
		teamPeople []map[string]interface{}
		err        error
	}
	ch := desktopAgentNetworkCache.flight.DoChan(cacheKey, func() (any, error) {
		desktopAgentNetworkCache.Lock()
		startGen := desktopAgentNetworkCache.gen[scopeKey]
		wildGen := desktopAgentNetworkCache.gen[wildKey]
		desktopAgentNetworkCache.Unlock()
		fetched, fetchedPeople, err := fetchDesktopAgentNetworkDataForConnection(context.WithoutCancel(ctx), owner, connection)
		storeNow := time.Now()
		desktopAgentNetworkCache.Lock()
		if desktopAgentNetworkCache.gen[scopeKey] == startGen && desktopAgentNetworkCache.gen[wildKey] == wildGen {
			if err == nil {
				desktopAgentNetworkCache.entries[cacheKey] = desktopAgentNetworkCacheEntry{
					owner:      owner,
					connID:     connection.ID,
					rows:       cloneNetworkAgentRows(fetched),
					teamPeople: cloneNetworkAgentRows(fetchedPeople),
					freshUntil: storeNow.Add(desktopAgentNetworkFreshTTL),
					staleUntil: storeNow.Add(desktopAgentNetworkStaleTTL),
					errUntil:   storeNow.Add(desktopAgentNetworkStaleErrTTL),
				}
				delete(desktopAgentNetworkCache.failUntil, cacheKey)
				delete(desktopAgentNetworkCache.failCount, cacheKey)
			} else {
				nextFailures := desktopAgentNetworkCache.failCount[cacheKey] + 1
				desktopAgentNetworkCache.failCount[cacheKey] = nextFailures
				desktopAgentNetworkCache.failUntil[cacheKey] = storeNow.Add(desktopAgentNetworkBackoffForFailures(nextFailures))
			}
		}
		desktopAgentNetworkCache.Unlock()
		return fetchOutcome{rows: fetched, teamPeople: fetchedPeople, err: err}, nil
	})
	select {
	case res := <-ch:
		out := res.Val.(fetchOutcome)
		if out.err != nil {
			if hasErrFallback {
				return fallbackRows, fallbackPeople, true, "sync"
			}
			return nil, nil, false, "sync"
		}
		return cloneNetworkAgentRows(out.rows), cloneNetworkAgentRows(out.teamPeople), true, "sync"
	case <-ctx.Done():
		if hasErrFallback {
			return fallbackRows, fallbackPeople, true, "sync"
		}
		return nil, nil, false, "sync"
	}
}

// All saved sign-ins are independent networks. Address qualification preserves
// the exact connection; neither Crew pairing nor a name chooses an account.
func desktopAgentNetworkRows(ctx context.Context, owner string) ([]map[string]interface{}, string) {
	rows, _, note := desktopAgentNetworkData(ctx, owner)
	return rows, note
}

func desktopAgentNetworkData(ctx context.Context, owner string) ([]map[string]interface{}, []map[string]interface{}, string) {
	if !IsLocalMode() {
		return nil, nil, ""
	}
	connections, err := readDesktopConnections(owner)
	if err != nil {
		return nil, nil, "Your saved network connections are unavailable."
	}
	if len(connections) == 0 {
		return []map[string]interface{}{}, []map[string]interface{}{}, ""
	}
	started := time.Now()
	type connResult struct {
		rows       []map[string]interface{}
		teamPeople []map[string]interface{}
		ok         bool
		mode       string
	}
	results := make([]connResult, len(connections))
	if len(connections) == 1 {
		results[0].rows, results[0].teamPeople, results[0].ok, results[0].mode = desktopAgentNetworkDataForConnectionWithMode(ctx, owner, connections[0])
	} else {
		var wg sync.WaitGroup
		for i, connection := range connections {
			wg.Add(1)
			go func(idx int, conn desktopConnection) {
				defer wg.Done()
				results[idx].rows, results[idx].teamPeople, results[idx].ok, results[idx].mode = desktopAgentNetworkDataForConnectionWithMode(ctx, owner, conn)
			}(i, connection)
		}
		wg.Wait()
	}
	rows := []map[string]interface{}{}
	teamPeople := []map[string]interface{}{}
	note := ""
	freshCnt, swrCnt, syncCnt, skipCnt := 0, 0, 0, 0
	for _, res := range results {
		switch res.mode {
		case "fresh":
			freshCnt++
		case "swr":
			swrCnt++
		case "sync":
			syncCnt++
		case "skip":
			skipCnt++
		}
		if !res.ok {
			note = "Some network agents could not be loaded. Try again."
			continue
		}
		rows = append(rows, res.rows...)
		teamPeople = append(teamPeople, res.teamPeople...)
	}
	elapsedMS := time.Since(started).Milliseconds()
	if elapsedMS >= desktopAgentNetworkSlowLogMS {
		log.Printf("[AGENT_DIRECTORY] event=remote_dir conns=%d fresh=%d swr=%d sync=%d skip=%d ms=%d reason=slow", len(connections), freshCnt, swrCnt, syncCnt, skipCnt, elapsedMS)
	} else {
		logOnChange("agent_dir_remote_mode|"+owner, "[AGENT_DIRECTORY] event=remote_dir conns=%d fresh=%d swr=%d sync=%d skip=%d", len(connections), freshCnt, swrCnt, syncCnt, skipCnt)
	}
	return rows, teamPeople, note
}

func (api *StreamingAPI) desktopAgentNetworkMessage(ctx context.Context, owner string, caller triggerLinkCaller, raw string, in desktopAgentNetworkRequest) (map[string]any, error) {
	connectionID, address, ok := splitDesktopAgentNetworkAddress(raw)
	if !IsLocalMode() || !ok || caller.Chat == nil {
		return nil, fmt.Errorf("use an agent address from your network directory")
	}
	restricted := false
	if in.serverRefresh {
		// No turn is running: the server reads the state of requests it delivered to this chat, as its owner.
		if !in.Read || !strings.HasPrefix(address, "inbox-") {
			return nil, fmt.Errorf("a server refresh only reads a delivered request's conversation")
		}
	} else {
		// A shared Run turn must not borrow the owner's saved login. The local
		// current chat, not an agent-supplied agent_name, selects the named sender.
		source := api.agentMessageCallerRole(callerMessageEndpoint(owner, caller))
		if source.FunctionCallID != "" {
			return nil, fmt.Errorf("this turn cannot use the person's AgentBridge login")
		}
		api.lastQueryMu.RLock()
		prior, known := api.lastQueryRequests[caller.Chat.SessionID]
		api.lastQueryMu.RUnlock()
		restricted = !known || source.Mode != "builder" || source.Guest != "" || desktopAppTurnRestricted(prior, owner)
		if restricted && in.History != nil {
			log.Printf("[AGENTBRIDGE] event=network_send outcome=refused session=%s reason=restricted_turn_history known=%t mode=%s guest=%q shared_sender=%q other_person=%t asked_by=%q",
				caller.Chat.SessionID, known, source.Mode, source.Guest, prior.SharedAgentSender, prior.AgentMessageFromOtherPerson, prior.AskedBy)
			return nil, fmt.Errorf("another person's request can't read your teammates' chats; ask in your own chat")
		}
		if restricted && strings.HasPrefix(address, "inbox-") && (prior.appAgentReplyTo == "" || prior.appAgentReplyTo != raw) {
			log.Printf("[AGENTBRIDGE] event=network_send outcome=refused session=%s reason=restricted_turn_inbox_mismatch known=%t mode=%s guest=%q shared_sender=%q other_person=%t asked_by=%q reply_to=%q target=%q",
				caller.Chat.SessionID, known, source.Mode, source.Guest, prior.SharedAgentSender, prior.AgentMessageFromOtherPerson, prior.AskedBy, prior.appAgentReplyTo, raw)
			return nil, fmt.Errorf("another person's request may only reply in its admitted AgentBridge conversation")
		}
	}
	// A person is never an agent row, so asking one of this Crew's own Team's people skips the agent-list
	// check; the Team server admits the asker and the person (#2853).
	if !in.Read && !in.serverRefresh && !strings.HasPrefix(address, "inbox-") && !ownTeamPersonAsk(caller, connectionID, address) {
		if err := api.requireNetworkReach(ctx, owner, caller, raw); err != nil {
			return nil, err
		}
	}
	connection, err := desktopConnectionFor(owner, connectionID)
	if err != nil {
		return nil, err
	}
	// Sender admission is fresh, just like recipient admission. The display
	// snapshot must not keep a removed/replaced chat eligible to send.
	records, err := desktopAppAgentRecords(ctx, owner)
	if err != nil {
		return nil, err
	}
	var exact *ProductConversationRecord
	for _, record := range records {
		if record.SessionID == caller.Chat.SessionID && record.ConversationKey == caller.Chat.Key {
			copy := record
			exact = &copy
			break
		}
	}
	if exact == nil {
		return nil, fmt.Errorf("this chat is no longer an open tab of your project, so it can't send messages; send from an open tab instead")
	}
	if metadata, err := api.desktopAppAgentRecords(ctx, owner); err == nil {
		if current, ok := metadata[exact.ConversationID]; ok && current.SessionID == exact.SessionID {
			exact.runtimeInfo = current.runtimeInfo
		}
	}
	registration, err := registerDesktopAppAgent(ctx, owner, connection, *exact)
	if err != nil {
		return nil, err
	}
	args := map[string]any{"action": in.messageAction(address), "agent_name": registration.Name, "attachment_id": registration.Attachment, "message": in.Message, "submission_id": in.SubmissionID, "status": in.Status, "automatic_for": in.AutomaticFor, "expects_reply": in.ExpectsReply, "non_owner_turn": restricted}
	if strings.HasPrefix(address, "inbox-") {
		args["inbox_id"] = address
	} else {
		args["target"] = address
		args["public_only"] = restricted // server-derived turn provenance, never a tool argument
	}
	for k, v := range in.TaskArgs {
		args[k] = v
	}
	if in.ProgressTask != "" {
		args["action"] = "task_stalled"
		args["message_id"] = in.ProgressTask
	}
	if in.Read {
		args["action"], args["after"], args["limit"] = "read", in.After, in.Limit
	}
	if in.History != nil {
		// Numbering a large chat the first time takes the server tens of seconds; the usual 20 s wait gave up on it (#4839).
		ctx = context.WithValue(ctx, crewTeamTransportKey{}, http.DefaultTransport)
		args["action"] = crewTeamChatReadAction
		for k, v := range in.History {
			args[k] = v
		}
	}
	if in.Btw != nil {
		// A teammate BTW side-check runs a read-only turn and waits up to teammateBtwRelayTimeout (#7215).
		ctx = context.WithValue(ctx, crewTeamTransportKey{}, http.DefaultTransport)
		args["action"] = crewTeamBtwAction
		for k, v := range in.Btw {
			args[k] = v
		}
	}
	out := map[string]any{}
	if err := crewTeamRemoteJSON(ctx, owner, connection, http.MethodPost, "/api/external/v1/agents/app", args, &out); err != nil {
		return nil, err
	}
	qualifyDesktopAgentReplyAddresses(out, connectionID)
	return out, nil
}

// A published agent's visitor may receive a reply, but cannot use the owner's
// saved login to reach that owner's private agents. JSON cannot set the fence.
func desktopAppTurnMayAddress(prior QueryRequest, address string) bool {
	if !desktopAppTurnRestricted(prior, "") {
		return true
	}
	return prior.appAgentReplyTo != "" && prior.appAgentReplyTo == address
}

func desktopAppTurnRestricted(prior QueryRequest, owner string) bool {
	return strings.TrimSpace(prior.SharedAgentSender) != "" || prior.AgentMessageFromOtherPerson || prior.PinRunMode || prior.CrewGuestCaller != "" || prior.BotPlatform != "" || (prior.AskedBy != "" && prior.AskedBy != owner)
}

func publicAgentDirectoryOnly(out map[string]interface{}) {
	rows, _ := out["agents"].([]map[string]interface{})
	kept := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		if row["published"] == true || row["scope"] == "everyone" {
			for _, field := range []string{"group_names", "crew_name", "current_task", "last_messages", "owner_status"} {
				delete(row, field)
			}
			kept = append(kept, row)
		}
	}
	out["agents"] = kept
	out["notice"] = "This turn can use agents with Discovery on and reply to its original sender; your private agents are unavailable."
}

// ownTeamPersonAsk: address is "person:<name>" on the Team server the calling chat's own Crew is joined to.
func ownTeamPersonAsk(caller triggerLinkCaller, connectionID, address string) bool {
	if _, person := agentTeamTarget(address); !person {
		return false
	}
	project := agentCallerCrewProject(caller)
	if project == "" {
		return false
	}
	b, err := crewroot.ReadSync(project)
	return err == nil && b != nil && b.Side == "local" && b.ConnectionID != "" && b.ConnectionID == connectionID
}
