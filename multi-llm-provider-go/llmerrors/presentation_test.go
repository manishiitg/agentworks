package llmerrors

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// PLAT-872-64: useful provider reasons must not expose credentials in banners or retry rows.
func TestProviderDisplayKeepsReasonAndMasksCredentialsBeforeClipping(t *testing.T) {
	for _, tc := range []struct{ raw, code, step string }{
		{"Cursor SDK turn failed: Model unavailable on Plus. Switch to an included model to continue.", "billing_error", "Choose another model"},
		{"invalid API key; API_KEY=private-value", "authentication_failed", "Update this account"},
		{"Cursor SDK turn failed: [unknown] Invalid User API Key", "authentication_failed", "Update this account"},
		{"Cursor SDK did not start: Sign in again to use Cursor.", "authentication_failed", "Sign in again"},
		{"model not found", "provider_unavailable", "Choose another model"},
		{"internal error: upstream refused; Bearer private-value\nsecond line", "internal_error", "Open technical details"},
		{`internal error: {"api_key":"` + strings.Repeat("private-value", 30) + `"}`, "internal_error", "Open technical details"},
	} {
		d := ProviderDisplay(errors.New(tc.raw))
		if d.Code != tc.code || !strings.Contains(d.NextStep, tc.step) || d.Message == "" || strings.Contains(d.Message, "private-value") || strings.Contains(d.Message, "second line") || len([]rune(d.Message)) > 200 {
			t.Fatalf("unexpected display: %+v", d)
		}
		if tc.code != "internal_error" && d.Retryable {
			t.Fatalf("terminal refusal was retryable: %+v", d)
		}
	}
}

// PLAT-746-158 A4: limits, configuration failures and outages need distinct
// next steps; a billing refusal never promises recovery at a quota reset.
func TestProviderDisplayFailureActions(t *testing.T) {
	for _, tc := range []struct {
		kind  Kind
		code  string
		retry bool
	}{
		{KindBilling, "billing_error", false},
		{KindQuotaExhausted, "quota_exhausted", false},
		{KindRateLimit, "rate_limited", true},
		{KindContextTooLong, "configuration_error", false},
		{KindInvalidRequest, "configuration_error", false},
		{KindServerError, "provider_unavailable", true},
		{KindNetwork, "provider_unavailable", true},
		{KindTimeout, "provider_unavailable", true},
		{KindUserInputRequired, "input_required", false},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			d := ProviderDisplay(&Error{Kind: tc.kind, RetryAt: time.Now().Add(time.Hour), Err: errors.New(`{"message":"diagnostic payload","token":"private-value"}`)})
			if d.Code != tc.code || d.Retryable != tc.retry || d.Message == "" || d.NextStep == "" || strings.Contains(d.Message, "diagnostic") || strings.Contains(d.Message, "private-value") {
				t.Fatalf("unhelpful display: %+v", d)
			}
			if tc.kind == KindBilling && strings.Contains(strings.ToLower(d.Message+d.NextStep), "reset") {
				t.Fatalf("billing promised reset: %+v", d)
			}
		})
	}
}

// PLAT-746-987: native failures keep useful account actions without leaking model credentials.
func TestNativeProviderFailuresHaveSpecificActionsAndMaskedModels(t *testing.T) {
	reset := time.Date(2030, 1, 2, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		failure         *Error
		message, action string
	}{
		{&Error{Provider: "agy-cli", Kind: KindQuotaExhausted, Err: errors.New("Antigravity stopped this turn; it may be out of quota.")}, "may be out of quota", "pick another model"},
		{&Error{Provider: "agy-cli", Kind: KindQuotaExhausted, RetryAt: reset, Err: errors.New("quota")}, "Antigravity quota", "2030-01-02T01:00:00Z"},
		{&Error{Provider: "pi-cli", Kind: KindAuth, Err: errors.New("API_KEY=private-value")}, "not signed in", "/login"},
		{&Error{Provider: "agy-cli", Kind: KindModelNotFound, Model: "model API_KEY=private-value", Err: errors.New("missing")}, "not available for this account", "Pick another model"},
	} {
		display := ProviderDisplay(tc.failure)
		if !strings.Contains(display.Message, tc.message) || !strings.Contains(display.NextStep, tc.action) || strings.Contains(display.Message+display.NextStep, "private-value") {
			t.Fatalf("unhelpful or unsafe display: %+v", display)
		}
	}
}

// #6125: each coding app's "model at capacity" refusal shows model_capacity so the
// chat card can offer another model or account; limits, throttling and other
// failures keep their own codes, and the retry policy (Kind) is unchanged.
func TestProviderDisplayModelCapacityPerApp(t *testing.T) {
	for _, tc := range []struct {
		name, raw, code string
		kind            Kind
	}{
		{"codex at capacity", "codex-cli model at capacity: Selected model is at capacity. Please try a different model. (try again shortly or pick a different model)", "model_capacity", KindUnknown},
		{"codex server_overloaded wrapped", "selected LLM failed: codex-cli/gpt-5.5 [unknown]: codex-cli turn failed: server_overloaded", "model_capacity", KindRateLimit},
		{"codex high demand", "codex-cli turn failed: We're currently experiencing high demand, which may cause temporary errors.", "model_capacity", KindUnknown},
		{"claude overloaded_error", "claude run reported an error result: API Error: 529 {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}", "model_capacity", KindRateLimit},
		{"claude status 529", "API returned unexpected status code: 529", "model_capacity", KindServerError},
		{"gemini overloaded", "agy-cli turn failed: 503 UNAVAILABLE: The model is overloaded. Please try again later.", "model_capacity", KindRateLimit},
		{"cursor overloaded", "Cursor SDK turn failed: [unavailable] The model is currently overloaded", "model_capacity", KindRateLimit},
		{"rate limit stays rate_limited", "rate limit exceeded, retry after 30s", "rate_limited", KindRateLimit},
		{"429 overloaded stays rate_limited", "API returned unexpected status code: 429 overloaded", "rate_limited", KindRateLimit},
		{"usage limit stays quota", "you've hit your usage limit. Try again later.", "quota_exhausted", KindQuotaExhausted},
		{"capacity word in pane is ignored", "codex-cli turn failed: Codex input remained unconfirmed after 8s; latest pane tail: the server is at capacity", "internal_error", KindUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.New(tc.raw)
			if got := KindOf(Classify("", "", err)); got != tc.kind {
				t.Fatalf("kind = %s, want %s (retry policy must not change)", got, tc.kind)
			}
			d := ProviderDisplay(err)
			if d.Code != tc.code {
				t.Fatalf("code = %s, want %s (%+v)", d.Code, tc.code, d)
			}
			if tc.code == "model_capacity" && (!d.Retryable || !strings.Contains(d.NextStep, "another model")) {
				t.Fatalf("capacity display = %+v", d)
			}
		})
	}
}
