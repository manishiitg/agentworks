package costobserver

import (
	"log"
	"strings"
	"time"

	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// These records count SDK generations/native turns, not HTTP attempts inside a
// provider or coding CLI. Stable IDs let audits deduplicate stages and join
// completed usage to the ledger without logging prompts, responses or raw errors.
func (o *Observer) logModelRequest(event *unifiedevents.AgentEvent, stage, provider, model, countBasis string, generations int, reason string) {
	unit := "sdk_generation"
	if isCodingCLIProvider(provider) {
		unit = "native_turn"
	}
	if countBasis == "retained_native_step" {
		unit = "native_usage_step"
	}
	if reason != "" {
		log.Printf("[MODEL_REQUEST] stage=%s unit=%s occurred_at=%q execution_id=%q session_id=%q span_id=%q correlation_id=%q turn_id=%q provider=%q model=%q scope=%q activity=%q source_id=%q source_run_id=%q workflow_id=%q product_kind=%q product_id=%q recorded_generations=%d count_basis=%s reason=%s",
			stage, unit, event.Timestamp.UTC().Format(time.RFC3339Nano), o.executionID, o.sessionID, event.SpanID, event.CorrelationID, event.TurnID,
			provider, model, o.scope, o.attribution.Activity, o.sourceID, o.sourceRunID,
			o.workflowID, o.attribution.ProductKind, o.attribution.ProductID, generations, countBasis, reason)
		return
	}
	log.Printf("[MODEL_REQUEST] stage=%s unit=%s occurred_at=%q execution_id=%q session_id=%q span_id=%q correlation_id=%q turn_id=%q provider=%q model=%q scope=%q activity=%q source_id=%q source_run_id=%q workflow_id=%q product_kind=%q product_id=%q recorded_generations=%d count_basis=%s",
		stage, unit, event.Timestamp.UTC().Format(time.RFC3339Nano), o.executionID, o.sessionID, event.SpanID, event.CorrelationID, event.TurnID,
		provider, model, o.scope, o.attribution.Activity, o.sourceID, o.sourceRunID,
		o.workflowID, o.attribution.ProductKind, o.attribution.ProductID, generations, countBasis)
}

// classifyModelRequestFailureReason maps a generation error string to a closed
// set of safe category names so failed [MODEL_REQUEST] audits are diagnosable
// without ever logging raw prompts, credentials, or upstream error text (#8727).
func classifyModelRequestFailureReason(errText string) string {
	lower := strings.ToLower(strings.TrimSpace(errText))
	if lower == "" {
		return "unknown"
	}
	switch {
	case strings.Contains(lower, "context canceled") ||
		strings.Contains(lower, "context cancelled") ||
		strings.Contains(lower, "interrupted") ||
		strings.Contains(lower, "user stopped") ||
		strings.Contains(lower, "aborted"):
		return "canceled"
	case strings.Contains(lower, "context deadline exceeded") ||
		strings.Contains(lower, "timed out") ||
		strings.Contains(lower, "timeout"):
		return "timeout"
	case strings.Contains(lower, "credit balance is too low") ||
		strings.Contains(lower, "insufficient credit") ||
		strings.Contains(lower, "insufficient_quota") ||
		strings.Contains(lower, "payment required") ||
		strings.Contains(lower, "billing"):
		return "credit_balance_low"
	case strings.Contains(lower, "quota") ||
		strings.Contains(lower, "usage limit") ||
		strings.Contains(lower, "token limit") ||
		strings.Contains(lower, "spending limit") ||
		strings.Contains(lower, "limit reached"):
		return "quota_exceeded"
	case strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "too many requests") ||
		strings.Contains(lower, "429") ||
		strings.Contains(lower, "overloaded") ||
		strings.Contains(lower, "capacity") ||
		strings.Contains(lower, "529"):
		return "rate_limited"
	case strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "401") ||
		strings.Contains(lower, "invalid api key") ||
		strings.Contains(lower, "invalid user api key") ||
		strings.Contains(lower, "not logged in") ||
		strings.Contains(lower, "not signed in") ||
		strings.Contains(lower, "please run /login") ||
		strings.Contains(lower, "authentication") ||
		strings.Contains(lower, "oauth") ||
		strings.Contains(lower, "token expired"):
		return "auth_required"
	case strings.Contains(lower, "forbidden") ||
		strings.Contains(lower, "403") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "access denied") ||
		strings.Contains(lower, "not allowed"):
		return "permission_denied"
	case strings.Contains(lower, "model not found") ||
		strings.Contains(lower, "model_not_found") ||
		strings.Contains(lower, "unknown model") ||
		strings.Contains(lower, "model not available") ||
		strings.Contains(lower, "invalid model") ||
		strings.Contains(lower, "unsupported model") ||
		strings.Contains(lower, "unknown provider for model"):
		return "model_unavailable"
	case strings.Contains(lower, "context length") ||
		strings.Contains(lower, "prompt is too long") ||
		strings.Contains(lower, "maximum context") ||
		strings.Contains(lower, "token count exceeds") ||
		strings.Contains(lower, "input is too long"):
		return "context_too_long"
	case strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "dial tcp") ||
		strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "tls") ||
		strings.Contains(lower, "bad gateway") ||
		strings.Contains(lower, "service unavailable") ||
		strings.Contains(lower, "gateway timeout") ||
		strings.Contains(lower, "502") ||
		strings.Contains(lower, "503") ||
		strings.Contains(lower, "504") ||
		strings.Contains(lower, "eof"):
		return "network_error"
	case strings.Contains(lower, "exit status") ||
		strings.Contains(lower, "exited with") ||
		strings.Contains(lower, "process exited") ||
		strings.Contains(lower, "failed to start") ||
		strings.Contains(lower, "executable file not found"):
		return "cli_exit_error"
	case strings.Contains(lower, "api error") ||
		strings.Contains(lower, "internal server error") ||
		strings.Contains(lower, "invalid_request_error") ||
		strings.Contains(lower, "upstream") ||
		strings.Contains(lower, "500") ||
		strings.Contains(lower, "400"):
		return "provider_error"
	default:
		return "unknown"
	}
}
