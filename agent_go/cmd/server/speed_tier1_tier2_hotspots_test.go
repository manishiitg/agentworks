package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

func TestProcessMonitorCostCacheSurvivesStreamingSequenceChurn(t *testing.T) {
	resetProcessMonitorCachesForTest()
	ledger, err := costledger.NewSQLiteLedger(filepath.Join(t.TempDir(), "pm-cache.db"))
	if err != nil {
		t.Fatalf("NewSQLiteLedger: %v", err)
	}
	defer ledger.Close()

	now := time.Now().UTC()
	if err := ledger.Append(costledger.Entry{
		EventID:          "pm-stream-1",
		IdempotencyKey:   "pm-stream-1",
		Timestamp:        now,
		SessionID:        "sess-stream",
		UserID:           "user-1",
		Provider:         "anthropic",
		ModelID:          "claude-sonnet-4-5",
		PromptTokens:     1000,
		CompletionTokens: 200,
		LLMCallCount:     1,
		TotalCostUSD:     0.12,
		BillingBasis:     "provider_actual",
	}); err != nil {
		t.Fatalf("ledger.Append: %v", err)
	}

	es := events.NewEventStore(50)
	defer es.Stop()
	api := &StreamingAPI{costLedger: ledger, eventStore: es}
	started := now.Add(-1 * time.Minute)
	newInfo := func() *ActiveSessionInfo {
		return &ActiveSessionInfo{
			SessionID:    "sess-stream",
			Status:       "running",
			LastActivity: now,
			RuntimeState: &RuntimeSnapshot{StartedAt: started},
		}
	}

	info1 := newInfo()
	api.populateProcessMonitorTelemetry(info1)
	if info1.TurnCount != 1 || info1.TotalTokens != 1200 {
		t.Fatalf("first populate = turns:%d tokens:%d, want 1/1200", info1.TurnCount, info1.TotalTokens)
	}
	firstSnapRaw, ok := processMonitorCostCache.Load("sess-stream")
	if !ok {
		t.Fatal("expected processMonitorCostCache entry")
	}
	firstFetchedAt := firstSnapRaw.(processMonitorCostSnapshot).fetchedAt

	// Advance streaming event sequence without changing cost ledger.
	for i := 0; i < 10; i++ {
		es.AddEvent("sess-stream", events.Event{ID: "chunk-" + string(rune('a'+i)), Type: "streaming_chunk", Timestamp: now})
	}
	time.Sleep(5 * time.Millisecond)

	info2 := newInfo()
	api.populateProcessMonitorTelemetry(info2)
	secondSnapRaw, _ := processMonitorCostCache.Load("sess-stream")
	if !secondSnapRaw.(processMonitorCostSnapshot).fetchedAt.Equal(firstFetchedAt) {
		t.Fatal("processMonitorCostCache busted on streaming sequence churn despite unchanged ledgerRev")
	}

	// Recording a new cost row must advance ledgerRev and refresh immediately.
	if err := ledger.Append(costledger.Entry{
		EventID:          "pm-stream-2",
		IdempotencyKey:   "pm-stream-2",
		Timestamp:        now.Add(time.Second),
		SessionID:        "sess-stream",
		UserID:           "user-1",
		Provider:         "anthropic",
		ModelID:          "claude-sonnet-4-5",
		PromptTokens:     2000,
		CompletionTokens: 300,
		LLMCallCount:     1,
		TotalCostUSD:     0.25,
		BillingBasis:     "provider_actual",
	}); err != nil {
		t.Fatalf("ledger.Append(2): %v", err)
	}
	info3 := newInfo()
	api.populateProcessMonitorTelemetry(info3)
	if info3.TurnCount != 2 || info3.TotalTokens != 3500 {
		t.Fatalf("after append populate = turns:%d tokens:%d, want 2/3500", info3.TurnCount, info3.TotalTokens)
	}
}

func TestServerVaultSecretSWRAndConnectionInvalidation(t *testing.T) {
	resetServerVaultSecretCache()
	t.Cleanup(resetServerVaultSecretCache)
	macCompanyKeysCache.Range(func(k, _ any) bool {
		macCompanyKeysCache.Delete(k)
		return true
	})

	ownerA := "owner-swr-a"
	ownerB := "owner-swr-b"
	serverVaultSecretCache.Store(ownerA+"|conn-1|SECRET_A", serverVaultSecretCached{
		at:     time.Now().Add(-2 * time.Minute),
		result: "ok",
		value:  "val-a",
	})
	serverVaultSecretCache.Store(ownerB+"|conn-1|SECRET_B", serverVaultSecretCached{
		at:     time.Now(),
		result: "ok",
		value:  "val-b",
	})
	macCompanyKeysCache.Store(ownerA+"|conn-1", macCompanyKeysCached{
		at:   time.Now(),
		keys: []resolvedSecret{{Name: "CO_A", Value: "v"}},
	})
	macCompanyKeysCache.Store(ownerB+"|conn-1", macCompanyKeysCached{
		at:   time.Now(),
		keys: []resolvedSecret{{Name: "CO_B", Value: "v"}},
	})

	invalidateServerVaultCachesForOwner(ownerA)

	if _, ok := serverVaultSecretCache.Load(ownerA + "|conn-1|SECRET_A"); ok {
		t.Fatal("expected ownerA secret cache entry to be invalidated")
	}
	if _, ok := macCompanyKeysCache.Load(ownerA + "|conn-1"); ok {
		t.Fatal("expected ownerA company keys cache entry to be invalidated")
	}
	if _, ok := serverVaultSecretCache.Load(ownerB + "|conn-1|SECRET_B"); !ok {
		t.Fatal("expected ownerB secret cache entry to remain intact")
	}
	if _, ok := macCompanyKeysCache.Load(ownerB + "|conn-1"); !ok {
		t.Fatal("expected ownerB company keys cache entry to remain intact")
	}
}

func TestVaultPermittedSecretNamesRequestMemo(t *testing.T) {
	var hits atomic.Int32
	vaultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"secrets":[{"name":"API_A"},{"name":"API_B"}]}`))
	}))
	defer vaultSrv.Close()

	t.Setenv("CAPLAYER_SERVICE_URL", vaultSrv.URL)
	t.Setenv("CAPLAYER_SERVICE_TOKEN", "test-service-token-at-least-32-chars-long")
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")

	ctx := withVaultPermittedNamesMemo(context.Background())
	got1, err := vaultPermittedSecretNames(ctx, "alice")
	if err != nil {
		t.Fatalf("first vaultPermittedSecretNames: %v", err)
	}
	if !got1["API_A"] || !got1["API_B"] {
		t.Fatalf("unexpected names: %#v", got1)
	}
	// Caller mutating returned map must not affect memoized result.
	delete(got1, "API_A")

	got2, err := vaultPermittedSecretNames(ctx, "alice")
	if err != nil {
		t.Fatalf("second vaultPermittedSecretNames: %v", err)
	}
	if !got2["API_A"] || hits.Load() != 1 {
		t.Fatalf("expected request memo hit (hits=%d, got=%#v)", hits.Load(), got2)
	}

	// Different user in same context gets its own lookup.
	if _, err := vaultPermittedSecretNames(ctx, "bob"); err != nil {
		t.Fatalf("bob vaultPermittedSecretNames: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected separate lookup for bob, hits=%d", hits.Load())
	}

	// Fresh request context does not reuse prior request's memo.
	if _, err := vaultPermittedSecretNames(withVaultPermittedNamesMemo(context.Background()), "alice"); err != nil {
		t.Fatalf("fresh ctx vaultPermittedSecretNames: %v", err)
	}
	if hits.Load() != 3 {
		t.Fatalf("expected fresh request context to query Vault, hits=%d", hits.Load())
	}
}

func TestHotDocumentLocalFileMatchesAndProjectTasksEligible(t *testing.T) {
	if !hotDocumentPath("Crew/demo-1234/db/project-tasks.json") {
		t.Fatal("expected project-tasks.json to be eligible for hot document cache")
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "sample.json")
	content := `{"hello":"world","n":12345}`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if !localFileMatchesContent(file, content) {
		t.Fatal("expected localFileMatchesContent to match identical content")
	}
	if localFileMatchesContent(file, content+"x") {
		t.Fatal("expected localFileMatchesContent to reject longer string")
	}
	if localFileMatchesContent(file, content[:len(content)-1]) {
		t.Fatal("expected localFileMatchesContent to reject shorter string")
	}
	if localFileMatchesContent(file, `{"hello":"WORLD","n":12345}`) {
		t.Fatal("expected localFileMatchesContent to reject differing bytes")
	}
}
