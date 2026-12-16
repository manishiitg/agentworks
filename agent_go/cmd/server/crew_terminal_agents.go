package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/mux"
)

type crewOwnTerminalAgent struct {
	Activity string `json:"activity"`
	// Pair (who works in this chat: only_me, chosen or whole_team) and Share (the Team can ask it), the server's own
	// state for the left-menu icons (#8197); no other flag stands in for them.
	Audience     string `json:"audience"`
	Shared       bool   `json:"shared,omitempty"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	// App is "desktop" for a Claude Code chat in the Claude desktop app; empty means a terminal (#3371).
	App      string `json:"app,omitempty"`
	Address  string `json:"address"`
	Online   bool   `json:"online"`
	Presence string `json:"presence"`
}

// Separate projection, not a fake writable app chat. Only this person's joined
// rows are present; merely attached sessions remain in the network directory.
func (api *StreamingAPI) handleCrewOwnTerminalAgents(w http.ResponseWriter, r *http.Request) {
	if !websiteDeviceClaims(GetUserFromContext(r.Context())) {
		project := mux.Vars(r)["project"]
		logOnChange("terminal_refused|"+project+"|account_mismatch", "[CREW_TEAM] project=%s event=terminal_agents_refused reason=account_mismatch", project)
		externalErrorWithReason(w, 403, "terminal_forbidden", "account_mismatch", "Open your own project in AgentWorks.")
		return
	}
	t, claims, ok := crewTeamForTab(w, r, false)
	if !ok {
		return
	}
	probeNow := time.Now()
	out := []crewOwnTerminalAgent{}
	staleByIndex := []bool{}
	var ownTerminals []crewTeamRegisteredAgent
	for _, a := range t.Agents {
		if a.OwnerID == claims.UserID && a.Kind == "terminal" {
			ownTerminals = append(ownTerminals, a)
		}
	}
	termLookup := &crewTeamTerminalLookup{}
	termLookup.preloadForTerminals(r.Context(), ownTerminals)
	for _, a := range ownTerminals {
		named, err := currentCrewTeamTerminalWithLookup(r.Context(), t, a, func() (string, bool) { return crewMacPairForTeam(a.OwnerID, t) }, termLookup)
		if err != nil {
			continue
		}
		providerName := "Claude Code"
		provider := "claude-code"
		if a.Terminal.Provider == "codex" {
			providerName = "Codex"
			provider = "codex-cli"
		}
		row := crewOwnTerminalAgent{Audience: crewTeamAudienceOnlyMe, ID: a.ID, Name: firstNonEmptyTrimmed(named.Label, named.Name), Provider: provider, ProviderName: providerName, Address: "agent:" + named.Name}
		if t.On {
			shown := t.withProjectRecord(a)
			row.Audience, row.Shared = shown.audience(), shown.Shared
		}
		if named.Attachment != nil && named.Attachment.ClientApp == "desktop" {
			row.App = "desktop"
		}
		if IsLocalMode() && generatedClaudeRow(row) && legacyClaudeAlias(row.Name, a.ChatKey) {
			logHiddenClaudeAlias(t.ProjectID, row.ID)
			continue
		}
		online := namedAgentOnline(named)
		presence := "Offline"
		if online {
			presence = "online"
		}

		row.Online, row.Presence = online, presence
		// Pre-check menu staleness (>3h without a turn, #6242): stale offline rows are
		// always shown Offline below, so probing their Mac for 3s only discards the result (#6902).
		_, isStale := crewOwnTerminalMenuStale(named, "Offline", probeNow)
		out = append(out, row)
		staleByIndex = append(staleByIndex, !online && isStale)
	}
	// One short deadline for every non-stale offline row together, not N sequential Mac waits.
	// Skip Mac probes completely when the owner's Mac has no live relay socket or is in per-person
	// backoff (#6375/#6902); timeouts feed back into the shared per-person backoff.
	probeStart := time.Now()
	localMode := IsLocalMode()
	hasSocket := localMode || crewMacOwnerHasSocket(claims.UserID)
	backedOff := !localMode && crewMacTabsBackedOff(claims.UserID, probeNow)
	toProbe, skippedStale, skippedOffline, skippedBackoff := planCrewTerminalMacProbes(out, staleByIndex, localMode, hasSocket, backedOff)
	var probeTimeouts atomic.Int32
	if len(toProbe) > 0 {
		statusCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		var checks sync.WaitGroup
		for _, i := range toProbe {
			a := t.Agents[out[i].ID]
			checks.Add(1)
			go func(i int, a crewTeamRegisteredAgent) {
				defer checks.Done()
				payload, _ := json.Marshal(map[string]string{"provider": a.Terminal.Provider, "session": a.ChatKey, "attachment": a.Terminal.AttachmentID, "agent": a.Terminal.NamedAgentID})
				result := api.readCrewTerminalMac(statusCtx, t.ProjectID, a, crewChatCall{Operation: "native_terminal_status", Args: payload})
				if result.Status == 503 && statusCtx.Err() != nil {
					probeTimeouts.Add(1)
					return
				}
				var state struct {
					Online bool `json:"online"`
					Closed bool `json:"terminal_closed"`
				}
				if result.Status == 200 && json.Unmarshal(result.Body, &state) == nil {
					out[i].Online = state.Online
					if state.Online {
						out[i].Presence = "online"
					} else if state.Closed {
						out[i].Presence = "Terminal closed"
					}
				}
			}(i, a)
		}
		checks.Wait()
		if !localMode {
			if probeTimeouts.Load() > 0 {
				noteCrewMacTabsFailure(claims.UserID, t.ProjectID, "terminal_status_timeout")
			} else {
				clearCrewMacTabsBackoff(claims.UserID, t.ProjectID)
			}
		}
	}
	probeMS := time.Since(probeStart).Milliseconds()
	timeouts := int(probeTimeouts.Load())
	if probeMS >= 500 || timeouts > 0 {
		log.Printf("[TERMINAL_AGENTS] event=probe_summary project=%s total=%d probed=%d skipped_stale=%d skipped_backoff=%d skipped_offline=%d timeouts=%d ms=%d",
			t.ProjectID, len(out), len(toProbe), skippedStale, skippedBackoff, skippedOffline, timeouts, probeMS)
	} else if len(out) > 0 {
		logOnChange("terminal_probe|"+t.ProjectID+"|"+claims.UserID,
			"[TERMINAL_AGENTS] event=probe_summary project=%s total=%d probed=%d skipped_stale=%d skipped_backoff=%d skipped_offline=%d timeouts=%d ms=0",
			t.ProjectID, len(out), len(toProbe), skippedStale, skippedBackoff, skippedOffline, timeouts)
	}
	// Re-read after metadata I/O; leaving or revoking membership cannot leave rows.
	current, err := terminalCrewAdmission(t.ProjectID, claims.UserID)
	if err != nil {
		owner := ownerOfCrewProjectID(t.ProjectID)
		if crewTeamAccountActive(owner) && (crewServerProjectBuilder(t.ProjectID, claims.UserID) || crewServerOnlineTeamMember(t.ProjectID, claims.UserID)) {
			latest, readErr := readCrewTeam(t.ProjectID)
			if os.IsNotExist(readErr) && owner != "" {
				latest, readErr = crewTeam{ProjectID: t.ProjectID, OwnerID: owner, People: []crewTeamPerson{}}, nil
			}
			if readErr == nil {
				if latest.OwnerID != owner && owner != "" {
					latest.OwnerID = owner
				}
				current, err = latest, nil
			}
		}
	}
	if err != nil {
		latest, readErr := readCrewTeamOrNew(t.ProjectID, claims.UserID)
		reason := crewTeamTabRefusalReason(readErr, ownerOfCrewProjectID(t.ProjectID), latest)
		logOnChange("terminal_refused|"+t.ProjectID+"|"+claims.UserID+"|"+reason, "[CREW_TEAM] project=%s event=terminal_agents_refused user=%s reason=%s", t.ProjectID, claims.UserID, reason)
		externalErrorWithReason(w, 403, "terminal_forbidden", reason, "This project is no longer available.")
		return
	}
	// Only keys feed the existing pending-message projection; no bodies or
	// other person's activity are returned by this owner-only endpoint.
	waitPeople := []crewTeamAgentsPerson{{UserID: claims.UserID}}
	for _, a := range current.Agents {
		if current.On && a.pairedWithWholeTeam() && a.OwnerID == claims.UserID {
			waitPeople[0].Agents = append(waitPeople[0].Agents, crewTeamAgent{ChatKey: a.ChatKey, InTeam: true})
		}
	}
	waits := crewTeamMessageWaitStarts(r.Context(), current.ProjectID, waitPeople)
	counts := map[string]int{}
	rows := out[:0]
	now := time.Now()
	// Fresh request-scoped lookup after probes so any post-probe reattach or
	// revocation is read live, while still batching SQLite lookups across rows.
	postLookup := &crewTeamTerminalLookup{}
	postTerminals := make([]crewTeamRegisteredAgent, 0, len(out))
	for _, item := range out {
		if a, ok := current.Agents[item.ID]; ok && a.OwnerID == claims.UserID {
			postTerminals = append(postTerminals, a)
		}
	}
	postLookup.preloadForTerminals(r.Context(), postTerminals)
	for _, item := range out {
		a, ok := current.Agents[item.ID]
		if !ok || a.OwnerID != claims.UserID {
			continue
		}
		if named, err := currentCrewTeamTerminalWithLookup(r.Context(), current, a, func() (string, bool) { return crewMacPairForTeam(a.OwnerID, current) }, postLookup); err == nil {
			_, waiting := waits[a.ChatKey]
			label, _ := crewTeamTerminalState(named, nil, waiting && a.pairedWithWholeTeam(), "", true)
			// Menu only (#6242): a chat whose host app stays open is still listed Offline after 3 hours without a turn.
			last, stale := crewOwnTerminalMenuStale(named, label, now)
			if stale {
				item.Online, item.Presence, label = false, "Offline", "Offline"
				logOnChangeEvery("menu_stale|"+current.ProjectID+"|"+a.ID, logOnChangeSteady, "[TEAM_TERMINAL_AGENT] project=%s agent=%s event=menu_offline_stale last_turn=%s", current.ProjectID, a.ID, last.UTC().Format(time.RFC3339))
			} else {
				// A turn brings it back; logged once on that change (the turn time itself is not a change).
				logOnChangeEvery("menu_stale|"+current.ProjectID+"|"+a.ID, logOnChangeSteady, "[TEAM_TERMINAL_AGENT] project=%s agent=%s event=menu_listed", current.ProjectID, a.ID)
			}
			item.Activity = label
			counts[label]++
			rows = append(rows, item)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	logOnChange("menu|"+current.ProjectID+"|"+claims.UserID, "[TEAM_TERMINAL_AGENT] project=%s actor=%s outcome=menu_state rows=%d working=%d waiting=%d idle=%d offline=%d", current.ProjectID, claims.UserID, len(rows), counts["Working"], counts["Waiting for you"], counts["Idle"], counts["Offline"])
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, map[string]any{"agents": rows})
}

const crewOwnTerminalMenuStaleAfter = 3 * time.Hour

func crewMacOwnerHasSocket(owner string) bool {
	crewMacSockets.Lock()
	defer crewMacSockets.Unlock()
	for _, s := range crewMacSockets.byDevice {
		if s.owner == owner {
			return true
		}
	}
	return false
}

// planCrewTerminalMacProbes decides which offline terminal rows should be probed on the owner's Mac (#6902).
// Online rows, stale (>3h) rows, and rows whose owner has no Mac relay socket or is in per-person backoff are skipped.
func planCrewTerminalMacProbes(out []crewOwnTerminalAgent, stale []bool, localMode, hasSocket, backedOff bool) (toProbe []int, skippedStale, skippedOffline, skippedBackoff int) {
	for i := range out {
		if out[i].Online {
			continue
		}
		if i < len(stale) && stale[i] {
			skippedStale++
			continue
		}
		if !localMode && !hasSocket {
			skippedOffline++
			continue
		}
		if !localMode && backedOff {
			skippedBackoff++
			continue
		}
		toProbe = append(toProbe, i)
	}
	return toProbe, skippedStale, skippedOffline, skippedBackoff
}

// crewOwnTerminalMenuStale applies the owner's left-menu rule (#6242): a Claude Code or Codex chat with no turn in the
// last 3 hours (owner, 9 Dec; was 24 hours) is listed Offline, because its host program (a desktop app left open) keeps the attachment alive. The
// last turn is the attachment's last reported activity (busy or the Stop hook's idle, else any reported state), else
// when its name was created; with neither the chat stays as it is. Working and a waiting message stay listed. Team
// rows, sharing and the attachment are not changed.
func crewOwnTerminalMenuStale(named namedMessageAgent, label string, now time.Time) (time.Time, bool) {
	var last time.Time
	if named.Attachment != nil {
		last = named.Attachment.ActivityAt
	}
	if last.IsZero() {
		last = named.CreatedAt
	}
	if last.IsZero() || label == "Working" || label == crewTeamWaitingLabel("", true) {
		return last, false
	}
	return last, now.Sub(last) > crewOwnTerminalMenuStaleAfter
}

// A thin website adapter to the normal AgentBridge mailbox. No terminal input,
// second Team transport or model-selected sender/recipient identity.
func (api *StreamingAPI) handleCrewOwnTerminalAsk(w http.ResponseWriter, r *http.Request) {
	if !websiteDeviceClaims(GetUserFromContext(r.Context())) {
		externalError(w, 403, "terminal_forbidden", "Open your own terminal agent in AgentWorks.")
		return
	}
	t, claims, ok := crewTeamForTab(w, r, false)
	if !ok {
		return
	}
	a, ok := t.Agents[mux.Vars(r)["agent"]]
	if !ok || a.Kind != "terminal" || a.OwnerID != claims.UserID {
		externalError(w, 403, "terminal_forbidden", "This terminal session is not yours.")
		return
	}
	if _, err := currentCrewTeamTerminal(r.Context(), t, a); err != nil {
		externalError(w, 403, "terminal_forbidden", "This exact session's attachment changed.")
		return
	}
	var in struct {
		Message    string `json:"message"`
		Inbox      string `json:"inbox_id"`
		Submission string `json:"submission_id"`
		After      int    `json:"after"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		externalError(w, 400, "invalid_arguments", "Send a message or its original inbox.")
		return
	}
	caller := externalCrewCaller(claims)
	caller.Label = crewPersonShortName(claims.UserID)
	// Reading an inbox is still scoped to this person and this exact named target.
	if in.Inbox != "" {
		c, side, found, err := callerAgentMailboxConversation(r.Context(), in.Inbox, claims.UserID, caller)
		if err != nil || !found || side < 0 || side > 1 || c.Endpoints[1-side].UserID != claims.UserID || c.Endpoints[1-side].NamedAgentID != a.Terminal.NamedAgentID {
			externalError(w, 403, "terminal_forbidden", "This inbox does not belong to this terminal conversation.")
			return
		}
	}
	var out map[string]interface{}
	var err error
	if strings.TrimSpace(in.Message) != "" {
		out, err = api.sendAgentMessage(r.Context(), claims.UserID, caller, triggerTarget{Kind: triggerCallerUser, NamedAgentID: a.Terminal.NamedAgentID, Label: a.Name}, in.Message, in.Inbox, in.Submission)
	} else if in.Inbox != "" {
		out, err = api.readAgentMessages(r.Context(), claims.UserID, caller, in.Inbox, in.After, 30, 0)
	} else {
		externalError(w, 400, "invalid_arguments", "Write a question first.")
		return
	}
	if err != nil {
		externalError(w, 403, "terminal_message_refused", err.Error())
		return
	}
	log.Printf("[TEAM_TERMINAL_AGENT] project=%s agent=%s outcome=owner_mailbox", t.ProjectID, a.ID)
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, out)
}
