package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/mcpagent/executor"
	"github.com/manishiitg/mcpagent/mcpcache/openapi"
	"github.com/manishiitg/mcpagent/mcpclient"
)

// The Mac's agents see both Vaults (Vault step 5A, PLAT-856). A Crew on the Mac linked to its company's server (a
// paired Crew, or a Team member's copy) also gets its owner's (the lender's) own Vault apps and secrets on that server.
// Apps are named srv_<first 8 of the saved connection id>_<server Vault id> so they never collide with this Mac's
// vault_* ones. The agent's MCP config points at a local route with a delegation this process signs; that route adds
// the saved server sign-in and forwards to the server's /api/vault/me routes, where the person's grants are checked on
// every call. The server token never reaches the agent, and nothing from the server is stored on disk.

const serverVaultPrefix = "srv_"
const serverVaultPurpose = "server-vault"

// serverVaultKey signs this process's own srv_* delegations; they end with the process.
var serverVaultKey = func() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("server Vault key: " + err.Error())
	}
	return hex.EncodeToString(b)
}()

func serverVaultConnShort(connID string) string {
	if len(connID) > 8 {
		return connID[:8]
	}
	return connID
}
func serverVaultName(connID, id string) string {
	return serverVaultPrefix + serverVaultConnShort(connID) + "_" + id
}
func parseServerVaultName(name string) (conn8, id string, ok bool) {
	rest, ok := strings.CutPrefix(name, serverVaultPrefix)
	if !ok || len(rest) < 10 || rest[8] != '_' {
		return "", "", false
	}
	return rest[:8], rest[9:], true
}

func logServerVault(user string, c desktopConnection, kind, name, result string, started time.Time) {
	log.Printf("[VAULT_REMOTE] user=%s conn=%s %s=%s result=%s ms=%d", user, serverVaultConnShort(c.ID), kind, name, result, time.Since(started).Milliseconds())
}

var serverVaultRequestTimeout = 4 * time.Second

// serverVaultGet is one GET to the server's /api/vault/me routes with the saved sign-in (renewed when the server says
// so). result is ok, sign_in (the sign-in expired), unreachable or refused.
func serverVaultGet(ctx context.Context, owner string, c desktopConnection, route string) ([]byte, string) {
	if c.ID != "" {
		allowed, releaseProbe := desktopProxyTryAcquire(c.ID)
		if !allowed {
			return nil, "unreachable"
		}
		if releaseProbe != nil {
			defer releaseProbe()
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Server, "/")+route, nil)
	if err != nil {
		return nil, "refused"
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := crewTeamHTTPClient(ctx).Do(req)
	if err != nil {
		if ctx.Err() != context.Canceled {
			markDesktopProxyUnreachable(c.ID)
		}
		return nil, "unreachable"
	}
	defer resp.Body.Close()
	if err := saveRenewedDesktopToken(owner, c, resp.Header.Get("X-Renewed-Token")); err != nil {
		log.Printf("[VAULT_REMOTE] user=%s conn=%s renewed sign-in not saved", owner, serverVaultConnShort(c.ID))
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		clearDesktopProxyUnreachable(c.ID)
		return nil, "sign_in"
	case resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout:
		markDesktopProxyUnreachable(c.ID)
		return nil, "unreachable"
	case resp.StatusCode != http.StatusOK:
		clearDesktopProxyUnreachable(c.ID)
		return nil, "refused"
	}
	clearDesktopProxyUnreachable(c.ID)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, "unreachable"
	}
	return body, "ok"
}

type serverVaultInventoryKey struct{}
type serverVaultInventory struct {
	person, connID string
	servers        []vaultRuntimeServer
}

// fetchServerVaultTools lists the person's Vault apps on the server, named and labelled for this Mac.
func fetchServerVaultTools(ctx context.Context, owner string, c desktopConnection) ([]vaultRuntimeServer, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body, result := serverVaultGet(ctx, owner, c, "/api/vault/me/tools")
	var out struct {
		Servers []vaultRuntimeServer `json:"servers"`
	}
	if result == "ok" && json.Unmarshal(body, &out) != nil {
		result = "refused"
	}
	logServerVault(owner, c, "tool", "list", result, started)
	if result != "ok" {
		return nil, errors.New(result)
	}
	rows := make([]vaultRuntimeServer, 0, len(out.Servers))
	for _, row := range out.Servers {
		if !vaultMeIDPattern.MatchString(row.ID) {
			continue
		}
		row.Name = serverVaultName(c.ID, row.ID)
		row.Label = strings.TrimSpace(firstNonEmptyTrimmed(row.Label, row.Provider, row.ID)) + " (on the server)"
		rows = append(rows, row)
	}
	return rows, nil
}

type serverVaultAllowStaleKey struct{}

// withServerVaultAllowStale lets UI polls (such as GET /tool-changes) return
// cached remote Vault apps immediately while refreshing stale entries in the
// background instead of blocking up to the 10 s remote timeout (#4295).
func withServerVaultAllowStale(ctx context.Context) context.Context {
	return context.WithValue(ctx, serverVaultAllowStaleKey{}, true)
}

func serverVaultAllowsStale(ctx context.Context) bool {
	allowed, _ := ctx.Value(serverVaultAllowStaleKey{}).(bool)
	return allowed
}

const (
	serverVaultToolsFreshTTL = 60 * time.Second
	serverVaultToolsStaleTTL = 10 * time.Minute
)

type serverVaultToolsCacheEntry struct {
	rows       []vaultRuntimeServer
	expires    time.Time
	staleUntil time.Time
}

var serverVaultToolsCache = struct {
	sync.Mutex
	entries    map[string]serverVaultToolsCacheEntry
	refreshing map[string]bool
}{
	entries:    map[string]serverVaultToolsCacheEntry{},
	refreshing: map[string]bool{},
}

func serverVaultToolsCacheKey(lender, connID string) string {
	return lender + "\x00" + connID
}

func storeServerVaultToolsCache(lender, connID string, rows []vaultRuntimeServer) {
	now := time.Now()
	copied := append([]vaultRuntimeServer(nil), rows...)
	serverVaultToolsCache.Lock()
	serverVaultToolsCache.entries[serverVaultToolsCacheKey(lender, connID)] = serverVaultToolsCacheEntry{
		rows:       copied,
		expires:    now.Add(serverVaultToolsFreshTTL),
		staleUntil: now.Add(serverVaultToolsStaleTTL),
	}
	serverVaultToolsCache.Unlock()
}

func cachedServerVaultTools(ctx context.Context, lender string, conn desktopConnection) ([]vaultRuntimeServer, error) {
	key := serverVaultToolsCacheKey(lender, conn.ID)
	now := time.Now()
	serverVaultToolsCache.Lock()
	entry, found := serverVaultToolsCache.entries[key]
	if found && now.Before(entry.expires) {
		serverVaultToolsCache.Unlock()
		return append([]vaultRuntimeServer(nil), entry.rows...), nil
	}
	if found && now.Before(entry.staleUntil) {
		shouldRefresh := !serverVaultToolsCache.refreshing[key]
		if shouldRefresh {
			serverVaultToolsCache.refreshing[key] = true
		}
		serverVaultToolsCache.Unlock()
		if shouldRefresh {
			go func() {
				defer func() {
					serverVaultToolsCache.Lock()
					delete(serverVaultToolsCache.refreshing, key)
					serverVaultToolsCache.Unlock()
				}()
				bgCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				defer cancel()
				if rows, err := fetchServerVaultTools(bgCtx, lender, conn); err == nil {
					storeServerVaultToolsCache(lender, conn.ID, rows)
				}
			}()
		}
		return append([]vaultRuntimeServer(nil), entry.rows...), nil
	}
	serverVaultToolsCache.Unlock()

	// Cold miss on a UI poll: cap inline wait so a stalled remote server never blocks for 10 s.
	fetchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := fetchServerVaultTools(fetchCtx, lender, conn)
	if err == nil {
		storeServerVaultToolsCache(lender, conn.ID, rows)
	}
	return rows, err
}

// withServerVaultInventory adds, for a turn of a Crew on the Mac linked to its company's server, the lender's Vault
// apps there (cached on the context for the turn). Offline or signed out, they are left out.
func (api *StreamingAPI) withServerVaultInventory(ctx context.Context, lender, sessionID string) (context.Context, []vaultRuntimeServer) {
	if !IsLocalMode() || lender == "" || sessionID == "" {
		return ctx, nil
	}
	root := api.projectRootForSession(sessionID)
	if root == "" {
		return ctx, nil
	}
	p, paired, err := pairedServerCrewFor(lender, root)
	if err != nil {
		log.Printf("[VAULT_REMOTE] user=%s conn= tool=list result=sign_in ms=0", lender)
		return ctx, nil
	}
	if !paired {
		return ctx, nil
	}
	endSpeedSpan := events.TurnSpeedSpan(sessionID, "vault_list")
	var rows []vaultRuntimeServer
	if serverVaultAllowsStale(ctx) {
		rows, err = cachedServerVaultTools(ctx, lender, p.conn)
	} else {
		early := takeServerVaultPrefetch(serverVaultPrefetchKey(lender, sessionID, p.conn.ID))
		log.Printf("[VAULT_REMOTE] user=%s conn=%s tool=list early=%t session=%s", lender, serverVaultConnShort(p.conn.ID), early != nil, sessionID)
		if early != nil {
			select {
			case <-early.done:
				rows, err = early.rows, early.err
			case <-ctx.Done():
				return ctx, nil
			}
		} else {
			rows, err = fetchServerVaultTools(ctx, lender, p.conn)
		}
		if err == nil {
			storeServerVaultToolsCache(lender, p.conn.ID, rows)
		}
	}
	endSpeedSpan()
	if err != nil {
		return ctx, nil
	}
	return context.WithValue(ctx, serverVaultInventoryKey{}, serverVaultInventory{person: lender, connID: p.conn.ID, servers: rows}), rows
}

// A message's company-server Vault list is asked for as soon as the message arrives, so the round trip runs while the
// turn is prepared instead of on its critical path (#3723). The tool scoping takes the answer once; one that nobody
// took within a turn's preparation is ignored and the list is fetched again as before.
type serverVaultPrefetch struct {
	started time.Time
	done    chan struct{}
	rows    []vaultRuntimeServer
	err     error
}

const serverVaultPrefetchFresh = 30 * time.Second

var serverVaultPrefetches = struct {
	sync.Mutex
	m map[string]*serverVaultPrefetch
}{m: map[string]*serverVaultPrefetch{}}

func serverVaultPrefetchKey(lender, sessionID, connID string) string {
	return lender + "|" + sessionID + "|" + connID
}

// prefetchServerVaultInventory starts the turn's Vault list for the same person scopeAgentMCP will use.
func (api *StreamingAPI) prefetchServerVaultInventory(sessionID, currentUserID, selectedFolder string) {
	if !IsLocalMode() || sessionID == "" {
		return
	}
	// A chat's first message after a restart starts before its session knows its folder; the message names it.
	root := api.projectRootForSession(sessionID)
	if root == "" {
		root = projectRootOf(selectedFolder)
	}
	if root == "" {
		return
	}
	person := currentUserID
	if owner := api.mcpSessionPerson(sessionID); owner != "" {
		person = owner
	}
	if person == "" {
		return
	}
	lender := api.turnSecretsOwner(sessionID, person, root)
	p, paired, err := pairedServerCrewFor(lender, root)
	if err != nil || !paired {
		return
	}
	early := &serverVaultPrefetch{started: time.Now(), done: make(chan struct{})}
	key := serverVaultPrefetchKey(lender, sessionID, p.conn.ID)
	serverVaultPrefetches.Lock()
	for k, old := range serverVaultPrefetches.m {
		if time.Since(old.started) > serverVaultPrefetchFresh {
			delete(serverVaultPrefetches.m, k)
		}
	}
	serverVaultPrefetches.m[key] = early
	serverVaultPrefetches.Unlock()
	log.Printf("[VAULT_REMOTE] user=%s conn=%s tool=list early=started session=%s", lender, serverVaultConnShort(p.conn.ID), sessionID)
	go func() {
		defer close(early.done)
		early.rows, early.err = fetchServerVaultTools(context.Background(), lender, p.conn)
	}()
}

func takeServerVaultPrefetch(key string) *serverVaultPrefetch {
	serverVaultPrefetches.Lock()
	early := serverVaultPrefetches.m[key]
	delete(serverVaultPrefetches.m, key)
	serverVaultPrefetches.Unlock()
	if early == nil || time.Since(early.started) > serverVaultPrefetchFresh {
		return nil
	}
	return early
}

// serverVaultSecretRound keeps one message's server answers per secret: the message's coding-agent environment and its
// chat environment ask for the same selection, and each lookup is a round trip to the company server (#3723).
type serverVaultSecretRoundKey struct{}
type serverVaultSecretRound struct {
	mu      sync.Mutex
	answers map[string]serverVaultSecretAnswer
}
type serverVaultSecretAnswer struct {
	body   []byte
	result string
}

func withServerVaultSecretRound(ctx context.Context) context.Context {
	return context.WithValue(ctx, serverVaultSecretRoundKey{}, &serverVaultSecretRound{answers: map[string]serverVaultSecretAnswer{}})
}

func (r *serverVaultSecretRound) get(key string, fetch func() ([]byte, string)) ([]byte, string) {
	if r == nil {
		return fetch()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if answer, ok := r.answers[key]; ok {
		return answer.body, answer.result
	}
	body, result := fetch()
	// A found or refused secret is the server's answer for this message; an unreachable server or an expired sign-in
	// may recover, so the next lookup asks again.
	if result == "ok" || result == "refused" {
		r.answers[key] = serverVaultSecretAnswer{body: body, result: result}
	}
	return body, result
}

// serverVaultConnection is the person's own saved server sign-in whose id starts with conn8.
func serverVaultConnection(person, conn8 string) (desktopConnection, error) {
	desktopConnectionsMu.Lock()
	records, err := readDesktopConnections(person)
	desktopConnectionsMu.Unlock()
	if err != nil {
		return desktopConnection{}, err
	}
	var match []desktopConnection
	for _, c := range records {
		if serverVaultConnShort(c.ID) == conn8 {
			match = append(match, c)
		}
	}
	if len(match) != 1 {
		return desktopConnection{}, errors.New("sign in to your company's server again from Settings")
	}
	return match[0], nil
}

// serverVaultRows are the person's server Vault apps for name's connection: the turn's cached list, else fetched now.
func serverVaultRows(ctx context.Context, person, name string) (desktopConnection, []vaultRuntimeServer, error) {
	if !IsLocalMode() {
		return desktopConnection{}, nil, errors.New("server Vault apps are used only from the Mac")
	}
	conn8, _, ok := parseServerVaultName(name)
	if !ok {
		return desktopConnection{}, nil, errors.New("not a server Vault app")
	}
	c, err := serverVaultConnection(person, conn8)
	if err != nil {
		return c, nil, err
	}
	if cached, ok := ctx.Value(serverVaultInventoryKey{}).(serverVaultInventory); ok && cached.person == person && cached.connID == c.ID {
		return c, cached.servers, nil
	}
	rows, err := fetchServerVaultTools(ctx, person, c)
	return c, rows, err
}

func serverVaultRowFor(rows []vaultRuntimeServer, name string) (vaultRuntimeServer, bool) {
	for _, row := range rows {
		if row.Name == name || openapi.SanitizePathSegment(row.Name) == name {
			return row, true
		}
	}
	return vaultRuntimeServer{}, false
}

// resolveServerVaultMCP maps a srv_* name to a config for the local forwarding route, bound to this person, app and
// (when given) chat session.
func (api *StreamingAPI) resolveServerVaultMCP(ctx context.Context, person, name, session string) (*executor.ResolvedMCPServer, error) {
	c, rows, err := serverVaultRows(ctx, person, name)
	if err != nil {
		return nil, err
	}
	row, ok := serverVaultRowFor(rows, name)
	if !ok {
		return nil, errors.New("MCP is not available through your server's Vault; use a connection from the live inventory")
	}
	token := signVaultDelegation(serverVaultKey, vaultDelegation{Purpose: serverVaultPurpose, Session: session, Person: person, Connector: c.ID + "/" + row.ID, Expires: time.Now().Truncate(time.Hour).Add(24 * time.Hour).Unix()})
	cfg := mcpclient.MCPServerConfig{URL: api.GetAPIURL() + "/internal/server-vault/mcp/" + url.PathEscape(c.ID) + "/" + url.PathEscape(row.ID), Protocol: mcpclient.ProtocolHTTP, Headers: map[string]string{"Authorization": "Bearer " + token}, ToolAlias: vaultToolAlias(rows, row)}
	runtimeName := vaultRuntimeName(row.Name, cfg)
	return &executor.ResolvedMCPServer{Name: runtimeName, Config: cfg, ConnectionSessionID: runtimeName}, nil
}

// serverVaultBridgeToolName recovers a server Vault tool's exact name from a bridge path's normalized one.
func serverVaultBridgeToolName(ctx context.Context, person, server, tool string) (string, error) {
	name := vaultSelectionName(server)
	_, rows, err := serverVaultRows(ctx, person, name)
	if err != nil {
		return "", err
	}
	row, ok := serverVaultRowFor(rows, name)
	if !ok {
		return tool, nil
	}
	real, err := vaultRowToolName(rows, row, tool)
	if err != nil || real != "" {
		return real, err
	}
	return tool, nil
}

// serverVaultCallName is the tool a JSON-RPC body calls, for the log line (empty for other methods).
func serverVaultCallName(body []byte) string {
	var one struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if json.Unmarshal(body, &one) == nil && one.Method == "tools/call" {
		return one.Params.Name
	}
	return ""
}

// handleServerVaultMCP is the local route a srv_* app's MCP client calls. It checks the delegation, the chat's app
// selection and the lender like handleVaultRuntimeMCP, then forwards the request with the saved server sign-in.
func (api *StreamingAPI) handleServerVaultMCP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	connID, id := mux.Vars(r)["conn"], mux.Vars(r)["id"]
	in, err := verifyVaultDelegation(serverVaultKey, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if err != nil || !IsLocalMode() || in.Purpose != serverVaultPurpose || in.Connector != connID+"/"+id || r.Header.Get("Origin") != "" || !activeMCPPerson(in.Person) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	name := serverVaultName(connID, id)
	if in.Session != "" {
		root := api.projectRootForSession(in.Session)
		if root != "" {
			selected, chosenOnly, err := projectAppSelection(r.Context(), root)
			if err != nil {
				http.Error(w, "project connection selection unavailable", http.StatusForbidden)
				return
			}
			if chosenOnly && !containsExactString(selected, name) {
				http.Error(w, "this server Vault connection is not selected for the project", http.StatusForbidden)
				return
			}
		}
		// The session's own person, or a Goal's creator lending its Vault apps (projectSecretsOwner).
		owner := api.mcpSessionPerson(in.Session)
		if owner != in.Person {
			if owner == "" || root == "" || api.turnSecretsOwner(in.Session, owner, root) != in.Person {
				http.Error(w, "session ownership changed", http.StatusForbidden)
				return
			}
			_, rows, err := serverVaultRows(r.Context(), in.Person, name)
			if err != nil {
				if refusal := lentSlackCallRefusal(r, in, owner, root); refusal != "" {
					http.Error(w, refusal, http.StatusForbidden)
					return
				}
			} else if row, ok := serverVaultRowFor(rows, name); ok && strings.EqualFold(row.Provider, "slack") {
				if refusal := lentSlackCallRefusal(r, in, owner, root); refusal != "" {
					http.Error(w, refusal, http.StatusForbidden)
					return
				}
			}
		}
	}
	c, err := desktopConnectionFor(in.Person, connID)
	if err != nil {
		logServerVault(in.Person, desktopConnection{ID: connID}, "tool", id, "sign_in", time.Now())
		http.Error(w, "Sign in to your company's server again from Settings.", http.StatusUnauthorized)
		return
	}
	target, err := url.Parse(strings.TrimRight(c.Server, "/"))
	if err != nil || target.Host == "" {
		http.Error(w, "Sign in to your company's server again from Settings.", http.StatusUnauthorized)
		return
	}
	called := id
	if r.Body != nil && r.Method == http.MethodPost {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		_ = r.Body.Close()
		if err != nil {
			http.Error(w, "request unreadable", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		if tool := serverVaultCallName(body); tool != "" {
			called = id + "/" + tool
		}
	}
	started := time.Now()
	proxy := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/api/vault/me/mcp/" + id
			pr.Out.URL.RawPath = "/api/vault/me/mcp/" + url.PathEscape(id)
			pr.Out.URL.RawQuery = ""
			pr.Out.Host = target.Host
			headers := make(http.Header)
			copyMCPProtocolHeaders(headers, r.Header)
			headers.Set("Authorization", "Bearer "+c.Token)
			pr.Out.Header = headers
		},
		ModifyResponse: func(resp *http.Response) error {
			if err := saveRenewedDesktopToken(in.Person, c, resp.Header.Get("X-Renewed-Token")); err != nil {
				log.Printf("[VAULT_REMOTE] user=%s conn=%s renewed sign-in not saved", in.Person, serverVaultConnShort(c.ID))
			}
			resp.Header.Del("X-Renewed-Token")
			resp.Header.Del("Set-Cookie")
			resp.Header.Del("X-AgentWorks-Login")
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				return fmt.Errorf("remote redirect refused")
			}
			result := "ok"
			switch {
			case resp.StatusCode == http.StatusUnauthorized:
				result = "sign_in"
			case resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout:
				result = "unreachable"
			case resp.StatusCode >= 400:
				result = "refused_" + strconv.Itoa(resp.StatusCode)
			}
			logServerVault(in.Person, c, "tool", called, result, started)
			if result == "sign_in" {
				msg := "Sign in to " + firstNonEmptyTrimmed(c.Name, "your company's server") + " again from Settings."
				_ = resp.Body.Close()
				resp.Body = io.NopCloser(strings.NewReader(msg))
				resp.ContentLength = int64(len(msg))
				resp.Header.Set("Content-Length", strconv.Itoa(len(msg)))
				resp.Header.Set("Content-Type", "text/plain; charset=utf-8")
			}
			return nil
		},
		ErrorHandler: func(out http.ResponseWriter, _ *http.Request, _ error) {
			logServerVault(in.Person, c, "tool", called, "unreachable", started)
			http.Error(out, "Your company's server can't be reached right now; try again when this Mac is online.", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}

// serverVaultSecretMissKey carries, for one secret read, why a server secret could not be fetched (name -> reason).
type serverVaultSecretMissKey struct{}
type serverVaultSecretMisses map[string]string

// addServerVaultSecrets adds, on the Mac, the selected secrets this Mac's Vault does not have from the lender's own
// Vault on the Crew's company server (10 seconds in all). The Mac's own secret wins on a name clash. Values are only
// held in memory; the log names the secret, never its value.
func (api *StreamingAPI) addServerVaultSecrets(ctx context.Context, userID, folder string, have []resolvedSecret, selection *[]string) []resolvedSecret {
	// Company keys from the company server come last: every key the turn already has keeps its value.
	return api.addServerCompanyKeys(ctx, userID, folder, api.addServerVaultSelected(ctx, userID, folder, have, selection))
}

const (
	serverVaultSecretFresh     = time.Minute
	serverVaultSecretStaleMax  = 15 * time.Minute
	serverVaultRefusedFresh    = time.Minute
	serverVaultRefusedStaleMax = 10 * time.Minute
)

type serverVaultSecretCached struct {
	at     time.Time
	result string // "ok" or "refused"
	value  string
}

var (
	serverVaultSecretCache      sync.Map // key: owner|connID|name -> serverVaultSecretCached
	serverVaultSecretRefreshing sync.Map // key: owner|connID|name -> struct{}
)

func resetServerVaultSecretCache() {
	serverVaultSecretCache.Range(func(k, _ any) bool {
		serverVaultSecretCache.Delete(k)
		return true
	})
	serverVaultSecretRefreshing.Range(func(k, _ any) bool {
		serverVaultSecretRefreshing.Delete(k)
		return true
	})
}

// invalidateServerVaultCachesForOwner purges cached remote Vault secrets and
// company keys for one owner (called on desktop connection edits/sign-out or
// local secret mutations).
func invalidateServerVaultCachesForOwner(owner string) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return
	}
	prefix := owner + "|"
	serverVaultSecretCache.Range(func(k, _ any) bool {
		if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
			serverVaultSecretCache.Delete(k)
		}
		return true
	})
	macCompanyKeysCache.Range(func(k, _ any) bool {
		if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
			macCompanyKeysCache.Delete(k)
		}
		return true
	})
}

func (api *StreamingAPI) addServerVaultSelected(ctx context.Context, userID, folder string, have []resolvedSecret, selection *[]string) []resolvedSecret {
	if !IsLocalMode() || selection == nil || len(*selection) == 0 || strings.TrimSpace(folder) == "" {
		return have
	}
	got := map[string]bool{}
	for _, s := range have {
		got[s.Name] = true
	}
	missing := []string{}
	for _, name := range *selection {
		name = strings.TrimSpace(name)
		if name != "" && !got[name] && !got[vaultSecretShortName(name)] && vaultMeIDPattern.MatchString(name) {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return have
	}
	owner := api.projectSecretsOwner(userID, folder)
	p, paired, err := pairedServerCrewFor(owner, folder)
	misses, _ := ctx.Value(serverVaultSecretMissKey{}).(serverVaultSecretMisses)
	if err != nil {
		for _, name := range missing {
			log.Printf("[VAULT_REMOTE] user=%s conn= secret=%s result=sign_in ms=0", owner, name)
			if misses != nil {
				misses[vaultSecretShortName(name)] = name + " may be in your Vault on your company's server. Sign in to it again from Settings, then try again."
			}
		}
		return have
	}
	if !paired {
		return have
	}
	round, cancel := context.WithTimeout(ctx, serverVaultRequestTimeout)
	defer cancel()
	answers, _ := ctx.Value(serverVaultSecretRoundKey{}).(*serverVaultSecretRound)
	for _, name := range missing {
		cacheKey := owner + "|" + p.conn.ID + "|" + name
		short := vaultSecretShortName(name)
		if cached, ok := serverVaultSecretCache.Load(cacheKey); ok {
			entry := cached.(serverVaultSecretCached)
			age := time.Since(entry.at)
			if entry.result == "ok" && age < serverVaultSecretStaleMax {
				if age >= serverVaultSecretFresh {
					// Stale-while-revalidate: serve recent secret immediately so message send
					// does not block on a remote Vault round-trip, and refresh in background.
					if _, already := serverVaultSecretRefreshing.LoadOrStore(cacheKey, struct{}{}); !already {
						go func(owner, cacheKey, name string, conn desktopConnection) {
							defer serverVaultSecretRefreshing.Delete(cacheKey)
							bgRound, bgCancel := context.WithTimeout(context.Background(), serverVaultRequestTimeout)
							started := time.Now()
							body, result := serverVaultGet(bgRound, owner, conn, "/api/vault/me/secret/"+url.PathEscape(name))
							bgCancel()
							logServerVault(owner, conn, "secret", name, result, started)
							var out struct {
								Value string `json:"value"`
							}
							if result == "ok" && (json.Unmarshal(body, &out) != nil || out.Value == "") {
								result = "refused"
							}
							switch result {
							case "ok":
								serverVaultSecretCache.Store(cacheKey, serverVaultSecretCached{at: time.Now(), result: "ok", value: out.Value})
							case "refused":
								serverVaultSecretCache.Store(cacheKey, serverVaultSecretCached{at: time.Now(), result: "refused"})
							case "sign_in":
								serverVaultSecretCache.Delete(cacheKey)
							}
						}(owner, cacheKey, name, p.conn)
					}
				}
				if !got[short] {
					got[short] = true
					have = append(have, resolvedSecret{Name: short, Value: entry.value})
				}
				continue
			}
			if entry.result == "refused" && age < serverVaultRefusedStaleMax {
				// Refusals carry no secret value; serve stale-while-revalidate so
				// message send does not block on repeated remote 403/404 round-trips.
				if age >= serverVaultRefusedFresh {
					if _, already := serverVaultSecretRefreshing.LoadOrStore(cacheKey, struct{}{}); !already {
						go func(owner, cacheKey, name string, conn desktopConnection) {
							defer serverVaultSecretRefreshing.Delete(cacheKey)
							bgRound, bgCancel := context.WithTimeout(context.Background(), serverVaultRequestTimeout)
							started := time.Now()
							body, result := serverVaultGet(bgRound, owner, conn, "/api/vault/me/secret/"+url.PathEscape(name))
							bgCancel()
							logServerVault(owner, conn, "secret", name, result, started)
							var out struct {
								Value string `json:"value"`
							}
							if result == "ok" && (json.Unmarshal(body, &out) != nil || out.Value == "") {
								result = "refused"
							}
							switch result {
							case "ok":
								serverVaultSecretCache.Store(cacheKey, serverVaultSecretCached{at: time.Now(), result: "ok", value: out.Value})
							case "refused":
								serverVaultSecretCache.Store(cacheKey, serverVaultSecretCached{at: time.Now(), result: "refused"})
							}
						}(owner, cacheKey, name, p.conn)
					}
				}
				continue
			}
			serverVaultSecretCache.Delete(cacheKey)
		}
		body, result := answers.get(cacheKey, func() ([]byte, string) {
			started := time.Now()
			body, result := serverVaultGet(round, owner, p.conn, "/api/vault/me/secret/"+url.PathEscape(name))
			logServerVault(owner, p.conn, "secret", name, result, started)
			return body, result
		})
		var out struct {
			Value string `json:"value"`
		}
		if result == "ok" && (json.Unmarshal(body, &out) != nil || out.Value == "") {
			result = "refused"
		}
		switch result {
		case "ok":
			serverVaultSecretCache.Store(cacheKey, serverVaultSecretCached{at: time.Now(), result: "ok", value: out.Value})
			if !got[short] {
				got[short] = true
				have = append(have, resolvedSecret{Name: short, Value: out.Value})
			}
		case "refused":
			serverVaultSecretCache.Store(cacheKey, serverVaultSecretCached{at: time.Now(), result: "refused"})
		case "unreachable":
			if misses != nil {
				misses[short] = name + " comes from your company's server, which can't be reached right now. Try again when this Mac is online."
			}
		case "sign_in":
			if misses != nil {
				server := firstNonEmptyTrimmed(p.conn.Name, "your company's server")
				misses[short] = name + " may be in your Vault on " + server + ". Sign in to " + server + " again from Settings, then try again."
			}
		}
	}
	return have
}
