package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/mcpagent/mcpcache"
	"github.com/manishiitg/mcpagent/mcpcache/openapi"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/mcpagent/executor"
	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/mark3labs/mcp-go/mcp"
)

type vaultRuntimeTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}
type vaultRuntimeServer struct {
	Name     string                 `json:"name"`
	ID       string                 `json:"id"`
	Label    string                 `json:"label"`
	Provider string                 `json:"provider"`
	Tools    []vaultRuntimeTool     `json:"tools"`
	Skills   []mcpclient.SkillEntry `json:"skills,omitempty"`
	// Own marks, in a company server's answer to the person's Mac, an app in the person's own Vault there.
	Own bool `json:"own,omitempty"`
}

func vaultServerName(id string) string { return "vault_" + id }

// governedVaultName is a Vault connection's name: this computer's own (vault_*) or, on the Mac, its server's (srv_*).
func governedVaultName(name string) bool {
	return strings.HasPrefix(name, "vault_") || strings.HasPrefix(name, serverVaultPrefix)
}

// The SDK pools live connections globally by server name. Binding the name to
// the delegation prevents reuse across users, sessions, or token lifetimes. It
// changes with the token, so it stays internal: agents see vaultToolAlias.
func vaultRuntimeName(public string, cfg mcpclient.MCPServerConfig) string {
	sum := sha256.Sum256([]byte(cfg.Headers["Authorization"]))
	return public + "__scope_" + hex.EncodeToString(sum[:16])
}
func vaultSelectionName(name string) string {
	public, suffix, ok := strings.Cut(name, "__scope_")
	if ok && governedVaultName(public) && len(suffix) == 32 {
		if _, err := hex.DecodeString(suffix); err == nil {
			return public
		}
	}
	return name
}

// vaultToolAlias is the name agents see for a Vault app: "notion", "notion_94acea49" when the person has two
// connections of it, "server_notion" for one of their server's apps on the Mac. It comes from the app and the person's
// inventory only, never from a credential, so it reads the same in every chat and vaultBridgeMatch can recompute it.
func vaultToolAlias(rows []vaultRuntimeServer, row vaultRuntimeServer) string {
	app := func(r vaultRuntimeServer) string {
		name := firstNonEmptyTrimmed(r.Provider, r.Label, r.ID)
		if strings.HasPrefix(r.Name, serverVaultPrefix) {
			name = "server_" + name
		}
		return mcpclient.ToolAlias(name)
	}
	alias := app(row)
	for _, other := range rows {
		if other.ID != row.ID && app(other) == alias {
			id := mcpclient.CleanToolNamePart(mcpclient.NormalizeToolName(strings.TrimPrefix(row.ID, "c-")))
			return mcpclient.ToolAlias(alias[:min(len(alias), 15)]) + "_" + id[:min(len(id), 8)]
		}
	}
	return alias
}

// vaultRowToolName is the real tool of one connection an agent's name means, in any spelling; empty when it has none.
func vaultRowToolName(rows []vaultRuntimeServer, row vaultRuntimeServer, tool string) (string, error) {
	names := make([]string, 0, len(row.Tools))
	for _, candidate := range row.Tools {
		names = append(names, candidate.Name)
	}
	real, options := mcpclient.MatchToolName(tool, vaultToolAlias(rows, row), names, true)
	if len(options) > 0 {
		return "", fmt.Errorf("%q could mean more than one tool: %s. Use one of these names.", tool, strings.Join(options, ", "))
	}
	return real, nil
}

// vaultRowMatchesServer reports whether an agent-supplied server identifier refers to row:
// exact vault_<id>, sanitized vault_<id>, the short tool alias (e.g. "slack"), or a
// provider-prefixed gateway connector prefix (e.g. "slack_c-35605...").
func vaultRowMatchesServer(rows []vaultRuntimeServer, row vaultRuntimeServer, server string) bool {
	selection := vaultSelectionName(server)
	name := row.Name
	if name == "" {
		name = vaultServerName(row.ID)
	}
	if selection == name || selection == openapi.SanitizePathSegment(name) {
		return true
	}
	key := mcpclient.NormalizeToolName(selection)
	if key == "" {
		return false
	}
	if key == mcpclient.NormalizeToolName(vaultToolAlias(rows, row)) {
		return true
	}
	if row.Provider != "" && row.ID != "" && key == mcpclient.NormalizeToolName(row.Provider+"_"+row.ID) {
		return true
	}
	return false
}

// vaultBridgeMatch finds the connection and real tool behind a server and tool name in these rows. server may be the
// short alias, the connection's name (with or without an old credential scope) or a route's sanitized form of it.
// Nothing matching returns empty names. Names only: the gateway still decides every call.
func vaultBridgeMatch(rows []vaultRuntimeServer, server, tool string) (string, string, error) {
	matchedServer, matchedTool := "", ""
	for _, row := range rows {
		name := row.Name
		if name == "" {
			name = vaultServerName(row.ID)
		}
		if !vaultRowMatchesServer(rows, row, server) {
			continue
		}
		real, err := vaultRowToolName(rows, row, tool)
		if err != nil {
			return "", "", err
		}
		if real == "" {
			continue
		}
		if matchedTool != "" {
			return "", "", errors.New("ambiguous Vault tool bridge path")
		}
		matchedServer, matchedTool = name, real
	}
	return matchedServer, matchedTool, nil
}

// vaultBridgeToolName is the one place a name an agent was given becomes a real connection and tool. It works from
// this caller's live inventory, so a short name means the same thing in every session, including one with no agent
// (a report, a saved script). A name it cannot place is returned as it came: discovery never grants a tool, and the
// gateway's normal denial and audit still handle it.
func (api *StreamingAPI) vaultBridgeToolName(ctx context.Context, session, server, tool string) (context.Context, string, string, error) {
	vaultPath := strings.HasPrefix(server, "vault_")
	legacyReportPath := !vaultPath && strings.HasPrefix(session, "report-run-")
	if session == "" && !vaultPath {
		return ctx, server, tool, nil
	}
	person := api.mcpSessionPerson(session)
	// The acting person's Vault in a Crew; a Goal's creator's (projectSecretsOwner).
	lender := person
	root := api.projectRootForSession(session)
	if root != "" && person != "" {
		lender = api.turnSecretsOwner(session, person, root)
	}
	project := serverCrewForPath(root)
	if project != "" {
		ctx = withCrewVaultScope(ctx, crewVaultID(project))
	}
	if strings.HasPrefix(server, serverVaultPrefix) {
		name, err := serverVaultBridgeToolName(ctx, lender, server, tool)
		return ctx, server, name, err
	}
	if legacyReportPath {
		// Preserve old report URLs such as Linear/list_issues after migration,
		// but a viewer's private connection always retains its own tool names.
		resolved, err := api.resolveGovernedMCP(ctx, lender, server)
		if err != nil {
			return ctx, server, "", err
		}
		if !strings.HasPrefix(resolved.Name, "vault_") {
			return ctx, server, tool, nil
		}
		server = resolved.Name
	}
	reader := crewVaultReader(ctx, lender)
	allRows, err := vaultServersFor(ctx, reader)
	if err != nil {
		if vaultPath || legacyReportPath {
			return ctx, server, "", err
		}
		return ctx, server, tool, nil // Not a Vault name; the resolver decides as usual.
	}
	rows := allRows
	if project != "" {
		picks := api.crewVaultServers(ctx, project, nil)
		rows = crewVaultAppRowsOnly(allRows, picks)
		if reader == lender && crewVaultHasMissingApp(rows, picks) {
			if _, mainOwner, ok := crewVaultCoOwnerFallbackReader(ctx, lender); ok {
				if fallbackAll, fallbackErr := vaultServersFor(ctx, mainOwner); fallbackErr == nil {
					fallbackRows := crewVaultAppRowsOnly(fallbackAll, picks)
					if len(fallbackRows) > len(rows) {
						log.Printf("[CREW_VAULT] session=%s project=%s vault=%s user=%s delegate=%s event=co_owner_bridge_lookup_fallback rows=%d", session, project, crewVaultID(project), lender, mainOwner, len(fallbackRows))
						reader = mainOwner
						rows = fallbackRows
					}
				}
			}
		}
	}
	matchRows := rows
	if project != "" && !isWorkflowWorkspaceRoot(root) {
		names := make([]string, 0, len(rows))
		for _, row := range rows {
			names = append(names, vaultServerName(row.ID))
		}
		var ownInventory []vaultRuntimeServer
		if reader == ownChatTurnPerson(session) {
			ownInventory = allRows
		}
		var preferredPicks []string
		if saved, _, err := projectAppSelection(ctx, root); err == nil {
			preferredPicks = saved
		}
		ctx, matchRows, _ = addOwnChatApps(ctx, session, reader, rows, ownInventory, names, preferredPicks)
	}
	ctx = context.WithValue(ctx, vaultInventoryKey{}, vaultInventory{person: reader, servers: matchRows})
	realServer, realTool, err := vaultBridgeMatch(matchRows, server, tool)
	if err != nil {
		return ctx, server, "", err
	}
	if realTool == "" && !vaultPath && !legacyReportPath {
		var remote []vaultRuntimeServer
		ctx, remote = api.withServerVaultInventory(ctx, lender, session)
		if realServer, realTool, err = vaultBridgeMatch(remote, server, tool); err != nil {
			return ctx, server, "", err
		}
	}
	if realTool == "" {
		return ctx, server, tool, nil
	}
	return ctx, realServer, realTool, nil
}
func mcpCaller(ctx context.Context) string {
	if user := GetUserFromContext(ctx); user != nil {
		return user.UserID
	}
	id, _ := ctx.Value(common.UserIDKey).(string)
	return strings.TrimSpace(id)
}

// Workflow children carry server-owned parent registrations rather than their
// own persisted browser session. Never infer an owner from a client-supplied ID.
func (api *StreamingAPI) mcpSessionPerson(session string) string {
	if person, isWatcher := api.watcherReadPerson(session); isWatcher {
		return person // a Watcher check's owner, while the check runs
	}
	if strings.HasPrefix(session, "report-run-") {
		// Report sessions have a server-owned lifetime and viewer identity, not
		// an event-store chat owner. Never fall back after the script has ended.
		if cached, exists := api.reportRunSessions.Load(session); exists {
			if scope, ok := cached.(reportRunScope); ok {
				return scope.userID
			}
		}
		return ""
	}
	if pin, ok, err := codeSessionPinFor(session); err == nil && ok {
		return pin.Person
	}
	if api.eventStore == nil {
		return ""
	}
	if person := api.eventStore.GetSessionOwner(session); person != "" {
		return person
	}
	if parent := mcpclient.GetSessionRegistry().HTTPSessionForMCPSession(session); parent != "" {
		return api.eventStore.GetSessionOwner(parent)
	}
	return ""
}
func activeMCPPerson(person string) bool {
	if person == "" {
		return false
	}
	access := userAccessForClaims(&UserClaims{UserID: person})
	return !access.Disabled && (!IsMultiUserMode() || access.Known)
}

// Only the host supplies the actor; never forward a browser JWT or identity header.
func vaultRuntimeRequest(ctx context.Context, person, path string) ([]byte, error) {
	status := 0
	defer logSlowVaultRequest(ctx, "runtime", time.Now(), &status)
	if !activeMCPPerson(person) {
		return nil, errors.New("active MCP user required")
	}
	headers := map[string]string{"X-Vault-Platform-User": "1"}
	if path == "/api/admin/runtime/builder/servers" {
		headers["X-Vault-Builder"] = "1"
	}
	if scope := crewVaultScope(ctx); scope != "" {
		headers["X-Vault-Crew-Vault"] = scope // only a server Crew's own runtime (crew_vault.go); the Vault service reads this exact name (mcp-gateway/internal/admin/runtime.go)
	}
	var data []byte
	var err error
	status, data, err = vaultServiceCall{Method: http.MethodGet, Path: path, Actor: person, Headers: headers, Timeout: 10 * time.Second, Limit: 4 * 1024 * 1024}.do(ctx)
	switch {
	case errors.Is(err, errVaultServiceNotConfigured):
		return nil, errors.New("Vault is not configured")
	case errors.Is(err, errVaultServiceUnavailable):
		return nil, errors.New("Vault unavailable")
	case status != 200:
		return nil, errors.New("Vault access unavailable")
	case errors.Is(err, errVaultResponseTooLarge):
		return nil, errors.New("Vault catalog exceeds limit")
	}
	return data, err
}

type vaultInventoryKey struct{}
type vaultInventory struct {
	person  string
	servers []vaultRuntimeServer
	err     error
}

// Metadata inventory is always scoped to the centrally verified caller. Never contains values.
type vaultAccessInventory struct {
	Servers []vaultRuntimeServer  `json:"servers"`
	Groups  []vaultAccessGroup    `json:"groups"`
	Secrets []vaultSecretMetadata `json:"secrets"`
	// Only the host's directory populates this; never deserialize gateway data.
	Users []vaultDirectoryUser `json:"-"`
}
type vaultSecretMetadata struct {
	Name string `json:"name"`
	// VaultID is set for a secret in someone's own vault; empty for a company secret.
	VaultID string `json:"vault_id,omitempty"`
}
type vaultAccessGroup struct {
	MemberCount int    `json:"member_count"`
	ProjectRoot string `json:"project_root,omitempty"`
	// Kind is "vault" for a person's own vault; empty for a company group (company_apps_vault_shared.go).
	Kind        string                `json:"kind,omitempty"`
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Servers     []vaultRuntimeServer  `json:"servers"`
	Secrets     []vaultSecretMetadata `json:"secrets"`
}

func vaultAccessFor(ctx context.Context, person string) (vaultAccessInventory, error) {
	out := vaultAccessInventory{Servers: []vaultRuntimeServer{}, Groups: []vaultAccessGroup{}, Secrets: []vaultSecretMetadata{}}
	path := "/api/admin/runtime/servers"
	if authority, builder := ctx.Value(vaultBuilderKey{}).(vaultBuilderAuthority); builder {
		if authority.Person != person || authority.Session == "" || authority.Session != executor.SessionIDFromContext(ctx) || !vaultBuilderAdministrator(person) {
			return out, errors.New("Vault administrator required")
		}
		path = "/api/admin/runtime/builder/servers"
	}
	if !vaultConfigured() {
		// No Vault: nothing is shared through it, and that is not an error.
		return out, nil
	}
	data, err := vaultRuntimeRequest(ctx, person, path)
	if err != nil {
		return out, err
	}
	if err = json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	// Only the authorized Vault builder receives the platform directory.
	// Discard any upstream user list for ordinary product inventories.
	out.Users = nil
	if path == "/api/admin/runtime/builder/servers" {
		out.Users, err = vaultDirectoryUsers(&UserClaims{UserID: person})
		if err != nil {
			return out, errors.New("user directory unavailable")
		}
	}
	for i := range out.Servers {
		out.Servers[i].Name = vaultServerName(out.Servers[i].ID)
		rememberVaultConnectionProvider(out.Servers[i].ID, out.Servers[i].Provider)
	}
	for i := range out.Groups {
		for j := range out.Groups[i].Servers {
			out.Groups[i].Servers[j].Name = vaultServerName(out.Groups[i].Servers[j].ID)
			rememberVaultConnectionProvider(out.Groups[i].Servers[j].ID, out.Groups[i].Servers[j].Provider)
		}
	}
	return out, nil
}

func vaultServersFor(ctx context.Context, person string) ([]vaultRuntimeServer, error) {
	if cached, ok := ctx.Value(vaultInventoryKey{}).(vaultInventory); ok && cached.person == person {
		return cached.servers, cached.err
	}
	out, err := vaultAccessFor(ctx, person)
	return out.Servers, err
}
func (api *StreamingAPI) handleMyVaultServers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor := mcpCaller(r.Context())
	owner := actor
	root := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
	if root != "" {
		_, roots, err := authorizeWorkflowContextPathsWithReadRoots(r.Context(), []string{root})
		if err != nil || len(roots) != 1 {
			writeUsersError(w, 403, "project unavailable")
			return
		}
		root = roots[0]
		if crew, ok := resolveCrewPath(r.Context(), actor, root); ok && crewCollaboratorRestricted(crewProjectIDForWorkspace(crew.Root), actor) {
			logCollaboratorViewRefusal(crewProjectIDForWorkspace(crew.Root), "", actor, "mcps", "not_maintainer")
			writeUsersError(w, 403, "project unavailable")
			return
		}
		owner = api.projectSecretsOwner(actor, root)
	}
	access, err := vaultAccessFor(r.Context(), owner)
	if err != nil {
		writeUsersError(w, 503, err.Error())
		return
	}
	rows := []map[string]any{}
	seen := map[string]bool{}
	picks := map[string]bool{}
	if root != "" {
		if selected, _, e := projectAppSelection(r.Context(), root); e == nil {
			for _, name := range selected {
				picks[name] = true
			}
		}
	}
	// from is where each connection comes from (the Vault group or the person's own vault), shown only to tell apart
	// two connections with the same name (a company "Notion" and a personal "Notion" are two different accounts).
	from := map[string]string{}
	for _, g := range access.Groups {
		for _, s := range g.Servers {
			if _, ok := from[s.ID]; !ok && strings.TrimSpace(g.Name) != "" {
				from[s.ID] = g.Name
			}
		}
	}
	isAdmin := vaultAdminActive(actor)
	canManageRole := activeMCPPerson(actor) && workflowAccessForClaims(&UserClaims{UserID: actor}) != WorkflowAccessRead
	ownedConnections := map[string]bool{}
	var actorVaults personalVaultList
	var actorVaultsErr error
	haveActorVaults := false
	if !isAdmin && canManageRole && (len(access.Servers) > 0 || actor == owner) {
		actorVaults, actorVaultsErr = allVaultsForPerson(r.Context(), actor)
		haveActorVaults = true
		if actorVaultsErr == nil {
			for _, v := range actorVaults.Vaults {
				if v.Role != "owner" {
					continue
				}
				for _, c := range v.Connections {
					ownedConnections[c.ID] = true
				}
			}
		}
	}
	for _, s := range access.Servers {
		if seen[s.ID] || actor != owner && len(picks) > 0 && !picks[vaultServerName(s.ID)] {
			continue
		}
		rows = append(rows, map[string]any{"id": s.ID, "label": s.Label, "provider": s.Provider, "tools": s.Tools, "status": "active", "can_manage": isAdmin || (canManageRole && ownedConnections[s.ID])})
		seen[s.ID] = true
	}

	var own personalVaultList
	var ownErr error
	if haveActorVaults && actor == owner {
		own, ownErr = actorVaults, actorVaultsErr
	} else {
		own, ownErr = personalVaults(r.Context(), owner)
	}
	if ownErr == nil {
		for _, v := range own.Vaults {
			if v.Role != "owner" || isCrewVaultGroup(v.Group.ProjectRoot) {
				continue
			}
			for _, s := range v.Connections {
				if seen[s.ID] || actor != owner && !picks[vaultServerName(s.ID)] {
					continue
				}
				rows = append(rows, map[string]any{"id": s.ID, "label": s.Label, "provider": s.Provider, "tools": []any{}, "status": s.Status, "can_manage": actor == owner})
				seen[s.ID] = true
				if _, ok := from[s.ID]; !ok && strings.TrimSpace(v.Group.Name) != "" {
					from[s.ID] = v.Group.Name
				}
			}
		}
	}
	labelSameNameVaultRows(rows, from, actor == owner)
	writeUsersJSON(w, 200, map[string]any{"servers": rows, "can_connect": personVaultActive(actor)})
}

// labelSameNameVaultRows tells apart two connections with the same name by where each comes from ("Shared through
// <group>" or "Personal account"). Only the owner of these connections gets the label: a teammate viewing the owner's
// Crew must not learn the names of Vault groups they are not in, nor which row is the owner's personal account.
func labelSameNameVaultRows(rows []map[string]any, from map[string]string, isOwner bool) {
	if !isOwner {
		return
	}
	labels := map[string]int{}
	for _, row := range rows {
		label, _ := row["label"].(string)
		labels[strings.ToLower(strings.TrimSpace(label))]++
	}
	for _, row := range rows {
		label, _ := row["label"].(string)
		id, _ := row["id"].(string)
		if labels[strings.ToLower(strings.TrimSpace(label))] < 2 {
			continue
		}
		switch group := from[id]; group {
		case "":
		case personalVaultName:
			row["detail"] = "Personal account"
		default:
			row["detail"] = "Shared through " + group
		}
	}
}

type vaultDelegation struct {
	Purpose        string `json:"purpose,omitempty"`
	Session        string `json:"session,omitempty"`
	CrewVault      string `json:"crew_vault,omitempty"`
	OwnApp         bool   `json:"own_app,omitempty"`
	Person         string `json:"person"`
	Connector      string `json:"connector"`
	Expires        int64  `json:"expires"`
	FunctionCallID string `json:"function_call_id,omitempty"`
	Actor          string `json:"actor,omitempty"`
	RequestedBy    string `json:"requested_by,omitempty"`
	ApprovedBy     string `json:"approved_by,omitempty"`
}

func signVaultDelegation(secret string, in vaultDelegation) string {
	data, _ := json.Marshal(in)
	body := base64.RawURLEncoding.EncodeToString(data)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("vault-runtime-v1\x00" + body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func verifyVaultDelegation(secret, token string) (vaultDelegation, error) {
	var out vaultDelegation
	body, sig, ok := strings.Cut(token, ".")
	if !ok || len(token) > 4096 {
		return out, errors.New("invalid delegation")
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return out, err
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("vault-runtime-v1\x00" + body))
	if !hmac.Equal(got, mac.Sum(nil)) {
		return out, errors.New("invalid delegation")
	}
	data, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || json.Unmarshal(data, &out) != nil || out.Person == "" || out.Connector == "" || out.Expires <= time.Now().Unix() {
		return out, errors.New("expired or invalid delegation")
	}
	return out, nil
}

// vaultDelegationExpiry aligns expiry to the hour so vaultRuntimeName keeps a
// stable pool key within each hour while guaranteeing at least minTTL remaining
// even when minted near the top of the hour (:59:59).
func vaultDelegationExpiry(now time.Time, minTTL time.Duration) int64 {
	return now.Truncate(time.Hour).Add(minTTL + time.Hour).Unix()
}

func (api *StreamingAPI) vaultServerConfig(person, connector string) (mcpclient.MCPServerConfig, error) {
	return api.vaultServerConfigForCrewVault(person, connector, "")
}

func (api *StreamingAPI) vaultServerConfigForCrewVault(person, connector, crewVault string) (mcpclient.MCPServerConfig, error) {
	_, secret, err := gatewayAdminServiceConfig()
	if err != nil {
		return mcpclient.MCPServerConfig{}, err
	}
	// Credential permits only this user's existing permissions for this connector.
	// The gateway service secret and upstream token never reach the agent.
	token := signVaultDelegation(secret, vaultDelegation{Person: person, Connector: connector, CrewVault: crewVault, Expires: vaultDelegationExpiry(time.Now(), 23*time.Hour)})
	// The MCP SDK connects from this Go process, not the workspace container.
	// Shell-facing host.docker.internal URLs cannot be used for this connection.
	return mcpclient.MCPServerConfig{URL: api.GetAPIURL() + "/internal/vault/mcp", Protocol: mcpclient.ProtocolHTTP, Headers: map[string]string{"Authorization": "Bearer " + token}}, nil
}

const ownAppBlockedTurnError = "personal Vault apps are only available on your own chat turns, schedules, Watchers, and own-agent messages"

func (api *StreamingAPI) handleVaultRuntimeMCP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	target, secret, err := gatewayAdminServiceConfig()
	if err != nil {
		http.Error(w, "Vault unavailable", 503)
		return
	}
	in, err := verifyVaultDelegation(secret, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if err != nil || r.Header.Get("Origin") != "" || !activeMCPPerson(in.Person) {
		http.Error(w, "unauthorized", 401)
		return
	}
	if in.OwnApp {
		if in.Session == "" || ownChatTurnPerson(in.Session) != in.Person {
			log.Printf("[VAULT_RUNTIME] session=%s person=%s connector=%s event=refused reason=own_app_non_typed_turn", in.Session, in.Person, in.Connector)
			http.Error(w, ownAppBlockedTurnError, http.StatusForbidden)
			return
		}
	}
	if in.Session != "" {
		root := api.projectRootForSession(in.Session)
		if root != "" && !in.OwnApp {
			if project := serverCrewForPath(root); project != "" {
				expectedVault := crewVaultID(project)
				if in.CrewVault != expectedVault {
					log.Printf("[VAULT_RUNTIME] session=%s person=%s connector=%s project=%s got_vault=%s want_vault=%s event=refused reason=crew_vault_mismatch", in.Session, in.Person, in.Connector, project, in.CrewVault, expectedVault)
					http.Error(w, "this Vault connection is not selected for the project", 403)
					return
				}
				contents, err := api.readCrewVault(r.Context(), project)
				if err != nil {
					log.Printf("[VAULT_RUNTIME] session=%s person=%s connector=%s project=%s vault=%s event=refused reason=crew_vault_unavailable err=%v", in.Session, in.Person, in.Connector, project, expectedVault, err)
					http.Error(w, "project connection selection unavailable", 403)
					return
				}
				inVault := false
				for _, app := range contents.Apps {
					if app.ID == in.Connector {
						inVault = true
						break
					}
				}
				if !inVault {
					log.Printf("[VAULT_RUNTIME] session=%s person=%s connector=%s project=%s vault=%s event=refused reason=not_in_crew_vault", in.Session, in.Person, in.Connector, project, expectedVault)
					http.Error(w, "this Vault connection is not selected for the project", 403)
					return
				}
			} else {
				selected, chosenOnly, err := projectAppSelection(r.Context(), root)
				if err != nil {
					log.Printf("[VAULT_RUNTIME] session=%s person=%s connector=%s root=%s event=refused reason=selection_unavailable", in.Session, in.Person, in.Connector, root)
					http.Error(w, "project connection selection unavailable", 403)
					return
				}
				if !projectVaultAppInUse(r.Context(), selected, chosenOnly, in.Connector) {
					log.Printf("[VAULT_RUNTIME] session=%s person=%s connector=%s root=%s event=refused reason=not_selected", in.Session, in.Person, in.Connector, root)
					http.Error(w, "this Vault connection is not selected for the project", 403)
					return
				}
			}
		}

		// The session's own person, the creator of its Goal lending that Goal's Vault MCPs (projectSecretsOwner),
		// or a server Crew's main owner delegating its own Crew vault to an active User (or unsynced co-owner).
		owner := api.mcpSessionPerson(in.Session)
		if owner != in.Person {
			if owner == "" || root == "" {
				log.Printf("[VAULT_RUNTIME] session=%s token_person=%s session_owner=%s connector=%s crew_vault=%s event=refused reason=session_ownership_changed", in.Session, in.Person, owner, in.Connector, in.CrewVault)
				http.Error(w, "session ownership changed", 403)
				return
			}
			if api.isCrewVaultDelegationAllowed(owner, root, in) {
				log.Printf("[VAULT_RUNTIME] session=%s project=%s vault=%s session_owner=%s delegate_person=%s connector=%s event=crew_vault_delegated", in.Session, serverCrewForPath(root), in.CrewVault, owner, in.Person, in.Connector)
			} else {
				if api.turnSecretsOwner(in.Session, owner, root) != in.Person {
					log.Printf("[VAULT_RUNTIME] session=%s token_person=%s session_owner=%s connector=%s crew_vault=%s event=refused reason=session_ownership_changed", in.Session, in.Person, owner, in.Connector, in.CrewVault)
					http.Error(w, "session ownership changed", 403)
					return
				}
				// Every lent Vault call passes here, so the personal-Slack rule lives here once.
				if refusal := api.lentVaultSlackRefusal(r, in, owner, root); refusal != "" {
					http.Error(w, refusal, 403)
					return
				}
			}
		}
	}
	runtimePath := "/api/admin/runtime/mcp"
	if in.Purpose != "" {
		if in.Purpose != "vault-builder" || in.Session == "" || !vaultBuilderAdministrator(in.Person) {
			http.Error(w, "Vault builder administrator required", 403)
			return
		}
		runtimePath = "/api/admin/runtime/builder/mcp"
	}
	if in.FunctionCallID != "" || in.Actor != "" || in.RequestedBy != "" {
		attr := functionRunAttribution{
			CallID:      in.FunctionCallID,
			ProjectID:   crewProjectIDForVault(in.CrewVault),
			Actor:       in.Actor,
			RequestedBy: in.RequestedBy,
			ApprovedBy:  in.ApprovedBy,
		}
		if cur, ok := functionSessionAttribution(in.Session); ok && cur.Function != "" {
			attr.Function = cur.Function
			if attr.ProjectID == "" {
				attr.ProjectID = cur.ProjectID
			}
		}
		logFunctionOutwardAction(in.Session, "vault_mcp", in.Connector, &attr)
	} else if in.Session != "" {
		logFunctionOutwardAction(in.Session, "vault_mcp", in.Connector, nil)
	}
	vaultGatewayMCPProxy(target, secret, runtimePath, in).ServeHTTP(w, r)
}

// isCrewVaultDelegationAllowed reports whether a server Crew's active Vault custodian
// (main owner, else co-owner, else Org admin) may serve as the Vault reader for
// sessionOwner's call to that Crew's own Crew vault (an active User of the project,
// an active co-owner before gateway vault-owner sync completes, or a Space turn/function
// executing under a disabled/removed main owner's workspace identity). Personal apps
// (OwnApp) are never delegated.
func (api *StreamingAPI) isCrewVaultDelegationAllowed(sessionOwner, root string, in vaultDelegation) bool {
	if in.OwnApp || in.CrewVault == "" || strings.TrimSpace(sessionOwner) == "" {
		return false
	}
	project := serverCrewForPath(root)
	if project == "" || in.CrewVault != crewVaultID(project) {
		return false
	}
	custodian, _ := crewVaultActiveCustodian(project)
	if custodian == "" || in.Person != custodian {
		return false
	}
	crewRoot := crewProjectRootByID(project)
	if crewRoot == "" {
		return false
	}
	if crewIsProjectUser(crewRoot, sessionOwner) || crewIsCoOwnerOnly(crewRoot, sessionOwner) {
		return true
	}
	mainOwner := ownerOfCrewProjectID(project)
	return mainOwner != "" && sanitizeUserIDForPath(sessionOwner) == sanitizeUserIDForPath(mainOwner) && !activeMCPPerson(mainOwner)
}

// markResolvedVaultOwnApp tags a bridge-resolved personal Vault app with OwnApp=true (and clears CrewVault)
// so /internal/vault/mcp enforces the per-turn owner-origin gate.
func markResolvedVaultOwnApp(resolved *executor.ResolvedMCPServer) error {
	if resolved == nil || !strings.HasPrefix(vaultSelectionName(resolved.Name), "vault_") {
		return nil
	}
	_, secret, err := gatewayAdminServiceConfig()
	if err != nil {
		return err
	}
	rawToken := strings.TrimPrefix(resolved.Config.Headers["Authorization"], "Bearer ")
	in, err := verifyVaultDelegation(secret, rawToken)
	if err != nil {
		return err
	}
	in.OwnApp = true
	in.CrewVault = ""
	headers := make(map[string]string, len(resolved.Config.Headers))
	for k, v := range resolved.Config.Headers {
		headers[k] = v
	}
	headers["Authorization"] = "Bearer " + signVaultDelegation(secret, in)
	resolved.Config.Headers = headers
	resolved.Name = vaultRuntimeName(vaultSelectionName(resolved.Name), resolved.Config)
	return nil
}

// resolveCrewOwnAppMCP resolves a server Crew bridge call targeting one of person's own personal Vault apps.
// It handles both /tools/mcp (where vaultBridgeToolName may have populated ownChatAppsFrom) and /api/mcp/execute
// or alias/sanitized/provider-prefixed server names ("slack", "slack_c-...", "vault_c_..."). Active project-vault
// apps of the same provider still take precedence over personal apps. When the requested server is one of person's
// personal Vault apps but this turn is blocked from personal apps (teammate ask, bot, webhook), it returns an
// explicit refusal instead of falling through to the misleading "is not in your vault" error.
func (api *StreamingAPI) resolveCrewOwnAppMCP(ctx context.Context, sessionID, project, person, server string) (*executor.ResolvedMCPServer, bool, error) {
	person = strings.TrimSpace(person)
	server = strings.TrimSpace(server)
	if person == "" || server == "" || strings.HasPrefix(vaultSelectionName(server), serverVaultPrefix) {
		return nil, false, nil
	}

	own := ownChatAppsFrom(ctx)
	ownIDs := own.ids
	ownPerson := own.person
	var allRows []vaultRuntimeServer
	var crewRows []vaultRuntimeServer

	if len(ownIDs) > 0 && ownPerson == person {
		if inv, ok := ctx.Value(vaultInventoryKey{}).(vaultInventory); ok && inv.err == nil && len(inv.servers) > 0 {
			for _, row := range inv.servers {
				if ownIDs[row.ID] {
					allRows = append(allRows, row)
				} else {
					crewRows = append(crewRows, row)
				}
			}
		}
	}
	if len(ownIDs) == 0 || ownPerson != person {
		ownPerson = person
		ownIDs = personalVaultAppIDs(ctx, person)
		if len(ownIDs) == 0 {
			return nil, false, nil
		}
	}
	if len(allRows) == 0 {
		// Read live inventory (bypassing any empty vaultInventoryKey cached on a blocked turn) so we can
		// distinguish "personal app blocked on this turn" from "not in your vault", and also support
		// /api/mcp/execute calls that never ran vaultBridgeToolName.
		access, err := vaultAccessFor(withCrewVaultScope(ctx, crewVaultID(project)), person)
		if err != nil {
			return nil, false, nil
		}
		picks := api.crewVaultServers(ctx, project, nil)
		crewRows = crewVaultAppRowsOnly(access.Servers, picks)
		for _, row := range access.Servers {
			if ownIDs[row.ID] {
				allRows = append(allRows, row)
			}
		}
	}
	if len(allRows) == 0 {
		return nil, false, nil
	}

	// If an active Crew vault app already matches the requested server or provider, the project app wins.
	projectProviders := map[string]bool{}
	for _, row := range crewRows {
		if vaultRowMatchesServer(crewRows, row, server) {
			return nil, false, nil
		}
		if row.Provider != "" {
			projectProviders[strings.ToLower(row.Provider)] = true
		}
	}

	var matched []vaultRuntimeServer
	for _, row := range allRows {
		if projectProviders[strings.ToLower(row.Provider)] {
			continue
		}
		if vaultRowMatchesServer(allRows, row, server) || strings.EqualFold(server, row.Label) || strings.EqualFold(server, row.Provider) {
			matched = append(matched, row)
		}
	}
	if len(matched) == 0 {
		return nil, false, nil
	}
	if len(matched) > 1 {
		options := make([]string, 0, len(matched))
		for _, row := range matched {
			options = append(options, vaultToolAlias(allRows, row))
		}
		return nil, true, fmt.Errorf("%q could mean more than one connected app: %s. Use one of these names.", server, strings.Join(options, ", "))
	}

	v := matched[0]
	if ownChatTurnPerson(sessionID) != person {
		log.Printf("[VAULT_RUNTIME] session=%s project=%s person=%s connector=%s event=refused reason=own_app_blocked_on_turn", sessionID, project, person, v.ID)
		return nil, true, errors.New(ownAppBlockedTurnError)
	}
	ownCtx := context.WithValue(withCrewVaultScope(ctx, ""), vaultInventoryKey{}, vaultInventory{person: person, servers: allRows})
	resolved, err := api.resolveGovernedMCP(ownCtx, person, vaultServerName(v.ID))
	if err != nil {
		return nil, true, err
	}
	if err := markResolvedVaultOwnApp(resolved); err != nil {
		return nil, true, err
	}
	log.Printf("[VAULT_RUNTIME] session=%s project=%s person=%s connector=%s event=own_app_resolved", sessionID, project, person, v.ID)
	return resolved, true, nil
}

// vaultGatewayMCPProxy forwards one MCP request to the gateway as in.Person for in.Connector. Callers check who may
// send it first; the gateway then checks that person's current grants and argument rules on every call.
func vaultGatewayMCPProxy(target *url.URL, secret, runtimePath string, in vaultDelegation) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{Transport: capLayerTransport, Rewrite: func(pr *httputil.ProxyRequest) {
		r := pr.In
		pr.SetURL(target)
		pr.Out.URL.Path = strings.TrimRight(target.Path, "/") + runtimePath
		pr.Out.URL.RawPath = ""
		pr.Out.URL.RawQuery = ""
		headers := make(http.Header)
		copyMCPProtocolHeaders(headers, r.Header)
		headers.Set("Authorization", "Bearer "+secret)
		headers.Set("X-CapLayer-Actor", in.Person)
		headers.Set("X-Vault-Platform-User", "1")
		headers.Set("X-Vault-Connector", in.Connector)
		if in.CrewVault != "" {
			headers.Set("X-Vault-Crew-Vault", in.CrewVault)
		}
		if in.Purpose == "vault-builder" {
			headers.Set("X-Vault-Builder", "1")
		}
		pr.Out.Header = headers
	}, ModifyResponse: func(resp *http.Response) error {
		resp.Header.Del("Set-Cookie")
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return errors.New("unexpected redirect")
		}
		return nil
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { http.Error(w, "Vault unavailable", 502) }}
}

// resolveGovernedMCP maps a selected name to the user's private connection or
// an authorized Vault connector. The global catalog is discovery metadata only.
func (api *StreamingAPI) resolveGovernedMCP(ctx context.Context, person, server string) (*executor.ResolvedMCPServer, error) {
	if !activeMCPPerson(person) {
		return nil, errors.New("active MCP user required")
	}
	if strings.HasPrefix(vaultSelectionName(server), serverVaultPrefix) {
		return api.resolveServerVaultMCP(ctx, person, vaultSelectionName(server), "")
	}
	authority, builder, err := api.vaultBuilderAuthority(ctx, person)
	if err != nil {
		return nil, err
	}
	rows, err := vaultServersFor(ctx, person)
	if err != nil {
		return nil, err
	}
	matches := []vaultRuntimeServer{}
	for _, v := range rows {
		// Generated bridge paths normalize hyphens to underscores. Compare the
		// forward-normalized live ID, never guess an ID by replacing underscores.
		if vaultRowMatchesServer(rows, v, server) || strings.EqualFold(server, v.Label) || strings.EqualFold(server, v.Provider) {
			matches = append(matches, v)
		}
	}
	if len(matches) > 1 {
		options := make([]string, 0, len(matches))
		for _, v := range matches {
			options = append(options, vaultToolAlias(rows, v))
		}
		return nil, fmt.Errorf("%q could mean more than one connected app: %s. Use one of these names.", server, strings.Join(options, ", "))
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("%q is not in your vault. Connect it in Vault (My accounts), or ask someone to put theirs in a shared vault you are in", server)
	}
	v := matches[0]
	cfg, err := api.vaultServerConfigForCrewVault(person, v.ID, crewVaultScope(ctx))
	if err != nil {
		return nil, err
	}
	cfg.ToolAlias = vaultToolAlias(rows, v)
	if builder {
		_, secret, err := gatewayAdminServiceConfig()
		if err != nil {
			return nil, err
		}
		cfg.Headers["Authorization"] = "Bearer " + signVaultDelegation(secret, vaultDelegation{Person: person, Connector: v.ID, Session: authority.Session, Purpose: "vault-builder", Expires: vaultDelegationExpiry(time.Now(), time.Hour)})
	}
	name := vaultRuntimeName(vaultServerName(v.ID), cfg)
	return &executor.ResolvedMCPServer{Name: name, Config: cfg, ConnectionSessionID: name}, nil
}

// bindResolvedVaultSession stamps sessionID onto a bridge-resolved Vault or
// server-Vault delegation so /internal/vault/mcp and /internal/server-vault/mcp
// enforce live project selection, session ownership, and lent-Slack rules, and
// scopes the pooled connection to sessionID so CloseSession reclaims it.
func (api *StreamingAPI) bindResolvedVaultSession(resolved *executor.ResolvedMCPServer, sessionID string) error {
	if resolved == nil || sessionID == "" {
		return nil
	}
	baseName := vaultSelectionName(resolved.Name)
	switch {
	case strings.HasPrefix(baseName, "vault_"):
		_, secret, err := gatewayAdminServiceConfig()
		if err != nil {
			return err
		}
		rawToken := strings.TrimPrefix(resolved.Config.Headers["Authorization"], "Bearer ")
		in, err := verifyVaultDelegation(secret, rawToken)
		if err != nil {
			return err
		}
		if in.Purpose != "vault-builder" && in.Session == "" {
			in.Session = sessionID
			if attr, ok := functionSessionAttribution(sessionID); ok {
				in.FunctionCallID = attr.CallID
				in.Actor = attr.Actor
				in.RequestedBy = attr.RequestedBy
				in.ApprovedBy = attr.ApprovedBy
			}
			headers := make(map[string]string, len(resolved.Config.Headers))
			for k, v := range resolved.Config.Headers {
				headers[k] = v
			}
			headers["Authorization"] = "Bearer " + signVaultDelegation(secret, in)
			resolved.Config.Headers = headers
			resolved.Name = vaultRuntimeName(baseName, resolved.Config)
		}
		resolved.ConnectionSessionID = sessionID
	case strings.HasPrefix(baseName, serverVaultPrefix):
		rawToken := strings.TrimPrefix(resolved.Config.Headers["Authorization"], "Bearer ")
		in, err := verifyVaultDelegation(serverVaultKey, rawToken)
		if err != nil {
			return err
		}
		if in.Session == "" {
			in.Session = sessionID
			headers := make(map[string]string, len(resolved.Config.Headers))
			for k, v := range resolved.Config.Headers {
				headers[k] = v
			}
			headers["Authorization"] = "Bearer " + signVaultDelegation(serverVaultKey, in)
			resolved.Config.Headers = headers
			resolved.Name = vaultRuntimeName(baseName, resolved.Config)
		}
		resolved.ConnectionSessionID = sessionID
	}
	return nil
}

// actingVaultPicks turns a project's chosen Vault connections into the acting person's own: a chosen connection they
// can use stays; one in someone else's personal vault becomes their connection of the same app (vaultAppChosen), or
// stays as chosen so the turn logs why it is missing.
func actingVaultPicks(ctx context.Context, rows []vaultRuntimeServer, names []string) []string {
	visible := map[string]bool{}
	for _, row := range rows {
		visible[vaultServerName(row.ID)] = true
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		id, ok := strings.CutPrefix(vaultSelectionName(name), "vault_")
		if !ok || visible[vaultSelectionName(name)] {
			out = append(out, name)
			continue
		}
		provider, mapped := vaultConnectionProvider(ctx, id), false
		for _, row := range rows {
			if provider != "" && strings.EqualFold(row.Provider, provider) {
				out = append(out, vaultServerName(row.ID))
				mapped = true
				if strings.EqualFold(provider, "slack") {
					break // at most one personal Slack workspace active per project
				}
			}
		}
		if !mapped {
			out = append(out, name)
		}
	}
	return out
}

func (api *StreamingAPI) scopeAgentMCP(ctx context.Context, sessionID string, names []string, overrides mcpclient.RuntimeOverrides) ([]string, mcpclient.RuntimeOverrides, map[string]string, error) {
	defer events.TurnSpeedSpan(sessionID, "mcp_scope")()
	person := mcpCaller(ctx)
	inPlace := api.projectRootForSession(sessionID) != ""
	if inPlace {
		ctx = context.WithValue(ctx, placeScopedKey{}, true)
	}
	if owner := api.mcpSessionPerson(sessionID); owner != "" {
		if person != "" && person != owner {
			return nil, nil, nil, errors.New("MCP user does not own this session")
		}
		person = owner
	}
	// In a Crew everyone uses their own Vault (personal plus shared vaults), the owner too (owner 19 Nov); a Goal lends
	// its creator's (projectSecretsOwner). The gateway checks that person's grants on every call.
	lender := person
	if root := api.projectRootForSession(sessionID); root != "" && person != "" {
		lender = api.turnSecretsOwner(sessionID, person, root)
	}
	// A product that picks Vault connections gets only those (MCPs come from Vault, owner 2026-10-20); one that picks
	// none keeps every authorized Vault connection as its default. Cache discovery once; live calls still recheck the
	// actor's current grants and argument rules at the gateway.
	picks := append([]string(nil), names...)
	ctx, names, rows, remote, inventoryErr := api.vaultAppCandidates(ctx, person, lender, sessionID, names)
	own := ownChatAppsFrom(ctx)
	recordLaunchedVaultApps(sessionID, person, lender, picks, vaultAppLabels(names, rows, remote), len(own.ids) > 0, inventoryErr)
	// A User of a server Crew (or an unsynced co-owner falling back to the main owner) starts and calls the Crew
	// vault's apps as the reader vaultAppCandidates resolved; the rows are already only that vault's apps.
	// Apps from the typing person's own vault are always started and called as them.
	if inv, ok := ctx.Value(vaultInventoryKey{}).(vaultInventory); ok && inv.person != "" {
		lender = inv.person
	} else {
		lender = crewVaultReader(ctx, lender)
	}
	aliasRows := make([]vaultRuntimeServer, 0, len(rows)+len(remote))
	for _, row := range rows {
		row.Name = vaultServerName(row.ID)
		aliasRows = append(aliasRows, row)
	}
	aliasRows = append(aliasRows, remote...)

	scoped := mcpclient.RuntimeOverrides{}
	aliases := map[string]string{}
	selected := []string{}
	ownRuntimeServers := map[string]bool{}
	for _, name := range names {
		if name == mcpclient.NoServers {
			continue
		}
		if common.IsBuiltinToolCategory(name) {
			selected = append(selected, name)
			continue
		}

		var resolved *executor.ResolvedMCPServer
		var err error
		lender := lender
		isOwnApp := false
		if id, ok := strings.CutPrefix(vaultSelectionName(name), "vault_"); ok && own.ids[id] {
			lender = own.person
			isOwnApp = true
		}
		if strings.HasPrefix(vaultSelectionName(name), serverVaultPrefix) {
			resolved, err = api.resolveServerVaultMCP(ctx, lender, vaultSelectionName(name), sessionID)
		} else {
			resolved, err = api.resolveGovernedMCP(ctx, lender, name)
		}
		if err != nil {
			// A selected connection that cannot start used to vanish without a trace; say which one and why, with
			// the connection IDs the lookup could see (IDs only, no values).
			ids := make([]string, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			log.Printf("[MCP_SCOPE] event=selected_server_skipped server=%s lender=%s session=%s error=%q inventory_error=%v inventory_ids=%v", name, lender, sessionID, err.Error(), inventoryErr, ids)
			continue
		}
		cfg := resolved.Config
		_, builder := ctx.Value(vaultBuilderKey{}).(vaultBuilderAuthority)
		if strings.HasPrefix(resolved.Name, "vault_") && sessionID != "" && !builder {
			_, secret, secretErr := gatewayAdminServiceConfig()
			if secretErr != nil {
				log.Printf("[MCP_SCOPE] event=selected_server_skipped server=%s lender=%s session=%s error=%q", name, lender, sessionID, secretErr.Error())
				continue
			}
			connID := strings.TrimPrefix(vaultSelectionName(resolved.Name), "vault_")
			crewScope := crewVaultScope(ctx)
			if isOwnApp {
				crewScope = ""
			}
			del := vaultDelegation{Person: lender, Connector: connID, Session: sessionID, CrewVault: crewScope, OwnApp: isOwnApp, Expires: vaultDelegationExpiry(time.Now(), 23*time.Hour)}
			if attr, ok := functionSessionAttribution(sessionID); ok {
				del.FunctionCallID = attr.CallID
				del.Actor = attr.Actor
				del.RequestedBy = attr.RequestedBy
				del.ApprovedBy = attr.ApprovedBy
			}
			cfg.Headers = map[string]string{"Authorization": "Bearer " + signVaultDelegation(secret, del)}
		}
		runtimeName := resolved.Name
		if governedVaultName(runtimeName) {
			runtimeName = vaultRuntimeName(vaultSelectionName(runtimeName), cfg)
		}
		if isOwnApp {
			ownRuntimeServers[runtimeName] = true
			ownRuntimeServers[vaultSelectionName(runtimeName)] = true
		}
		if _, seen := scoped[runtimeName]; !seen {
			selected = append(selected, runtimeName)
		}
		scoped[runtimeName] = mcpclient.RuntimeConfigOverride{Server: &cfg}
		aliases[strings.ToLower(name)] = runtimeName
		if governedVaultName(runtimeName) {
			aliases[strings.ToLower(vaultSelectionName(runtimeName))] = runtimeName
			for _, row := range aliasRows {
				if row.Name != vaultSelectionName(runtimeName) {
					continue
				}
				seedVaultRuntimeToolsCache(api.logger, runtimeName, cfg, row.Tools, row.Skills)
				for _, tool := range row.Tools {
					_, short, ok := strings.Cut(tool.Name, "__")
					if ok {
						aliases[strings.ToLower(row.Name+":"+short)] = runtimeName + ":" + tool.Name
					}
				}
			}

		}
	}
	installOwnChatAppServerGuard(sessionID, own.person, ownRuntimeServers)
	if len(selected) == 0 {
		selected = []string{mcpclient.NoServers}
	}
	return selected, scoped, aliases, nil
}

// seedVaultRuntimeToolsCache populates mcpcache in memory from the live,
// actor-scoped Vault inventory returned by scopeAgentMCP so agent startup can
// lazily defer the HTTP MCP handshake until the first actual tool call instead
// of re-running initialize + tools/list on every turn. Live tool calls still
// recheck grants and argument rules at the gateway.
func seedVaultRuntimeToolsCache(logger loggerv2.Logger, runtimeName string, cfg mcpclient.MCPServerConfig, tools []vaultRuntimeTool, skills []mcpclient.SkillEntry) {
	if runtimeName == "" || (len(tools) == 0 && len(skills) == 0) {
		return
	}
	var llmTools []llmtypes.Tool
	if len(tools) > 0 {
		mcpTools := make([]mcp.Tool, 0, len(tools))
		for _, t := range tools {
			if strings.TrimSpace(t.Name) == "" {
				continue
			}
			var inputSchema mcp.ToolInputSchema
			if len(t.InputSchema) > 0 {
				_ = json.Unmarshal(t.InputSchema, &inputSchema)
			}
			if inputSchema.Type == "" {
				inputSchema.Type = "object"
			}
			mcpTools = append(mcpTools, mcp.Tool{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: inputSchema,
			})
		}
		if len(mcpTools) > 0 {
			converted, err := mcpclient.ToolsAsLLM(mcpTools)
			if err == nil {
				llmTools = converted
			}
		}
	}
	normSkills := mcpclient.NormalizeSkillEntries(runtimeName, skills)
	if len(llmTools) == 0 && len(normSkills) == 0 {
		return
	}
	if logger == nil {
		logger = loggerv2.NewNoop()
	}
	cache := mcpcache.GetCacheManager(logger)
	cache.PutMemory(&mcpcache.CacheEntry{
		ServerName: runtimeName,
		Tools:      llmTools,
		Skills:     normSkills,
		CreatedAt:  time.Now(),
		TTLMinutes: cache.GetTTL(),
		Protocol:   string(cfg.GetProtocol()),
		IsValid:    true,
	}, cfg)
}

// Kept separate from management authorization: ordinary product users consume
// Vault tools through group grants without needing the Vault admin product.

// Project selection limits place/private connections. Vault access is governed
// by current user/group grants, with tool and regex checks on each live call.
func (api *StreamingAPI) resolveScopedGovernedMCP(ctx context.Context, catalog *mcpclient.MCPConfig, selected, tools []string, person, server, tool string) (*executor.ResolvedMCPServer, error) {
	resolved, err := api.resolveGovernedMCP(ctx, person, server)
	if err != nil {
		return nil, err
	}
	allowed := len(selected) == 0
	if governedVaultName(resolved.Name) {
		picks := false
		none := false
		for _, n := range selected {
			if governedVaultName(n) {
				picks = true
			}
			if n == mcpclient.NoServers {
				none = true
			}
		}
		allowed = !picks && !none
	}

	canonical := func(name string) string {
		name = vaultSelectionName(name)
		if isOwnerScopedMCPName(name) {
			name = plainMCPName(name)
		}
		if catalog != nil {
			if n, _, err := catalog.ResolveServer(name); err == nil {
				return n
			}
		}
		return strings.ToLower(name)
	}
	for _, name := range selected {
		if name != mcpclient.NoServers && canonical(name) == canonical(resolved.Name) {
			allowed = true
		}
	}
	resolvedID, resolvedVault := strings.CutPrefix(vaultSelectionName(resolved.Name), "vault_")
	if !allowed && resolvedVault && crewVaultScope(ctx) == "" {
		allowed = vaultAppChosen(ctx, selected, resolvedID)
	}
	if !allowed {
		return nil, errors.New("MCP is not selected for this project")
	}
	if len(tools) > 0 {
		allowed = false
		upstreamTool := tool
		if governedVaultName(resolved.Name) {
			if _, suffix, ok := strings.Cut(tool, "__"); ok {
				upstreamTool = suffix
			}
		}
		for _, entry := range tools {
			n, t, ok := strings.Cut(entry, ":")
			if !ok {
				continue
			}
			// A tool chosen on another person's connection of the same app is the same tool on the acting
			// person's own connection (Crew: everyone uses their own Vault).
			sameApp := canonical(n) == canonical(resolved.Name) || resolvedVault && vaultAppChosen(ctx, []string{n}, resolvedID)
			_, pickedTool, prefixed := strings.Cut(t, "__")
			if sameApp && (t == "*" || t == tool || t == upstreamTool || prefixed && pickedTool == upstreamTool) {
				allowed = true
			}
		}
		if !allowed {
			return nil, errors.New("MCP tool is not selected for this project")
		}
	}
	return resolved, nil
}
func (api *StreamingAPI) discoverGovernedServerTools(ctx context.Context, person, server string) (*ToolStatus, error) {
	resolved, err := api.resolveGovernedMCP(ctx, person, server)
	if err != nil {
		return nil, err
	}
	return api.discoverResolvedServerTools(ctx, resolved)
}

// discoverResolvedServerTools reads the tools of one already-resolved server (a place's connection or a Vault one).
func (api *StreamingAPI) discoverResolvedServerTools(ctx context.Context, resolved *executor.ResolvedMCPServer) (*ToolStatus, error) {
	// Only a single actor-scoped server enters this temporary metadata config.
	file, err := os.CreateTemp("", "private-mcp-discovery-*.json")
	if err != nil {
		return nil, err
	}
	name := file.Name()
	defer os.Remove(name)
	cfg := &mcpclient.MCPConfig{MCPServers: map[string]mcpclient.MCPServerConfig{resolved.Name: resolved.Config}}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	result, err := mcpcache.GetCachedOrFreshConnection(ctx, nil, resolved.Name, name, nil, api.logger, true, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, client := range result.Clients {
			if client != nil {
				_ = client.Close()
			}
		}
	}()
	// Discovery deliberately bypasses reads, but must publish fresh metadata for
	// diagnostics and subsequent runtime loads under this account's exact key.
	serverTools := api.extractServerTools(result.Tools, result.ToolToServer, resolved.Name)
	cache := mcpcache.GetCacheManager(api.logger)
	entry := &mcpcache.CacheEntry{
		ServerName: resolved.Name, Tools: serverTools, SystemPrompt: result.SystemPrompt,
		CreatedAt: time.Now(), TTLMinutes: cache.GetTTL(),
		Protocol: string(resolved.Config.GetProtocol()), IsValid: true,
	}
	if err := cache.Put(entry, resolved.Config); err != nil {
		return nil, fmt.Errorf("could not save discovered MCP tool metadata")
	}
	details := []mcpclient.ToolDetail{}
	names := []string{}
	for _, tool := range serverTools {
		if tool.Function == nil {
			continue
		}
		names = append(names, tool.Function.Name)
		parameters := map[string]interface{}{}
		encoded, _ := json.Marshal(tool.Function.Parameters)
		_ = json.Unmarshal(encoded, &parameters)
		details = append(details, mcpclient.ToolDetail{Name: tool.Function.Name, Description: tool.Function.Description, Parameters: parameters})
	}
	shown := plainMCPName(resolved.Name)
	return &ToolStatus{Name: shown, Server: shown, Connection: connectionConnected, Status: "ok", Tools: details, FunctionNames: names, ToolsEnabled: len(names)}, nil
}

// lentVaultSlackRefusal applies the personal-Slack rule to a lent Vault call (owner decision 2026-10-16, kept for Vault
// 2026-10-21): on a Slack connection lent by its owner (the delegation's person) to someone else (the session's person),
// only the send-side tools are allowed. It reads the JSON-RPC body (one message or a batch), restores it for the proxy,
// logs each tools/call attempt or refusal and returns a refusal message, or "" to let the call through.
func (api *StreamingAPI) lentVaultSlackRefusal(r *http.Request, in vaultDelegation, caller, root string) string {
	rows, err := vaultServersFor(r.Context(), in.Person)
	if err != nil {
		// Fail closed on a lent call when the provider cannot be verified: never
		// let a transient inventory error expose a lent personal Slack's reads.
		return lentSlackCallRefusal(r, in, caller, root)
	}
	slack := false
	for _, row := range rows {
		if row.ID == in.Connector && strings.EqualFold(row.Provider, "slack") {
			slack = true
			break
		}
	}
	if !slack {
		return ""
	}
	return lentSlackCallRefusal(r, in, caller, root)
}

// lentSlackCallRefusal checks each tools/call in a lent Slack connection's request body against the send-side rule.
func lentSlackCallRefusal(r *http.Request, in vaultDelegation, caller, root string) string {
	if r.Body == nil {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	if err != nil {
		return personalSlackCallError
	}
	type call struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	var calls []call
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '[' {
		if json.Unmarshal(trimmed, &calls) != nil {
			return personalSlackCallError
		}
	} else if len(trimmed) > 0 {
		var one call
		if json.Unmarshal(trimmed, &one) != nil {
			return personalSlackCallError
		}
		calls = []call{one}
	}
	for _, c := range calls {
		if c.Method != "tools/call" {
			continue
		}
		tool := c.Params.Name
		if i := strings.LastIndex(tool, "__"); i >= 0 {
			tool = tool[i+2:]
		}
		if !personalSlackToolAllowed(caller, in.Person, tool) {
			log.Printf("[SLACK_ACCOUNTS] vault_connection=%s owner=%s item=%s caller=%s session=%s tool=%s event=tool_refused reason=not_account_owner", in.Connector, in.Person, root, caller, in.Session, tool)
			return personalSlackCallError
		}
		log.Printf("[SLACK_ACCOUNTS] vault_connection=%s owner=%s item=%s caller=%s session=%s tool=%s event=tool_attempt", in.Connector, in.Person, root, caller, in.Session, tool)
	}
	return ""
}
