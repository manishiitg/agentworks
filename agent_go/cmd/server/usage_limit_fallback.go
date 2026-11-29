package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

// usageLimitFallbackAccount is a ready account the server offers on a usage-limit
// failure card so the person can switch and continue in one click (#4859).
type usageLimitFallbackAccount struct {
	Engine       string `json:"engine"`
	Provider     string `json:"provider"`
	ConnectionID string `json:"connection_id"`
	ModelID      string `json:"model_id,omitempty"`
	DisplayName  string `json:"display_name"`
	AccentColor  string `json:"accent_color,omitempty"`
	SameProvider bool   `json:"same_provider,omitempty"`
	QuotaSummary string `json:"quota_summary,omitempty"`
}

func (api *StreamingAPI) usageLimitFallbackAccounts(ctx context.Context, userID, sessionID string) (bool, []usageLimitFallbackAccount) {
	if api == nil || strings.TrimSpace(userID) == "" || strings.TrimSpace(sessionID) == "" || api.agentProfiles == nil {
		return false, nil
	}
	if !websiteDeviceClaims(GetUserFromContext(ctx)) {
		return false, nil
	}
	if api.eventStore != nil {
		if owner := api.eventStore.GetSessionOwner(sessionID); owner != "" && owner != userID {
			return false, nil
		}
	}
	tab, found := chatContextTabForSession(ctx, userID, sessionID)
	if !found || !productChatTab(tab) {
		return false, nil
	}
	profile, err := api.agentProfiles.Resolve(tab.ProfileID, 0, userID)
	if err != nil {
		return false, nil
	}
	projectID, _, _ := strings.Cut(strings.TrimSpace(tab.Record.ConversationKey), ":")
	binding, _, err := resolveConversationBindingForUser(ctx, userID, profile, projectID)
	if err != nil {
		return false, nil
	}
	if crewSetupLocked(binding.WorkspacePath, userID) {
		return false, nil
	}
	if crewTabWriteError(ctx, userID, profile.ID, tab.Record.ConversationKey, binding.WorkspacePath) != nil {
		return false, nil
	}
	next, known := api.chatNextModel(userID, tab)
	currentProvider := strings.TrimSpace(next.Provider)
	currentConn := ""
	if currentProvider != "" {
		currentConn = canonicalProviderConnectionID(currentProvider, chatUsageConnection(tab.Record.ConnectionID, next, known, false))
	}
	optionsByProvider := map[string]agentprofiles.ProviderOption{}
	for _, opt := range profile.Runtime.ProviderOptions {
		key := strings.ToLower(strings.TrimSpace(opt.Provider))
		if key == "" {
			continue
		}
		if _, exists := optionsByProvider[key]; !exists {
			optionsByProvider[key] = opt
		}
	}
	views, err := api.listProviderAccountViews(ctx, userID, false, providerAccountScope{
		Principal:     userID,
		WorkspacePath: binding.WorkspacePath,
		Product:       profile.Product,
	})
	if err != nil {
		return true, nil
	}

	type candidate struct {
		account   usageLimitFallbackAccount
		maxPct    float64
		nearLimit bool
	}
	var candidates []candidate
	for _, view := range views {
		option, offered := optionsByProvider[strings.ToLower(strings.TrimSpace(view.Provider))]
		if !offered || !view.Usable || view.Paused {
			continue
		}
		if view.Configured != nil && !*view.Configured {
			continue
		}
		connID := canonicalProviderConnectionID(view.Provider, view.ID)
		sameProvider := currentProvider != "" && sameChatProvider(view.Provider, currentProvider)
		if sameProvider && connID == currentConn {
			continue
		}
		if signIn, needed := accountSignIns.get(view.Provider, connID); needed && signIn.Needed {
			continue
		}
		maxPct := -1.0
		quotaSummary := ""
		if snapshot, hasSnap := subscriptionLimits.get(view.Provider, connID); hasSnap {
			exhausted := false
			var limits []chatUsageLimit
			for _, w := range snapshot.Windows {
				if w.UsedPercent >= 100 {
					exhausted = true
					break
				}
				if w.UsedPercent > maxPct {
					maxPct = w.UsedPercent
				}
				var resets time.Time
				if w.ResetsAt != nil {
					resets = *w.ResetsAt
				}
				limits = appendChatUsageLimit(limits, chatProbeWindowName(w.Label), w.UsedPercent, resets)
			}
			if exhausted {
				continue
			}
			parts := make([]string, 0, len(limits))
			for _, l := range limits {
				parts = append(parts, fmt.Sprintf("%s %.0f%%", l.Label, l.UsedPercent))
			}
			quotaSummary = strings.Join(parts, " · ")
		}
		if quotaSummary == "" && accountBilling(ctx, view.Provider, connID) == billingAPIKey {
			quotaSummary = "API key"
		}
		modelID := pickFallbackModelID(option, view.AllowedModels, sameProvider, next.ModelID)
		if modelID == "" {
			continue
		}
		candidates = append(candidates, candidate{
			account: usageLimitFallbackAccount{
				Engine:       option.ID,
				Provider:     view.Provider,
				ConnectionID: connID,
				ModelID:      modelID,
				DisplayName:  fallbackAccountDisplayName(option, view),
				AccentColor:  view.AccentColor,
				SameProvider: sameProvider,
				QuotaSummary: quotaSummary,
			},
			maxPct:    maxPct,
			nearLimit: maxPct >= 80,
		})
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.account.SameProvider != b.account.SameProvider {
			return a.account.SameProvider
		}
		if a.nearLimit != b.nearLimit {
			return !a.nearLimit
		}
		aKnown, bKnown := a.maxPct >= 0, b.maxPct >= 0
		if aKnown != bKnown {
			return aKnown
		}
		if aKnown && bKnown && a.maxPct != b.maxPct {
			return a.maxPct < b.maxPct
		}
		return strings.ToLower(a.account.DisplayName) < strings.ToLower(b.account.DisplayName)
	})
	out := make([]usageLimitFallbackAccount, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.account)
	}
	return true, out
}

func pickFallbackModelID(option agentprofiles.ProviderOption, allowed []string, sameProvider bool, currentModelID string) string {
	allowedSet := len(allowed) > 0
	isAllowed := func(id string) bool {
		id = strings.TrimSpace(id)
		if id == "" || !providerOptionOffersModel(option, currentCodingAgentModel(option.Provider, id)) {
			return false
		}
		if !allowedSet {
			return true
		}
		for _, a := range allowed {
			if strings.EqualFold(strings.TrimSpace(a), id) {
				return true
			}
		}
		return false
	}
	if sameProvider && isAllowed(currentModelID) {
		return strings.TrimSpace(currentModelID)
	}
	if isAllowed(option.ModelID) {
		return strings.TrimSpace(option.ModelID)
	}
	for _, id := range allowed {
		if isAllowed(id) {
			return strings.TrimSpace(id)
		}
	}
	for _, id := range option.Models {
		if isAllowed(id) {
			return strings.TrimSpace(id)
		}
	}
	return strings.TrimSpace(option.ModelID)
}

func fallbackAccountDisplayName(option agentprofiles.ProviderOption, view providerAccountView) string {
	name := strings.TrimSpace(view.DisplayName)
	providerLabel := firstNonEmptyTrimmed(option.Label, view.Provider)
	if view.Relation == "server" && (name == "" || name == adminManagedProviderAccountName) {
		if !IsMultiUserMode() {
			return providerLabel + " · This Mac"
		}
		return providerLabel + " · Company"
	}
	if name == "" {
		return providerLabel
	}
	return name
}

// switchChatAccountAndContinue switches a chat's account through the authoritative
// chat-models handler, cancels any pending usage-limit auto-resume, and returns
// the continuation prompt for the chat to send immediately (#4859).
func (api *StreamingAPI) switchChatAccountAndContinue(ctx context.Context, owner string, tab chatContextTab, req chatModelSwitchRequest) (int, string, string) {
	sessionID := tab.Record.SessionID
	if api.sessionTurnRunning(sessionID) {
		return http.StatusConflict, "This chat is busy. Try again when its reply has finished.", ""
	}
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	if req.ProjectID == "" {
		req.ProjectID, _, _ = strings.Cut(strings.TrimSpace(tab.Record.ConversationKey), ":")
	}
	req.Engine = strings.TrimSpace(req.Engine)
	req.ConnectionID = strings.TrimSpace(req.ConnectionID)
	if req.ProjectID == "" || req.Engine == "" {
		return http.StatusBadRequest, "Choose the account to switch to.", ""
	}
	r := (&http.Request{}).WithContext(ctx)
	status, body := scheduleHandler(r, api.handleAgentProfileChatModels, http.MethodPost, "/api/agent-profiles/"+tab.ProfileID+"/chat-models", map[string]string{"id": tab.ProfileID}, nil, map[string]string{
		"project_id":       req.ProjectID,
		"conversation_key": tab.Record.ConversationKey,
		"engine":           req.Engine,
		"model_id":         strings.TrimSpace(req.ModelID),
		"reasoning_effort": strings.TrimSpace(req.ReasoningEffort),
		"connection_id":    req.ConnectionID,
	})
	if status >= http.StatusBadRequest {
		var refusal struct {
			Error any `json:"error"`
		}
		_ = json.Unmarshal(body, &refusal)
		msg := ""
		switch v := refusal.Error.(type) {
		case string:
			msg = v
		case map[string]any:
			if m, ok := v["message"].(string); ok {
				msg = m
			}
		}
		if strings.TrimSpace(msg) == "" {
			msg = "Could not switch to that account. Try another account or open AI accounts."
		}
		return status, msg, ""
	}

	// Cancel and prune any scheduled usage-limit recovery so it never fires on the old plan later.
	_ = api.cancelUsageLimitRecovery(sessionID, "person_switched_account")
	queueLock := productConversationRegistryMutex(conversationTurnQueuePath(owner))
	queueLock.Lock()
	if turns, err := api.readConversationTurnQueue(ctx, owner); err == nil {
		if kept, perr := api.pruneUsageLimitContinues(ctx, owner, turns); perr == nil {
			hasRemaining := slices.ContainsFunc(kept, func(t queuedConversationTurn) bool {
				return t.UserID == owner && t.SessionID == sessionID
			})
			if !hasRemaining {
				api.conversationTurnQueueMu.Lock()
				if owners := api.conversationTurnQueueOwners[sessionID]; owners != nil {
					delete(owners, owner)
					if len(owners) == 0 {
						delete(api.conversationTurnQueueOwners, sessionID)
					}
				}
				api.conversationTurnQueueMu.Unlock()
			}
		}
	}
	queueLock.Unlock()

	chatUsageSubjects.Lock()
	delete(chatUsageSubjects.bySession, sessionID)
	chatUsageSubjects.Unlock()

	label := firstNonEmptyTrimmed(req.Label, req.Engine)
	log.Printf("[USAGE_LIMIT_RECOVERY] session=%s owner=%s engine=%s connection=%s action=switched_and_continued", sessionID, owner, req.Engine, req.ConnectionID)
	return http.StatusOK, fmt.Sprintf("Switched to %s.", label), usageLimitContinueMessage
}
