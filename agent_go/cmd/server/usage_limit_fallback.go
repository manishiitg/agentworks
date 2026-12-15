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
	"unicode"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// usageLimitFallbackAccount is a ready account the server offers on a usage-limit
// failure card so the person can switch and continue in one click (#4859).
type usageLimitFallbackAccount = apicontract.UsageLimitFallbackAccount

func (api *StreamingAPI) usageLimitFallbackAccounts(ctx context.Context, userID, sessionID string) (bool, []usageLimitFallbackAccount) {
	return api.chatFallbackAccounts(ctx, userID, sessionID, "")
}

// capacityFallbackReason marks a model-at-capacity failure card (#6125): the
// account is fine, the model is not, so another model on the same account is
// offered first, then same-app accounts, then another app; at most three.
const capacityFallbackReason = "model_capacity"
const capacityFallbackMax = 3

func (api *StreamingAPI) chatFallbackAccounts(ctx context.Context, userID, sessionID, reason string) (bool, []usageLimitFallbackAccount) {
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
	var sameAccountModel *usageLimitFallbackAccount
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
			if reason == capacityFallbackReason && sameAccountModel == nil {
				if other := pickOtherModelID(option, view.AllowedModels, next.ModelID); other != "" {
					sameAccountModel = &usageLimitFallbackAccount{
						Engine:       option.ID,
						Provider:     view.Provider,
						ConnectionID: connID,
						ModelID:      other,
						DisplayName:  chatModelDisplayLabel(profile.Runtime, option.ID, other) + " · same account",
						AccentColor:  view.AccentColor,
						SameProvider: true,
					}
				}
			}
			continue
		}
		if signIn, needed := accountSignIns.get(view.Provider, connID); needed && signIn.Needed {
			continue
		}
		modelID := pickFallbackModelID(option, view.AllowedModels, sameProvider, next.ModelID)
		if modelID == "" {
			continue
		}
		maxPct := -1.0
		quotaSummary := ""
		if snapshot, hasSnap := subscriptionLimits.get(view.Provider, connID); hasSnap {
			selected := selectChatUsageLimits(view.Provider, modelID, snapshot.Windows)
			exhausted := false
			for _, l := range selected {
				if !fallbackLimitAppliesToModel(view.Provider, modelID, l.Label) {
					continue
				}
				if l.UsedPercent >= 100 {
					exhausted = true
					break
				}
				if l.UsedPercent > maxPct {
					maxPct = l.UsedPercent
				}
			}
			// Fallback safety: if no window mapped through selectChatUsageLimits (for example an
			// unknown provider label), still respect 100% exhaustion on raw snapshot windows.
			if len(selected) == 0 {
				for _, w := range snapshot.Windows {
					if w.UsedPercent >= 100 {
						exhausted = true
						break
					}
					if w.UsedPercent > maxPct {
						maxPct = w.UsedPercent
					}
				}
			}
			if exhausted {
				continue
			}
			parts := make([]string, 0, len(selected))
			for _, l := range selected {
				if strings.Contains(l.Label, " · ") {
					continue
				}
				parts = append(parts, fmt.Sprintf("%s %.0f%%", l.Label, l.UsedPercent))
			}
			quotaSummary = strings.Join(parts, " · ")
		}
		if quotaSummary == "" && accountBilling(ctx, view.Provider, connID) == billingAPIKey {
			quotaSummary = "API key"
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
	out := make([]usageLimitFallbackAccount, 0, len(candidates)+1)
	if sameAccountModel != nil {
		out = append(out, *sameAccountModel)
	}
	for _, c := range candidates {
		out = append(out, c.account)
	}
	if reason == capacityFallbackReason && len(out) > capacityFallbackMax {
		out = out[:capacityFallbackMax]
	}
	return true, out
}

// fallbackLimitAppliesToModel reports whether a projected plan window applies to the candidate
// fallback model. Cursor's Auto and API pools are distinct; all other providers' windows are
// already filtered to the active model by selectChatUsageLimits.
func fallbackLimitAppliesToModel(provider, model, label string) bool {
	if chatProviderKey(provider) != "cursor" {
		return true
	}
	isAuto := strings.EqualFold(strings.TrimSpace(model), "auto")
	switch label {
	case "month · Auto":
		return isAuto || strings.TrimSpace(model) == ""
	case "month · API":
		return strings.TrimSpace(model) != "" && !isAuto
	default:
		return true
	}
}

// pickOtherModelID is a model this account may use other than the one at
// capacity: the option's default first, then the account's allowed models,
// then the option's list. "" when there is none.
func pickOtherModelID(option agentprofiles.ProviderOption, allowed []string, currentModelID string) string {
	current := strings.TrimSpace(currentModelID)
	if current == "" {
		current = strings.TrimSpace(option.ModelID)
	}
	ok := func(id string) bool {
		id = strings.TrimSpace(id)
		if id == "" || strings.EqualFold(id, current) || strings.EqualFold(id, "auto") || !providerOptionOffersModel(option, currentCodingAgentModel(option.Provider, id)) {
			return false
		}
		if len(allowed) == 0 {
			return true
		}
		return slices.ContainsFunc(allowed, func(a string) bool { return strings.EqualFold(strings.TrimSpace(a), id) })
	}
	for _, id := range append(append([]string{option.ModelID}, allowed...), option.Models...) {
		if ok(id) {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// logCapacityHandoff records what a model-at-capacity card offered (#6125):
// event=shown with the choices, or event=refused with why none were offered.
func logCapacityHandoff(sessionID, userID string, canSwitch bool, choices []usageLimitFallbackAccount) {
	if !canSwitch {
		log.Printf("[CAPACITY_HANDOFF] event=refused session=%s user=%s reason=cannot_switch", sessionID, userID)
		return
	}
	if len(choices) == 0 {
		log.Printf("[CAPACITY_HANDOFF] event=refused session=%s user=%s reason=no_ready_choice", sessionID, userID)
		return
	}
	labels := make([]string, 0, len(choices))
	for _, c := range choices {
		labels = append(labels, c.Provider+"/"+c.ConnectionID+"/"+c.ModelID)
	}
	log.Printf("[CAPACITY_HANDOFF] event=shown session=%s user=%s choices=%d first_provider=%s first_account=%s first_model=%s options=%s", sessionID, userID, len(choices), choices[0].Provider, choices[0].ConnectionID, choices[0].ModelID, strings.Join(labels, ","))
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
	if providerLabel != "" && !fallbackNameMentionsProvider(name, providerLabel, view.Provider) {
		return providerLabel + " · " + name
	}
	return name
}

func fallbackNameMentionsProvider(name, providerLabel, provider string) bool {
	lowerName := strings.ToLower(name)
	if strings.Contains(lowerName, strings.ToLower(providerLabel)) {
		return true
	}
	words := strings.FieldsFunc(lowerName, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	var markers []string
	if labelWords := strings.Fields(strings.ToLower(providerLabel)); len(labelWords) > 0 {
		markers = append(markers, labelWords[0])
	}
	if prefix, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(provider)), "-"); prefix != "" {
		markers = append(markers, prefix)
	}
	for _, word := range words {
		if slices.Contains(markers, word) {
			return true
		}
	}
	return false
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
	req.ModelID = strings.TrimSpace(req.ModelID)
	req.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
	req.ConnectionID = strings.TrimSpace(req.ConnectionID)
	if req.ProjectID == "" || req.Engine == "" {
		return http.StatusBadRequest, "Choose the account to switch to.", ""
	}
	// Preserve the chat's existing reasoning effort when switching accounts on the same provider
	// without an explicit override (#8272).
	if req.ReasoningEffort == "" {
		if current, ok := api.chatNextModel(owner, tab); ok && strings.TrimSpace(current.ReasoningEffort) != "" && (strings.EqualFold(req.Engine, current.Engine) || sameChatProvider(req.Engine, current.Provider)) {
			req.ReasoningEffort = strings.TrimSpace(current.ReasoningEffort)
		}
	}
	r := (&http.Request{}).WithContext(ctx)
	status, body := scheduleHandler(r, api.handleAgentProfileChatModels, http.MethodPost, "/api/agent-profiles/"+tab.ProfileID+"/chat-models", map[string]string{"id": tab.ProfileID}, nil, map[string]string{
		"project_id":       req.ProjectID,
		"conversation_key": tab.Record.ConversationKey,
		"engine":           req.Engine,
		"model_id":         req.ModelID,
		"reasoning_effort": req.ReasoningEffort,
		"connection_id":    req.ConnectionID,
	})
	capacity := req.Reason == capacityFallbackReason
	if status >= http.StatusBadRequest {
		if capacity {
			log.Printf("[CAPACITY_HANDOFF] event=refused session=%s user=%s provider=%s account=%s model=%s reason=switch_failed status=%d", sessionID, owner, req.Engine, req.ConnectionID, req.ModelID, status)
		}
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
	log.Printf("[USAGE_LIMIT_RECOVERY] session=%s owner=%s engine=%s model=%s effort=%s connection=%s action=switched_and_continued", sessionID, owner, req.Engine, req.ModelID, req.ReasoningEffort, req.ConnectionID)
	if capacity {
		log.Printf("[CAPACITY_HANDOFF] event=chosen session=%s user=%s provider=%s account=%s model=%s reason=model_capacity", sessionID, owner, req.Engine, req.ConnectionID, req.ModelID)
	}
	return http.StatusOK, fmt.Sprintf("Switched to %s.", label), usageLimitContinueMessage
}
