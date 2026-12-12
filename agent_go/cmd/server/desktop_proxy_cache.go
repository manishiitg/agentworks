package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	desktopProxyCacheFreshTTL       = 4 * time.Second
	desktopProxyCacheAvatarFreshTTL = 5 * time.Minute
	desktopProxyCacheStaleTTL       = 45 * time.Second
	desktopProxyCacheStaleErrTTL    = 3 * time.Minute
	desktopProxyCacheMaxBody        = 2 << 20  // 2 MiB max cached body
	desktopProxyCacheReadCap        = 32 << 20 // 32 MiB max passthrough body
	desktopProxyCacheMaxEntries     = 512
)

var errDesktopProxyRedirectRefused = errors.New("remote redirect refused")

type desktopProxyCacheEntry struct {
	owner      string
	connID     string
	path       string
	isAvatar   bool
	status     int
	headers    http.Header
	body       []byte
	storedAt   time.Time
	freshUntil time.Time
	staleUntil time.Time
	errUntil   time.Time
}

var desktopProxyCache = struct {
	sync.Mutex
	entries    map[string]desktopProxyCacheEntry
	gen        map[string]uint64    // owner+"\x00"+connID -> monotonic hard-invalidation generation
	staleAt    map[string]time.Time // owner+"\x00"+connID -> latest soft-stale mark timestamp
	refreshing map[string]bool
	flight     singleflight.Group
}{
	entries:    map[string]desktopProxyCacheEntry{},
	gen:        map[string]uint64{},
	staleAt:    map[string]time.Time{},
	refreshing: map[string]bool{},
}

func desktopProxyScopeKey(owner, connID string) string {
	return owner + "\x00" + connID
}

func desktopProxyCacheGen(owner, connID string) uint64 {
	desktopProxyCache.Lock()
	g := desktopProxyCache.gen[desktopProxyScopeKey(owner, connID)]
	desktopProxyCache.Unlock()
	return g
}

// invalidateDesktopProxyCache drops all cached proxy GET responses for
// (owner, connID) and bumps its generation so in-flight refreshes started
// before the invalidation cannot write stale responses back.
func invalidateDesktopProxyCache(owner, connID string) {
	if connID == "" {
		return
	}
	scope := desktopProxyScopeKey(owner, connID)
	desktopProxyCache.Lock()
	if owner == "" {
		for k, e := range desktopProxyCache.entries {
			if e.connID == connID {
				delete(desktopProxyCache.entries, k)
			}
		}
		for s := range desktopProxyCache.gen {
			if strings.HasSuffix(s, "\x00"+connID) {
				desktopProxyCache.gen[s]++
			}
		}
		// Ensure even an unseen scope for this connID bumps if owner is passed later.
		desktopProxyCache.gen["*\x00"+connID]++
	} else {
		desktopProxyCache.gen[scope]++
		for k, e := range desktopProxyCache.entries {
			if e.owner == owner && e.connID == connID {
				delete(desktopProxyCache.entries, k)
			}
		}
	}
	desktopProxyCache.Unlock()
	invalidateDesktopAgentNetworkCache(owner, connID)
}

// forgetDesktopInventory drops a connection's saved project list. A removed and re-added SSH machine keeps its
// connection ID, so without this the menu showed the list saved before the removal (up to 5 minutes old) until its
// next minute refresh.
func forgetDesktopInventory(owner, connID string) {
	dropped := 0
	desktopInventoryCacheMu.Lock()
	for key := range desktopInventoryCache {
		parts := strings.SplitN(key, "\x00", 3)
		if len(parts) == 3 && parts[1] == connID && (owner == "" || parts[0] == owner) {
			delete(desktopInventoryCache, key)
			dropped++
		}
	}
	desktopInventoryCacheMu.Unlock()
	if dropped > 0 {
		log.Printf("[CREW_CONNECTION] event=inventory_forgotten connection=%s entries=%d", connID, dropped)
	}
}

func invalidateDesktopProxyCacheForOwner(owner string) {
	if owner == "" {
		return
	}
	prefix := owner + "\x00"
	desktopProxyCache.Lock()
	for k, e := range desktopProxyCache.entries {
		if e.owner == owner {
			delete(desktopProxyCache.entries, k)
		}
	}
	for s := range desktopProxyCache.gen {
		if strings.HasPrefix(s, prefix) {
			desktopProxyCache.gen[s]++
		}
	}
	desktopProxyCache.Unlock()
	invalidateDesktopAgentNetworkCache(owner, "")
}

func desktopProxyPathMatchesPrefixes(path string, isAvatar bool, keepAvatars bool, prefixes []string) bool {
	if keepAvatars && isAvatar {
		return false
	}
	if len(prefixes) == 0 {
		return true
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// markDesktopProxyCacheStale expires freshUntil for matching entries without
// deleting their cached body/staleUntil/errUntil, so immediate event-triggered
// refetches return via SWR (<1ms) and coalesce a single background refresh
// instead of blocking every ~15s on a cold WAN round-trip.
func markDesktopProxyCacheStale(owner, connID string, prefixes ...string) {
	if connID == "" {
		return
	}
	now := time.Now()
	scope := desktopProxyScopeKey(owner, connID)
	desktopProxyCache.Lock()
	if owner == "" {
		desktopProxyCache.staleAt["*\x00"+connID] = now
		for s := range desktopProxyCache.staleAt {
			if strings.HasSuffix(s, "\x00"+connID) {
				desktopProxyCache.staleAt[s] = now
			}
		}
		for k, e := range desktopProxyCache.entries {
			if e.connID == connID && desktopProxyPathMatchesPrefixes(e.path, e.isAvatar, true, prefixes) {
				e.freshUntil = time.Time{}
				desktopProxyCache.entries[k] = e
			}
		}
	} else {
		desktopProxyCache.staleAt[scope] = now
		for k, e := range desktopProxyCache.entries {
			if e.owner == owner && e.connID == connID && desktopProxyPathMatchesPrefixes(e.path, e.isAvatar, true, prefixes) {
				e.freshUntil = time.Time{}
				desktopProxyCache.entries[k] = e
			}
		}
	}
	desktopProxyCache.Unlock()
}

// invalidateDesktopProxyCacheScoped hard-evicts matching entries (preserving
// 5-minute avatar caches when keepAvatars is true) and bumps the hard-invalidation
// generation so pre-invalidation in-flight fetches cannot write stale data back.
func invalidateDesktopProxyCacheScoped(owner, connID string, keepAvatars bool, prefixes ...string) {
	if connID == "" {
		return
	}
	scope := desktopProxyScopeKey(owner, connID)
	desktopProxyCache.Lock()
	if owner == "" {
		for k, e := range desktopProxyCache.entries {
			if e.connID == connID && desktopProxyPathMatchesPrefixes(e.path, e.isAvatar, keepAvatars, prefixes) {
				delete(desktopProxyCache.entries, k)
			}
		}
		for s := range desktopProxyCache.gen {
			if strings.HasSuffix(s, "\x00"+connID) {
				desktopProxyCache.gen[s]++
			}
		}
		desktopProxyCache.gen["*\x00"+connID]++
	} else {
		desktopProxyCache.gen[scope]++
		for k, e := range desktopProxyCache.entries {
			if e.owner == owner && e.connID == connID && desktopProxyPathMatchesPrefixes(e.path, e.isAvatar, keepAvatars, prefixes) {
				delete(desktopProxyCache.entries, k)
			}
		}
	}
	desktopProxyCache.Unlock()
}

// invalidateDesktopProxyCacheOnAuthStatus keeps a full connection cache wipe on
// 401 (expired/revoked session) and non-project 403s, while scoping a 403 on a
// single /api/crew-teams/{project}/... route to that project so one non-team
// remote project cannot evict healthy cached responses for other projects (#5871).
func invalidateDesktopProxyCacheOnAuthStatus(owner, connID, path string, statusCode int) {
	if statusCode == http.StatusUnauthorized {
		invalidateDesktopProxyCache(owner, connID)
		return
	}
	if statusCode != http.StatusForbidden {
		return
	}
	if strings.HasPrefix(path, "/api/crew-teams/") {
		rest := strings.TrimPrefix(path, "/api/crew-teams/")
		if project, _, ok := strings.Cut(rest, "/"); ok && project != "" {
			invalidateDesktopProxyCacheScoped(owner, connID, true, "/api/crew-teams/"+project+"/")
			return
		}
	}
	invalidateDesktopProxyCache(owner, connID)
}

func resetDesktopProxyCacheForTest() {
	desktopProxyCache.Lock()
	desktopProxyCache.entries = map[string]desktopProxyCacheEntry{}
	desktopProxyCache.gen = map[string]uint64{}
	desktopProxyCache.staleAt = map[string]time.Time{}
	desktopProxyCache.refreshing = map[string]bool{}
	desktopProxyCache.Unlock()
}

// isDesktopProxyCacheableGET returns (cacheable, isAvatar) for strict allowlisted
// idempotent UI-read proxy paths. Auth, vault, secrets, sessions, streams, and
// arbitrary paths are never cached.
func isDesktopProxyCacheableGET(r *http.Request, path string, isStream bool) (bool, bool) {
	if r == nil || r.Method != http.MethodGet || isStream {
		return false, false
	}
	if r.Header.Get("Range") != "" || r.Header.Get("Upgrade") != "" {
		return false, false
	}
	cc := strings.ToLower(r.Header.Get("Cache-Control"))
	if strings.Contains(cc, "no-store") || strings.Contains(cc, "no-cache") {
		return false, false
	}
	switch path {
	case "/api/header-summary",
		"/api/needs-you",
		"/api/chat-context",
		"/api/agent-directory",
		"/api/crew-dashboards",
		"/api/crew-teams":
		return true, false
	case "/api/account/avatar":
		return true, true
	}
	if strings.HasPrefix(path, "/api/account/avatars/") && strings.Count(path, "/") == 4 {
		return true, true
	}
	if strings.HasPrefix(path, "/api/crew-teams/") {
		parts := strings.Split(strings.TrimPrefix(path, "/api/crew-teams/"), "/")
		if len(parts) == 2 && parts[0] != "" {
			switch parts[1] {
			case "tab", "terminal-agents", "agent-forks", "checklists", "activity", "members", "chat-presence", "dashboards-tab":
				return true, false
			}
		}
	}
	if strings.HasPrefix(path, "/api/agent-profiles/") {
		parts := strings.Split(strings.TrimPrefix(path, "/api/agent-profiles/"), "/")
		if len(parts) == 2 && parts[0] != "" {
			switch parts[1] {
			case "side-chats", "chat-models", "own-shared-projects":
				return true, false
			}
		}
	}
	if strings.HasPrefix(path, "/api/crews/") {
		parts := strings.Split(strings.TrimPrefix(path, "/api/crews/"), "/")
		if len(parts) == 2 && parts[0] != "" && parts[1] == "panel" {
			return true, false
		}
	}
	return false, false
}

func desktopProxyCacheKey(owner string, c desktopConnection, r *http.Request, path string) string {
	return strings.Join([]string{
		owner,
		c.ID,
		c.Server,
		c.User.ID,
		path,
		r.URL.RawQuery,
		r.Header.Get("X-Session-ID"),
		r.Header.Get("Accept"),
	}, "\x00")
}

func cloneProxyHeaders(src http.Header) http.Header {
	dst := make(http.Header, len(src))
	for k, vals := range src {
		lower := strings.ToLower(k)
		// Strip hop-by-hop and sensitive headers before storing or replying.
		switch lower {
		case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
			"te", "trailer", "transfer-encoding", "upgrade",
			"x-renewed-token", "set-cookie", "x-agentworks-login", "content-length":
			continue
		}
		dst[k] = append([]string(nil), vals...)
	}
	return dst
}

func writeDesktopProxyCachedResponse(w http.ResponseWriter, entry desktopProxyCacheEntry, cacheState string) {
	for k, vals := range entry.headers {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	if cacheState != "" {
		w.Header().Set("X-AgentWorks-Proxy-Cache", cacheState)
	}
	w.WriteHeader(entry.status)
	_, _ = w.Write(entry.body)
}

func storeDesktopProxyCacheEntry(key, owner, connID, path string, fetchStartedAt time.Time, startGen, wildGen uint64, status int, headers http.Header, body []byte, isAvatar bool) {
	if status != http.StatusOK || len(body) > desktopProxyCacheMaxBody {
		return
	}
	ct := strings.ToLower(headers.Get("Content-Type"))
	if isAvatar {
		if !strings.HasPrefix(ct, "image/") && !strings.Contains(ct, "application/json") {
			return
		}
	} else if !strings.Contains(ct, "application/json") {
		return
	}
	scope := desktopProxyScopeKey(owner, connID)
	now := time.Now()
	freshTTL := desktopProxyCacheFreshTTL
	if isAvatar {
		freshTTL = desktopProxyCacheAvatarFreshTTL
	}
	staleTTL := desktopProxyCacheStaleTTL
	if staleTTL < freshTTL {
		staleTTL = freshTTL
	}
	errTTL := desktopProxyCacheStaleErrTTL
	if errTTL < staleTTL {
		errTTL = staleTTL
	}
	desktopProxyCache.Lock()
	defer desktopProxyCache.Unlock()
	if desktopProxyCache.gen[scope] != startGen || desktopProxyCache.gen["*\x00"+connID] != wildGen {
		return
	}
	for k, cached := range desktopProxyCache.entries {
		if now.After(cached.errUntil) {
			delete(desktopProxyCache.entries, k)
		}
	}
	if len(desktopProxyCache.entries) >= desktopProxyCacheMaxEntries {
		oldestKey := ""
		var oldestAt time.Time
		for k, cached := range desktopProxyCache.entries {
			if oldestKey == "" || cached.storedAt.Before(oldestAt) {
				oldestKey, oldestAt = k, cached.storedAt
			}
		}
		if oldestKey != "" {
			delete(desktopProxyCache.entries, oldestKey)
		}
	}
	freshUntil := now.Add(freshTTL)
	// If a soft-stale signal arrived while this fetch was already in flight,
	// still store the newer body (never discard it) but keep it marked stale so
	// the next poll picks up the post-event state via SWR.
	if !isAvatar {
		if st := desktopProxyCache.staleAt[scope]; st.After(fetchStartedAt) {
			freshUntil = time.Time{}
		} else if wst := desktopProxyCache.staleAt["*\x00"+connID]; wst.After(fetchStartedAt) {
			freshUntil = time.Time{}
		}
	}
	desktopProxyCache.entries[key] = desktopProxyCacheEntry{
		owner:      owner,
		connID:     connID,
		path:       path,
		isAvatar:   isAvatar,
		status:     status,
		headers:    cloneProxyHeaders(headers),
		body:       append([]byte(nil), body...),
		storedAt:   now,
		freshUntil: freshUntil,
		staleUntil: now.Add(staleTTL),
		errUntil:   now.Add(errTTL),
	}
}

type desktopProxyFetchResult struct {
	status  int
	headers http.Header
	body    []byte
	err     error
}

func fetchDesktopProxyGET(ctx context.Context, owner string, c desktopConnection, path, rawQuery string, origHeaders http.Header, transport *http.Transport) (res desktopProxyFetchResult) {
	started := time.Now()
	if c.Kind == desktopConnectionKindSSH {
		op := classifySSHProxyOp(http.MethodGet, path)
		defer func() {
			if res.err != nil && errors.Is(res.err, context.Canceled) {
				return
			}
			status := res.status
			if status == 0 && res.err != nil {
				status = http.StatusBadGateway
			}
			sshProxyLatency.record(c.ID, op, status, time.Since(started), isSSHProxyTimeout(res.err, res.status))
		}()
	}
	target, err := url.Parse(c.Server)
	if err != nil {
		return desktopProxyFetchResult{err: err}
	}
	u := *target
	u.Path = path
	u.RawPath = ""
	u.RawQuery = rawQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return desktopProxyFetchResult{err: err}
	}
	req.Host = target.Host
	for k, vals := range origHeaders {
		lower := strings.ToLower(k)
		if lower == "cookie" || lower == "origin" || lower == "referer" || lower == "authorization" ||
			lower == "host" || lower == "accept-encoding" ||
			strings.HasPrefix(lower, "x-") || strings.HasPrefix(lower, "sec-") {
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	setCrewMacPair(req.Header, owner, c, path)
	for _, key := range []string{"X-Chat-Input", "X-Chat-Dictated", "X-Session-ID", "X-Client-Submitted-At", "X-Conversation-Continuation", "X-Queued-Chat-Delivery"} {
		if value := origHeaders.Get(key); value != "" {
			req.Header.Set(key, value)
		}
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return desktopProxyFetchResult{err: err}
	}
	defer resp.Body.Close()

	clearDesktopProxyUnreachable(c.ID)
	if e := saveRenewedDesktopToken(owner, c, resp.Header.Get("X-Renewed-Token")); e != nil {
		return desktopProxyFetchResult{err: e}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != http.StatusNotModified {
		log.Printf("[CREW_CONNECTION] event=proxy_refused connection=%s path=%q status=%d reason=redirect_refused", c.ID, path, resp.StatusCode)
		return desktopProxyFetchResult{err: errDesktopProxyRedirectRefused}
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, desktopProxyCacheReadCap))
	if readErr != nil {
		return desktopProxyFetchResult{err: readErr}
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		invalidateDesktopProxyCacheOnAuthStatus(owner, c.ID, path, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusOK && IsLocalMode() && strings.HasPrefix(path, "/api/crew-teams/") && strings.HasSuffix(path, "/terminal-agents") {
		project := strings.TrimSuffix(strings.TrimPrefix(path, "/api/crew-teams/"), "/terminal-agents")
		body = filterPairedClaudeMenu(ctx, owner, c.Server, project, body)
	}
	return desktopProxyFetchResult{
		status:  resp.StatusCode,
		headers: cloneProxyHeaders(resp.Header),
		body:    body,
	}
}

// serveDesktopProxyCachedGET handles allowlisted read-only GETs with per-caller
// singleflight coalescing, short-TTL SWR, and stale-on-502 fallback.
func serveDesktopProxyCachedGET(w http.ResponseWriter, r *http.Request, owner string, c desktopConnection, path string, isAvatar bool, transport *http.Transport) {
	cacheKey := desktopProxyCacheKey(owner, c, r, path)
	now := time.Now()
	desktopProxyCache.Lock()
	entry, found := desktopProxyCache.entries[cacheKey]
	if found && now.Before(entry.freshUntil) {
		desktopProxyCache.Unlock()
		if c.Kind == desktopConnectionKindSSH {
			sshProxyLatency.recordCacheHit(c.ID, classifySSHProxyOp(r.Method, path))
		}
		writeDesktopProxyCachedResponse(w, entry, "hit")
		return
	}
	if found && now.Before(entry.staleUntil) {
		shouldRefresh := !desktopProxyCache.refreshing[cacheKey]
		if shouldRefresh {
			desktopProxyCache.refreshing[cacheKey] = true
		}
		desktopProxyCache.Unlock()
		if shouldRefresh {
			origHeaders := r.Header.Clone()
			rawQuery := r.URL.RawQuery
			go func() {
				defer func() {
					desktopProxyCache.Lock()
					delete(desktopProxyCache.refreshing, cacheKey)
					desktopProxyCache.Unlock()
				}()
				allowed, releaseProbe := desktopProxyTryAcquire(c.ID)
				if !allowed {
					return
				}
				if releaseProbe != nil {
					defer releaseProbe()
				}
				fetchStartedAt := time.Now()
				startGen := desktopProxyCacheGen(owner, c.ID)
				wildGen := desktopProxyCacheGen("*", c.ID)
				bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				res := fetchDesktopProxyGET(bgCtx, owner, c, path, rawQuery, origHeaders, transport)
				if res.err != nil {
					if !errors.Is(res.err, context.Canceled) && !errors.Is(res.err, errDesktopProxyRedirectRefused) {
						markDesktopProxyFailed(c.ID, path, res.err)
					}
					return
				}
				storeDesktopProxyCacheEntry(cacheKey, owner, c.ID, path, fetchStartedAt, startGen, wildGen, res.status, res.headers, res.body, isAvatar)
			}()
		}
		if c.Kind == desktopConnectionKindSSH {
			sshProxyLatency.recordCacheHit(c.ID, classifySSHProxyOp(r.Method, path))
		}
		writeDesktopProxyCachedResponse(w, entry, "stale")
		return
	}
	hasErrFallback := found && now.Before(entry.errUntil)
	desktopProxyCache.Unlock()

	allowed, releaseProbe := desktopProxyTryAcquire(c.ID)
	if !allowed {
		if hasErrFallback {
			if c.Kind == desktopConnectionKindSSH {
				sshProxyLatency.recordCacheHit(c.ID, classifySSHProxyOp(r.Method, path))
			}
			writeDesktopProxyCachedResponse(w, entry, "stale-error")
			return
		}
		logOnChange("proxy_cooldown|"+c.ID, "[CREW_CONNECTION] event=proxy_cooldown connection=%s reason=unreachable_cooldown", c.ID)
		http.Error(w, `{"error":"Cannot reach this server. Your other connections are still available."}`, 502)
		return
	}
	if releaseProbe != nil {
		defer releaseProbe()
	}

	origHeaders := r.Header.Clone()
	rawQuery := r.URL.RawQuery
	ch := desktopProxyCache.flight.DoChan(cacheKey, func() (any, error) {
		fetchStartedAt := time.Now()
		startGen := desktopProxyCacheGen(owner, c.ID)
		wildGen := desktopProxyCacheGen("*", c.ID)
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 12*time.Second)
		defer cancel()
		res := fetchDesktopProxyGET(runCtx, owner, c, path, rawQuery, origHeaders, transport)
		if res.err == nil {
			storeDesktopProxyCacheEntry(cacheKey, owner, c.ID, path, fetchStartedAt, startGen, wildGen, res.status, res.headers, res.body, isAvatar)
		}
		return res, nil
	})
	select {
	case sfRes := <-ch:
		res := sfRes.Val.(desktopProxyFetchResult)
		if errors.Is(res.err, errDesktopProxyRedirectRefused) {
			http.Error(w, `{"error":"Cannot reach this server. Your other connections are still available."}`, 502)
			return
		}
		if res.err != nil || res.status == http.StatusBadGateway || res.status == http.StatusServiceUnavailable || res.status == http.StatusGatewayTimeout {
			if res.err != nil && r.Context().Err() == nil && !errors.Is(res.err, context.Canceled) {
				markDesktopProxyFailed(c.ID, path, res.err)
				logOnChange("proxy_err|"+c.ID, "[CREW_CONNECTION] event=proxy_failed connection=%s path=%q err=%v", c.ID, path, res.err)
			}
			if hasErrFallback {
				writeDesktopProxyCachedResponse(w, entry, "stale-error")
				return
			}
			if res.err != nil {
				http.Error(w, `{"error":"Cannot reach this server. Your other connections are still available."}`, 502)
				return
			}
		}
		for k, vals := range res.headers {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.Header().Set("X-AgentWorks-Proxy-Cache", "miss")
		w.WriteHeader(res.status)
		_, _ = w.Write(res.body)
	case <-r.Context().Done():
		return
	}
}

// desktopLiveInvalidatingWriter wraps a proxied /api/live SSE response so
// upstream change or resync frames invalidate only the affected cached proxy
// GETs (and use soft-stale SWR for scoped change kinds instead of hard-wiping
// the whole connection cache on every live tick).
type desktopLiveInvalidatingWriter struct {
	http.ResponseWriter
	owner  string
	connID string
	buf    []byte
}

func (w *desktopLiveInvalidatingWriter) handleSSEFrame(frame []byte) {
	var eventName string
	var dataParts [][]byte
	for _, rawLine := range bytes.Split(frame, []byte("\n")) {
		line := bytes.TrimSuffix(rawLine, []byte("\r"))
		if bytes.HasPrefix(line, []byte("event:")) {
			eventName = strings.TrimSpace(string(line[len("event:"):]))
		} else if bytes.HasPrefix(line, []byte("data:")) {
			dataParts = append(dataParts, bytes.TrimSpace(line[len("data:"):]))
		}
	}
	switch eventName {
	case "resync":
		invalidateDesktopProxyCacheScoped(w.owner, w.connID, true)
	case "change":
		var payload struct {
			Kind string `json:"kind"`
		}
		if len(dataParts) > 0 {
			_ = json.Unmarshal(bytes.Join(dataParts, []byte("\n")), &payload)
		}
		switch strings.TrimSpace(payload.Kind) {
		case "":
			// Generic/unspecified change event: hard-evict non-avatar entries.
			invalidateDesktopProxyCacheScoped(w.owner, w.connID, true)
		case "sound_alert", "ui_control", "browser", "appearance", "menu_filter":
			// UI-local signals that never change allowlisted proxy GET payloads.
			return
		case "crew_panel":
			markDesktopProxyCacheStale(w.owner, w.connID, "/api/crews/", "/api/crew-dashboards")
		case "sessions", "schedules", "notifications", "human_inputs", "agent_groups", "plan", "report", "account_limits", "vault_connections":
			markDesktopProxyCacheStale(w.owner, w.connID,
				"/api/header-summary", "/api/needs-you", "/api/chat-context",
				"/api/agent-directory", "/api/agent-profiles/", "/api/crew-teams/")
		default:
			markDesktopProxyCacheStale(w.owner, w.connID)
		}
	}
}

func (w *desktopLiveInvalidatingWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		const maxSSEFrameBuf = 16 << 10
		w.buf = append(w.buf, p...)
		for {
			idx := bytes.Index(w.buf, []byte("\n\n"))
			sepLen := 2
			if crlf := bytes.Index(w.buf, []byte("\r\n\r\n")); crlf >= 0 && (idx < 0 || crlf < idx) {
				idx = crlf
				sepLen = 4
			}
			if idx < 0 {
				break
			}
			frame := w.buf[:idx]
			w.handleSSEFrame(frame)
			w.buf = append(w.buf[:0], w.buf[idx+sepLen:]...)
		}
		if len(w.buf) > maxSSEFrameBuf {
			// Oversized incomplete frame: fall back to soft-stale and trim buffer.
			if bytes.Contains(w.buf, []byte("event: resync")) || bytes.Contains(w.buf, []byte("event:resync")) {
				invalidateDesktopProxyCacheScoped(w.owner, w.connID, true)
			} else if bytes.Contains(w.buf, []byte("event: change")) || bytes.Contains(w.buf, []byte("event:change")) {
				markDesktopProxyCacheStale(w.owner, w.connID)
			}
			w.buf = w.buf[:0]
		}
	}
	return w.ResponseWriter.Write(p)
}

func (w *desktopLiveInvalidatingWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *desktopLiveInvalidatingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
