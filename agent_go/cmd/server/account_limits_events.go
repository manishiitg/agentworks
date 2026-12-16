package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func canonicalEventLimitLabel(name string) string {
	switch strings.TrimSpace(name) {
	case "five_hour", "window_300m":
		return "5-hour limit"
	case "seven_day", "window_10080m":
		return "Weekly limit"
	case "month":
		return "Monthly total"
	default:
		return strings.TrimSpace(name)
	}
}

// The SDK stamps the generation's selected account before streaming starts.
// Never substitute the next menu selection, current session handle or a guessed
// server default when a delayed event arrives after an account switch.
func (api *StreamingAPI) observeAccountLimits(session string, event storeevents.Event) {
	if event.Type != "status_line" || event.Data == nil || event.Timestamp.IsZero() || api.eventStore == nil {
		return
	}
	var status struct {
		Provider     string                 `json:"provider"`
		ConnectionID string                 `json:"connection_id"`
		Metadata     map[string]interface{} `json:"metadata"`
	}
	raw, err := json.Marshal(event.Data.Data)
	if err != nil || json.Unmarshal(raw, &status) != nil {
		return
	}
	windows := (&llmtypes.StatusLine{Metadata: status.Metadata}).RateLimitWindows()
	if len(windows) == 0 {
		return
	}
	provider := firstNonEmptyTrimmed(canonicalChatBillingProvider(status.Provider), status.Provider)
	connectionID := strings.TrimSpace(status.ConnectionID)
	if connectionID == "" {
		logOnChange(fmt.Sprintf("account_limits_drop|unbound|%s", provider), "[ACCOUNT_LIMITS] event=status_line_drop provider=%s account= reason=unbound_connection windows=%d", status.Provider, len(windows))
		return
	}
	if !providerEnabled(provider) {
		logOnChange(fmt.Sprintf("account_limits_drop|disabled|%s|%s", status.Provider, provider), "[ACCOUNT_LIMITS] event=status_line_drop provider=%s canonical=%s account=%s reason=provider_disabled windows=%d", status.Provider, provider, connectionID, len(windows))
		return
	}
	owner := api.eventStore.GetSessionOwner(session)
	if owner == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatUsageProbeTimeout)
	defer cancel()
	// Re-check the event's account admission; resolving its environment does not
	// run a provider or expose credentials. Revoked accounts cannot update quotas.
	if _, allowed := api.chatUsageProbeAccount(ctx, owner, provider, connectionID); !allowed {
		logOnChange(fmt.Sprintf("account_limits_drop|denied|%s|%s|%s", owner, provider, connectionID), "[ACCOUNT_LIMITS] event=status_line_drop provider=%s account=%s owner=%s reason=account_not_admitted windows=%d", provider, connectionID, owner, len(windows))
		return
	}
	var usage llmtypes.AccountUsage
	for _, window := range windows {
		percent := window.UsedPercent
		usage.AddWindow(canonicalEventLimitLabel(window.Name), &percent, window.ResetsAt)
	}
	subscriptionLimits.put(provider, connectionID, "event", event.Timestamp, usage.Windows)
}
