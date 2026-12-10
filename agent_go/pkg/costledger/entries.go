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

// workTokensExpr matches Aggregate.AddEntry + crewTeamWorkTokens in SQL so
// summary queries avoid scanning and JSON-decoding all 42 columns in Go.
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

// CompanyUsageGroup is one SQL-aggregated (person, activity, product, provider)
// row for the Company usage overview over the last 7 days, with 24-hour work tokens.
type CompanyUsageGroup struct {
	Person      string
	Activity    string
	ProductKind string
	ProductID   string
	ProductName string
	Provider    string
	LastAt      time.Time
	DayTokens   int64
}

// CompanyUsageSession is one distinct session seen in the last 24 hours for a
// (person, activity, product, provider) tuple so overall/project/agent counts
// deduplicate sessions identically to raw VisitEntries.
type CompanyUsageSession struct {
	Person    string
	Activity  string
	ProductID string
	Provider  string
	SessionID string
}

// CompanyUsageSlotRange is one SQL-grouped 5-minute active time range
// [StartSlot, EndSlot] (inclusive, Unix seconds / 300) in the last 24 hours.
type CompanyUsageSlotRange struct {
	Person    string
	Activity  string
	ProductID string
	Provider  string
	StartSlot int64
	EndSlot   int64
}

// CompanyUsageResult holds the SQL-aggregated Company usage summary (#7003).
type CompanyUsageResult struct {
	Groups   []CompanyUsageGroup
	Sessions []CompanyUsageSession
	Slots    []CompanyUsageSlotRange
}

// CompanyUsageSummary aggregates the Company tab's 7-day presence + 24-hour
// work metrics directly in SQL, avoiding scanning and JSON-decoding all 42
// columns of every cost_events row in Go (#7003).
func (l *Ledger) CompanyUsageSummary(ctx context.Context, since, today, end time.Time) (CompanyUsageResult, error) {
	if l == nil {
		return CompanyUsageResult{}, fmt.Errorf("costledger: ledger required")
	}
	store, ok := l.db.(*sqliteLedger)
	if !ok || store == nil {
		return CompanyUsageResult{}, fmt.Errorf("costledger: company usage aggregation requires SQLite")
	}

	sinceUTC := since.UTC()
	todayUTC := today.UTC()
	endUTC := end.UTC()
	indexFloor7d := sinceUTC.Add(-time.Second).Format(time.RFC3339Nano)
	sinceCutoff := sinceUTC.Format(time.RFC3339Nano)
	indexFloor24h := todayUTC.Add(-time.Second).Format(time.RFC3339Nano)
	todayCutoff := todayUTC.Format(time.RFC3339Nano)
	endBound := endUTC.Format(time.RFC3339Nano)

	const (
		personExpr   = `CASE WHEN TRIM(actor_id) != '' THEN TRIM(actor_id) ELSE TRIM(user_id) END`
		providerExpr = `CASE WHEN TRIM(effective_provider) != '' THEN TRIM(effective_provider) ELSE TRIM(requested_provider) END`
	)

	var res CompanyUsageResult

	// 1. 7-day grouped presence + last active + 24-hour work tokens.
	groupRows, err := store.db.QueryContext(ctx, `SELECT
		`+personExpr+` AS person,
		activity,
		product_kind,
		product_id,
		COALESCE(MAX(NULLIF(TRIM(product_name), '')), ''),
		`+providerExpr+` AS provider,
		MAX(occurred_at) AS last_at,
		COALESCE(SUM(CASE WHEN julianday(occurred_at) >= julianday(?) THEN `+workTokensExpr+` ELSE 0 END), 0) AS day_tokens
		FROM cost_events
		WHERE occurred_at >= ?
			AND occurred_at < ?
			AND julianday(occurred_at) >= julianday(?)
			AND `+personExpr+` != ''
		GROUP BY person, activity, product_kind, product_id, provider`,
		todayCutoff, indexFloor7d, endBound, sinceCutoff)
	if err != nil {
		return CompanyUsageResult{}, fmt.Errorf("costledger: company usage groups: %w", err)
	}
	defer groupRows.Close()
	for groupRows.Next() {
		var row CompanyUsageGroup
		var lastRaw string
		if err := groupRows.Scan(&row.Person, &row.Activity, &row.ProductKind, &row.ProductID, &row.ProductName, &row.Provider, &lastRaw, &row.DayTokens); err != nil {
			return CompanyUsageResult{}, fmt.Errorf("costledger: scan company usage group: %w", err)
		}
		row.LastAt, err = time.Parse(time.RFC3339Nano, lastRaw)
		if err != nil {
			return CompanyUsageResult{}, fmt.Errorf("costledger: invalid group last_at: %w", err)
		}
		res.Groups = append(res.Groups, row)
	}
	if err := groupRows.Err(); err != nil {
		return CompanyUsageResult{}, err
	}

	// 2. 24-hour distinct sessions per (person, activity, product_id, provider).
	sessionRows, err := store.db.QueryContext(ctx, `SELECT DISTINCT
		`+personExpr+` AS person,
		activity,
		product_id,
		`+providerExpr+` AS provider,
		session_id
		FROM cost_events
		WHERE occurred_at >= ?
			AND occurred_at < ?
			AND julianday(occurred_at) >= julianday(?)
			AND `+personExpr+` != ''
			AND session_id != ''`,
		indexFloor24h, endBound, todayCutoff)
	if err != nil {
		return CompanyUsageResult{}, fmt.Errorf("costledger: company usage sessions: %w", err)
	}
	defer sessionRows.Close()
	for sessionRows.Next() {
		var row CompanyUsageSession
		if err := sessionRows.Scan(&row.Person, &row.Activity, &row.ProductID, &row.Provider, &row.SessionID); err != nil {
			return CompanyUsageResult{}, fmt.Errorf("costledger: scan company usage session: %w", err)
		}
		res.Sessions = append(res.Sessions, row)
	}
	if err := sessionRows.Err(); err != nil {
		return CompanyUsageResult{}, err
	}

	// 3. 24-hour 5-minute active time slot ranges (duration capped at 1 hour).
	// end_sec + sub-second fraction - min(max(dur_ms, 0), 3600000)/1000 matches
	// e.Timestamp.Add(-min(dur, 1h)).Unix() / 300.
	const (
		endSecExpr   = `CAST(strftime('%s', occurred_at) AS INTEGER)`
		endExactExpr = `(CAST(strftime('%s', occurred_at) AS REAL) + (CAST(strftime('%f', occurred_at) AS REAL) - CAST(strftime('%S', occurred_at) AS INTEGER)))`
		durSecExpr   = `(MIN(MAX(llm_generation_duration_ms, 0), 3600000) / 1000.0)`
	)
	slotRows, err := store.db.QueryContext(ctx, `SELECT
		`+personExpr+` AS person,
		activity,
		product_id,
		`+providerExpr+` AS provider,
		MIN(CAST(CAST(`+endExactExpr+` - `+durSecExpr+` AS INTEGER) / 300 AS INTEGER)) AS start_slot,
		CAST(`+endSecExpr+` / 300 AS INTEGER) AS end_slot
		FROM cost_events
		WHERE occurred_at >= ?
			AND occurred_at < ?
			AND julianday(occurred_at) >= julianday(?)
			AND `+personExpr+` != ''
		GROUP BY person, activity, product_id, provider, end_slot`,
		indexFloor24h, endBound, todayCutoff)
	if err != nil {
		return CompanyUsageResult{}, fmt.Errorf("costledger: company usage slots: %w", err)
	}
	defer slotRows.Close()
	for slotRows.Next() {
		var row CompanyUsageSlotRange
		if err := slotRows.Scan(&row.Person, &row.Activity, &row.ProductID, &row.Provider, &row.StartSlot, &row.EndSlot); err != nil {
			return CompanyUsageResult{}, fmt.Errorf("costledger: scan company usage slot: %w", err)
		}
		res.Slots = append(res.Slots, row)
	}
	if err := slotRows.Err(); err != nil {
		return CompanyUsageResult{}, err
	}

	return res, nil
}
