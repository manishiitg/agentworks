package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A Team row is the grant. No cached/persisted duplicate audience is consulted.
// Every bridge operation resolves the same current rows used by discovery.
func crewTeamAdmitAddress(ctx context.Context, viewer, address string) (crewTeamReachableAgent, crewTeam, error) {
	address = strings.TrimSpace(address)
	var candidates []crewTeamReachableAgent
	if strings.HasPrefix(address, "agent:") {
		candidates = crewTeamReachableAgents(ctx, viewer)
	}
	for _, row := range candidates {
		if row.Address != address {
			continue
		}
		t, err := readCrewTeam(row.Team)
		if err != nil {
			break
		}
		// Re-read after discovery: no stale membership, rule or transport snapshot.
		for _, current := range crewTeamReachableIn(ctx, t, viewer) {
			if current.ID == row.ID && current.Address == address {
				return current, t, nil
			}
		}
	}
	// The maker's own source address (Only me and Team off included) admits only through crewTeamSourceRowAdmits.
	if row, t, ok := crewTeamAdmitOwnSource(ctx, viewer, address); ok {
		return row, t, nil
	}
	reason := "not_reachable"
	if crewTeamBindingChangedForAddress(ctx, viewer, address) {
		reason = "binding_changed"
	}
	log.Printf("[TEAM_AGENT_REACH] caller=%s event=admit outcome=refused reason=%s", viewer, reason)
	return crewTeamReachableAgent{}, crewTeam{}, agentAdmissionRefusal{err: crewTeamReachRefusal{reason: reason}}
}

func crewTeamAdmitOwnSource(ctx context.Context, viewer, address string) (crewTeamReachableAgent, crewTeam, bool) {
	if !strings.HasPrefix(address, "agent:"+shareOwnerLabel(viewer)+"/") {
		return crewTeamReachableAgent{}, crewTeam{}, false
	}
	root, err := crewroot.StateRoot()
	if err != nil {
		return crewTeamReachableAgent{}, crewTeam{}, false
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		return crewTeamReachableAgent{}, crewTeam{}, false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, err := readCrewTeam(entry.Name())
		if err != nil {
			continue
		}
		for _, row := range crewTeamOwnSourceRows(ctx, t, viewer) {
			if row.Address == address {
				log.Printf("[TEAM_AGENT_REACH] project=%s agent=%s caller=%s event=admit outcome=allowed reason=own_source audience=%s", t.ProjectID, row.ID, viewer, row.Audience)
				return row, t, true
			}
		}
	}
	return crewTeamReachableAgent{}, crewTeam{}, false
}

// crewTeamAwayGrace: a source heard from this recently is only Away; its asks wait for it and never go to a copy
// (owner, #3194: lids close and Wi-Fi drops; the real agent must not be replaced for that).
const crewTeamAwayGrace = 10 * time.Minute

// The caller's choice for an agent offline longer than crewTeamAwayGrace (#3194). Empty means "not chosen yet".
// Instead of waiting, the caller's agent may read the agent's chat itself (messages action=history); nothing on the
// server answers for an offline agent.
const crewTeamOfflineWait = "wait" // keep the ask for the real agent until it is back

// crewTeamOfflineChoiceNeeded is the answer to an ask for an agent that has been offline past the grace: nothing was
// sent, and the caller (an agent, for its person) decides.
type crewTeamOfflineChoiceNeeded struct {
	Name, Person, Address string
	Since                 time.Time
	// Readable: its chat is on the server and its person shows it to teammates (Live chat).
	Readable bool
}

func (e crewTeamOfflineChoiceNeeded) Error() string {
	who := e.Name
	if e.Person != "" {
		who = e.Person + "'s agent " + e.Name
	}
	line := fmt.Sprintf("%s has been offline for %s, so nothing was sent. Ask again with offline=\"wait\" and it answers when it is back", who, crewTeamOfflineFor(time.Since(e.Since)))
	if !e.Readable {
		return line + "."
	}
	return line + fmt.Sprintf(", or see what it is doing and why now with messages action=%s target=%s (it may not have the latest).", crewTeamChatReadAction, e.Address)
}

// writeCrewTeamOfflineChoice answers an external ask with the offline choice: the agent text in message, and for a
// screen (the Ask box) the person's line, how long, and whether its chat can be read, so it shows Wait without
// parsing text. Nothing was sent.
func writeCrewTeamOfflineChoice(w http.ResponseWriter, e crewTeamOfflineChoiceNeeded) {
	who := e.Name
	if e.Person != "" {
		who = e.Person + "'s " + e.Name
	}
	offFor := crewTeamOfflineFor(time.Since(e.Since))
	line := fmt.Sprintf("%s has been offline for %s, so your question has not been sent yet.", who, offFor)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "offline_choice", "message": e.Error(), "line": line, "offline_for": offFor, "readable": e.Readable}})
}

func crewTeamOfflineFor(d time.Duration) string {
	switch m := int(d.Minutes()); {
	case m < 120:
		return fmt.Sprintf("%d minutes", m)
	case m < 48*60:
		return fmt.Sprintf("%d hours", m/60)
	default:
		return fmt.Sprintf("%d days", m/(24*60))
	}
}

// An offline source is never replaced (#3194): a long-offline agent's ask waits only when the caller chooses wait;
// otherwise the caller is told how long it has been offline and that it can wait or read the agent's chat.
func crewTeamRouteAsk(ctx context.Context, t crewTeam, row crewTeamReachableAgent, choice string) error {
	viewer := GetUserIDFromContext(ctx)
	if row.Online {
		log.Printf("[TEAM_AGENT_REACH] project=%s agent=%s caller=%s event=ask route=source reason=source_online", t.ProjectID, row.ID, viewer)
		return nil
	}
	offFor := time.Since(row.OfflineSince).Round(time.Second)
	if offFor < crewTeamAwayGrace || choice == crewTeamOfflineWait {
		reason := "away"
		if offFor >= crewTeamAwayGrace {
			reason = "caller_wait"
		}
		log.Printf("[TEAM_AGENT_REACH] project=%s agent=%s caller=%s event=ask route=source reason=%s offline_for=%s", t.ProjectID, row.ID, viewer, reason, offFor)
		return nil
	}
	log.Printf("[TEAM_AGENT_REACH] project=%s agent=%s caller=%s event=ask outcome=choice_needed offline_for=%s readable=%t", t.ProjectID, row.ID, viewer, offFor, row.ChatReadable)
	return crewTeamOfflineChoiceNeeded{Name: row.Name, Person: row.Person, Address: row.Address, Since: row.OfflineSince, Readable: row.ChatReadable}
}

// crewTeamReachAndOwnProjectRows walks team-folders once to collect both reachable teammate agents
// and the viewer's own online-project agents (#6901). Passing a request-scoped loadTeam avoids
// re-reading team.json across directory phases.
func crewTeamReachAndOwnProjectRows(ctx context.Context, viewer string, loadTeam func(string) (crewTeam, error)) ([]crewTeamReachableAgent, []crewTeamReachableAgent) {
	reaches := []crewTeamReachableAgent{}
	own := []crewTeamReachableAgent{}
	if viewer == "" {
		return reaches, own
	}
	root, err := crewroot.StateRoot()
	if err != nil {
		return reaches, own
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		return reaches, own
	}
	askerActive := crewTeamAskerActive(viewer)
	viewerActive := crewTeamAccountActive(viewer)
	fullDecodes, headerSkipped := 0, 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// Live uncached header check first: skip allocating the large Agents map
		// for Teams where viewer can neither reach teammates nor own online-project
		// rows (#7004).
		hdr, raw, path, err := readCrewTeamHeaderRaw(entry.Name())
		if err != nil {
			continue
		}
		reachOpen := askerActive && crewTeamReachOpen(hdr, viewer)
		mayOwnProjectRow := false
		if !reachOpen && viewerActive && len(hdr.Projects) > 0 {
			saved := viewer == hdr.OwnerID || slices.ContainsFunc(hdr.People, func(p crewTeamPerson) bool { return p.UserID == viewer && !p.Invited }) || crewServerProjectBuilder(hdr.ProjectID, viewer)
			if saved {
				mayOwnProjectRow = true
			} else if project, ok := crewTeamMemberProjectID(viewer); ok && hdr.hasProject(project) {
				mayOwnProjectRow = true
			}
		}
		if !reachOpen && !mayOwnProjectRow {
			crewTeamRecordHeaderOnly.Add(1)
			headerSkipped++
			continue
		}
		var t crewTeam
		if loadTeam != nil {
			t, err = loadTeam(entry.Name())
		} else {
			t, err = decodeCrewTeamFull(entry.Name(), path, raw)
		}
		if err != nil {
			continue
		}
		fullDecodes++
		if askerActive && crewTeamReachOpen(t, viewer) {
			reaches = append(reaches, crewTeamReachableIn(ctx, t, viewer)...)
		}
		for _, row := range crewTeamOwnSourceRows(ctx, t, viewer) {
			if _, isProject := crewTeamMemberProjectID(t.Agents[row.ID].OwnerID); isProject {
				own = append(own, row)
			}
		}
	}
	logAtMostEvery("crew_team_reach_scan|"+viewer, logOnChangeRepeat, "[CREW_TEAM_READ] caller=reach_scan viewer=%s total_dirs=%d full_decodes=%d header_skipped=%d", viewer, len(entries), fullDecodes, headerSkipped)
	return reaches, own
}

// crewTeamBridgeDirectoryItemsFrom formats already-resolved reachable and own-project Team rows
// without re-scanning team-folders (#6901).
func crewTeamBridgeDirectoryItemsFrom(reaches, own []crewTeamReachableAgent) []map[string]interface{} {
	return crewTeamBridgeDirectoryItemsWithLoader(reaches, own, readCrewTeam)
}

// crewTeamBridgeDirectoryItemsWithLoader formats Team rows and attaches the agent card fields
// (features, responsibilities, teammate-facing when_others_ask) from the Team record (#7368).
func crewTeamBridgeDirectoryItemsWithLoader(reaches, own []crewTeamReachableAgent, loadTeam func(string) (crewTeam, error)) []map[string]interface{} {
	items := make([]map[string]interface{}, 0, len(reaches)+len(own))
	rows := make([]crewTeamReachableAgent, 0, len(reaches)+len(own))
	rows = append(rows, reaches...)
	rows = append(rows, own...)
	teamCache := map[string]crewTeam{}
	teamSeen := map[string]bool{}
	agentMetaFor := func(teamID, agentID string) (crewTeamAgentRule, string) {
		if loadTeam == nil || teamID == "" || agentID == "" {
			return crewTeamAgentRule{}, ""
		}
		if !teamSeen[teamID] {
			teamSeen[teamID] = true
			if loaded, err := loadTeam(teamID); err == nil {
				teamCache[teamID] = loaded
			}
		}
		t, ok := teamCache[teamID]
		if !ok {
			return crewTeamAgentRule{}, ""
		}
		registered, ok := t.Agents[agentID]
		if !ok {
			return crewTeamAgentRule{}, ""
		}
		return t.withProjectRecord(registered).Rule, strings.TrimSpace(registered.OwnerID)
	}
	for i, row := range rows {
		presence := "Offline"
		if row.Online {
			presence = "Online"
		}
		item := map[string]interface{}{"agent_name": row.Address, "name": row.Name, "purpose": row.Purpose, "examples": row.Examples, "label": row.Name, "id": row.Address, "target": row.Address, "agent_id": row.ID, "team_project_id": row.Team, "team_name": row.TeamName, "owner": row.Person, "kind": "team_agent", "type": "In-team agent", "shared": true, "place": row.Place, "terminal": row.Terminal, "online": row.Online, "presence": presence, "reach": "Ask or send through AgentBridge; replies stay in the original inbox."}
		rule, teamOwnerID := agentMetaFor(row.Team, row.ID)
		ownerID := firstNonEmptyTrimmed(row.PersonID, teamOwnerID)
		if ownerID != "" {
			item["owner_id"] = ownerID
		} else {
			logOnChange("team_row_missing_owner_id|"+row.Team+"|"+row.ID, "[AGENT_REF] event=team_row_missing_owner_id team=%s agent=%s reason=owner_id_missing", row.Team, row.ID)
		}
		if !rule.empty() {
			if rule.Features != "" {
				item["features"] = rule.Features
			}
			if rule.Responsibilities != "" {
				item["responsibilities"] = rule.Responsibilities
			}
			if rule.WhenOthersAsk != "" {
				item["when_others_ask"] = rule.WhenOthersAsk
			}
		}
		if row.ChatReadable {
			item["can_read_chat"] = true
		}
		if row.Parent != "" {
			item["parent"] = row.Parent
		}
		if len(row.Children) > 0 {
			item["children"] = row.Children
		}
		if row.Worker {
			item["worker"] = true
		}
		if len(row.Workers) > 0 {
			item["workers"] = row.Workers
		}
		if i >= len(rows)-len(own) {
			item["yours"], item["type"] = true, "Your online agent"
		}
		items = append(items, item)
	}
	return items
}

// The bridge directory consumes exactly the same reachable rows as admission.
func crewTeamBridgeDirectoryItems(ctx context.Context, viewer string) []map[string]interface{} {
	reaches, own := crewTeamReachAndOwnProjectRows(ctx, viewer, readCrewTeam)
	return crewTeamBridgeDirectoryItemsFrom(reaches, own)
}

// crewTeamOwnProjectRows is the viewer's own online-project agents across the Teams they are in.
func crewTeamOwnProjectRows(ctx context.Context, viewer string) []crewTeamReachableAgent {
	_, own := crewTeamReachAndOwnProjectRows(ctx, viewer, readCrewTeam)
	return own
}

// crewTeamDirectoryPeople lists every current human teammate (excluding the viewer and project members)
// across every Team where viewer has active Team reach (#7215). Used by /api/agent-directory so the #
// picker and #person:<user_id> admission include teammates even when they have no shared agents yet.
func crewTeamDirectoryPeople(viewer string, loadTeam func(string) (crewTeam, error)) []map[string]interface{} {
	viewer = strings.TrimSpace(viewer)
	if viewer == "" {
		return nil
	}
	if loadTeam == nil {
		loadTeam = readCrewTeam
	}
	root, err := crewroot.StateRoot()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		return nil
	}
	out := make([]map[string]interface{}, 0)
	seen := map[string]bool{}
	addPerson := func(t crewTeam, uid string) {
		uid = strings.TrimSpace(uid)
		if uid == "" || uid == viewer || !crewTeamMemberCurrent(t, uid) {
			return
		}
		if _, isProject := crewTeamMemberProjectID(uid); isProject {
			return
		}
		key := t.ProjectID + "\x00" + uid
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, map[string]interface{}{
			"user_id":         uid,
			"name":            firstNonEmptyTrimmed(shareOwnerLabel(uid), uid),
			"team_project_id": t.ProjectID,
			"team_name":       t.Name,
		})
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, err := loadTeam(entry.Name())
		if err != nil || !crewTeamReachOpen(t, viewer) {
			continue
		}
		addPerson(t, t.OwnerID)
		for _, p := range t.People {
			if p.Invited {
				continue
			}
			addPerson(t, p.UserID)
		}
	}
	return out
}

// Existing endpoint identity pins the Team row; the registry remains the only
// audience record. A renamed/rebound mailbox never inherits another row.
func crewTeamEndpointAddress(ctx context.Context, e agentMessageEndpoint) (string, error) {
	if e.NamedAgentID != "" {
		named, err := namedAgentByID(ctx, e.UserID, e.NamedAgentID)
		if err != nil {
			return "", err
		}
		return "agent:" + shareOwnerLabel(e.UserID) + "/" + named.Name, nil
	}
	if e.Kind == triggerCallerCrew && e.TeamAgentID != "" {
		if address := crewTeamAgentAddress(e.ID, e.TeamAgentID); address != "" {
			return address, nil
		}
	}
	return "", fmt.Errorf("Team endpoint unavailable")
}

func crewTeamAdmitEndpoint(ctx context.Context, viewer string, e agentMessageEndpoint) error {
	_, err := crewTeamAdmittedTeam(ctx, viewer, e)
	return err
}

// crewTeamAdmittedTeam is crewTeamAdmitEndpoint that also returns the Team that admitted the endpoint, so a Crew's reach
// can check it is that Crew's own or a linked Team (crew_reach.go).
func crewTeamAdmittedTeam(ctx context.Context, viewer string, e agentMessageEndpoint) (crewTeam, error) {
	// A stored native endpoint already pins its one Team and row. Admission
	// needs no people's tab discovery, Mac RPCs, presence or copy preparation.
	if e.NamedAgentID != "" && e.Hosted == nil {
		t, _, err := crewTeamAdmitTerminalEndpoint(ctx, viewer, e)
		return t, err
	}
	address, err := crewTeamEndpointAddress(ctx, e)
	if err != nil {
		return crewTeam{}, err
	}
	row, t, err := crewTeamAdmitAddress(ctx, viewer, address)
	if err != nil {
		return crewTeam{}, err
	}
	if row.ID != e.TeamAgentID {
		return crewTeam{}, admissionRefused("This Team agent is no longer reachable.")
	}
	registered, ok := t.Agents[row.ID]
	if !ok || crewTeamRowRunsAs(registered.OwnerID) != e.UserID {
		return crewTeam{}, admissionRefused("Team agent identity changed.")
	}
	if project, isProject := crewTeamMemberProjectID(registered.OwnerID); isProject && e.ID != project {
		return crewTeam{}, admissionRefused("Team agent identity changed.")
	}
	if e.NamedAgentID != "" {
		if registered.Terminal == nil || registered.Terminal.NamedAgentID != e.NamedAgentID {
			return crewTeam{}, admissionRefused("Terminal binding changed.")
		}
	} else {
		key := e.ChatKey
		if e.PublishedAgent != "" {
			key = e.PublishedAgent
		}
		if registered.ChatKey != key && !(crewRelayTwin(t.ProjectID) && registered.OwnerID == t.OwnerID && macSharedAgentChatKey(t.ProjectID, registered.Tab) == key) {
			return crewTeam{}, admissionRefused("Team chat binding changed.")
		}
	}
	return t, nil
}

// The same source-row audience and terminal binding used by discovery, without
// materializing unrelated app rows. No result survives this operation.
func crewTeamAdmitTerminalEndpoint(ctx context.Context, viewer string, e agentMessageEndpoint) (retTeam crewTeam, retRow crewTeamRegisteredAgent, retErr error) {
	start, reason := time.Now(), "allowed"
	defer func() {
		if ctx.Err() != nil {
			retTeam, retRow, retErr = crewTeam{}, crewTeamRegisteredAgent{}, ctx.Err()
			reason = "interrupted"
		}
		outcome := "allowed"
		if retErr != nil {
			outcome = "refused"
		}
		if errors.Is(retErr, context.Canceled) || errors.Is(retErr, context.DeadlineExceeded) {
			outcome = "interrupted"
		}
		if outcome == "refused" {
			// A sender retrying a refused terminal agent repeats this every few seconds: log the refusal when it changes.
			logOnChange("team_reach|terminal_admit|"+viewer+"|"+e.TeamAgentID, "[TEAM_AGENT_REACH] event=terminal_admit caller=%s agent=%s named_agent=%s outcome=%s reason=%s", viewer, e.TeamAgentID, e.NamedAgentID, outcome, reason)
			return
		}
		elapsedMs := time.Since(start).Milliseconds()
		if outcome == "allowed" && elapsedMs < 250 {
			logOnChange("team_reach|terminal_admit|"+viewer+"|"+e.TeamAgentID, "[TEAM_AGENT_REACH] event=terminal_admit caller=%s agent=%s named_agent=%s outcome=%s reason=%s", viewer, e.TeamAgentID, e.NamedAgentID, outcome, reason)
			return
		}
		log.Printf("[TEAM_AGENT_REACH] event=terminal_admit caller=%s agent=%s named_agent=%s outcome=%s reason=%s elapsed_ms=%d", viewer, e.TeamAgentID, e.NamedAgentID, outcome, reason, elapsedMs)
	}()
	refuse := func(why string) (crewTeam, crewTeamRegisteredAgent, error) {
		reason = why
		return crewTeam{}, crewTeamRegisteredAgent{}, agentAdmissionRefusal{err: crewTeamReachRefusal{reason: why}}
	}
	if scope := terminalCrewScanScopeFrom(ctx); scope != nil {
		scope.mu.Lock()
		scope.admissions++
		scope.mu.Unlock()
	}
	t, row, found, lookupReason, lookupScans, err := terminalCrewForNamedWithHint(ctx, e.NamedAgentID, e.TeamProjectID)
	// Skip scope-deduped scans=0 repeats of non-hit lookups so logOnChange
	// doesn't flap scans=1/scans=0 on every poll (#7140).
	if lookupScans > 0 || lookupReason == "hint_hit" || err != nil {
		logOnChange(
			"team_reach|terminal_lookup|"+viewer+"|"+e.NamedAgentID,
			"[TEAM_TERMINAL_ADMIT] event=lookup named=%s team=%s scans=%d reason=%s",
			e.NamedAgentID, t.ProjectID, lookupScans, lookupReason,
		)
	}
	if err != nil {
		if errors.Is(err, errTerminalDuplicateMembership) {
			reason = "duplicate_membership"
		} else {
			reason = "terminal_registry"
		}
		return crewTeam{}, crewTeamRegisteredAgent{}, err
	}
	if !found || row.Kind != "terminal" || row.ID != e.TeamAgentID || row.OwnerID != e.UserID || row.Terminal == nil || row.Terminal.NamedAgentID != e.NamedAgentID {
		return refuse("binding_changed")
	}
	if !crewTeamAskerActive(viewer) || !crewTeamSourceRowAdmits(t, viewer, row) {
		return refuse("not_reachable")
	}
	named, err := currentCrewTeamTerminal(ctx, t, row)
	if err != nil {
		reason = "terminal_binding"
		return crewTeam{}, crewTeamRegisteredAgent{}, err
	}
	if named.ID != e.NamedAgentID || named.UserID != e.UserID {
		return refuse("binding_changed")
	}
	return t, row, nil
}

func crewTeamConversationAdmission(ctx context.Context, c agentConversation) (bool, error) {
	return crewTeamConversationAdmissionResolve(ctx, &c, false)
}

// crewTeamConversationAdmissionResolve runs live Team admission for c and,
// when stampHints is true (called on send/reply under agentMessageMu right
// before persisting c), refreshes each admitted terminal endpoint's
// TeamProjectID locator hint so legacy and moved conversations converge to
// hint_hit without altering admission decisions (#7140).
func crewTeamConversationAdmissionResolve(ctx context.Context, c *agentConversation, stampHints bool) (bool, error) {
	if err := terminalCrewConversationFence(ctx, *c); err != nil {
		log.Printf("[TEAM_AGENT_REACH] inbox=%s event=send outcome=refused reason=crew_joined", c.ID)
		return true, err
	}
	if crewTeamAskerOf(c.Endpoints[0]) == crewTeamAskerOf(c.Endpoints[1]) {
		return false, nil
	}
	handled := false
	for i, e := range c.Endpoints {
		if e.TeamAgentID == "" {
			continue
		}
		handled = true
		t, err := crewTeamAdmittedTeam(ctx, crewTeamAskerOf(c.Endpoints[1-i]), e)
		if err != nil {
			logOnChange("team_reach|send|"+c.ID+"|"+e.TeamAgentID, "[TEAM_AGENT_REACH] caller=%s agent=%s inbox=%s event=send outcome=refused reason=%s", crewTeamAskerOf(c.Endpoints[1-i]), e.TeamAgentID, c.ID, crewTeamReachReason(err))
			return true, err
		}
		if stampHints && e.NamedAgentID != "" && e.Hosted == nil && t.ProjectID != "" {
			c.Endpoints[i].TeamProjectID = t.ProjectID
		}
	}
	return handled, nil
}

// Authority is for this already-owned mailbox only, never Crew/file tools.
func (api *StreamingAPI) externalAuthorizeConversationPeer(ctx context.Context, claims *UserClaims, c agentConversation, side int, send bool) error {
	if handled, err := crewTeamConversationAdmission(ctx, c); handled {
		if err != nil {
			return err
		}
		if side < 0 || side > 1 || claims == nil || claims.UserID != publishedAsker(c.Endpoints[side]) || !namedAgentOperationAllowed(claims, send) {
			return admissionRefused("Team mailbox unavailable.")
		}
		if token := claims.AccessToken; token != nil && token.BoundAgentID != "" && token.BoundAgentID != c.Endpoints[side].NamedAgentID {
			return admissionRefused("Team mailbox belongs to another agent.")
		}
		return nil
	}
	return api.externalAuthorizeMessagePeer(ctx, claims, c.Endpoints[1-side], send)
}

// Server-owned per-delivery instructions, kept outside the sender's message.
func crewTeamMessageInstructions(ctx context.Context, c agentConversation, m agentMessage) string {
	dest, source := c.Endpoints[1-m.From], c.Endpoints[m.From]
	asker := crewTeamAskerOf(source)
	if dest.TeamAgentID == "" || asker == dest.UserID {
		return ""
	}
	if dest.NamedAgentID != "" && dest.Hosted == nil {
		_, row, err := crewTeamAdmitTerminalEndpoint(ctx, asker, dest)
		if err != nil {
			return ""
		}
		return whenOthersAskNote(crewTeamAskerShortName(asker), crewPersonShortName(dest.UserID), row.Rule.WhenOthersAsk)
	}
	address, err := crewTeamEndpointAddress(ctx, dest)
	if err != nil {
		return ""
	}
	row, t, err := crewTeamAdmitAddress(ctx, asker, address)
	if err != nil {
		return ""
	}
	a, ok := t.Agents[row.ID]
	if !ok {
		return ""
	}
	return whenOthersAskNote(crewTeamAskerShortName(asker), crewPersonShortName(dest.UserID), a.Rule.WhenOthersAsk)
}

// Only message targets use this adapter. It grants no product/file catalog.
func crewTeamBridgeTarget(ctx context.Context, viewer, address string) (triggerTarget, error) {
	row, t, err := crewTeamAdmitAddress(ctx, viewer, address)
	if err != nil {
		return triggerTarget{}, err
	}
	a, ok := t.Agents[row.ID]
	if !ok {
		return triggerTarget{}, admissionRefused("Team agent unavailable.")
	}
	if a.Kind == "terminal" {
		named, err := currentCrewTeamTerminal(ctx, t, a)
		if err != nil {
			return triggerTarget{}, err
		}
		return triggerTarget{TeamAgentID: a.ID, TeamProjectID: t.ProjectID, NamedAgentID: named.ID, ShareOwnerUserID: a.OwnerID, Kind: triggerCallerUser, Label: a.Name}, nil
	}
	// An online project's agent runs in that project, as its main owner (#3664); a person's in the Team's own project.
	project, runsAs := crewTeamRowProject(t, a.OwnerID), crewTeamRowRunsAs(a.OwnerID)
	key := crewTeamNativeChatKey(project, a.OwnerID, crewTeamAgent{Tab: a.Tab, ChatKey: a.ChatKey})
	return triggerTarget{TeamAgentID: a.ID, Kind: triggerCallerCrew, CrewID: project, CrewProfile: crewProfileID, CrewOwner: runsAs, Path: crewProjectRootByID(project), Label: a.Name, Chat: &codeChat{OwnerID: runsAs, ID: key, Key: key, Name: a.Name}}, nil
}

// crewTeamAskTarget routes a new ask; offline is the caller's choice for a long-offline agent ("" or "wait").
func crewTeamAskTarget(ctx context.Context, viewer string, target triggerTarget, offline string) (triggerTarget, error) {
	if target.TeamAgentID == "" {
		return target, nil
	}
	offline = strings.ToLower(strings.TrimSpace(offline))
	if offline != "" && offline != crewTeamOfflineWait {
		return target, admissionRefused(`offline can only be "wait". To read the agent's chat instead, use messages action=history.`)
	}
	row, t, err := crewTeamAdmitLiveAsk(ctx, viewer, target, "ask")
	if err != nil {
		return target, err
	}
	askCtx := context.WithValue(ctx, UserContextKey, &UserClaims{UserID: viewer})
	return target, crewTeamRouteAsk(askCtx, t, row, offline)
}

// crewTeamAdmitLiveAsk admits a new message that wakes a teammate's Team agent (ask, queue or send): the same Team row an
// ask uses, plus its purpose line. A target that is not a Team agent passes unchanged.
func crewTeamAdmitLiveAsk(ctx context.Context, viewer string, target triggerTarget, kind string) (crewTeamReachableAgent, crewTeam, error) {
	if target.TeamAgentID == "" {
		return crewTeamReachableAgent{}, crewTeam{}, nil
	}
	address, err := crewTeamEndpointAddress(ctx, targetMessageEndpoint(viewer, target))
	if err != nil {
		return crewTeamReachableAgent{}, crewTeam{}, err
	}
	row, t, err := crewTeamAdmitAddress(ctx, viewer, address)
	if err != nil {
		return crewTeamReachableAgent{}, crewTeam{}, err
	}
	return row, t, crewTeamLiveAskRefusal(t, row, viewer, kind)
}

// crewTeamLiveAskRefusal refuses a live ask (ask, queue, btw: waking a teammate's agent to work) to a Team agent with no
// purpose line (owner, 12 Dec, #7509). The agent stays listed and readable; the refusal names its person to ask instead.
// The caller's own agents are never refused here.
func crewTeamLiveAskRefusal(t crewTeam, row crewTeamReachableAgent, viewer, kind string) error {
	registered, ok := t.Agents[row.ID]
	if !ok {
		return nil
	}
	owner := firstNonEmptyTrimmed(crewTeamProjectMaker(registered.OwnerID), registered.OwnerID)
	if owner == viewer || !crewTeamAgentNeedsPurpose(firstNonEmptyTrimmed(row.Purpose, t.withProjectRecord(registered).Purpose)) {
		return nil
	}
	log.Printf("[TEAM_AGENT_REACH] project=%s agent=%s caller=%s event=%s outcome=refused reason=no_purpose", t.ProjectID, row.ID, viewer, kind)
	return agentAdmissionRefusal{err: crewTeamNoPurposeError{line: crewTeamNoPurposeLine(owner)}}
}

// crewTeamNoPurposeError is a live ask refused because the agent has no purpose line; a screen gets code no_purpose.
type crewTeamNoPurposeError struct{ line string }

func (e crewTeamNoPurposeError) Error() string { return e.line }

// crewTeamNoPurposeLine is the plain way out of a refused live ask to an agent with no purpose line.
func crewTeamNoPurposeLine(owner string) string {
	person := firstNonEmptyTrimmed(crewPersonShortName(owner), "its person")
	return fmt.Sprintf("This agent has no purpose line yet, so it can't be asked. Ask %s instead (#%s). You can still read its chat (messages action=%s).", person, person, crewTeamChatReadAction)
}

// Team asks reuse the publication mechanism (into the agent's one chat, #3469), but
// current In-team admission (not general Crew sharing) selects the native agent.
func crewTeamSharedChat(ctx context.Context, viewer, project, key string) (*codeChat, bool) {
	teams := crewTeamsJoinedBy(project) // an online project's agents, through the Teams it joined (#3664)
	if t, err := readCrewTeam(project); err == nil {
		teams = append([]crewTeam{t}, teams...)
	}
	for _, t := range teams {
		for _, row := range crewTeamReachableIn(ctx, t, viewer) {
			a, ok := t.Agents[row.ID]
			if !ok || a.Kind == "terminal" || crewTeamRowProject(t, a.OwnerID) != project {
				continue
			}
			native := crewTeamNativeChatKey(project, a.OwnerID, crewTeamAgent{Tab: a.Tab, ChatKey: a.ChatKey})
			if native != key {
				continue
			}
			session := ""
			for _, p := range teamAgentsByPerson(ctx, t, viewer) {
				for _, agent := range p.Agents {
					if agent.ID == a.ID {
						session = agent.sessionID
					}
				}
			}
			return &codeChat{OwnerID: crewTeamRowRunsAs(a.OwnerID), ID: key, Key: key, Name: a.Name, Purpose: a.Purpose, SessionID: session}, true
		}
	}
	return nil, false
}

type crewTeamReachRefusal struct{ reason string }

func (e crewTeamReachRefusal) Error() string {
	if e.reason == "crew_joined" {
		return "This agent works inside a project now; only that project's people can reach it. Leave the project to use its network sharing."
	}
	return "This agent is not shared with you now, or its attached session changed. Refresh the agent list."
}
func crewTeamReachReason(err error) string {
	var refused crewTeamReachRefusal
	if errors.As(err, &refused) {
		return refused.reason
	}
	return "current_audience_or_binding"
}

// This classifies a refusal only; it never grants access. A current teammate
// must not bypass a rebound terminal binding through a broader Discovery share.
func crewTeamBindingChangedForAddress(ctx context.Context, viewer, address string) bool {
	if !strings.HasPrefix(address, "agent:") || !crewTeamAccountActive(viewer) {
		return false
	}
	root, err := crewroot.StateRoot()
	if err != nil {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(root, "team-folders"))
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, err := readCrewTeam(entry.Name())
		if err != nil {
			continue
		}
		for _, a := range t.Agents {
			if a.Kind != "terminal" || a.Terminal == nil || !crewTeamReachRow(t, viewer, a) {
				continue
			}
			named, err := namedAgentByID(ctx, a.OwnerID, a.Terminal.NamedAgentID)
			if err != nil || address != "agent:"+shareOwnerLabel(a.OwnerID)+"/"+named.Name {
				continue
			}
			if _, err = currentCrewTeamTerminal(ctx, t, a); err != nil {
				return true
			}
		}
	}
	return false
}
