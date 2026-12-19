package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// The Team tab (owner, 5 Nov, approved mockup "Single Team Tab"): one tab for the owner and every teammate, in the Mac
// app and on the website, for a Mac Crew and a Crew on the server. The server writes every row and says what the
// viewer may change; the screen only shows it. People are grouped by account, never by a name.

type crewTeamTabPerson = apicontract.TeamTabPerson

// crewTeamTabPresence is whether a teammate's Mac is online now. Line is the dot's hover title and the agent card's Now
// line. Tone picks the dot's colour: "on" (Mac on), "server" (Mac off, their shared agents answer from the server) or
// "away" (Mac off, their agents wait for it).
type crewTeamTabPresence = apicontract.TeamTabPresence

type crewTeamTabAgent = apicontract.TeamTabAgent

// crewTeamTabSync is the shared folder's state as this server sees it for the viewer.
type crewTeamTabSync = apicontract.TeamTabSync

type crewTeamTabReply struct {
	UnifiedShare       bool                          `json:"unified_share,omitempty"`
	OnlineAgentsV1     bool                          `json:"online_agents_v1,omitempty"`
	SharedWithTeam     []apicontract.TeamSharedAgent `json:"shared_with_team,omitempty"`
	PersonalMCPCatchUp bool                          `json:"personal_mcp_catchup,omitempty"`
	SharePlacesEnabled bool                          `json:"share_places_enabled,omitempty"`
	PairTimerEnabled   bool                          `json:"pair_timer_enabled,omitempty"`
	PanelKind          string                        `json:"panel_kind,omitempty"`
	CoOwnerReadIDs     []string                      `json:"co_owner_read_ids,omitempty"`
	Reachable          []crewTeamPanelReach          `json:"reachable"`
	// OnlineProjects are the server projects with this Team in their Users (#4087), for the panel's Team section; their
	// agents are the Reachable rows whose person_id is the project's ID.
	OnlineProjects []crewTeamTabOnlineProject `json:"online_projects,omitempty"`
	Team           crewTeam                   `json:"team"`
	Intro          string                     `json:"intro"`
	People         []crewTeamTabPerson        `json:"people"`
	Live           crewTeamLiveView           `json:"live"`
	Agents         []crewTeamTabAgent         `json:"agents"`
	Sync           *crewTeamTabSync           `json:"sync,omitempty"`
	// The Team's settings are the server's record, changed from the website, the Mac app, chat or MCP; the owner's Mac
	// applies it when it syncs (crew_team_apply.go). CanSwitch: the Team on/off switch, the Crew's main owner only
	// (owner, 5 Nov).
	CanSwitch bool `json:"can_switch"`
	// AgentsLine is the Agents card's line: new chats start Team, listed and readable (owner, 12 Dec, #7509), and Always
	// on for the owner of a Mac Crew.
	AgentsLine string `json:"agents_line,omitempty"`
	CanLeave   bool   `json:"can_leave"`
	// LeaveConfirm and StopConfirm are the boxes shown after Leave this Team (a member) or Stop this Team (the owner,
	// while the Team is on) is clicked, before anything is sent: what happens and what stays (owner, 8 Dec).
	LeaveConfirm *crewTeamConfirm `json:"leave_confirm,omitempty"`
	StopConfirm  *crewTeamConfirm `json:"stop_confirm,omitempty"`
	// Only the main owner may stop sharing a folder; the last folder stays shared.
	// CanAddFolder: the viewer adds a folder to share, anyone in the Team, picked from the Crew's folders (GET
	// /folders, crew_team_folders.go) or by name while a Mac Crew's Mac is off; a missing one is made.
	// CanRemoveFolder: the owner stops sharing a folder; never the last one (Folders shares at least one, 6 Nov).
	CanAddFolder    bool `json:"can_add_folder"`
	CanRemoveFolder bool `json:"can_remove_folder"`
	// Asks are the cards' Ask messages, sent to the viewer's own agent (crewTeamAskPrompts).
	Asks map[string]string `json:"asks"`
	// NewTeam: this Crew has no Team yet and the viewer is its owner, so the page opens the first-time wizard
	// (crew_team_wizard.go) instead of the empty Team screen.
	NewTeam bool `json:"new_team,omitempty"`
	// Help is the agent menu's "How this works" card (owner, 9 Nov): one line for each state that exists in this Crew,
	// worded here; the page only prints it. HelpAsk is the draft the card's "Ask the Crew to change this" opens in the
	// viewer's own agent; empty for a viewer who changes nothing here, and then the page shows no button.
	Help    []crewTeamHelpLine `json:"help"`
	HelpAsk string             `json:"help_ask,omitempty"`
	// Trackers are where the Team tracks work: its Ship it file's tracker and those found from its agents' work.
	Trackers     []apicontract.TeamTracker     `json:"trackers,omitempty"`
	PendingForks []apicontract.TeamPendingFork `json:"pending_forks,omitempty"`
	// TeamPanel: the Team panel without tabs (#8102): online count, ⚙ menu and the slim onboarding lines.
	TeamPanel *apicontract.TeamPanelView `json:"team_panel,omitempty"`
}

type crewTeamTabOnlineProject = apicontract.TeamOnlineProject

type crewTeamHelpLine = apicontract.TeamHelpLine

// crewTeamHelp words the agent menu's "How this works" card from this Crew's real agents and people for the viewer
// (owner, 10 Nov: a new person must learn what an agent and a team are, and see who is on it and what they can use).
func crewTeamHelp(r crewTeamTabReply) ([]crewTeamHelpLine, string) {
	owner := r.CanSwitch
	var mac, mine bool
	var linuxName string
	var shared, onlyMe, usable []string
	ownerName := ""
	var others []string
	for _, p := range r.People {
		if p.Note == "owner" {
			ownerName = p.Name
		}
		if p.Note != "you" && p.Note != "invited" && p.Note != "owner" {
			others = append(others, p.Name)
		}
	}
	for _, a := range r.Agents {
		if a.Place == "mac" {
			mac = true
			if isLinuxMachineKind(a.MachineKind) && linuxName == "" {
				linuxName = machineDisplayLabel(a.MachineKind, a.MachineName)
			}
		}
		mine = mine || a.Mine
		what := a.Name
		switch {
		case a.Mine && a.InTeam:
			shared = append(shared, what)
		case a.Mine:
			onlyMe = append(onlyMe, a.Name)
		case a.InTeam:
			usable = append(usable, a.OwnerName+"'s "+what)
		}
	}
	lines := []crewTeamHelpLine{}
	agentText := "One chat in this project with its own job. An agent on the server works and answers even when your computer is off."
	if mac {
		if linuxName != "" {
			agentText += " An agent on " + linuxName + " stops when " + linuxName + " is off; a shared one still answers your team from the server."
		} else {
			agentText += " An agent on your Mac stops when it is off; a shared one still answers your team from the server."
		}
	}
	lines = append(lines, crewTeamHelpLine{Title: "What is an agent?", Text: agentText})
	if owner {
		parts := []string{}
		if len(shared) > 0 {
			parts = append(parts, "Shared with your team: "+strings.Join(shared, ", ")+".")
		}
		if len(onlyMe) > 0 {
			parts = append(parts, "Only you: "+strings.Join(onlyMe, ", ")+".")
		}
		if len(parts) > 0 {
			lines = append(lines, crewTeamHelpLine{Title: "Agents here", Text: strings.Join(parts, " ")})
		}
		team := "Just you. A team is the people you work with on this project. Add people in Share, then Team."
		title := "Your team"
		if r.Team.On && len(others) > 0 {
			title = fmt.Sprintf("Your team (%d people)", len(others)+1)
			team = "You (owner) and " + strings.Join(others, ", ") + ". A team is the people you work with on this project. Add or remove people in Share, then Team."
		}
		lines = append(lines, crewTeamHelpLine{Title: title, Text: team})
		if len(others) > 0 {
			text := "Teammates chat only with the agents you share; each helps them as it helps you, unless you write it a rule. Change it in Share."
			if len(shared) == 0 {
				text = "No agent is shared yet, so teammates cannot chat with anything. Share one in Share."
			}
			lines = append(lines, crewTeamHelpLine{Title: "What your teammates can do", Text: text})
		}
	} else {
		who := ownerName
		if who == "" {
			who = "the owner"
		}
		text := "You are on " + who + "'s team"
		if len(others) > 0 {
			text += ", with " + strings.Join(others, ", ")
		}
		text += ". A team is the people the owner shares this project with; you can use only what they share."
		if len(usable) > 0 {
			text += " You can chat with: " + strings.Join(usable, ", ") + "."
		}
		lines = append(lines, crewTeamHelpLine{Title: "Your team", Text: text})
	}
	lines = append(lines, crewTeamHelpLine{Title: "Add an agent", Text: "Press + next to the names, or ask in chat: \"add an agent for bug triage\"."})
	ask := ""
	if mine || r.CanSwitch || r.CanAddFolder {
		ask = "Explain how the agents and the team in this project work: which agents are shared with my team and which are only mine, who is on the team and what teammates can do through the agents. Then help me change any of it. Change it only when I say so."
	}
	return lines, ask
}

// crewTeamAskPrompts are the Access and Team cards' Ask messages (owner, 6 Nov: each looks at the current state
// first, explains it plainly, suggests, and changes only when the person says so). The screen sends them as given.
var crewTeamAskPrompts = map[string]string{
	"team":   "Look at this project's Team: who is in it, who was invited and hasn't joined yet, and whether the Team is on. Explain it in plain words, tell me what each person can see and do, then help me add or remove people.",
	"shares": "Show me what this project's Team shares now: each chosen shared folder with its size. Go through the project's other folders and what is in them, point out anything private or too big to share (keys, personal notes, large data), and suggest what to share. Change it when I say so.",
	"agents": "List my agents in this project: for each, its purpose, whether it's shared with the Team, and what it uses (apps, secret names, my personal accounts, folders). Suggest which to share and which to keep to myself, and why. Change it when I say so.",
	"sync":   "Check this project's Team sync: when each person last synced, files still waiting, and any clashes where two people changed the same lines. For each clash show both versions and help me keep mine, keep theirs, or merge them.",
	"mac":    "Check this project's Phone: is my Mac online now, when was it last seen, and does it stay on because the Team is on. Explain what works while my Mac is off and what is kept on the server, in plain words, and give me the link to open this project in a browser or on my phone. Change it when I say so.",
	// An agent card's Automations…, sent to that agent's own chat (crew_tab_setup.go).
	"automations": "Show this agent's schedules, watchers and webhooks and help me change them.",
}

// An online chat can belong to a Team outside its project. Resolve exactly
// the sender used for a handover. The regular Team routes still authorize
// each read and write, including when membership changes after this lookup.
func (api *StreamingAPI) handleChatTeam(w http.ResponseWriter, r *http.Request) {
	project := mux.Vars(r)["project"]
	claims := GetUserFromContext(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	if !crewTeamClaims(claims, project, false) {
		log.Printf("[TEAM_ONLINE] event=chat_team project=%s reason=project_scope", project)
		externalError(w, http.StatusForbidden, "team_forbidden", "Open this project with your own account.")
		return
	}
	user := claims.UserID
	t, row, found := messageCallerTeam(user, project, r.URL.Query().Get("key"))
	out := map[string]string{}
	reason := "no_own_agent"
	if found {
		switch {
		case !crewTeamClaims(claims, t.ProjectID, false):
			reason = "team_scope"
		case !teamRequestSender(t, row, user) || !crewTeamReachOpen(t, user):
			reason = "not_current_member"
		default:
			out["project"], out["agent"] = t.ProjectID, row.ID
			reason = "registered_chat"
		}
	}
	logOnChange("chat_team|"+project+"|"+user+"|"+row.ID, "[TEAM_ONLINE] event=chat_team project=%s user=%s team=%s agent=%s reason=%s", project, user, out["project"], row.ID, reason)
	externalJSON(w, out)
}

func (api *StreamingAPI) handleCrewTeamTab(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	reqCtx, reqStats := withCrewTeamReqStats(r.Context())
	r = r.WithContext(reqCtx)
	t, claims, ok := crewTeamForTab(w, r, false)
	if !ok {
		return
	}
	t.People = slices.DeleteFunc(t.People, func(p crewTeamPerson) bool { return !crewTeamAccountActive(p.UserID) })
	t, recordedLocal := crewTeamRecordMemberLocalMac(r.Context(), r, t, claims.UserID)
	w.Header().Set("Cache-Control", "no-store")
	reply := crewTeamTabForWithPlace(r.Context(), t, claims.UserID, recordedLocal)
	if r.URL.Query().Get("share_destinations") == "1" {
		externalJSON(w, api.shareDestinations(r.Context(), claims, t, reply.OnlineProjects))
		return
	}
	if crewOwnerOnlineOfMacCrew(r, t.ProjectID, claims.UserID) {
		reply.changeOnMac(t.ProjectID)
	}
	reply.Help, reply.HelpAsk = crewTeamHelp(reply)
	own, member, offline, people := 0, 0, 0, []string{}
	for _, a := range reply.Agents {
		if a.Mine {
			own++
			continue
		}
		member++
		if isCrewMacOffStatusLabel(a.StatusLabel) {
			offline++
		}
		if !slices.Contains(people, a.OwnerID) {
			people = append(people, a.OwnerID)
		}
	}
	logTeamAgentsRead("tab", t.ProjectID, claims.UserID, own, member, offline, people)
	elapsed := time.Since(started)
	logAtMostEvery("crew_team_tab_reads|"+t.ProjectID, logOnChangeSteady, "[CREW_TEAM_TAB] project=%s event=reads team_decodes=%d registry_writes=%d ms=%d", t.ProjectID, reqStats.teamDecodes.Load(), reqStats.registryWrites.Load(), elapsed.Milliseconds())
	// Keep routine fast replies quiet; rollout timing proof is recorded in PLAT-746-901.
	if elapsed >= 200*time.Millisecond {
		log.Printf("[CREW_TEAM_TAB] project=%s viewer=%s team_on=%v agents=%d elapsed_ms=%d", t.ProjectID, claims.UserID, t.On, len(reply.Agents), elapsed.Milliseconds())
	}
	externalJSON(w, reply)
}

// Both project and Team tabs render the same card. Only the owner sees per-person guidance.
func applyTeamCardRule(row *crewTeamTabAgent, t crewTeam, rule crewTeamAgentRule, ownerName string) {
	row.Features, row.Responsibilities, row.Icon = rule.Features, rule.Responsibilities, rule.Icon
	row.WhenOthersAsk, row.HasRule, row.CanEditRule = rule.WhenOthersAsk, rule.WhenOthersAsk != "", row.Mine
	row.WhenOthersLine = crewTeamWhenOthersLine(rule, ownerName, row.Mine)
	row.QuestionsOnly = rule.QuestionsOnly
	if row.Mine {
		row.WhenAsks = crewTeamWhenAsksView(t, rule)
	}
}

func crewTeamTabFor(ctx context.Context, t crewTeam, viewer string) crewTeamTabReply {
	return crewTeamTabForWithPlace(ctx, t, viewer, false)
}

func crewTeamTabForWithPlace(ctx context.Context, t crewTeam, viewer string, recordedLocal bool) (out crewTeamTabReply) {
	// The panel follows everything else in the reply, on every return path (#8102).
	var everyone []crewTeamAgentsPerson // every person's agents, for the panel's today lines
	defer func() { out.TeamPanel = crewTeamPanelFor(ctx, t, viewer, &out, everyone) }()
	// Each row's access for this viewer (#8644): one label the onboarding and agent cards show, decided here.
	defer func() { crewTeamTabAccess(t.ProjectID, viewer, out.Agents) }()
	// #2965 speed: where a slow Team tab spends its time (cumulative ms at each step).
	start, laps := time.Now(), []string{}
	lap := func(step string) { laps = append(laps, fmt.Sprintf("%s=%d", step, time.Since(start).Milliseconds())) }
	defer func() {
		if time.Since(start) >= 200*time.Millisecond {
			log.Printf("[CREW_TEAM_TAB] project=%s viewer=%s event=slow %s total=%d", t.ProjectID, viewer, strings.Join(laps, " "), time.Since(start).Milliseconds())
		}
	}()
	labels := crewTeamPersonLabels(t)
	defaultKey := crewOwnerDefaultAgentKeyCtx(ctx, t.ProjectID)
	view := t.viewWithLocalCopy(viewer, recordedLocal)
	twin := crewRelayTwin(t.ProjectID)
	out = crewTeamTabReply{
		Reachable: []crewTeamPanelReach{},
		Live:      crewTeamLiveView{ProjectID: t.ProjectID, Name: t.Name, Agents: []crewTeamLiveAgent{}, Idle: []crewTeamLiveAgent{}, People: []crewTeamLivePerson{}},
		Team:      view, People: []crewTeamTabPerson{}, Agents: []crewTeamTabAgent{}, Help: []crewTeamHelpLine{}, Asks: crewTeamAskPrompts, CanSwitch: view.CanManage && viewer == t.OwnerID,
		CanLeave: viewer != t.OwnerID && t.member(viewer), Intro: "People work with you here. Everything is kept on the server.",
		AgentsLine: crewTeamAgentsLine}
	switch onlineProjectSpace(t.ProjectID) {
	case onlineSpaceTeam:
		out.PanelKind = "online_team"
	case onlineSpaceMine:
		out.PanelKind = "own_space"
	default:
		if t.On {
			out.PanelKind = "mac_team"
		}
	}
	if out.PanelKind != "" {
		logOnChange("panel_kind|"+t.ProjectID, "[CREW_TEAM] event=panel_kind project=%s kind=%s", t.ProjectID, out.PanelKind)
	}
	out.CoOwnerReadIDs = crewCoOwnerReadPeerIDs(t.ProjectID, viewer)
	out.SharePlacesEnabled = crewSharePlacesEnabled()
	out.UnifiedShare = featureflags.On("unified_share")
	out.OnlineAgentsV1 = featureflags.On("online_agents_v1")
	if out.OnlineAgentsV1 && !IsLocalMode() {
		out.SharedWithTeam = teamSharedAgents(t.ProjectID)
	}
	out.PersonalMCPCatchUp = personalMCPCatchUpOn()
	out.PairTimerEnabled = crewPairTimerEnabled()
	if out.CanLeave {
		out.LeaveConfirm = crewTeamLeaveConfirm(t)
	}
	// No Start Team where company Teams are on (#8127 Phase 4): adding a person or Team shares the project.
	if out.CanSwitch && !t.On && companyTeamsOn() {
		out.CanSwitch = false
		logOnChange("company_teams_start_hidden|"+t.ProjectID, "[COMPANY_TEAMS] event=start_team_hidden project=%s reason=add_people_to_share", t.ProjectID)
	}
	if out.CanSwitch && t.On {
		out.StopConfirm = crewTeamStopConfirm(t)
	}
	ownerMachineKind, ownerMachineName := crewMachineForProject(t.ProjectID)
	if twin {
		if isLinuxMachineKind(ownerMachineKind) {
			host := machineDisplayLabel(ownerMachineKind, ownerMachineName)
			out.Intro = "People work with you here. The shared folder is kept on the server. Your agents on " + host + " run while " + host + " is on."
		} else {
			out.Intro = "People work with you here. The shared folder is kept on the server. Your Mac agents run only while your Mac is on."
		}
	}
	setups := crewTabSetupSourceFor(ctx, t, twin)
	setups.defaultKey = defaultKey
	lap("setups")
	if viewer == t.OwnerID && twin {
		if isLinuxMachineKind(ownerMachineKind) {
			host := machineDisplayLabel(ownerMachineKind, ownerMachineName)
			out.AgentsLine = "Your agents work on " + host + ". Add an agent to the Team to let teammates ask it."
		} else {
			out.AgentsLine = "Your agents work on your Mac. Add an agent to the Team to let teammates ask it."
		}
	}
	out.NewTeam = out.PanelKind == "" && crewTeamIsNew(t, viewer)
	if !t.On {
		// Online project (#4940, #8602): builders and online Team members (including company-Team-only members)
		// get the online Team panel without requiring legacy team.json On=true.
		if crewServerProjectBuilder(t.ProjectID, viewer) || crewServerOnlineTeamMember(t.ProjectID, viewer) {
			crewServerTeamTabFor(ctx, t, viewer, setups, defaultKey, &out)
			crewTeamFillDoing(t, viewer, out.People)
			logCrewTeamShownRows(t, viewer, out.Agents)
			return out
		}
		// Team off on a Mac project: the owner's own agents, all Only you.
		if viewer == t.OwnerID {
			out.Agents = crewTeamSoloAgents(ctx, t, setups, defaultKey)
		}
		return out
	}
	if crewTeamRequestScopeFrom(ctx, viewer) == nil {
		scope := newCrewTeamRequestScope(viewer)
		ctx = withCrewTeamRequestScope(ctx, scope)
		scope.preloadTerminals(ctx, []crewTeam{t})
	}
	byPerson := teamAgentsByPersonWithDefault(ctx, t, viewer, defaultKey)
	everyone = byPerson
	lap("agents")
	// One reach answer per request for the header and the panel (#2965 speed).
	reachRows := crewTeamReachableFrom(ctx, t, viewer, byPerson)
	if reachRows == nil {
		reachRows = []crewTeamReachableAgent{}
	}
	lap("reach_rows")
	var liveDetail crewTeamLiveDetail
	out.Live, liveDetail = crewTeamLiveDetailedFrom(ctx, t, byPerson, viewer, reachRows)
	lap("live")
	out.Reachable = crewTeamPanelReachFromWithDetail(ctx, t, viewer, byPerson, reachRows, liveDetail)
	lap("reach")
	listed := map[string]bool{}
	for _, p := range byPerson {
		if project, isProject := crewTeamMemberProjectID(p.UserID); isProject && !listed[project] {
			listed[project] = true
			out.OnlineProjects = append(out.OnlineProjects, crewTeamTabOnlineProject{ID: crewTeamProjectMemberID(project), ProjectID: project, Name: strings.TrimPrefix(p.Name, "Project: "), Line: "Online 24/7 on the server", CanMakeAgents: crewTeamProjectMakerAllowed(t, project, viewer), Space: t.onlineSpaceOf(project)})
		}
	}
	seen := map[string]crewTeamAgentsPerson{}
	for _, p := range byPerson {
		seen[p.UserID] = p
	}
	person := func(id, note string, removable bool) {
		p := seen[id]
		activity := ""
		for _, a := range p.Agents {
			if a.private() {
				continue
			}
			if a.Activity == "running" {
				activity = "running"
				break
			}
			if a.Activity == "waiting" {
				activity = "waiting"
			}
		}
		out.People = append(out.People, crewTeamTabPerson{UserAvatarFields: avatarFieldsFor(id, t.ProjectID), UserID: id, Name: labels[id], Activity: apicontract.TeamActivityStatus(activity), Note: apicontract.TeamTabPersonNote(note), Active: p.Active, ActiveLabel: p.ActiveLabel,
			CanRemove: removable && view.CanManage && id != viewer, You: id == viewer, Presence: crewTeamPersonPresence(t, p, viewer)})
	}
	person(t.OwnerID, "owner", false) // the owner is never removed
	direct := map[string]crewTeamPerson{}
	for _, p := range t.People {
		direct[p.UserID] = p
	}
	for _, p := range t.peopleRows() {
		raw, isDirect := direct[p.UserID]
		note := ""
		switch {
		case isDirect && t.waitsToJoin(raw):
			note = "invited"
		case p.UserID == viewer:
			note = "you" // they leave with Leave Team, not a remove button
		}
		person(p.UserID, note, isDirect)
	}
	crewTeamFillDoing(t, viewer, out.People)
	uses, usesNote := crewTeamUses(ctx, t)
	lap("uses")
	// Teammates' rows are the reach rows (the panel and header read the same answer), plus a chat its owner is pairing
	// with this viewer: Pair works on a chat that is not in the Team too, and without its row the paired viewer's
	// chat view had no pair and showed "stopped pairing" right after joining.
	reachIDs := map[string]bool{}
	for _, r := range out.Reachable {
		reachIDs[r.ID] = true
	}
	rowsNow := crewPairNow()
	var orgLookup orgAudienceLookup
	for _, p := range byPerson {
		mine := p.UserID == viewer || crewTeamProjectOwnedBy(t, p.UserID, viewer)
		onMac := crewTeamAgentOnMac(t, p.UserID)
		for _, a := range p.Agents {
			if !mine && !reachIDs[a.ID] {
				if !crewTeamTabListsPaired(t, viewer, a.ID, rowsNow) {
					continue
				}
				logOnChange("team_tab_paired_row|"+t.ProjectID+"|"+viewer+"|"+a.ID, "[CREW_TEAM] project=%s event=paired_row_shown viewer=%s owner=%s agent=%s in_team=%t", t.ProjectID, viewer, p.UserID, a.ID, a.pairedWithWholeTeam())
			}
			detail := []string{}
			if !mine {
				detail = append(detail, p.Name)
				if a.Place == "mac" && !p.Owner {
					if isLinuxMachineKind(a.MachineKind) {
						detail = append(detail, "On "+machineDisplayLabel(a.MachineKind, a.MachineName))
					} else {
						detail = append(detail, "On their Mac")
					}
				}
			}
			// Always on: where an agent of the owner's Mac answers and where its server copy stands is the row's own
			// chip (place_label, place_tone), so the detail never repeats it.
			if a.StatusLabel != "" && a.PlaceLabel == "" {
				detail = append(detail, a.StatusLabel)
			}
			row := crewTeamTabAgent{UserAvatarFields: avatarFieldsFor(p.UserID, t.ProjectID), ID: a.ID, Kind: t.Agents[a.ID].Kind, Key: a.ID, WatchKey: a.ChatKey, Name: a.Name, Detail: strings.Join(detail, " · "), InTeam: a.InTeam,
				OwnerID: p.UserID, OwnerName: p.Name, Mine: mine, Place: apicontract.SidebarProjectLocation(a.Place), MachineKind: a.MachineKind, MachineName: a.MachineName, StatusLabel: a.StatusLabel, PlaceLabel: a.PlaceLabel, PlaceTone: apicontract.TeamTabPlaceTone(a.PlaceTone), Activity: apicontract.TeamActivityStatus(a.Activity), Tab: a.Tab}
			if project, isProject := crewTeamMemberProjectID(p.UserID); isProject {
				row.OnlineProject, row.OwnerName = project, crewTeamProjectAgentPerson(p.Name, p.UserID)
			}
			registered, hasReg := t.Agents[a.ID]
			shared := t.withProjectRecord(registered)
			// One sharing choice per agent (#8197): Only me / Chosen people / Whole Team. Its own person changes it.
			if hasReg {
				row.Audience = apicontract.TeamAudience(crewTeamRowAudience(t, shared))
			}
			if mine && row.Audience != apicontract.TeamAudienceWholeTeam && row.Audience != apicontract.TeamAudienceChosen && !shared.Shared && !shared.hasOrgAsk() && len(shared.AskPeople) == 0 {
				row.NotSharedLine = crewTeamNotSharedLineFor(a.Place == "mac", a.MachineKind, a.MachineName)
			}
			if space := t.onlineSpaceOf(row.OnlineProject); mine && space == onlineSpaceMine {
				// Only its maker is in this online project: nobody to share with (#8197).
				row.Fixed = onlineSpaceFixedLine(space)
			} else if mine {
				row.CanChange = true
			}
			row.CanMessage = !mine && shared.canBeAsked(viewer)
			row.Shared = shared.Shared
			row.OrgShared = shared.OrgShared
			if mine {
				row.AskPeople = crewAskPeopleView(t, shared.OwnerID, shared.AskPeople)
				row.OrgAskTeams = orgLookup.teamsView(shared.OrgAskTeams)
				row.OrgAskPeople = orgLookup.peopleView(shared.OrgAskPeople)
				targetProj := firstNonEmptyTrimmed(row.OnlineProject, t.ProjectID)
				makerID := firstNonEmptyTrimmed(crewTeamProjectMaker(shared.OwnerID), shared.OwnerID, row.OwnerID)
				row.CanOrgShare = !IsLocalMode() && crewLivesOnServer(targetProj) && row.Kind != "terminal" && row.Place != apicontract.SidebarProjectLocationMac && crewServerProjectBuilder(targetProj, makerID)
			}
			if hasReg {
				// in_team on a row means "not Private" (#8197, #8781, #8828, #8903): paired with someone, whole-Team Share, Org Ask, or ask-only allowlist.
				row.InTeam = row.Audience != apicontract.TeamAudienceOnlyMe || shared.Shared || shared.hasOrgAsk() || len(shared.AskPeople) > 0
			}
			// Every row carries its address, yours too: Quick answer sends your question to one of your own agents.
			row.Address = a.Address
			rule := t.agentRule(p.UserID, crewTeamRuleKey(ctx, t, p.UserID, a.ChatKey))
			row.Uses = crewTeamRowUses(uses, p.UserID, t.OwnerID, viewer)
			row.UsesNote = usesNote
			applyTeamCardRule(&row, t, rule, p.Name)
			pairNow := crewPairNow()
			if mine {
				if hasReg {
					row.PairExpiresAt = shared.activePairExpiresAt(pairNow)
				}
				if hasReg && registered.Kind != "terminal" {
					row.Pair = t.pairViewFor(a.ID, pairNow)
					row.CanPairWrite = row.Pair != nil
					if row.Pair != nil {
						row.People = row.Pair.People
						row.PairAccess = cloneCrewPairAccess(shared.PairAccess)
						row.PresenceCount = len(crewChatPresence.snapshotFor(t.ProjectID, a.ID, viewer))
					}
				}
			} else {
				paired := t.canWrite(a.ID, viewer, pairNow)
				row.ChatInvited = t.chatInvite(a.ID, viewer, pairNow)
				if row.ChatInvited && hasReg {
					row.PairExpiresAt = shared.activePairExpiresAt(pairNow)
				}
				if !row.ChatInvited && !paired {
					row.ChatPrivateLine = crewChatPrivateLine(p.UserID)
				}
				if hasReg {
					row.CanFork = crewAgentSelfForkAdmit(t, viewer, registered) == nil
					row.CanPairWrite = paired && registered.Kind != "terminal"
					if row.CanPairWrite {
						row.Pair = t.pairViewForViewer(a.ID, viewer, pairNow)
						row.PresenceCount = len(crewChatPresence.snapshotFor(t.ProjectID, a.ID, viewer))
					}
				}
				if p.Owner && onMac && a.Tab == macDefaultTab {
					row.WatchKey = crewMacTabRow(t.ProjectID, crewMacTeamTab{Person: p.UserID, Tab: macDefaultTab}).ConversationKey
				}
			}
			if !mine && row.OnlineProject != "" {
				logOnChange("team_online_pair_row|"+t.ProjectID+"|"+viewer+"|"+a.ID, "[CREW_TEAM] project=%s event=online_pair_row viewer=%s agent=%s chat_invited=%t can_pair_write=%t shared=%t", t.ProjectID, viewer, a.ID, row.ChatInvited, row.CanPairWrite, shared.Shared)
			}
			row.Purpose, row.CanSetPurpose = a.Purpose, mine
			row.Examples = a.Examples
			row.Setup = setups.setup(t, a, p.UserID, viewer, row.InTeam)
			if featureflags.On("online_agents_v1") && row.Setup != nil {
				row.Runs = publicRunLines(row.Setup.Automations)
			}
			if !mine && crewAgentWorkerBusy(p.Agents, a.Tab) {
				row.Working = true
			}
			if !mine {
				logOnChange("worker_busy_line|"+t.ProjectID+"|"+viewer+"|"+a.ID, "[WORKER] event=working_line project=%s viewer=%s agent=%s shown=%t", t.ProjectID, viewer, a.ID, row.Working)
			}
			if registered, ok := t.Agents[a.ID]; ok && registered.ForkedFromAgentID != "" {
				row.ForkedFromAgentID = registered.ForkedFromAgentID
				row.ForkedFromOwnerID = registered.ForkedFromOwnerID
				row.ForkedFromOwnerName = crewPersonShortName(registered.ForkedFromOwnerID)
				parentName := registered.ForkedFromName
				if parent, pok := t.Agents[registered.ForkedFromAgentID]; pok {
					if parent.Name != "" {
						parentName = parent.Name
					}
					if parent.canBeAsked(viewer) || parent.OwnerID == viewer {
						row.ForkedFromAddress = crewTeamAgentAddress(t.ProjectID, parent.ID)
					}
				}
				row.ForkedFromName = firstNonEmptyTrimmed(parentName, "Parent chat")
			}
			out.Agents = append(out.Agents, row)
		}
	}
	out.Sync = crewTeamTabSyncFor(t, viewer)
	out.Trackers = crewTeamTrackers(t, time.Now())
	// The tab already read the Team record; listing pending copies with it saves a second team.json decode per tab
	// read (the steady GET /tab decoded it twice, #8178).
	if offers, ferr := listCrewAgentForksOf(t, viewer, time.Now().UTC()); ferr == nil && len(offers) > 0 {
		out.PendingForks = make([]apicontract.TeamPendingFork, 0, len(offers))
		for _, offer := range offers {
			out.PendingForks = append(out.PendingForks, apicontract.TeamPendingFork{
				ID:             offer.ID,
				SourceAgentID:  offer.Agent.ID,
				SourceName:     firstNonEmptyTrimmed(offer.Agent.Name, "Agent"),
				SenderID:       offer.Sender,
				SenderName:     crewPersonShortName(offer.Sender),
				RecipientID:    offer.Recipient,
				RecipientName:  crewPersonShortName(offer.Recipient),
				PairWithSender: offer.PairWithSender,
				NoteOnly:       offer.NoteOnly,
				Note:           offer.Note,
				SelfFork:       offer.SelfFork,
				CreatedAt:      offer.Created.UTC().Format(time.RFC3339),
			})
		}
	}
	out.CanAddFolder = view.CanManage
	out.CanRemoveFolder = view.CanManage && viewer == t.OwnerID && len(t.Folder.Folders) > 1

	// Reuse the Monitor's current-rule projection already built by crewTeamLiveDetailedFrom
	// instead of recomputing activity posts, message previews, work contexts, and runtime labels (#7004).
	lap("rows")
	ownPreview := liveDetail.preview
	if ownPreview == nil {
		ownPreview = crewTeamAgentMessagePreviews(ctx, t, crewTeamActivityPostsForCtx(ctx, t, viewer), viewer)
	}
	ownWorkContext := liveDetail.workContext
	if ownWorkContext == nil {
		ownWorkContext = crewTeamAgentWorkContexts(ctx, t, viewer)
	}
	liveByID := map[string]crewTeamLiveAgent{}
	for _, rows := range [][]crewTeamLiveAgent{out.Live.Agents, out.Live.Idle} {
		for _, live := range rows {
			liveByID[live.ID] = live
		}
	}
	lap("previews")
	watches := make(crewTeamCardWatches)
	for i := range out.Agents {
		row := &out.Agents[i]
		p, found := seen[row.OwnerID]
		if !found {
			continue
		}
		row.Online = row.Place == "server" || p.MacOn
		if row.Mine {
			for _, agent := range p.Agents {
				if agent.ID == row.ID {
					row.SidebarMessagePreview = ownPreview(p.UserID, agent)
					row.WorkContext = ownWorkContext(p.UserID, agent)
					break
				}
			}
			if live, ok := liveByID[row.ID]; ok {
				row.Overlaps = live.Overlaps
			}
		} else if live, ok := liveByID[row.ID]; ok {
			row.SidebarMessagePreview = live.SidebarMessagePreview
			row.WorkContext = live.WorkContext
			row.Overlaps = live.Overlaps
		}
		// A shared agent's card says which public Slack channels it watches (#8433); its Mac's watches are not here.
		row.Watching = watches.forRow(ctx, t, *row)
	}
	missingRuntime := liveDetail.labels == nil
	if !missingRuntime {
		for i := range out.Reachable {
			if lbl, ok := liveDetail.labels[out.Reachable[i].ID]; ok {
				out.Reachable[i].TeamPanelRuntime = lbl
			} else {
				missingRuntime = true
			}
		}
		for i := range out.Agents {
			if !out.Agents[i].Mine {
				continue
			}
			if lbl, ok := liveDetail.labels[out.Agents[i].ID]; ok {
				out.Agents[i].TeamPanelRuntime = lbl
			} else {
				missingRuntime = true
			}
		}
	}
	if missingRuntime {
		crewTeamPanelRuntimeForTeam(ctx, t, viewer, &out)
	}
	lap("runtime")
	logCrewTeamShownRows(t, viewer, out.Agents)
	return out
}

// crewAgentWorkerBusy reports whether a worker under this agent's tab is running now.
func crewAgentWorkerBusy(agents []crewTeamAgent, tab string) bool {
	for _, agent := range agents {
		if agent.worker && agent.forkedFrom == tab && agent.Activity == "running" {
			return true
		}
	}
	return false
}

// crewTeamPersonPresence words a teammate's Mac for the viewer, from the same Mac connection as their agents' rows. With
// the Mac off it says what happens to their agents: the Crew owner's In team agents answer from the server, a member's
// wait for their Mac (crew_mac_waiting.go).
func crewTeamPersonPresence(t crewTeam, p crewTeamAgentsPerson, viewer string) *crewTeamTabPresence {
	if p.UserID == "" || p.UserID == viewer {
		return nil
	}
	// Offline server-only teammates keep no green dot (owner, 18 Nov: server availability alone is not online).
	// A teammate actively present in this project's chat, connected on a desktop/Mac app, or active in the app/web
	// is genuinely online even without own chats or a local relay copy (#8602).
	if !crewTeamAgentOnMac(t, p.UserID) {
		if online, _, liveLine, dKind, dName := crewProjectPersonOnline(t.ProjectID, p.UserID); online {
			return &crewTeamTabPresence{Online: true, Line: p.Name + " · " + liveLine, Tone: "on", MachineKind: dKind, MachineName: dName}
		}
		return &crewTeamTabPresence{Line: p.Name + "'s agents work on the server · always available", Tone: "server"}
	}
	machineKind, machineName := p.MachineKind, p.MachineName
	if machineKind == "" && machineName == "" {
		machineKind, machineName = crewMachineForPerson(t, p.UserID)
	}
	if p.MacOn || (p.Owner && IsLocalMode()) {
		line := p.Name + "'s Mac is on"
		if isLinuxMachineKind(machineKind) {
			line = machineDisplayLabel(machineKind, machineName) + " is on"
		}
		if p.AppVersion != "" {
			line += " · AgentWorks " + p.AppVersion // which app each teammate runs (owner, 10 Nov)
		}
		return &crewTeamTabPresence{Online: true, Line: line, Tone: "on", MachineKind: machineKind, MachineName: machineName}
	}
	if online, _, liveLine, _, _ := crewProjectPersonOnline(t.ProjectID, p.UserID); online {
		return &crewTeamTabPresence{Online: true, Line: p.Name + " · " + liveLine, Tone: "on", MachineKind: machineKind, MachineName: machineName}
	}
	for _, a := range p.Agents {
		if a.Place == "server" || a.PlaceServer {
			line := p.Name + "'s Mac is off · shared agents answer from the server"
			if isLinuxMachineKind(machineKind) {
				line = machineDisplayLabel(machineKind, machineName) + " is off · shared agents answer from the server"
			}
			return &crewTeamTabPresence{Line: line, Tone: "server", MachineKind: machineKind, MachineName: machineName}
		}
	}
	line := p.Name + "'s Mac is off · their agents wait for it"
	if isLinuxMachineKind(machineKind) {
		line = machineDisplayLabel(machineKind, machineName) + " is off · their agents wait for it"
	}
	return &crewTeamTabPresence{Line: line, Tone: "away", MachineKind: machineKind, MachineName: machineName}
}

// crewTeamNotSharedLine is the muted line of the viewer's own agent that is not shared: what turning sharing on gives.
func crewTeamNotSharedLine(onMac bool) string {
	return crewTeamNotSharedLineFor(onMac, "", "")
}

func crewTeamNotSharedLineFor(onMac bool, kind, name string) string {
	if onMac {
		if isLinuxMachineKind(kind) {
			return "Only you can use it. Turn on sharing to let teammates ask it, even while " + machineDisplayLabel(kind, name) + " is off."
		}
		return "Only you can use it. Turn on sharing to let teammates ask it, even while your Mac is off."
	}
	return "Only you can use it. Turn on sharing to let teammates ask it."
}

// crewTeamSoloAgents are the owner's own agents while the Team is off: a Mac Crew's from the owner's Mac, a Crew on
// the server's from its tabs here.
func crewTeamSoloAgents(ctx context.Context, t crewTeam, setups crewTabSetupSource, defaultKey string) []crewTeamTabAgent {
	setups.defaultKey = defaultKey
	agents := []crewTeamAgent{}
	if crewRelayTwin(t.ProjectID) {
		shared := map[string]macSharedAgent{}
		for _, agent := range readMacSharedAgents(t.ProjectID) {
			shared[agent.Tab] = agent
		}
		for _, tab := range ownerMacTabsAll(ctx, t.ProjectID) {
			a := crewTeamAgent{Tab: tab.Tab, Name: firstNonEmptyTrimmed(tab.Name, "Agent"), Purpose: firstNonEmptyTrimmed(tab.Purpose, shared[tab.Tab].Purpose), Examples: tab.Examples, Place: "mac", ChatKey: macSharedAgentChatKey(t.ProjectID, tab.Tab)}
			if tab.Tab == macDefaultTab {
				a.Name, a.ChatKey = defaultAgentName(tab.Name, false), defaultKey
			}
			agents = append(agents, a)
		}
	} else {
		agents = memberTeamAgentsWithDefault(ctx, t, t.OwnerID, t.OwnerID, defaultKey)
		// Finding an online agent here is not making it: one not yet registered stays its maker's only (#7878).
		// Only an agent registered when it is made starts Team (crewServerRegisterNewAgent).
		if !IsLocalMode() && crewLivesOnServer(t.ProjectID) {
			private := false
			for i := range agents {
				agents[i].initialInTeam = &private
			}
		}
	}
	people := []crewTeamAgentsPerson{{UserID: t.OwnerID, Agents: agents}}
	if err := assignCrewTeamAgentIDsWithDefault(t, people, defaultKey); err != nil {
		return nil
	}
	agents = people[0].Agents
	name := crewPersonShortName(t.OwnerID)
	out := []crewTeamTabAgent{}
	for _, a := range agents {
		rule := t.agentRule(t.OwnerID, crewTeamRuleKey(ctx, t, t.OwnerID, a.ChatKey))
		row := crewTeamTabAgent{UserAvatarFields: avatarFieldsFor(t.OwnerID, t.ProjectID), ID: a.ID, Kind: t.Agents[a.ID].Kind, Key: a.ID, WatchKey: a.ChatKey, Name: a.Name, Fixed: "Only you", OwnerID: t.OwnerID, OwnerName: name, Mine: true, Place: apicontract.SidebarProjectLocation(a.Place), Tab: a.Tab,
			Uses: []crewTeamAgentUse{}, Features: rule.Features, Responsibilities: rule.Responsibilities, Icon: rule.Icon, WhenOthersAsk: rule.WhenOthersAsk, HasRule: rule.WhenOthersAsk != "", CanEditRule: true,
			WhenOthersLine: crewTeamWhenOthersLine(rule, name, true), Purpose: a.Purpose, Examples: a.Examples, CanSetPurpose: true,
			WhenAsks: crewTeamWhenAsksView(t, rule), QuestionsOnly: rule.QuestionsOnly}
		row.Setup = setups.setup(t, a, t.OwnerID, t.OwnerID, false)
		out = append(out, row)
	}
	return out
}

// crewTeamTabSyncFor is the shared folder's state for the viewer from this server: a teammate working on the website
// has their own copy here (crew_team_server_copy.go), so its real state is shown; everyone else sees the folder kept
// here. A Mac shows its own copy's state instead (TeamSyncPanel reads it from the Mac).
func crewTeamTabSyncFor(t crewTeam, viewer string) *crewTeamTabSync {
	if !t.On || !t.edits(viewer) {
		return nil
	}
	s, _ := readCrewTeamLedgerSummary(t.ProjectID, t.Folder, false)
	files := s.files
	// An open clash stays on the line, by file, until someone sorts it out (owner, 5 Nov).
	open := s.clashes
	clashLine := "no clashes"
	if len(open) > 0 {
		clashLine = crewTeamClashLine(open)
	}
	out := &crewTeamTabSync{Size: crewTeamSizeLabel(s.bytes)} // open clashes are on the line, not a failure
	if s.last.Path != "" {
		e := s.last
		if at, err := time.Parse(time.RFC3339Nano, e.At); err == nil {
			out.ChangedBy, out.ChangedAgo = crewPersonShortName(firstNonEmptyTrimmed(e.Author, e.Actor)), crewAccessAgo(at)
			out.Last = fmt.Sprintf("Last change %s by %s: %s", out.ChangedAgo, out.ChangedBy, e.Path)
		}
	}
	if _, onMac := t.memberMac(viewer); viewer != t.OwnerID && !onMac && crewRelayTwin(t.ProjectID) && t.Folder.ID != "" {
		if dir, err := crewTeamServerCopyDir(viewer, t.ProjectID, t.Folder.ID); err == nil {
			if p := crewTeamRoundFor(dir); p != nil {
				out.Line, out.Progress, out.State = crewAccessProgressLine(*p), p.toWire(), crewTeamSyncWord(crewTeamLocal{Downloaded: true}, false, false, p)
				return out
			}
			if b, err := readCrewTeamLocal(dir); err == nil {
				line, problem, attention := crewTeamCopyLine(b, t.Folder)
				out.Line, out.Problem, out.Attention = line+" · "+clashLine, out.Problem || problem, attention || len(open) > 0
				out.State, out.Stale = crewTeamSyncWord(b, out.Problem, out.Attention, nil), crewTeamSyncStale(b, out.Problem, time.Now())
				return out
			}
			out.Line, out.State = "Your copy is made when you first use this project · "+clashLine, "Not started"
			return out
		}
	}
	out.Line = fmt.Sprintf("Kept on the server · %d %s · %s", files, plural(files, "file", "files"), clashLine)
	out.Attention = len(open) > 0
	out.State = crewTeamSyncWord(crewTeamLocal{Downloaded: true}, false, out.Attention, nil)
	return out
}

// crewTeamSizeLabel is a folder size in one short word for the Team files row: "640 KB", "12 MB", "1.2 GB".
func crewTeamSizeLabel(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n < 1<<20:
		return fmt.Sprintf("%d KB", (n+1023)>>10)
	case n < 1<<30:
		return fmt.Sprintf("%d MB", (n+(1<<19))>>20)
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(1<<30))
	}
}

// crewTeamSyncWord is the Team files row's one word for a copy (the full line stays for Team › Files and the tooltip).
func crewTeamSyncWord(b crewTeamLocal, problem, attention bool, p *crewTeamRound) string {
	switch {
	case p != nil:
		if p.BytesTotal > 0 {
			return fmt.Sprintf("Syncing %d%%", min(100, p.BytesDone*100/p.BytesTotal))
		}
		return "Syncing"
	case problem:
		return "Stopped"
	case !b.Downloaded:
		return "Syncing"
	case attention:
		return "Needs a look"
	}
	return "Synced"
}

// crewTeamSyncStale is an amber note when a working copy has not been checked for over an hour; empty otherwise, so
// the row no longer shows "checked N min ago" on every normal line.
func crewTeamSyncStale(b crewTeamLocal, problem bool, now time.Time) string {
	at, err := time.Parse(time.RFC3339Nano, b.LastSynced)
	if problem || err != nil || now.Sub(at) < time.Hour {
		return ""
	}
	if h := int(now.Sub(at).Hours()); h < 48 {
		return fmt.Sprintf("Not checked for %d h", h)
	}
	return fmt.Sprintf("Not checked for %d days", int(now.Sub(at).Hours()/24))
}

// crewTeamCopyLine is one copy's sync state in plain words, and whether it is a problem: the one line the Mac app and
// the website show (a Mac's own copy from its status, a member's server copy from the Team tab), with what it leaves out.
// attention: not a failure, but worth a look (changes waiting to send, private-looking or too-large files left out).
func crewTeamCopyLine(b crewTeamLocal, folder crewTeamFolder) (string, bool, bool) {
	line, problem := crewTeamCopyState(b)
	attention := !problem && b.Downloaded && b.Status != "up_to_date"
	if b.Root != "" {
		op := b.onPurpose()
		skipped := 0
		for _, rel := range crewTeamSkipped(b.Root, folder) {
			if !op[rel] {
				skipped++
			}
		}
		if skipped > 0 {
			line += fmt.Sprintf(" · %d private-looking %s skipped", skipped, plural(skipped, "file", "files"))
			attention = true
		}
	}
	if n := len(b.TooLarge); n > 0 {
		line += fmt.Sprintf(" · %d %s over 64 MB not synced", n, plural(n, "file", "files"))
		attention = true
	}
	return line, problem, attention && !problem
}

func crewTeamCopyState(b crewTeamLocal) (string, bool) {
	files := fmt.Sprintf("%d %s", len(b.Files), plural(len(b.Files), "file", "files"))
	ago := ""
	if at, err := time.Parse(time.RFC3339Nano, b.LastSynced); err == nil {
		ago = crewAccessAgo(at)
	}
	switch {
	case b.Error != "":
		return "Can't sync: " + b.Error + " · trying again soon", true
	case b.Status == "up_to_date":
		return strings.TrimSuffix("Up to date · checked "+ago, " · checked ") + " · " + files, false
	case !b.Downloaded:
		return "Getting the shared files · " + files + " so far", false
	case ago != "":
		return "Changes waiting to send · last synced " + ago + " · " + files, false
	}
	return "Changes waiting to send · " + files, false
}

// New-agent sharing follows the existing Team registry policy.
const crewTeamAgentsLine = "New chats are shared with the Team: teammates can read them and ask agents that have a purpose. Make one Private in its row."

// crewTeamJoinedSharing gives a server project's own agents (its Team off) the sharing they have in the first Team that
// has the project in its Users, the same rows that Team's Share card changes, and names that Team. "" when there is none.
func crewTeamJoinedSharing(ctx context.Context, t crewTeam, viewer string, rows []crewTeamTabAgent) string {
	if IsLocalMode() || !crewLivesOnServer(t.ProjectID) {
		return ""
	}
	for _, jt := range crewTeamsJoinedBy(t.ProjectID) {
		byWatch := map[string]crewTeamTabAgent{}
		for _, a := range crewTeamTabFor(ctx, jt, viewer).Agents {
			if a.Mine && a.OnlineProject == t.ProjectID {
				byWatch[a.WatchKey] = a
			}
		}
		if len(byWatch) == 0 {
			continue
		}
		for i := range rows {
			if a, ok := byWatch[rows[i].WatchKey]; ok {
				rows[i].InTeam, rows[i].NeedsSetup = a.InTeam, a.NeedsSetup
				rows[i].Fixed = ""
			}
		}
		return crewTeamDisplayName(jt)
	}
	return ""
}

// crewTeamTabListsPaired: a teammate's chat that isn't a reach row (not in the Team for this viewer) is still listed
// while its owner is pairing it with this viewer, so the paired viewer's chat view has its pair (#6095).
func crewTeamTabListsPaired(t crewTeam, viewer, agentID string, now time.Time) bool {
	return t.chatInvite(agentID, viewer, now)
}
