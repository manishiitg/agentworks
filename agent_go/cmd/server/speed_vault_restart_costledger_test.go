package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	baseevents "github.com/manishiitg/mcpagent/events"
)

func TestServerVaultSelectedCachesHitsAndRefusals(t *testing.T) {
	desktopTestEnvironment(t)
	docsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	resetServerVaultSecretCache()
	t.Cleanup(resetServerVaultSecretCache)

	var okCalls atomic.Int32
	var refusedCalls atomic.Int32
	var allowRefused atomic.Bool
	var revokeOK atomic.Bool

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/vault/me/secret/VLT_TEST1__API_KEY":
			okCalls.Add(1)
			if revokeOK.Load() {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"value": "secret-val-1"})
		case "/api/vault/me/secret/VLT_TEST1__MISSING_KEY":
			refusedCalls.Add(1)
			if allowRefused.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{"value": "now-allowed"})
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	const owner = "alice"
	const projectID = "vault-cache-proj"
	const connID = "conn-vault-cache"
	if err := os.MkdirAll(filepath.Join(docsDir, "Crew", projectID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: projectID, ProjectID: projectID, OwnerID: owner}); err != nil {
		t.Fatal(err)
	}
	if err := writeDesktopConnections(owner, []desktopConnection{{ID: connID, Name: "Company", Server: remote.URL, Token: "tok"}}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(projectID, crewroot.SyncBinding{
		Mode:          "relay",
		PairID:        "pair-vault-cache",
		Side:          "local",
		Editing:       "local",
		ConnectionID:  connID,
		PeerProjectID: "remote-proj",
		PeerServer:    remote.URL,
	}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	folder := "Crew/" + projectID
	if _, paired, err := pairedServerCrewFor(owner, folder); err != nil || !paired {
		t.Fatalf("pairedServerCrewFor fixture failed: paired=%v err=%v", paired, err)
	}
	sel := []string{"VLT_TEST1__API_KEY", "VLT_TEST1__MISSING_KEY"}

	// First call fetches both from remote.
	got1 := api.addServerVaultSelected(context.Background(), owner, folder, nil, &sel)
	if len(got1) != 1 || got1[0].Name != "API_KEY" || got1[0].Value != "secret-val-1" {
		t.Fatalf("first call got=%+v", got1)
	}
	if okCalls.Load() != 1 || refusedCalls.Load() != 1 {
		t.Fatalf("expected 1 ok and 1 refused remote call, got ok=%d refused=%d", okCalls.Load(), refusedCalls.Load())
	}

	// Second call within TTL hits memory cache for both ok and refused (0 remote calls).
	got2 := api.addServerVaultSelected(context.Background(), owner, folder, nil, &sel)
	if len(got2) != 1 || got2[0].Value != "secret-val-1" {
		t.Fatalf("second call got=%+v", got2)
	}
	if okCalls.Load() != 1 || refusedCalls.Load() != 1 {
		t.Fatalf("expected cached hit with 0 new calls, got ok=%d refused=%d", okCalls.Load(), refusedCalls.Load())
	}

	// Expire ok cache entry (>30s) -> must refetch synchronously.
	okKey := owner + "|" + connID + "|VLT_TEST1__API_KEY"
	serverVaultSecretCache.Store(okKey, serverVaultSecretCached{
		at:     time.Now().Add(-serverVaultSecretFresh - time.Second),
		result: "ok",
		value:  "stale-val",
	})
	got3 := api.addServerVaultSelected(context.Background(), owner, folder, nil, &sel)
	if len(got3) != 1 || got3[0].Value != "secret-val-1" {
		t.Fatalf("expired ok refetch got=%+v", got3)
	}
	if okCalls.Load() != 2 {
		t.Fatalf("expected 2nd ok call after TTL expiry, got %d", okCalls.Load())
	}

	// Age refused cache entry past fresh (>60s, <10m) while server now allows it ->
	// returns immediately without blocking and refreshes in background.
	refKey := owner + "|" + connID + "|VLT_TEST1__MISSING_KEY"
	allowRefused.Store(true)
	serverVaultSecretCache.Store(refKey, serverVaultSecretCached{
		at:     time.Now().Add(-serverVaultRefusedFresh - time.Second),
		result: "refused",
	})
	_ = api.addServerVaultSelected(context.Background(), owner, folder, nil, &sel)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if refusedCalls.Load() >= 2 {
			if v, ok := serverVaultSecretCache.Load(refKey); ok && v.(serverVaultSecretCached).result == "ok" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	got4 := api.addServerVaultSelected(context.Background(), owner, folder, nil, &sel)
	foundAllowed := false
	for _, s := range got4 {
		if s.Name == "MISSING_KEY" && s.Value == "now-allowed" {
			foundAllowed = true
		}
	}
	if !foundAllowed {
		t.Fatalf("expected background refresh to promote refused secret to ok, got=%+v", got4)
	}

	// Revoked secret after TTL expiry must NEVER return a stale cached value (#5290).
	revokeOK.Store(true)
	serverVaultSecretCache.Store(okKey, serverVaultSecretCached{
		at:     time.Now().Add(-serverVaultSecretFresh - time.Second),
		result: "ok",
		value:  "revoked-stale-val",
	})
	got5 := api.addServerVaultSelected(context.Background(), owner, folder, nil, &sel)
	for _, s := range got5 {
		if s.Name == "API_KEY" {
			t.Fatalf("revoked secret leaked from expired cache: %+v", got5)
		}
	}
	if okCalls.Load() != 3 {
		t.Fatalf("expected synchronous revocation recheck (3rd ok call), got %d", okCalls.Load())
	}
}

func TestStoredRestartInterruptionAndSupersededDoNotHydrateColdSessions(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "events.db")
	journal, err := storeevents.OpenSQLiteEventJournal(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteEventJournal: %v", err)
	}
	now := time.Now()
	appendUserMessage := func(sid string) {
		ev := storeevents.Event{
			ID:        sid + "-user-" + time.Now().Format("150405.000000000"),
			Type:      "user_message",
			Timestamp: now,
		}
		if _, _, err := journal.Append(sid, ev); err != nil {
			t.Fatalf("Append(%s,user_message): %v", sid, err)
		}
	}
	appendCompletion := func(sid, source string) {
		completion := baseevents.NewUnifiedCompletionEvent("coding_agent", "retained", "", "", "completed", 0, 1)
		completion.SessionID = sid
		completion.Metadata["source"] = source
		ev := storeevents.Event{
			ID:        sid + "-done-" + time.Now().Format("150405.000000000"),
			Type:      "unified_completion",
			Timestamp: now,
			Data: &baseevents.AgentEvent{
				Type: baseevents.EventType("unified_completion"),
				Data: completion,
			},
		}
		if _, _, err := journal.Append(sid, ev); err != nil {
			t.Fatalf("Append(%s,unified_completion): %v", sid, err)
		}
	}

	const (
		sidRestart = "cold-restart-interrupted"
		sidDone    = "cold-normal-done"
		sidOpen    = "cold-open-turn"
	)
	appendUserMessage(sidRestart)
	appendCompletion(sidRestart, "app_restart")

	appendUserMessage(sidDone)
	appendCompletion(sidDone, "normal")

	appendUserMessage(sidOpen)

	// Fresh EventStore over the same journal: all 3 sessions are cold (not in RAM).
	es := storeevents.NewEventStore(1000)
	defer es.Stop()
	defer journal.Close()
	es.SetDurableJournal(journal)

	api := &StreamingAPI{eventStore: es}

	if !api.storedRestartInterruption(sidRestart) {
		t.Fatalf("expected storedRestartInterruption(%s)=true", sidRestart)
	}
	if api.storedRestartInterruption(sidDone) {
		t.Fatalf("expected storedRestartInterruption(%s)=false", sidDone)
	}
	if api.storedRestartInterruption(sidOpen) {
		t.Fatalf("expected storedRestartInterruption(%s)=false", sidOpen)
	}

	if api.restartContinueSuperseded(sidRestart) {
		t.Fatalf("expected restartContinueSuperseded(%s)=false", sidRestart)
	}
	if !api.restartContinueSuperseded(sidDone) {
		t.Fatalf("expected restartContinueSuperseded(%s)=true", sidDone)
	}
	if api.restartContinueSuperseded(sidOpen) {
		t.Fatalf("expected restartContinueSuperseded(%s)=false", sidOpen)
	}

	for _, sid := range []string{sidRestart, sidDone, sidOpen} {
		if _, inMem := es.LastSequenceNoHydrate(sid); inMem {
			t.Fatalf("session %s was hydrated into RAM by restart check", sid)
		}
	}
	// Sanity-check the test helper strings import is used.
	if !strings.HasPrefix(sidRestart, "cold-") {
		t.Fatal("unexpected session prefix")
	}
}

// A selected secret ID the server says does not exist (404) is asked again once an hour, not every minute, and the
// selection is kept (team health 15 Dec: ~700 404s a day for 4 IDs left in one project's selection). A 403 keeps the
// 1-minute re-check; a change to the selection asks again at once.
func TestServerVaultNotFoundSecretBacksOffHourly(t *testing.T) {
	desktopTestEnvironment(t)
	docsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	resetServerVaultSecretCache()
	t.Cleanup(resetServerVaultSecretCache)

	var goneCalls, deniedCalls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/vault/me/secret/VLT_TEST2__GONE_KEY":
			goneCalls.Add(1)
			http.NotFound(w, r)
		case "/api/vault/me/secret/VLT_TEST2__DENIED_KEY":
			deniedCalls.Add(1)
			w.WriteHeader(http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	const owner = "alice"
	const projectID = "vault-404-proj"
	const connID = "conn-vault-404"
	if err := os.MkdirAll(filepath.Join(docsDir, "Crew", projectID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: projectID, ProjectID: projectID, OwnerID: owner}); err != nil {
		t.Fatal(err)
	}
	if err := writeDesktopConnections(owner, []desktopConnection{{ID: connID, Name: "Company", Server: remote.URL, Token: "tok"}}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(projectID, crewroot.SyncBinding{
		Mode: "relay", PairID: "pair-vault-404", Side: "local", Editing: "local",
		ConnectionID: connID, PeerProjectID: "remote-proj", PeerServer: remote.URL,
	}); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	folder := "Crew/" + projectID
	logs := captureLogs(t)
	sel := []string{"VLT_TEST2__GONE_KEY", "VLT_TEST2__DENIED_KEY"}
	ask := func() { _ = api.addServerVaultSelected(context.Background(), owner, folder, nil, &sel) }
	waitFor := func(counter *atomic.Int32, want int32) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for counter.Load() < want && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := counter.Load(); got != want {
			t.Fatalf("server calls = %d, want %d", got, want)
		}
	}

	ask()
	if goneCalls.Load() != 1 || deniedCalls.Load() != 1 {
		t.Fatalf("first turn: gone=%d denied=%d, want 1 and 1", goneCalls.Load(), deniedCalls.Load())
	}
	goneKey := owner + "|" + connID + "|VLT_TEST2__GONE_KEY"
	deniedKey := owner + "|" + connID + "|VLT_TEST2__DENIED_KEY"
	// Two minutes later: the 403 is re-checked (in the background), the 404 is not.
	for _, key := range []string{goneKey, deniedKey} {
		v, _ := serverVaultSecretCache.Load(key)
		entry := v.(serverVaultSecretCached)
		entry.at = time.Now().Add(-2 * time.Minute)
		serverVaultSecretCache.Store(key, entry)
	}
	ask()
	waitFor(&deniedCalls, 2)
	if goneCalls.Load() != 1 {
		t.Fatalf("a 404 was re-asked within the hour: %d calls", goneCalls.Load())
	}
	if n := strings.Count(logs.String(), "event=not_found_backoff "); n != 1 || !strings.Contains(logs.String(), "secret_id=VLT_TEST2__GONE_KEY status=404 next_check_s=3600") {
		t.Fatalf("want one not_found_backoff line for the 404 only, got %d in:\n%s", n, logs.String())
	}
	if !slices.Equal(sel, []string{"VLT_TEST2__GONE_KEY", "VLT_TEST2__DENIED_KEY"}) {
		t.Fatalf("the selection must be kept, got %v", sel)
	}

	// After an hour: one re-check, in the background.
	v, _ := serverVaultSecretCache.Load(goneKey)
	entry := v.(serverVaultSecretCached)
	entry.at = time.Now().Add(-serverVaultNotFoundBackoff - time.Second)
	serverVaultSecretCache.Store(goneKey, entry)
	ask()
	waitFor(&goneCalls, 2)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, busy := serverVaultSecretRefreshing.Load(goneKey); !busy {
			break
		}
	}

	// The selection changes: the 404 is asked again at once.
	sel = []string{"VLT_TEST2__GONE_KEY"}
	ask()
	if goneCalls.Load() != 3 {
		t.Fatalf("after the selection changed: %d calls, want 3", goneCalls.Load())
	}
	if !strings.Contains(logs.String(), "event=not_found_backoff_reset user=alice") {
		t.Fatalf("selection change did not log the reset:\n%s", logs.String())
	}
}
