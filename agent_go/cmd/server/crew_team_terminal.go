package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/projectinstructions"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Terminal is a transport kind, not a second sharing or sync system. The native
// session is the chat key; the named-agent and lease identify its actual route.
type crewTeamTerminal struct {
	NamedAgentID string `json:"named_agent_id"`
	AttachmentID string `json:"attachment_id"`
	Provider     string `json:"provider"`
	MacPair      string `json:"mac_pair"`
}

type crewTeamTerminalCopy struct {
	Path    string   `json:"path"`
	Folders []string `json:"folders"`
}

// Only called through the signed-in exact attachment endpoint, never a browser
// supplied session, owner, device or local filesystem path.
func (api *StreamingAPI) externalTeamTerminalSync(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	project, action := externalArg(args, "project"), externalArg(args, "team_action")
	if externalArg(args, "action") == "crew_join" {
		action = "join"
	}
	if externalArg(args, "action") == "crew_leave" {
		action = "leave"
	}
	named, _, err := currentAgentAttachment(r.Context(), claims, externalArg(args, "agent_name"), externalArg(args, "attachment_id"))
	if err != nil || named.Attachment == nil || (named.Attachment.Provider != "claude" && named.Attachment.Provider != "codex") || strings.TrimSpace(named.Attachment.SessionID) == "" {
		crewTeamTerminalRefused(w, 403, project, named, "attachment_unavailable", "Connect this Claude Code or Codex session to AgentWorks first.")
		return
	}
	if externalArg(args, "action") == "team_sync" && action == "fork_from" {
		// The Crew is the one this exact session joined, never a caller-supplied project.
		joinedTeam, row, joined, e := terminalCrewForNamed(named.ID)
		if e != nil || !joined || row.OwnerID != claims.UserID {
			crewTeamTerminalRefused(w, 403, "", named, "membership_unavailable", "Join a project's Team from this session first.")
			return
		}
		if _, e = currentCrewTeamTerminal(r.Context(), joinedTeam, row); e != nil {
			crewTeamTerminalRefused(w, 403, joinedTeam.ProjectID, named, "binding_changed", "Join this project from this session first.")
			return
		}
		project = joinedTeam.ProjectID
		if _, e = terminalCrewAdmission(project, claims.UserID); e != nil {
			crewTeamTerminalRefused(w, 403, project, named, "membership_unavailable", "Choose a project you own or whose active Team you have joined.")
			return
		}
		api.terminalTeamFork(w, r, claims, project, named, externalArg(args, "agent_key"))
		return
	}
	if externalArg(args, "action") == "team_sync" && action == "agent_rule" {
		api.terminalTeamOwnRule(w, r, claims, named, action, args) // only this session's own Team row
		return
	}
	if action == "join" && args["automatic"] == true && project == "" && !featureflags.On("native_team_join") {
		crewTeamTerminalRefused(w, 404, "", named, "flag_off", "Joining a Team by person is not on for this installation.")
		return
	}
	if action == "join" && args["automatic"] == true && project == "" && named.Attachment.Provider != "claude" {
		// Claude Code first (owner, 14 Dec: about 90% of people use it); Codex chats keep joining by folder until then.
		crewTeamTerminalRefused(w, 404, "", named, "provider_later", "Joining a Team by person is for Claude Code chats for now.")
		return
	}
	if action == "join" && args["automatic"] == true && project == "" {
		// A new native chat outside any Team folder joins its person's Team (#8077, owner 14 Dec: "Team by default").
		// One Team: that one. Several: the chat asks the person once. None: it stays out, quietly.
		ids, names := terminalTeamsOfPerson(r.Context(), claims.UserID)
		switch len(ids) {
		case 1:
			project = ids[0]
			log.Printf("[TEAM_TERMINAL_AGENT] agent=%s session=%s outcome=person_team crew=%s", named.ID, named.Attachment.SessionID, project)
		case 0:
			crewTeamTerminalRefused(w, 404, "", named, "no_team", "You are not in a Team yet.")
			return
		default:
			log.Printf("[TEAM_TERMINAL_AGENT] agent=%s session=%s outcome=refused reason=several_teams teams=%d", named.ID, named.Attachment.SessionID, len(ids))
			externalJSON(w, map[string]any{"outcome": "choose", "teams": names})
			return
		}
	}
	team, err := terminalCrewAdmission(project, claims.UserID)
	if err != nil && (action == "join" || action == "leave") {
		// People type the Crew's name by hand (#3357): match it only among the Teams they can already join.
		switch ids := terminalCrewsNamed(r.Context(), project, claims.UserID); len(ids) {
		case 1:
			log.Printf("[TEAM_TERMINAL_AGENT] agent=%s session=%s outcome=named crew=%s", named.ID, named.Attachment.SessionID, ids[0])
			project = ids[0]
			team, err = terminalCrewAdmission(project, claims.UserID)
		case 0:
		default:
			// Name each by its owner so the agent asks the person which one and joins it itself; never ask them for an ID (#6242).
			choices := make([]string, 0, len(ids))
			for _, id := range ids {
				owner := "an owner no longer listed"
				if t, e := terminalCrewAdmission(id, claims.UserID); e == nil {
					owner = crewOwnerDisplayName(t.OwnerID)
				}
				choices = append(choices, fmt.Sprintf("%s's (project %s)", owner, id))
			}
			crewTeamTerminalRefused(w, 409, project, named, "crew_name_ambiguous", "More than one project you can join has that name: "+strings.Join(choices, ", ")+". Ask the person whose project they mean, then join that one by its project value; don't ask them for an ID.")
			return
		}
	}
	if err != nil {
		crewTeamTerminalRefused(w, 403, project, named, "membership_unavailable", "Choose a project you own or whose active Team you have joined, by its name.")
		return
	}
	if externalArg(args, "action") == "team_sync" && !slices.Contains(crewWorkActions, action) {
		crewTeamTerminalRefused(w, 400, project, named, "unsupported_action", "Use join or leave for this project, a work_ action for the work log, or agent_rule for this chat's own sharing.")
		return
	}
	if action != "join" && action != "leave" {
		api.terminalTeamAction(w, r, args, team, named, action)
		return
	}
	pair, paired := crewMacPairFor(claims.UserID, project)
	// A Mac-source Crew always needs its current pair. A server Crew may be
	// joined without a downloaded Mac copy, but never returns a server path.
	if crewRelayTwin(project) && claims.UserID == team.OwnerID && !paired {
		crewTeamTerminalRefused(w, 409, project, named, "pair_unavailable", "This Mac project's current connection is unavailable.")
		return
	}
	var copy *crewTeamTerminalCopy
	if action == "join" && IsLocalMode() && claims.UserID == team.OwnerID {
		if !terminalSessionLiveHere(r.Context(), named.Attachment.Provider, named.Attachment.SessionID, named.Attachment.ID, named.ID) {
			crewTeamTerminalRefused(w, 409, project, named, "copy_unavailable", crewTerminalCopyUnavailable(team))
			return
		}
		roots, found, e := crewStorageRoots(crewProjectRootByID(project))
		if e != nil || !found {
			crewTeamTerminalRefused(w, 409, project, named, "copy_unavailable", "This project's local folder is unavailable.")
			return
		}
		root, e := crewTeamTerminalCopyPath(roots.Files, roots.Files)
		if e != nil {
			crewTeamTerminalRefused(w, 409, project, named, "copy_unavailable", "This project's local folder is unavailable.")
			return
		}
		copy = &crewTeamTerminalCopy{Path: root}
	}
	if action == "join" && paired && copy == nil {
		payload, _ := json.Marshal(map[string]string{"provider": named.Attachment.Provider, "session": named.Attachment.SessionID, "attachment": named.Attachment.ID, "agent": named.ID, "folder": team.Folder.ID})
		result := callCrewMacPair(r.Context(), claims.UserID, project, pair, crewChatCall{Operation: "team_terminal_copy", Args: payload}, 15*time.Second)
		var accepted crewTeamTerminalCopy
		if result.Status == 200 && json.Unmarshal(result.Body, &accepted) == nil && accepted.Path != "" {
			copy = &accepted
		} else if crewRelayTwin(project) && claims.UserID == team.OwnerID {
			crewTeamTerminalRefused(w, 409, project, named, "copy_unavailable", crewTerminalCopyUnavailable(team))
			return
		} else {
			pair = ""
		}
	}

	instructions := ""
	if action == "join" {
		setup, workspace, ownerCtx, ok := api.crewSetupOf(r.Context(), team.OwnerID, project)
		if !ok {
			crewTeamTerminalRefused(w, 503, project, named, "instructions_unavailable", "The project's instructions could not be read; try again.")
			return
		}
		instructions = setup.ChatInstructions
		// The owner's PROJECT_INSTRUCTIONS.md is the owner's own; a teammate gets the Team's instructions below, not a
		// copy of the owner's file (#2942).
		if claims.UserID == team.OwnerID {
			text, found, e := readFileFromWorkspace(ownerCtx, agentProfileRuntimeWorkspace(team.OwnerID, workspace)+"/PROJECT_INSTRUCTIONS.md")
			if e != nil {
				crewTeamTerminalRefused(w, 503, project, named, "instructions_unavailable", "The project's instructions could not be read; try again.")
				return
			}
			if found {
				instructions = strings.TrimSpace(instructions + "\n\n" + text)
			}
		}
		// Everyone who joins gets the Team's instructions as they are now (#3041). Live updates for joined coding chats
		// come with #2943.
		if text, found := committedTeamInstructions(project); found {
			if section, _ := projectinstructions.TeamSection(text); section != "" {
				instructions = strings.TrimSpace(instructions + "\n\n" + section)
			}
		}
	}

	crewTerminalJoinMu.Lock()
	defer crewTerminalJoinMu.Unlock()
	if action == "join" {
		other, _, joined, e := terminalCrewForNamed(named.ID)
		if e != nil {
			crewTeamTerminalRefused(w, 409, project, named, "membership_unavailable", "This agent's project membership could not be checked.")
			return
		}
		if joined && other.ProjectID != project {
			crewTeamTerminalRefused(w, 409, project, named, "already_joined", fmt.Sprintf("This agent is already in %s. Leave it first.", firstNonEmptyTrimmed(other.Name, "another project")))
			return
		}
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		crewTeamTerminalRefused(w, 503, project, named, "record_unavailable", "The Team is unavailable.")
		return
	}
	// Ordinary Team writes create this private directory before their atomic
	// write. A new Off registry must use the same fence, not mkdir's 0755.
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		crewTeamTerminalRefused(w, 503, project, named, "record_unavailable", "The project's private agent registry is unavailable.")
		return
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	defer mu.Unlock()
	// Membership and attachment are live authority, not the preflight snapshot.
	team, err = terminalCrewAdmission(project, claims.UserID)
	current, _, attachErr := currentAgentAttachment(r.Context(), claims, named.Name, named.Attachment.ID)
	currentPair, pairOK := crewMacPairFor(claims.UserID, project)
	if err != nil || attachErr != nil || current.ID != named.ID || (pair != "" && (!pairOK || currentPair != pair)) {
		crewTeamTerminalRefused(w, 403, project, named, "binding_changed", "This session or Team membership changed; try again.")
		return
	}
	id := ""
	newJoin := false
	if action == "leave" {
		for key, a := range team.Agents {
			if a.OwnerID == claims.UserID && a.Terminal != nil && (a.Terminal.NamedAgentID == named.ID || crewTeamTerminalSameChat(a, named)) {
				id = key
				delete(team.Agents, key)
				break
			}
		}
	} else {
		known := false
		for _, a := range team.Agents {
			if a.OwnerID == claims.UserID && a.Terminal != nil && (a.Terminal.NamedAgentID == named.ID || crewTeamTerminalSameChat(a, named)) {
				known = true
				break
			}
		}
		newJoin = !known
		record, joinErr := upsertCrewTeamTerminal(&team, claims.UserID, named, pair)
		if joinErr != nil {
			crewTeamTerminalRefused(w, 409, project, named, "registry_changed", joinErr.Error())
			return
		}
		id = record.ID
	}
	if action == "leave" && id == "" {
		crewTeamTerminalRefused(w, 409, project, named, "not_joined", "This session has not joined this project.")
		return
	}
	if copy != nil {
		copy.Folders = append([]string{}, team.Folder.Folders...)
	}
	createdRegistry := team.RegistryVersion == 0
	team.RegistryVersion = 1
	team.Revision++
	if err = writeCrewTeamFileAtomic(dir, team); err != nil {
		crewTeamTerminalRefused(w, 503, project, named, "write_failed", "The Team could not save this session.")
		return
	}
	if createdRegistry {
		log.Printf("[CREW_TEAM] project=%s event=registry_created on=false", project)
	}
	outcome := action
	if action == "join" && args["automatic"] == true {
		outcome = "auto_join" // a new chat joined on its own: its Crew's folder (#2820) or its person's one Team (#8077)
	}
	registered := team.Agents[id]
	// Default visibility (#8077, #8197): a newly joined terminal chat starts with Share with Team on (teammates can ask it)
	// and Pairing off (only its person reads the chat until paired).
	inTeam := (registered.audience() != crewTeamAudienceOnlyMe || registered.Shared) && team.On
	log.Printf("[TEAM_TERMINAL_AGENT] project=%s agent=%s session=%s outcome=%s new=%t shared=%t paired=%t in_team=%t team_on=%t", project, id, named.Attachment.SessionID, outcome, newJoin, registered.Shared, registered.pairedWithWholeTeam(), registered.audience() != crewTeamAudienceOnlyMe || registered.Shared, team.On)
	go pushCrewTeamRecordChanged(team)
	if action == "join" && newJoin {
		go api.crewTeamNativeJoinSetup(r.Context(), claims, team, named.ID)
	}
	notice := "Rejoining keeps this agent's existing sharing and chat choices."
	if newJoin {
		notice = "Joined this project. Only you and your own agents can reach this session while its Team is off."
		if team.On {
			notice = "Teammates can now ask this agent. Make it Private in AgentWorks to hide it."
		}
	}
	if action == "leave" {
		notice = "Left this project; files and the AgentBridge connection are unchanged."
	}
	if action == "join" {
		notice += " Its online copy syncs automatically in the background and answers while this session is away."
	}
	if action == "join" && copy == nil {
		notice += " This project's files are on the server, not this Mac. Ask its agents, or add it to this Mac in AgentWorks to work on its files here."
	}
	folders := []string{}
	if copy != nil {
		folders = copy.Folders
	}
	if action == "join" && copy != nil {
		notice += " Work in the returned project folder."
		if team.On {
			notice += " Only the selected Team folders sync; keep AgentWorks running."
		}
	}
	if team.On {
		notice += " Team keys stay on the server."
	}
	externalJSON(w, map[string]any{"project": project, "name": terminalTeamTitle(r.Context(), team), "agent_id": id, "copy": copy, "folders": folders, "team_on": team.On, "instructions": instructions, "outcome": action, "in_team": inTeam, "shared": registered.Shared && team.On, "paired": registered.pairedWithWholeTeam() && team.On, "notice": notice})
}

// Reasons are fixed codes; neither provider text nor a caller's post enters logs.
func crewTeamTerminalRefused(w http.ResponseWriter, status int, project string, named namedMessageAgent, reason, line string) {
	session := ""
	if named.Attachment != nil {
		session = named.Attachment.SessionID
	}
	log.Printf("[TEAM_TERMINAL_AGENT] project=%s agent=%s session=%s outcome=refused reason=%s", project, named.ID, session, reason)
	externalError(w, status, "team_terminal_refused", line)
}

// runDesktopCrewChat has already admitted the exact local pair. Inspect the
// existing helper's lease and liveness; do not attach or choose a native chat.
func (api *StreamingAPI) desktopTeamTerminalCopy(ctx context.Context, project string, call crewChatCall) crewChatResult {
	fail := func(reason string) crewChatResult {
		logCrewTerminalCopyRequest(project, call.ID, "refused", reason)
		return crewChatResult{ID: call.ID, Status: 403, Body: json.RawMessage(`{"error":"The attached session or Team copy is unavailable on this Mac."}`)}
	}
	claims, b, connection, err := api.desktopCrewChatBinding(ctx, project)
	if err != nil {
		return fail("binding_unavailable")
	}
	var in struct {
		Provider   string `json:"provider"`
		Session    string `json:"session"`
		Attachment string `json:"attachment"`
		Agent      string `json:"agent"`
		Folder     string `json:"folder"`
	}
	if json.Unmarshal(call.Args, &in) != nil || (in.Provider != "claude" && in.Provider != "codex") || in.Session == "" || in.Attachment == "" || in.Agent == "" {
		return fail("invalid_request")
	}
	if !terminalSessionLiveHere(ctx, in.Provider, in.Session, in.Attachment, in.Agent) {
		return fail("session_not_here")
	}
	if in.Folder == "" && crewProjectOwnedByCallerStrict(claims.UserID, crewProjectRootByID(project)) {
		roots, e := api.crewSyncRoots(ctx, claims, project)
		if e != nil {
			return fail("local_roots_unavailable")
		}
		root, e := crewTeamTerminalCopyPath(roots.Files, roots.Files)
		if e != nil {
			return fail("path_unavailable")
		}
		raw, _ := json.Marshal(crewTeamTerminalCopy{Path: root})
		logCrewTerminalCopyRequest(project, call.ID, "accepted", "none")
		return crewChatResult{ID: call.ID, Status: 200, Body: raw}
	}

	dir, err := crewTeamLocalDir(claims.UserID, connection, b.PeerProjectID, in.Folder)
	if err != nil {
		return fail("copy_binding_unavailable")
	}
	local, err := readCrewTeamLocal(dir)
	if err != nil || local.Project != b.PeerProjectID || local.Connection != connection.ID || local.RemoteUser != connection.User.ID || local.LocalProject != project || !local.Downloaded {
		return fail("copy_unavailable")
	}
	roots, err := api.crewSyncRoots(ctx, claims, project)
	if err != nil {
		return fail("local_roots_unavailable")
	}
	root, err := crewTeamTerminalCopyPath(roots.Files, local.Root)
	if err != nil {
		return fail("path_unavailable")
	}
	// Return the actual accepted working root, not private team-working state.
	raw, err := json.Marshal(crewTeamTerminalCopy{Path: root})
	if err != nil {
		return fail("response_unavailable")
	}
	logCrewTerminalCopyRequest(project, call.ID, "accepted", "none")
	return crewChatResult{ID: call.ID, Status: 200, Body: raw}
}

type crewTeamNamedKey struct {
	userID string
	id     string
}

type crewTeamAgentNameKey struct {
	userID string
	name   string
}

// crewTeamTerminalLookup holds one request-scoped agent-message snapshot and
// batched live OAuth/PAT claims lookup for multi-terminal Team views (#6933,
// #7065), avoiding per-terminal SQLite opens/queries and repeated full-snapshot
// scans without caching across requests or indexing the full server-wide Agents
// slice. Revocations and disabled accounts still take effect on the very next
// request.
type crewTeamTerminalLookup struct {
	mu           *sync.RWMutex // non-nil only when shared across concurrent goroutines (crewTeamRequestScope)
	readSnapshot func(context.Context) (agentMessageStore, error)

	snapshot    agentMessageStore
	snapshotErr error
	loaded      bool
	storeReads  int

	// Request-scoped preloaded pointers for ONLY the K candidate terminals in
	// this call (never an index of the full snapshot, per #6992).
	preloaded       bool
	preloadedWanted map[crewTeamNamedKey]struct{}
	preloadedByID   map[crewTeamNamedKey]*namedMessageAgent
	dupNameByID     map[crewTeamNamedKey]bool

	// Request-scoped live user directory (loaded once during preload).
	dirLoaded bool
	dir       *userDirectory

	claimsByID map[string]struct {
		claims *UserClaims
		err    error
	}
	preloadedOAuth map[string]map[string]struct{} // ownerID -> live-queried OAuth family IDs
	preloadedPAT   map[string]bool                // ownerID -> ActiveForUser queried
	claimsReads    int
	oauthBatches   int
	patBatches     int
}

func (l *crewTeamTerminalLookup) rlock() {
	if l.mu != nil {
		l.mu.RLock()
	}
}

func (l *crewTeamTerminalLookup) runlock() {
	if l.mu != nil {
		l.mu.RUnlock()
	}
}

func (l *crewTeamTerminalLookup) lock() {
	if l.mu != nil {
		l.mu.Lock()
	}
}

func (l *crewTeamTerminalLookup) unlock() {
	if l.mu != nil {
		l.mu.Unlock()
	}
}

func (l *crewTeamTerminalLookup) stats() (snapshotAgents, storeReads, claimsReads, oauthBatches, patBatches int) {
	l.rlock()
	defer l.runlock()
	return len(l.snapshot.Agents), l.storeReads, l.claimsReads, l.oauthBatches, l.patBatches
}

func (l *crewTeamTerminalLookup) ensureSnapshot(ctx context.Context) (agentMessageStore, error) {
	if l.mu == nil {
		if l.loaded {
			return l.snapshot, l.snapshotErr
		}
		l.loaded = true
		l.storeReads++
		if l.readSnapshot != nil {
			l.snapshot, l.snapshotErr = l.readSnapshot(ctx)
		} else {
			l.snapshot, l.snapshotErr = readAgentMessageSnapshot(ctx)
		}
		return l.snapshot, l.snapshotErr
	}
	l.mu.RLock()
	if l.loaded {
		snap, err := l.snapshot, l.snapshotErr
		l.mu.RUnlock()
		return snap, err
	}
	l.mu.RUnlock()

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.loaded {
		return l.snapshot, l.snapshotErr
	}
	l.loaded = true
	l.storeReads++
	if l.readSnapshot != nil {
		l.snapshot, l.snapshotErr = l.readSnapshot(ctx)
	} else {
		l.snapshot, l.snapshotErr = readAgentMessageSnapshot(ctx)
	}
	return l.snapshot, l.snapshotErr
}

// preloadForTerminals resolves the K candidate terminal rows in one linear pass
// over the committed snapshot and batches their live OAuth/PAT claims per owner
// (2 SQLite queries per owner via LiveFamiliesByIDs instead of 4 per terminal,
// and 1 openAccessTokens/ActiveForUser per owner when PATs are present).
func (l *crewTeamTerminalLookup) preloadForTerminals(ctx context.Context, terminals []crewTeamRegisteredAgent) {
	if len(terminals) == 0 {
		return
	}
	wanted := make(map[crewTeamNamedKey][]crewTeamRegisteredAgent, len(terminals))
	for _, a := range terminals {
		if a.Kind != "terminal" || a.Terminal == nil || a.Terminal.NamedAgentID == "" {
			continue
		}
		k := crewTeamNamedKey{userID: a.OwnerID, id: a.Terminal.NamedAgentID}
		wanted[k] = append(wanted[k], a)
	}
	if len(wanted) == 0 {
		return
	}
	if _, err := l.ensureSnapshot(ctx); err != nil {
		return
	}
	l.lock()
	defer l.unlock()
	if l.preloadedWanted == nil {
		l.preloadedWanted = make(map[crewTeamNamedKey]struct{}, len(wanted))
	}
	if l.preloadedByID == nil {
		l.preloadedByID = make(map[crewTeamNamedKey]*namedMessageAgent, len(wanted))
	}
	for k := range wanted {
		l.preloadedWanted[k] = struct{}{}
	}
	type matchedEntry struct {
		key crewTeamNamedKey
		idx int
	}
	matched := make([]matchedEntry, 0, len(wanted))
	maxMatchedIdx := -1
	oauthByOwner := map[string][]string{}
	oauthSeen := map[string]map[string]struct{}{}
	patOwners := map[string]struct{}{}

	for i := range l.snapshot.Agents {
		a := &l.snapshot.Agents[i]
		key := crewTeamNamedKey{userID: a.UserID, id: a.ID}
		regs, ok := wanted[key]
		if !ok {
			continue
		}
		if _, already := l.preloadedByID[key]; already {
			continue
		}
		l.preloadedByID[key] = a
		matched = append(matched, matchedEntry{key: key, idx: i})
		if i > maxMatchedIdx {
			maxMatchedIdx = i
		}
		if a.Attachment != nil && a.Attachment.ConnectionID != "" {
			for _, reg := range regs {
				if a.Attachment.SessionID != reg.ChatKey || a.Attachment.Provider != reg.Terminal.Provider {
					continue
				}
				connID := a.Attachment.ConnectionID
				if strings.HasPrefix(connID, "oauth-") {
					fam := strings.TrimPrefix(connID, "oauth-")
					if fam != "" {
						seen := oauthSeen[reg.OwnerID]
						if seen == nil {
							seen = map[string]struct{}{}
							oauthSeen[reg.OwnerID] = seen
						}
						if _, dup := seen[fam]; !dup {
							seen[fam] = struct{}{}
							oauthByOwner[reg.OwnerID] = append(oauthByOwner[reg.OwnerID], fam)
						}
					}
				} else {
					patOwners[reg.OwnerID] = struct{}{}
				}
			}
		}
	}

	if len(matched) > 0 && maxMatchedIdx > 0 {
		// Check whether any earlier snapshot row shares (UserID, Name) with a
		// matched terminal so first-match precedence stays 100% identical to
		// unbatched namedAgentForClaims, without allocating a full-snapshot map.
		wantedNames := make(map[crewTeamAgentNameKey][]matchedEntry, len(matched))
		for _, m := range matched {
			a := l.preloadedByID[m.key]
			nk := crewTeamAgentNameKey{userID: a.UserID, name: a.Name}
			wantedNames[nk] = append(wantedNames[nk], m)
		}
		for i := 0; i < maxMatchedIdx; i++ {
			a := &l.snapshot.Agents[i]
			entries, ok := wantedNames[crewTeamAgentNameKey{userID: a.UserID, name: a.Name}]
			if !ok {
				continue
			}
			for _, m := range entries {
				if i < m.idx && a.ID != m.key.id {
					if l.dupNameByID == nil {
						l.dupNameByID = map[crewTeamNamedKey]bool{}
					}
					l.dupNameByID[m.key] = true
				}
			}
		}
	}
	l.preloaded = true

	if len(oauthByOwner) == 0 && len(patOwners) == 0 {
		return
	}
	if IsMultiUserMode() && !l.dirLoaded {
		dir, err := loadUserDirectory()
		if err != nil {
			// Fail closed: leave preloaded maps empty so per-connection fallback
			// invokes loadUserDirectory() and refuses identically.
			return
		}
		l.dir = dir
		l.dirLoaded = true
	}
	if l.claimsByID == nil {
		l.claimsByID = map[string]struct {
			claims *UserClaims
			err    error
		}{}
	}
	if len(oauthByOwner) > 0 {
		if store, err := openMCPOAuthStore(); err == nil {
			defer store.Close()
			if l.preloadedOAuth == nil {
				l.preloadedOAuth = map[string]map[string]struct{}{}
			}
			for ownerID, families := range oauthByOwner {
				queried := l.preloadedOAuth[ownerID]
				toQuery := make([]string, 0, len(families))
				for _, fam := range families {
					if queried != nil {
						if _, ok := queried[fam]; ok {
							continue
						}
					}
					if _, ok := l.claimsByID["oauth-"+fam]; ok {
						continue
					}
					toQuery = append(toQuery, fam)
				}
				if len(toQuery) == 0 {
					continue
				}
				grants, err := store.LiveFamiliesByIDs(ctx, ownerID, toQuery, l.dir)
				if err != nil {
					continue
				}
				l.oauthBatches++
				l.claimsReads++
				if queried == nil {
					queried = make(map[string]struct{}, len(toQuery))
					l.preloadedOAuth[ownerID] = queried
				}
				for _, fam := range toQuery {
					queried[fam] = struct{}{}
				}
				for fam, grant := range grants {
					c, cerr := accessTokenClaimsWithDirectory(mcpOAuthTokenForGrant(grant), l.dir)
					l.claimsByID["oauth-"+fam] = struct {
						claims *UserClaims
						err    error
					}{claims: c, err: cerr}
				}
			}
		}
	}
	if len(patOwners) > 0 {
		if store, err := openAccessTokens(); err == nil {
			defer store.Close()
			if l.preloadedPAT == nil {
				l.preloadedPAT = map[string]bool{}
			}
			now := time.Now()
			for ownerID := range patOwners {
				if l.preloadedPAT[ownerID] {
					continue
				}
				tokens, err := store.ActiveForUser(ctx, ownerID, now)
				if err != nil {
					continue
				}
				l.patBatches++
				l.claimsReads++
				l.preloadedPAT[ownerID] = true
				for _, tok := range tokens {
					c, cerr := accessTokenClaimsWithDirectory(tok, l.dir)
					l.claimsByID[tok.ID] = struct {
						claims *UserClaims
						err    error
					}{claims: c, err: cerr}
				}
			}
		}
	}
}

// namedByIDRef returns a read-only pointer into the immutable committed
// snapshot without allocating index maps or copying non-matching rows.
func (l *crewTeamTerminalLookup) namedByIDRef(ctx context.Context, userID, id string) (*namedMessageAgent, error) {
	if _, err := l.ensureSnapshot(ctx); err != nil {
		return nil, err
	}
	key := crewTeamNamedKey{userID: userID, id: id}
	if l.mu != nil {
		l.mu.RLock()
		defer l.mu.RUnlock()
	}
	if _, ok := l.preloadedWanted[key]; ok {
		if a := l.preloadedByID[key]; a != nil {
			return a, nil
		}
		return nil, fmt.Errorf("named agent unavailable or access denied")
	}
	for i := range l.snapshot.Agents {
		a := &l.snapshot.Agents[i]
		if a.ID == id && a.UserID == userID {
			return a, nil
		}
	}
	return nil, fmt.Errorf("named agent unavailable or access denied")
}

func (l *crewTeamTerminalLookup) namedForClaims(ctx context.Context, claims *UserClaims, name string) (namedMessageAgent, error) {
	norm, err := normalizeMessageAgentName(name)
	if err != nil {
		return namedMessageAgent{}, err
	}
	if _, err := l.ensureSnapshot(ctx); err != nil {
		return namedMessageAgent{}, err
	}
	if l.mu != nil {
		l.mu.RLock()
		defer l.mu.RUnlock()
	}
	for i := range l.snapshot.Agents {
		a := &l.snapshot.Agents[i]
		if a.UserID == claims.UserID && a.Name == norm && namedAgentConnectionAllowedWithDirectory(*a, claims, l.dir) {
			return cloneNamedAgent(*a), nil
		}
	}
	return namedMessageAgent{}, fmt.Errorf("named agent unavailable or access denied")
}

func (l *crewTeamTerminalLookup) connectionClaims(ctx context.Context, connID string) (*UserClaims, error) {
	return l.connectionClaimsForOwner(ctx, "", connID)
}

func (l *crewTeamTerminalLookup) connectionClaimsForOwner(ctx context.Context, ownerID, connID string) (*UserClaims, error) {
	l.rlock()
	if cached, ok := l.claimsByID[connID]; ok {
		l.runlock()
		return cached.claims, cached.err
	}
	if ownerID != "" {
		if strings.HasPrefix(connID, "oauth-") {
			if queried := l.preloadedOAuth[ownerID]; queried != nil {
				if _, ok := queried[strings.TrimPrefix(connID, "oauth-")]; ok {
					l.runlock()
					return nil, errAgentLoginUnavailable
				}
			}
		} else if l.preloadedPAT[ownerID] {
			l.runlock()
			return nil, accesstokens.ErrInvalid
		}
	}
	l.runlock()

	claims, err := agentMessageConnectionClaims(ctx, connID)
	l.lock()
	defer l.unlock()
	if l.claimsByID == nil {
		l.claimsByID = map[string]struct {
			claims *UserClaims
			err    error
		}{}
	}
	if cached, ok := l.claimsByID[connID]; ok {
		return cached.claims, cached.err
	}
	l.claimsReads++
	l.claimsByID[connID] = struct {
		claims *UserClaims
		err    error
	}{claims: claims, err: err}
	return claims, err
}

func (l *crewTeamTerminalLookup) currentAttachment(ctx context.Context, claims *UserClaims, name, id string) (namedMessageAgent, *UserClaims, error) {
	if connection, err := appAgentLoginID(claims); err == nil {
		a, err := l.namedForClaims(ctx, claims, name)
		if err != nil || a.Attachment == nil || a.Attachment.DeliveryRoute != appAgentDeliveryRoute || a.Attachment.ID != id || a.Attachment.ConnectionID != connection {
			return namedMessageAgent{}, nil, fmt.Errorf("attachment changed")
		}
		return a, claims, nil
	}
	if claims == nil || claims.AccessToken == nil {
		return namedMessageAgent{}, nil, fmt.Errorf("agent connection required")
	}
	live, err := l.connectionClaimsForOwner(ctx, claims.UserID, claims.AccessToken.ID)
	l.rlock()
	dir := l.dir
	l.runlock()
	if err != nil || live.UserID != claims.UserID || !namedAgentOperationAllowedWithDirectory(live, false, dir) {
		return namedMessageAgent{}, nil, errAgentLoginUnavailable
	}
	a, err := l.namedForClaims(ctx, live, name)
	if err != nil || a.Attachment == nil || a.Attachment.DeliveryContract != 2 || a.Attachment.ID != id || a.Attachment.ConnectionID != live.AccessToken.ID {
		return namedMessageAgent{}, nil, fmt.Errorf("attachment changed")
	}
	return a, live, nil
}

// currentAttachmentForNamed validates the already-resolved terminal row directly
// against live claims without a second O(N_agents) linear scan of snapshot.Agents.
// Falls back to currentAttachment if an earlier snapshot row shares (UserID, Name).
func (l *crewTeamTerminalLookup) currentAttachmentForNamed(ctx context.Context, claims *UserClaims, named *namedMessageAgent) (namedMessageAgent, error) {
	if named == nil || named.Attachment == nil {
		return namedMessageAgent{}, fmt.Errorf("attachment changed")
	}
	key := crewTeamNamedKey{userID: named.UserID, id: named.ID}
	l.rlock()
	preloaded := l.preloaded
	dupName := l.dupNameByID[key]
	dir := l.dir
	l.runlock()
	if !preloaded || dupName {
		current, _, err := l.currentAttachment(ctx, claims, named.Name, named.Attachment.ID)
		return current, err
	}
	norm, err := normalizeMessageAgentName(named.Name)
	if err != nil || named.Name != norm {
		return namedMessageAgent{}, fmt.Errorf("attachment changed")
	}
	if connection, err := appAgentLoginID(claims); err == nil {
		if !namedAgentConnectionAllowedWithDirectory(*named, claims, dir) ||
			named.Attachment.DeliveryRoute != appAgentDeliveryRoute ||
			named.Attachment.ConnectionID != connection {
			return namedMessageAgent{}, fmt.Errorf("attachment changed")
		}
		return cloneNamedAgent(*named), nil
	}
	if claims == nil || claims.AccessToken == nil {
		return namedMessageAgent{}, fmt.Errorf("agent connection required")
	}
	live := claims
	if claims.AccessToken.ID != named.Attachment.ConnectionID {
		var liveErr error
		live, liveErr = l.connectionClaimsForOwner(ctx, named.UserID, claims.AccessToken.ID)
		if liveErr != nil || live == nil {
			return namedMessageAgent{}, errAgentLoginUnavailable
		}
	}
	if live.UserID != claims.UserID || !namedAgentOperationAllowedWithDirectory(live, false, dir) {
		return namedMessageAgent{}, errAgentLoginUnavailable
	}
	if !namedAgentConnectionAllowedWithDirectory(*named, live, dir) ||
		named.Attachment.DeliveryContract != 2 ||
		named.Attachment.ConnectionID != live.AccessToken.ID {
		return namedMessageAgent{}, fmt.Errorf("attachment changed")
	}
	return cloneNamedAgent(*named), nil
}

// Transport proof only; not an audience grant. The shared Team reach function
// admits the sender/In-team row before using this per-row liveness adapter.
func currentCrewTeamTerminal(ctx context.Context, t crewTeam, a crewTeamRegisteredAgent) (namedMessageAgent, error) {
	return currentCrewTeamTerminalWithLookup(ctx, t, a, func() (string, bool) { return crewMacPairForTeam(a.OwnerID, t) }, nil)
}

// Offline source uploads reuse the exact attachment proof but read the saved
// maker pair after canonical owned-row admission, including Team Off.
func currentCrewTeamTerminalWithPair(ctx context.Context, t crewTeam, a crewTeamRegisteredAgent, pairFor func() (string, bool)) (namedMessageAgent, error) {
	return currentCrewTeamTerminalWithLookup(ctx, t, a, pairFor, nil)
}

func currentCrewTeamTerminalWithLookup(ctx context.Context, t crewTeam, a crewTeamRegisteredAgent, pairFor func() (string, bool), lookup *crewTeamTerminalLookup) (namedMessageAgent, error) {
	if a.Kind != "terminal" || a.Terminal == nil {
		return namedMessageAgent{}, fmt.Errorf("terminal route unavailable")
	}
	// The same named agent reattaching the same native session (a CLI update or reconnect) gets a new attachment
	// ID; the row follows it (owner, 16 Nov: a reattach must never cut Team reach). A different session, provider,
	// owner connection or Mac pair still refuses below.
	var named *namedMessageAgent
	var err error
	if lookup != nil {
		named, err = lookup.namedByIDRef(ctx, a.OwnerID, a.Terminal.NamedAgentID)
	} else {
		var copied namedMessageAgent
		copied, err = namedAgentByID(ctx, a.OwnerID, a.Terminal.NamedAgentID)
		named = &copied
	}
	if err != nil || named == nil || named.Attachment == nil || named.Attachment.SessionID != a.ChatKey || named.Attachment.Provider != a.Terminal.Provider {
		return namedMessageAgent{}, fmt.Errorf("terminal attachment changed")
	}
	var claims *UserClaims
	if lookup != nil {
		claims, err = lookup.connectionClaimsForOwner(ctx, a.OwnerID, named.Attachment.ConnectionID)
	} else {
		claims, err = agentMessageConnectionClaims(ctx, named.Attachment.ConnectionID)
	}
	if err != nil || claims == nil || claims.UserID != a.OwnerID {
		return namedMessageAgent{}, fmt.Errorf("terminal connection unavailable")
	}
	var current namedMessageAgent
	if lookup != nil {
		current, err = lookup.currentAttachmentForNamed(ctx, claims, named)
	} else {
		current, _, err = currentAgentAttachment(ctx, claims, named.Name, named.Attachment.ID)
	}
	if err != nil || current.ID != named.ID {
		return namedMessageAgent{}, fmt.Errorf("terminal attachment changed")
	}
	pair, ok := pairFor()
	if a.Terminal.MacPair != "" && (!ok || pair != a.Terminal.MacPair) {
		return namedMessageAgent{}, fmt.Errorf("terminal Mac pair changed")
	}
	if previous := a.Terminal.AttachmentID; previous != named.Attachment.ID {
		go crewTeamTerminalRebind(t.ProjectID, a, previous, named.Attachment.ID)
	}
	return current, nil
}

// crewTeamTerminalRebind saves the proven reattachment, off the caller's path (callers may hold the Team lock).
// It changes nothing if the row moved on meanwhile.
func crewTeamTerminalRebind(project string, a crewTeamRegisteredAgent, previous, next string) {
	err := updateCrewTeamRegisteredAgent(project, a.OwnerID, a.ID, func(row *crewTeamRegisteredAgent) {
		if row.Terminal != nil && row.Terminal.NamedAgentID == a.Terminal.NamedAgentID && row.ChatKey == a.ChatKey && row.Terminal.AttachmentID == previous {
			row.Terminal.AttachmentID = next
		}
	})
	outcome := "rebound"
	if err != nil {
		outcome = "rebind_failed"
	}
	log.Printf("[TEAM_TERMINAL_AGENT] project=%s agent=%s session=%s event=%s old=%s new=%s", project, a.ID, a.ChatKey, outcome, previous, next)
}

// A chat its person tells to join the Team is In team, like every new chat in a Team project (owner, 12 Dec, #7509).
func newCrewTeamTerminalAgent(id, owner string, named namedMessageAgent) crewTeamRegisteredAgent {
	// Default on join (#8197): Share with Team on so teammates can ask it; Pairing off so only its person reads the chat.
	return crewTeamRegisteredAgent{ID: id, OwnerID: owner, Tab: "terminal-" + uuid.NewString(), ChatKey: named.Attachment.SessionID, Name: firstNonEmptyTrimmed(named.Label, named.Name), Place: "mac", Kind: "terminal", InTeam: false, Shared: true, Rule: crewTeamDefaultRule()}
}

// Same Team operations as the screen/chat, with actor stamped from the exact
// attachment. In particular no model-chosen agent key is used for a post.
func (api *StreamingAPI) terminalTeamAction(w http.ResponseWriter, r *http.Request, args map[string]any, team crewTeam, named namedMessageAgent, action string) {
	claims := GetUserFromContext(r.Context())
	var actor crewTeamRegisteredAgent
	for _, a := range team.Agents {
		if a.Terminal != nil && a.OwnerID == claims.UserID && a.ChatKey == named.Attachment.SessionID && a.Terminal.NamedAgentID == named.ID {
			actor = a
			break
		}
	}
	if _, err := currentCrewTeamTerminal(r.Context(), team, actor); actor.ID == "" || err != nil {
		crewTeamTerminalRefused(w, 403, team.ProjectID, named, "binding_changed", "Join this project from this session first.")
		return
	}
	if !slices.Contains(crewWorkActions, action) {
		crewTeamTerminalRefused(w, 400, team.ProjectID, named, "unsupported_action", "Choose join, leave, work_brief, work_answer or agent_rule. Find and message Team agents through AgentBridge. Use AgentWorks for clashes and conversation copies.")
		return
	}
	scope := crewWorkScope{Project: team.ProjectID, Team: &team}
	if !team.On {
		scope.Team = nil // Team off: the person's own entries only
	}
	out, err := crewWorkDo(r.Context(), scope, claims.UserID, actor, crewWorkInputFromArgs(args))
	if err != nil {
		crewTeamTerminalRefused(w, 400, team.ProjectID, named, "work_refused", err.Error())
		return
	}
	externalJSON(w, out)
}

// A terminal agent has one Team identity across native session rotations.
// Privacy choices belong to that stable identity, not to a provider journal.
func upsertCrewTeamTerminal(team *crewTeam, person string, named namedMessageAgent, pair string) (crewTeamRegisteredAgent, error) {
	if named.ID == "" || named.UserID != person || named.Attachment == nil || strings.TrimSpace(named.Attachment.SessionID) == "" {
		return crewTeamRegisteredAgent{}, fmt.Errorf("Connect this exact session before joining the Team.")
	}
	var record crewTeamRegisteredAgent
	for _, a := range team.Agents {
		if a.OwnerID == person && a.Terminal != nil && a.Terminal.NamedAgentID == named.ID {
			if record.ID != "" {
				return crewTeamRegisteredAgent{}, fmt.Errorf("This terminal agent has duplicate Team entries; refresh the Team before joining.")
			}
			record = a
		}
	}
	if record.ID == "" {
		// The same chat back as a new named agent (after a detach) keeps its row and sharing choices instead of being
		// refused as another agent (#6242). A rename keeps the named agent, so it never reaches here.
		for _, a := range team.Agents {
			if a.OwnerID == person && crewTeamTerminalSameChat(a, named) {
				record = a
				break
			}
		}
	}
	if record.ID == "" {
		record = newCrewTeamTerminalAgent(crewTeamAgentIDPrefix+uuid.NewString(), person, named)
	}
	for _, a := range team.Agents {
		if a.ID != record.ID && a.OwnerID == person && (a.ChatKey == named.Attachment.SessionID || a.Tab == record.Tab) {
			return crewTeamRegisteredAgent{}, fmt.Errorf("This session is already registered as another Team agent.")
		}
	}
	record.ChatKey = named.Attachment.SessionID
	if name := firstNonEmptyTrimmed(named.Label, named.Name); record.Name != name {
		if record.Name != "" {
			log.Printf("[TEAM_TERMINAL_AGENT] project=%s agent=%s session=%s event=renamed from=%q to=%q named_agent=%s", team.ProjectID, record.ID, record.ChatKey, record.Name, name, named.ID)
		}
		record.Name = name
	}
	record.Kind = "terminal"
	record.Terminal = &crewTeamTerminal{NamedAgentID: named.ID, AttachmentID: named.Attachment.ID, Provider: named.Attachment.Provider, MacPair: pair}
	if team.Agents == nil {
		team.Agents = map[string]crewTeamRegisteredAgent{}
	}
	team.Agents[record.ID] = record
	return record, nil
}

// Only server-read accepted roots reach here; a symlink must not expand them.
func crewTeamTerminalCopyPath(files, copyRoot string) (string, error) {
	base, err := filepath.EvalSymlinks(files)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(copyRoot)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, root)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("the Team copy is outside the accepted project")
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("the Team copy is unavailable")
	}
	return root, nil
}

// posts has already been filtered for this viewer by crewTeamActivityPostsFor.
// The Team preview is never a native transcript or a mailbox answer excerpt.
func crewTeamTerminalPostPreview(a crewTeamRegisteredAgent, posts crewTeamActivityPosts) crewTeamMessagePreview {
	latest := posts.Doing[a.ID]
	for _, post := range posts.Decisions {
		if post.AgentID == a.ID && post.OwnerID == a.OwnerID && post.At.After(latest.At) {
			latest = post
		}
	}
	if latest.AgentID != a.ID || latest.OwnerID != a.OwnerID || latest.Line == "" {
		return crewTeamMessagePreview{}
	}
	return crewTeamMessagePreview{LastMessage: crewTeamMessageLine(latest.Line), LastMessageAt: latest.At.UTC().Format(time.RFC3339Nano)}
}

// The owner can join an ordinary Crew before Team setup. Dashboard Run sharing
// is never membership, and an Off Team admits no other person.
func terminalCrewAdmission(project, person string) (crewTeam, error) {
	t, err := readCrewTeamOrNew(project, person)
	if err != nil || t.OwnerID == "" || ownerOfCrewProjectID(project) != t.OwnerID || !t.member(person) || !crewTeamAccountActive(person) || !crewTeamAccountActive(t.OwnerID) {
		return crewTeam{}, fmt.Errorf("Project unavailable or not a current member")
	}
	return t, nil
}

// terminalTeamsOfPerson lists the switched-on Teams on this server the person may join, with their names, sorted.
func terminalTeamsOfPerson(ctx context.Context, person string) ([]string, []string) {
	type entry struct{ id, name string }
	var found []entry
	root, err := crewroot.StateRoot()
	if err != nil {
		return nil, nil
	}
	entries, _ := os.ReadDir(filepath.Join(root, "team-folders"))
	for _, dir := range entries {
		// Any switched-on Team, with or without a shared folder (crewTeamsOnServer lists only those with one).
		if !dir.IsDir() {
			continue
		}
		team, err := terminalCrewAdmission(dir.Name(), person)
		if err != nil || !team.On {
			continue
		}
		found = append(found, entry{team.ProjectID, terminalTeamTitle(ctx, team)})
	}
	slices.SortFunc(found, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	ids, names := make([]string, len(found)), make([]string, len(found))
	for i, e := range found {
		ids[i], names[i] = e.id, e.name
	}
	return ids, names
}

// terminalTeamTitle is the name people know a Team's project by.
func terminalTeamTitle(ctx context.Context, team crewTeam) string {
	title := team.Name
	ownerCtx := context.WithValue(ctx, UserContextKey, &UserClaims{UserID: team.OwnerID, Username: team.OwnerID})
	if m, err := readCrewProjectMetadata(ownerCtx, crewProfileID, crewProjectRootByID(team.ProjectID)); err == nil {
		title = firstNonEmptyTrimmed(m.Title, m.Label, team.Name)
	}
	return firstNonEmptyTrimmed(title, team.ProjectID)
}

// terminalCrewsNamed returns the Crews whose name matches, among the Teams on this server the person may join.
func terminalCrewsNamed(ctx context.Context, name, person string) []string {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	var ids []string
	for _, t := range crewTeamsOnServer() {
		if _, err := terminalCrewAdmission(t.ProjectID, person); err != nil {
			continue
		}
		title := t.Name
		ownerCtx := context.WithValue(ctx, UserContextKey, &UserClaims{UserID: t.OwnerID, Username: t.OwnerID})
		if m, err := readCrewProjectMetadata(ownerCtx, crewProfileID, crewProjectRootByID(t.ProjectID)); err == nil {
			title = firstNonEmptyTrimmed(m.Title, m.Label, t.Name)
		}
		if strings.EqualFold(title, name) || strings.EqualFold(strings.TrimSpace(t.Name), name) {
			ids = append(ids, t.ProjectID)
		}
	}
	return ids
}

// A native identity is proved by this Mac's existing helper; never select or
// attach a session, and never trust a path from the request.
func terminalSessionLiveHere(ctx context.Context, provider, session, lease, agent string) bool {
	root, err := agentworksclient.DefaultLocalBridgeRoot()
	if err != nil {
		return false
	}
	state, err := agentworksclient.CallLocalBridge(ctx, root, agentworksclient.LocalBridgeRequest{Action: "list"})
	if err != nil {
		return false
	}
	for _, s := range state.AgentStates {
		if s.Online && s.HostAlive && !s.ServerClosed && s.Provider == provider && s.SessionID == session && s.ID == lease && s.AgentID == agent {
			return true
		}
	}
	return false
}

// Turn hooks already report busy/idle over the exact attachment's label channel.
// Notify the existing Team projection without writing another activity registry.
func crewTeamTerminalActivityChanged(ctx context.Context, named namedMessageAgent) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	t, row, joined, err := terminalCrewForNamed(named.ID)
	if err != nil || !joined || named.Attachment == nil {
		return
	}
	current, err := currentCrewTeamTerminal(ctx, t, row)
	if err != nil || current.Attachment.ID != named.Attachment.ID {
		return
	}
	log.Printf("[TEAM_TERMINAL_AGENT] project=%s agent=%s session=%s attachment=%s outcome=activity activity=%s", t.ProjectID, row.ID, row.ChatKey, named.Attachment.ID, current.Attachment.Activity)
	pushCrewTeamBusy(t.ProjectID)
}

// Fork to my Mac from the attached chat: the same self-fork the Mac app starts, run on this person's own paired Mac,
// which asks the server under the usual checks (shared, live, Team member, Mac connected). Nothing here decides access.
func (api *StreamingAPI) terminalTeamFork(w http.ResponseWriter, r *http.Request, claims *UserClaims, project string, named namedMessageAgent, agent string) {
	if strings.TrimSpace(agent) == "" {
		crewTeamTerminalRefused(w, 400, project, named, "fork_agent_missing", "Choose the teammate's agent to copy.")
		return
	}
	if IsLocalMode() {
		out, err := api.crewAgentForkTool(r, claims, project, "fork_from", map[string]any{"agent_key": agent})
		if err != nil {
			crewTeamTerminalRefused(w, 409, project, named, "fork_refused", err.Error())
			return
		}
		externalJSON(w, json.RawMessage(out))
		return
	}
	pair, paired := crewMacPairFor(claims.UserID, project)
	if !paired {
		crewTeamTerminalRefused(w, 409, project, named, "fork_no_mac", "Connect your own Mac to this project before copying an agent.")
		return
	}
	payload, _ := json.Marshal(map[string]string{"agent": agent})
	result := callCrewMacPair(r.Context(), claims.UserID, project, pair, crewChatCall{Operation: "agent_fork", Args: payload}, 30*time.Second)
	if result.Status != 200 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(result.Body, &failure)
		crewTeamTerminalRefused(w, 409, project, named, "fork_refused", firstNonEmptyTrimmed(failure.Error, "Your Mac could not copy this agent."))
		return
	}
	externalJSON(w, json.RawMessage(result.Body))
}
