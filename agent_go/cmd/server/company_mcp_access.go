package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Organization › Vault › MCPs access policy (#8752, owner 17 Dec 2026):
// Retires the separate Vault Access groups concept in the UI and lets administrators share each
// connected Organization MCP with Everyone, specific Organization Teams (Organization › Teams),
// and/or specific people, with optional read-only tool scope.
//
// Enforcement still runs in mcp-gateway with zero schema changes:
//   - "organization" attaches the connector to mcp-gateway's built-in Platform group.
//   - "scoped" detaches the connector from Platform (and legacy groups on explicit save) and
//     syncs a managed per-connector shadow group ("org-mcp-<hash>") whose members are the live
//     union of AllowedTeams members and AllowedUsers.
//   - Existing connectors without a saved policy keep their current gateway grants untouched
//     until an administrator explicitly updates them.

const (
	companyMCPAccessFile       = "company-mcp-access.json"
	companyMCPShadowPrefix     = "org-mcp-"
	companyMCPAccessOrg        = "organization"
	companyMCPAccessScoped     = "scoped"
)

type companyMCPAccessPolicy struct {
	Access       string   `json:"access"`
	AllowedTeams []string `json:"allowed_teams,omitempty"`
	AllowedUsers []string `json:"allowed_users,omitempty"`
	ReadOnly     bool     `json:"read_only,omitempty"`
	LinkedKey    string   `json:"linked_key,omitempty"`
	UpdatedAt    string   `json:"updated_at,omitempty"`
	UpdatedBy    string   `json:"updated_by,omitempty"`
}

type companyMCPAccessState struct {
	Connectors map[string]companyMCPAccessPolicy `json:"connectors"`
}

type companyMCPAccessItem struct {
	ConnectorID   string                         `json:"connector_id"`
	Access        string                         `json:"access"`
	ReadOnly      bool                           `json:"read_only"`
	LinkedKey     string                         `json:"linked_key,omitempty"`
	AllowedTeams  []apicontract.CompanyKeyTarget `json:"allowed_teams,omitempty"`
	AllowedUsers  []apicontract.CompanyKeyTarget `json:"allowed_users,omitempty"`
	AudienceLabel string                         `json:"audience_label"`
	LegacyGroups  []string                       `json:"legacy_groups,omitempty"`
	UpdatedAt     string                         `json:"updated_at,omitempty"`
	UpdatedBy     string                         `json:"updated_by,omitempty"`
}

type companyMCPAccessResponse struct {
	Admin          bool                            `json:"admin"`
	Items          map[string]companyMCPAccessItem `json:"items"`
	AvailableTeams []apicontract.CompanyKeyTarget  `json:"available_teams"`
	AvailableUsers []apicontract.CompanyKeyTarget  `json:"available_users"`
	AvailableKeys  []string                        `json:"available_keys,omitempty"`
}

type companyMCPAccessUpdateRequest struct {
	Access       string   `json:"access"`
	AllowedTeams []string `json:"allowed_teams,omitempty"`
	AllowedUsers []string `json:"allowed_users,omitempty"`
	ReadOnly     bool     `json:"read_only,omitempty"`
	LinkedKey    string   `json:"linked_key,omitempty"`
}

var companyMCPAccessStore struct {
	mu    sync.RWMutex
	path  string
	state companyMCPAccessState
}

func companyMCPAccessPath() string {
	state, err := workflowCLIStateRoot()
	if err != nil || strings.TrimSpace(state) == "" {
		return ""
	}
	return filepath.Join(state, companyMCPAccessFile)
}

func companyMCPShadowGroupID(connectorID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(connectorID)))
	return companyMCPShadowPrefix + hex.EncodeToString(sum[:8])
}

func cloneCompanyMCPAccessPolicy(p companyMCPAccessPolicy) companyMCPAccessPolicy {
	p.AllowedTeams = append([]string(nil), p.AllowedTeams...)
	p.AllowedUsers = append([]string(nil), p.AllowedUsers...)
	return p
}

func cloneCompanyMCPAccessState(in companyMCPAccessState) companyMCPAccessState {
	out := companyMCPAccessState{Connectors: make(map[string]companyMCPAccessPolicy, len(in.Connectors))}
	for k, v := range in.Connectors {
		out.Connectors[k] = cloneCompanyMCPAccessPolicy(v)
	}
	return out
}

func loadCompanyMCPAccessStateLocked(path string) companyMCPAccessState {
	if path == "" {
		return companyMCPAccessState{Connectors: map[string]companyMCPAccessPolicy{}}
	}
	if companyMCPAccessStore.path == path && companyMCPAccessStore.state.Connectors != nil {
		return companyMCPAccessStore.state
	}
	empty := companyMCPAccessState{Connectors: map[string]companyMCPAccessPolicy{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		companyMCPAccessStore.path = path
		companyMCPAccessStore.state = empty
		return empty
	}
	var loaded companyMCPAccessState
	if json.Unmarshal(raw, &loaded) != nil {
		companyMCPAccessStore.path = path
		companyMCPAccessStore.state = empty
		return empty
	}
	if loaded.Connectors == nil {
		loaded.Connectors = map[string]companyMCPAccessPolicy{}
	}
	companyMCPAccessStore.path = path
	companyMCPAccessStore.state = loaded
	return loaded
}

func readCompanyMCPAccessState() companyMCPAccessState {
	path := companyMCPAccessPath()
	companyMCPAccessStore.mu.Lock()
	defer companyMCPAccessStore.mu.Unlock()
	return cloneCompanyMCPAccessState(loadCompanyMCPAccessStateLocked(path))
}

func mutateCompanyMCPAccessState(fn func(*companyMCPAccessState) error) error {
	path := companyMCPAccessPath()
	companyMCPAccessStore.mu.Lock()
	defer companyMCPAccessStore.mu.Unlock()
	cur := cloneCompanyMCPAccessState(loadCompanyMCPAccessStateLocked(path))
	if err := fn(&cur); err != nil {
		return err
	}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := fsutil.WriteJSONAtomic(path, cur, 0o600); err != nil {
			return err
		}
	}
	companyMCPAccessStore.path = path
	companyMCPAccessStore.state = cur
	return nil
}

func resetCompanyMCPAccessCacheForTest() {
	companyMCPAccessStore.mu.Lock()
	companyMCPAccessStore.path = ""
	companyMCPAccessStore.state = companyMCPAccessState{}
	companyMCPAccessStore.mu.Unlock()
}

type gatewayAdminConnectorSummary struct {
	ID       string `json:"ID"`
	Label    string `json:"Label"`
	Provider string `json:"Provider"`
	VaultID  string `json:"VaultID"`
}

type gatewayAdminGroupSummary struct {
	ID      string `json:"ID"`
	Name    string `json:"Name"`
	BuiltIn bool   `json:"BuiltIn"`
	VaultID string `json:"VaultID"`
}

func fetchGatewayCompanyConnectors(ctx context.Context, actor string) ([]gatewayAdminConnectorSummary, error) {
	raw, err := vaultServiceRequest(ctx, actor, http.MethodGet, "/api/admin/connectors", nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Connectors []gatewayAdminConnectorSummary `json:"connectors"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	out := make([]gatewayAdminConnectorSummary, 0, len(resp.Connectors))
	for _, c := range resp.Connectors {
		if strings.TrimSpace(c.VaultID) != "" {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

func fetchGatewayGroups(ctx context.Context, actor string) ([]gatewayAdminGroupSummary, error) {
	raw, err := vaultServiceRequest(ctx, actor, http.MethodGet, "/api/admin/groups", nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Groups []gatewayAdminGroupSummary `json:"groups"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	return resp.Groups, nil
}

func fetchGatewayGroupServers(ctx context.Context, actor, groupID string) (servers []string, readOnly map[string]bool, err error) {
	raw, err := vaultServiceRequest(ctx, actor, http.MethodGet, "/api/admin/groups/"+url.PathEscape(groupID)+"/servers", nil)
	if err != nil {
		return nil, nil, err
	}
	var resp struct {
		Servers  []string `json:"servers"`
		ReadOnly []string `json:"read_only"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, nil, err
	}
	ro := make(map[string]bool, len(resp.ReadOnly))
	for _, cid := range resp.ReadOnly {
		ro[cid] = true
	}
	return resp.Servers, ro, nil
}

func companyMCPAudienceLabel(p companyMCPAccessPolicy, teamMap, userMap map[string]apicontract.CompanyKeyTarget) string {
	if p.Access != companyMCPAccessScoped {
		return "Everyone"
	}
	parts := make([]string, 0, len(p.AllowedTeams)+len(p.AllowedUsers))
	for _, tid := range p.AllowedTeams {
		if t, ok := teamMap[tid]; ok && t.Name != "" {
			parts = append(parts, t.Name)
		}
	}
	for _, uid := range p.AllowedUsers {
		if u, ok := userMap[uid]; ok {
			if u.Name != "" {
				parts = append(parts, u.Name)
			} else if u.Email != "" {
				parts = append(parts, u.Email)
			} else {
				parts = append(parts, uid)
			}
		} else {
			parts = append(parts, uid)
		}
	}
	if len(parts) == 0 {
		return "No one"
	}
	if len(parts) <= 2 {
		return strings.Join(parts, ", ")
	}
	return fmt.Sprintf("%s, %s +%d", parts[0], parts[1], len(parts)-2)
}

func linkedKeyForCompanyMCP(connectorID string) string {
	id := strings.TrimSpace(connectorID)
	if id == "" {
		return ""
	}
	st := readCompanyMCPAccessState()
	return strings.TrimSpace(st.Connectors[id].LinkedKey)
}

func availableCompanyKeyNames() []string {
	names := companyKeyNames()
	sort.Strings(names)
	return names
}

func validateLinkedCompanyKey(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", nil
	}
	knownNames := companyKeyNames()
	if len(knownNames) > 0 {
		for _, known := range knownNames {
			if strings.EqualFold(known, name) {
				return known, nil
			}
		}
		return "", fmt.Errorf("linked Vault key %q was not found in Organization › Vault › Keys", name)
	}
	return name, nil
}

func buildCompanyMCPAccessItem(connectorID string, p companyMCPAccessPolicy, teamMap, userMap map[string]apicontract.CompanyKeyTarget) companyMCPAccessItem {
	item := companyMCPAccessItem{
		ConnectorID:   connectorID,
		Access:        p.Access,
		ReadOnly:      p.ReadOnly,
		LinkedKey:     p.LinkedKey,
		AudienceLabel: companyMCPAudienceLabel(p, teamMap, userMap),
		UpdatedAt:     p.UpdatedAt,
		UpdatedBy:     p.UpdatedBy,
	}
	if item.Access != companyMCPAccessScoped {
		item.Access = companyMCPAccessOrg
		item.AudienceLabel = "Everyone"
	} else {
		for _, tid := range p.AllowedTeams {
			if t, ok := teamMap[tid]; ok {
				item.AllowedTeams = append(item.AllowedTeams, t)
			}
		}
		for _, uid := range p.AllowedUsers {
			if u, ok := userMap[uid]; ok {
				item.AllowedUsers = append(item.AllowedUsers, u)
			} else {
				item.AllowedUsers = append(item.AllowedUsers, apicontract.CompanyKeyTarget{ID: uid, Name: uid})
			}
		}
	}
	return item
}

func (api *StreamingAPI) companyMCPAccessFor(ctx context.Context, person string) (companyMCPAccessResponse, error) {
	level := vaultPersonLevel(person)
	if level == vaultNone {
		return companyMCPAccessResponse{}, errGlobalAdmin
	}
	teams, users := companyKeyTargetsForAdmin()
	teamMap := make(map[string]apicontract.CompanyKeyTarget, len(teams))
	for _, t := range teams {
		teamMap[t.ID] = t
	}
	userMap := make(map[string]apicontract.CompanyKeyTarget, len(users))
	for _, u := range users {
		userMap[u.ID] = u
	}

	out := companyMCPAccessResponse{
		Admin:          level == vaultManage,
		Items:          map[string]companyMCPAccessItem{},
		AvailableTeams: teams,
		AvailableUsers: users,
		AvailableKeys:  availableCompanyKeyNames(),
	}
	if !vaultConfigured() {
		return out, nil
	}

	connectors, err := fetchGatewayCompanyConnectors(ctx, person)
	if err != nil {
		return out, err
	}
	groups, err := fetchGatewayGroups(ctx, person)
	if err != nil {
		return out, err
	}

	// Map live gateway grants so connectors without an explicit policy show accurate current state.
	type liveGrant struct {
		inPlatform   bool
		platformRO   bool
		legacyGroups []string
		legacyRO     bool
	}
	live := map[string]*liveGrant{}
	ensureLive := func(cid string) *liveGrant {
		if g, ok := live[cid]; ok {
			return g
		}
		g := &liveGrant{}
		live[cid] = g
		return g
	}
	for _, g := range groups {
		if strings.TrimSpace(g.VaultID) != "" {
			continue
		}
		servers, ro, err := fetchGatewayGroupServers(ctx, person, g.ID)
		if err != nil {
			continue
		}
		for _, cid := range servers {
			lg := ensureLive(cid)
			if g.BuiltIn {
				lg.inPlatform = true
				lg.platformRO = ro[cid]
			} else if !strings.HasPrefix(g.ID, companyMCPShadowPrefix) {
				label := strings.TrimSpace(g.Name)
				if label == "" {
					label = g.ID
				}
				lg.legacyGroups = append(lg.legacyGroups, label)
				if ro[cid] {
					lg.legacyRO = true
				}
			}
		}
	}

	saved := readCompanyMCPAccessState()
	for _, c := range connectors {
		if p, ok := saved.Connectors[c.ID]; ok {
			out.Items[c.ID] = buildCompanyMCPAccessItem(c.ID, p, teamMap, userMap)
			continue
		}
		lg := live[c.ID]
		if lg != nil && lg.inPlatform {
			out.Items[c.ID] = companyMCPAccessItem{
				ConnectorID:   c.ID,
				Access:        companyMCPAccessOrg,
				ReadOnly:      lg.platformRO,
				AudienceLabel: "Everyone",
			}
		} else if lg != nil && len(lg.legacyGroups) > 0 {
			sort.Strings(lg.legacyGroups)
			label := strings.Join(lg.legacyGroups, ", ")
			if len(lg.legacyGroups) > 2 {
				label = fmt.Sprintf("%s, %s +%d", lg.legacyGroups[0], lg.legacyGroups[1], len(lg.legacyGroups)-2)
			}
			out.Items[c.ID] = companyMCPAccessItem{
				ConnectorID:   c.ID,
				Access:        companyMCPAccessScoped,
				ReadOnly:      lg.legacyRO,
				AudienceLabel: label,
				LegacyGroups:  lg.legacyGroups,
			}
		} else {
			out.Items[c.ID] = companyMCPAccessItem{
				ConnectorID:   c.ID,
				Access:        companyMCPAccessScoped,
				AudienceLabel: "No one",
			}
		}
	}
	return out, nil
}

func resolveCompanyMCPTargetUsers(p companyMCPAccessPolicy) []string {
	seen := map[string]bool{}
	if len(p.AllowedTeams) > 0 {
		allowedTeamSet := make(map[string]bool, len(p.AllowedTeams))
		for _, tid := range p.AllowedTeams {
			allowedTeamSet[tid] = true
		}
		if teams, err := readCompanyTeams(); err == nil {
			for _, t := range teams {
				if !allowedTeamSet[t.ID] {
					continue
				}
				for _, uid := range t.Members {
					uid = strings.TrimSpace(uid)
					if uid != "" {
						seen[uid] = true
					}
				}
			}
		}
	}
	for _, uid := range p.AllowedUsers {
		uid = strings.TrimSpace(uid)
		if uid != "" {
			seen[uid] = true
		}
	}
	out := make([]string, 0, len(seen))
	for uid := range seen {
		out = append(out, uid)
	}
	sort.Strings(out)
	return out
}

func syncCompanyMCPGatewayGrants(ctx context.Context, actor, connectorID, connectorLabel string, p companyMCPAccessPolicy, detachLegacy bool) (int, error) {
	groups, err := fetchGatewayGroups(ctx, actor)
	if err != nil {
		return 0, fmt.Errorf("list Vault groups: %w", err)
	}
	platformID := ""
	shadowID := companyMCPShadowGroupID(connectorID)
	shadowExists := false
	for _, g := range groups {
		if g.BuiltIn && strings.TrimSpace(g.VaultID) == "" {
			platformID = g.ID
		}
		if g.ID == shadowID {
			shadowExists = true
		}
	}
	if platformID == "" {
		return 0, errors.New("Vault Platform group is not initialized")
	}

	detachFromGroup := func(gid string) error {
		_, err := vaultServiceRequest(ctx, actor, http.MethodDelete, "/api/admin/groups/"+url.PathEscape(gid)+"/servers/"+url.PathEscape(connectorID)+"/access", nil)
		return err
	}
	attachToGroup := func(gid string, readOnly bool) error {
		body, _ := json.Marshal(map[string]any{
			"connector_id": connectorID,
			"read_only":    readOnly,
		})
		_, err := vaultServiceRequest(ctx, actor, http.MethodPost, "/api/admin/groups/"+url.PathEscape(gid)+"/servers", body)
		return err
	}

	if p.Access != companyMCPAccessScoped {
		if err := attachToGroup(platformID, p.ReadOnly); err != nil {
			return 0, fmt.Errorf("grant Platform access: %w", err)
		}
		if shadowExists {
			_ = detachFromGroup(shadowID)
		}
		if detachLegacy {
			for _, g := range groups {
				if g.BuiltIn || g.ID == shadowID || strings.TrimSpace(g.VaultID) != "" {
					continue
				}
				servers, _, err := fetchGatewayGroupServers(ctx, actor, g.ID)
				if err == nil && slices.Contains(servers, connectorID) {
					_ = detachFromGroup(g.ID)
				}
			}
		}
		return -1, nil
	}

	// Scoped: detach Platform and (when explicitly updated) legacy groups.
	_ = detachFromGroup(platformID)
	if detachLegacy {
		for _, g := range groups {
			if g.BuiltIn || g.ID == shadowID || strings.TrimSpace(g.VaultID) != "" {
				continue
			}
			servers, _, err := fetchGatewayGroupServers(ctx, actor, g.ID)
			if err == nil && slices.Contains(servers, connectorID) {
				_ = detachFromGroup(g.ID)
			}
		}
	}

	targetUsers := resolveCompanyMCPTargetUsers(p)
	if len(targetUsers) == 0 {
		if shadowExists {
			_ = detachFromGroup(shadowID)
		}
		return 0, nil
	}

	if !shadowExists {
		name := strings.TrimSpace(connectorLabel)
		if name == "" {
			name = connectorID
		}
		body, _ := json.Marshal(map[string]string{
			"ID":          shadowID,
			"Name":        "MCP: " + name,
			"Description": "Managed by Organization › Vault › MCPs",
		})
		if _, err := vaultServiceRequest(ctx, actor, http.MethodPost, "/api/admin/groups", body); err != nil {
			return 0, fmt.Errorf("create managed MCP access group: %w", err)
		}
	}

	// Ensure every target user exists in mcp-gateway before adding them to the shadow group.
	existingUsers := map[string]bool{}
	if rawUsers, err := vaultServiceRequest(ctx, actor, http.MethodGet, "/api/admin/users", nil); err == nil {
		var uResp struct {
			Users []struct {
				ID string `json:"ID"`
			} `json:"users"`
		}
		if json.Unmarshal(rawUsers, &uResp) == nil {
			for _, u := range uResp.Users {
				existingUsers[u.ID] = true
			}
		}
	}
	userEmailByID := map[string]string{}
	if _, users := companyKeyTargetsForAdmin(); len(users) > 0 {
		for _, u := range users {
			userEmailByID[u.ID] = u.Email
		}
	}
	for _, uid := range targetUsers {
		if existingUsers[uid] {
			continue
		}
		body, _ := json.Marshal(map[string]string{"ID": uid, "Email": userEmailByID[uid]})
		_, _ = vaultServiceRequest(ctx, actor, http.MethodPost, "/api/admin/users", body)
	}

	// Reconcile shadow group members.
	currentMembers := map[string]bool{}
	if rawMembers, err := vaultServiceRequest(ctx, actor, http.MethodGet, "/api/admin/groups/"+url.PathEscape(shadowID)+"/members", nil); err == nil {
		var mResp struct {
			Members []string `json:"members"`
		}
		if json.Unmarshal(rawMembers, &mResp) == nil {
			for _, uid := range mResp.Members {
				currentMembers[uid] = true
			}
		}
	}
	targetSet := make(map[string]bool, len(targetUsers))
	for _, uid := range targetUsers {
		targetSet[uid] = true
		if !currentMembers[uid] {
			body, _ := json.Marshal(map[string]string{"user_id": uid})
			if _, err := vaultServiceRequest(ctx, actor, http.MethodPost, "/api/admin/groups/"+url.PathEscape(shadowID)+"/members", body); err != nil {
				return 0, fmt.Errorf("add member %s to MCP access: %w", uid, err)
			}
		}
	}
	for uid := range currentMembers {
		if !targetSet[uid] {
			_, _ = vaultServiceRequest(ctx, actor, http.MethodDelete, "/api/admin/groups/"+url.PathEscape(shadowID)+"/members/"+url.PathEscape(uid), nil)
		}
	}

	if err := attachToGroup(shadowID, p.ReadOnly); err != nil {
		return 0, fmt.Errorf("attach MCP to managed access group: %w", err)
	}
	return len(targetUsers), nil
}

func (api *StreamingAPI) saveCompanyMCPAccess(ctx context.Context, actor, connectorRef string, req companyMCPAccessUpdateRequest) (companyMCPAccessItem, error) {
	if vaultPersonLevel(actor) != vaultManage {
		log.Printf("[VAULT] event=company_mcp_access_refused connector=%q actor=%s reason=not_admin", connectorRef, actor)
		return companyMCPAccessItem{}, errGlobalAdmin
	}
	if !vaultConfigured() {
		return companyMCPAccessItem{}, errors.New("Vault is not configured on this server")
	}
	connectors, err := fetchGatewayCompanyConnectors(ctx, actor)
	if err != nil {
		return companyMCPAccessItem{}, err
	}
	ref := strings.TrimSpace(connectorRef)
	var matched *gatewayAdminConnectorSummary
	for i := range connectors {
		c := &connectors[i]
		if c.ID == ref || strings.EqualFold(strings.TrimSpace(c.Label), ref) {
			matched = c
			break
		}
	}
	if matched == nil {
		return companyMCPAccessItem{}, fmt.Errorf("connected organization MCP %q was not found", ref)
	}

	access := strings.ToLower(strings.TrimSpace(req.Access))
	if access == "" {
		if len(req.AllowedTeams) > 0 || len(req.AllowedUsers) > 0 {
			access = companyMCPAccessScoped
		} else {
			access = companyMCPAccessOrg
		}
	}
	if access != companyMCPAccessOrg && access != companyMCPAccessScoped {
		return companyMCPAccessItem{}, errors.New(`access must be "organization" or "scoped"`)
	}

	linkedKey, err := validateLinkedCompanyKey(req.LinkedKey)
	if err != nil {
		return companyMCPAccessItem{}, err
	}

	policy := companyMCPAccessPolicy{
		Access:    access,
		ReadOnly:  req.ReadOnly,
		LinkedKey: linkedKey,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		UpdatedBy: actor,
	}
	if access == companyMCPAccessScoped {
		policy.AllowedTeams = resolveCompanyKeyAllowedTeams(req.AllowedTeams)
		policy.AllowedUsers = resolveCompanyKeyAllowedUsers(req.AllowedUsers)
	}

	memberCount, err := syncCompanyMCPGatewayGrants(ctx, actor, matched.ID, matched.Label, policy, true)
	if err != nil {
		return companyMCPAccessItem{}, err
	}

	if err := mutateCompanyMCPAccessState(func(st *companyMCPAccessState) error {
		st.Connectors[matched.ID] = policy
		return nil
	}); err != nil {
		return companyMCPAccessItem{}, err
	}

	log.Printf("[VAULT] event=company_mcp_access_updated connector=%s access=%s read_only=%t linked_key=%q teams=%d users=%d resolved_members=%d actor=%s",
		matched.ID, policy.Access, policy.ReadOnly, policy.LinkedKey, len(policy.AllowedTeams), len(policy.AllowedUsers), memberCount, actor)

	teams, users := companyKeyTargetsForAdmin()
	teamMap := make(map[string]apicontract.CompanyKeyTarget, len(teams))
	for _, t := range teams {
		teamMap[t.ID] = t
	}
	userMap := make(map[string]apicontract.CompanyKeyTarget, len(users))
	for _, u := range users {
		userMap[u.ID] = u
	}
	return buildCompanyMCPAccessItem(matched.ID, policy, teamMap, userMap), nil
}

// syncCompanyMCPsForTeamsChange reconciles gateway shadow groups for any Team-scoped MCPs
// whenever Organization › Teams membership changes.
func syncCompanyMCPsForTeamsChange() {
	if IsLocalMode() || !vaultConfigured() {
		return
	}
	st := readCompanyMCPAccessState()
	if len(st.Connectors) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	synced := 0
	for cid, p := range st.Connectors {
		if p.Access != companyMCPAccessScoped || len(p.AllowedTeams) == 0 {
			continue
		}
		actor := p.UpdatedBy
		if actor == "" {
			actor = "system"
		}
		if _, err := syncCompanyMCPGatewayGrants(ctx, actor, cid, cid, p, false); err != nil {
			log.Printf("[VAULT] event=company_mcp_team_sync_failed connector=%s err=%v", cid, err)
			continue
		}
		synced++
	}
	if synced > 0 {
		log.Printf("[VAULT] event=company_mcp_team_synced count=%d", synced)
	}
}

// GET /api/vault/company-mcps/access returns Organization MCP access policies + available Teams/People.
func (api *StreamingAPI) handleCompanyMCPAccessList(w http.ResponseWriter, r *http.Request) {
	person := GetUserIDFromContext(r.Context())
	if IsLocalMode() {
		if conn, ok := companyKeysRemoteServerFor(person, ""); ok {
			status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodGet, "/api/vault/company-mcps/access", nil)
			if err != nil {
				writeUsersError(w, http.StatusBadGateway, "Your company server could not be reached.")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(status)
			_, _ = w.Write(data)
			return
		}
	}
	view, err := api.companyMCPAccessFor(r.Context(), person)
	if errors.Is(err, errGlobalAdmin) {
		writeUsersError(w, http.StatusForbidden, "Vault MCP access requires an administrator or Vault reader account.")
		return
	}
	if err != nil {
		writeUsersError(w, http.StatusServiceUnavailable, "Could not load MCP access: Vault isn't answering.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeUsersJSON(w, http.StatusOK, view)
}

// PUT /api/vault/company-mcps/{id}/access updates who can use a connected Organization MCP.
func (api *StreamingAPI) handleCompanyMCPAccessUpdate(w http.ResponseWriter, r *http.Request) {
	person := GetUserIDFromContext(r.Context())
	connectorID := strings.TrimSpace(mux.Vars(r)["id"])
	if connectorID == "" {
		writeUsersError(w, http.StatusBadRequest, "Connector ID is required.")
		return
	}
	var in companyMCPAccessUpdateRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in) != nil {
		writeUsersError(w, http.StatusBadRequest, "Invalid MCP access request.")
		return
	}
	if IsLocalMode() {
		if conn, ok := companyKeysRemoteServerFor(person, ""); ok {
			status, data, err := companyKeysRemoteDo(r.Context(), person, conn, http.MethodPut, "/api/vault/company-mcps/"+url.PathEscape(connectorID)+"/access", in)
			if err != nil {
				writeUsersError(w, http.StatusBadGateway, "Your company server could not be reached.")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(data)
			return
		}
	}
	item, err := api.saveCompanyMCPAccess(r.Context(), person, connectorID, in)
	if errors.Is(err, errGlobalAdmin) {
		writeUsersError(w, http.StatusForbidden, "Only a Vault administrator can change MCP access.")
		return
	}
	if err != nil {
		writeUsersError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeUsersJSON(w, http.StatusOK, item)
}
