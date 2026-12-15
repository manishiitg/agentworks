package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

const crewTeamAgentIDPrefix = "team-agent-"

// Team identity is independent of the chat binding and of where the agent runs.
// Native keys remain transport details, never the public Team message address.
type crewTeamRegisteredAgent struct {
	// A projected linked row is for reads only. Save its original sharing on unrelated writes.
	savedInTeam *bool
	savedPeople []string
	savedShared bool

	Kind     string            `json:"kind,omitempty"`
	Terminal *crewTeamTerminal `json:"terminal,omitempty"`
	ID       string            `json:"id"`
	OwnerID  string            `json:"owner_id"`
	Tab      string            `json:"tab"`
	ChatKey  string            `json:"chat_key"`
	Name     string            `json:"name"`
	Purpose  string            `json:"purpose,omitempty"`
	Examples []string          `json:"examples,omitempty"`
	Place    string            `json:"place"`
	// Two separate choices (#8197, owner 15 Dec 10:03, "Pair vs Share"). Pair, who works in this chat with its person:
	// Whole Team (InTeam), chosen people (People) or only its person (neither); they read the whole chat and type in
	// it. Share, "Let the Team ask it": the whole Team and their agents may message it and get answers, without seeing
	// the chat.
	InTeam            bool              `json:"in_team"`
	People            []string          `json:"people,omitempty"`
	Shared            bool              `json:"shared,omitempty"`
	Rule              crewTeamAgentRule `json:"rule"`
	ForkedFromAgentID string            `json:"forked_from_agent_id,omitempty"`
	ForkedFromOwnerID string            `json:"forked_from_owner_id,omitempty"`
	ForkedFromName    string            `json:"forked_from_name,omitempty"`
}

var crewTeamAgentRegistryLocks sync.Map

func crewTeamRecordMutex(dir string) *sync.Mutex {
	v, _ := crewTeamAgentRegistryLocks.LoadOrStore(dir, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// Team people, agent identities and agent settings live in the same record.
// Native agent discovery fills metadata; only an agent's person changes its rule.
// crewTeamNoChatLogged holds the agents already logged as having no chat yet.
var crewTeamNoChatLogged sync.Map

// A saved or explicit choice wins. Only a never-chosen agent gets the shared default.
func crewTeamDefaultInTeam(choice *bool) bool {
	if choice != nil {
		return *choice
	}
	return true // every new chat in a Team project starts Team: listed and readable (owner, 12 Dec, #7509; replaces #7404 Private)
}

// crewTeamNewAgentInTeam is how person's new agent in t starts. An online project's agent (on its own record, or a
// Team's copy of it) is Team in a Team project and its maker's only in their own space (crewServerNewAgentInTeam);
// an explicit choice saves an older agent as it was. A Mac Team's: an explicit choice wins, otherwise Team unless its
// maker chose Private for their new agents.
func crewTeamNewAgentInTeam(t crewTeam, person string, choice *bool) bool {
	// Every new chat starts Only me (#8197, owner 15 Dec): app, Claude Code, Codex, on a Mac or online. Its person
	// shares it with chosen people or the whole Team from its box or its chat.
	// A Mac's own "new chats join the Team" default (older apps report it true) is not a choice here.
	if agentSharingOn() {
		return false
	}
	online := func(project, maker string) bool {
		if choice != nil && !*choice {
			return false
		}
		return crewServerNewAgentInTeam(project, maker)
	}
	if !IsLocalMode() && crewLivesOnServer(t.ProjectID) {
		return online(t.ProjectID, person)
	}
	if project, ok := crewTeamMemberProjectID(person); ok && project != t.ProjectID {
		if maker := crewTeamProjectMaker(person); maker != "" && !IsLocalMode() {
			return online(project, maker)
		}
	}
	return crewTeamDefaultInTeam(choice) && t.AgentDefaults[person] != crewTeamAudienceOnlyMe
}

// A new agent has no rule of its own: no limits (it helps teammates as it helps its person). Saved agents keep theirs.
func crewTeamDefaultRule() crewTeamAgentRule {
	return crewTeamAgentRule{}
}

func assignCrewTeamAgentIDs(t crewTeam, people []crewTeamAgentsPerson) error {
	return assignCrewTeamAgentIDsWithDefault(t, people, crewOwnerDefaultAgentKey(t.ProjectID))
}

var (
	crewTeamAgentRegistryWrites    atomic.Int64
	crewTeamAgentRegistryDiskReads atomic.Int64
)

func assignCrewTeamAgentIDsFastReadOnly(t crewTeam, filename string, people []crewTeamAgentsPerson, ownerDefaultKey string) bool {
	if t.RegistryVersion != 1 || t.sourceMtime == 0 || crewTeamWriteGen.Load() != t.sourceGen {
		return false
	}
	info, err := os.Stat(filename)
	if err != nil || info.Size() != t.sourceSize || info.ModTime().UnixNano() != t.sourceMtime {
		return false
	}
	bySource := make(map[string]string, len(t.Agents))
	byChat := make(map[string]string, len(t.Agents))
	for id, a := range t.Agents {
		if _, isProject := crewTeamMemberProjectID(a.OwnerID); isProject && crewTeamProjectMaker(a.OwnerID) == "" {
			return false // bare project identity needs pruning under lock
		}
		source := a.OwnerID + "/" + a.Tab
		chat := a.OwnerID + "/" + a.ChatKey
		if a.OwnerID == "" || a.Tab == "" || id != a.ID || bySource[source] != "" || a.ChatKey == "" || byChat[chat] != "" {
			return false
		}
		if _, err := uuid.Parse(strings.TrimPrefix(id, crewTeamAgentIDPrefix)); err != nil || !strings.HasPrefix(id, crewTeamAgentIDPrefix) {
			return false
		}
		bySource[source] = id
		byChat[chat] = id
	}
	acceptedByPerson := make([][]crewTeamAgent, len(people))
	for i := range people {
		if !t.memberOrProject(people[i].UserID) && !crewServerProjectMaker(t.ProjectID, people[i].UserID) {
			continue
		}
		accepted := make([]crewTeamAgent, 0, len(people[i].Agents))
		for _, discovered := range people[i].Agents {
			if discovered.ChatKey == "" {
				if _, seen := crewTeamNoChatLogged.LoadOrStore(t.ProjectID+"/"+people[i].UserID+"/"+discovered.Tab, true); !seen {
					log.Printf("[CREW_TEAM] project=%s event=agent_registry_row_refused person=%s tab=%q reason=%q", t.ProjectID, people[i].UserID, discovered.Tab, "agent has no chat yet")
				}
				continue
			}
			tab := discovered.Tab
			if crewTeamDefaultAgentWithKey(t, people[i].UserID, discovered.ChatKey, ownerDefaultKey) || tab == macDefaultTab {
				tab = macDefaultTab
			}
			source := people[i].UserID + "/" + tab
			chat := people[i].UserID + "/" + discovered.ChatKey
			id := bySource[source]
			if existing := byChat[chat]; existing != "" {
				if id != "" && id != existing {
					if people[i].UserID == t.OwnerID && tab == macDefaultTab && discovered.ChatKey == ownerDefaultKey {
						return false // default agent moved onto an existing chat -> write path
					}
					log.Printf("[CREW_TEAM] project=%s event=agent_registry_row_refused person=%s tab=%q reason=%q", t.ProjectID, people[i].UserID, tab, "Team chat is already bound to another agent")
					continue
				}
				id = existing
			}
			record, ok := t.Agents[id]
			if !ok {
				return false // newly discovered agent -> write path
			}
			if record.Tab != tab || record.ChatKey != discovered.ChatKey || record.Name != discovered.Name || record.Place != discovered.Place ||
				(strings.TrimSpace(discovered.Purpose) != "" && record.Purpose != discovered.Purpose) ||
				!slices.Equal(record.Examples, discovered.Examples) {
				return false // persisted metadata changed -> write path
			}
			shown := t.withProjectRecord(record)
			discovered.ID, discovered.Purpose, discovered.Address = id, shown.Purpose, crewTeamAgentBridgeAddress(record.OwnerID, id)
			discovered.withSharing(shown)
			accepted = append(accepted, discovered)
		}
		acceptedByPerson[i] = accepted
	}
	for i := range people {
		people[i].Agents = acceptedByPerson[i]
	}
	return true
}

func assignCrewTeamAgentIDsWithDefault(t crewTeam, people []crewTeamAgentsPerson, ownerDefaultKey string) error {
	return assignCrewTeamAgentIDsWithDefaultCtx(nil, t, people, ownerDefaultKey)
}

func assignCrewTeamAgentIDsWithDefaultCtx(ctx context.Context, t crewTeam, people []crewTeamAgentsPerson, ownerDefaultKey string) error {
	dir, err := crewTeamDir(t.ProjectID)
	if err != nil {
		return err
	}
	filename := filepath.Join(dir, "team.json")
	if assignCrewTeamAgentIDsFastReadOnly(t, filename, people, ownerDefaultKey) {
		return nil
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	defer mu.Unlock()
	current := t
	current.RegistryVersion = 1
	raw, err := os.ReadFile(filename)
	if err == nil {
		crewTeamAgentRegistryDiskReads.Add(1)
		if st := crewTeamReqStatsFrom(ctx); st != nil {
			st.teamDecodes.Add(1)
		}
		current = crewTeam{}
		if err = json.Unmarshal(raw, &current); err == nil {
			current = current.withSharingModel(crewTeamSavedPairs(raw, current))
		}
		if err != nil || current.RegistryVersion != 1 || current.ProjectID != t.ProjectID || current.OwnerID != t.OwnerID || t.On && !current.On {
			return fmt.Errorf("Team registry is unavailable")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if current.Agents == nil {
		current.Agents = map[string]crewTeamRegisteredAgent{}
	}
	changed := false
	// An online project's agents belong to their maker (project:<id>/<maker>, owner 26 Nov); rows saved under the bare
	// project identity before that are dropped, so those agents start again as Only me.
	for id, a := range current.Agents {
		if _, isProject := crewTeamMemberProjectID(a.OwnerID); isProject && crewTeamProjectMaker(a.OwnerID) == "" {
			delete(current.Agents, id)
			changed = true
		}
	}
	bySource := map[string]string{}
	byChat := map[string]string{}
	created := []crewTeamRegisteredAgent{}
	for id, a := range current.Agents {
		source := a.OwnerID + "/" + a.Tab
		chat := a.OwnerID + "/" + a.ChatKey
		if a.OwnerID == "" || a.Tab == "" || id != a.ID || bySource[source] != "" || a.ChatKey == "" || byChat[chat] != "" {
			return fmt.Errorf("Team registry is inconsistent")
		}
		if _, err := uuid.Parse(strings.TrimPrefix(id, crewTeamAgentIDPrefix)); err != nil || !strings.HasPrefix(id, crewTeamAgentIDPrefix) {
			return fmt.Errorf("Team agent identity is invalid")
		}
		bySource[source] = id
		byChat[chat] = id
	}
	for i := range people {
		if !current.memberOrProject(people[i].UserID) && !crewServerProjectMaker(current.ProjectID, people[i].UserID) {
			people[i].Agents = nil
			continue
		}
		accepted := make([]crewTeamAgent, 0, len(people[i].Agents))
		for _, discovered := range people[i].Agents {
			a := &discovered
			// An agent without a chat yet (a Mac default agent that is not ready) has no stable
			// identity to bind. Saving it would leave a row the check above refuses,
			// which made the whole Team registry unavailable until fixed by hand.
			if a.ChatKey == "" {
				// Every Team read sees it again: log it once per server run, not on each read.
				if _, seen := crewTeamNoChatLogged.LoadOrStore(t.ProjectID+"/"+people[i].UserID+"/"+a.Tab, true); !seen {
					log.Printf("[CREW_TEAM] project=%s event=agent_registry_row_refused person=%s tab=%q reason=%q", t.ProjectID, people[i].UserID, a.Tab, "agent has no chat yet")
				}
				continue
			}
			tab := a.Tab
			if crewTeamDefaultAgentWithKey(current, people[i].UserID, a.ChatKey, ownerDefaultKey) || tab == macDefaultTab {
				tab = macDefaultTab
			}
			source := people[i].UserID + "/" + tab
			chat := people[i].UserID + "/" + a.ChatKey
			id := bySource[source]
			if existing := byChat[chat]; existing != "" {
				if id != "" && id != existing && people[i].UserID == current.OwnerID && tab == macDefaultTab && a.ChatKey == ownerDefaultKey {
					// The default agent moved onto an existing chat. Identity and privacy stay
					// with each chat; only their role/tab changes.
					previous := current.Agents[id]
					physical, ok := strings.CutPrefix(previous.ChatKey, t.ProjectID+codeChatSideMarker)
					if ok && physical != "" && physical != macDefaultTab && bySource[previous.OwnerID+"/"+physical] == "" {
						previous.Tab = physical
						current.Agents[id] = previous
						changed = true
						delete(bySource, source)
						bySource[previous.OwnerID+"/"+physical] = id
						log.Printf("[CREW_TEAM] project=%s event=agent_main_role_changed agent=%s main=false in_team=%v", t.ProjectID, id, previous.pairedWithWholeTeam())
						id = existing
					}
				}
				if id != "" && id != existing {
					log.Printf("[CREW_TEAM] project=%s event=agent_registry_row_refused person=%s tab=%q reason=%q", t.ProjectID, people[i].UserID, tab, "Team chat is already bound to another agent")
					continue
				}
				id = existing
			}
			record, ok := current.Agents[id]
			if !ok {
				id = crewTeamAgentIDPrefix + uuid.NewString()
				inTeam := !strings.HasPrefix(tab, "rc-") && crewTeamNewAgentInTeam(current, people[i].UserID, a.initialInTeam)
				record = crewTeamRegisteredAgent{ID: id, OwnerID: people[i].UserID, Tab: tab, InTeam: inTeam, Rule: crewTeamDefaultRule()}
				created = append(created, record)
				changed = true
				bySource[source] = id
			}
			if record.Tab != tab && (record.Tab == macDefaultTab || tab == macDefaultTab) {
				log.Printf("[CREW_TEAM] project=%s event=agent_default_role_changed agent=%s default=%v in_team=%v", t.ProjectID, id, tab == macDefaultTab, record.pairedWithWholeTeam())
			}
			delete(bySource, record.OwnerID+"/"+record.Tab)
			if record.Tab != tab {
				record.Tab = tab
				changed = true
			}
			delete(byChat, record.OwnerID+"/"+record.ChatKey)
			byChat[chat] = id
			bySource[source] = id
			if record.ChatKey != a.ChatKey || record.Name != a.Name || record.Place != a.Place {
				record.ChatKey, record.Name, record.Place = a.ChatKey, a.Name, a.Place
				changed = true
			}
			if strings.TrimSpace(a.Purpose) != "" && record.Purpose != a.Purpose {
				record.Purpose = a.Purpose // a purpose saved with a share stays until the agent reports its own (#4715)
				changed = true
			}
			if !slices.Equal(record.Examples, a.Examples) {
				record.Examples = a.Examples
				changed = true
			}
			current.Agents[id] = record
			// The row shows the saved purpose: a teammate's Mac often reports none for an agent shared from the Team
			// tab, and without it the share card asks for setup again however often it is done.
			// An online project's agent shows its sharing from the project's own record, not this Team's copy (#6792).
			shown := current.withProjectRecord(record)
			a.ID, a.Purpose, a.Address = id, shown.Purpose, crewTeamAgentBridgeAddress(record.OwnerID, id)
			a.withSharing(shown)
			accepted = append(accepted, *a)
		}
		people[i].Agents = accepted
	}
	if !changed {
		return nil
	}
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	if err = writeCrewTeamFileAtomic(dir, current); err != nil {
		return err
	}
	crewTeamAgentRegistryWrites.Add(1)
	if st := crewTeamReqStatsFrom(ctx); st != nil {
		st.registryWrites.Add(1)
	}
	for _, a := range created {
		share, reason := crewTeamAudienceWholeTeam, "new_chat_in_team"
		if !a.pairedWithWholeTeam() {
			share, reason = crewTeamAudienceOnlyMe, "private_choice"
		}
		log.Printf("[CREW_TEAM] event=share_default project=%s user=%s agent=%s share=%s reason=%s", current.ProjectID, logUsernameForUserID(a.OwnerID), a.ID, share, reason)
	}

	return nil
}

// Native keys are accepted only inside the transport/discovery adapter. Team
// controls and addresses use IDs; ownership is checked even for an exact ID.
func (t crewTeam) registeredAgent(person, key string) (crewTeamRegisteredAgent, bool) {
	if a, ok := t.Agents[key]; ok {
		return a, a.OwnerID == person
	}
	// Exact chat identity wins before role aliases, including while discovery
	// is catching up with a changed default agent pointer.
	for _, a := range t.Agents {
		if a.OwnerID == person && a.ChatKey == key {
			return a, true
		}
	}
	for _, a := range t.Agents {
		if a.OwnerID == person && a.Tab == key {
			return a, true
		}
	}
	// Only an unresolved owner binding can need the default agent role alias. Ordinary
	// registry IDs, exact chats and physical tabs above require no manifest read.
	if person == t.OwnerID {
		for _, a := range t.Agents {
			if a.OwnerID == person && a.Tab == macDefaultTab && crewTeamDefaultAgent(t, person, key) {
				return a, true
			}
		}
	}
	return crewTeamRegisteredAgent{}, false
}

func updateCrewTeamRegisteredAgent(project, person, id string, change func(*crewTeamRegisteredAgent)) error {
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	defer mu.Unlock()
	t, err := readCrewTeam(project)
	if err != nil {
		return err
	}
	a, ok := t.Agents[id]
	if !ok || a.OwnerID != person || !crewTeamSourceRowAdmits(t, person, a) || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(crewTeamRowRunsAs(person)) {
		log.Printf("[CREW_TEAM] project=%s event=agent_rule_refused user=%s agent=%s found=%t owner_match=%t project_owner_match=%t reason=%q",
			project, logUsernameForUserID(person), id, ok, ok && a.OwnerID == person, ownerOfCrewProjectID(project) == t.OwnerID, "registry_update_refused")
		return errCrewTeamAgentNotYours
	}
	before, beforePeople, beforeShared := a.audience(), len(a.People), a.Shared
	change(&a)
	t.Agents[id] = a
	t.Revision++
	if err = writeCrewTeamFileAtomic(dir, t); err != nil {
		return err
	}
	if (before != a.audience() || beforePeople != len(a.People) || beforeShared != a.Shared) && a.savedInTeam == nil {
		log.Printf("[CREW_TEAM] event=audience_saved project=%s agent=%s before=%s pair=%s people=%d shared_before=%t shared=%t reason=agent_update", project, id, before, a.audience(), len(a.People), beforeShared, a.Shared)
	}
	publishCrewPanelChanged(project)
	go pushCrewTeamRecordChanged(t)
	go crewServerNotifyLinkedTeams(project) // Teams that include this online project read its rows from here
	return nil
}

// Shared by directory discovery and message admission. No calling-Crew restriction.
func crewTeamAgentsVisible(t crewTeam, person string) bool {
	return t.On && crewTeamMemberCurrent(t, person) && crewTeamAccountActive(t.OwnerID) && ownerOfCrewProjectID(t.ProjectID) == t.OwnerID
}

// A linked project's maker row and a direct row both identify the caller's own agents.
func (t crewTeam) ownsAgentRow(caller, rowOwner string) bool {
	return caller != "" && (caller == rowOwner || crewTeamProjectOwnedBy(t, rowOwner, caller))
}

// crewTeamAgentByID admits a Team message by actual agent ownership, never by
// Crew editing rights. Own agents need no sharing grant; other agents still require Ask access.
func crewTeamAgentByID(ctx context.Context, project, caller, id string) (crewTeamAgent, string, error) {
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamAgentsVisible(t, caller) {
		return crewTeamAgent{}, "", fmt.Errorf("This project's Team is not available to you")
	}
	compared := []string{}
	for _, person := range teamAgentsByPerson(ctx, t, caller) {
		for _, agent := range person.Agents {
			own := t.ownsAgentRow(caller, person.UserID)
			askable := own || agent.canBeAsked(person.UserID, caller)
			if askable {
				compared = append(compared, agent.ID)
			}
			if agent.ID == id && askable {
				logOnChange("agent_lookup|"+project+"|"+id+"|"+caller, "[CREW_TEAM] event=agent_lookup project=%s agent=%s caller=%s own=%t private=%t outcome=allowed", project, id, caller, own, agent.private())
				return agent, person.UserID, nil
			}
		}
	}
	log.Printf("[CREW_TEAM] project=%s event=agent_lookup_refused agent_id=%q caller_id=%q compared_agent_ids=%q", project, id, caller, compared)
	return crewTeamAgent{}, "", fmt.Errorf("That agent isn't in this project's Team now")
}

func (api *StreamingAPI) resolveTeamAgentTarget(ctx context.Context, target triggerTarget, id string) (triggerTarget, error) {
	caller := GetUserIDFromContext(ctx)
	t, err := readCrewTeam(target.CrewID)
	if err != nil {
		return target, err
	}
	a, ok := t.Agents[id]
	if !ok {
		return target, fmt.Errorf("Choose the current agent address from list_agents")
	}
	if a.OwnerID != caller {
		return crewTeamBridgeTarget(ctx, caller, crewTeamAgentAddressIn(t, id))
	}
	// Own-agent access is not a Team sharing grant.
	if !crewProjectOwnedByCaller(caller, target.Path) {
		return target, fmt.Errorf("own project unavailable")
	}
	key := crewTeamNativeChatKey(t.ProjectID, a.OwnerID, crewTeamAgent{Tab: a.Tab, ChatKey: a.ChatKey})
	target.CrewOwner = a.OwnerID
	target.Chat = &codeChat{OwnerID: a.OwnerID, ID: key, Key: key, Name: a.Name, Purpose: a.Purpose}
	return target, nil
}

func crewTeamNativeChatKey(project, owner string, agent crewTeamAgent) string {
	if crewRelayTwin(project) && owner == ownerOfCrewProjectID(project) {
		return macSharedAgentChatKey(project, agent.Tab)
	}
	return agent.ChatKey
}

func crewTeamSendingAgent(ctx context.Context, project, person, chatKey string) (crewTeamAgent, error) {
	t, err := readCrewTeam(project)
	if err != nil || !crewTeamAgentsVisible(t, person) {
		return crewTeamAgent{}, fmt.Errorf("This project's Team is not available to you")
	}
	defaultKey := crewOwnerDefaultAgentKey(project)
	for _, p := range teamAgentsByPersonWithDefault(ctx, t, person, defaultKey) {
		if p.UserID != person {
			continue
		}
		for _, a := range p.Agents {
			macMatch := (strings.EqualFold(strings.TrimSpace(a.Place), "mac") || crewTeamAgentOnMac(t, person)) && a.Tab != "" && macSharedAgentChatKey(project, a.Tab) == chatKey
			if !a.private() && (a.ChatKey == chatKey || crewTeamNativeChatKey(project, person, a) == chatKey || macMatch || crewTeamDefaultAgentWithKey(t, person, chatKey, defaultKey) && crewTeamDefaultAgentWithKey(t, person, a.ChatKey, defaultKey)) {
				return a, nil
			}
		}
	}
	return crewTeamAgent{}, nil // A private sender keeps its ordinary chat endpoint.
}

// Re-resolve queued messages and replies by ID. The saved chat key cannot route
// to another person after a move, and an old ID cannot bypass removal/Only me.
func resolveTeamMessageEndpoint(ctx context.Context, endpoint agentMessageEndpoint, viewer string) (agentMessageEndpoint, string, error) {
	if err := crewTeamAdmitEndpoint(ctx, viewer, endpoint); err != nil {
		return endpoint, "", err
	}
	t, found := crewTeamOfAgent(endpoint.ID, endpoint.TeamAgentID)
	if !found {
		return endpoint, "", fmt.Errorf("That agent isn't in this project's Team now")
	}
	a, owner, err := crewTeamAgentByID(ctx, t.ProjectID, viewer, endpoint.TeamAgentID)
	if err != nil {
		return endpoint, "", err
	}
	if crewTeamRowRunsAs(owner) != endpoint.UserID || crewTeamRowProject(t, owner) != endpoint.ID {
		return endpoint, "", fmt.Errorf("Team agent owner changed")
	}
	endpoint.ChatKey = crewTeamNativeChatKey(endpoint.ID, owner, a)
	route := "server"
	place := strings.TrimSpace(a.Place)
	rawPlace := strings.TrimSpace(t.Agents[endpoint.TeamAgentID].Place)
	if crewRelayTwin(endpoint.ID) && owner == ownerOfCrewProjectID(endpoint.ID) {
		route = "owner_mac"
	} else if strings.EqualFold(place, "mac") || strings.EqualFold(rawPlace, "mac") {
		route = "member_mac"
	} else if rawPlace == "" && a.Tab != "" {
		prefix := endpoint.ID + codeChatSideMarker
		if strings.HasPrefix(a.ChatKey, prefix+"root-") || strings.HasPrefix(a.ChatKey, prefix+"mac-") {
			if _, hasMac := crewMacPairForTeam(owner, t); hasMac {
				route = "member_mac"
			}
		}
	}
	if route == "server" {
		endpoint.Session = a.sessionID
	}
	return endpoint, route, nil
}

// Agent deletion removes its public identity, not another agent's sharing.
func removeCrewAgentListing(project, person, key string) error {
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	t, err := readCrewTeam(project)
	if os.IsNotExist(err) {
		mu.Unlock()
		return nil
	}
	if err != nil {
		mu.Unlock()
		return err
	}
	for id, a := range t.Agents {
		if a.OwnerID == person && (a.ChatKey == key || crewTeamNativeChatKey(project, person, crewTeamAgent{Tab: a.Tab, ChatKey: a.ChatKey}) == key) {
			delete(t.Agents, id)
		}
	}
	t.Revision++
	err = writeCrewTeamFileAtomic(dir, t)
	mu.Unlock()
	if err == nil {
		go pushCrewTeamRecordChanged(t)
	}
	return err
}
