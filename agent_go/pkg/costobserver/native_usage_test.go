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
