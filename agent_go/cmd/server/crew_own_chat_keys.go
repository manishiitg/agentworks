package server

import (
	"context"
	"log"
	"slices"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/mcpagent/agent/codeexec"
)

// Your own keys in your own chat (owner, 26 Nov, #4165; updated 30 Nov, #4966): in an online project the person's
// own turns (turns they typed in their own chat, schedules and Watchers they own, and messages from their own agents
// when the work started with them) also get the keys and sign-in apps in their own personal vault, beside the project's
// vault and company keys. The project's key/app wins on a name/provider clash, and the person's own key wins over a
// company key. Requests from teammates or Users, bots, webhooks, workflows, and any agent message passed on from a
// non-owner/bot/webhook turn keep the project's and company keys only. A User gets only their own keys, never the main
// owner's.

type ownerOriginatedAgentMessageKey struct{}
type ownerWatcherDispatchKey struct{}

// withOwnerOriginatedAgentMessage marks an internal agent-message turn whose provenance is verified
// server-side as originating from the same user (an interactive turn, schedule, or non-webhook Watcher).
// Never populated from HTTP JSON fields.
func withOwnerOriginatedAgentMessage(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownerOriginatedAgentMessageKey{}, true)
}

func isOwnerOriginatedAgentMessage(ctx context.Context) bool {
	ok, _ := ctx.Value(ownerOriginatedAgentMessageKey{}).(bool)
	return ok
}

// withOwnerWatcherDispatch marks an internal sendAgentMessage call originating from a non-webhook
// Watcher owned by the same user. Never populated from HTTP JSON fields.
func withOwnerWatcherDispatch(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownerWatcherDispatchKey{}, true)
}

func isOwnerWatcherDispatch(ctx context.Context) bool {
	ok, _ := ctx.Value(ownerWatcherDispatchKey{}).(bool)
	return ok
}

// personTypedChatTurn is a turn a person typed in their own chat (used for reply-style UI and next-step cards):
// not a schedule or other automation, not a bot or webhook delivery, not an agent message or an ask from someone else,
// not an automatic notification.
func personTypedChatTurn(ctx context.Context, req QueryRequest, sessionID string, askOnly bool) bool {
	if sender := strings.TrimSpace(req.SharedAgentSender); sender != "" {
		log.Printf("[CREW_OWN_KEYS] session=%s skipped=shared_agent_sender sender=%s", sessionID, logUsernameForUserID(sender))
		return false
	}
	if askOnly || req.IsAutoNotification || strings.TrimSpace(req.BotPlatform) != "" || isScheduledCrewChatDelivery(ctx) ||
		isScheduledSessionIdentity(sessionID, req.TriggeredBy) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(req.TriggeredBy)) {
	case "", "manual", "interactive", "workflow_builder":
		return true
	}
	return false
}

// personOwnVaultTurn reports whether this turn may use the acting person's own personal Vault keys and
// sign-in apps in an online project (#4966):
//   - Allowed: turns the person typed in their own chat, schedules they own, non-webhook Watchers they own,
//     and messages from their own agents when server-verified provenance shows the work started with them.
//   - Blocked: requests from teammates/Users (SharedAgentSender, AgentMessageFromOtherPerson, CrewGuestCaller,
//     askOnly/PinRunMode), bots (BotPlatform), webhooks/API/function triggers, and any agent message passed on
//     from a blocked turn.
func personOwnVaultTurn(ctx context.Context, req QueryRequest, sessionID string, askOnly bool) bool {
	if projectAgentSession(req.AgentProfileConversationKey, sessionID) {
		return false
	}
	if sender := strings.TrimSpace(req.SharedAgentSender); sender != "" {
		log.Printf("[CREW_OWN_KEYS] session=%s skipped=shared_agent_sender sender=%s", sessionID, logUsernameForUserID(sender))
		return false
	}
	if req.AgentMessageFromOtherPerson {
		log.Printf("[CREW_OWN_KEYS] session=%s skipped=other_person_agent_message", sessionID)
		return false
	}
	if askOnly || req.PinRunMode || strings.TrimSpace(req.CrewGuestCaller) != "" ||
		strings.TrimSpace(req.BotPlatform) != "" || ctx.Value(directWebhookExecutionKey{}) != nil {
		return false
	}
	if askedBy := strings.TrimSpace(req.AskedBy); askedBy != "" {
		if actor := mcpCaller(ctx); actor == "" || askedBy != actor {
			log.Printf("[CREW_OWN_KEYS] session=%s skipped=asked_by_other asked_by=%s", sessionID, logUsernameForUserID(askedBy))
			return false
		}
	}
	if strings.HasPrefix(sessionID, "bot-") ||
		strings.HasPrefix(sessionID, "schedule-api--") ||
		strings.HasPrefix(sessionID, "schedule-internal--") ||
		strings.HasPrefix(sessionID, "schedule-webhook--") {
		return false
	}
	trigger := strings.ToLower(strings.TrimSpace(req.TriggeredBy))
	switch trigger {
	case "webhook", "api", "internal", "trigger", "function":
		return false
	case "agent_message":
		if isOwnerOriginatedAgentMessage(ctx) {
			return true
		}
		log.Printf("[CREW_OWN_KEYS] session=%s skipped=non_owner_origin_agent_message", sessionID)
		return false
	case "cron", "schedule", "workflow_schedule":
		return true
	case "", "manual", "interactive", "workflow_builder":
		if isScheduledCrewChatDelivery(ctx) {
			return true
		}
		if req.IsAutoNotification {
			return false
		}
		return true
	default:
		if isScheduledCrewChatDelivery(ctx) {
			return true
		}
		return false
	}
}

// personalVaultSecrets are the keys in the person's own personal vault ("My accounts"), under the names they gave
// them. Nothing is created: a person without a personal vault has none.
func personalVaultSecrets(ctx context.Context, person string) []resolvedSecret {
	list, err := personalVaults(ctx, person)
	if err != nil {
		return nil
	}
	prefix := ""
	for _, v := range list.Vaults {
		if v.Role == "owner" && v.Group.Name == personalVaultName {
			if full, err := vaultSecretName(v.Group.ID, "x"); err == nil {
				prefix = strings.TrimSuffix(full, "x")
			}
		}
	}
	if prefix == "" {
		return nil
	}
	out := []resolvedSecret{}
	for _, row := range visibleGlobalSecrets(ctx, person) {
		if strings.HasPrefix(row.Name, prefix) && strings.TrimSpace(row.Value) != "" {
			out = append(out, resolvedSecret{Name: vaultSecretShortName(row.Name), Value: row.Value})
		}
	}
	return out
}

// mergeOwnChatKeys adds the person's own keys to an online project's turn keys: a name the project's vault has stays
// the project's; a company key with the same name gives way to the person's own.
func mergeOwnChatKeys(turn, personal []resolvedSecret, projectNames map[string]bool) []resolvedSecret {
	if len(personal) == 0 {
		return turn
	}
	at := map[string]int{}
	for i, s := range turn {
		at[s.Name] = i
	}
	out := append([]resolvedSecret{}, turn...)
	for _, p := range personal {
		if projectNames[p.Name] {
			continue
		}
		if i, ok := at[p.Name]; ok {
			out[i] = p // a company key with this name: the person's own wins
			continue
		}
		at[p.Name] = len(out)
		out = append(out, p)
	}
	return out
}

func isWorkflowWorkspaceRoot(workspacePath string) bool {
	return strings.HasPrefix(cleanProjectRoot(workspacePath), "Workflow/")
}

// withOwnChatKeys is an online project's turn keys plus, for a turn the person typed in their own chat, their own
// personal keys. Anything else is returned unchanged.
func (api *StreamingAPI) withOwnChatKeys(ctx context.Context, person, workspacePath string, typed bool, turn []resolvedSecret) []resolvedSecret {
	project := serverCrewForPath(workspacePath)
	if !typed || project == "" || isWorkflowWorkspaceRoot(workspacePath) || strings.TrimSpace(person) == "" {
		return turn
	}
	projectNames := map[string]bool{}
	if contents, err := api.readCrewVault(ctx, project); err == nil {
		for _, name := range contents.SecretNames {
			projectNames[vaultSecretShortName(name)] = true
		}
	}
	// Read as the typing person, never as the Crew vault reader (a User's turn reads the project vault as its owner).
	// Precedence: Project vault > Personal vault > Scoped/Org company keys (#8697).
	scoped := scopedCompanyKeysForPerson(person)
	out := mergeOwnChatKeys(turn, scoped, projectNames)
	personal := personalVaultSecrets(context.Background(), person)
	out = mergeOwnChatKeys(out, personal, projectNames)
	if added := len(out) - len(turn); len(personal) > 0 || len(scoped) > 0 {
		log.Printf("[CREW_OWN_KEYS] project=%s person=%s own_keys=%d scoped_org_keys=%d added=%d", project, logUsernameForUserID(person), len(personal), len(scoped), added)
	}
	return out
}

// Your own sign-in apps in your own chat (#4165): the apps in the typing person's personal vault join an online
// project's turn the same way their keys do. A turn is marked when it starts (markOwnChatTurn); the session's agent
// keeps those personal apps wired with OwnApp delegation tokens, and per-call guards (installOwnChatAppServerGuard
// for discovery/schema lookup and handleVaultRuntimeMCP for execution) hide and refuse them on any turn the person did
// not type — without restarting the coding CLI or losing the prompt cache (#4560). The project's app wins over one of
// yours for the same service, and your own apps are always started and called as you, never as the project's owner.

var (
	ownChatTurns         sync.Map // session -> person, while the current turn may use their personal Vault apps in an online project
	ownerOriginatedTurns sync.Map // session -> person, while the current turn started with that person (for own-agent message propagation)
)

func markOwnChatTurn(sessionID, person, workspacePath string, allowed bool) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	if allowed && !isWorkflowWorkspaceRoot(workspacePath) && strings.TrimSpace(person) != "" {
		ownerOriginatedTurns.Store(sessionID, person)
		if serverCrewForPath(workspacePath) != "" {
			ownChatTurns.Store(sessionID, person)
			return
		}
		ownChatTurns.Delete(sessionID)
		return
	}
	ownerOriginatedTurns.Delete(sessionID)
	ownChatTurns.Delete(sessionID)
}

func isOwnerOriginatedTurn(sessionID, person string) bool {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(person) == "" {
		return false
	}
	got, _ := ownerOriginatedTurns.Load(sessionID)
	s, _ := got.(string)
	return s == person
}

func ownChatTurnPerson(sessionID string) string {
	person, _ := ownChatTurns.Load(sessionID)
	s, _ := person.(string)
	return s
}

// installOwnChatAppServerGuard gates personal Vault app servers on sessionID so
// search_tools and get_api_spec only surface them on turns ownPerson actually
// typed, allowing the coding CLI to stay warm across typed and automated turns (#4560).
func installOwnChatAppServerGuard(sessionID, ownPerson string, ownServers map[string]bool) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	if len(ownServers) == 0 || strings.TrimSpace(ownPerson) == "" {
		codeexec.SetSessionServerGuard(sessionID, nil)
		return
	}
	guarded := make(map[string]bool, len(ownServers))
	for name := range ownServers {
		guarded[name] = true
	}
	codeexec.SetSessionServerGuard(sessionID, func(serverName string) bool {
		if !guarded[serverName] && !guarded[vaultSelectionName(serverName)] {
			return true
		}
		return ownChatTurnPerson(sessionID) == ownPerson
	})
}

type ownChatAppsKey struct{}

// ownChatApps are the apps a turn took from the typing person's personal vault, by connection ID.
type ownChatApps struct {
	person string
	ids    map[string]bool
}

func ownChatAppsFrom(ctx context.Context) ownChatApps {
	own, _ := ctx.Value(ownChatAppsKey{}).(ownChatApps)
	return own
}

// personalVaultAppIDs are the connections in the person's own personal vault ("My accounts").
func personalVaultAppIDs(ctx context.Context, person string) map[string]bool {
	ids := map[string]bool{}
	list, err := personalVaults(ctx, person)
	if err != nil {
		return ids
	}
	for _, v := range list.Vaults {
		if v.Role == "owner" && v.Group.Name == personalVaultName {
			for _, c := range v.Connections {
				if strings.TrimSpace(c.ID) != "" {
					ids[c.ID] = true
				}
			}
		}
	}
	return ids
}

// addOwnChatApps adds, for a live turn the person typed in an online project's chat, the apps in their personal vault.
func addOwnChatApps(ctx context.Context, sessionID, reader string, rows, ownInventory []vaultRuntimeServer, names []string, preferredPicks ...[]string) (context.Context, []vaultRuntimeServer, []string) {
	person := ownChatTurnPerson(sessionID)
	if person == "" {
		return ctx, rows, names
	}
	var picks []string
	if len(preferredPicks) > 0 {
		picks = preferredPicks[0]
	}
	return addOwnChatAppsForPerson(ctx, sessionID, person, reader, rows, ownInventory, names, picks)
}

// addOwnChatAppsForPerson adds person's personal vault apps to an online project's chat picks.
// rows contains only the Crew vault's scoped apps; ownInventory may carry reader's already-fetched full inventory when
// reader == person so no extra Vault read is needed. Every added personal app is marked in ownChatAppsKey so it gets an
// OwnApp delegation token and per-turn guard. For Slack, at most one personal workspace is attached per project,
// preferring the workspace explicitly selected in preferredPicks when present.
func addOwnChatAppsForPerson(ctx context.Context, sessionID, person, reader string, rows, ownInventory []vaultRuntimeServer, names []string, preferredPicks ...[]string) (context.Context, []vaultRuntimeServer, []string) {
	person = strings.TrimSpace(person)
	if person == "" {
		return ctx, rows, names
	}
	ids := personalVaultAppIDs(ctx, person)
	if len(ids) == 0 {
		return ctx, rows, names
	}
	own := ownInventory
	if reader != person || own == nil {
		access, err := vaultAccessFor(ctx, person)
		if err != nil {
			return ctx, rows, names
		}
		own = access.Servers
	}
	projectProviders := map[string]bool{}
	for _, row := range rows {
		if slices.Contains(names, vaultServerName(row.ID)) && !ids[row.ID] && row.Provider != "" {
			projectProviders[strings.ToLower(row.Provider)] = true
		}
	}
	slackOff := false
	preferredSlackID := ""
	if cfg := common.GetSessionShellConfig(sessionID); cfg != nil && strings.TrimSpace(cfg.SlackConnectionID) != "" {
		if id := strings.TrimSpace(cfg.SlackConnectionID); ids[id] {
			for _, row := range own {
				if row.ID == id && strings.EqualFold(row.Provider, "slack") {
					preferredSlackID = id
					break
				}
			}
		}
	}
	if preferredSlackID == "" {
		pref := loadPersonalSlackPreferences(ctx, person)
		slackRoot := ""
		if cfg := common.GetSessionShellConfig(sessionID); cfg != nil {
			slackRoot = normalizeSlackProjectRoot(firstNonEmptyTrimmed(cfg.WorkflowPath, cfg.WorkingDir))
		}
		if slackRoot != "" && strings.TrimSpace(pref.ProjectOverrides[slackRoot]) == personalSlackProjectOff {
			slackOff = true
		} else {
			if ov := strings.TrimSpace(pref.ProjectOverrides[slackRoot]); ov != "" && ov != personalSlackProjectOff && ids[ov] {
				for _, row := range own {
					if row.ID == ov && strings.EqualFold(row.Provider, "slack") {
						preferredSlackID = ov
						break
					}
				}
			}
			if preferredSlackID == "" && len(preferredPicks) > 0 {
				for _, pick := range preferredPicks[0] {
					if id, ok := strings.CutPrefix(vaultSelectionName(strings.TrimSpace(pick)), "vault_"); ok && ids[id] {
						for _, row := range own {
							if row.ID == id && strings.EqualFold(row.Provider, "slack") {
								preferredSlackID = id
								break
							}
						}
					}
					if preferredSlackID != "" {
						break
					}
				}
			}
			if preferredSlackID == "" && pref.DefaultConnectionID != "" && ids[pref.DefaultConnectionID] {
				for _, row := range own {
					if row.ID == pref.DefaultConnectionID && strings.EqualFold(row.Provider, "slack") {
						preferredSlackID = pref.DefaultConnectionID
						break
					}
				}
			}
		}
	}
	rowIDs := make(map[string]bool, len(rows))
	for _, row := range rows {
		rowIDs[row.ID] = true
	}
	taken := map[string]bool{}
	slackTaken := false
	for _, row := range own {
		name := vaultServerName(row.ID)
		if !ids[row.ID] || slices.Contains(names, name) || projectProviders[strings.ToLower(row.Provider)] {
			continue // the project's own app for this service wins
		}
		if strings.EqualFold(row.Provider, "slack") {
			if slackOff {
				continue
			}
			if preferredSlackID != "" && row.ID != preferredSlackID {
				continue
			}
			if slackTaken {
				continue // at most one personal Slack workspace per project
			}
			slackTaken = true
		}
		if !rowIDs[row.ID] {
			rows = append(rows, row)
			rowIDs[row.ID] = true
		}
		names = append(names, name)
		taken[row.ID] = true
	}
	if len(taken) == 0 {
		return ctx, rows, names
	}
	log.Printf("[CREW_OWN_APPS] session=%s person=%s own_apps=%d added=%d", sessionID, logUsernameForUserID(person), len(ids), len(taken))
	return context.WithValue(ctx, ownChatAppsKey{}, ownChatApps{person: person, ids: taken}), rows, names
}
