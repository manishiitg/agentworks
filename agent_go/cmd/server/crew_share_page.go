package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// The share reply (owner, 9 Nov, approved mocks "Share a Crew" and "Share in Slack"; 11 Nov: Share split into Team and
// Online; 12 Nov: Share agents moved into Team › Agents): the Team option with its status, the Agents tab (people ask
// the viewer's agents), plus the Connections Slack bot rules. A project's functions are offered through bots, not here
// (owner, 8 Dec).
// Dashboards have their own Online tab (crew_dashboards_tab.go). The server writes every line, chip and
// status and says which controls this viewer may change; the page prints them and sends the person's change to the
// existing routes (Team save, people, agent-visibility, agent-rule, the Slack bot routes).
//
// It is its own reply, not part of /tab: /tab is re-read by every screen on each panel notice, and this page is
// needed only while it is open.

type crewShareOption = apicontract.CrewShareOption
type crewShareAsk = apicontract.CrewShareAsk
type crewShareChatOption = apicontract.CrewShareChatOption
type crewShareChatLevelOption = apicontract.CrewShareChatLevelOption
type crewShareAgent = apicontract.CrewShareAgent
type crewSharePage = apicontract.CrewSharePage
type crewShareSlack = apicontract.CrewShareSlack
type crewShareSlackRule = apicontract.CrewShareSlackRule

// crewShareSlackRules words today's rules: a channel @mention answers as the Crew's owner in a thread (Run mode, no
// changes to the Crew); a direct message runs as its sender with their own access, for people the Crew is shared with;
// guests, other workspaces and Slack emails that are not exactly one AgentWorks account are refused.
func crewShareSlackRules(owner bool) *crewShareSlack {
	as := "the project's owner"
	if owner {
		as = "you"
	}
	return &crewShareSlack{
		Rules: []crewShareSlackRule{
			{Allowed: true, Where: "In a channel:", Line: "anyone in that channel. It answers as " + as + ", in a thread; it can't change the project."},
			{Allowed: true, Where: "In a direct message:", Line: "people this project is shared with, as themselves, with their own access."},
			{Allowed: false, Line: "Guests, people from other Slack workspaces, and anyone whose Slack email isn't an AgentWorks account."},
		},
		Note: "Each Slack thread becomes its own chat in this project. Who the project is shared with is set under Team.",
	}
}

// crewSlackBotChoice is the Slack bot a Crew answers with, from the same /api/integrations/slack/bots reply its Slack
// settings print: the Crew menu's Slack bot row and the Share page's Slack option say the same thing.
type crewSlackBotChoice struct {
	// Allowed is false when this Crew may not use Slack bots (an administrator's limit).
	Allowed bool
	// Selected: a saved bot is chosen for this Crew.
	Selected                      bool
	ID, Name                      string
	Configured, Enabled, Verified bool
}

// Label is the chosen bot's state: Needs setup, Paused, Identity verified or Saved.
func (c crewSlackBotChoice) Label() string {
	switch {
	case !c.Configured:
		return "Needs setup"
	case !c.Enabled:
		return "Paused"
	case c.Verified:
		return "Identity verified"
	}
	return "Saved"
}

// Status is the Share page's Slack status: On · <bot> when a set-up, enabled bot is chosen, else Needs setup, Paused
// or Off.
func (c crewSlackBotChoice) Status() (string, bool) {
	switch {
	case !c.Selected:
		return "Off", false
	case !c.Configured:
		return "Needs setup", false
	case !c.Enabled:
		return "Paused", false
	}
	return "On · " + c.Name, true
}

func (api *StreamingAPI) crewSlackBotChoiceFor(r *http.Request, workspace string, vars map[string]string) (crewSlackBotChoice, error) {
	var data struct {
		Selected string `json:"selected_id"`
		Allow    *bool  `json:"allow_bots"`
		Bots     []struct {
			ID, Name            string
			Configured, Enabled bool
			Identity            struct {
				Name     string
				Verified bool
			}
		}
	}
	err := crewPanelRead(r, api.handleSlackVaultBots, http.MethodGet, "/api/integrations/slack/bots", vars, url.Values{"workspace_path": {workspace}, "profile_id": {"work"}}, nil, &data)
	choice := crewSlackBotChoice{Allowed: data.Allow == nil || *data.Allow}
	for _, b := range data.Bots {
		if b.ID != data.Selected {
			continue
		}
		name := b.Identity.Name
		if name == "" {
			name = b.Name
		}
		if name == "Default" {
			name = "Saved Slack bot"
		}
		choice.Selected, choice.ID, choice.Name = true, b.ID, name
		choice.Configured, choice.Enabled, choice.Verified = b.Configured, b.Enabled, b.Identity.Verified
		break
	}
	return choice, err
}

// crewShareSharedPerson is one person whose agents are shared with the viewer.
type crewShareSharedPerson = apicontract.CrewShareShared

// crewShareSharedEntry is one shared agent: its name, its status line, and what the viewer can do.
type crewShareSharedEntry = apicontract.CrewShareSharedEntry

// crewShareSharedWithYou lists the agents other people share with the viewer, from the Team tab's own rows. The viewer's rights come from the same rules the
// rows already carry (audience, chat_share); this adds no access. Each agent carries one status line, worded
// here: working shows its Doing post, waiting shows who it waits on, idle shows its last activity time.
func crewShareSharedWithYou(t crewTeam, viewer string, rows []crewTeamTabAgent, live crewTeamLiveView) []crewShareSharedPerson {
	out := []crewShareSharedPerson{}
	at := map[string]int{}
	person := func(id, name string) *crewShareSharedPerson {
		i, ok := at[id]
		if !ok {
			role := "Team member"
			if id == t.OwnerID {
				role = "Owner of this project"
			}
			out = append(out, crewShareSharedPerson{UserAvatarFields: avatarFieldsFor(id, t.ProjectID), Name: name, Role: role, Items: []crewShareSharedEntry{}})
			i = len(out) - 1
			at[id] = i
		}
		return &out[i]
	}
	status := map[string]crewTeamLiveAgent{}
	for _, a := range live.Agents {
		status[a.ID] = a
		if a.ChatKey != "" {
			status[a.ChatKey] = a
		}
	}
	for _, a := range live.Idle {
		status[a.ID] = a
		if a.ChatKey != "" {
			status[a.ChatKey] = a
		}
	}
	for _, a := range rows {
		if a.Mine || !a.InTeam {
			continue
		}
		found, ok := status[a.Key]
		if !ok {
			found, ok = status[a.WatchKey]
		}
		line := crewShareTeammateStatusLine(a, found, ok)
		p := person(a.OwnerID, a.OwnerName)
		switch {
		case a.Place == "mac" && a.StatusLabel == "Mac off" && p.Where == "":
			p.Where = "Mac off"
		case a.Place == "mac" && a.StatusLabel != "Mac off":
			p.Where = "Mac on"
		case a.Place != "mac" && p.Where == "":
			p.Where = "agents on the server"
		}
		entry := crewShareSharedEntry{Name: a.Name, Line: line, Purpose: strings.TrimSpace(a.Purpose), Working: a.Activity == "running", Watch: crewChatShareReadable(a.ChatShare), Address: a.Address, Key: firstNonEmptyTrimmed(a.WatchKey, a.Key), OwnerID: a.OwnerID, WorkContext: a.WorkContext, Overlaps: a.Overlaps}
		if registered, ok := t.Agents[a.Key]; ok {
			if crewAgentSelfForkAdmit(t, viewer, registered) == nil {
				entry.AgentID = registered.ID
			}
			entry.CopyLine = crewOfflineCopyLine(t, registered, viewer, time.Now())
		}
		if registered, ok := t.Agents[a.Key]; ok && registered.Kind == "terminal" {
			entry.TerminalAgentID = registered.ID
			entry.Key = "" // never open a native UUID through app-chat routing
		}
		p.Items = append(p.Items, entry)
	}
	return out
}

// crewShareTeammateStatusLine is the one status line under a teammate's agent: while it works its Doing post, while
// it waits who it waits on, otherwise its last activity time. Only me agents never reach here; a missing live row
// falls back to the row's own words, never to an invented state.
func crewShareTeammateStatusLine(row crewTeamTabAgent, live crewTeamLiveAgent, ok bool) string {
	switch row.Activity {
	case "running":
		if ok && live.Doing != "" {
			return live.Doing
		}
		return "Working"
	case "waiting":
		if ok && live.Waiting != "" {
			return live.Waiting
		}
		if row.StatusLabel != "" {
			return row.StatusLabel
		}
		return "Waiting"
	default:
		if ok && live.LastMessageAt != "" {
			if at, err := time.Parse(time.RFC3339, live.LastMessageAt); err == nil {
				return "Last active " + roughAgo(time.Since(at))
			}
		}
		if row.StatusLabel != "" {
			return row.StatusLabel
		}
		return "Idle"
	}
}

func crewShareModeOptions(onMac bool) []crewShareChatOption {
	team := "Teammates and their agents can ask it questions and hand it work."
	if onMac {
		team += " It answers while your Mac is on."
	}
	return []crewShareChatOption{
		{Value: crewShareOnlyMe, Label: "Only me", Line: "Only you can ask it or see its chat. Nothing is copied to the server."},
		{Value: crewShareTeam, Label: "Team", Line: team},
	}
}

// crewShareChatOptions are what teammates see of a shared agent's chat (#5143):
// Whole chat, Summaries only (server copy for the daily digest only), or Private (no server copy).
func crewShareChatOptions(onMac, hasOnlineProject bool) []crewShareChatLevelOption {
	whole := "Your exact chat. They can read it, catch up on it and fork it. It goes into the team digest."
	summaries := "They can ask it, but can't open or fork your chat. It's kept on the server only for the team digest, decisions and Catch me up."
	if !hasOnlineProject {
		summaries += " Without an online project, the Team owner's agent reads it for the digest."
	}
	private := "They can only ask it. Nothing is kept on the server, and it's left out of the digest and Catch me up."
	if onMac {
		whole = "Your exact chat. They can read it, catch up on it and fork it, even while your Mac is off. It goes into the team digest."
	}
	return []crewShareChatLevelOption{
		{Value: "whole", Label: "Whole chat", Line: whole},
		{Value: "summaries", Label: "Summaries only", Line: summaries},
		{Value: "private", Label: "Private", Line: private},
	}
}

// crewShareSource is where this Crew's actions are read: its function target and its workspace path (which its
// workflows' records name as their Crew).
type crewShareSource struct {
	target    triggerTarget
	workspace string
}

func (api *StreamingAPI) crewShareSourceFor(ctx context.Context, viewer, project string) (crewShareSource, bool) {
	if api.projectActions == nil || api.projectActions.registry == nil {
		return crewShareSource{}, false
	}
	profile, err := api.projectActions.registry.Resolve(crewProfileID, 0, viewer)
	if err != nil {
		return crewShareSource{}, false
	}
	binding, err := resolveCrewProjectBinding(ctx, viewer, profile, project, "")
	if err != nil {
		return crewShareSource{}, false
	}
	ws := binding.Binding.WorkspacePath
	return crewShareSource{workspace: ws, target: triggerTarget{Kind: triggerCallerCrew, Path: ws, CrewID: project, CrewProfile: crewProfileID, CrewOwner: binding.OwnerID}}, true
}

func (api *StreamingAPI) crewSharePageFor(r *http.Request, t crewTeam, viewer string) crewSharePage {
	ctx := r.Context()
	owner := viewer == t.OwnerID
	onMac := crewOwnerOnlineOfMacCrew(r, t.ProjectID, viewer)
	tab := crewTeamTabFor(ctx, t, viewer)
	page := crewSharePage{Agents: []crewShareAgent{}}

	// Agents: the viewer's own agents with Ask. A project's functions are offered to others through bots, not the
	// Team page (owner, 8 Dec): Team members already work in the project and ask its agents directly.
	dashWorkspace := ""
	if src, ok := api.crewShareSourceFor(ctx, viewer, t.ProjectID); ok {
		dashWorkspace = src.workspace
	}
	serverProject := !IsLocalMode() && crewLivesOnServer(t.ProjectID)
	serverSharedLine := ""
	if serverProject {
		if label := crewServerProjectSharedInLabel(t.ProjectID); label != "" {
			serverSharedLine = "Shared with " + label
		}
	}
	for _, a := range tab.Agents {
		if !a.Mine {
			continue
		}
		card := crewShareAgentCard(t, a, onMac)
		if serverProject {
			row := a
			card.Row, card.Members = &row, tab.People
			if serverSharedLine != "" {
				card.Line = serverSharedLine
			}
		}
		page.Agents = append(page.Agents, card)
	}
	for _, card := range page.Agents {
		if card.Ask != nil && card.Ask.CanEdit {
			page.AgentsSetupAsk = "Help me set up which of my agents are shared with the team and who can ask them: "
		}
	}
	page.SharedWithYou = crewShareSharedWithYou(t, viewer, tab.Agents, tab.Live)
	if len(page.Agents) == 0 {
		page.AgentsEmpty = "No agents to share yet."
	}

	// Slack lives under Connections on server projects (owner, 14 Nov; local Mac projects keep Slack as me only, 25 Nov);
	// this reply supplies the unchanged Who can talk to it rules used by that settings panel.
	if dashWorkspace != "" && !IsLocalMode() {
		if bot, err := api.crewSlackBotChoiceFor(r, dashWorkspace, nil); err == nil && bot.Allowed {
			page.Slack = crewShareSlackRules(owner)
		}
	}

	// The options, each with its status.
	teamStatus := "Off"
	if t.On {
		teamStatus = "On"
	}
	page.Options = []crewShareOption{
		{Key: "team", Title: "Team", Line: "People who work on this project with you: the same files and agents, each on their own copy.", Chips: []string{"for: teammates", "they can change things"}, Status: teamStatus, On: t.On},
	}
	anyOpen := false
	for i := range page.Options {
		page.Options[i].Open = page.Options[i].On
		anyOpen = anyOpen || page.Options[i].Open
	}
	if !anyOpen {
		page.Options[0].Open = true
	}
	return page
}

// handleCrewSharePage is GET /crew-teams/{project}/share: the Share page for the owner and everyone in the Team.
func (api *StreamingAPI) handleCrewSharePage(w http.ResponseWriter, r *http.Request) {
	t, claims, ok := crewTeamForTab(w, r, false)
	if !ok {
		return
	}
	started := time.Now()
	w.Header().Set("Cache-Control", "no-store")
	page := api.crewSharePageFor(r, t, claims.UserID)
	if elapsed := time.Since(started); elapsed >= 500*time.Millisecond {
		log.Printf("[CREW_SHARE] project=%s viewer=%s agents=%d elapsed_ms=%d", t.ProjectID, claims.UserID, len(page.Agents), elapsed.Milliseconds())
	}
	externalJSON(w, page)
}

// One plain description of the existing server choices; never an admission rule.
func crewShareAgentSummary(teamOn bool, a crewTeamTabAgent) string {
	if !teamOn || !a.InTeam {
		return "Only you and your agents can reach " + a.Name + "."
	}
	who := "Anyone on your team"
	if a.Audience == crewTeamAudienceChosen {
		names := []string{}
		for _, person := range a.People {
			names = append(names, person.Name)
		}
		if len(names) == 0 {
			return "Nobody else can ask " + a.Name + ". Pick the teammates who may ask."
		}
		who = strings.Join(names, ", ")
	}
	line := who + " can ask " + a.Name + ". "
	// No default limits (owner, 22 Nov): it helps them as it helps you; the owner's written rule is the only layer.
	if strings.TrimSpace(a.WhenOthersAsk) != "" {
		line += "It helps them as it helps you, following your limits when teammates ask. "
	} else {
		line += "It helps them as it helps you, using your files, tools and signed-in apps, personal ones included. "
	}
	if crewChatShareReadable(a.ChatShare) {
		line += "They can also read your chat."
	} else {
		line += "Your chat is private."
	}
	return line
}

// crewOfflineCopyLine says where an agent's chat copy on this server stands (owner, 29 Nov: "status of sync and size"),
// for its owner and teammates: it is what Fork and the chat while the agent is off read. "" when the agent isn't shared.
func crewOfflineCopyLine(t crewTeam, a crewTeamRegisteredAgent, viewer string, now time.Time) string {
	if wanted, err := crewOfflineAppWanted(t, a); err != nil || !wanted {
		if t.On && a.InTeam && a.Rule.ChatShare == crewChatShareAgent {
			return "Chat not copied to the server (private)"
		}
		return ""
	}
	whose := crewPersonShortName(a.OwnerID) + "'s"
	if a.OwnerID == viewer {
		whose = "your"
	}
	waiting := "Chat not on the server yet · " + whose + " Mac sends it while it is on"
	if a.Place != "mac" {
		waiting = "Chat not on the server yet · it is sent after the agent's next reply"
	}
	dir, err := crewOfflineDirectory(t.ProjectID, a.ID)
	if err != nil {
		return waiting
	}
	path := filepath.Join(dir, "history.json")
	info, err := os.Stat(path)
	if err != nil {
		return waiting
	}
	raw, err := os.ReadFile(path)
	var h crewOfflineHistory
	if err != nil || json.Unmarshal(raw, &h) != nil || h.Revision == 0 || h.SourceSize <= 0 {
		return waiting
	}
	if h.Offset < h.SourceSize {
		return fmt.Sprintf("Copying chat to the server · %d%% of %s", h.Offset*100/h.SourceSize, crewCopySize(h.SourceSize))
	}
	if crewChatShareSummariesOnly(a.Rule.ChatShare) {
		return "Kept on the server for the digest · synced " + crewTeamAgo(now.Sub(info.ModTime()))
	}
	return "Chat on the server · " + crewCopySize(h.SourceSize) + " · updated " + crewTeamAgo(now.Sub(info.ModTime()))
}

// crewCopySize is a chat size in plain units.
func crewCopySize(n int64) string {
	switch {
	case n < 1<<20:
		return fmt.Sprintf("%d KB", max(1, n>>10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}

// crewShareAgentCard is one of the viewer's own agents on the Share page and in its header menu, with its Team settings.
func crewShareAgentCard(t crewTeam, a crewTeamTabAgent, onMac bool) crewShareAgent {
	ask := &crewShareAsk{On: a.InTeam, CanChange: a.CanChange && !onMac, CanEdit: a.CanEditRule && !onMac,
		Title: "Share with the team", Line: "Not shared: only you and your agents can reach it.",
		ChatShare: a.ChatShare, Share: crewShareMode(a.InTeam, a.ChatShare), ShareOptions: crewShareModeOptions(a.Place == "mac" || a.Kind == "terminal"),
		ChatLevel: crewChatShareLevel(a.ChatShare), ChatPrivate: crewChatSharePrivate(a.ChatShare), ChatOptions: crewShareChatOptions(a.Place == "mac" || a.Kind == "terminal", len(t.Projects) > 0),
		RulesLabel: "Permissions…"}
	ask.Purpose, ask.Limits = strings.TrimSpace(a.Purpose), strings.TrimSpace(a.WhenOthersAsk)
	if registered, ok := t.Agents[a.Key]; ok {
		ask.CopyLine = crewOfflineCopyLine(t, registered, registered.OwnerID, time.Now())
	}
	if ask.CanEdit {
		ask.NeedsSetup = crewTeamAgentSetupMissing(ask.Purpose, ask.Limits) != ""
		ask.ChangeAsk = crewTeamSetupAsk("", ask.Purpose, ask.Limits)
		for i, option := range ask.ShareOptions {
			if ask.NeedsSetup && option.Value != crewShareOnlyMe {
				ask.ShareOptions[i].SetupAsk = crewTeamSetupAsk(option.Value, ask.Purpose, ask.Limits)
			}
		}
		ask.SetupAsk = "Explain your current Team sharing settings in plain words: who can ask you, whether you may act as me, and what they see of our chat. Offer changes that would help, but do not change anything unless I ask. "
	}
	if a.InTeam {
		ask.Line = "Teammates can ask " + a.Name + " for anything, as you would."
	}
	serverSharing := !IsLocalMode() && crewLivesOnServer(t.ProjectID)
	switch {
	case onMac:
		ask.Fixed = crewChangeOnMacLine(t.ProjectID)
	case !t.On && !serverSharing:
		ask.Line, ask.CanChange = "Turn on Team to share", false
	}
	ask.Summary = crewShareAgentSummary(t.On || serverSharing, a)
	if ask.SetupAsk != "" {
		ask.SetupAsk += "Current settings: " + ask.Summary
	}
	return crewShareAgent{Key: a.Key, Name: a.Name, Line: firstNonEmptyTrimmed(a.PlaceLabel, a.Detail), Ask: ask}
}
