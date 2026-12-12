package apicontract

import "time"

// MCPConfigResponse is the response of POST /api/mcp-config and
// POST /api/mcp-config/discover.
type MCPConfigResponse struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Servers int    `json:"servers,omitempty"`
}

// ServerLogEntry is a single install/connection log entry for an MCP server.
type ServerLogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`
	Message   string    `json:"message"`
}

// ServerLogsResponse is the response of GET /api/mcp-config/logs.
type ServerLogsResponse struct {
	Logs map[string][]ServerLogEntry `json:"logs"`
}

// MCPConfigStatus is the response of GET /api/mcp-config/status.
type MCPConfigStatus struct {
	ConfigPath        string         `json:"config_path"`
	UserConfigPath    string         `json:"user_config_path"`
	BaseServers       int            `json:"base_servers"`
	BaseServerNames   []string       `json:"base_server_names"`
	UserServers       int            `json:"user_servers"`
	TotalServers      int            `json:"total_servers"`
	DiscoveredServers int            `json:"discovered_servers"`
	DiscoveryRunning  bool           `json:"discovery_running"`
	LastDiscovery     string         `json:"last_discovery"`
	CacheStats        map[string]any `json:"cache_stats"`
	MCPConfigLocked   bool           `json:"mcp_config_locked"`
}

// MCPConfigSchema is the root container reflected by cmd/schema-gen into
// agent_go/schemas/mcp-config.schema.json -> frontend/src/generated/mcp-config.ts.
type MCPConfigSchema struct {
	Response       MCPConfigResponse  `json:"response"`
	ServerLogEntry ServerLogEntry     `json:"server_log_entry"`
	ServerLogs     ServerLogsResponse `json:"server_logs"`
	Status         MCPConfigStatus    `json:"status"`
}
