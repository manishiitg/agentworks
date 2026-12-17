package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/mux"
)

// Organization › Bots (#8828): verified Online 24/7 agents that anyone in the organization can ask
// (free-form, fixed Questions you can ask / Only these questions, or callable functions) without
// gaining project membership, Pair, original chat history, or project files.

type orgBotFunctionSummary struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	InputKeys   []string `json:"input_keys,omitempty"`
}

type orgSharedBotRow struct {
	ID            string                  `json:"id"`
	ProjectID     string                  `json:"project_id"`
	ProjectName   string                  `json:"project_name"`
	ChatKey       string                  `json:"chat_key"`
	Tab           string                  `json:"tab"`
	Address       string                  `json:"address"`
	Name          string                  `json:"name"`
	MakerID       string                  `json:"maker_id"`
	MakerName     string                  `json:"maker_name"`
	Mine          bool                    `json:"mine"`
	CanManage     bool                    `json:"can_manage"`
	Online        bool                    `json:"online"`
	Purpose       string                  `json:"purpose"`
	Examples      []string                `json:"examples"`
	QuestionsOnly bool                    `json:"questions_only"`
	WhenOthersAsk string                  `json:"when_others_ask,omitempty"`
	Functions     []orgBotFunctionSummary `json:"functions"`
	ConnectionID  string                  `json:"connection_id,omitempty"`
	ServerName    string                  `json:"server_name,omitempty"`
}

type orgSharedBotsResponse struct {
	Bots           []orgSharedBotRow `json:"bots"`
	CanShareOnline bool              `json:"can_share_online"`
	ConnectionID   string            `json:"connection_id,omitempty"`
	ServerName     string            `json:"server_name,omitempty"`
}

func orgBotSlug(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// crewServerOrgAskAdmits says whether viewer (an active organization member) may ask maker's
// verified online agent via Organization › Bots (#8828). Never grants Pair, chat read, typing,
// or project membership/files.
func crewServerOrgAskAdmits(project, maker, chatKey, viewer string) bool {
	project = strings.TrimSpace(project)
	maker = strings.TrimSpace(maker)
	chatKey = strings.TrimSpace(chatKey)
	viewer = strings.TrimSpace(viewer)
	if IsLocalMode() || project == "" || maker == "" || chatKey == "" || viewer == "" {
		return false
	}
	if sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(maker) {
		return false
	}
	if !crewLivesOnServer(project) {
		return false
	}
	owner := ownerOfCrewProjectID(project)
	if owner == "" || !crewTeamAccountActive(owner) || !crewTeamAccountActive(viewer) || !crewTeamAccountActive(maker) {
		return false
	}
	if !crewServerProjectBuilder(project, maker) {
		return false
	}
	a, ok := crewServerProjectAgent(project, maker, chatKey)
	if !ok || a.ID == "" || !a.canBeAskedByOrg(viewer) {
		return false
	}
	if a.Kind == "terminal" || strings.EqualFold(strings.TrimSpace(a.Place), "mac") || hiddenFromTabStrip(a.ChatKey) || crewFunctionTabKey(a.ChatKey) {
		log.Printf("[ORG_BOT] event=admit project=%s agent=%s maker=%s viewer=%s outcome=refused reason=unsupported_agent", project, a.ID, logUsernameForUserID(maker), logUsernameForUserID(viewer))
		return false
	}
	rec, found, err := defaultProductConversationRegistryStore().lookupEntry(context.Background(), maker, crewProfileID, chatKey)
	if err != nil || !found || strings.TrimSpace(rec.SessionID) == "" {
		log.Printf("[ORG_BOT] event=admit project=%s agent=%s maker=%s viewer=%s outcome=refused reason=no_session", project, a.ID, logUsernameForUserID(maker), logUsernameForUserID(viewer))
		return false
	}
	return true
}

func orgBotFunctionsForAgent(ctx context.Context, project, owner, root string, reg crewTeamRegisteredAgent, isDefault bool) []orgBotFunctionSummary {
	if root == "" {
		return []orgBotFunctionSummary{}
	}
	target := triggerTarget{Kind: triggerCallerCrew, Path: root, CrewID: project, CrewProfile: crewProfileID, CrewOwner: owner}
	fns, err := readCrewFunctions(ctx, target)
	if err != nil || len(fns) == 0 {
		return []orgBotFunctionSummary{}
	}
	agentSlug := orgBotSlug(reg.Name)
	out := []orgBotFunctionSummary{}
	for _, fn := range offeredCrewFunctions(ctx, target, fns) {
		if isBuiltinConversationalFunction(target, fn) {
			continue
		}
		if strings.TrimSpace(fn.Agent) != "" {
			if orgBotSlug(fn.Agent) != agentSlug {
				continue
			}
		} else if !isDefault {
			continue
		}
		var keys []string
		if props, ok := fn.InputSchema["properties"].(map[string]interface{}); ok {
			for k := range props {
				keys = append(keys, k)
			}
			sort.Strings(keys)
		}
		out = append(out, orgBotFunctionSummary{
			Name:        fn.Name,
			Description: strings.TrimSpace(fn.Description),
			InputKeys:   keys,
		})
	}
	return out
}

// listOrgSharedBots lists every verified online agent with OrgShared=true across server projects (#8828).
// Never leaks chat transcripts, private agents, Mac-local agents, or project files.
func listOrgSharedBots(ctx context.Context, viewer string) []orgSharedBotRow {
	if IsLocalMode() || strings.TrimSpace(viewer) == "" || !crewTeamAccountActive(viewer) {
		return []orgSharedBotRow{}
	}
	reg := defaultProjectOwners()
	if reg == nil {
		return []orgSharedBotRow{}
	}
	records, err := reg.All()
	if err != nil {
		return []orgSharedBotRow{}
	}
	out := []orgSharedBotRow{}
	seen := map[string]bool{}
	for _, rec := range records {
		if rec.Product != crewProfileID || rec.ProjectID == "" || !crewRecordLivesOnServer(rec) {
			continue
		}
		if rec.OwnerID == "" || !crewTeamAccountActive(rec.OwnerID) {
			continue
		}
		t, ok := readCrewServerTeamCached(rec.ProjectID)
		if !ok || len(t.Agents) == 0 {
			continue
		}
		root := crewRecordRoot(rec)
		projectName := firstNonEmptyTrimmed(strings.TrimSpace(t.Name), rec.Folder, rec.ProjectID)
		defaultKey := crewOwnerDefaultAgentKeyCtx(ctx, rec.ProjectID)
		for _, a := range t.Agents {
			if a.ID == "" || !a.OrgShared || a.ChatKey == "" || a.Kind == "terminal" || strings.EqualFold(strings.TrimSpace(a.Place), "mac") || hiddenFromTabStrip(a.ChatKey) || crewFunctionTabKey(a.ChatKey) {
				continue
			}
			maker := strings.TrimSpace(a.OwnerID)
			if maker == "" || !crewTeamAccountActive(maker) || !crewServerProjectBuilder(rec.ProjectID, maker) {
				continue
			}
			conv, found, err := defaultProductConversationRegistryStore().lookupEntry(ctx, maker, crewProfileID, a.ChatKey)
			if err != nil || !found || strings.TrimSpace(conv.SessionID) == "" {
				continue
			}
			addr := bridgeChatAddress(maker, crewProfileID, rec.ProjectID, a.ChatKey)
			if seen[addr] {
				continue
			}
			seen[addr] = true
			isDefault := maker == rec.OwnerID && (a.ChatKey == defaultKey || a.Tab == macDefaultTab || a.ChatKey == rec.ProjectID)
			examples := []string{}
			for _, ex := range a.Examples {
				if trimmed := strings.TrimSpace(ex); trimmed != "" {
					examples = append(examples, trimmed)
				}
			}
			mine := sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(maker)
			canManage := mine || sanitizeUserIDForPath(viewer) == sanitizeUserIDForPath(rec.OwnerID)
			out = append(out, orgSharedBotRow{
				ID:            a.ID,
				ProjectID:     rec.ProjectID,
				ProjectName:   projectName,
				ChatKey:       a.ChatKey,
				Tab:           a.Tab,
				Address:       addr,
				Name:          firstNonEmptyTrimmed(strings.TrimSpace(a.Name), "Agent"),
				MakerID:       maker,
				MakerName:     crewPersonShortName(maker),
				Mine:          mine,
				CanManage:     canManage,
				Online:        true,
				Purpose:       strings.TrimSpace(a.Purpose),
				Examples:      examples,
				QuestionsOnly: a.Rule.QuestionsOnly,
				WhenOthersAsk: strings.TrimSpace(a.Rule.WhenOthersAsk),
				Functions:     orgBotFunctionsForAgent(ctx, rec.ProjectID, rec.OwnerID, root, a, isDefault),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Mine != out[j].Mine {
			return out[i].Mine
		}
		if !strings.EqualFold(out[i].Name, out[j].Name) {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].ProjectID < out[j].ProjectID
	})
	return out
}

func (api *StreamingAPI) handleListOrgAgents(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to view organization bots.")
		return
	}
	if IsLocalMode() {
		api.handleListOrgAgentsRemote(w, r, claims.UserID)
		return
	}
	if !crewTeamAccountActive(claims.UserID) {
		externalError(w, http.StatusForbidden, "inactive_account", "Your account is not active in this organization.")
		return
	}
	bots := listOrgSharedBots(r.Context(), claims.UserID)
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("query"))); q != "" {
		filtered := make([]orgSharedBotRow, 0, len(bots))
		for _, b := range bots {
			hay := strings.ToLower(b.Name + " " + b.MakerName + " " + b.ProjectName + " " + b.Purpose + " " + strings.Join(b.Examples, " "))
			for _, fn := range b.Functions {
				hay += " " + strings.ToLower(fn.Name+" "+fn.Description)
			}
			if strings.Contains(hay, q) {
				filtered = append(filtered, b)
			}
		}
		bots = filtered
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, orgSharedBotsResponse{Bots: bots, CanShareOnline: true})
}

func (api *StreamingAPI) handleTurnOffOrgAgent(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to change organization bot sharing.")
		return
	}
	vars := mux.Vars(r)
	project := strings.TrimSpace(vars["project"])
	agentKey := strings.TrimSpace(vars["agent"])
	if project == "" || agentKey == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Project and agent are required.")
		return
	}
	if IsLocalMode() {
		api.proxyOrgAgentPostRemote(w, r, claims.UserID, "/api/org-agents/"+url.PathEscape(project)+"/"+url.PathEscape(agentKey)+"/turn-off", nil)
		return
	}
	if err := setCrewTeamAgentOrgShare(r.Context(), project, claims.UserID, agentKey, false); err != nil {
		status := http.StatusForbidden
		if err == errOrgShareOnlineOnly {
			status = http.StatusBadRequest
		}
		externalError(w, status, "org_share_refused", err.Error())
		return
	}
	externalJSON(w, map[string]any{"ok": true, "org_shared": false})
}

// handleCallOrgAgentFunction lets any active org member invoke a declared non-implicit function
// offered by a verified OrgShared online bot under the same Ask-only boundary (#8828).
func (api *StreamingAPI) handleCallOrgAgentFunction(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in to call this bot's function.")
		return
	}
	vars := mux.Vars(r)
	project := strings.TrimSpace(vars["project"])
	agentKey := strings.TrimSpace(vars["agent"])
	if project == "" || agentKey == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Project and agent are required.")
		return
	}
	var in struct {
		Function     string                 `json:"function"`
		Input        map[string]interface{} `json:"input,omitempty"`
		SubmissionID string                 `json:"submission_id,omitempty"`
		WaitSeconds  *int                   `json:"wait_seconds,omitempty"`
		ConnectionID string                 `json:"connection_id,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || strings.TrimSpace(in.Function) == "" {
		externalError(w, http.StatusBadRequest, "invalid_request", "Provide a function name to call.")
		return
	}
	if IsLocalMode() {
		api.proxyOrgAgentPostRemote(w, r, claims.UserID, "/api/org-agents/"+url.PathEscape(project)+"/"+url.PathEscape(agentKey)+"/call", in)
		return
	}
	if !crewLivesOnServer(project) || !crewTeamAccountActive(claims.UserID) {
		externalError(w, http.StatusForbidden, "org_bot_unavailable", "This bot is not available.")
		return
	}
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		externalError(w, http.StatusNotFound, "org_bot_not_found", "This bot is not available.")
		return
	}
	var reg crewTeamRegisteredAgent
	for id, a := range t.Agents {
		if id != "" && (id == agentKey || a.ChatKey == agentKey || a.Tab == agentKey) {
			reg = a
			break
		}
	}
	if reg.ID == "" || !reg.OrgShared {
		log.Printf("[ORG_BOT] event=function_call project=%s agent=%q caller=%s function=%q outcome=refused reason=not_org_shared", project, agentKey, logUsernameForUserID(claims.UserID), in.Function)
		externalError(w, http.StatusForbidden, "not_org_shared", "This agent is not shared with the organization.")
		return
	}
	isSelf := sanitizeUserIDForPath(claims.UserID) == sanitizeUserIDForPath(reg.OwnerID)
	if !isSelf && !crewServerOrgAskAdmits(project, reg.OwnerID, reg.ChatKey, claims.UserID) {
		log.Printf("[ORG_BOT] event=function_call project=%s agent=%s caller=%s function=%q outcome=refused reason=not_admitted", project, reg.ID, logUsernameForUserID(claims.UserID), in.Function)
		externalError(w, http.StatusForbidden, "org_bot_refused", "You cannot call functions on this bot right now.")
		return
	}
	rec, found := crewOwnerRecord(project)
	if !found || rec.OwnerID == "" {
		externalError(w, http.StatusNotFound, "org_bot_not_found", "This bot's project is unavailable.")
		return
	}
	root := crewRecordRoot(rec)
	defaultKey := crewOwnerDefaultAgentKeyCtx(r.Context(), project)
	isDefault := reg.OwnerID == rec.OwnerID && (reg.ChatKey == defaultKey || reg.Tab == macDefaultTab || reg.ChatKey == project)
	offered := orgBotFunctionsForAgent(r.Context(), project, rec.OwnerID, root, reg, isDefault)
	allowedFn := false
	for _, fn := range offered {
		if fn.Name == strings.TrimSpace(in.Function) {
			allowedFn = true
			break
		}
	}
	if !allowedFn {
		log.Printf("[ORG_BOT] event=function_call project=%s agent=%s caller=%s function=%q outcome=refused reason=function_not_offered", project, reg.ID, logUsernameForUserID(claims.UserID), in.Function)
		externalError(w, http.StatusNotFound, "function_not_found", fmt.Sprintf("%s does not offer function %q.", firstNonEmptyTrimmed(reg.Name, "This bot"), in.Function))
		return
	}
	target := triggerTarget{Kind: triggerCallerCrew, Path: root, Label: firstNonEmptyTrimmed(strings.TrimSpace(t.Name), rec.Folder, project), CrewID: project, CrewProfile: crewProfileID, CrewOwner: rec.OwnerID}
	fns, err := readCrewFunctions(r.Context(), target)
	if err != nil {
		externalError(w, http.StatusBadGateway, "workspace_unavailable", "Cannot read this bot's functions.")
		return
	}
	fn, ok := findCrewFunction(offeredCrewFunctions(r.Context(), target, fns), in.Function)
	if !ok {
		externalError(w, http.StatusNotFound, "function_not_found", fmt.Sprintf("%s does not offer function %q.", firstNonEmptyTrimmed(reg.Name, "This bot"), in.Function))
		return
	}
	// Always execute in Run mode for org callers so project setup/files are never modified.
	callCtx := withCrewRunMode(context.WithoutCancel(r.Context()))
	call, err := api.startCrewFunctionCall(callCtx, claims.UserID, externalCrewCaller(claims), target, fn, in.Input, externalCrewCallTimeout, in.SubmissionID)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "busy") {
			status = http.StatusConflict
		}
		externalError(w, status, "call_refused", err.Error())
		return
	}
	waitArgs := map[string]interface{}{}
	if in.WaitSeconds != nil {
		waitArgs["wait_seconds"] = float64(*in.WaitSeconds)
	}
	out := externalCrewCallResponse(r.Context(), call, externalCrewWait(waitArgs))
	externalJSON(w, out)
}

func (api *StreamingAPI) handleListOrgAgentsRemote(w http.ResponseWriter, r *http.Request, person string) {
	conn, ok, reason := companySkillsRemoteServerFor(person, "")
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		if reason == "no_server" || reason == "no_owner" {
			externalJSON(w, orgSharedBotsResponse{Bots: []orgSharedBotRow{}, CanShareOnline: false})
			return
		}
		externalError(w, http.StatusServiceUnavailable, "org_server_unavailable", "Sign in to your organization server to view organization bots.")
		return
	}
	route := "/api/org-agents"
	if q := strings.TrimSpace(r.URL.Query().Get("query")); q != "" {
		route += "?query=" + url.QueryEscape(q)
	}
	reqCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(conn.Server, "/")+route, nil)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not contact the organization server.")
		return
	}
	resp, err := desktopServerDo(crewTeamHTTPClient(reqCtx), person, conn, req)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not reach the organization server.")
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not read organization bots.")
		return
	}
	if resp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}
	var parsed orgSharedBotsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Organization server returned an invalid bots response.")
		return
	}
	parsed.ConnectionID = conn.ID
	parsed.ServerName = conn.Name
	for i := range parsed.Bots {
		parsed.Bots[i].ConnectionID = conn.ID
		parsed.Bots[i].ServerName = conn.Name
	}
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, parsed)
}

func (api *StreamingAPI) proxyOrgAgentPostRemote(w http.ResponseWriter, r *http.Request, person, route string, payload any) {
	conn, ok, _ := companySkillsRemoteServerFor(person, "")
	if !ok {
		externalError(w, http.StatusServiceUnavailable, "org_server_unavailable", "Sign in to your organization server first.")
		return
	}
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_request", "Could not encode request.")
			return
		}
		bodyReader = bytes.NewReader(raw)
	}
	reqCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, strings.TrimRight(conn.Server, "/")+route, bodyReader)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not contact the organization server.")
		return
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := desktopServerDo(crewTeamHTTPClient(reqCtx), person, conn, req)
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not reach the organization server.")
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		externalError(w, http.StatusBadGateway, "proxy_failed", "Could not read response from organization server.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}
