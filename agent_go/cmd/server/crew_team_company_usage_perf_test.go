package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
)

// Legacy VisitEntries-based implementation kept test-local only for exact
// parity verification and before/after allocation benchmarking (#7003).
func legacyCrewTeamAdminReadUsageAt(ctx context.Context, ledger *costledger.Ledger, now time.Time) map[string]*crewTeamAdminUsage {
	users := map[string]*crewTeamAdminUsage{}
	since := now.Add(-7 * 24 * time.Hour)
	today := now.Add(-24 * time.Hour)
	loc := costledger.DayLocation()
	_ = ledger.VisitEntries(ctx, since.In(loc).Format("2006-01-02"), now.In(loc).Format("2006-01-02"), func(e costledger.Entry) error {
		user := firstNonEmptyTrimmed(e.ActorID, e.UserID)
		if user == "" || e.Timestamp.Before(since) {
			return nil
		}
		var a costledger.Aggregate
		a.AddEntry(e)
		n := crewTeamWorkTokens(a)
		u := users[user]
		if u == nil {
			u = &crewTeamAdminUsage{crewTeamAdminUse: *newCrewTeamAdminUse(), projects: map[string]string{}, kinds: map[string]string{}, perProject: map[string]*crewTeamAdminUse{}, perAgent: map[string]*crewTeamAdminUse{}}
			users[user] = u
		}
		parts := []*crewTeamAdminUse{&u.crewTeamAdminUse}
		if e.Activity == "mac_app" {
			u.desktop = true
		} else {
			u.website = true
		}
		if e.Activity != "mac_app" && e.ProductID != "" {
			if u.projects[e.ProductID] == "" {
				u.projects[e.ProductID] = firstNonEmptyTrimmed(e.ProductName, crewTeamAdminProductName(e.ProductKind, e.ProductID))
				u.kinds[e.ProductID] = e.ProductKind
			}
			if u.perProject[e.ProductID] == nil {
				u.perProject[e.ProductID] = newCrewTeamAdminUse()
			}
			parts = append(parts, u.perProject[e.ProductID])
		}
		if agent := providerAccountProductName(firstNonEmptyTrimmed(e.EffectiveProvider, e.Provider)); agent != "" {
			if e.Activity == "mac_app" {
				agent += " (Mac app)"
			}
			if u.perAgent[agent] == nil {
				u.perAgent[agent] = newCrewTeamAdminUse()
			}
			parts = append(parts, u.perAgent[agent])
		}
		for _, part := range parts {
			part.seen(e.Timestamp)
			if !e.Timestamp.Before(today) {
				part.add(e, n)
			}
		}
		return nil
	})
	return users
}

func assertAdminUseEqual(t *testing.T, label string, got, want *crewTeamAdminUse) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Fatalf("%s: nil mismatch got=%v want=%v", label, got, want)
	}
	if got == nil {
		return
	}
	if got.tokens != want.tokens {
		t.Fatalf("%s: tokens got=%d want=%d", label, got.tokens, want.tokens)
	}
	if len(got.sessions) != len(want.sessions) {
		t.Fatalf("%s: sessions got=%v want=%v", label, got.sessions, want.sessions)
	}
	for s := range want.sessions {
		if !got.sessions[s] {
			t.Fatalf("%s: missing session %q", label, s)
		}
	}
	if len(got.slots) != len(want.slots) {
		t.Fatalf("%s: slots count got=%d (%v) want=%d (%v)", label, len(got.slots), got.slots, len(want.slots), want.slots)
	}
	for slot := range want.slots {
		if !got.slots[slot] {
			t.Fatalf("%s: missing slot %d", label, slot)
		}
	}
	if got.last.UTC().Format(time.RFC3339) != want.last.UTC().Format(time.RFC3339) {
		t.Fatalf("%s: last got=%s want=%s", label, got.last.UTC().Format(time.RFC3339), want.last.UTC().Format(time.RFC3339))
	}
	if got.doneLine() != want.doneLine() {
		t.Fatalf("%s: doneLine got=%q want=%q", label, got.doneLine(), want.doneLine())
	}
}

// #7003: CompanyUsageSummary SQL aggregation must match legacy VisitEntries
// across multi-day, multi-provider, multi-session, cache-flag, and duration-cap
// fixtures while cutting Go heap allocations by >80%.
func TestCrewTeamCompanyUsageSQLParityAndBenchmark(t *testing.T) {
	logs := captureLogs(t)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())

	ledger, err := costledger.NewSQLiteLedger(filepath.Join(t.TempDir(), "costs.sqlite"))
	if err != nil {
		t.Fatalf("NewSQLiteLedger: %v", err)
	}
	defer ledger.Close()

	prevAPI := runningServerAPI
	runningServerAPI = &StreamingAPI{costLedger: ledger}
	t.Cleanup(func() { runningServerAPI = prevAPI })

	now := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)

	seed := []costledger.Entry{
		// User A: 5 days ago (only affects last + website flag, 0 day metrics).
		{
			Attribution: costledger.Attribution{
				ProductKind: "crew", ProductID: "proj-alpha", ProductName: "Alpha", Activity: "website",
			},
			EventID: "ev-a-old", IdempotencyKey: "ev-a-old", Timestamp: now.Add(-5 * 24 * time.Hour),
			UserID: "user-a", SessionID: "sess-old", Scope: "builder",
			Provider: "anthropic", EffectiveProvider: "claude-code", EffectiveModelID: "claude",
			LLMCallCount: 1, PromptTokens: 900, CompletionTokens: 100, LLMGenerationDurationMS: 10000,
			BillingBasis: "provider_actual",
		},
		// User A: today, same session across two providers, cache_read with prompt_tokens_include_cache=true.
		{
			Attribution: costledger.Attribution{
				ProductKind: "crew", ProductID: "proj-alpha", ProductName: "Alpha", Activity: "website",
			},
			EventID: "ev-a-1", IdempotencyKey: "ev-a-1", Timestamp: now.Add(-2 * time.Hour),
			UserID: "user-a", SessionID: "sess-shared", Scope: "builder",
			Provider: "anthropic", EffectiveProvider: "claude-code", EffectiveModelID: "claude",
			LLMCallCount: 1, PromptTokens: 1000, CacheReadTokens: 600, CompletionTokens: 200,
			LLMGenerationDurationMS: 12 * 60 * 1000, // 12m -> spans 3 five-min slots
			OperationMetadata:       map[string]any{"prompt_tokens_include_cache": true},
			BillingBasis:            "provider_actual",
		},
		{
			Attribution: costledger.Attribution{
				ProductKind: "crew", ProductID: "proj-alpha", ProductName: "Alpha", Activity: "website",
			},
			EventID: "ev-a-2", IdempotencyKey: "ev-a-2", Timestamp: now.Add(-90 * time.Minute),
			UserID: "user-a", SessionID: "sess-shared", Scope: "builder",
			Provider: "openai", EffectiveProvider: "codex-cli", EffectiveModelID: "gpt",
			LLMCallCount: 1, PromptTokens: 400, CacheWriteTokens: 100, CompletionTokens: 50,
			LLMGenerationDurationMS: 2 * 60 * 60 * 1000, // 2h -> capped at 1h
			OperationMetadata:       map[string]any{"prompt_tokens_include_cache": false},
			BillingBasis:            "provider_actual",
		},
		// User B via ActorID != UserID on mac_app + muse-cli default cache semantics.
		{
			Attribution: costledger.Attribution{
				ActorID: "user-b", ProductKind: "crew", ProductID: "proj-beta", ProductName: "Beta", Activity: "mac_app",
			},
			EventID: "ev-b-mac", IdempotencyKey: "ev-b-mac", Timestamp: now.Add(-30 * time.Minute),
			UserID: "owner-slot", SessionID: "sess-mac-1", Scope: "builder",
			Provider: "muse-cli", EffectiveProvider: "muse-cli", EffectiveModelID: "muse",
			LLMCallCount: 1, PromptTokens: 800, CacheReadTokens: 300, CompletionTokens: 150,
			LLMGenerationDurationMS: 30000,
			BillingBasis:            "provider_actual",
		},
		// Out of 7-day window: must be ignored.
		{
			EventID: "ev-too-old", IdempotencyKey: "ev-too-old", Timestamp: now.Add(-9 * 24 * time.Hour),
			UserID: "user-old", SessionID: "sess-ancient", Scope: "builder",
			Provider: "claude-code", EffectiveModelID: "claude",
			LLMCallCount: 1, PromptTokens: 500, CompletionTokens: 50, BillingBasis: "provider_actual",
		},
	}
	// Add 1,000 bulk events across 7 days so the before/after benchmark reflects real row density.
	for i := 0; i < 1000; i++ {
		age := time.Duration(i*10) * time.Minute // spans ~6.9 days
		user := fmt.Sprintf("user-%02d", i%5)
		proj := fmt.Sprintf("proj-%02d", i%4)
		act := "website"
		if i%3 == 0 {
			act = "mac_app"
		}
		seed = append(seed, costledger.Entry{
			Attribution: costledger.Attribution{
				ProductKind: "crew",
				ProductID:   proj,
				ProductName: "Project " + proj,
				Activity:    act,
			},
			EventID:                 fmt.Sprintf("bulk-%04d", i),
			IdempotencyKey:          fmt.Sprintf("bulk-%04d", i),
			Timestamp:               now.Add(-age),
			UserID:                  user,
			SessionID:               fmt.Sprintf("sess-%02d-%02d", i%5, i%6),
			Scope:                   "builder",
			Provider:                "claude-code",
			EffectiveProvider:       "claude-code",
			EffectiveModelID:        "claude",
			LLMCallCount:            1,
			PromptTokens:            300,
			CacheReadTokens:         100,
			CompletionTokens:        80,
			LLMGenerationDurationMS: 15000,
			OperationMetadata:       map[string]any{"prompt_tokens_include_cache": true},
			BillingBasis:            "provider_actual",
		})
	}
	for _, e := range seed {
		if err := ledger.Append(e); err != nil {
			t.Fatalf("Append(%s): %v", e.EventID, err)
		}
	}

	ctx := context.Background()
	want := legacyCrewTeamAdminReadUsageAt(ctx, ledger, now)
	got := crewTeamAdminReadUsageAt(ctx, now)

	if len(got) != len(want) {
		t.Fatalf("user count mismatch: got=%d want=%d", len(got), len(want))
	}
	for uid, wantU := range want {
		gotU, ok := got[uid]
		if !ok {
			t.Fatalf("missing user %q", uid)
		}
		if gotU.website != wantU.website || gotU.desktop != wantU.desktop {
			t.Fatalf("user %s flags mismatch: got=(web:%t,desk:%t) want=(web:%t,desk:%t)", uid, gotU.website, gotU.desktop, wantU.website, wantU.desktop)
		}
		assertAdminUseEqual(t, uid+".overall", &gotU.crewTeamAdminUse, &wantU.crewTeamAdminUse)
		if len(gotU.perProject) != len(wantU.perProject) {
			t.Fatalf("user %s perProject count mismatch: got=%d want=%d", uid, len(gotU.perProject), len(wantU.perProject))
		}
		for pid, wantP := range wantU.perProject {
			if gotU.projects[pid] != wantU.projects[pid] || gotU.kinds[pid] != wantU.kinds[pid] {
				t.Fatalf("user %s project %s meta mismatch: got=(%q,%q) want=(%q,%q)", uid, pid, gotU.projects[pid], gotU.kinds[pid], wantU.projects[pid], wantU.kinds[pid])
			}
			assertAdminUseEqual(t, uid+".proj."+pid, gotU.perProject[pid], wantP)
		}
		if len(gotU.perAgent) != len(wantU.perAgent) {
			t.Fatalf("user %s perAgent count mismatch: got=%d want=%d", uid, len(gotU.perAgent), len(wantU.perAgent))
		}
		for agent, wantA := range wantU.perAgent {
			assertAdminUseEqual(t, uid+".agent."+agent, gotU.perAgent[agent], wantA)
		}
	}

	if !strings.Contains(logs.String(), "[CREW_TEAM_COMPANY] event=usage_read rows_summary=") {
		t.Fatalf("expected [CREW_TEAM_COMPANY] event=usage_read log line, got:\n%s", logs.String())
	}

	prevOut := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(prevOut)

	before := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			u := legacyCrewTeamAdminReadUsageAt(ctx, ledger, now)
			if len(u) == 0 {
				b.Fatal("empty")
			}
		}
	})
	after := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			u := crewTeamAdminReadUsageAt(ctx, now)
			if len(u) == 0 {
				b.Fatal("empty")
			}
		}
	})
	t.Logf("[BENCH_7003] 1004_events: before=%d B/op (%d allocs/op, %d ns/op) -> after=%d B/op (%d allocs/op, %d ns/op)",
		before.AllocedBytesPerOp(), before.AllocsPerOp(), before.NsPerOp(),
		after.AllocedBytesPerOp(), after.AllocsPerOp(), after.NsPerOp())
	if after.AllocedBytesPerOp()*5 >= before.AllocedBytesPerOp() {
		t.Fatalf("expected >80%% alloc reduction: before=%d B/op after=%d B/op", before.AllocedBytesPerOp(), after.AllocedBytesPerOp())
	}
}

// #7003: GET /api/crew-team-monitor?company=0 must set has_company=true and
// skip crewTeamCompanyPeople / crewTeamAdminReadUsage completely.
func TestHandleCrewTeamMonitorSkipsCompanyWhenCompanyZero(t *testing.T) {
	logs := captureLogs(t)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"alice","username":"alice","role":"admin","can_create":true,"products":["work"]}]}`)

	ledger, err := costledger.NewSQLiteLedger(filepath.Join(t.TempDir(), "costs.sqlite"))
	if err != nil {
		t.Fatalf("NewSQLiteLedger: %v", err)
	}
	defer ledger.Close()
	if err := ledger.Append(costledger.Entry{
		EventID: "ev-monitor", IdempotencyKey: "ev-monitor", Timestamp: time.Now().UTC().Add(-5 * time.Minute),
		UserID: "alice", SessionID: "s1", Scope: "builder", Provider: "claude-code", EffectiveModelID: "claude",
		LLMCallCount: 1, PromptTokens: 100, CompletionTokens: 50, BillingBasis: "provider_actual",
	}); err != nil {
		t.Fatal(err)
	}

	prevAPI := runningServerAPI
	api := &StreamingAPI{costLedger: ledger}
	runningServerAPI = api
	crewTeamAdminMu.Lock()
	prevCache := crewTeamAdminCache
	crewTeamAdminCache = crewTeamAdminCached{}
	crewTeamAdminMu.Unlock()
	t.Cleanup(func() {
		runningServerAPI = prevAPI
		crewTeamAdminMu.Lock()
		crewTeamAdminCache = prevCache
		crewTeamAdminMu.Unlock()
	})

	callMonitor := func(rawURL string) crewTeamMonitorReply {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "alice", Username: "alice"}))
		rec := httptest.NewRecorder()
		api.handleCrewTeamMonitor(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", rawURL, rec.Code, rec.Body.String())
		}
		var out crewTeamMonitorReply
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", rawURL, err)
		}
		return out
	}

	// 1. company=0: advertises has_company=true, omits company list, and never runs usage_read.
	skipped := callMonitor("/api/crew-team-monitor?company=0")
	if len(skipped.Connections) != 1 || !skipped.Connections[0].HasCompany || len(skipped.Connections[0].Company) != 0 {
		t.Fatalf("expected has_company=true and empty company with company=0, got %+v", skipped.Connections)
	}
	if strings.Contains(logs.String(), "[CREW_TEAM_COMPANY] event=usage_read") {
		t.Fatalf("expected 0 Company usage reads for company=0, got:\n%s", logs.String())
	}

	// 2. Default (Company tab open): populates company list and runs SQL usage_read.
	full := callMonitor("/api/crew-team-monitor")
	if len(full.Connections) != 1 || !full.Connections[0].HasCompany || len(full.Connections[0].Company) == 0 {
		t.Fatalf("expected populated company without company=0, got %+v", full.Connections)
	}
	if !strings.Contains(logs.String(), "[CREW_TEAM_COMPANY] event=usage_read") {
		t.Fatalf("expected [CREW_TEAM_COMPANY] event=usage_read when Company requested, got:\n%s", logs.String())
	}
}
