package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// Pair # and ! tags (owner, 8 Dec, #6275): a teammate pairing on someone's chat may tag projects, workflows and agents
// with # and pick one skill with ! like the chat's owner. The turn still runs as the owner, so every tag must be
// reachable by BOTH the owner (the turn) and the teammate (who typed it); anything one of them cannot reach refuses the
// send with a plain line naming the tag, so nothing silently disappears. The pickers list only what both can reach.

const crewPairMaxRefs = 10

type crewPairRefRefusal struct {
	Kind   string // project, workflow or agent
	Ref    string // path or agent target (IDs only, for logs)
	Label  string // the tag as the teammate picked it (shown back to them, never logged)
	Reason string // owner_no_access, teammate_no_access or both_no_access
}

func crewPairRefTag(kind, label, ref string) string {
	label = firstNonEmptyTrimmed(label, ref)
	return "#" + kind + ":" + label
}

// crewPairRefusalLine is the one plain refusal for a pair send carrying tags one of the two people cannot reach.
func crewPairRefusalLine(ownerName string, refusals []crewPairRefRefusal) string {
	parts := make([]string, 0, len(refusals))
	for _, item := range refusals {
		who := ownerName + " can't reach it"
		switch item.Reason {
		case "teammate_no_access":
			who = "you can't reach it"
		case "both_no_access":
			who = "neither of you can reach it"
		}
		parts = append(parts, crewPairRefTag(item.Kind, item.Label, item.Ref)+" ("+who+")")
	}
	return "Only tags you and " + ownerName + " can both reach work here. Remove " + strings.Join(parts, ", ") + " and send again."
}

// crewPairAgentReach answers "can this person's turn reach this agent" with the same directory and project drill-down
// that admitTurnAgentRefs uses for a normal turn. here limits it to the chat's project reach (the owner's turn); an
// empty here is the person's whole directory (the teammate).
type crewPairAgentReach struct {
	api       *StreamingAPI
	ctx       context.Context
	claims    *UserClaims
	here      string
	turnPaths []string
	index     map[string]map[string]interface{}
	loaded    bool
	projects  map[string]map[string]map[string]interface{}
}

func (c *crewPairAgentReach) reachable(ref agentContextRef) bool {
	key := strings.ToLower(strings.TrimSpace(ref.Target))
	if key == "" || c.claims == nil {
		return false
	}
	ctx := context.WithValue(c.ctx, UserContextKey, c.claims)
	if !c.loaded {
		c.loaded = true
		dirCtx := ctx
		if c.here != "" {
			dirCtx = withDirectoryThisCrew(dirCtx, c.here)
		}
		dirCtx = withTurnReachReferences(dirCtx, c.turnPaths)
		if directory, err := listAgentDirectory(dirCtx, c.claims, c.api); err == nil {
			c.index = indexReachableAgentDirectoryRows(directory)
		}
	}
	if _, ok := c.index[key]; ok {
		return true
	}
	projectID := strings.TrimSpace(ref.ProjectID)
	if projectID == "" {
		return false
	}
	if c.projects == nil {
		c.projects = map[string]map[string]map[string]interface{}{}
	}
	index, seen := c.projects[projectID]
	if !seen {
		if root, allowed := turnRefProjectRoot(ctx, c.claims, projectID); allowed {
			if directory, err := listAgentDirectory(withDirectoryThisCrew(ctx, root), c.claims, c.api); err == nil {
				index = indexProjectAgentDirectoryRows(directory, projectID)
			}
		}
		c.projects[projectID] = index
	}
	_, ok := index[key]
	return ok
}

func crewPairRefKind(ref workflowContextRef) string {
	if strings.HasPrefix(strings.TrimSpace(ref.Path), "Workflow/") {
		return "workflow"
	}
	return "project"
}

// checkCrewPairRefs keeps the tags both the chat's owner and the teammate can reach and lists the rest as refusals.
// Project and workflow tags use the same check that admits a # tag for a normal turn, once per person.
func (api *StreamingAPI) checkCrewPairRefs(ctx context.Context, owner, teammate *UserClaims, here string, refs []workflowContextRef, agents []agentContextRef) ([]workflowContextRef, []agentContextRef, []crewPairRefRefusal) {
	opens := func(claims *UserClaims, path string) ([]string, bool) {
		_, roots, err := authorizeContextPathsWithReadRoots(context.WithValue(ctx, UserContextKey, claims), []string{path}, false)
		return roots, err == nil && len(roots) == 1
	}
	reason := func(ownerOK, teammateOK bool) string {
		switch {
		case !ownerOK && !teammateOK:
			return "both_no_access"
		case !ownerOK:
			return "owner_no_access"
		case !teammateOK:
			return "teammate_no_access"
		}
		return ""
	}
	var refusals []crewPairRefRefusal
	keptRefs := make([]workflowContextRef, 0, len(refs))
	var ownerReadRoots []string
	seen := map[string]bool{}
	for _, ref := range refs {
		path := strings.TrimSuffix(strings.TrimSpace(ref.Path), "/")
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		ref.Path = path
		roots, ownerOK := opens(owner, path)
		_, teammateOK := opens(teammate, path)
		if why := reason(ownerOK, teammateOK); why != "" {
			refusals = append(refusals, crewPairRefRefusal{Kind: crewPairRefKind(ref), Ref: path, Label: ref.Label, Reason: why})
			continue
		}
		ownerReadRoots = append(ownerReadRoots, roots...)
		keptRefs = append(keptRefs, ref)
	}
	ownerReach := &crewPairAgentReach{api: api, ctx: ctx, claims: owner, here: here, turnPaths: ownerReadRoots}
	teammateReach := &crewPairAgentReach{api: api, ctx: ctx, claims: teammate}
	keptAgents := make([]agentContextRef, 0, len(agents))
	for _, ref := range agents {
		target := strings.TrimSpace(ref.Target)
		if target == "" || seen["agent:"+strings.ToLower(target)] {
			continue
		}
		seen["agent:"+strings.ToLower(target)] = true
		ref.Target = target
		if why := reason(ownerReach.reachable(ref), teammateReach.reachable(ref)); why != "" {
			refusals = append(refusals, crewPairRefRefusal{Kind: "agent", Ref: target, Label: ref.Label, Reason: why})
			continue
		}
		keptAgents = append(keptAgents, ref)
	}
	return keptRefs, keptAgents, refusals
}

// crewPairTurnRoot is the folder of the project the paired chat runs in: the turn's # reach starts there.
func crewPairTurnRoot(admitted crewPairAdmitted, project string) string {
	return crewProjectRootByID(firstNonEmptyTrimmed(crewResourceProjectID(admitted.agent.ChatKey), project))
}

// crewPairRefsFromRequest admits a pair send's tags for both people, logging the counts and every refused tag.
// It writes the refusal and returns false when any tag is refused.
func (api *StreamingAPI) crewPairRefsFromRequest(w http.ResponseWriter, r *http.Request, project string, admitted crewPairAdmitted, refs []workflowContextRef, agents []agentContextRef, skillID string) ([]workflowContextRef, []agentContextRef, bool) {
	if len(refs) == 0 && len(agents) == 0 && skillID == "" {
		return nil, nil, true
	}
	teammateLog := logUsernameForUserID(admitted.senderID)
	skills := 0
	if skillID != "" {
		skills = 1
	}
	if len(refs) > crewPairMaxRefs || len(agents) > crewPairMaxRefs {
		log.Printf("[CREW_PAIR] event=pair_send_refs project=%s agent=%s teammate=%s refs=%d skills=%d refused=%d reason=too_many_refs", project, admitted.agent.ID, teammateLog, len(refs)+len(agents), skills, len(refs)+len(agents))
		externalError(w, http.StatusBadRequest, "too_many_refs", fmt.Sprintf("Tag up to %d projects and %d agents in one message.", crewPairMaxRefs, crewPairMaxRefs))
		return nil, nil, false
	}
	owner := &UserClaims{UserID: admitted.ownerID, Username: admitted.ownerID}
	teammate := GetUserFromContext(r.Context())
	keptRefs, keptAgents, refusals := api.checkCrewPairRefs(r.Context(), owner, teammate, crewPairTurnRoot(admitted, project), refs, agents)
	for _, item := range refusals {
		log.Printf("[CREW_PAIR] event=pair_ref_refused project=%s agent=%s teammate=%s ref_kind=%s ref=%s reason=%s", project, admitted.agent.ID, teammateLog, item.Kind, item.Ref, item.Reason)
	}
	log.Printf("[CREW_PAIR] event=pair_send_refs project=%s agent=%s teammate=%s refs=%d skills=%d refused=%d", project, admitted.agent.ID, teammateLog, len(refs)+len(agents), skills, len(refusals))
	if len(refusals) > 0 {
		externalError(w, http.StatusForbidden, "pair_ref_refused", crewPairRefusalLine(admitted.ownerName, refusals))
		return nil, nil, false
	}
	return keptRefs, keptAgents, true
}

func crewPairRefPaths(refs []workflowContextRef) []string {
	paths := make([]string, 0, len(refs))
	for _, ref := range refs {
		paths = append(paths, ref.Path)
	}
	return paths
}

// crewPairOnlineRecord is the owner's saved record of an online (server) paired chat.
func crewPairOnlineRecord(ctx context.Context, admitted crewPairAdmitted) (ProductConversationRecord, int, string, string) {
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(admitted.ownerID))
	if err != nil {
		return ProductConversationRecord{}, http.StatusConflict, "chat_unavailable", "This chat is unavailable right now."
	}
	rec, ok := doc.Entries[productConversationRegistryEntryKey(crewProfileID, admitted.agent.ChatKey)]
	if !ok || strings.TrimSpace(rec.SessionID) == "" {
		return ProductConversationRecord{}, http.StatusConflict, "chat_not_started", "Ask " + admitted.ownerName + " to open this chat first."
	}
	return rec, 0, "", ""
}

type crewPairRefProject struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	WorkspacePath string `json:"workspace_path"`
	Shared        bool   `json:"shared,omitempty"`
}

// handleCrewTeamPairRefs is GET /api/crew-teams/{project}/pair-refs?agent_id=<id>: what the pairing teammate's # and !
// pickers offer in this chat, already narrowed by the server to what both the chat's owner and the teammate can reach.
func (api *StreamingAPI) handleCrewTeamPairRefs(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		externalError(w, http.StatusConflict, "server_only", "Pair runs through your company server.")
		return
	}
	project := strings.TrimSpace(mux.Vars(r)["project"])
	admitted, status, code, reason := admitCrewPairChat(r, project, strings.TrimSpace(r.URL.Query().Get("agent_id")))
	if status != 0 {
		externalError(w, status, code, reason)
		return
	}
	teammate := GetUserFromContext(r.Context())
	owner := &UserClaims{UserID: admitted.ownerID, Username: admitted.ownerID}
	here := crewPairTurnRoot(admitted, project)
	hereID := crewProjectIDOfRoot(here)

	// Projects: Crews both people can open, the same check a # project tag gets on send. The chat's own project is
	// already the turn's home, so it is not offered.
	projects := []crewPairRefProject{}
	if ownerRows, err := listAccessibleWorkspaceProjects(context.WithValue(r.Context(), UserContextKey, owner), owner, ""); err == nil {
		teammateIDs := map[string]bool{}
		if rows, err := listAccessibleWorkspaceProjects(r.Context(), teammate, ""); err == nil {
			for _, row := range rows {
				teammateIDs[stringField(row["id"])] = true
			}
		}
		seen := map[string]bool{}
		for _, row := range ownerRows {
			id, path := stringField(row["id"]), stringField(row["workspace_path"])
			if id == "" || path == "" || seen[id] || id == hereID || !teammateIDs[id] || stringField(row["profile_id"]) != crewProfileID {
				continue
			}
			seen[id] = true
			if requireCurrentCrewPathAccess(context.WithValue(r.Context(), UserContextKey, owner), path) != nil || requireCurrentCrewPathAccess(r.Context(), path) != nil {
				continue
			}
			projects = append(projects, crewPairRefProject{ID: id, Title: stringField(row["name"]), WorkspacePath: path, Shared: stringField(row["owner"]) != "" && !crewProjectOwnedByCaller(admitted.ownerID, path)})
		}
	}

	// Agents: rows in the owner's turn reach from this chat's project that the teammate can also reach, minus this chat.
	agents := []map[string]interface{}{}
	ownerCtx := withDirectoryLocalOnly(withDirectorySkipRelays(context.WithValue(r.Context(), UserContextKey, owner)))
	if here != "" {
		ownerCtx = withDirectoryThisCrew(ownerCtx, here)
	}
	if ownerDir, err := listAgentDirectory(ownerCtx, owner, api); err == nil {
		teammateIndex := map[string]map[string]interface{}{}
		if teammateDir, err := listAgentDirectory(withDirectoryLocalOnly(withDirectorySkipRelays(r.Context())), teammate, api); err == nil {
			teammateIndex = indexReachableAgentDirectoryRows(teammateDir)
		}
		rows, _ := ownerDir["agents"].([]map[string]interface{})
		for _, row := range rows {
			if agentDirectoryProjectKind(stringField(row["kind"])) || stringField(row["chat_id"]) == admitted.agent.ChatKey {
				continue
			}
			for _, candidate := range append([]string{stringField(row["target"]), stringField(row["id"])}, agentDirectoryAddresses(row)...) {
				if _, ok := teammateIndex[strings.ToLower(strings.TrimSpace(candidate))]; ok && strings.TrimSpace(candidate) != "" {
					agents = append(agents, row)
					break
				}
			}
		}
	}

	// Skills: this chat's own skills, the ones its turn can actually use (the owner's project and program).
	skills := api.crewPairSkillCatalog(r, project, admitted)
	log.Printf("[CREW_PAIR] event=pair_refs project=%s agent=%s teammate=%s place=%s projects=%d agents=%d skills=%d", project, admitted.agent.ID, logUsernameForUserID(admitted.senderID), admitted.agent.Place, len(projects), len(agents), len(skills.Skills))
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, map[string]any{"projects": projects, "agents": agents, "skills": skills, "this_project_id": hereID})
}

func (api *StreamingAPI) crewPairSkillCatalog(r *http.Request, project string, admitted crewPairAdmitted) nativeSkillCatalog {
	empty := nativeSkillCatalog{Skills: []nativeSkillChoice{}, Message: "Skills are unavailable for this chat right now."}
	if admitted.agent.Place == "mac" {
		sock := crewPairMacSocket(admitted.team, project, admitted.ownerID)
		if sock == nil {
			empty.Message = admitted.ownerName + "'s Mac is offline, so its skills can't be listed."
			return empty
		}
		tab := admitted.agent.Tab
		if tab == macDefaultTab {
			tab = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		res, _, err := sock.command(ctx, project, crewChatCall{ID: uuid.NewString(), Operation: "pair_skills", Tab: tab, Caller: admitted.senderID})
		var catalog nativeSkillCatalog
		if err != nil || res.Status != http.StatusOK || json.Unmarshal(res.Body, &catalog) != nil {
			log.Printf("[CREW_PAIR] event=pair_skills_unavailable project=%s agent=%s place=mac status=%d reason=mac_no_catalog", project, admitted.agent.ID, res.Status)
			return empty
		}
		if catalog.Skills == nil {
			catalog.Skills = []nativeSkillChoice{}
		}
		return catalog
	}
	rec, status, _, reason := crewPairOnlineRecord(r.Context(), admitted)
	if status != 0 {
		empty.Message = reason
		return empty
	}
	ownerClaims := &UserClaims{UserID: admitted.ownerID, Username: admitted.ownerID}
	query := url.Values{}
	query.Set("workspace_path", firstNonEmptyTrimmed(rec.WorkspacePath, crewPairTurnRoot(admitted, project)))
	query.Set("session_id", rec.SessionID)
	req, _ := http.NewRequestWithContext(context.WithValue(r.Context(), UserContextKey, ownerClaims), http.MethodGet, "/api/skills/invocation?"+query.Encode(), nil)
	capture := &internalResponseCapture{}
	api.ownNativeSkillRoute(false, api.nativeSkillCatalogHandler)(capture, req)
	var catalog nativeSkillCatalog
	if (capture.status != 0 && capture.status != http.StatusOK) || json.Unmarshal(capture.body.Bytes(), &catalog) != nil {
		log.Printf("[CREW_PAIR] event=pair_skills_unavailable project=%s agent=%s place=server status=%d reason=no_catalog", project, admitted.agent.ID, capture.status)
		return empty
	}
	if catalog.Skills == nil {
		catalog.Skills = []nativeSkillChoice{}
	}
	return catalog
}
