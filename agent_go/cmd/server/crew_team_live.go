package server

import (
	"context"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// The Monitor's Team view (PLAT-746-926): names, identity, the server's live
// state, each teammate's presence and an agent's own Doing post (the same post
// teammates read). A last-message excerpt is included only for a
// current In-team agent whose chat is Live, never Only me or Just-the-agent.
// Excerpts are visible text only, secret-redacted before shortening.
type crewTeamLiveAgent = apicontract.TeamLiveAgent

// crewTeamLivePerson is one admitted person (own device metadata is owner-only): whether they are active now ("Active now · Mac app", "Mac app connected", or the
// web") or when they were last seen, from the same reading as the Team tab's people dots.
type crewTeamLivePerson = apicontract.TeamLivePerson
type crewTeamLiveView struct {
	lastWorkedAt   time.Time
	Work           *crewTeamMonitorWork        `json:"work,omitempty"`
	Overview       *crewTeamOverview           `json:"overview,omitempty"`
	ProjectID      string                      `json:"project_id"`
	LocalProjectID string                      `json:"local_project_id,omitempty"`
	Connection     string                      `json:"connection,omitempty"`
	Name           string                      `json:"name"`
	Needs          []*crewWorkNeed             `json:"needs,omitempty"`
	PairRequests   []crewTeamPairRequestView   `json:"pair_requests,omitempty"`
	ForkOffers     []apicontract.TeamForkOffer `json:"fork_offers,omitempty"`
	Recent         *crewTeamFeedItem           `json:"recent,omitempty"`
	Network        string                      `json:"network,omitempty"`
	NetworkID      string                      `json:"network_id,omitempty"`
	Agents         []crewTeamLiveAgent         `json:"agents"`
	Idle           []crewTeamLiveAgent         `json:"idle"`
	People         []crewTeamLivePerson        `json:"people"`
	Summary        string                      `json:"summary"`
}

func (item *crewTeamFeedItem) toWire() *apicontract.TeamFeedItem {
	if item == nil {
		return nil
	}
	return &apicontract.TeamFeedItem{
		UserAvatarFields: item.userAvatarFields,
		Private:          item.Private,
		ID:               item.ID,
		Kind:             item.Kind,
		At:               item.At,
		Person:           item.Person,
		Title:            item.Title,
		Verb:             item.Verb,
		Line:             item.Line,
		Why:              item.Why,
		State:            item.State,
		StateLine:        item.StateLine,
		Bridge:           item.Bridge,
		Task:             item.Task,
		TaskTitle:        item.TaskTitle,
		TaskState:        item.TaskState,
		Today:            item.Today,
		Unseen:           item.Unseen,
		CLI:              item.CLI,
	}
}

func (v crewTeamLiveView) toWire() *apicontract.TeamLiveView {
	return &apicontract.TeamLiveView{
		Work:           v.Work,
		Overview:       v.Overview.toWire(),
		ProjectID:      v.ProjectID,
		LocalProjectID: v.LocalProjectID,
		Connection:     v.Connection,
		Name:           v.Name,
		Needs:          v.Needs,
		PairRequests:   v.PairRequests,
		ForkOffers:     v.ForkOffers,
		Recent:         v.Recent.toWire(),
		Network:        v.Network,
		NetworkID:      v.NetworkID,
		Agents:         v.Agents,
		Idle:           v.Idle,
		People:         v.People,
		Summary:        v.Summary,
	}
}

// Input has already passed current Team membership/In-team admission and the
// one live wait cutoff in teamAgentsByPersonWithDefault. Both open and unopened
// Crews use this projection; a screen never computes a teammate's state.
func crewTeamLiveFor(ctx context.Context, t crewTeam, people []crewTeamAgentsPerson, viewer string) crewTeamLiveView {
	return crewTeamLiveFrom(ctx, t, people, viewer, nil)
}

// crewTeamLiveDetail carries per-request projections already built during
// crewTeamLiveDetailedFrom so crewTeamTabFor reuses them without repeating
// activity-post, message-preview, work-context, or runtime-label reads (#7004).
type crewTeamLiveDetail struct {
	preview     func(string, crewTeamAgent) crewTeamMessagePreview
	workContext func(string, crewTeamAgent) *crewTeamWorkContext
	overlaps    map[string][]crewTeamOverlap
	labels      map[string]crewTeamPanelRuntime
}

// crewTeamLiveFrom takes reach rows already resolved for this viewer and request (the Team tab
// resolves them once for the header and the panel, #2965 speed); nil resolves them here.
func crewTeamLiveFrom(ctx context.Context, t crewTeam, people []crewTeamAgentsPerson, viewer string, reachRows []crewTeamReachableAgent) crewTeamLiveView {
	live, _ := crewTeamLiveDetailedFrom(ctx, t, people, viewer, reachRows)
	return live
}

func crewTeamLiveDetailedFrom(ctx context.Context, t crewTeam, people []crewTeamAgentsPerson, viewer string, reachRows []crewTeamReachableAgent) (crewTeamLiveView, crewTeamLiveDetail) {
	project := t.ProjectID
	out := crewTeamLiveView{ProjectID: t.ProjectID, Name: t.Name, Agents: []crewTeamLiveAgent{}, Idle: []crewTeamLiveAgent{}, People: []crewTeamLivePerson{}}
	if !crewTeamReachOpen(t, viewer) {
		return out, crewTeamLiveDetail{}
	}
	posts := crewTeamActivityPostsForCtx(ctx, t, viewer)
	activity := crewTeamActivityForWithPosts(ctx, t, viewer, &posts)
	out.Recent = activity.CollapsedItem
	out.Needs = activity.Needs
	pairNow := time.Now().UTC()
	out.PairRequests = t.pendingPairRequestsForOwner(viewer, pairNow)
	out.ForkOffers = crewTeamForkOffersFor(t, viewer, pairNow)
	doing := posts.Doing
	preview := crewTeamAgentMessagePreviews(ctx, t, posts)
	workContext := crewTeamAgentWorkContexts(ctx, t, viewer)
	overlaps := crewTeamComputeOverlaps(ctx, t, people, viewer, workContext)
	// Teammates' agents come only from the one reach answer (the right panel, bridge discovery and admission use the
	// same rows), so the header can never count an agent the panel or AgentBridge would refuse.
	reach := map[string]bool{}
	reachByID := map[string]crewTeamReachableAgent{}
	reachable, terminals := 0, 0
	runtime := crewTeamTabReply{Team: t}
	if reachRows == nil {
		reachRows = crewTeamReachableFrom(ctx, t, viewer, people)
	}
	for _, row := range reachRows {
		runtime.Reachable = append(runtime.Reachable, crewTeamPanelReach{TeamReachableAgent: row})
		reachable++
		if row.Kind == "agent" {
			reach[row.ID] = true
			reachByID[row.ID] = row
			if a, ok := t.Agents[row.ID]; ok && a.Kind == "terminal" {
				terminals++
			}
		}
	}
	for _, person := range people {
		if person.UserID == viewer {
			for _, agent := range person.Agents {
				runtime.Agents = append(runtime.Agents, crewTeamTabAgent{ID: agent.ID, OwnerID: viewer, Key: agent.ChatKey, Mine: true, Address: agent.Address})
			}
		}
	}
	crewTeamPanelRuntimeForTeam(ctx, t, viewer, &runtime)
	labels := map[string]crewTeamPanelRuntime{}
	for _, row := range runtime.Reachable {
		labels[row.ID] = row.TeamPanelRuntime
	}
	for _, row := range runtime.Agents {
		labels[row.ID] = row.TeamPanelRuntime
	}
	for _, person := range people {
		own := person.UserID == viewer
		onMac := crewTeamAgentOnMac(t, person.UserID)
		face := crewTeamLivePerson{UserAvatarFields: avatarFieldsFor(person.UserID, project), UserID: person.UserID, Name: person.Name, Online: person.Active, Line: person.ActiveLabel, You: own, MachineKind: person.MachineKind}
		if own {
			face.Name = "You"
			pair, _ := t.memberMac(viewer)
			if viewer == t.OwnerID {
				if b, e := crewroot.ReadSync(project); e == nil && b != nil && b.Side == "server" {
					pair = b.PairID
					face.Device, face.MacName = b.MacID, b.MacName
					if face.MachineKind == "" {
						face.MachineKind = b.MachineKind
					}
				}
			}
			face.Device, face.MacName = crewMacDisplayIdentity(viewer, project, pair, face.Device, face.MacName)
			if face.MacName != "" {
				face.Name = "You (" + face.MacName + ")"
			}
		}
		out.People = append(out.People, face)
		// The viewer's own agents in an online project of the Team are theirs here too, as on the Team tab (#6102).
		ownRows := own || crewTeamProjectOwnedBy(t, person.UserID, viewer)
		if ownRows && !own && len(person.Agents) > 0 {
			logOnChange("live_own_online|"+project+"|"+viewer+"|"+person.UserID, "[CREW_TEAM] project=%s event=live_own_online_rows viewer=%s owner=%s agents=%d", project, viewer, person.UserID, len(person.Agents))
		}
		for _, agent := range person.Agents {
			post := doing[agent.ID]
			if agent.ID == "" {
				post = doing[agent.ChatKey]
			}
			pairedForViewer := !ownRows && t.canWrite(agent.ID, viewer, pairNow)
			if !ownRows && !t.chatInvite(agent.ID, viewer, pairNow) && (!agent.InTeam || !reach[agent.ID]) {
				continue
			}
			row := crewTeamLiveAgent{Purpose: agent.Purpose, Examples: agent.Examples, You: ownRows, Device: face.Device, MacName: firstNonEmptyTrimmed(face.MacName, agent.MachineName), MachineKind: firstNonEmptyTrimmed(agent.MachineKind, face.MachineKind), CLI: labels[agent.ID].CLI, Engine: labels[agent.ID].Engine, UserAvatarFields: avatarFieldsFor(person.UserID, project), Private: post.Private, ID: agent.ID, OwnerID: person.UserID, Tab: agent.Tab, ChatKey: agent.ChatKey, Name: agent.Name, Person: face.Name, Activity: agent.Activity}
			if row.ID == "" {
				row.ID = row.ChatKey
			}
			if registered, ok := t.Agents[agent.ID]; ok {
				if !ownRows {
					row.CanFork = crewAgentSelfForkAdmit(t, viewer, registered) == nil
					if rRow, ok := reachByID[agent.ID]; ok {
						row.Online, row.Place = rRow.Online, rRow.Place
					} else if t.chatInvite(agent.ID, viewer, pairNow) {
						row.Place = agent.Place
						row.Online = agent.Place != "mac" || person.MacOn
					}
					row.WatchKey = agent.ChatKey
					if person.Owner && onMac && agent.Tab == macDefaultTab {
						row.WatchKey = crewMacTabRow(t.ProjectID, crewMacTeamTab{Person: person.UserID, Tab: macDefaultTab}).ConversationKey
					}
					row.CanPairWrite = pairedForViewer && registered.Kind != "terminal"
				} else {
					row.Place = agent.Place
					row.Online = agent.Place != "mac" || person.MacOn
					row.WatchKey = agent.ChatKey
					row.CanPairWrite = registered.Kind != "terminal" && t.pairViewFor(agent.ID, pairNow) != nil
				}
				if row.CanPairWrite {
					row.Pair = t.pairViewForViewer(agent.ID, viewer, pairNow)
					row.PairScope, row.PairNames = t.pairDisplayNames(agent.ID, pairNow)
					row.PresenceCount = len(crewChatPresence.snapshotFor(project, agent.ID, viewer))
				}
			}
			row.Label = row.Person + " · " + row.Name
			row.SidebarMessagePreview = preview(person.UserID, agent)
			row.WorkContext = workContext(person.UserID, agent)
			row.Overlaps = overlaps[row.ID]
			// Only admitted agents contribute work recency. No presence or file mtimes.
			for _, at := range []time.Time{agent.lastWorkedAt, post.At, agent.waitingSince} {
				if at.After(out.lastWorkedAt) {
					out.lastWorkedAt = at
				}
			}
			if at, err := time.Parse(time.RFC3339Nano, row.LastMessageAt); err == nil && at.After(out.lastWorkedAt) {
				out.lastWorkedAt = at
			}
			if row.Activity == "running" || row.Activity == "waiting" {
				row.Doing = post.Line
			}
			if row.Activity == "running" {
				row.Label += " working"
				out.Agents = append(out.Agents, row)
			} else if row.Activity == "waiting" {
				row.Label += " waiting"
				row.Waiting = agent.StatusLabel
				out.Agents = append(out.Agents, row)
			} else {
				out.Idle = append(out.Idle, row)
			}
		}
	}
	if len(out.Agents) == 1 {
		out.Summary = out.Agents[0].Person + " working"
	} else if len(out.Agents) > 1 {
		out.Summary = fmt.Sprintf("%d working", len(out.Agents))
	}
	crewTeamLiveLog(project, viewer, out, reachable, terminals)
	return out, crewTeamLiveDetail{
		preview:     preview,
		workContext: workContext,
		overlaps:    overlaps,
		labels:      labels,
	}
}

// Telemetry only, never reused as activity data: one count summary per minute
// instead of one log per navigation request. No names or message/task text.
var crewTeamLiveLogMinutes sync.Map

func crewTeamLiveLog(project, viewer string, live crewTeamLiveView, reachable, terminals int) {
	value, _ := crewTeamLiveLogMinutes.LoadOrStore(project+"/"+viewer, &atomic.Int64{})
	minute := time.Now().Unix() / 60
	previous := value.(*atomic.Int64).Load()
	if previous == minute || !value.(*atomic.Int64).CompareAndSwap(previous, minute) {
		return
	}
	waiting := 0
	for _, row := range live.Agents {
		if row.Activity == "waiting" {
			waiting++
		}
	}
	previews := 0
	for _, rows := range [][]crewTeamLiveAgent{live.Agents, live.Idle} {
		for _, row := range rows {
			if row.LastMessage != "" {
				previews++
			}
		}
	}
	logOnChangeEvery("live|"+project+"|"+viewer, logOnChangeSteady, "[CREW_TEAM_LIVE] project=%s viewer=%s reachable=%d terminals=%d working=%d waiting=%d idle=%d previews=%d", project, viewer, reachable, terminals, len(live.Agents)-waiting, waiting, len(live.Idle), previews)
}

// Only metadata from admitted Team-to-Team conversations affects the live line.
// A reply closes the preceding outstanding question; it is not a new wait.
// crewTeamWait is one unanswered Team message: when it was sent and the chat it waits on.
type crewTeamWait struct {
	Since time.Time
	On    string // chat key of the agent that has not replied yet
}

func crewTeamMessageWaitStarts(ctx context.Context, project string, people []crewTeamAgentsPerson) map[string]crewTeamWait {
	store, err := readAgentMessageSnapshotScoped(ctx)
	if err != nil {
		return map[string]crewTeamWait{}
	}
	return crewTeamMessageWaitStartsWithSnapshotCtx(ctx, project, people, store)
}

func crewTeamMessageWaitStartsWithSnapshot(project string, people []crewTeamAgentsPerson, store agentMessageStore) map[string]crewTeamWait {
	return crewTeamMessageWaitStartsWithSnapshotCtx(context.Background(), project, people, store)
}

func crewTeamMessageWaitStartsWithSnapshotCtx(ctx context.Context, project string, people []crewTeamAgentsPerson, store agentMessageStore) map[string]crewTeamWait {
	out := map[string]crewTeamWait{}
	allowed := map[string]bool{}
	for _, person := range people {
		for _, agent := range person.Agents {
			if agent.InTeam {
				allowed[agent.ChatKey] = true
			}
		}
	}
	if len(allowed) == 0 {
		return out
	}
	visit := func(conversation *agentConversation) {
		valid := true
		for j := range conversation.Endpoints {
			endpoint := &conversation.Endpoints[j]
			if endpoint.Kind != triggerCallerCrew || endpoint.ID != project || endpoint.External || endpoint.NamedAgentID != "" || !allowed[endpoint.ChatKey] {
				valid = false
			}
		}
		if !valid {
			return
		}
		from := -1
		var since time.Time
		for _, message := range conversation.Messages {
			if message.Kind == "ping" || message.From < 0 || message.From > 1 {
				continue
			}
			if from >= 0 && from != message.From {
				from = -1
				continue
			}
			if from < 0 {
				from, since = message.From, message.SentAt
			}
		}
		if from >= 0 {
			key := conversation.Endpoints[from].ChatKey
			if previous, ok := out[key]; !ok || since.Before(previous.Since) {
				out[key] = crewTeamWait{Since: since, On: conversation.Endpoints[1-from].ChatKey}
			}
		}
	}
	if scope := crewTeamRequestScopeFrom(ctx, ""); scope != nil && scope.matchesStore(store) {
		if indices, ok := scope.crewWaitConversationIndices(ctx, project); ok {
			for _, ci := range indices {
				visit(&store.Conversations[ci])
			}
			return out
		}
	}
	for i := range store.Conversations {
		visit(&store.Conversations[i])
	}
	return out
}

// Local navigation fetches the same server projection once per saved connection,
// not once per Crew, and never waits on the network for it: the left menu asked
// the Team server on every refresh, so each list took about half a second and up
// to 6 s (speed check, 25 Nov). The last projection is kept per connection and
// refreshed in the background once it is older than crewTeamNavLiveFresh; the
// very first read waits at most crewTeamNavLiveFirstWait for it.
func crewTeamLocalNavigationLive(ctx context.Context, owner, project string, reads map[string]map[string]apicontract.TeamLiveView) *apicontract.TeamLiveView {
	binding, err := crewroot.ReadSync(project)
	if err != nil || binding == nil || binding.Side != "local" || binding.ConnectionID == "" || ownerOfCrewProjectID(project) != owner {
		return nil
	}
	connection, err := desktopConnectionFor(owner, binding.ConnectionID)
	if err != nil {
		return nil
	}
	rows, read := reads[connection.ID]
	if !read {
		rows = crewTeamNavLiveRows(owner, connection)
		reads[connection.ID] = rows
	}
	if live, ok := rows[binding.PeerProjectID]; ok {
		// The rows are shared between requests: relabel copies, never the kept slices.
		live.People = append(live.People[:0:0], live.People...)
		live.Agents = append(live.Agents[:0:0], live.Agents...)
		live.Idle = append(live.Idle[:0:0], live.Idle...)
		crewTeamLiveLocalSelfWire(&live, connection)
		live.Connection = connection.ID
		live.Network = connection.Name
		live.NetworkID = connection.Server
		return &live
	}
	return nil
}

// Self is resolved from this Mac's saved account and relay device, never names.
// Device IDs are emitted only on the source owner's rows.
func crewTeamLiveLocalSelf(live *crewTeamLiveView, connection desktopConnection) {
	if live == nil {
		return
	}
	crewTeamLiveLocalSelfRows(live.People, live.Agents, live.Idle, connection)
}

func crewTeamLiveLocalSelfWire(live *apicontract.TeamLiveView, connection desktopConnection) {
	if live == nil {
		return
	}
	crewTeamLiveLocalSelfRows(live.People, live.Agents, live.Idle, connection)
}

func crewTeamLiveLocalSelfRows(people []crewTeamLivePerson, agents, idle []crewTeamLiveAgent, connection desktopConnection) {
	label := func(device, name string) string {
		if device != "" && device == desktopRelayDeviceID(connection.ID) {
			return "You (this Mac)"
		}
		if name != "" {
			return "You (" + name + ")"
		}
		return "You"
	}
	for i := range people {
		p := &people[i]
		if p.You && p.UserID == connection.User.ID {
			p.Name = label(p.Device, p.MacName)
		}
	}
	for _, rows := range [][]crewTeamLiveAgent{agents, idle} {
		for i := range rows {
			a := &rows[i]
			if a.You && a.OwnerID == connection.User.ID {
				a.Person = label(a.Device, a.MacName)
			}
		}
	}
}

const (
	crewTeamNavLiveFresh     = 5 * time.Second
	crewTeamNavLiveFirstWait = 300 * time.Millisecond
)

// crewTeamNavLive: owner + connection -> the Team server's last navigation projection.
var crewTeamNavLive sync.Map

type crewTeamNavLiveEntry struct {
	mu      sync.Mutex
	rows    map[string]apicontract.TeamLiveView
	at      time.Time
	loading chan struct{} // open while a refresh runs
}

func crewTeamNavLiveRows(owner string, connection desktopConnection) map[string]apicontract.TeamLiveView {
	v, _ := crewTeamNavLive.LoadOrStore(owner+"\x00"+connection.ID, &crewTeamNavLiveEntry{})
	e := v.(*crewTeamNavLiveEntry)
	e.mu.Lock()
	rows, at, loading := e.rows, e.at, e.loading
	if time.Since(at) > crewTeamNavLiveFresh && loading == nil {
		loading = make(chan struct{})
		e.loading = loading
		go e.refresh(owner, connection, loading)
	}
	e.mu.Unlock()
	if rows == nil && loading != nil {
		select { // first read: a short wait, then the menu shows without the live line
		case <-loading:
			e.mu.Lock()
			rows = e.rows
			e.mu.Unlock()
		case <-time.After(crewTeamNavLiveFirstWait):
		}
	}
	if rows == nil {
		return map[string]apicontract.TeamLiveView{}
	}
	return rows
}

func (e *crewTeamNavLiveEntry) refresh(owner string, connection desktopConnection, done chan struct{}) {
	defer close(done)
	var reply struct {
		Workspaces []struct {
			ID   string                    `json:"id"`
			Live *apicontract.TeamLiveView `json:"team_live"`
		} `json:"workspaces"`
	}
	round, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	started := time.Now()
	err := crewTeamRemoteJSON(round, owner, connection, http.MethodPost, "/api/workspaces", map[string]string{"action": "list"}, &reply)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.loading = nil
	if err != nil {
		log.Printf("[CREW_TEAM_LIVE] connection=%s event=navigation_read_failed ms=%d reason=%q", connection.ID, time.Since(started).Milliseconds(), err)
		e.at = time.Now() // keep the last rows; try again after crewTeamNavLiveFresh
		return
	}
	rows := map[string]apicontract.TeamLiveView{}
	for _, row := range reply.Workspaces {
		if row.Live != nil {
			rows[row.ID] = *row.Live
		}
	}
	e.rows, e.at = rows, time.Now()
}

// crewTeamForkOffersFor is the viewer's ready copies of chats in this Team, so the Team monitor pops each one up
// wherever they are, like a Pair request (#8148). The same list as Agent copies (listCrewAgentForks), kept to the
// copies sent to the viewer. Each offer is logged once when it is first shown.
func crewTeamForkOffersFor(t crewTeam, viewer string, now time.Time) []apicontract.TeamForkOffer {
	project := t.ProjectID
	offers, err := listCrewAgentForksOf(t, viewer, now)
	if err != nil {
		logOnChange("agent_fork_offers|"+project+"|"+viewer, "[AGENT_FORK] project=%s viewer=%s event=offers_unavailable reason=list_failed", project, viewer)
		return nil
	}
	var out []apicontract.TeamForkOffer
	for _, offer := range offers {
		if !offer.Ready || offer.Recipient != viewer {
			continue
		}
		out = append(out, apicontract.TeamForkOffer{ID: offer.ID, SenderID: offer.Sender, SenderName: shareOwnerLabel(offer.Sender), AgentName: offer.Agent.Name, SelfFork: offer.SelfFork})
		logOnChange("agent_fork_offer_shown|"+offer.ID+"|"+viewer, "[AGENT_FORK] project=%s fork=%s viewer=%s sender=%s self_fork=%t event=offer_shown", project, offer.ID, viewer, offer.Sender, offer.SelfFork)
	}
	return out
}
