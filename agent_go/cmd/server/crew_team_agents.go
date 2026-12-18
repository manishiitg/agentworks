package server

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	virtualtools "github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/virtual-tools"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A Team is a shared room (owner, 5 Nov, the decisions log): every member sees the agents each person put in the team,
// grouped by person, with whether that person's Mac is on. Agents stay their maker's; others only watch them and reach
// them from their own agents.

type crewTeamAgent struct {
	initialInTeam *bool
	ID            string `json:"id"`
	sessionID     string
	lastMessage   crewTeamMessagePreview
	WorkContext   *crewTeamWorkContext `json:"work_context,omitempty"`
	workFiles     []crewTeamWorkFileSet
	Tab           string   `json:"tab"`
	Name          string   `json:"name"`
	Purpose       string   `json:"purpose,omitempty"`
	Examples      []string `json:"examples,omitempty"`
	// Place is where it runs: "mac" (its maker's own machine) or "server" (published).
	Place       string `json:"place"`
	MachineKind string `json:"machine_kind,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
	ChatKey     string `json:"chat_key"`
	StatusLabel string `json:"status_label,omitempty"`
	// PlaceLabel is where an agent of the owner's Mac answers now and where its server copy stands (Always on,
	// crewMacPlaceLabel); PlaceTone colours it ("ok", "wait", "server" or ""); PlaceServer is set when the
	// server answers for it.
	PlaceLabel  string `json:"place_label,omitempty"`
	PlaceTone   string `json:"place_tone,omitempty"`
	PlaceServer bool   `json:"place_server,omitempty"`
	// InTeam: Pair with the Whole Team (read it with pairedWithWholeTeam; private, canRead and canBeAsked also use people/shared).
	InTeam bool `json:"in_team"`
	// Activity is "running" while a turn is going in it, "waiting" while it waits for its person (crew_team_activity.go),
	// "" otherwise.
	Activity     string `json:"activity,omitempty"`
	waitingSince time.Time
	lastWorkedAt time.Time
	// Address is how another agent messages it (send_message target), written here so no screen builds it.
	Address string `json:"address,omitempty"`
	// people, shared and askPeople: its saved Pair (chosen people), Share, and ask-only allowlist, for private / canRead / canBeAsked (#8197, #8781).
	people        []string
	pairExpiresAt string
	shared        bool
	askPeople  []string
	forkedFrom string
	worker     bool
}

// crewMacSocketOnline is whether this person's Mac serving the pair is connected, and the app version it said.
func crewMacSocketOnline(owner, project, pair string) (bool, string) {
	sock := crewMacSocketFor(owner, project, pair)
	if sock == nil {
		return false, ""
	}
	return true, sock.version
}

// crewTeamWaitingLabel is the row's line while an agent waits for its person to answer it.
func crewTeamWaitingLabel(name string, you bool) string {
	if you {
		return "Waiting for you"
	}
	return "Waiting for " + firstNonEmptyTrimmed(name, "its owner")
}

// One AgentBridge address works from a native CLI or an app chat.
// An online project's row is addressed under the account its chat runs as (its main owner), like its other agents.
func crewTeamAgentBridgeAddress(owner, id string) string {
	owner = crewTeamRowRunsAs(owner)
	if owner == "" || id == "" {
		return ""
	}
	return "agent:" + shareOwnerLabel(owner) + "/" + id
}

// crewTeamAgentAddress is the address of agent id, by its Team's project or by the online project its chat lives in.
func crewTeamAgentAddress(project, id string) string {
	if t, err := readCrewTeamReadOnly(project); err == nil {
		if a, ok := t.Agents[id]; ok {
			return crewTeamAgentBridgeAddress(a.OwnerID, id)
		}
	}
	if t, ok := crewTeamOfAgent(project, id); ok {
		return crewTeamAgentBridgeAddress(t.Agents[id].OwnerID, id)
	}
	return ""
}

// crewTeamAgentAddressIn is crewTeamAgentAddress when the caller already loaded t.
func crewTeamAgentAddressIn(t crewTeam, id string) string {
	if a, ok := t.Agents[id]; ok {
		return crewTeamAgentBridgeAddress(a.OwnerID, id)
	}
	if found, ok := crewTeamOfAgent(t.ProjectID, id); ok {
		return crewTeamAgentBridgeAddress(found.Agents[id].OwnerID, id)
	}
	return ""
}

type crewTeamAgentsPerson struct {
	UserID      string `json:"user_id"`
	Name        string `json:"name"`
	You         bool   `json:"you,omitempty"`
	Owner       bool   `json:"owner,omitempty"`
	MacOn       bool   `json:"mac_on"`
	MachineKind string `json:"machine_kind,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
	// AppVersion is the Mac app version their connected Mac reported ("" when off or from an older app).
	AppVersion string `json:"app_version,omitempty"`
	// Active is the people dot, ActiveLabel its words ("Active now · website", "Mac app connected", "Last seen 2 h ago · Windows app").
	Active      bool            `json:"active"`
	ActiveLabel string          `json:"active_label"`
	Agents      []crewTeamAgent `json:"agents"`
}

// defaultAgentName is a person's default agent as the Team names it, like any agent (owner, 25 Nov, #4046): the
// name its person gave it, else "Agent"; never an import label or the automatic chat title "<person> · Builder".
func defaultAgentName(name string, generated bool) string {
	name = strings.TrimSpace(name)
	if name == "" || generated || name == "Builder" || strings.HasSuffix(name, " · Builder") {
		return "Agent"
	}
	return name
}

// teamAgentsByPerson lists the team's in-team agents, the owner first: the owner's from this Crew's Mac, each member's
// from their own tabs in the server copy (they run on the server; Only me ones are left out for everyone else).
func teamAgentsByPerson(ctx context.Context, t crewTeam, caller string) []crewTeamAgentsPerson {
	return teamAgentsByPersonWithDefault(ctx, t, caller, crewOwnerDefaultAgentKeyCtx(ctx, t.ProjectID))
}

func teamAgentsByPersonWithDefault(ctx context.Context, t crewTeam, caller, defaultKey string) []crewTeamAgentsPerson {
	started := time.Now()
	labels := crewTeamPersonLabels(t)
	owner := crewTeamAgentsPerson{UserID: t.OwnerID, Name: labels[t.OwnerID], Owner: true, You: t.OwnerID == caller, Agents: []crewTeamAgent{}}
	onMac := crewRelayTwin(t.ProjectID)
	// Website tabs use the default agent's physical key, while AgentBridge
	// addresses it by project. Return the actual tab identity to the browser.
	if b, err := crewroot.ReadSync(t.ProjectID); err == nil && b != nil && b.Mode == "relay" && b.Side == "server" {
		owner.MacOn, owner.AppVersion = crewMacSocketOnline(t.OwnerID, t.ProjectID, b.PairID)
		owner.MachineKind, owner.MachineName = crewMachineForProject(t.ProjectID)
	}
	if !onMac {
		// A Crew that lives on the server (owner, 5 Nov): its owner's agents are server tabs, In team unless Only me.
		owner.Agents = memberTeamAgentsWithDefault(ctx, t, t.OwnerID, caller, defaultKey)
	}
	// The Mac conversations of the owner's agents, by tab, for what is running in them.
	ownerConversations := map[string]string{}
	ownerPreviews := map[string]crewTeamMessagePreview{}
	ownerWorkContexts := map[string]*crewTeamWorkContext{}
	ownerWorkFiles := map[string][]crewTeamWorkFileSet{}
	ownerForkedFrom := map[string]string{}
	ownerWorkers := map[string]bool{}
	ownerMachines := map[string]string{}
	if onMac {
		for _, tab := range crewMacTabsForTeam(ctx, t.OwnerID, t, caller) {
			ownerConversations[tab.Tab] = tab.ConversationID
			ownerPreviews[tab.Tab] = tab.crewTeamMessagePreview
			ownerWorkContexts[tab.Tab] = tab.WorkContext
			ownerWorkFiles[tab.Tab] = tab.WorkFiles
			ownerForkedFrom[tab.Tab] = tab.ForkedFrom
			ownerWorkers[tab.Tab] = tab.Worker
			ownerMachines[tab.Tab] = tab.MachineName
		}
	}
	// A shared agent whose tab is gone from the owner's Mac is left out: listing it registered it again right after
	// the Mac's answer pruned it, a new record every Team read (a deleted "New chat" churned the Team revision).
	ownerTabs, ownerTabsKnown := map[string]bool{}, false
	if onMac {
		var tabs []crewMacTeamTab
		if tabs, ownerTabsKnown = readPersonMacTabsForTeam(ctx, t.OwnerID, t, true); ownerTabsKnown {
			for _, tab := range tabs {
				ownerTabs[tab.Tab] = true
			}
		}
	}
	for _, agent := range readMacSharedAgents(t.ProjectID) {
		if !onMac || !t.seesAgent(caller, t.OwnerID, agent.Tab) {
			continue
		}
		if ownerTabsKnown && agent.Tab != macDefaultTab && !ownerTabs[agent.Tab] {
			logOnChangeEvery("crew_team|shared_missing|"+t.ProjectID+"|"+agent.Tab, logOnChangeSteady, "[CREW_TEAM] project=%s event=shared_agent_skipped tab=%s reason=not_on_mac", t.ProjectID, agent.Tab)
			continue
		}
		place := "mac"
		// Named like the left menu: its own name, never an email or a saved chat title.
		name := firstNonEmptyTrimmed(agent.Name, "Agent")
		if agent.Tab == macDefaultTab {
			name = defaultAgentName(agent.Name, false)
		}
		row := crewTeamAgent{lastMessage: ownerPreviews[agent.Tab], WorkContext: ownerWorkContexts[agent.Tab], workFiles: ownerWorkFiles[agent.Tab], Tab: agent.Tab, Name: name, Purpose: agent.Purpose, Examples: agent.Examples, Place: place, MachineKind: owner.MachineKind, MachineName: owner.MachineName, ChatKey: macSharedAgentChatKey(t.ProjectID, agent.Tab), InTeam: t.agentInTeam(t.OwnerID, agent.Tab), forkedFrom: ownerForkedFrom[agent.Tab], worker: ownerWorkers[agent.Tab]}
		if agent.Tab == macDefaultTab {
			row.ChatKey = defaultKey
		}
		if place == "mac" {
			// A machine agent is available only while its machine is connected.
			row.PlaceLabel, row.PlaceTone = crewMacPlaceLabelFor(owner.MacOn, caller == t.OwnerID, owner.MachineKind, owner.MachineName)
			if machine := ownerMachines[agent.Tab]; machine != "" {
				row.setMachine(machine, owner.MacOn)
			}
			row.PlaceServer = row.PlaceTone == "server"
			if !owner.MacOn && !row.PlaceServer {
				row.StatusLabel = crewMacOffStatusLabel(owner.MachineKind, owner.MachineName)
			}
		}
		if place == "mac" {
			if activity, since := crewMacConversationActivitySince(t.OwnerID, t.ProjectID, ownerConversations[agent.Tab]); owner.MacOn && activity != "" {
				row.Activity, row.waitingSince = activity, since
				if activity == "waiting" {
					row.StatusLabel = crewTeamWaitingLabel(owner.Name, owner.You)
				}
			}
		}
		row.lastWorkedAt = crewTeamAgentLastWorked(crewMacConversationLastWorkedAt(t.OwnerID, t.ProjectID, ownerConversations[agent.Tab]), row.lastMessage)
		owner.Agents = append(owner.Agents, row)
	}
	owner.Active, owner.ActiveLabel = teamActiveForProject(t.ProjectID, owner.UserID, owner.MacOn || (onMac && IsLocalMode()))
	out := []crewTeamAgentsPerson{owner}
	for _, p := range t.peopleRows() {
		if p.Invited || !crewTeamAccountActive(p.UserID) {
			continue
		}
		// Mac on only from their Mac's own connection: the server copy's sync is not the person being there.
		person := crewTeamAgentsPerson{UserID: p.UserID, Name: labels[p.UserID], You: p.UserID == caller}
		if pair, onMac := t.memberMac(p.UserID); onMac {
			// Their agents here work on their machine (crew_team_where.go): listed from it, marked when it is off.
			person.MacOn, person.AppVersion = crewMacSocketOnline(p.UserID, t.ProjectID, pair)
			person.MachineKind, person.MachineName = crewMachineForPerson(t, p.UserID)
			person.Agents = []crewTeamAgent{}
			for _, tab := range crewMacTabsForTeam(ctx, p.UserID, t, caller) {
				name := firstNonEmptyTrimmed(tab.Name, "Agent")
				if tab.Tab == macDefaultTab {
					name = defaultAgentName(tab.Name, false)
				}
				row := crewTeamAgent{initialInTeam: tab.InitialInTeam, lastMessage: tab.crewTeamMessagePreview, WorkContext: tab.WorkContext, workFiles: tab.WorkFiles, Tab: tab.Tab, Name: name, Purpose: tab.Purpose, Examples: tab.Examples, Place: "mac", MachineKind: person.MachineKind, MachineName: person.MachineName, ChatKey: crewMacTabRow(t.ProjectID, tab).ConversationKey, InTeam: !tab.OnlyMe, forkedFrom: tab.ForkedFrom, worker: tab.Worker}
				// The same chip as the owner's machine agents (owner, 6 Nov: Team members are equal).
				row.PlaceLabel, row.PlaceTone = crewMacPlaceLabelFor(person.MacOn, caller == p.UserID, person.MachineKind, person.MachineName)
				if tab.MachineName != "" {
					row.setMachine(tab.MachineName, person.MacOn)
				}
				row.PlaceServer = row.PlaceTone == "server"
				if !person.MacOn && !row.PlaceServer {
					row.StatusLabel = crewMacOffStatusLabel(person.MachineKind, person.MachineName)
				} else if activity, since := crewMacConversationActivitySince(p.UserID, t.ProjectID, tab.ConversationID); person.MacOn && activity != "" {
					row.Activity, row.waitingSince = activity, since
					if activity == "waiting" {
						row.StatusLabel = crewTeamWaitingLabel(person.Name, person.You)
					}
				}
				row.lastWorkedAt = crewTeamAgentLastWorked(crewMacConversationLastWorkedAt(p.UserID, t.ProjectID, tab.ConversationID), row.lastMessage)
				person.Agents = append(person.Agents, row)
			}
		} else {
			person.Agents = memberTeamAgentsWithDefault(ctx, t, p.UserID, caller, defaultKey)
		}
		person.Active, person.ActiveLabel = teamActiveForProject(t.ProjectID, p.UserID, person.MacOn)
		out = append(out, person)
	}
	out = append(out, crewTeamProjectPeople(ctx, t, caller)...) // online projects in the Team (#3664)
	if err := assignCrewTeamAgentIDsWithDefaultCtx(ctx, t, out, defaultKey); err != nil {
		log.Printf("[CREW_TEAM] project=%s event=agent_registry_unavailable reason=%q", t.ProjectID, err)
		return nil
	}
	terminalStates := map[string]struct {
		named namedMessageAgent
		err   error
	}{}
	var termLookup *crewTeamTerminalLookup
	useSharedLookup := false
	if scope := crewTeamRequestScopeFrom(ctx, caller); scope != nil && scope.termLookup != nil {
		termLookup = scope.termLookup
		useSharedLookup = true
	} else {
		termLookup = &crewTeamTerminalLookup{}
	}
	terminalCount := 0
	inactiveOnline := inactiveCrewProjectAgents(ctx, t)
	// The registry owns identity and admission. A cold/offline Mac discovery
	// read may omit runtime metadata, but must not remove a registered teammate.
	missingByPerson := make([][]crewTeamRegisteredAgent, len(out))
	var preloadTerminals []crewTeamRegisteredAgent
	pairNow := crewPairNow()
	for i := range out {
		seen := map[string]bool{}
		for _, a := range out[i].Agents {
			seen[a.ID] = true
		}
		var missing []crewTeamRegisteredAgent
		for _, a := range t.Agents {
			if a.OwnerID == out[i].UserID && !seen[a.ID] && (!a.private() || a.OwnerID == caller || t.chatInvite(a.ID, caller, pairNow)) && !crewFunctionTabKey(a.ChatKey) && !inactiveOnline[a.ID] {
				missing = append(missing, a)
				if !useSharedLookup && a.Kind == "terminal" {
					preloadTerminals = append(preloadTerminals, a)
				}
			}
		}
		slices.SortFunc(missing, func(a, b crewTeamRegisteredAgent) int { return strings.Compare(a.ID, b.ID) })
		missingByPerson[i] = missing
	}
	if !useSharedLookup {
		termLookup.preloadForTerminals(ctx, preloadTerminals)
	}
	for i := range out {
		for _, a := range missingByPerson[i] {
			row := crewTeamAgent{ID: a.ID, Tab: a.Tab, ChatKey: a.ChatKey, Name: a.Name, Purpose: a.Purpose, Examples: a.Examples, Place: a.Place}
			row.withSharing(t.withProjectRecord(a))
			if a.Kind == "terminal" {
				terminalCount++
				named, bindingErr := currentCrewTeamTerminalWithLookup(ctx, t, a, func() (string, bool) { return crewMacPairForTeam(a.OwnerID, t) }, termLookup)
				if bindingErr != nil && caller != a.OwnerID {
					continue
				}
				if bindingErr == nil {
					row.Address = "agent:" + shareOwnerLabel(a.OwnerID) + "/" + named.Name
					row.Examples = named.Examples
					row.WorkContext = terminalWorkContext(named.Attachment.Repository, named.Attachment.Branch, named.Attachment.ActivityAt)
				}
				terminalStates[a.ID] = struct {
					named namedMessageAgent
					err   error
				}{named, bindingErr}
				row.StatusLabel, row.Activity = crewTeamTerminalState(named, bindingErr, false, out[i].Name, out[i].UserID == caller)
				row.PlaceLabel = "Mac · offline"
				if row.StatusLabel != "Offline" {
					row.PlaceLabel, row.PlaceTone = "Mac · online", "ok"
				}
			} else {
				row.Address = crewTeamAgentAddressIn(t, a.ID)
			}
			out[i].Agents = append(out[i].Agents, row)
		}
	}
	now := time.Now()
	waits := map[string]crewTeamWait{}
	if store, err := termLookup.ensureSnapshot(ctx); err == nil {
		waits = crewTeamMessageWaitStartsWithSnapshotCtx(ctx, t.ProjectID, out, store)
	}
	snapAgents, storeReads, claimsReads, oauthBatches, patBatches := termLookup.stats()
	logAtMostEvery("crew_team_agents_build|"+t.ProjectID, logOnChangeSteady, "[CREW_TEAM] project=%s event=agents_build people=%d terminals=%d snapshot_agents=%d store_reads=%d claims_reads=%d oauth_batches=%d pat_batches=%d ms=%d", t.ProjectID, len(out), terminalCount, snapAgents, storeReads, claimsReads, oauthBatches, patBatches, time.Since(started).Milliseconds())
	ownerOf := map[string]string{} // chat key -> its person's name, to say who a wait is on
	for _, person := range out {
		for _, agent := range person.Agents {
			ownerOf[agent.ChatKey] = person.Name
		}
	}
	for i := range out {
		for j := range out[i].Agents {
			agent := &out[i].Agents[j]
			if terminal, ok := terminalStates[agent.ID]; ok {
				// Last worked is a turn's time (busy, or the Stop hook's idle); a chat merely starting is not work.
				if terminal.err == nil && (terminal.named.Attachment.Activity == "busy" || terminal.named.Attachment.Activity == "idle") {
					agent.lastWorkedAt = terminal.named.Attachment.ActivityAt
				}
				wait, waiting := waits[agent.ChatKey]
				agent.StatusLabel, agent.Activity = crewTeamTerminalState(terminal.named, terminal.err, waiting && !agent.private() && crewTeamLiveActivity("waiting", wait.Since, out[i].UserID == caller, now) == "waiting", out[i].Name, out[i].UserID == caller)
				if agent.Activity == "waiting" {
					agent.waitingSince = wait.Since
				}
				crewTeamPresenceNote(t.ProjectID, out[i].UserID, out[i].UserID == caller, *agent)
				continue
			}
			if wait, ok := waits[agent.ChatKey]; ok && !agent.private() && agent.Activity == "" {
				agent.Activity, agent.waitingSince = "waiting", wait.Since
				agent.StatusLabel = "Waiting for a teammate's reply"
				if name := ownerOf[wait.On]; name != "" && name != out[i].Name {
					agent.StatusLabel = "Waiting for " + name + "'s reply"
				}
			}
			before := agent.Activity
			agent.Activity = crewTeamLiveActivity(before, agent.waitingSince, out[i].UserID == caller, now)
			if before == "waiting" && agent.Activity == "" {
				agent.StatusLabel = ""
			}
			crewTeamPresenceNote(t.ProjectID, out[i].UserID, out[i].UserID == caller, *agent)
		}
		// The caller's own agents in an online project stay listed when not shared, as their others do (#6792).
		// A teammate's list is only what the saved record lets the caller use (#8197): agents with "Let the Team ask
		// it" on, or paired with the caller. Never a row's own flag, which an older Mac app may still report as Team.
		if !t.ownsAgentRow(caller, out[i].UserID) {
			pairNow := crewPairNow()
			hidden := 0
			out[i].Agents = slices.DeleteFunc(out[i].Agents, func(a crewTeamAgent) bool {
				if t.chatInvite(a.ID, caller, pairNow) {
					return false
				}
				if saved, ok := t.sharedAgent(a.ID); ok && saved.canBeAsked(caller) {
					return false
				}
				hidden++
				return true
			})
			// A row the caller may only ask (Share, no Pair with them) keeps its public card: name, line, examples and
			// the Team issue it works on. Its chat preview, changed files and other work details stay with the people
			// its Pair lets read the chat (#8444).
			askOnly := crewTeamKeepAskOnlyCards(t, caller, out[i].Agents, pairNow)
			logTeammateRows(t.ProjectID, caller, out[i].UserID, len(out[i].Agents), askOnly, hidden)
		}
	}
	return out
}

// Count real filtering decisions, not empty roster slots or successful polls.
// Record the transition back to no hidden agents once, without a refusal reason.
func logTeammateRows(project, viewer, person string, shown, askOnly, hidden int) {
	key := "teammate_rows|" + project + "|" + viewer + "|" + person
	if hidden == 0 {
		if _, hadHidden := logOnChangeLast.LoadAndDelete(key); !hadHidden {
			return
		}
	}
	const line = "[CREW_TEAM] event=teammate_rows project=%s viewer=%s person=%s shown=%d ask_only=%d hidden=%d"
	if hidden == 0 {
		log.Printf(line, teamLogID(project), teamLogID(viewer), teamLogID(person), shown, askOnly, hidden)
		return
	}
	logOnChangeEvery(key, 0, line+" reason=not_shared", teamLogID(project), teamLogID(viewer), teamLogID(person), shown, askOnly, hidden)
}

// Legacy user IDs may be email addresses. Keep a stable correlation key without exposing the address.
func teamLogID(value string) string {
	if strings.ContainsAny(value, "@\r\n") {
		return shortHash(value)
	}
	return value
}

// crewTeamKeepAskOnlyCards reduces each teammate row the caller may ask but not read to its public card; it returns
// how many it reduced.
func crewTeamKeepAskOnlyCards(t crewTeam, caller string, rows []crewTeamAgent, now time.Time) int {
	n := 0
	for i := range rows {
		if t.chatInvite(rows[i].ID, caller, now) {
			continue
		}
		if saved, ok := t.sharedAgent(rows[i].ID); ok && saved.canRead(caller) {
			continue
		}
		rows[i].keepPublicCardOnly()
		n++
	}
	return n
}

// keepPublicCardOnly drops what only the agent's chat readers may see: its last message, the files it changed and work
// details beyond the Team issue it is on.
func (a *crewTeamAgent) keepPublicCardOnly() {
	a.lastMessage, a.workFiles = crewTeamMessagePreview{}, nil
	if a.WorkContext != nil {
		if a.WorkContext.TeamIssue && a.WorkContext.IssueRef != "" {
			a.WorkContext = &crewTeamWorkContext{IssueRef: a.WorkContext.IssueRef, IssueURL: a.WorkContext.IssueURL, TeamIssue: true}
		} else {
			a.WorkContext = nil
		}
	}
}

// memberTeamAgents are one person's own tabs in this Crew's server copy that the caller may see.
func memberTeamAgents(ctx context.Context, t crewTeam, member, caller string) []crewTeamAgent {
	return memberTeamAgentsWithDefault(ctx, t, member, caller, crewOwnerDefaultAgentKeyCtx(ctx, t.ProjectID))
}

func memberTeamAgentsWithDefault(ctx context.Context, t crewTeam, member, caller, ownerDefaultKey string) []crewTeamAgent {
	project := t.ProjectID
	out := []crewTeamAgent{}
	// A single registry snapshot supplies both chat bindings and display identities.
	// The default agent was already validated by the request; no per-chat manifest/action loads.
	doc, err := readCrewConversationRegistryDocScoped(ctx, member)
	if err != nil {
		return out
	}
	defaultKey := crewOwnerDefaultChatKey(project, member)
	if member == t.OwnerID {
		defaultKey = ownerDefaultKey
	}
	// Read the existing authoritative queue once for these registered chats;
	// never transfer the question text or options into Team activity.
	pending := map[string]time.Time{}
	for _, request := range virtualtools.GetHumanFeedbackStore().ListPending(time.Now()) {
		if previous, ok := pending[request.SessionID]; !ok || request.CreatedAt.Before(previous) {
			pending[request.SessionID] = request.CreatedAt
		}
	}
	prefix := productConversationRegistryEntryKey(crewProfileID, project) + codeChatSideMarker
	for entryKey, record := range doc.Entries {
		if !strings.HasPrefix(entryKey, prefix) || strings.Contains(strings.TrimPrefix(entryKey, prefix), ":") {
			continue
		}
		identity := doc.Agents[entryKey]
		if !t.seesAgent(caller, member, record.ConversationKey) || record.SessionID == "" || hiddenFromTabStrip(record.ConversationKey) || crewFunctionTabKey(record.ConversationKey) {
			continue
		}
		_, tab, side := strings.Cut(record.ConversationKey, codeChatSideMarker)
		if !side {
			continue // the Crew's own default agent record and Builder chats are not this member's agents
		}
		// Named like the left menu (sideChatsFor): every agent by its own name, their default one "Agent" until renamed;
		// never a raw chat title or an email.
		name := firstNonEmptyTrimmed(identity.Name, "Agent")
		if record.ConversationKey == defaultKey {
			name, tab = defaultAgentName(identity.Name, identity.GeneratedName), macDefaultTab
		}
		activity := ""
		if crewServerChatRunning(record.SessionID) {
			activity = "running"
		}
		since, waiting := pending[record.SessionID]
		label := ""
		if waiting {
			activity, label = "waiting", crewTeamWaitingLabel(crewPersonShortName(member), member == caller)
		}
		out = append(out, crewTeamAgent{Tab: tab, Name: name, Purpose: identity.Purpose, Examples: identity.Examples, Place: "server", ChatKey: record.ConversationKey, sessionID: record.SessionID, lastWorkedAt: crewServerChatLastWorkedAt(record.SessionID), InTeam: t.agentInTeam(member, record.ConversationKey), Activity: activity, waitingSince: since, StatusLabel: label, PlaceLabel: crewServerAgentPlaceLabel, forkedFrom: crewTeamParentTab(project, defaultKey, identity.ForkedFrom), worker: identity.workerOn()})
	}
	return out
}

func crewTeamParentTab(project, defaultKey, forkedFrom string) string {
	forkedFrom = strings.TrimSpace(forkedFrom)
	if forkedFrom == "" {
		return ""
	}
	if forkedFrom == defaultKey || forkedFrom == project {
		return macDefaultTab
	}
	if base, tab, hasSide := strings.Cut(forkedFrom, codeChatSideMarker); hasSide && base == project && tab != "" {
		return tab
	}
	return ""
}

// handleCrewTeamAgents is the team's agents for one of its members (invited people and others get nothing).
func (api *StreamingAPI) handleCrewTeamAgents(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, false) {
		externalError(w, 403, "team_forbidden", "Use your own account to open this team.")
		return
	}
	t, err := readCrewTeam(project)
	if err != nil || !t.member(claims.UserID) || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) {
		externalError(w, 403, "team_forbidden", "This team is not shared with you. Ask its owner to add you.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, map[string]any{"project_id": project, "name": t.Name, "people": teamAgentsByPerson(r.Context(), t, claims.UserID)})
}

// crewPersonShortName is how a person is named in a Team: their short name (tester-b), never their email.
func crewPersonShortName(userID string) string {
	return strings.SplitN(strings.TrimSpace(shareOwnerLabel(userID)), "@", 2)[0]
}

// crewServerAgentPlaceLabel is the status of an agent that lives on the server: it answers any time (the same row as a Mac
// agent, with no automatic server stand-in for a Mac agent.
const crewServerAgentPlaceLabel = "Runs on the server, always available"

// crewMacPlaceLabel never claims a server copy is answering for a Mac agent.
func crewMacPlaceLabel(on, yours bool) (string, string) {
	return crewMacPlaceLabelFor(on, yours, "", "")
}

func crewMacPlaceLabelFor(on, yours bool, kind, name string) (string, string) {
	if isLinuxMachineKind(kind) {
		label := machineDisplayLabel(kind, name)
		if on {
			return "On " + label, "ok"
		}
		return label + " off", ""
	}
	if on {
		if yours {
			return "On your Mac", "ok"
		}
		return "On their Mac", "ok"
	}
	return "Mac off", ""
}

// setMachine says the agent runs on an SSH machine its person's Mac is connected to, reached only while that Mac is on.
func (a *crewTeamAgent) setMachine(name string, macOn bool) {
	a.MachineKind, a.MachineName = "linux", name
	a.PlaceLabel, a.PlaceTone = crewMacPlaceLabelFor(macOn, false, "linux", name)
}

func crewMacOffStatusLabel(kind, name string) string {
	if isLinuxMachineKind(kind) {
		return machineDisplayLabel(kind, name) + " off"
	}
	return "Mac off"
}

func isCrewMacOffStatusLabel(label string) bool {
	return label == "Mac off" || strings.HasSuffix(label, " off")
}

// crewTeamPresenceLast is each Team agent's last projected activity, so [TEAM_PRESENCE] logs transitions only (the
// projection runs on every Team read). Bounded by the number of Team agents on the server.
var crewTeamPresenceLast sync.Map // project + agent -> *crewPresenceViews

type crewPresenceViews struct {
	mu                      sync.Mutex
	maker, peer, lastLogged string
}

// The same Mac agent can look busy to its owner and idle to a teammate.
// Alternating polls must neither manufacture transitions nor double-log a
// real transition when the two views agree (#6320, #8534).
func (v *crewPresenceViews) changed(mine bool, state string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	view := &v.peer
	if mine {
		view = &v.maker
	}
	if *view == state {
		return false
	}
	*view = state
	if v.lastLogged == state {
		return false
	}
	v.lastLogged = state
	return true
}

// crewTeamPresenceNote logs when a Team agent's projected working state changes, and from which source, so a report
// like "No teammates working now" can be traced against the Mac's [CREW_RELAY] turn lines. IDs only, no text.
func crewTeamPresenceNote(project, person string, mine bool, a crewTeamAgent) {
	source := "server_turn"
	switch {
	case isCrewMacOffStatusLabel(a.StatusLabel) || a.StatusLabel == "Offline":
		source = "mac_off"
	case strings.HasPrefix(a.PlaceLabel, "Mac · "): // a joined terminal's state (crewTeamTerminalState)
		source = "terminal_hook"
	case a.Place == "mac":
		source = "mac_relay"
	}
	if a.Activity == "waiting" && strings.HasPrefix(a.StatusLabel, "Waiting for") {
		source = "team_message"
	}
	agentID := firstNonEmptyTrimmed(a.ID, a.ChatKey)
	sharedKey := project + "\x00" + agentID
	views, ok := crewTeamPresenceLast.Load(sharedKey)
	if !ok {
		views, _ = crewTeamPresenceLast.LoadOrStore(sharedKey, &crewPresenceViews{})
	}
	// Idle is one state whatever its source: a Mac flapping between off and on kept re-logging idle/mac_off and
	// idle/mac_relay for every agent (log check 7 Dec). Working and waiting still log their source.
	activity := firstNonEmptyTrimmed(a.Activity, "idle")
	state := activity
	if state != "idle" {
		state += "/" + source
	}
	if !views.(*crewPresenceViews).changed(mine, state) {
		return
	}
	log.Printf("[TEAM_PRESENCE] project=%s person=%s agent=%s activity=%s source=%s maker_view=%t place=%s machine_kind=%s", project, logUsernameForUserID(person), agentID, activity, source, mine, firstNonEmptyTrimmed(a.Place, "server"), firstNonEmptyTrimmed(a.MachineKind, "none"))
}

// crewTeamAgentLastWorked is a Mac agent's latest work: the live stream's time, or its last message as the Mac reports it.
// The stream is known only once watched since the server started, so right after a restart every agent tied at zero
// and the digest picked the first one listed, a never-used default chat (#5273).
func crewTeamAgentLastWorked(live time.Time, preview crewTeamMessagePreview) time.Time {
	if at, err := time.Parse(time.RFC3339Nano, preview.LastMessageAt); err == nil && at.After(live) {
		return at
	}
	return live
}
