package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

const externalMCPVaultPrefix = "vault."

const (
	externalMCPVaultListTimeout = 3 * time.Second
	externalMCPVaultCallTimeout = 90 * time.Second
)

// externalAllowsVaultMCP reports whether a Remote MCP caller may discover and
// invoke their authorized Org/Team Vault MCP tools over /api/external/v1/mcp (#8785).
// File-guarded, agent-bound, read-only, or disabled accounts are excluded.
func externalAllowsVaultMCP(claims *UserClaims) bool {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || IsLocalMode() {
		return false
	}
	if !activeMCPPerson(claims.UserID) {
		return false
	}
	if claims.AccessToken != nil {
		if personalMCPConnectionMode(claims) == "read_only" {
			return false
		}
		if claims.AccessToken.FileGuard != nil || claims.AccessToken.BoundAgentID != "" || claims.AccessToken.ProjectKind != "" {
			return false
		}
		if !claims.AccessToken.Allows("runs:execute") && !claims.AccessToken.Allows("crews:run") {
			return false
		}
	}
	return true
}

func externalVaultMCPToolName(alias, toolName string) string {
	return externalMCPVaultPrefix + alias + "." + toolName
}

func parseExternalVaultMCPToolName(target string) (alias, toolName string, ok bool) {
	if !strings.HasPrefix(target, externalMCPVaultPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(target, externalMCPVaultPrefix)
	alias, toolName, ok = strings.Cut(rest, ".")
	if !ok || strings.TrimSpace(alias) == "" || strings.TrimSpace(toolName) == "" {
		return "", "", false
	}
	return alias, toolName, true
}

// externalMCPAPISpecNeedsVault avoids calling mcp-gateway when get_api_spec only
// asks for non-vault AgentWorks tools.
func externalMCPAPISpecNeedsVault(args map[string]any) bool {
	raw, hasNames := args["names"]
	if !hasNames || raw == nil {
		return true
	}
	switch typed := raw.(type) {
	case string:
		return strings.HasPrefix(strings.TrimSpace(typed), externalMCPVaultPrefix)
	case []any:
		for _, item := range typed {
			if s, ok := item.(string); ok && strings.HasPrefix(strings.TrimSpace(s), externalMCPVaultPrefix) {
				return true
			}
		}
		return false
	case []string:
		for _, s := range typed {
			if strings.HasPrefix(strings.TrimSpace(s), externalMCPVaultPrefix) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// externalVaultMCPToolsFromRows converts the caller's live mcp-gateway runtime
// inventory into externalTool entries namespaced as vault.<alias>.<tool>.
func externalVaultMCPToolsFromRows(rows []vaultRuntimeServer) []externalTool {
	if len(rows) == 0 {
		return nil
	}
	out := make([]externalTool, 0, len(rows)*4)
	seen := map[string]bool{}
	for _, row := range rows {
		alias := vaultToolAlias(rows, row)
		if alias == "" || len(row.Tools) == 0 {
			continue
		}
		label := firstNonEmptyTrimmed(row.Label, row.Provider, alias)
		for _, t := range row.Tools {
			tName := strings.TrimSpace(t.Name)
			if tName == "" {
				continue
			}
			fullName := externalVaultMCPToolName(alias, tName)
			if seen[fullName] {
				continue
			}
			seen[fullName] = true
			schema := map[string]any{"type": "object", "properties": map[string]any{}}
			if len(t.InputSchema) > 0 {
				var parsed map[string]any
				if json.Unmarshal(t.InputSchema, &parsed) == nil && parsed != nil {
					if _, hasType := parsed["type"]; !hasType {
						parsed["type"] = "object"
					}
					schema = parsed
				}
			}
			desc := strings.TrimSpace(t.Description)
			if desc == "" {
				desc = fmt.Sprintf("Run %s via Vault (%s).", tName, label)
			} else {
				desc = fmt.Sprintf("[Vault · %s] %s", label, firstSentence(strings.SplitN(desc, "\n", 2)[0]))
			}
			out = append(out, externalTool{
				Name:        fullName,
				Description: desc,
				InputSchema: schema,
			})
		}
	}
	return out
}

// externalVaultMCPTools fetches the caller's live authorized Vault MCP tools.
// Failure or unconfigured Vault returns nil so core AgentWorks MCP stays healthy.
func externalVaultMCPTools(ctx context.Context, claims *UserClaims) []externalTool {
	if !externalAllowsVaultMCP(claims) || !vaultConfigured() {
		return nil
	}
	listCtx, cancel := context.WithTimeout(ctx, externalMCPVaultListTimeout)
	defer cancel()
	rows, err := vaultServersFor(listCtx, claims.UserID)
	if err != nil {
		logOnChangeEvery("ext_mcp_vault_list_err|"+claims.UserID, 0, "[EXTERNAL_MCP_VAULT] event=tools_list_failed person=%s reason=vault_unavailable", claims.UserID)
		return nil
	}
	tools := externalVaultMCPToolsFromRows(rows)
	if len(tools) > 0 {
		logOnChangeEvery("ext_mcp_vault_listed|"+claims.UserID, 0, "[EXTERNAL_MCP_VAULT] event=tools_listed person=%s connectors=%d tools=%d", claims.UserID, len(rows), len(tools))
	}
	return tools
}

// externalMCPVaultCall executes one authorized vault.<alias>.<tool> call via
// mcp-gateway's ordinary runtime MCP endpoint (/api/admin/runtime/mcp),
// re-verifying the caller's live authorization on every request.
func (api *StreamingAPI) externalMCPVaultCall(ctx context.Context, claims *UserClaims, target string, callArgs map[string]any) *mcp.CallToolResult {
	started := time.Now()
	alias, toolName, ok := parseExternalVaultMCPToolName(target)
	if !ok {
		return mcp.NewToolResultError("unknown_tool: invalid Vault tool name; discover tools with search_tools")
	}
	if !externalAllowsVaultMCP(claims) {
		person := ""
		if claims != nil {
			person = claims.UserID
		}
		if personalMCPConnectionMode(claims) == "read_only" {
			log.Printf("[EXTERNAL_MCP_CATCHUP] event=scope_refused viewer=%s tool=%s mode=read_only reason=read_only_connection", logUsernameForUserID(person), target)
			return mcp.NewToolResultError("read_only_connection: Strict Read-only connections allow zero writes or Vault MCP tool calls. Switch to Read & Act mode in Organization › MCP endpoint to use Vault tools.")
		}
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s alias=%s tool=%s outcome=refused reason=not_allowed ms=%d", person, alias, toolName, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("insufficient_scope: this connection may not call Vault MCP tools")
	}
	if !vaultConfigured() {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s alias=%s tool=%s outcome=refused reason=vault_not_configured ms=%d", claims.UserID, alias, toolName, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("vault_unavailable: Vault is not configured on this server")
	}
	listCtx, listCancel := context.WithTimeout(ctx, externalMCPVaultListTimeout)
	rows, err := vaultServersFor(listCtx, claims.UserID)
	listCancel()
	if err != nil {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s alias=%s tool=%s outcome=refused reason=vault_unavailable ms=%d", claims.UserID, alias, toolName, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("vault_unavailable: could not verify Vault tool access")
	}
	var connectorID, resolvedTool string
	for _, row := range rows {
		if vaultToolAlias(rows, row) != alias {
			continue
		}
		for _, t := range row.Tools {
			if strings.TrimSpace(t.Name) == toolName {
				connectorID = row.ID
				resolvedTool = strings.TrimSpace(t.Name)
				break
			}
		}
		if connectorID != "" {
			break
		}
	}
	if connectorID == "" || resolvedTool == "" {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s alias=%s tool=%s outcome=refused reason=not_authorized_or_not_found ms=%d", claims.UserID, alias, toolName, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("unknown_tool: \"" + target + "\" is not available to your account; refresh with search_tools")
	}
	gwTarget, secret, err := gatewayAdminServiceConfig()
	if err != nil {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s connector=%s alias=%s tool=%s outcome=refused reason=gateway_unconfigured ms=%d", claims.UserID, connectorID, alias, resolvedTool, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("vault_unavailable: Vault gateway unavailable")
	}
	gwURL := *gwTarget
	gwURL.Path = strings.TrimRight(gwURL.Path, "/") + "/api/admin/runtime/mcp"
	callCtx, cancel := context.WithTimeout(ctx, externalMCPVaultCallTimeout)
	defer cancel()
	httpClient := vaultServiceHTTPClient(externalMCPVaultCallTimeout)
	person := claims.UserID
	headers := map[string]string{
		"Authorization":         "Bearer " + secret,
		"X-CapLayer-Actor":      person,
		"X-Vault-Platform-User": "1",
		"X-Vault-Connector":     connectorID,
	}
	headerFunc := func(context.Context) map[string]string {
		if !activeMCPPerson(person) {
			return map[string]string{}
		}
		return headers
	}
	wire, err := transport.NewStreamableHTTP(gwURL.String(), transport.WithHTTPBasicClient(httpClient), transport.WithHTTPHeaderFunc(headerFunc))
	if err != nil {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s connector=%s alias=%s tool=%s outcome=refused reason=transport_init_failed ms=%d", person, connectorID, alias, resolvedTool, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("vault_unavailable: could not connect to Vault MCP")
	}
	cli := client.NewClient(wire)
	defer cli.Close()
	if err := cli.Start(callCtx); err != nil {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s connector=%s alias=%s tool=%s outcome=refused reason=transport_start_failed ms=%d", person, connectorID, alias, resolvedTool, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("vault_unavailable: Vault MCP unavailable")
	}
	if _, err := cli.Initialize(callCtx, mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: "2024-11-05",
		ClientInfo:      mcp.Implementation{Name: "agentworks-external-mcp-vault", Version: "1"},
	}}); err != nil {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s connector=%s alias=%s tool=%s outcome=refused reason=initialize_failed ms=%d", person, connectorID, alias, resolvedTool, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("vault_unavailable: Vault MCP initialization failed")
	}
	if !activeMCPPerson(person) {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s connector=%s alias=%s tool=%s outcome=refused reason=account_inactive ms=%d", person, connectorID, alias, resolvedTool, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("unauthorized: account access changed")
	}
	req := mcp.CallToolRequest{}
	req.Params.Name = resolvedTool
	req.Params.Arguments = callArgs
	result, err := cli.CallTool(callCtx, req)
	if err != nil {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s connector=%s alias=%s tool=%s outcome=refused reason=upstream_call_failed ms=%d", person, connectorID, alias, resolvedTool, time.Since(started).Milliseconds())
		return mcp.NewToolResultError("vault_call_failed: " + err.Error())
	}
	outcome := "ok"
	reason := ""
	if result != nil && result.IsError {
		outcome = "refused"
		reason = "upstream_tool_error"
	}
	if reason != "" {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s connector=%s alias=%s tool=%s outcome=%s reason=%s ms=%d", person, connectorID, alias, resolvedTool, outcome, reason, time.Since(started).Milliseconds())
	} else {
		log.Printf("[EXTERNAL_MCP_VAULT] event=tool_call person=%s connector=%s alias=%s tool=%s outcome=%s ms=%d", person, connectorID, alias, resolvedTool, outcome, time.Since(started).Milliseconds())
	}
	return result
}
