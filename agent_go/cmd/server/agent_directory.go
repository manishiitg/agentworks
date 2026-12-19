package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (api *StreamingAPI) authorizeAgentDirectoryRequest(w http.ResponseWriter, r *http.Request) (*UserClaims, context.Context, string, bool) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthenticated", "Sign in to see the agents you can reach.")
		return nil, nil, "", false
	}
	ctx := r.Context()
	project := strings.TrimSpace(r.URL.Query().Get("crew"))
	if project != "" {
		root := crewProjectRootByID(project)
		if root == "" {
			log.Printf("[AGENT_DIRECTORY] event=refused project=%s user=%s reason=not_found", project, sanitizeUserIDForPath(claims.UserID))
			externalError(w, 404, "crew_unavailable", "This project is unavailable.")
			return nil, nil, "", false
		}
		allowed := crewProjectOwnedByCaller(claims.UserID, root)
		if !allowed && !IsLocalMode() {
			if ref, ok := resolveCrewPath(ctx, claims.UserID, root); ok && crewAccessFor(claims, ref) != crewAccessNone {
				allowed = true
			} else if team, err := readCrewTeam(project); err == nil && crewTeamAgentsVisible(team, claims.UserID) {
				allowed = true
			}
		}
		if !allowed {
			log.Printf("[AGENT_DIRECTORY] event=refused project=%s user=%s reason=no_access", project, sanitizeUserIDForPath(claims.UserID))
			externalError(w, 404, "crew_unavailable", "This project is unavailable.")
			return nil, nil, "", false
		}
		ctx = withDirectoryThisCrew(ctx, root)
	}
	return claims, ctx, project, true
}

func applyAgentDirectoryViewAndQuery(out map[string]interface{}, view, query string) {
	filterAgentDirectory(out, query)
	// "Message other agents" (owner, 3 Nov): your own agents, agents others published, and Crews you own or that are
	// shared with you (Everyone or you by name) with their shared agents. Not every Goal or Flow you can open.
	if view == "message" {
		if list, ok := out["agents"].([]map[string]interface{}); ok {
			kept := list[:0]
			for _, row := range list {
				if kind, _ := row["kind"].(string); kind != "goal" {
					kept = append(kept, row)
				}
			}
			out["agents"] = kept
		}
	}
}

// The browser and Builder tools use the same caller-authorized directory.
func (api *StreamingAPI) handleAgentDirectory(w http.ResponseWriter, r *http.Request) {
	claims, ctx, project, ok := api.authorizeAgentDirectoryRequest(w, r)
	if !ok {
		return
	}
	if target := r.URL.Query().Get("agent_status"); target != "" {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		out, err := api.readAgentStatus(ctx, claims, target, false, limit)
		if err != nil {
			agentStatusHTTPError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		externalJSON(w, out)
		return
	}
	view := r.URL.Query().Get("view")
	query := r.URL.Query().Get("query")
	currentChat := strings.TrimSpace(r.URL.Query().Get("current_chat"))
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope == "local" {
		ctx = withDirectoryLocalOnly(ctx)
	}
	networkRows := r.URL.Query().Get("network_rows") == "1"
	if networkRows {
		ctx = withDirectoryNetworkRowsOnly(ctx)
	}
	rWithCtx := r.WithContext(ctx)
	sharedKey := strings.Join([]string{"agent_directory", claims.UserID, project, view, query, currentChat, scope, strconv.FormatBool(networkRows)}, "\x00")
	writeSharedRead(w, rWithCtx, sharedKey, func(outW http.ResponseWriter, req *http.Request) {
		out, err := listAgentDirectory(req.Context(), claims, api)
		if err != nil {
			externalError(outW, http.StatusServiceUnavailable, "directory_unavailable", "Could not load your agents. Try again.")
			return
		}
		outW.Header().Set("Cache-Control", "no-store")
		if view == "mention" && project != "" {
			out["mention_picker"] = buildMentionPickerPayload(req.Context(), claims, api, project, crewProjectRootByID(project), currentChat, query, out)
		} else {
			applyAgentDirectoryViewAndQuery(out, view, query)
		}
		externalJSON(outW, out)
	})
}

// handleAgentDirectoryRemote returns only remote network rows so the local
// GET /api/agent-directory?scope=local response never waits on a remote server.
func (api *StreamingAPI) handleAgentDirectoryRemote(w http.ResponseWriter, r *http.Request) {
	claims, ctx, project, ok := api.authorizeAgentDirectoryRequest(w, r)
	if !ok {
		return
	}
	view := r.URL.Query().Get("view")
	query := r.URL.Query().Get("query")
	rWithCtx := r.WithContext(ctx)
	sharedKey := strings.Join([]string{"agent_directory_remote", claims.UserID, project, view, query}, "\x00")
	writeSharedRead(w, rWithCtx, sharedKey, func(outW http.ResponseWriter, req *http.Request) {
		out, err := listAgentDirectoryRemote(req.Context(), claims, api)
		if err != nil {
			externalError(outW, http.StatusServiceUnavailable, "directory_unavailable", "Could not load your remote agents. Try again.")
			return
		}
		outW.Header().Set("Cache-Control", "no-store")
		applyAgentDirectoryViewAndQuery(out, view, query)
		externalJSON(outW, out)
	})
}

// listAgentDirectory is the one list of agents a person can use (PLAT-861-297, owner 2026-10-20: "all should be a
// group of agents users can easily.. once shared"): every Crew they own or that is shared with them,
// and their agents connected through AgentBridge (local Claude Code and others). From inside a Crew, only that Crew, its Team and the Crews linked to it show (crew_reach.go).
// Rows come only from the existing access paths, and the list is built only when asked, never at message start (except a
// Crew agent's new network message on the Mac, checked against its own list).
// directoryThisCrewKey carries the folder of the Crew whose agent is asking, so the list can say which Crew is "this" one.
type directoryThisCrewKey struct{}
type directoryLocalOnlyKey struct{}
type directoryNetworkRowsOnlyKey struct{}

func withDirectoryThisCrew(ctx context.Context, crewPath string) context.Context {
	if strings.TrimSpace(crewPath) == "" {
		return ctx
	}
	return context.WithValue(ctx, directoryThisCrewKey{}, crewPath)
}

func withDirectoryLocalOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, directoryLocalOnlyKey{}, true)
}

func directoryLocalOnly(ctx context.Context) bool {
	localOnly, _ := ctx.Value(directoryLocalOnlyKey{}).(bool)
	return localOnly
}

func withDirectoryNetworkRowsOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, directoryNetworkRowsOnlyKey{}, true)
}

func directoryNetworkRowsOnly(ctx context.Context) bool {
	networkRowsOnly, _ := ctx.Value(directoryNetworkRowsOnlyKey{}).(bool)
	return networkRowsOnly
}

// directoryRelationRank orders the Crew rows: the Crew the agent works in, then the person's own, their Teams', then the rest.
var directoryRelationRank = map[string]int{"this_crew": 0, "yours": 1, "team": 2, "shared": 3}

func listAgentDirectory(ctx context.Context, claims *UserClaims, apis ...*StreamingAPI) (map[string]interface{}, error) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		return map[string]interface{}{"agents": []map[string]interface{}{}}, nil
	}
	started := time.Now()
	networkRowsOnly := directoryNetworkRowsOnly(ctx)
	ctx, finishReads := startDirectoryRegistryReads(ctx)
	defer finishReads()
	agents := []map[string]interface{}{}
	here, _ := ctx.Value(directoryThisCrewKey{}).(string)
	thisCrew := ""
	var callerTeamSet *crewCallerTeamProjectSet
	teamScans := 0
	if !IsLocalMode() {
		callerTeamSet = buildCrewCallerTeamProjectSet(claims.UserID)
		teamScans = 1
	}
	type cachedTeam struct {
		team crewTeam
		err  error
	}
	var teamCacheMu sync.Mutex
	teamCache := make(map[string]cachedTeam, 16)
	teamDiskReads := 0
	getTeam := func(projectID string) (crewTeam, error) {
		if callerTeamSet != nil && !callerTeamSet.knownTeamDirs[projectID] {
			return crewTeam{}, os.ErrNotExist
		}
		teamCacheMu.Lock()
		if cached, ok := teamCache[projectID]; ok {
			teamCacheMu.Unlock()
			return cached.team, cached.err
		}
		teamCacheMu.Unlock()
		team, err := readCrewTeam(projectID)
		teamCacheMu.Lock()
		if cached, ok := teamCache[projectID]; ok {
			teamCacheMu.Unlock()
			return cached.team, cached.err
		}
		teamDiskReads++
		teamCache[projectID] = cachedTeam{team: team, err: err}
		teamCacheMu.Unlock()
		return team, err
	}

	// Run independent directory read stages concurrently and share their results
	// across crew/bridge/named/annotate phases so each store is read once per request (#6901).
	var (
		snapshot          agentMessageStore
		snapshotErr       error
		hosted            = map[hostedAgentKey]namedMessageAgent{}
		named             = map[string]namedMessageAgent{}
		snapMS            int64
		crews             []map[string]interface{}
		crewsErr          error
		crewsMS           int64
		macRows           []map[string]any
		callerReaches     []crewTeamReachableAgent
		callerOwn         []crewTeamReachableAgent
		viewerBridgeItems []map[string]interface{}
		teamBridgeMS      int64
		preferences       productConversationRegistryDocument
		preferenceErr     error
		dirSource         agentInfoDirectorySource
		hasDirSource      bool
	)
	var initWG sync.WaitGroup
	initWG.Add(4)
	go func() {
		defer initWG.Done()
		tSnap := time.Now()
		snapshot, snapshotErr = readAgentMessageSnapshot(ctx)
		if snapshotErr == nil {
			for _, a := range uniqueHostedAgents(snapshot.Agents) {
				if a.UserID == claims.UserID && a.Hosted != nil {
					hosted[hostedAgentKey{a.UserID, *a.Hosted}] = a
				}
			}
			for _, a := range snapshot.Agents {
				if a.UserID == claims.UserID {
					named[a.ID] = a
				}
			}
		}
		snapMS = time.Since(tSnap).Milliseconds()
	}()
	go func() {
		defer initWG.Done()
		// The same rows on the website and over MCP: the person's live access decides, not connection scopes.
		tCrews := time.Now()
		crews, crewsErr = listAccessibleWorkspaceProjectsWithTeamSet(ctx, claims, "", callerTeamSet)
		crewsMS = time.Since(tCrews).Milliseconds()
	}()
	go func() {
		defer initWG.Done()
		tTeamBridge := time.Now()
		if !IsLocalMode() {
			macRows = macSharedAgentRows(claims.UserID)
		}
		callerReaches, callerOwn = crewTeamReachAndOwnProjectRows(ctx, claims.UserID, getTeam)
		// A joined online project's Builder turn also lists the Team agents it may ask as the project (#3664).
		if viewer := crewTeamViewer(ctx, claims.UserID); viewer != claims.UserID {
			vReaches, vOwn := crewTeamReachAndOwnProjectRows(ctx, viewer, getTeam)
			viewerBridgeItems = crewTeamBridgeDirectoryItemsWithLoader(vReaches, vOwn, getTeam)
		}
		teamBridgeMS = time.Since(tTeamBridge).Milliseconds()
	}()
	go func() {
		defer initWG.Done()
		// Hiding and runtime metadata reuse this single per-request registry read.
		if len(apis) > 0 && apis[0] != nil {
			dirSource, preferenceErr = apis[0].agentDirectorySource(ctx, claims.UserID)
			if preferenceErr == nil {
				preferences = dirSource.Document
				hasDirSource = true
			}
		} else {
			registryPath := productConversationRegistryPath(claims.UserID)
			registryMu := productConversationRegistryMutex(registryPath)
			registryMu.RLock()
			preferences, preferenceErr = defaultProductConversationRegistryStore().directoryReadDocument(ctx, registryPath)
			registryMu.RUnlock()
		}
	}()
	initWG.Wait()
	if crewsErr != nil {
		return nil, crewsErr
	}
	// Asked from inside a Crew, only this Crew, its Team and the Crews linked to it are listed, with their agents
	// (owner, 7 and 19 Nov). Over MCP from outside a Crew there is no "here" and nothing changes.
	reach, _ := crewReachFrom(ctx, here)
	type crewDirSlice struct {
		rows     []map[string]interface{}
		thisCrew string
		err      error
	}
	crewResults := make([]crewDirSlice, len(crews))
	processCrew := func(idx int, crew map[string]interface{}) {
		id, _ := crew["id"].(string)
		profileID, _ := crew["profile_id"].(string)
		crewPath, _ := crew["workspace_path"].(string)
		name, _ := crew["name"].(string)
		owner := claims.UserID
		if crewOwner, ok := crewProjectOwnerID(crewPath); ok {
			owner = crewOwner
		}
		owned := crewProjectOwnedByCallerStrict(claims.UserID, crewPath)
		// A co-owner of a server project lists its chats like the main owner (#4774); Users do not.
		builds := owned || profileID == crewProfileID && crewLivesOnServer(id) && crewSeatBuilderWithTeamSet(crewPath, claims.UserID, callerTeamSet)
		var team crewTeam
		var teamErr error
		var inTeam bool
		if !(networkRowsOnly && reach == nil) {
			team, teamErr = getTeam(id)
			inTeam = !IsLocalMode() && teamErr == nil && crewTeamAgentsVisible(team, claims.UserID) && team.OwnerID == owner
		}
		// Evaluate reach BEFORE reading crew functions or chats so out-of-reach
		// crews perform zero extra workspace reads.
		scopedOnly := reach != nil && (builds || inTeam) && !reach.crew(crewPath, id)
		if scopedOnly && !reach.hasScopedProject(crewPath, id) && len(reach.turnAgents) == 0 {
			return
		}
		if networkRowsOnly {
			// #6845: remote network-directory callers keep only agent: connected_agent rows.
			// Skip readCrewFunctions, crewShareAgents, and crew/crew_agent row construction.
			if !builds {
				return
			}
			tabs, err := crewOwnerChatRecordsWithTeamSet(ctx, claims.UserID, profileID, id, crewPath, callerTeamSet)
			if err != nil {
				crewResults[idx] = crewDirSlice{err: err}
				return
			}
			var outRows []map[string]interface{}
			for _, tab := range tabs {
				if tab.OwnerID == claims.UserID && profileID == crewProfileID && !hiddenFromTabStrip(tab.Record.ConversationKey) && !crewFunctionTabKey(tab.Record.ConversationKey) {
					record := tab.Record
					if hostedDirectoryTab(tab) {
						address := bridgeChatAddress(tab.OwnerID, profileID, id, record.ConversationKey)
						registered := hosted[hostedAgentKey{tab.OwnerID, hostedBindingForRecord(record)}]
						if registered.ID != "" {
							address = "agent:" + shareOwnerLabel(registered.UserID) + "/" + registered.Name
						}
						if scopedOnly && !reach.allowsScopedAgent(crewPath, id, record.ConversationKey, address, registered.ID) && !reach.allowsTurnAgent(record.ConversationKey, address, registered.ID) {
							continue
						}
						online := hostedChatViewed(tab.OwnerID, hostedBindingForRecord(record))
						presence, mode := "Runs when called", "on_request"
						if online {
							presence, mode = "Wakes now", "live"
						}
						outRows = append(outRows, map[string]interface{}{"kind": "connected_agent", "id": address, "target": address, "agent_id": registered.ID, "owner_id": tab.OwnerID, "chat_id": record.ConversationKey, "crew_id": record.ResourceID, "crew_name": name, "name": crewDirectoryChatName(tab), "purpose": tab.Identity.Purpose, "examples": tab.Identity.Examples, "yours": true, "online": online, "presence": presence, "delivery_mode": mode, "reach": "Reply in the returned inbox_id"})
					}
				} else if builds && tab.OwnerID != claims.UserID && !hiddenFromTabStrip(tab.Record.ConversationKey) && !crewFunctionTabKey(tab.Record.ConversationKey) &&
					tab.Record.SessionID != "" && crewLivesOnServer(id) && crewSeatBuilderWithTeamSet(crewPath, tab.OwnerID, callerTeamSet) {
					address := bridgeChatAddress(tab.OwnerID, profileID, id, tab.Record.ConversationKey)
					if scopedOnly && !reach.allowsScopedAgent(crewPath, id, tab.Record.ConversationKey, address) && !reach.allowsTurnAgent(tab.Record.ConversationKey, address) {
						continue
					}
					outRows = append(outRows, map[string]interface{}{"kind": "connected_agent", "id": address, "target": address, "owner_id": tab.OwnerID, "owner": crewOwnerDisplayName(tab.OwnerID), "chat_id": tab.Record.ConversationKey, "crew_id": id, "crew_name": name, "name": crewDirectoryChatName(tab), "purpose": tab.Identity.Purpose, "examples": tab.Identity.Examples, "yours": false, "presence": "Runs when called", "delivery_mode": "on_request", "reach": "messages action=send(target=<id>); it answers in the returned inbox_id"})
				}
			}
			crewResults[idx] = crewDirSlice{rows: outRows}
			return
		}
		target := triggerTarget{Kind: triggerCallerCrew, Path: crewPath, Label: name, CrewID: id, CrewProfile: profileID, CrewOwner: owner}
		functions, _ := readCrewFunctions(ctx, target)
		kind := "crew"
		row := map[string]interface{}{
			"kind": kind, "type": "Crew", "presence": "Runs when called", "delivery_mode": "on_request", "id": "workspace:" + profileID + ":" + id, "crew_id": id, "name": name, "owner": crew["owner"],
			"your_access": crew["access"], "description": crew["description"], "functions": agentDirectoryFunctions(functions),
			"reach": crewDirectoryReach(false),
		}
		// How this Crew relates to the person (backend decides): the Crew the asking agent works in, one they own, one whose
		// Team they are in, or one shared with them (owner, 7 Nov).
		relation := "shared"
		if inTeam {
			relation = "team"
		}
		if owned {
			relation = "yours"
		}
		localThisCrew := ""
		if here != "" && canonicalCrewWorkspaceRoot(crewPath) == canonicalCrewWorkspaceRoot(here) {
			relation, localThisCrew = "this_crew", id
		}
		row["relation"] = relation
		// Team reach filters other people, never the owner's own ordinary tabs.
		// Otherwise an unregistered/Only-me tab disappears before lazy binding.
		if inTeam && !builds {
			chats := []map[string]interface{}{}
			for _, agent := range crewTeamReachableIn(ctx, team, claims.UserID) {
				if scopedOnly && !reach.allowsScopedAgent(crewPath, id, agent.ID, agent.Address) && !reach.allowsTurnAgent(agent.ID, agent.Address) {
					continue
				}
				chats = append(chats, map[string]interface{}{"chat_id": agent.ID, "name": agent.Name, "target": agent.Address, "owner_name": agent.Person, "place": agent.Place, "can_write": false})
			}
			if scopedOnly && len(chats) == 0 {
				return
			}
			row["chats"] = chats
			crewResults[idx] = crewDirSlice{rows: []map[string]interface{}{row}, thisCrew: localThisCrew}
			return
		}
		var outRows []map[string]interface{}
		if builds {
			tabs, err := crewOwnerChatRecordsWithTeamSet(ctx, claims.UserID, profileID, id, crewPath, callerTeamSet)
			if err != nil {
				crewResults[idx] = crewDirSlice{err: err}
				return
			}
			chats := []map[string]interface{}{}
			hostedListed, hostedHidden := 0, 0
			for _, tab := range tabs {
				if tab.OwnerID == claims.UserID && profileID == crewProfileID && !hiddenFromTabStrip(tab.Record.ConversationKey) && !crewFunctionTabKey(tab.Record.ConversationKey) {
					record := tab.Record
					if hostedDirectoryTab(tab) {
						address := bridgeChatAddress(tab.OwnerID, profileID, id, record.ConversationKey)
						registered := hosted[hostedAgentKey{tab.OwnerID, hostedBindingForRecord(record)}]
						if registered.ID != "" {
							address = "agent:" + shareOwnerLabel(registered.UserID) + "/" + registered.Name
						}
						if scopedOnly && !reach.allowsScopedAgent(crewPath, id, record.ConversationKey, address, registered.ID) && !reach.allowsTurnAgent(record.ConversationKey, address, registered.ID) {
							continue
						}
						hostedListed++
						online := hostedChatViewed(tab.OwnerID, hostedBindingForRecord(record))
						presence, mode := "Runs when called", "on_request"
						if online {
							presence, mode = "Wakes now", "live"
						}
						outRows = append(outRows, map[string]interface{}{"kind": "connected_agent", "id": address, "target": address, "agent_id": registered.ID, "owner_id": tab.OwnerID, "chat_id": record.ConversationKey, "crew_id": record.ResourceID, "crew_name": name, "name": crewDirectoryChatName(tab), "purpose": tab.Identity.Purpose, "examples": tab.Identity.Examples, "yours": true, "online": online, "presence": presence, "delivery_mode": mode, "reach": "Reply in the returned inbox_id"})
					} else {
						hostedHidden++
					}
				} else if builds && tab.OwnerID != claims.UserID && !hiddenFromTabStrip(tab.Record.ConversationKey) && !crewFunctionTabKey(tab.Record.ConversationKey) &&
					tab.Record.SessionID != "" && crewLivesOnServer(id) && crewSeatBuilderWithTeamSet(crewPath, tab.OwnerID, callerTeamSet) {
					// The same rule as crewSeatReaches, from the menu rows already read for this person.
					// Another builder's agent this person sees in the menu: messageable by its address (#4774).
					address := bridgeChatAddress(tab.OwnerID, profileID, id, tab.Record.ConversationKey)
					if scopedOnly && !reach.allowsScopedAgent(crewPath, id, tab.Record.ConversationKey, address) && !reach.allowsTurnAgent(tab.Record.ConversationKey, address) {
						continue
					}
					outRows = append(outRows, map[string]interface{}{"kind": "connected_agent", "id": address, "target": address, "owner_id": tab.OwnerID, "owner": crewOwnerDisplayName(tab.OwnerID), "chat_id": tab.Record.ConversationKey, "crew_id": id, "crew_name": name, "name": crewDirectoryChatName(tab), "purpose": tab.Identity.Purpose, "examples": tab.Identity.Examples, "yours": false, "presence": "Runs when called", "delivery_mode": "on_request", "reach": "messages action=send(target=<id>); it answers in the returned inbox_id"})
				}
				chatAddr := bridgeChatAddress(tab.OwnerID, profileID, id, tab.Record.ConversationKey)
				if scopedOnly && !reach.allowsScopedAgent(crewPath, id, tab.Record.ConversationKey, chatAddr) && !reach.allowsTurnAgent(tab.Record.ConversationKey, chatAddr) {
					continue
				}
				chats = append(chats, map[string]interface{}{"target": chatAddr, "chat_id": tab.Record.ConversationKey, "name": crewDirectoryChatName(tab), "purpose": tab.Identity.Purpose, "examples": tab.Identity.Examples, "owner_name": shareOwnerLabel(tab.OwnerID), "can_write": tab.OwnerID == claims.UserID, "is_default_agent": tab.Record.IsDefaultAgent, "shared_by": crewPersonShortName(tab.OwnerID), "yours": tab.OwnerID == claims.UserID, "function_agent": crewFunctionTabKey(tab.Record.ConversationKey)})
			}
			if scopedOnly && len(chats) == 0 && hostedListed == 0 {
				return
			}
			if hostedHidden > 0 {
				logOnChange("agentbridge|directory|"+claims.UserID+"|"+id, "[AGENTBRIDGE] event=directory owner=%s project=%s hosted_listed=%d hosted_hidden=%d", claims.UserID, id, hostedListed, hostedHidden)
			}
			row["chats"] = chats
		} else {
			selected, err := crewShareAgents(ctx, claims.UserID, crewPath, false)
			if err != nil {
				crewResults[idx] = crewDirSlice{err: err}
				return
			}
			row["chats"] = selected
		}
		row["reach"] = crewDirectoryReach(true)
		if profileID == crewProfileID && crewLivesOnServer(id) && onlineProjectSpace(id) == onlineSpaceTeam && crewServerProjectHasPerson(id, claims.UserID) {
			if st, ok := readCrewServerTeamCached(id); ok {
				seenAddr := map[string]bool{}
				for _, r := range outRows {
					if addr, _ := r["target"].(string); addr != "" {
						seenAddr[addr] = true
					}
				}
				for _, reg := range st.Agents {
					if reg.ID == "" || reg.OwnerID == claims.UserID || reg.ChatKey == "" || reg.Kind == "terminal" || hiddenFromTabStrip(reg.ChatKey) || crewFunctionTabKey(reg.ChatKey) {
						continue
					}
					address := bridgeChatAddress(reg.OwnerID, profileID, id, reg.ChatKey)
					if seenAddr[address] {
						continue
					}
					if builds && crewSeatBuilderWithTeamSet(crewPath, reg.OwnerID, callerTeamSet) {
						if !crewServerAskAdmits(id, reg.OwnerID, reg.ChatKey, claims.UserID) {
							continue
						}
					} else if !crewServerExplicitAskOrChosen(id, reg.OwnerID, reg.ChatKey, claims.UserID) {
						continue
					}
					if scopedOnly && !reach.allowsScopedAgent(crewPath, id, reg.ChatKey, address) && !reach.allowsTurnAgent(reg.ChatKey, address) {
						continue
					}
					seenAddr[address] = true
					outRows = append(outRows, map[string]interface{}{"kind": "connected_agent", "id": address, "target": address, "owner_id": reg.OwnerID, "owner": crewOwnerDisplayName(reg.OwnerID), "chat_id": reg.ChatKey, "crew_id": id, "crew_name": name, "name": firstNonEmptyTrimmed(reg.Name, "Agent"), "purpose": reg.Purpose, "examples": reg.Examples, "yours": false, "presence": "Runs when called", "delivery_mode": "on_request", "reach": "messages action=send(target=<id>); it answers in the returned inbox_id"})
				}
			}
		}
		outRows = append(outRows, row)
		if !builds {
			for _, agent := range row["chats"].([]sharedCrewAgent) {
				outRows = append(outRows, map[string]any{"kind": "crew_agent", "type": "Project agent", "id": "workspace:" + profileID + ":" + id + "/agent/" + agent.ChatID, "target": "", "crew_id": id, "chat_id": agent.ChatID, "name": agent.Name, "crew_name": name, "relation": relation, "shared_by": crewPersonShortName(agent.tab.OwnerID), "purpose": agent.Purpose, "examples": agent.Examples, "presence": "Runs when called", "your_access": "run", "reach": "Use the product Ask entry point, or discover this agent's AgentBridge address for a peer message."})
			}
		}
		crewResults[idx] = crewDirSlice{rows: outRows, thisCrew: localThisCrew}
	}
	tLoop := time.Now()
	if len(crews) <= 1 {
		for i, crew := range crews {
			processCrew(i, crew)
		}
	} else {
		sem := make(chan struct{}, 6)
		var wg sync.WaitGroup
		for i, crew := range crews {
			wg.Add(1)
			go func(idx int, c map[string]interface{}) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				processCrew(idx, c)
			}(i, crew)
		}
		wg.Wait()
	}
	loopMS := time.Since(tLoop).Milliseconds()
	for _, res := range crewResults {
		if res.err != nil {
			return nil, res.err
		}
		if res.thisCrew != "" {
			thisCrew = res.thisCrew
		}
		agents = append(agents, res.rows...)
	}
	// One Organization bots list per request, read with this request's Team snapshot; both sections below use it (#9121).
	var orgBots []orgSharedBotRow
	orgBotsRead := false
	orgSharedBotsOnce := func() []orgSharedBotRow {
		if !orgBotsRead {
			orgBotsRead = true
			orgBots = listOrgSharedBotsWithTeamSet(ctx, claims.UserID, callerTeamSet)
		}
		return orgBots
	}
	// Organization › Bots (#8828): verified online agents shared with everyone in the organization (Ask-only).
	if !IsLocalMode() && claims != nil && crewTeamAccountActive(claims.UserID) {
		seenOrgAddr := map[string]bool{}
		for _, row := range agents {
			if addr, _ := row["target"].(string); addr != "" {
				seenOrgAddr[addr] = true
			}
		}
		for _, bot := range orgSharedBotsOnce() {
			if bot.Address == "" || bot.Mine || seenOrgAddr[bot.Address] {
				continue
			}
			if reach != nil && !reach.allowsScopedAgent(crewProjectRootByID(bot.ProjectID), bot.ProjectID, bot.ChatKey, bot.Address) && !reach.allowsTurnAgent(bot.ChatKey, bot.Address) {
				continue
			}
			seenOrgAddr[bot.Address] = true
			agents = append(agents, map[string]interface{}{
				"kind":           "connected_agent",
				"scope":          "organization",
				"audience":       bot.Audience,
				"id":             bot.Address,
				"agent_id":       bot.ID,
				"target":         bot.Address,
				"owner_id":       bot.MakerID,
				"owner":          bot.MakerName,
				"chat_id":        bot.ChatKey,
				"crew_id":        bot.ProjectID,
				"crew_name":      bot.ProjectName,
				"name":           bot.Name,
				"purpose":        bot.Purpose,
				"examples":       bot.Examples,
				"icon":           bot.Icon,
				"questions_only": bot.QuestionsOnly,
				"yours":          false,
				"online":         true,
				"can_message":    true,
				"presence":       "Online 24/7",
				"delivery_mode":  "on_request",
				"reach":          "messages action=send(target=<id>); it answers in the returned inbox_id",
			})
		}
	}
	// Agents shared from Crews on their owners' Macs, for the people in each agent's audience (PLAT-856-509).
	if !IsLocalMode() {
		for _, row := range macRows {
			project, _ := row["crew_id"].(string)
			if t, err := getTeam(project); err == nil && t.On && t.member(claims.UserID) {
				continue
			}
			agents = append(agents, row)
		}
	}
	agents = append(agents, crewTeamBridgeDirectoryItemsWithLoader(callerReaches, callerOwn, getTeam)...)
	if len(viewerBridgeItems) > 0 {
		agents = append(agents, viewerBridgeItems...)
	}
	tNamed := time.Now()
	// Reuse the already-loaded snapshot, macRows, and team bridge rows instead of
	// calling listNamedMessageAgents (which would re-read snapshot + macShared + team-folders) (#6901).
	if snapshotErr == nil && !userAccessForClaims(&UserClaims{UserID: claims.UserID}).Disabled {
		macDirItems := macSharedAgentDirectoryItemsFromRows(macRows)
		connected := namedMessageAgentDirectoryWithExtras(ctx, claims.UserID, snapshot, true, macDirItems, []map[string]interface{}{})
		list, _ := connected["agents"].([]map[string]interface{})
		for _, item := range list {
			row := map[string]interface{}{"kind": "connected_agent", "reach": "messages action=send(target=<id>)"}
			for key, value := range item {
				row[key] = value
			}
			row["id"] = item["target"]
			agents = append(agents, row)
		}
	}
	// The person's own online agents in their other projects, so # and a message reach them from any project (#9057).
	// A turn limited to some projects keeps its limit.
	if !IsLocalMode() && reach == nil && claims != nil && crewTeamAccountActive(claims.UserID) {
		listed := map[string]bool{}
		for _, row := range agents {
			listed[stringField(row["target"])] = true
		}
		bots := slices.Clone(orgSharedBotsOnce())
		sort.SliceStable(bots, func(i, j int) bool { return bots[i].LastActiveAt > bots[j].LastActiveAt })
		for _, bot := range bots {
			if !bot.Mine || bot.Address == "" {
				continue
			}
			if listed[bot.Address] {
				for _, row := range agents {
					if stringField(row["target"]) == bot.Address && row["yours"] == true {
						row["own_online"] = true
					}
				}
				continue
			}
			agents = append(agents, map[string]interface{}{
				"kind": "connected_agent", "own_online": true, "yours": true,
				"id": bot.Address, "target": bot.Address, "agent_id": bot.ID,
				"owner_id": bot.MakerID, "owner": bot.MakerName,
				"chat_id": bot.ChatKey, "crew_id": bot.ProjectID, "crew_name": bot.ProjectName,
				"name": bot.Name, "purpose": bot.Purpose, "examples": bot.Examples, "icon": bot.Icon,
				"online": true, "can_message": true, "presence": "Online 24/7", "delivery_mode": "on_request",
				"reach": "messages action=send(target=<id>); it answers in the returned inbox_id",
			})
		}
	}
	namedMS := time.Since(tNamed).Milliseconds()
	localOnly := directoryLocalOnly(ctx)
	var networkError string
	hasRemote := false
	teamPeople := crewTeamDirectoryPeople(claims.UserID, getTeam)
	tRemote := time.Now()
	if localOnly {
		hasRemote = desktopHasRemoteConnections(claims.UserID)
	} else {
		var networkRows []map[string]interface{}
		var remotePeople []map[string]interface{}
		networkRows, remotePeople, networkError = desktopAgentNetworkData(ctx, claims.UserID)
		agents = append(agents, networkRows...)
		teamPeople = append(teamPeople, remotePeople...)
	}
	remoteMS := time.Since(tRemote).Milliseconds()
	tAnnotate := time.Now()
	agents = uniqueAgentDirectoryItems(agents)
	projectAgentLabels(agents)
	if preferenceErr == nil {
		annotateDirectoryHiddenAgents(agents, preferences, desktopMachineID())
	}
	appCrews := map[string]string{}
	if len(apis) > 0 && apis[0] != nil {
		var preloadedSource *agentInfoDirectorySource
		if hasDirSource {
			preloadedSource = &dirSource
		}
		apis[0].annotateAgentRuntimeInfoWithSource(ctx, claims.UserID, agents, preloadedSource, func() map[string]reachableAgentRuntime {
			return apis[0].runtimeInfoForAdmittedReach(ctx, callerReaches)
		}, getTeam)
		if IsLocalMode() && hasDirSource {
			agents = mergeOwnAppChatRows(agents, dirSource.Document.Entries, desktopMachineID())
			projectAgentLabels(agents)
			appChats := map[string]string{}
			for _, record := range dirSource.Document.Entries {
				if record.ProfileID == crewProfileID && record.ConversationID != "" {
					appName := desktopAppAgentName(desktopMachineID(), record.ConversationID)
					appCrews[appName] = record.ResourceID
					if record.ConversationKey != "" {
						appChats[appName] = record.ConversationKey
					}
				}
			}
			for _, row := range agents {
				if row["yours"] != true {
					continue
				}
				appName := stringField(row["agent_name"])
				if appName == "" {
					continue
				}
				if stringField(row["crew_id"]) == "" && appCrews[appName] != "" {
					row["crew_id"] = appCrews[appName]
				}
				if stringField(row["chat_id"]) == "" && appChats[appName] != "" {
					row["chat_id"] = appChats[appName]
				}
			}
		}
	}
	if reach != nil {
		terminals, _ := terminalCrewMemberships()
		kept := agents[:0]
		for _, row := range agents {
			if reach.keepsRow(row, named, terminals, appCrews) {
				kept = append(kept, row)
			}
		}
		agents = kept
		teamPeople = filterDirectoryTeamPeopleForReach(teamPeople, reach)
	} else {
		teamPeople = uniqueDirectoryTeamPeople(teamPeople)
	}
	if preferenceErr == nil {
		annotateDirectoryAgentGroups(agents, preferences, desktopMachineID())
	}
	sort.SliceStable(agents, func(i, j int) bool {
		rank := func(row map[string]interface{}) int {
			relation, _ := row["relation"].(string)
			if r, ok := directoryRelationRank[relation]; ok {
				return r
			}
			return len(directoryRelationRank)
		}
		return rank(agents[i]) < rank(agents[j])
	})
	annotateMS := time.Since(tAnnotate).Milliseconds()
	teamsChecked, teamScanMS := 0, int64(0)
	if callerTeamSet != nil {
		teamsChecked, teamScanMS = callerTeamSet.teamsScanned, callerTeamSet.scanMS
	}
	totalMS := time.Since(started).Milliseconds()
	logAtMostEvery("agent_directory_membership|"+claims.UserID, logOnChangeRepeat, "[AGENT_DIRECTORY] event=membership_scan user=%s crews=%d team_scans=%d teams_checked=%d team_scan_ms=%d crews_ms=%d total_ms=%d",
		claims.UserID, len(crews), teamScans, teamsChecked, teamScanMS, crewsMS, totalMS)
	if totalMS >= 200 || (networkRowsOnly && totalMS >= 100) {
		teamCacheMu.Lock()
		reads := teamDiskReads
		teamCacheMu.Unlock()
		log.Printf("[AGENT_DIRECTORY] event=slow_build local_only=%t network_rows=%t crews=%d rows=%d team_reads=%d team_scans=%d teams_checked=%d team_scan_ms=%d total_ms=%d snap_ms=%d crews_ms=%d loop_ms=%d team_bridge_ms=%d named_ms=%d remote_ms=%d annotate_ms=%d",
			localOnly, networkRowsOnly, len(crews), len(agents), reads, teamScans, teamsChecked, teamScanMS, totalMS, snapMS, crewsMS, loopMS, teamBridgeMS, namedMS, remoteMS, annotateMS)
	}
	out := map[string]interface{}{
		"signed_in_as": firstNonEmptyTrimmed(claims.Email, claims.Username, claims.UserID),
		"agents":       agents,
		"note":         "Every agent you own or that is shared with you. hidden=true means hidden by you and used less often, not disabled or private. parent/children show nested hierarchy, worker=true marks a worker whose questions on parent-started turns go to its parent, workers lists its child workers (admitted ones across Teams), and group is your own left-menu group (siblings with the same parent or same group are working equals who usually collaborate); neither is access. Prefer visible agents unless a hidden agent is named or specifically relevant; schedules and messages remain unchanged. Show name, type, cli, model_id, reasoning_effort, presence and last_seen_at when supplied; internal project names are projected only for their authorized audience; include last_delivered_at when supplied. Builder/Run describes access, not connection or delivery. Projects run when called and have no laptop heartbeat. Each project row says how it relates to you in relation: this_crew (the project you are working in), yours (you own it and tagged it with # in this turn), team (you are in its Team) or shared (shared with you); chats say who shared them (shared_by) and function_agent marks a function's own agent, which only its owner talks to. Last seen is connection activity, not proof that the model read a message. Missing timestamps are unknown, never zero activity. Use the id; a name works only when unique.",
	}
	if len(teamPeople) > 0 {
		out["team_people"] = teamPeople
	}
	if localOnly {
		out["has_remote"] = hasRemote
	}
	if networkError != "" {
		out["network_error"] = networkError
	}
	if thisCrew != "" {
		out["this_crew"] = thisCrew
		out["this_project_ids"] = crewProjectMatchIDs(thisCrew)
	}
	return out, nil
}

func listAgentDirectoryRemote(ctx context.Context, claims *UserClaims, apis ...*StreamingAPI) (map[string]interface{}, error) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		return map[string]interface{}{"agents": []map[string]interface{}{}}, nil
	}
	ctx, finishReads := startDirectoryRegistryReads(ctx)
	defer finishReads()
	here, _ := ctx.Value(directoryThisCrewKey{}).(string)
	thisCrew := ""
	if here != "" {
		thisCrew = crewProjectIDOfRoot(canonicalCrewWorkspaceRoot(here))
	}
	networkRows, remotePeople, networkError := desktopAgentNetworkData(ctx, claims.UserID)
	agents := uniqueAgentDirectoryItems(networkRows)
	teamPeople := uniqueDirectoryTeamPeople(remotePeople)
	if len(agents) > 0 {
		projectAgentLabels(agents)
		var (
			preferences   productConversationRegistryDocument
			preferenceErr error
			dirSource     agentInfoDirectorySource
			hasDirSource  bool
		)
		if len(apis) > 0 && apis[0] != nil {
			dirSource, preferenceErr = apis[0].agentDirectorySource(ctx, claims.UserID)
			if preferenceErr == nil {
				preferences = dirSource.Document
				hasDirSource = true
			}
		} else {
			registryPath := productConversationRegistryPath(claims.UserID)
			registryMu := productConversationRegistryMutex(registryPath)
			registryMu.RLock()
			preferences, preferenceErr = defaultProductConversationRegistryStore().directoryReadDocument(ctx, registryPath)
			registryMu.RUnlock()
		}
		if preferenceErr == nil {
			annotateDirectoryHiddenAgents(agents, preferences, desktopMachineID())
		}
		appCrews := map[string]string{}
		if len(apis) > 0 && apis[0] != nil {
			apis[0].annotateAgentRuntimeInfo(ctx, claims.UserID, agents)
			if IsLocalMode() && hasDirSource {
				agents = excludeLocalOwnAppChatRows(agents, dirSource.Document.Entries, desktopMachineID())
				projectAgentLabels(agents)
				appChats := map[string]string{}
				for _, record := range dirSource.Document.Entries {
					if record.ProfileID == crewProfileID && record.ConversationID != "" {
						appName := desktopAppAgentName(desktopMachineID(), record.ConversationID)
						appCrews[appName] = record.ResourceID
						if record.ConversationKey != "" {
							appChats[appName] = record.ConversationKey
						}
					}
				}
				for _, row := range agents {
					if row["yours"] != true {
						continue
					}
					appName := stringField(row["agent_name"])
					if appName == "" {
						continue
					}
					if stringField(row["crew_id"]) == "" && appCrews[appName] != "" {
						row["crew_id"] = appCrews[appName]
					}
					if stringField(row["chat_id"]) == "" && appChats[appName] != "" {
						row["chat_id"] = appChats[appName]
					}
				}
			}
		}
		reach, _ := crewReachFrom(ctx, here)
		if reach != nil {
			named := map[string]namedMessageAgent{}
			if snapshot, err := readAgentMessageSnapshot(ctx); err == nil {
				for _, a := range snapshot.Agents {
					if a.UserID == claims.UserID {
						named[a.ID] = a
					}
				}
			}
			terminals, _ := terminalCrewMemberships()
			kept := agents[:0]
			for _, row := range agents {
				if reach.keepsRow(row, named, terminals, appCrews) {
					kept = append(kept, row)
				}
			}
			agents = kept
			teamPeople = filterDirectoryTeamPeopleForReach(teamPeople, reach)
		}
		if preferenceErr == nil {
			annotateDirectoryAgentGroups(agents, preferences, desktopMachineID())
		}
	} else if here != "" {
		if reach, _ := crewReachFrom(ctx, here); reach != nil {
			teamPeople = filterDirectoryTeamPeopleForReach(teamPeople, reach)
		}
	}
	if agents == nil {
		agents = []map[string]interface{}{}
	}
	out := map[string]interface{}{
		"signed_in_as": firstNonEmptyTrimmed(claims.Email, claims.Username, claims.UserID),
		"agents":       agents,
	}
	if len(teamPeople) > 0 {
		out["team_people"] = teamPeople
	}
	if networkError != "" {
		out["network_error"] = networkError
	}
	if thisCrew != "" {
		out["this_crew"] = thisCrew
		out["this_project_ids"] = crewProjectMatchIDs(thisCrew)
	}
	return out, nil
}

func uniqueDirectoryTeamPeople(rows []map[string]interface{}) []map[string]interface{} {
	if len(rows) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		uid := strings.TrimSpace(stringField(row["user_id"]))
		if uid == "" {
			continue
		}
		key := strings.TrimSpace(stringField(row["team_project_id"])) + "\x00" + uid
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, row)
	}
	return out
}

func filterDirectoryTeamPeopleForReach(rows []map[string]interface{}, reach *crewReach) []map[string]interface{} {
	if len(rows) == 0 {
		return nil
	}
	if reach == nil {
		return uniqueDirectoryTeamPeople(rows)
	}
	filtered := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		team := strings.TrimSpace(stringField(row["team_project_id"]))
		if team != "" && reach.projects[team] {
			filtered = append(filtered, row)
		}
	}
	return uniqueDirectoryTeamPeople(filtered)
}

// crewDirectoryReach tells an agent how to use a Crew: its features are functions it calls, never the chat of a function's
// own agent (owner, 7 Nov). chats is whether the row also lists agents it may message.
func crewDirectoryReach(chats bool) string {
	call := "To use its features call a function: functions action=call(project=<crew_id>, function=<name>, input=<its asks_for>), then functions action=status(call_id) until it settles. A function runs in its own agent, which only the owner talks to."
	if chats {
		return "Message an agent through its exact AgentBridge address; product IDs are only for product Ask and functions. " + call
	}
	return call
}

// agentDirectoryFunctions are a Crew's functions as an agent reads them: the name, what it does and what it asks for.
func agentDirectoryFunctions(functions []crewFunction) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(functions))
	for _, fn := range functions {
		row := map[string]interface{}{"name": fn.Name, "description": fn.Description}
		if asks := crewFunctionAsksFor(fn.InputSchema); len(asks) > 0 {
			row["asks_for"] = asks
		}
		out = append(out, row)
	}
	return out
}

// crewFunctionAsksFor lists the inputs a function takes, in the order of its schema's required list first.
func crewFunctionAsksFor(schema map[string]interface{}) []map[string]interface{} {
	props, _ := schema["properties"].(map[string]interface{})
	required := map[string]bool{}
	switch list := schema["required"].(type) {
	case []interface{}:
		for _, name := range list {
			if text, ok := name.(string); ok {
				required[text] = true
			}
		}
	case []string:
		for _, name := range list {
			required[name] = true
		}
	}
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if required[names[i]] != required[names[j]] {
			return required[names[i]]
		}
		return names[i] < names[j]
	})
	out := make([]map[string]interface{}, 0, len(names))
	for _, name := range names {
		field, _ := props[name].(map[string]interface{})
		kind, _ := field["type"].(string)
		out = append(out, map[string]interface{}{"name": name, "type": kind, "required": required[name]})
	}
	return out
}

// Filter only the already-authorized projection; searching never broadens access.
func filterAgentDirectory(directory map[string]any, query string) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return
	}
	for _, key := range []string{"agents", "chats_inside_agentworks", "projects"} {
		rows, ok := directory[key].([]map[string]any)
		if !ok {
			continue
		}
		filtered := make([]map[string]any, 0)
		for _, row := range rows {
			aliasMatch := false
			for _, address := range agentDirectoryAddresses(row) {
				if strings.Contains(strings.ToLower(address), query) {
					aliasMatch = true
					break
				}
			}
			if aliasMatch {
				filtered = append(filtered, row)
				continue
			}
			for _, field := range []string{"agent_name", "name", "label", "purpose", "features", "responsibilities", "when_others_ask", "description", "display", "id", "target", "team_name", "crew_name", "owner", "group", "parent"} {
				value, _ := row[field].(string)
				if field == "purpose" {
					if row["examples"] != nil {
						raw, _ := json.Marshal(row["examples"])
						value += " " + string(raw)
					}
				}
				if strings.Contains(strings.ToLower(value), query) {
					filtered = append(filtered, row)
					break
				}
			}
		}
		directory[key] = filtered
	}
}

// agentDirectoryHowToCall is the one line on how to use what the list holds, naming only the kinds it has (owner, 7 Nov: Goals and
// Relays are going away, so the line no longer teaches them to people who have none).
func agentDirectoryHowToCall(rows any) string {
	kinds := map[string]bool{}
	if list, ok := rows.([]map[string]interface{}); ok {
		for _, row := range list {
			kind, _ := row["kind"].(string)
			kinds[kind] = true
		}
	}
	parts := []string{}
	if kinds["crew"] {
		parts = append(parts, "Project: functions action=call(project=<crew_id>, function=<name>, input=<its asks_for>), then functions action=status(call_id) until it settles; or workspace action=ask. A function's own agent is not a chat to message")
	}
	if kinds["goal"] {
		parts = append(parts, "Goal: functions action=call with workflow_id and function")
	}
	if kinds["connected_agent"] {
		parts = append(parts, "Connected agent: messages action=send target=agent:<name>")
	}
	return strings.Join(parts, ". ") + "."
}

// crewDirectoryChatName is a chat's name as the header shows it: a person's default agent by its own name, never its
// saved title "<person> · Builder".
func crewDirectoryChatName(tab crewOwnerChat) string {
	if tab.Record.IsDefaultAgent {
		return defaultAgentName(tab.Identity.Name, tab.Identity.GeneratedName)
	}
	return firstNonEmptyTrimmed(tab.Identity.Name, tab.Record.Title, "Agent")
}

// Only the viewing person's saved preferences are supplied here. Do not copy
// another owner's pin setting onto shared or remote agents.
func annotateDirectoryHiddenAgents(rows []map[string]interface{}, preferences productConversationRegistryDocument, device string) {
	hiddenChats := map[string]bool{}
	hiddenApps := map[string]bool{}
	for key, identity := range preferences.Agents {
		if !identity.Unpinned {
			continue
		}
		hiddenChats[strings.TrimPrefix(key, crewProfileID+"/")] = true
		if record, ok := preferences.Entries[key]; ok && device != "" && record.ConversationID != "" {
			hiddenApps[desktopAppAgentName(device, record.ConversationID)] = true
		}
	}
	mark := func(row map[string]interface{}) {
		row["hidden"] = true
		row["usage_note"] = "Hidden by you — used less often. Still available for messages and scheduled work."
	}
	for _, row := range rows {
		chat, _ := row["chat_id"].(string)
		name, _ := row["agent_name"].(string)
		yours, _ := row["yours"].(bool)
		if hiddenChats[chat] || (yours && hiddenApps[name]) {
			mark(row)
		}
		if chats, ok := row["chats"].([]map[string]interface{}); ok {
			for _, child := range chats {
				chat, _ := child["chat_id"].(string)
				if hiddenChats[chat] {
					mark(child)
				}
			}
		}
	}
}

// annotateDirectoryAgentGroups adds the caller's own left-menu group and nested parent/children hierarchy (#3288,
// #4946). It only decorates rows already admitted to the caller and never matches another person's app agent name.
func annotateDirectoryAgentGroups(rows []map[string]interface{}, preferences productConversationRegistryDocument, device string) {
	groups := map[string]string{}
	for _, members := range preferences.AgentGroups {
		for key, group := range members {
			groups[key] = group
		}
	}
	appKeys := map[string]string{}
	if device != "" {
		for _, record := range preferences.Entries {
			if record.ProfileID == crewProfileID && record.ConversationID != "" && record.ConversationKey != "" {
				appKeys[desktopAppAgentName(device, record.ConversationID)] = record.ConversationKey
			}
		}
	}
	chatKeyFor := func(row map[string]interface{}) string {
		if chat, _ := row["chat_id"].(string); chat != "" {
			return chat
		}
		if yours, _ := row["yours"].(bool); yours {
			if name, _ := row["agent_name"].(string); name != "" {
				return appKeys[name]
			}
		}
		return ""
	}
	visit := func(fn func(row map[string]interface{})) {
		for _, row := range rows {
			fn(row)
			if chats, ok := row["chats"].([]map[string]interface{}); ok {
				for _, child := range chats {
					fn(child)
				}
			}
		}
	}
	liveNames := map[string]string{}
	visit(func(row map[string]interface{}) {
		key := chatKeyFor(row)
		if key == "" {
			return
		}
		if name := firstNonEmptyTrimmed(stringField(row["name"]), stringField(row["label"])); name != "" {
			liveNames[key] = name
		}
	})
	parentName := func(parent string) string {
		if name := liveNames[parent]; name != "" {
			return name
		}
		if identity, ok := preferences.Agents[productConversationRegistryEntryKey(crewProfileID, parent)]; ok && strings.TrimSpace(identity.Name) != "" {
			return strings.TrimSpace(identity.Name)
		}
		if !strings.Contains(parent, codeChatSideMarker) {
			return "Agent"
		}
		return parent[strings.LastIndex(parent, codeChatSideMarker)+len(codeChatSideMarker):]
	}
	childrenByParent := map[string][]string{}
	workersByParent := map[string][]string{}
	visit(func(row map[string]interface{}) {
		chat := chatKeyFor(row)
		if chat == "" {
			return
		}
		if group := groups[chat]; group != "" {
			row["group"] = group
		}
		if identity, ok := preferences.Agents[productConversationRegistryEntryKey(crewProfileID, chat)]; ok && strings.TrimSpace(identity.ForkedFrom) != "" {
			parentKey := strings.TrimSpace(identity.ForkedFrom)
			parentLabel := parentName(parentKey)
			row["parent"] = parentLabel
			row["forked_from"] = parentLabel
			isWorker := identity.workerOn()
			if isWorker {
				row["worker"] = true
			}
			if row["hidden"] != true {
				childLabel := firstNonEmptyTrimmed(stringField(row["name"]), stringField(row["label"]), strings.TrimSpace(identity.Name))
				if childLabel != "" {
					if !slices.Contains(childrenByParent[parentKey], childLabel) {
						childrenByParent[parentKey] = append(childrenByParent[parentKey], childLabel)
					}
					if isWorker && !slices.Contains(workersByParent[parentKey], childLabel) {
						workersByParent[parentKey] = append(workersByParent[parentKey], childLabel)
					}
				}
			}
		}
	})
	visit(func(row map[string]interface{}) {
		chat := chatKeyFor(row)
		if chat == "" {
			return
		}
		if kids := childrenByParent[chat]; len(kids) > 0 {
			sorted := append([]string(nil), kids...)
			sort.Strings(sorted)
			row["children"] = sorted
		}
		if workers := workersByParent[chat]; len(workers) > 0 {
			sorted := append([]string(nil), workers...)
			sort.Strings(sorted)
			row["workers"] = sorted
		}
	})
}

var teamAgentReachLogged sync.Map

// logTeamAgentReach logs how many Team agents a Crew chat's list offered, once per change (IDs and counts only).
func logTeamAgentReach(caller, workspace string, count int) {
	if previous, ok := teamAgentReachLogged.Swap(caller+"/"+workspace, count); ok && previous == count {
		return
	}
	log.Printf("[TEAM_AGENT_REACH] caller=%s workspace=%s event=discover team_agents=%d", caller, workspace, count)
}
