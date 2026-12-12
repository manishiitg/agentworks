package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestMCPConfigWireContractsMatch verifies that MCP Config and Server Logs
// server DTOs and handler responses stay 1:1 with pkg/apicontract.
func TestMCPConfigWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "MCPConfigResponse", reflect.TypeOf(MCPConfigResponse{}), "apicontract.MCPConfigResponse", reflect.TypeOf(apicontract.MCPConfigResponse{}))
	assertWireStructFieldParity(t, "ServerLogEntry", reflect.TypeOf(ServerLogEntry{}), "apicontract.ServerLogEntry", reflect.TypeOf(apicontract.ServerLogEntry{}))

	status := apicontract.MCPConfigStatus{
		ConfigPath:        "/etc/mcp/servers.json",
		UserConfigPath:    "/etc/mcp/servers_user.json",
		BaseServers:       2,
		BaseServerNames:   []string{"github", "slack"},
		UserServers:       1,
		TotalServers:      3,
		DiscoveredServers: 3,
		DiscoveryRunning:  false,
		LastDiscovery:     "2026-12-12T00:00:00Z",
		CacheStats: map[string]any{
			"total_entries":   3,
			"valid_entries":   3,
			"expired_entries": 0,
		},
		MCPConfigLocked: true,
	}
	rawStatus, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal MCPConfigStatus: %v", err)
	}
	var statusMap map[string]any
	if err := json.Unmarshal(rawStatus, &statusMap); err != nil {
		t.Fatalf("unmarshal MCPConfigStatus map: %v", err)
	}
	for _, key := range []string{
		"config_path",
		"user_config_path",
		"base_servers",
		"base_server_names",
		"user_servers",
		"total_servers",
		"discovered_servers",
		"discovery_running",
		"last_discovery",
		"cache_stats",
		"mcp_config_locked",
	} {
		if _, ok := statusMap[key]; !ok {
			t.Errorf("MCPConfigStatus JSON missing required key %q: %s", key, string(rawStatus))
		}
	}

	now := time.Date(2026, 12, 12, 6, 0, 0, 0, time.UTC)
	api := &StreamingAPI{
		serverLogs: map[string][]ServerLogEntry{
			"custom-mcp": {{Timestamp: now, Level: "info", Message: "connected"}},
		},
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/mcp-config/logs?server_name=custom-mcp", nil)
	api.handleGetServerLogs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("handleGetServerLogs status = %d, want 200", rec.Code)
	}
	var logsResp apicontract.ServerLogsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &logsResp); err != nil {
		t.Fatalf("unmarshal ServerLogsResponse: %v", err)
	}
	if len(logsResp.Logs["custom-mcp"]) != 1 || logsResp.Logs["custom-mcp"][0].Message != "connected" {
		t.Fatalf("unexpected ServerLogsResponse: %+v", logsResp)
	}
}
