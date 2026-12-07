package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Person, multi-person, and entire-team Catch me up (#5110):
// Builds one viewer-admitted brief for 1 person, a chosen subset (e.g. 3 people),
// or the entire Team over "day" (24h) or "week" (7d). Strictly obeys Team
// admission: Only-me teammate agents are excluded; Agent-only agents contribute
// metadata (work_context + overlaps) only, never chat text. Works offline.

type crewTeamCatchUpAgent struct {
	ID            string               `json:"id"`
	Name          string               `json:"name"`
	Activity      string               `json:"activity,omitempty"`
	Doing         string               `json:"doing,omitempty"`
	Online        bool                 `json:"online,omitempty"`
	Place         string               `json:"place,omitempty"`
	ChatShare     string               `json:"chat_share,omitempty"`
	Readable      bool                 `json:"readable,omitempty"`
	Address       string               `json:"address,omitempty"`
	LastMessage   string               `json:"last_message,omitempty"`
	LastMessageAt string               `json:"last_message_at,omitempty"`
	WorkContext   *crewTeamWorkContext `json:"work_context,omitempty"`
	Overlaps      []crewTeamOverlap    `json:"overlaps,omitempty"`
}

type crewTeamCatchUpPerson struct {
	UserID    string                 `json:"user_id"`
	Name      string                 `json:"name"`
	You       bool                   `json:"you,omitempty"`
	Online    bool                   `json:"online,omitempty"`
	MetaOnly  bool                   `json:"meta_only,omitempty"`
	Quiet     bool                   `json:"quiet,omitempty"`
	Agents    []crewTeamCatchUpAgent `json:"agents,omitempty"`
	Chats     []crewTeamOverviewChat `json:"chats,omitempty"`
	Decisions []crewTeamOverviewItem `json:"decisions,omitempty"`
}

type crewTeamCatchUpOwnAgent struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Tab     string `json:"tab,omitempty"`
	Busy    bool   `json:"busy,omitempty"`
	Online  bool   `json:"online,omitempty"`
	// lastWorkedAt picks among idle agents: the most recently used one is the likeliest to take a message.
	lastWorkedAt time.Time
}

type crewTeamCatchUpBrief struct {
	ProjectID   string                    `json:"project_id"`
	TeamName    string                    `json:"team_name"`
	Period      string                    `json:"period"` // "day" or "week"
	Label       string                    `json:"label"`  // "today" or "last 7 days"
	ScopeLabel  string                    `json:"scope_label"`
	GeneratedAt string                    `json:"generated_at"`
	TotalPeople int                       `json:"total_people"`
	ActiveCount int                       `json:"active_count"`
	People      []crewTeamCatchUpPerson   `json:"people"`
	OwnAgents   []crewTeamCatchUpOwnAgent `json:"own_agents,omitempty"`
	Prompt      string                    `json:"prompt"`
}

// GET /api/crew-teams/{project}/catch-up?ack=1
// POST /api/crew-teams/{project}/catch-up {action, period, users, writer, refresh}
func (api *StreamingAPI) handleCrewTeamCatchUp(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, false) {
		log.Printf("[TEAM_CATCH_UP] project=%s event=refused reason=forbidden", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this Team from your own AgentWorks account.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamReachOpen(t, claims.UserID) {
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s event=refused reason=not_member", project, claims.UserID)
		externalError(w, http.StatusNotFound, "team_not_found", "This Team isn't open to you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	people := teamAgentsByPerson(r.Context(), t, claims.UserID)

	if r.Method == http.MethodGet {
		ack := r.URL.Query().Get("ack") == "1" || strings.EqualFold(r.URL.Query().Get("ack"), "true")
		view := api.buildCrewTeamCatchUpView(r.Context(), t, people, claims.UserID, ack)
		externalJSON(w, view)
		return
	}

	var req crewTeamCatchUpRequest
	if r.Body != nil {
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 32<<10))
		if rerr != nil {
			externalError(w, http.StatusBadRequest, "invalid_request", "Could not read Catch me up request.")
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				externalError(w, http.StatusBadRequest, "invalid_request", "Invalid Catch me up request body.")
				return
			}
		}
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "start"
	}
	if action == "chat_catch_up" {
		cw := &crewTeamChatCompactWriter{ResponseWriter: w}
		defer cw.flush()
		w = cw
	}

	switch action {
	case "cancel":
		api.crewTeamCatchUpCancelActive(r.Context(), claims, project)
		view := api.buildCrewTeamCatchUpView(r.Context(), t, people, claims.UserID, false)
		externalJSON(w, view)
		return

	case "mark_seen":
		view := api.buildCrewTeamCatchUpView(r.Context(), t, people, claims.UserID, true)
		externalJSON(w, view)
		return

	case "set_writer":
		want := strings.TrimSpace(req.Writer)
		own := crewTeamCatchUpOwnAgentsOf(t, people, claims.UserID)
		picked, _ := crewTeamCatchUpPickWriter(own, want, "")
		if picked == nil {
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s event=refused reason=invalid_writer", project, claims.UserID)
			externalError(w, http.StatusBadRequest, "invalid_writer", "Choose one of your own shared agents in this Team.")
			return
		}
		_, _ = updateCrewTeamCatchUpViewer(project, claims.UserID, func(st *crewTeamCatchUpViewerState) bool {
			st.PreferredWriter = picked.Address
			return true
		})
		log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s event=writer_saved writer=%s", project, claims.UserID, picked.ID)
		view := api.buildCrewTeamCatchUpView(r.Context(), t, people, claims.UserID, false)
		externalJSON(w, view)
		return

	case "start", "chat_catch_up":
		period := crewTeamCatchUpNormalizePeriod(req.Period)
		if action == "chat_catch_up" {
			cur := readCrewTeamCatchUpViewer(project, claims.UserID)
			if cur.Run != nil && crewTeamCatchUpSameScope(cur.Run, period, req.Users) {
				if cur.Run.Status == "reading" || cur.Run.Status == "writing" {
					view := api.buildCrewTeamCatchUpView(r.Context(), t, people, claims.UserID, false)
					view.Next = "Catch me up is still running (" + cur.Run.Status + "). Call team_sync action=catch_up again in a few seconds for the finished summary."
					externalJSON(w, view)
					return
				}
				if !req.Refresh && cur.Run.Status == "done" {
					// A finished summary the viewer has not read yet is always returned first. Live 2 Dec: the
					// "call again to read the finished summary" call saw agents active while the summary was being
					// written, started a new run and replaced the unread 3 KB summary with a near-empty one.
					unread := !cur.Run.MarkMoved && len(cur.Run.Users) == 0 // person-scoped runs never move the mark
					view := api.buildCrewTeamCatchUpView(r.Context(), t, people, claims.UserID, true)
					if unread || period != "since_last" || view.NewAgentsCount == 0 {
						log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s run=%s event=summary_returned unread=%t new_agents=%d", project, claims.UserID, cur.Run.ID, unread, view.NewAgentsCount)
						externalJSON(w, view)
						return
					}
				}
			}
		}
		if claims.AccessToken != nil && !namedAgentOperationAllowed(claims, true) {
			log.Printf("[TEAM_CATCH_UP] project=%s viewer=%s event=refused reason=insufficient_scope", project, claims.UserID)
			externalError(w, http.StatusForbidden, "insufficient_scope", "This connection cannot send messages to your agent.")
			return
		}
		ready := api.startCrewTeamCatchUpRun(r.Context(), claims, t, people, req)
		wait := 400 * time.Millisecond
		if action == "chat_catch_up" {
			wait = 3 * time.Second
		}
		select {
		case <-ready:
		case <-time.After(wait):
		case <-r.Context().Done():
		}
		ack := action == "chat_catch_up"
		view := api.buildCrewTeamCatchUpView(r.Context(), t, people, claims.UserID, ack)
		if action == "chat_catch_up" && view.Run != nil {
			switch view.Run.Status {
			case "reading", "writing":
				view.Next = "Catch me up is " + view.Run.Status + " with " + firstNonEmptyTrimmed(view.Run.WriterName, "your agent") + ". Call team_sync action=catch_up again in a few seconds to read the finished summary."
			case "nothing_new":
				view.Next = "Nothing new in this window; no agent turn was spent. Pass period=day or period=week to look further back."
			case "refused":
				view.Next = "Share one of your own agents in Team > Agents so the server can write Catch me up summaries automatically."
			}
		}
		externalJSON(w, view)
		return

	default:
		externalError(w, http.StatusBadRequest, "invalid_action", "action must be start, cancel, mark_seen, set_writer, or chat_catch_up")
	}
}

func crewTeamCatchUpOf(ctx context.Context, t crewTeam, people []crewTeamAgentsPerson, viewer, rawPeriod string, requested []string) crewTeamCatchUpBrief {
	period, label, _ := crewTeamOverviewWindow(rawPeriod)
	reachRows := crewTeamReachableFrom(ctx, t, viewer, people)
	live := crewTeamLiveFrom(ctx, t, people, viewer, reachRows)
	overview := crewTeamOverviewOf(ctx, t, live, viewer, period, true)

	reachByID := map[string]crewTeamReachableAgent{}
	for _, r := range reachRows {
		reachByID[r.ID] = r
	}
	liveByOwner := map[string][]crewTeamLiveAgent{}
	for _, list := range [][]crewTeamLiveAgent{live.Agents, live.Idle} {
		for _, row := range list {
			liveByOwner[row.OwnerID] = append(liveByOwner[row.OwnerID], row)
		}
	}
	presenceByOwner := map[string]bool{}
	for _, p := range live.People {
		presenceByOwner[p.UserID] = p.Online
	}
	chatsByOwner := map[string][]crewTeamOverviewChat{}
	for _, c := range overview.Chats {
		chatsByOwner[c.ownerID] = append(chatsByOwner[c.ownerID], c)
	}
	decisionsByOwner := map[string][]crewTeamOverviewItem{}
	for _, d := range overview.Decisions {
		decisionsByOwner[d.UserID] = append(decisionsByOwner[d.UserID], d)
	}

	// Build viewer's own admitted sender agents for Quick answer synthesis.
	ownAgents := []crewTeamCatchUpOwnAgent{}
	for _, p := range people {
		if p.UserID != viewer {
			continue
		}
		for _, a := range p.Agents {
			if a.Address != "" && a.InTeam {
				ownAgents = append(ownAgents, crewTeamCatchUpOwnAgent{ID: a.ID, Name: a.Name, Address: a.Address})
			}
		}
	}

	// Collect all admitted human members of this Team (owner + active joined people).
	labels := crewTeamPersonLabels(t)
	for _, p := range people {
		if p.UserID != "" && strings.TrimSpace(p.Name) != "" && labels[p.UserID] == "" {
			labels[p.UserID] = strings.TrimSpace(p.Name)
		}
	}
	allMemberIDs := make([]string, 0, len(t.People)+1)
	seenMember := map[string]bool{}
	addMember := func(uid string) {
		if uid == "" || seenMember[uid] {
			return
		}
		seenMember[uid] = true
		allMemberIDs = append(allMemberIDs, uid)
	}
	addMember(t.OwnerID)
	for _, p := range t.People {
		if !p.Invited {
			addMember(p.UserID)
		}
	}

	// Filter to requested user IDs or names (strictly restricted to admitted members).
	selectedIDs := allMemberIDs
	if len(requested) > 0 {
		matched := []string{}
		seenSel := map[string]bool{}
		for _, req := range requested {
			reqLower := strings.ToLower(strings.TrimSpace(req))
			if reqLower == "" {
				continue
			}
			for _, uid := range allMemberIDs {
				if seenSel[uid] {
					continue
				}
				name := strings.ToLower(firstNonEmptyTrimmed(labels[uid], shareOwnerLabel(uid)))
				if strings.EqualFold(uid, req) || name == reqLower || (len(reqLower) >= 2 && strings.HasPrefix(name, reqLower)) {
					seenSel[uid] = true
					matched = append(matched, uid)
				}
			}
		}
		selectedIDs = matched
	}

	outPeople := make([]crewTeamCatchUpPerson, 0, len(selectedIDs))
	activeCount := 0
	for _, uid := range selectedIDs {
		own := uid == viewer || crewTeamProjectOwnedBy(t, uid, viewer) // own online agents too (#6102)
		displayName := firstNonEmptyTrimmed(labels[uid], shareOwnerLabel(uid))
		liveAgents := liveByOwner[uid]
		agents := make([]crewTeamCatchUpAgent, 0, len(liveAgents))
		hasReadableAgent := false
		hasActiveMetadata := false
		for _, row := range liveAgents {
			rRow, hasReach := reachByID[row.ID]
			chatShare := ""
			address := ""
			if hasReach {
				chatShare = rRow.ChatShare
				address = rRow.Address
			} else if reg, ok := t.Agents[row.ID]; ok {
				chatShare = reg.Rule.ChatShare
				address = crewTeamAgentAddressIn(t, reg.ID)
			}
			readable := own || (hasReach && (rRow.ChatReadable || crewChatShareReadable(chatShare)))
			if readable {
				hasReadableAgent = true
			}
			lastMsg := ""
			lastAt := ""
			if readable {
				lastMsg = row.LastMessage
				lastAt = row.LastMessageAt
			}
			if row.Activity == "running" || row.Activity == "waiting" || row.WorkContext != nil || len(row.Overlaps) > 0 || lastMsg != "" || row.Doing != "" {
				hasActiveMetadata = true
			}
			agents = append(agents, crewTeamCatchUpAgent{
				ID:            row.ID,
				Name:          row.Name,
				Activity:      row.Activity,
				Doing:         row.Doing,
				Online:        row.Online,
				Place:         row.Place,
				ChatShare:     chatShare,
				Readable:      readable,
				Address:       address,
				LastMessage:   lastMsg,
				LastMessageAt: lastAt,
				WorkContext:   row.WorkContext,
				Overlaps:      row.Overlaps,
			})
		}
		sort.Slice(agents, func(i, j int) bool {
			wi := agents[i].Activity == "running" || agents[i].Activity == "waiting"
			wj := agents[j].Activity == "running" || agents[j].Activity == "waiting"
			if wi != wj {
				return wi
			}
			if (agents[i].WorkContext != nil) != (agents[j].WorkContext != nil) {
				return agents[i].WorkContext != nil
			}
			return agents[i].Name < agents[j].Name
		})

		chats := chatsByOwner[uid]
		if len(chats) > 10 {
			chats = chats[:10]
		}
		decisions := decisionsByOwner[uid]
		if len(decisions) > 10 {
			decisions = decisions[:10]
		}

		quiet := !hasActiveMetadata && len(chats) == 0 && len(decisions) == 0
		metaOnly := !own && !hasReadableAgent && len(chats) == 0 && hasActiveMetadata
		if !quiet {
			activeCount++
		}
		outPeople = append(outPeople, crewTeamCatchUpPerson{
			UserID:    uid,
			Name:      displayName,
			You:       own,
			Online:    presenceByOwner[uid],
			MetaOnly:  metaOnly,
			Quiet:     quiet,
			Agents:    agents,
			Chats:     chats,
			Decisions: decisions,
		})
	}

	// Active people first, then alphabetical.
	sort.Slice(outPeople, func(i, j int) bool {
		if outPeople[i].Quiet != outPeople[j].Quiet {
			return !outPeople[i].Quiet
		}
		if outPeople[i].You != outPeople[j].You {
			return !outPeople[i].You
		}
		return outPeople[i].Name < outPeople[j].Name
	})

	scopeLabel := formatCatchUpScopeLabel(outPeople, len(allMemberIDs), len(requested) == 0)
	brief := crewTeamCatchUpBrief{
		ProjectID:   t.ProjectID,
		TeamName:    firstNonEmptyTrimmed(t.Name, "Team"),
		Period:      period,
		Label:       label,
		ScopeLabel:  scopeLabel,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		TotalPeople: len(allMemberIDs),
		ActiveCount: activeCount,
		People:      outPeople,
		OwnAgents:   ownAgents,
	}
	brief.Prompt = buildCatchUpPrompt(brief)
	return brief
}

func formatCatchUpScopeLabel(people []crewTeamCatchUpPerson, total int, allRequested bool) string {
	if len(people) == 0 {
		return "No matching teammates"
	}
	if allRequested || len(people) == total {
		return fmt.Sprintf("Entire team (%d %s)", len(people), pluralWord(len(people), "person", "people"))
	}
	if len(people) == 1 {
		return people[0].Name
	}
	names := make([]string, 0, min(len(people), 3))
	for i := 0; i < len(people) && i < 3; i++ {
		first := strings.Fields(people[i].Name)
		if len(first) > 0 {
			names = append(names, first[0])
		}
	}
	suffix := strings.Join(names, ", ")
	if len(people) > 3 {
		suffix += fmt.Sprintf(" +%d", len(people)-3)
	}
	return fmt.Sprintf("%d people (%s)", len(people), suffix)
}

func pluralWord(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

func buildCatchUpPrompt(brief crewTeamCatchUpBrief) string {
	sinceArg := "24h"
	if brief.Period == "week" {
		sinceArg = "7d"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Catch me up on %s in Team %q for %s (%s).\n", brief.ScopeLabel, brief.TeamName, brief.Label, sinceArg)
	b.WriteString("Use the verified Team data below. Do NOT send any message or ask to any teammate's agent.\n")
	b.WriteString("If a readable teammate agent has active work needing more detail, you may silently read its recent requests using messages action=history with target=<address>, requests=true, since=")
	b.WriteString(sinceArg)
	b.WriteString(" (at most 3 quick reads). Follow any owner_guidance a read returns.\n\n")
	if len(brief.People) > 1 {
		b.WriteString("Format concisely in Markdown:\n")
		b.WriteString("1. **Cross-person rollup** (2-3 short bullets: shipped, active overlaps/blockers, key decisions)\n")
		b.WriteString("2. **Per person** (one short heading per active person with bullets for Shipped, In flight, Blocked/overlap, Decisions — omit empty bullets)\n")
		b.WriteString("3. One closing line listing anyone with no shared activity in this period.\n\n")
	} else {
		b.WriteString("Format concisely in Markdown with short bullets for **Shipped**, **In flight**, **Blocked / overlaps**, and **Decisions** (omit empty sections).\n\n")
	}

	b.WriteString("Verified Team snapshot:\n")
	for _, p := range brief.People {
		status := "offline"
		if p.Online {
			status = "online"
		}
		if p.Quiet {
			fmt.Fprintf(&b, "- %s (%s): no shared activity in %s.\n", p.Name, status, brief.Label)
			continue
		}
		metaTag := ""
		if p.MetaOnly {
			metaTag = ", metadata-only (private chat)"
		}
		fmt.Fprintf(&b, "\n### %s (%s%s)\n", p.Name, status, metaTag)
		for _, a := range p.Agents {
			parts := []string{}
			if a.Activity != "" {
				parts = append(parts, a.Activity)
			}
			if a.Doing != "" {
				parts = append(parts, "doing: "+a.Doing)
			}
			if a.WorkContext != nil {
				wcParts := []string{}
				if a.WorkContext.Repo != "" {
					wcParts = append(wcParts, a.WorkContext.Repo)
				}
				if a.WorkContext.Branch != "" {
					wcParts = append(wcParts, "branch "+a.WorkContext.Branch)
				}
				if a.WorkContext.IssueRef != "" {
					wcParts = append(wcParts, "issue "+a.WorkContext.IssueRef)
				}
				if a.WorkContext.PRNumber > 0 {
					pr := fmt.Sprintf("PR #%d", a.WorkContext.PRNumber)
					if a.WorkContext.PRState != "" {
						pr += " (" + a.WorkContext.PRState
						if a.WorkContext.CIState != "" {
							pr += ", CI " + a.WorkContext.CIState
						}
						pr += ")"
					}
					if a.WorkContext.PRTitle != "" {
						pr += " " + a.WorkContext.PRTitle
					}
					wcParts = append(wcParts, pr)
				}
				if len(wcParts) > 0 {
					parts = append(parts, strings.Join(wcParts, ", "))
				}
			}
			for _, ov := range a.Overlaps {
				if ov.Kind == "branch" {
					parts = append(parts, fmt.Sprintf("OVERLAP same branch %s with %s's %s", ov.PeerBranch, ov.PeerOwner, ov.PeerName))
				} else if len(ov.Files) > 0 {
					shown := ov.Files
					if len(shown) > 3 {
						shown = shown[:3]
					}
					parts = append(parts, fmt.Sprintf("OVERLAP files [%s] with %s's %s", strings.Join(shown, ", "), ov.PeerOwner, ov.PeerName))
				}
			}
			if a.Readable && a.LastMessage != "" {
				parts = append(parts, "last reply: "+a.LastMessage)
			}
			if a.Readable && a.Address != "" {
				parts = append(parts, "readable history target: "+a.Address)
			}
			if len(parts) > 0 {
				fmt.Fprintf(&b, "- Agent %q: %s\n", a.Name, strings.Join(parts, " | "))
			}
		}
		for _, c := range p.Chats {
			fmt.Fprintf(&b, "- Chat (%s): %s (%d msgs)\n", c.Agent, firstNonEmptyTrimmed(c.Title, "untitled"), c.Messages)
		}
		for _, d := range p.Decisions {
			fmt.Fprintf(&b, "- Decision/finding: %s\n", d.Line)
		}
	}
	return b.String()
}

// catchUpUsersArg turns optional team_sync person/people arguments
// (single string, []string, or []object with user_id/name) into a slice of user IDs/names.
func catchUpUsersArg(args map[string]any) []string {
	var users []string
	add := func(s string) {
		for _, part := range strings.Split(s, ",") {
			if v := strings.TrimSpace(part); v != "" {
				users = append(users, v)
			}
		}
	}
	if p := externalArg(args, "person"); p != "" {
		add(p)
	}
	if raw, ok := args["people"]; ok && raw != nil {
		switch list := raw.(type) {
		case []any:
			for _, item := range list {
				switch v := item.(type) {
				case string:
					add(v)
				case map[string]any:
					if id := externalArg(v, "user_id"); id != "" {
						add(id)
					} else if name := externalArg(v, "name"); name != "" {
						add(name)
					}
				}
			}
		case []string:
			for _, s := range list {
				add(s)
			}
		case string:
			add(list)
		}
	}
	return users
}

func catchUpRequestBodyFromArgs(args map[string]any) []byte {
	action := "chat_catch_up"
	if cancel, _ := args["cancel"].(bool); cancel {
		action = "cancel"
	}
	refresh, _ := args["refresh"].(bool)
	req := crewTeamCatchUpRequest{
		Action:  action,
		Period:  apicontract.TeamCatchUpPeriod(externalArg(args, "period")),
		Users:   catchUpUsersArg(args),
		Writer:  externalArg(args, "writer"),
		Refresh: refresh,
	}
	raw, _ := json.Marshal(req)
	return raw
}
