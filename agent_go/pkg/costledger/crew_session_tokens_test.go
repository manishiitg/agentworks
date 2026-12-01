package costledger

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCrewSessionWorkTokensMatchesVisitEntriesAndUsesIndex(t *testing.T) {
	ledger, err := NewSQLiteLedger(filepath.Join(t.TempDir(), "cost.db"))
	if err != nil {
		t.Fatalf("NewSQLiteLedger: %v", err)
	}
	defer ledger.Close()

	now := time.Now().UTC().Truncate(time.Second)
	dayAgo := now.Add(-24 * time.Hour)
	weekAgo := now.Add(-7 * 24 * time.Hour)

	entries := []Entry{
		// Target crew, within 24h, explicit prompt_tokens_include_cache=false
		{
			EventID:           "e-day-excl",
			Timestamp:         now.Add(-2 * time.Hour),
			SessionID:         "sess-a",
			Provider:          "anthropic",
			EffectiveProvider: "anthropic",
			PromptTokens:      100,
			CompletionTokens:  40,
			CacheReadTokens:   500,
			CacheWriteTokens:  25,
			Attribution:       Attribution{ProductKind: "crew", ProductID: "proj-1"},
			OperationMetadata: map[string]interface{}{"prompt_tokens_include_cache": false},
		},
		// Target crew, within 24h, explicit prompt_tokens_include_cache=true (cache_read < prompt)
		{
			EventID:           "e-day-incl",
			Timestamp:         now.Add(-1 * time.Hour),
			SessionID:         "sess-a",
			Provider:          "openai",
			EffectiveProvider: "openai",
			PromptTokens:      300,
			CompletionTokens:  60,
			CacheReadTokens:   200,
			CacheWriteTokens:  10,
			Attribution:       Attribution{ProductKind: "crew", ProductID: "proj-1"},
			OperationMetadata: map[string]interface{}{"prompt_tokens_include_cache": true},
		},
		// Target crew, within 24h, explicit prompt_tokens_include_cache=true with cache_read > prompt (clamps to 0)
		{
			EventID:           "e-day-clamp",
			Timestamp:         now.Add(-30 * time.Minute),
			SessionID:         "sess-a",
			Provider:          "openai",
			EffectiveProvider: "openai",
			PromptTokens:      50,
			CompletionTokens:  15,
			CacheReadTokens:   120,
			Attribution:       Attribution{ProductKind: "crew", ProductID: "proj-1"},
			OperationMetadata: map[string]interface{}{"prompt_tokens_include_cache": true},
		},
		// Target crew, 3 days ago (week only), muse-cli without metadata flag (implicit inclusive)
		{
			EventID:           "e-week-muse",
			Timestamp:         now.Add(-3 * 24 * time.Hour),
			SessionID:         "sess-a",
			Provider:          "muse-cli",
			EffectiveProvider: "muse-cli",
			PromptTokens:      500,
			CompletionTokens:  80,
			CacheReadTokens:   350,
			Attribution:       Attribution{ProductKind: "crew", ProductID: "proj-1"},
		},
		// Target crew, 5 days ago (week only), second session, no metadata flag (implicit exclusive)
		{
			EventID:           "e-week-sess-b",
			Timestamp:         now.Add(-5 * 24 * time.Hour),
			SessionID:         "sess-b",
			Provider:          "anthropic",
			EffectiveProvider: "anthropic",
			PromptTokens:      70,
			CompletionTokens:  30,
			CacheReadTokens:   900,
			CacheWriteTokens:  20,
			Attribution:       Attribution{ProductKind: "crew", ProductID: "proj-1"},
		},
		// Target crew, older than 7 days (must be excluded)
		{
			EventID:          "e-old",
			Timestamp:        weekAgo.Add(-2 * time.Hour),
			SessionID:        "sess-a",
			Provider:         "anthropic",
			PromptTokens:     999,
			CompletionTokens: 999,
			Attribution:      Attribution{ProductKind: "crew", ProductID: "proj-1"},
		},
		// Different crew project (must be excluded)
		{
			EventID:          "e-other-proj",
			Timestamp:        now.Add(-10 * time.Minute),
			SessionID:        "sess-a",
			Provider:         "anthropic",
			PromptTokens:     888,
			CompletionTokens: 888,
			Attribution:      Attribution{ProductKind: "crew", ProductID: "proj-2"},
		},
		// Non-crew product kind (must be excluded)
		{
			EventID:          "e-workflow",
			Timestamp:        now.Add(-10 * time.Minute),
			SessionID:        "sess-a",
			Provider:         "anthropic",
			PromptTokens:     777,
			CompletionTokens: 777,
			Attribution:      Attribution{ProductKind: "workflow", ProductID: "proj-1"},
		},
	}
	for _, e := range entries {
		if err := ledger.Append(e); err != nil {
			t.Fatalf("Append(%s): %v", e.EventID, err)
		}
	}

	got, err := ledger.CrewSessionWorkTokens(context.Background(), "proj-1", dayAgo, weekAgo)
	if err != nil {
		t.Fatalf("CrewSessionWorkTokens: %v", err)
	}

	// Reference calculation via VisitEntries + Aggregate.AddEntry (the previous implementation).
	want := map[string][2]int64{}
	loc := DayLocation()
	if err := ledger.VisitEntries(context.Background(), weekAgo.In(loc).Format("2006-01-02"), now.In(loc).Format("2006-01-02"), func(e Entry) error {
		if e.ProductKind != "crew" || e.ProductID != "proj-1" || e.Timestamp.Before(weekAgo) {
			return nil
		}
		var a Aggregate
		a.AddEntry(e)
		n := int64(max(a.InputTokens-a.CacheReadTokens, 0) + a.CompletionTokens)
		row := want[e.SessionID]
		row[1] += n
		if !e.Timestamp.Before(dayAgo) {
			row[0] += n
		}
		want[e.SessionID] = row
		return nil
	}); err != nil {
		t.Fatalf("VisitEntries: %v", err)
	}

	if len(got) != len(want) {
		t.Fatalf("session count mismatch: got=%v want=%v", got, want)
	}
	for sid, w := range want {
		if got[sid] != w {
			t.Fatalf("session %s mismatch: got=%v want=%v", sid, got[sid], w)
		}
	}

	// Verify the query plan uses idx_cost_events_product_time.
	store := ledger.db.(*sqliteLedger)
	rows, err := store.db.Query(`EXPLAIN QUERY PLAN SELECT session_id FROM cost_events WHERE product_kind = 'crew' AND product_id = ? AND occurred_at >= ? GROUP BY session_id`, "proj-1", weekAgo.Format(time.RFC3339Nano))
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	if !strings.Contains(plan.String(), "idx_cost_events_product_time") {
		t.Fatalf("expected idx_cost_events_product_time in query plan, got:\n%s", plan.String())
	}
}

// The Team overview must count only its own project's events from the exact time, as the full read did.
func TestVisitProductEntriesKeepsOneProjectFromTheExactTime(t *testing.T) {
	ledger, err := NewSQLiteLedger(filepath.Join(t.TempDir(), "cost.db"))
	if err != nil {
		t.Fatalf("NewSQLiteLedger: %v", err)
	}
	defer ledger.Close()

	since := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	mine := Attribution{ProductKind: "crew", ProductID: "proj-1"}
	for _, e := range []Entry{
		{EventID: "just-before", Timestamp: since.Add(-time.Millisecond), PromptTokens: 1, Attribution: mine},
		{EventID: "at", Timestamp: since, PromptTokens: 1, Attribution: mine},
		{EventID: "fraction-after", Timestamp: since.Add(time.Millisecond), PromptTokens: 1, Attribution: mine},
		{EventID: "other-project", Timestamp: since.Add(time.Minute), PromptTokens: 1, Attribution: Attribution{ProductKind: "crew", ProductID: "proj-2"}},
		{EventID: "other-kind", Timestamp: since.Add(time.Minute), PromptTokens: 1, Attribution: Attribution{ProductKind: "code", ProductID: "proj-1"}},
	} {
		if err := ledger.Append(e); err != nil {
			t.Fatalf("Append %s: %v", e.EventID, err)
		}
	}
	var got []string
	if err := ledger.VisitProductEntries(context.Background(), "crew", "proj-1", since, func(e Entry) error {
		got = append(got, e.EventID)
		return nil
	}); err != nil {
		t.Fatalf("VisitProductEntries: %v", err)
	}
	slices.Sort(got) // stored times sort as text, as in VisitEntries; only the set matters
	if strings.Join(got, ",") != "at,fraction-after" {
		t.Fatalf("events = %v, want at and fraction-after", got)
	}
}
