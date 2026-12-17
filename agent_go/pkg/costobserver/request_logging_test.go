package costobserver

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

func TestModelRequestLogsKeepUnitsAndExcludeContent(t *testing.T) {
	ledger, err := costledger.NewSQLiteLedger(t.TempDir() + "/costs.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	const private = "private-content-must-not-be-logged"
	observer := New(ledger, "session-request", "owner", "workshop", WithModel("agy-cli", "gemini-test"),
		WithAttribution(ScopeSchedule, "Workflow/example", "run-1", "execution-1"),
		WithSource("workflow-schedule:test", private, "occurrence-1"),
		WithProductAttribution(costledger.Attribution{Activity: "scheduled_run", ProductKind: "workflow", ProductID: "workflow-1", ProductName: private}))
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	now := time.Now().UTC()
	for _, event := range []*unifiedevents.AgentEvent{
		{Type: unifiedevents.LLMGenerationStart, Timestamp: now, SpanID: "success", Data: &unifiedevents.LLMGenerationStartEvent{ModelID: "gemini-test"}},
		{Type: unifiedevents.LLMGenerationStart, Timestamp: now, SpanID: "failure", Data: &unifiedevents.LLMGenerationStartEvent{ModelID: "gemini-test"}},
		{Type: unifiedevents.LLMGenerationError, Timestamp: now, SpanID: "failure", Data: &unifiedevents.LLMGenerationErrorEvent{ModelID: "gemini-test", Error: private}},
	} {
		if err := observer.HandleEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	before, err := ledger.Summarize("", "")
	if err != nil || before.Total.CallCount != 0 {
		t.Fatal("request logging must not charge starts or failed requests")
	}
	completed := &unifiedevents.AgentEvent{Type: unifiedevents.LLMGenerationEnd, Timestamp: now, SpanID: "success", Data: &unifiedevents.LLMGenerationEndEvent{
		Content: private, UsageMetrics: unifiedevents.UsageMetrics{PromptTokens: 10, CompletionTokens: 5},
		BaseEventData: unifiedevents.BaseEventData{Metadata: map[string]interface{}{"llm_call_count": 3, "llm_call_count_source": "native_model_generations", "secret": private}},
	}}
	if err := observer.HandleEvent(context.Background(), completed); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	if strings.Contains(text, private) {
		t.Fatal("request logging exposed content, error text or authored labels")
	}
	for _, want := range []string{`occurred_at="` + now.Format(time.RFC3339Nano) + `"`, `execution_id="execution-1"`, "stage=started unit=native_turn", "stage=failed unit=native_turn", "reason=unknown", "stage=completed unit=native_turn", `source_id="workflow-schedule:test"`, `source_run_id="occurrence-1"`, "recorded_generations=3 count_basis=native_model_generations"} {
		if !strings.Contains(text, want) {
			t.Fatalf("request log missing %q: %s", want, text)
		}
	}
	after, err := ledger.Summarize("", "")
	if err != nil || after.Total.CallCount != 3 || after.Total.AccountingEventCount != 1 {
		t.Fatalf("logging changed usage accounting: %+v, %v", after, err)
	}
}

func TestModelRequestFailedPreservesEveryAuditWithSafeReasonCategory(t *testing.T) {
	ledger, err := costledger.NewSQLiteLedger(t.TempDir() + "/costs.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	const secretPrompt = "top-secret-prompt-and-token-must-never-appear"
	observer := New(ledger, "session-fail", "owner", "workshop", WithModel("claude-code", "claude-sonnet-5-5"))

	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)

	cases := []struct {
		errText string
		want    string
	}{
		{"context canceled while handling " + secretPrompt, "canceled"},
		{"request timed out: " + secretPrompt, "timeout"},
		{"Your credit balance is too low to access the Anthropic API: " + secretPrompt, "credit_balance_low"},
		{"429 too many requests: " + secretPrompt, "rate_limited"},
		{"HTTP 401 unauthorized invalid api key " + secretPrompt, "auth_required"},
		{"model not available: " + secretPrompt, "model_unavailable"},
		{"prompt is too long: " + secretPrompt, "context_too_long"},
		{"claude run failed: exit status 1 (" + secretPrompt + ")", "cli_exit_error"},
		// Repeated identical failure must still emit its own audit line (no dedupe).
		{"claude run failed: exit status 1 (" + secretPrompt + ")", "cli_exit_error"},
	}

	now := time.Now().UTC()
	for i, tc := range cases {
		if err := observer.HandleEvent(context.Background(), &unifiedevents.AgentEvent{
			Type:      unifiedevents.LLMGenerationError,
			Timestamp: now,
			SpanID:    "span-fail",
			Data:      &unifiedevents.LLMGenerationErrorEvent{ModelID: "claude-sonnet-5-5", Error: tc.errText},
		}); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
	}

	text := output.String()
	if strings.Contains(text, secretPrompt) {
		t.Fatalf("failed MODEL_REQUEST log leaked raw error/prompt text: %s", text)
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != len(cases) {
		t.Fatalf("expected %d failed audit lines (every failure preserved), got %d:\n%s", len(cases), len(lines), text)
	}
	for i, tc := range cases {
		want := "reason=" + tc.want
		if !strings.Contains(lines[i], "stage=failed unit=native_turn") || !strings.Contains(lines[i], want) {
			t.Fatalf("line %d = %q, want stage=failed unit=native_turn and %q", i, lines[i], want)
		}
	}
}
