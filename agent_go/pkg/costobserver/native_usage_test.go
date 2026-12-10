package costobserver

import (
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costledger"
	"github.com/manishiitg/multi-llm-provider-go/pkg/nativeusage"
)

func TestNativeEntryPiProviderReportedCostFallback(t *testing.T) {
	base := costledger.Entry{
		SessionID: "sess-pi-1",
		UserID:    "user-1",
		AccountID: "global:pi-cli",
		ModelID:   "custom/local-model",
	}
	usd := 0.0425
	rec := nativeusage.Record{
		ID:              "msg-1",
		NativeSessionID: "pi-native-1",
		Model:           "custom/local-model",
		Timestamp:       time.Date(2026, 12, 10, 6, 0, 0, 0, time.UTC),
		Input:           1200,
		Output:          300,
		CacheRead:       400,
		EstimatedUSD:    &usd,
	}

	got := NativeEntry(base, "pi-cli", rec)
	if got.TotalCostUSD != usd || got.CostUSDSource != "provider" || got.PricingSource != "provider" || got.BillingBasis != "provider_actual" {
		t.Fatalf("pi provider-reported fallback = cost=%v source=%q pricing=%q basis=%q", got.TotalCostUSD, got.CostUSDSource, got.PricingSource, got.BillingBasis)
	}

	rec.EstimatedUSD = nil
	unpriced := NativeEntry(base, "pi-cli", rec)
	if unpriced.TotalCostUSD != 0 || unpriced.BillingBasis != "unpriced" {
		t.Fatalf("unknown model without provider cost must stay unpriced, got cost=%v basis=%q", unpriced.TotalCostUSD, unpriced.BillingBasis)
	}
}

func TestPiGoogleAIUltraMarkedPlanIncludedNotUnpriced(t *testing.T) {
	base := costledger.Entry{
		SessionID: "sess-pi-ultra",
		UserID:    "user-1",
		AccountID: "acct-ultra",
		ModelID:   "google-ai-ultra/gemini-4-neon",
	}
	rec := nativeusage.Record{
		ID:              "msg-ultra-1",
		NativeSessionID: "pi-native-ultra",
		Model:           "google-ai-ultra/gemini-4-neon",
		Timestamp:       time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		Input:           62485,
		Output:          569,
		CacheRead:       57967,
	}

	got := NativeEntry(base, "pi-cli", rec)
	if got.TotalCostUSD != 0 {
		t.Fatalf("TotalCostUSD = %v, want 0", got.TotalCostUSD)
	}
	if got.BillingBasis != "subscription_shadow" || got.PricingSource != "plan_included" {
		t.Fatalf("got basis=%q pricing=%q, want subscription_shadow/plan_included", got.BillingBasis, got.PricingSource)
	}
	if got.EffectiveModelID != "google-ai-ultra/gemini-4-neon" {
		t.Fatalf("EffectiveModelID = %q, want google-ai-ultra/gemini-4-neon", got.EffectiveModelID)
	}

	// Bare model ID from older transcripts still inherits the google-ai-ultra prefix from base.ModelID.
	recBare := rec
	recBare.Model = "gemini-4-neon"
	gotBare := NativeEntry(base, "pi-cli", recBare)
	if gotBare.BillingBasis != "subscription_shadow" || gotBare.PricingSource != "plan_included" || gotBare.EffectiveModelID != "google-ai-ultra/gemini-4-neon" {
		t.Fatalf("bare model fallback = basis=%q pricing=%q effective=%q", gotBare.BillingBasis, gotBare.PricingSource, gotBare.EffectiveModelID)
	}

	// billedPerUse must never flip a $0 plan_included entry into per-use billing.
	SetPerUseAccount(func(string, string) bool { return true })
	defer SetPerUseAccount(nil)
	kept := billedPerUse(got)
	if kept.BillingBasis != "subscription_shadow" || kept.PricingSource != "plan_included" {
		t.Fatalf("billedPerUse flipped plan_included entry: basis=%q pricing=%q", kept.BillingBasis, kept.PricingSource)
	}
}
