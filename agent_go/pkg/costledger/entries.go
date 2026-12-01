package costledger

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// VisitEntries streams immutable SQLite events in a UTC date window. The
// server supplies current visibility and response projection; this is not an
// externally exposed ledger export. Context cancellation bounds large scans.
func (l *Ledger) VisitEntries(ctx context.Context, from, to string, visit func(Entry) error) error {
	if l == nil || visit == nil {
		return fmt.Errorf("costledger: ledger and visitor required")
	}
	start, end, err := costDateBounds(from, to)
	if err != nil {
		return err
	}
	return l.visitEntriesWhere(ctx, visit, "occurred_at >= ? AND occurred_at < ?", start, end)
}

// VisitProductEntries streams one product's events since a time, found through
// idx_cost_events_product_time, so a caller that wants one project does not read
// and decode every other project's events.
func (l *Ledger) VisitProductEntries(ctx context.Context, productKind, productID string, since time.Time, visit func(Entry) error) error {
	if l == nil || visit == nil {
		return fmt.Errorf("costledger: ledger and visitor required")
	}
	// The index bound is a second early: stored times with fractions sort before
	// the same second without one. The exact cut is applied to the parsed time.
	floor := since.UTC().Add(-time.Second).Format(time.RFC3339Nano)
	return l.visitEntriesWhere(ctx, func(e Entry) error {
		if e.Timestamp.Before(since) {
			return nil
		}
		return visit(e)
	}, "product_kind = ? AND product_id = ? AND occurred_at >= ?", productKind, productID, floor)
}

// visitEntriesWhere runs the shared event read. where is a fixed clause from this file.
func (l *Ledger) visitEntriesWhere(ctx context.Context, visit func(Entry) error, where string, args ...interface{}) error {
	store, ok := l.db.(*sqliteLedger)
	if !ok || store == nil {
		return fmt.Errorf("costledger: attribution queries require SQLite")
	}
	rows, err := store.db.QueryContext(ctx, `SELECT
		event_id, user_id, workflow_id, session_id, run_id, execution_id, scope,
		source_platform, phase, agent_mode, component, requested_provider, requested_model_id,
		effective_provider, effective_model_id, account_id, llm_call_count,
		llm_generation_duration_ms, prompt_tokens, completion_tokens, reasoning_tokens,
		cache_read_tokens, cache_write_tokens, total_cost_usd, billing_basis, occurred_at,
		operation_metadata_json, source_id, source_label, source_run_id,
		attribution_version, actor_id, product_kind, product_id, product_owner_id, product_name, activity,
		origin_dashboard_id, origin_dashboard_name, function_call_id, parent_session_id,
		parent_execution_id
		FROM cost_events WHERE `+where+`
		ORDER BY occurred_at, event_id`, args...)
	if err != nil {
		return fmt.Errorf("costledger: query attributed events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e Entry
		var timestamp, metadata string
		if err := rows.Scan(&e.EventID, &e.UserID, &e.WorkflowID, &e.SessionID,
			&e.RunID, &e.ExecutionID, &e.Scope, &e.SourcePlatform, &e.Phase, &e.AgentMode,
			&e.Component, &e.Provider, &e.ModelID, &e.EffectiveProvider, &e.EffectiveModelID,
			&e.AccountID, &e.LLMCallCount, &e.LLMGenerationDurationMS, &e.PromptTokens,
			&e.CompletionTokens, &e.ReasoningTokens, &e.CacheReadTokens, &e.CacheWriteTokens,
			&e.TotalCostUSD, &e.BillingBasis, &timestamp, &metadata, &e.SourceID,
			&e.SourceLabel, &e.SourceRunID, &e.AttributionVersion, &e.ActorID,
			&e.ProductKind, &e.ProductID, &e.ProductOwnerID, &e.ProductName, &e.Activity,
			&e.OriginDashboardID, &e.OriginDashboardName, &e.FunctionCallID,
			&e.ParentSessionID, &e.ParentExecutionID); err != nil {
			return fmt.Errorf("costledger: scan attributed event: %w", err)
		}
		e.Timestamp, err = time.Parse(time.RFC3339Nano, timestamp)
		if err != nil {
			return fmt.Errorf("costledger: invalid event time: %w", err)
		}
		// Cost responses need cache semantics, never arbitrary paid-tool payloads.
		var flags struct {
			IncludesCache json.RawMessage `json:"prompt_tokens_include_cache"`
		}
		if err := json.Unmarshal([]byte(metadata), &flags); err != nil {
			return fmt.Errorf("costledger: invalid accounting metadata: %w", err)
		}
		if string(flags.IncludesCache) == "true" || string(flags.IncludesCache) == "false" {
			e.OperationMetadata = map[string]interface{}{"prompt_tokens_include_cache": string(flags.IncludesCache) == "true"}
		}
		if err := visit(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// CrewSessionWorkTokens returns per-session [day, week] work tokens (new input
// + completion, excluding cached prompt reads) for one crew project since
// weekAgo, split at dayAgo. It matches Aggregate.AddEntry + crewTeamWorkTokens
// while filtering by product_kind='crew' and product_id in SQL via
// idx_cost_events_product_time instead of scanning and JSON-decoding all rows.
func (l *Ledger) CrewSessionWorkTokens(ctx context.Context, productID string, dayAgo, weekAgo time.Time) (map[string][2]int64, error) {
	if l == nil {
		return nil, fmt.Errorf("costledger: ledger required")
	}
	store, ok := l.db.(*sqliteLedger)
	if !ok || store == nil {
		return nil, fmt.Errorf("costledger: crew token aggregation requires SQLite")
	}
	weekUTC := weekAgo.UTC()
	dayUTC := dayAgo.UTC()
	// Pad the lexicographical index lower bound by 1 second so fractional-second
	// RFC3339Nano strings (where '.' < 'Z') never miss the boundary, then apply
	// exact julianday filtering.
	indexFloor := weekUTC.Add(-time.Second).Format(time.RFC3339Nano)
	weekCutoff := weekUTC.Format(time.RFC3339Nano)
	dayCutoff := dayUTC.Format(time.RFC3339Nano)

	const workTokensExpr = `(
		CASE
			WHEN json_extract(operation_metadata_json, '$.prompt_tokens_include_cache') = 1
				OR (
					json_extract(operation_metadata_json, '$.prompt_tokens_include_cache') IS NULL
					AND LOWER(TRIM(CASE WHEN effective_provider != '' THEN effective_provider ELSE requested_provider END)) IN ('muse-cli', 'muse_cli')
				)
			THEN MAX(prompt_tokens - cache_read_tokens, 0)
			ELSE MAX(prompt_tokens + cache_write_tokens, 0)
		END + completion_tokens
	)`

	rows, err := store.db.QueryContext(ctx, `SELECT
		session_id,
		COALESCE(SUM(CASE WHEN julianday(occurred_at) >= julianday(?) THEN `+workTokensExpr+` ELSE 0 END), 0),
		COALESCE(SUM(`+workTokensExpr+`), 0)
		FROM cost_events
		WHERE product_kind = 'crew'
			AND product_id = ?
			AND occurred_at >= ?
			AND julianday(occurred_at) >= julianday(?)
		GROUP BY session_id`, dayCutoff, productID, indexFloor, weekCutoff)
	if err != nil {
		return nil, fmt.Errorf("costledger: aggregate crew session tokens: %w", err)
	}
	defer rows.Close()

	out := map[string][2]int64{}
	for rows.Next() {
		var sessionID string
		var dayTokens, weekTokens int64
		if err := rows.Scan(&sessionID, &dayTokens, &weekTokens); err != nil {
			return nil, fmt.Errorf("costledger: scan crew session tokens: %w", err)
		}
		out[sessionID] = [2]int64{dayTokens, weekTokens}
	}
	return out, rows.Err()
}
