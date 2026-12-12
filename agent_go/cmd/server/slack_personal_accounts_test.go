package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
)

// Personal Slack is the person's own Slack connection in a vault they OWN (owner, 2026-10-21: one store, Vault only). A
// Slack connection in a vault they are only a member of is not theirs and is never offered as their account.
func TestPersonalSlackIsTheConnectionInAVaultThePersonOwns(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("CAPLAYER_SERVICE_TOKEN", strings.Repeat("s", 32))
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/vaults" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"vaults": []any{
			map[string]any{"group": map[string]any{"ID": "v-own", "Name": personalVaultName}, "role": "owner", "connections": []any{
				map[string]any{"id": "c-own", "label": "My Slack account", "provider": "slack", "status": "active"},
				map[string]any{"id": "c-notion", "label": "Notion", "provider": "notion", "status": "active"}}},
			map[string]any{"group": map[string]any{"ID": "v-team", "Name": "Team"}, "role": "member", "connections": []any{
				map[string]any{"id": "c-other", "label": "Someone else's Slack", "provider": "slack", "status": "active"}}},
		}})
	}))
	defer gateway.Close()
	t.Setenv("CAPLAYER_SERVICE_URL", gateway.URL)
	api := &StreamingAPI{mcpConfigPath: filepath.Join("..", "..", "configs", "mcp_servers_clean.json"), logger: loggerv2.NewNoop()}
	r := httptest.NewRequest(http.MethodGet, "/api/integrations/slack/accounts", nil).WithContext(personContext("alice"))
	out, err := api.personalSlackAccounts(r, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Accounts) != 1 || out.Accounts[0].ID != "c-own" || !out.Accounts[0].Connected || !out.Accounts[0].Mine || out.Accounts[0].Label != "My Slack account" {
		t.Fatalf("accounts = %+v", out.Accounts)
	}
}

func TestPersonalSlackMultipleWorkspacesListedActiveFirstAndConnectCreatesSecond(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("CAPLAYER_SERVICE_TOKEN", strings.Repeat("s", 32))
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
	t.Setenv("PUBLIC_URL", "https://example.com")

	var mu sync.Mutex
	conns := []map[string]any{
		{"id": "c-1111aaaa", "label": "Acme Corp", "provider": "slack", "status": "active"},
	}
	createCount := 0
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/vaults":
			_ = json.NewEncoder(w).Encode(map[string]any{"vaults": []any{
				map[string]any{"group": map[string]any{"ID": "v-alice", "Name": personalVaultName}, "role": "owner", "connections": conns},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/vaults/v-alice":
			_ = json.NewEncoder(w).Encode(map[string]any{"role": "owner"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/vaults/v-alice/connectors":
			createCount++
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := "c-2222bbbb"
			if createCount > 1 {
				id = "c-3333cccc"
			}
			conns = append(conns, map[string]any{
				"id":       id,
				"label":    firstNonBlank(body["label"], body["Label"]),
				"provider": "slack",
				"status":   "authentication_required",
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/admin/connectors/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/admin/connectors/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID":                id,
				"VaultID":           "v-alice",
				"Provider":          "slack",
				"UpstreamURL":       "https://mcp.slack.com/mcp",
				"OAuthCredentialID": id,
				"OAuthServer":       "Slack",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	t.Setenv("CAPLAYER_SERVICE_URL", gateway.URL)

	api := &StreamingAPI{mcpConfigPath: filepath.Join("..", "..", "configs", "mcp_servers_clean.json"), logger: loggerv2.NewNoop()}

	// Reject incomplete OAuth credentials without creating a connector.
	reqBad := httptest.NewRequest(http.MethodPost, "https://example.com/api/integrations/slack/accounts", nil).WithContext(personContext("alice"))
	if _, err := api.personalSlackOperation(reqBad, "", map[string]any{"action": "connect", "client_id": "123.456"}); err == nil {
		t.Fatal("expected incomplete client_id/client_secret to be refused")
	}
	if createCount != 0 {
		t.Fatalf("createCount = %d after refused connect, want 0", createCount)
	}

	// Connecting a second workspace with its own app credentials creates a new Vault connector and starts OAuth with that client_id.
	req2 := httptest.NewRequest(http.MethodPost, "https://example.com/api/integrations/slack/accounts", nil).WithContext(personContext("alice"))
	res, err := api.personalSlackOperation(req2, "", map[string]any{
		"action":        "connect",
		"label":         "Northstar Labs",
		"client_id":     "9999999999.8888888888",
		"client_secret": "test-custom-secret",
	})
	if err != nil {
		t.Fatalf("second connect failed: %v", err)
	}
	m, ok := res.(map[string]any)
	if !ok || m["connection_id"] != "c-2222bbbb" {
		t.Fatalf("second connect result = %#v, want connection_id=c-2222bbbb", res)
	}
	authURL, _ := m["auth_url"].(string)
	if !strings.Contains(authURL, "client_id=9999999999.8888888888") {
		t.Fatalf("auth_url = %q, want custom client_id", authURL)
	}
	if createCount != 1 {
		t.Fatalf("createCount = %d, want 1", createCount)
	}

	// Re-clicking connect with no distinct label while a pending connector exists reuses the pending connector instead of piling up empty rows.
	reqRepeat := httptest.NewRequest(http.MethodPost, "https://example.com/api/integrations/slack/accounts", nil).WithContext(personContext("alice"))
	resRepeat, err := api.personalSlackOperation(reqRepeat, "", map[string]any{
		"action":        "connect",
		"client_id":     "9999999999.8888888888",
		"client_secret": "test-custom-secret",
	})
	if err != nil {
		t.Fatalf("repeat connect failed: %v", err)
	}
	if m2, _ := resRepeat.(map[string]any); m2["connection_id"] != "c-2222bbbb" || createCount != 1 {
		t.Fatalf("expected pending connector reuse, got res=%#v createCount=%d", resRepeat, createCount)
	}

	// Listing accounts returns both workspaces (active first) and includes redirect_uri for non-admin custom app setup.
	reqList := httptest.NewRequest(http.MethodGet, "https://example.com/api/integrations/slack/accounts", nil).WithContext(personContext("alice"))
	listed, err := api.personalSlackAccounts(reqList, "", "")
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if len(listed.Accounts) != 2 {
		t.Fatalf("listed accounts = %d, want 2 (%+v)", len(listed.Accounts), listed.Accounts)
	}
	if listed.Accounts[0].ID != "c-1111aaaa" || !listed.Accounts[0].Connected || listed.Accounts[1].ID != "c-2222bbbb" || listed.Accounts[1].Connected {
		t.Fatalf("unexpected account order/state: %+v", listed.Accounts)
	}
	if listed.RedirectURI != "https://example.com/api/oauth/callback" {
		t.Fatalf("redirect_uri = %q, want callback URL", listed.RedirectURI)
	}
}

func TestPersonalSlackOnePerProjectVaultSelectionAndSameVaultExclusion(t *testing.T) {
	ctx := context.Background()
	rememberVaultConnectionProvider("c-slack-a1", "slack")
	rememberVaultConnectionVault("c-slack-a1", "v-alice-multi")
	rememberVaultConnectionProvider("c-slack-a2", "slack")
	rememberVaultConnectionVault("c-slack-a2", "v-alice-multi")
	rememberVaultConnectionProvider("c-slack-b1", "slack")
	rememberVaultConnectionVault("c-slack-b1", "v-bob-multi")
	rememberVaultConnectionProvider("c-slack-b2", "slack")
	rememberVaultConnectionVault("c-slack-b2", "v-bob-multi")

	selected := []string{"vault_c-slack-a2"}
	if !vaultAppChosen(ctx, selected, "c-slack-a2") {
		t.Fatal("exact chosen Slack workspace must be admitted")
	}
	if vaultAppChosen(ctx, selected, "c-slack-a1") {
		t.Fatal("another Slack workspace in the same vault must NOT be admitted when a sibling workspace is selected")
	}
	if !vaultAppChosen(ctx, selected, "c-slack-b1") {
		t.Fatal("teammate's Slack in a different vault must still match via cross-person provider fallback")
	}

	// Cross-person fallback in actingVaultPicks maps to at most one Slack workspace.
	bobRows := []vaultRuntimeServer{
		{ID: "c-slack-b1", Provider: "slack", Label: "Bob WS 1"},
		{ID: "c-slack-b2", Provider: "slack", Label: "Bob WS 2"},
	}
	picks := actingVaultPicks(ctx, bobRows, selected)
	if len(picks) != 1 || picks[0] != "vault_c-slack-b1" {
		t.Fatalf("actingVaultPicks = %v, want single Slack [vault_c-slack-b1]", picks)
	}

	// addOwnChatAppsForPerson honors preferredPicks for Slack and never attaches two personal Slacks at once.
	t.Setenv("CAPLAYER_SERVICE_TOKEN", strings.Repeat("s", 32))
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/vaults" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"vaults": []any{
			map[string]any{"group": map[string]any{"ID": "v-alice-multi", "Name": personalVaultName}, "role": "owner", "connections": []any{
				map[string]any{"id": "c-slack-a1", "label": "WS 1", "provider": "slack", "status": "active"},
				map[string]any{"id": "c-slack-a2", "label": "WS 2", "provider": "slack", "status": "active"},
			}},
		}})
	}))
	defer gateway.Close()
	t.Setenv("CAPLAYER_SERVICE_URL", gateway.URL)

	ownRows := []vaultRuntimeServer{
		{ID: "c-slack-a1", Provider: "slack", Label: "WS 1"},
		{ID: "c-slack-a2", Provider: "slack", Label: "WS 2"},
	}
	_, _, chosenNames := addOwnChatAppsForPerson(ctx, "sess-1", "alice", "alice", nil, ownRows, nil, []string{"vault_c-slack-a2"})
	if !slices.Equal(chosenNames, []string{"vault_c-slack-a2"}) {
		t.Fatalf("addOwnChatAppsForPerson with preferredPick = %v, want [vault_c-slack-a2]", chosenNames)
	}
	_, _, defaultNames := addOwnChatAppsForPerson(ctx, "sess-2", "alice", "alice", nil, ownRows, nil)
	if len(defaultNames) != 1 {
		t.Fatalf("addOwnChatAppsForPerson without preferredPick = %v, want at most 1 Slack", defaultNames)
	}
}
