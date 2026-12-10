package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// #6839: readDesktopConnectionInventory skips the 5s sshTunnels.WaitReady block
// when the SSH tunnel is already offline/errored instead of stalling every cold read.
func TestDesktopConnectionInventorySkipsWaitReadyWhenSSHTunnelOffline(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)

	owner := GetDefaultUserID()
	connID := "11223344556677881122334455667788"
	conn := desktopConnection{
		ID:     connID,
		Name:   "offline-box",
		Server: "ssh://dev@example.com",
		Kind:   desktopConnectionKindSSH,
		SSH:    &desktopSSHConfig{Target: "dev@example.com"},
		User:   UserInfo{ID: owner, Username: "dev"},
	}
	if err := writeDesktopConnections(owner, []desktopConnection{conn}); err != nil {
		t.Fatal(err)
	}
	// Put tunnel entry in offline state with an unclosed readyCh (previously caused a 5s WaitReady hang).
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:      connID,
		state:   "offline",
		lastErr: "connection refused",
		readyCh: make(chan struct{}),
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
	})

	router := mux.NewRouter()
	router.HandleFunc("/api/desktop-connections/{connection}/inventory", f.API.handleDesktopConnectionInventory).Methods("GET")

	started := time.Now()
	req := httptest.NewRequest(http.MethodGet, "/api/desktop-connections/"+connID+"/inventory", nil).WithContext(f.Ctx(owner))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	elapsed := time.Since(started)

	if elapsed >= 2*time.Second {
		t.Fatalf("offline SSH inventory blocked for %v, expected immediate skip of 5s WaitReady", elapsed)
	}
}

// #6839: company-apps reads stay live (no response caching) while short-circuiting
// unreachable servers during failure backoff instead of repeating 10s timeouts.
func TestCompanyAppsLiveReadsAndUnreachableCooldown(t *testing.T) {
	resetCompanyAppsCooldownForTest()
	t.Cleanup(resetCompanyAppsCooldownForTest)

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(personCompanyAppsView{
			Apps: []personCompanyApp{{Name: "Slack", State: "connected", ConnectionID: "c1"}},
		})
	}))
	defer srv.Close()

	src := companyAppsServer{
		conn:   desktopConnection{ID: "conn-apps-1", Name: "company", Server: srv.URL, Token: "tok"},
		crewID: "crew-1",
	}

	// 1. Live reads stay live (no response caching).
	view, res, skipped := src.fetchListWithCooldown(context.Background(), "u1")
	if res != "ok" || skipped || len(view.Apps) != 1 || hits.Load() != 1 {
		t.Fatalf("first live fetch = (res=%q skipped=%v apps=%d hits=%d)", res, skipped, len(view.Apps), hits.Load())
	}
	_, res, skipped = src.fetchListWithCooldown(context.Background(), "u1")
	if res != "ok" || skipped || hits.Load() != 2 {
		t.Fatalf("second live fetch = (res=%q skipped=%v hits=%d), want live hit 2", res, skipped, hits.Load())
	}

	// 2. Unreachable server enters backoff so subsequent reads return immediately without dialing.
	srv.Close()
	_, res, skipped = src.fetchListWithCooldown(context.Background(), "u1")
	if res != "unreachable" || skipped {
		t.Fatalf("expected unreachable dial failure, got (res=%q skipped=%v)", res, skipped)
	}
	started := time.Now()
	_, res, skipped = src.fetchListWithCooldown(context.Background(), "u1")
	if res != "unreachable" || !skipped || time.Since(started) >= 200*time.Millisecond {
		t.Fatalf("cooldown fetch = (res=%q skipped=%v elapsed=%v), want immediate cooldown skip", res, skipped, time.Since(started))
	}

	// 3. Clearing cooldown (e.g. after Connect) allows dialing again.
	clearCompanyAppsCooldown("u1", "conn-apps-1")
	_, res, skipped = src.fetchListWithCooldown(context.Background(), "u1")
	if res != "unreachable" || skipped {
		t.Fatalf("post-clear fetch = (res=%q skipped=%v), want dial attempt", res, skipped)
	}
}

// #6839: a failed/timed-out remote directory fetch enters failure backoff so
// back-to-back calls do not stall for 4s repeatedly.
func TestDesktopAgentNetworkFailureBackoffSkipsRepeatStalls(t *testing.T) {
	resetDesktopAgentNetworkCacheForTest()
	t.Cleanup(resetDesktopAgentNetworkCacheForTest)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	badURL := srv.URL
	srv.Close()

	conn := desktopConnection{
		ID:     "conn-net-fail",
		Name:   "dead-remote",
		Server: badURL,
		Token:  "tok",
		User:   UserInfo{ID: "u1"},
	}

	rows, ok := desktopAgentNetworkRowsForConnection(context.Background(), "u1", conn)
	if ok || len(rows) != 0 {
		t.Fatalf("expected failure on dead server, got (rows=%d, ok=%v)", len(rows), ok)
	}

	cacheKey := "u1\x00" + conn.ID + "\x00" + conn.Server + "\x00" + conn.User.ID
	desktopAgentNetworkCache.Lock()
	until := desktopAgentNetworkCache.failUntil[cacheKey]
	desktopAgentNetworkCache.Unlock()
	if !time.Now().Before(until) {
		t.Fatalf("expected failUntil in the future after failure, got %v", until)
	}
}
