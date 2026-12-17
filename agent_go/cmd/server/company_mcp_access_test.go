package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestCompanyMCPAccessTeamsAndPeopleSync(t *testing.T) {
	api := managedGlobalTestAPI(t)
	resetCompanyMCPAccessCacheForTest()
	t.Cleanup(resetCompanyMCPAccessCacheForTest)

	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"admin","email":"admin@example.com","admin":true,"can_create":true,"products":["work","mcp-gateway"]},
		{"id":"priya","username":"priya","email":"priya@example.com","can_create":true,"products":["work","mcp-gateway"]},
		{"id":"sam","username":"sam","email":"sam@example.com","can_create":true,"products":["work","mcp-gateway"]}
	]}`)

	if err := changeCompanyTeams(func(teams []companyTeam) ([]companyTeam, bool, error) {
		return append(teams, companyTeam{
			ID:      "cteam_eng",
			Name:    "Engineering",
			Members: []string{"priya"},
		}), true, nil
	}); err != nil {
		t.Fatalf("seed company team: %v", err)
	}

	var mu sync.Mutex
	platformID := "everyone-abc123"
	groups := map[string]gatewayAdminGroupSummary{
		platformID: {ID: platformID, Name: "Platform", BuiltIn: true},
	}
	groupMembers := map[string]map[string]bool{
		platformID: {"admin": true, "priya": true, "sam": true},
	}
	groupServers := map[string]map[string]bool{
		platformID: {"conn-pg": true},
	}
	groupReadOnly := map[string]map[string]bool{
		platformID: {},
	}
	gatewayUsers := map[string]bool{"admin": true}

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/admin/connectors":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connectors": []gatewayAdminConnectorSummary{
					{ID: "conn-pg", Label: "Postgres prod", Provider: "postgres"},
					{ID: "conn-personal", Label: "Personal Slack", Provider: "slack", VaultID: "vlt_priya"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/admin/users":
			users := make([]map[string]string, 0, len(gatewayUsers))
			for uid := range gatewayUsers {
				users = append(users, map[string]string{"ID": uid})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"users": users})
		case r.Method == http.MethodPost && r.URL.Path == "/api/admin/users":
			var in struct{ ID, Email string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			gatewayUsers[in.ID] = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": in.ID})
		case r.Method == http.MethodGet && r.URL.Path == "/api/admin/groups":
			list := make([]gatewayAdminGroupSummary, 0, len(groups))
			for _, g := range groups {
				list = append(list, g)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"groups": list})
		case r.Method == http.MethodPost && r.URL.Path == "/api/admin/groups":
			var in struct{ ID, Name, Description string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			groups[in.ID] = gatewayAdminGroupSummary{ID: in.ID, Name: in.Name}
			groupMembers[in.ID] = map[string]bool{}
			groupServers[in.ID] = map[string]bool{}
			groupReadOnly[in.ID] = map[string]bool{}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": in.ID})
		case strings.HasPrefix(r.URL.Path, "/api/admin/groups/") && strings.HasSuffix(r.URL.Path, "/members"):
			gid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/admin/groups/"), "/members")
			if r.Method == http.MethodGet {
				members := make([]string, 0, len(groupMembers[gid]))
				for uid := range groupMembers[gid] {
					members = append(members, uid)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"members": members})
				return
			}
			var in struct {
				UserID string `json:"user_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if !gatewayUsers[in.UserID] {
				http.Error(w, "unknown user", http.StatusBadRequest)
				return
			}
			if groupMembers[gid] == nil {
				groupMembers[gid] = map[string]bool{}
			}
			groupMembers[gid][in.UserID] = true
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "added"})
		case strings.HasPrefix(r.URL.Path, "/api/admin/groups/") && strings.Contains(r.URL.Path, "/members/"):
			rest := strings.TrimPrefix(r.URL.Path, "/api/admin/groups/")
			parts := strings.Split(rest, "/members/")
			delete(groupMembers[parts[0]], parts[1])
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(r.URL.Path, "/api/admin/groups/") && strings.HasSuffix(r.URL.Path, "/servers"):
			gid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/admin/groups/"), "/servers")
			if r.Method == http.MethodGet {
				servers := []string{}
				ro := []string{}
				for cid := range groupServers[gid] {
					servers = append(servers, cid)
					if groupReadOnly[gid][cid] {
						ro = append(ro, cid)
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"servers": servers, "read_only": ro})
				return
			}
			var in struct {
				ConnectorID string `json:"connector_id"`
				ReadOnly    *bool  `json:"read_only"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if groupServers[gid] == nil {
				groupServers[gid] = map[string]bool{}
				groupReadOnly[gid] = map[string]bool{}
			}
			groupServers[gid][in.ConnectorID] = true
			if in.ReadOnly != nil {
				groupReadOnly[gid][in.ConnectorID] = *in.ReadOnly
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "attached"})
		case strings.HasPrefix(r.URL.Path, "/api/admin/groups/") && strings.HasSuffix(r.URL.Path, "/access") && r.Method == http.MethodDelete:
			rest := strings.TrimPrefix(r.URL.Path, "/api/admin/groups/")
			parts := strings.Split(rest, "/servers/")
			cid := strings.TrimSuffix(parts[1], "/access")
			delete(groupServers[parts[0]], cid)
			delete(groupReadOnly[parts[0]], cid)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()

	t.Setenv("CAPLAYER_SERVICE_URL", gw.URL)
	t.Setenv("CAPLAYER_SERVICE_TOKEN", "service-test-private-token-at-least-32-characters")
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")

	ctx := context.Background()

	if err := api.storeManagedGlobalSecret(ctx, "SENTRY_AUTH_TOKEN", "example-sentry-token", false); err != nil {
		t.Fatalf("seed company key: %v", err)
	}

	// 1. Initial read reflects live Platform grant (Everyone) and excludes personal vault connector.
	view, err := api.companyMCPAccessFor(ctx, "admin")
	if err != nil {
		t.Fatalf("companyMCPAccessFor: %v", err)
	}
	if _, hasPersonal := view.Items["conn-personal"]; hasPersonal {
		t.Fatal("personal vault connector must not appear in organization MCP access")
	}
	if len(view.AvailableKeys) != 1 || view.AvailableKeys[0] != "SENTRY_AUTH_TOKEN" {
		t.Fatalf("unexpected AvailableKeys: %v", view.AvailableKeys)
	}
	pg, ok := view.Items["conn-pg"]
	if !ok || pg.Access != companyMCPAccessOrg || pg.AudienceLabel != "Everyone" {
		t.Fatalf("unexpected initial conn-pg access: %+v", pg)
	}

	// 2. Non-admin is refused.
	if _, err := api.saveCompanyMCPAccess(ctx, "priya", "conn-pg", companyMCPAccessUpdateRequest{Access: "organization"}); !errors.Is(err, errGlobalAdmin) {
		t.Fatalf("expected errGlobalAdmin for non-admin, got %v", err)
	}

	// 3. Scope conn-pg to Engineering team + sam (read-only) with a linked Vault key by connector label.
	updated, err := api.saveCompanyMCPAccess(ctx, "admin", "Postgres prod", companyMCPAccessUpdateRequest{
		Access:       companyMCPAccessScoped,
		AllowedTeams: []string{"Engineering"},
		AllowedUsers: []string{"sam@example.com"},
		ReadOnly:     true,
		LinkedKey:    "SENTRY_AUTH_TOKEN",
	})
	if err != nil {
		t.Fatalf("saveCompanyMCPAccess scoped: %v", err)
	}
	if updated.Access != companyMCPAccessScoped || !updated.ReadOnly || updated.LinkedKey != "SENTRY_AUTH_TOKEN" || len(updated.AllowedTeams) != 1 || len(updated.AllowedUsers) != 1 {
		t.Fatalf("unexpected scoped item: %+v", updated)
	}
	if got := linkedKeyForCompanyMCP("conn-pg"); got != "SENTRY_AUTH_TOKEN" {
		t.Fatalf("linkedKeyForCompanyMCP(conn-pg) = %q, want SENTRY_AUTH_TOKEN", got)
	}
	// Per-person org MCP audience check: Engineering member (priya) and explicit user (sam) allowed, admin (not in list) excluded.
	scopedApp := companyApp{Name: "Dropbox", Access: companyMCPAccessScoped, AllowedTeams: []string{"cteam_eng"}, AllowedUsers: []string{"sam"}}
	if !companyAppAllowedForPerson(scopedApp, "priya") || !companyAppAllowedForPerson(scopedApp, "sam") || companyAppAllowedForPerson(scopedApp, "admin") {
		t.Fatal("companyAppAllowedForPerson did not honor Engineering team + explicit user scope")
	}
	if !companyAppAllowedForPerson(companyApp{Name: "Dropbox"}, "admin") {
		t.Fatal("default organization-scoped app should allow everyone")
	}

	shadowID := companyMCPShadowGroupID("conn-pg")
	mu.Lock()
	if groupServers[platformID]["conn-pg"] {
		mu.Unlock()
		t.Fatal("Platform group should have been detached when scoped")
	}
	if !groupServers[shadowID]["conn-pg"] || !groupReadOnly[shadowID]["conn-pg"] {
		mu.Unlock()
		t.Fatal("shadow group should hold read-only grant for conn-pg")
	}
	if !groupMembers[shadowID]["priya"] || !groupMembers[shadowID]["sam"] || groupMembers[shadowID]["admin"] {
		mu.Unlock()
		t.Fatalf("unexpected shadow group members: %+v", groupMembers[shadowID])
	}
	mu.Unlock()

	// 4. Switch back to Everyone (full access).
	orgItem, err := api.saveCompanyMCPAccess(ctx, "admin", "conn-pg", companyMCPAccessUpdateRequest{
		Access:   companyMCPAccessOrg,
		ReadOnly: false,
	})
	if err != nil {
		t.Fatalf("saveCompanyMCPAccess organization: %v", err)
	}
	if orgItem.Access != companyMCPAccessOrg || orgItem.ReadOnly || orgItem.AudienceLabel != "Everyone" {
		t.Fatalf("unexpected org item: %+v", orgItem)
	}
	mu.Lock()
	if !groupServers[platformID]["conn-pg"] || groupReadOnly[platformID]["conn-pg"] || groupServers[shadowID]["conn-pg"] {
		mu.Unlock()
		t.Fatalf("expected Platform full grant and shadow detached")
	}
	mu.Unlock()
}
