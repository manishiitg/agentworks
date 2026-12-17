package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

// Team Catch up (#8829, approved 17 Dec 2026): one inline flow with 3-layer prompt precedence
// (built-in default -> Team default editable by owners/co-owners -> optional per-user override),
// server-synced per-viewer/per-project/per-teammate caught_up_at timestamps, and server-verified
// viewer-only eligibility for both the Catch up helper and Continue in chat (respecting Pairing
// and co-owner inherited chat reads from #8491).

const (
	teamCatchUpDefaultPrompt = "Focus on decisions made, meaningful progress, blockers, and anything that needs my attention. Keep it concise — not a raw activity log — and include dates and sources."
	teamCatchUpPromptMax     = 1000
	teamCatchUpSeenMax       = 200
	teamCatchUpTeamFile      = "catch_up.json"
	teamCatchUpUsersDir      = "catch_up_users"
)

type teamCatchUpTeamConfig struct {
	TeamPrompt string `json:"team_prompt,omitempty"`
	UpdatedBy  string `json:"updated_by,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

type teamCatchUpUserState struct {
	Prompt    string           `json:"prompt,omitempty"`
	UpdatedAt string           `json:"updated_at,omitempty"`
	Seen      map[string]int64 `json:"seen,omitempty"`
}

// teamCatchUpHelper identifies one of the viewer's own agents verified server-side as strictly viewer-only
// (neither paired nor readable by a project co-owner via crewCoOwnerReadsChat).
type teamCatchUpHelper struct {
	Key     string `json:"key"`
	ChatKey string `json:"chat_key"`
	Address string `json:"address,omitempty"`
}

type teamCatchUpView struct {
	DefaultPrompt       string              `json:"default_prompt"`
	TeamPrompt          string              `json:"team_prompt"`
	PersonalPrompt      string              `json:"personal_prompt"`
	EffectivePrompt     string              `json:"effective_prompt"`
	PromptSource        string              `json:"prompt_source"` // "personal" | "team" | "default"
	CanEditTeam         bool                `json:"can_edit_team"`
	Seen                map[string]int64    `json:"seen"`
	PrivateHelpers      []teamCatchUpHelper `json:"private_helpers"`
	PrivateChatKeys     []string            `json:"private_chat_keys"`
	NewChatViewerOnly   bool                `json:"new_chat_viewer_only"`
	PrivateHelperReason string              `json:"private_helper_reason,omitempty"`
}

func isTeamCatchUpAction(action string) bool {
	return action == "catch_up_get" || action == "catch_up_save_prompt" || action == "catch_up_mark_seen"
}

func teamCatchUpAdmitted(claims *UserClaims, project string, write bool) (crewTeam, bool, error) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !crewTeamClaims(claims, project, write) {
		return crewTeam{}, false, crewChecklistRefusal{"token_scope", "Use your own account to access Team Catch up"}
	}
	if !crewTeamAccountActive(claims.UserID) {
		return crewTeam{}, false, crewChecklistRefusal{"account_inactive", "Join this Team to use Catch up"}
	}
	team, err := readCrewTeam(project)
	if err == nil {
		if crewTeamReachOpen(team, claims.UserID) || crewTeamOwnerReach(team, claims.UserID) || (team.On && crewChecklistProjectPerson(project, claims.UserID)) {
			return team, true, nil
		}
	}
	if crewServerOnlineTeamMember(project, claims.UserID) {
		return team, err == nil, nil
	}
	if err != nil {
		return crewTeam{}, false, crewChecklistRefusal{"no_team", "Join this Team to use Catch up"}
	}
	if !team.On {
		return crewTeam{}, false, crewChecklistRefusal{"team_off", "Turn on Team to use Catch up"}
	}
	return crewTeam{}, false, crewChecklistRefusal{"not_member", "Join this Team to use Catch up"}
}

// teamCatchUpCanEditTeam allows project owners and co-owners on online projects, and the Team owner on Mac Teams.
func teamCatchUpCanEditTeam(team crewTeam, hasTeam bool, project, user string) bool {
	user = strings.TrimSpace(user)
	if user == "" {
		return false
	}
	if crewLivesOnServer(project) {
		return ownerOfCrewProjectID(project) == user || crewServerProjectBuilder(project, user)
	}
	return hasTeam && team.OwnerID == user
}

func teamCatchUpUserFilePath(dir, userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return filepath.Join(dir, teamCatchUpUsersDir, hex.EncodeToString(sum[:16])+".json")
}

func readTeamCatchUpTeamConfig(dir string) (teamCatchUpTeamConfig, error) {
	var cfg teamCatchUpTeamConfig
	raw, err := os.ReadFile(filepath.Join(dir, teamCatchUpTeamFile))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return teamCatchUpTeamConfig{}, nil
	}
	cfg.TeamPrompt = strings.TrimSpace(cfg.TeamPrompt)
	return cfg, nil
}

func readTeamCatchUpUserState(dir, userID string) (teamCatchUpUserState, error) {
	state := teamCatchUpUserState{Seen: map[string]int64{}}
	raw, err := os.ReadFile(teamCatchUpUserFilePath(dir, userID))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if json.Unmarshal(raw, &state) != nil {
		return teamCatchUpUserState{Seen: map[string]int64{}}, nil
	}
	state.Prompt = strings.TrimSpace(state.Prompt)
	if state.Seen == nil {
		state.Seen = map[string]int64{}
	}
	return state, nil
}

// teamCatchUpChatViewerOnly verifies that no other person can read userID's chatKey in project,
// checking both Pairing/audience and co-owner inherited chat read (#8491 crewCoOwnerReadsChat).
func teamCatchUpChatViewerOnly(
	project, userID string,
	team crewTeam,
	hasTeam bool,
	reg crewTeamRegisteredAgent,
	registered bool,
	record *ProductConversationRecord,
	coOwnerPeers []string,
	now time.Time,
) (bool, string) {
	chatKey := firstNonEmptyTrimmed(reg.ChatKey, reg.ID)
	if record != nil && record.ConversationKey != "" {
		chatKey = record.ConversationKey
	}
	if chatKey == "" || hiddenFromTabStrip(chatKey) || crewFunctionTabKey(chatKey) || crewOfflineCopyHomeKey(project, chatKey) {
		return false, "internal_chat"
	}
	if registered {
		if reg.Kind == "terminal" {
			return false, "terminal_chat"
		}
		eff := reg
		if hasTeam {
			eff = team.withProjectRecord(reg)
		}
		if eff.audience() != crewTeamAudienceOnlyMe {
			return false, "paired"
		}
		if hasTeam && eff.ID != "" && team.pairViewFor(eff.ID, now) != nil {
			return false, "paired"
		}
	}
	// Check #8491 co-owner inherited read and explicit co-owner admission on online projects.
	if len(coOwnerPeers) > 0 {
		for _, peer := range coOwnerPeers {
			if record != nil && crewCoOwnerReadsChat(project, userID, peer, *record) {
				return false, "co_owner_reads_chat"
			}
			if record == nil && !IsLocalMode() && crewLivesOnServer(project) && reg.Place != "mac" &&
				(chatKey == project || ordinaryProjectChatKey(project, chatKey)) {
				return false, "co_owner_reads_chat"
			}
			if !IsLocalMode() && crewLivesOnServer(project) {
				if admitted, _ := crewServerCoOwnerAdmits(project, userID, chatKey, peer); admitted {
					return false, "co_owner_reads_chat"
				}
			}
		}
	}
	return true, ""
}

type teamCatchUpViewerOnlySummary struct {
	helpers           []teamCatchUpHelper
	privateChatKeys   []string
	newChatViewerOnly bool
	reason            string
}

func teamCatchUpViewerOnlyState(ctx context.Context, team crewTeam, hasTeam bool, project, userID string) teamCatchUpViewerOnlySummary {
	peers := crewCoOwnerReadPeerIDs(project, userID)
	out := teamCatchUpViewerOnlySummary{
		helpers:           []teamCatchUpHelper{},
		privateChatKeys:   []string{},
		newChatViewerOnly: len(peers) == 0,
	}
	now := time.Now().UTC()
	doc, _ := readCrewConversationRegistryDocScoped(ctx, userID)
	recordsByKey := map[string]ProductConversationRecord{}
	for _, rec := range doc.Entries {
		if rec.ProfileID != crewProfileID || strings.TrimSpace(rec.SessionID) == "" || crewResourceProjectID(rec.ConversationKey) != project {
			continue
		}
		recordsByKey[rec.ConversationKey] = rec
	}

	type candidate struct {
		key        string
		chatKey    string
		reg        crewTeamRegisteredAgent
		registered bool
		record     *ProductConversationRecord
		isServer   bool
	}
	candidates := map[string]candidate{}
	onServer := !IsLocalMode() && crewLivesOnServer(project)

	for chatKey, rec := range recordsByKey {
		if hiddenFromTabStrip(chatKey) || crewFunctionTabKey(chatKey) || crewOfflineCopyHomeKey(project, chatKey) {
			continue
		}
		recCopy := rec
		var reg crewTeamRegisteredAgent
		registered := false
		if hasTeam {
			reg, registered = team.registeredAgent(userID, chatKey)
		}
		id := chatKey
		if registered && reg.ID != "" {
			id = reg.ID
		}
		candidates[chatKey] = candidate{
			key:        id,
			chatKey:    chatKey,
			reg:        reg,
			registered: registered,
			record:     &recCopy,
			isServer:   onServer,
		}
	}

	if hasTeam {
		for _, reg := range team.Agents {
			if reg.OwnerID != userID || reg.Kind == "terminal" {
				continue
			}
			chatKey := firstNonEmptyTrimmed(reg.ChatKey, reg.ID)
			if chatKey == "" {
				continue
			}
			if existing, ok := candidates[chatKey]; ok {
				existing.reg = reg
				existing.registered = true
				if reg.ID != "" {
					existing.key = reg.ID
				}
				candidates[chatKey] = existing
				continue
			}
			var recPtr *ProductConversationRecord
			if rec, ok := recordsByKey[chatKey]; ok {
				recCopy := rec
				recPtr = &recCopy
			}
			candidates[chatKey] = candidate{
				key:        firstNonEmptyTrimmed(reg.ID, chatKey),
				chatKey:    chatKey,
				reg:        reg,
				registered: true,
				record:     recPtr,
				isServer:   onServer && reg.Place != "mac",
			}
		}
	}

	keys := make([]string, 0, len(candidates))
	for k := range candidates {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	sawCoOwnerBlock := false
	for _, k := range keys {
		c := candidates[k]
		ok, reason := teamCatchUpChatViewerOnly(project, userID, team, hasTeam, c.reg, c.registered, c.record, peers, now)
		if !ok {
			if reason == "co_owner_reads_chat" {
				sawCoOwnerBlock = true
			}
			continue
		}
		if !slices.Contains(out.privateChatKeys, c.chatKey) {
			out.privateChatKeys = append(out.privateChatKeys, c.chatKey)
		}
		addr := ""
		if c.isServer {
			addr = bridgeChatAddress(userID, crewProfileID, project, c.chatKey)
		}
		out.helpers = append(out.helpers, teamCatchUpHelper{
			Key:     c.key,
			ChatKey: c.chatKey,
			Address: addr,
		})
	}

	if len(out.helpers) == 0 {
		if sawCoOwnerBlock || !out.newChatViewerOnly {
			out.reason = "co_owner_reads_chat"
		} else {
			out.reason = "no_private_helper"
		}
	}
	logOnChange(
		fmt.Sprintf("catch_up_helper|%s|%s|%d|%d|%t|%s", project, userID, len(out.helpers), len(out.privateChatKeys), out.newChatViewerOnly, out.reason),
		"[TEAM_CATCH_UP] event=helper_check project=%s user=%s helpers=%d private_chats=%d new_chat_viewer_only=%t co_owner_peers=%d reason=%s",
		teamLogID(project), logUsernameForUserID(userID), len(out.helpers), len(out.privateChatKeys), out.newChatViewerOnly, len(peers), firstNonEmptyTrimmed(out.reason, "ok"),
	)
	return out
}

func buildTeamCatchUpView(cfg teamCatchUpTeamConfig, state teamCatchUpUserState, canEditTeam bool, viewerOnly teamCatchUpViewerOnlySummary) teamCatchUpView {
	effective := teamCatchUpDefaultPrompt
	source := "default"
	if cfg.TeamPrompt != "" {
		effective = cfg.TeamPrompt
		source = "team"
	}
	if state.Prompt != "" {
		effective = state.Prompt
		source = "personal"
	}
	seen := make(map[string]int64, len(state.Seen))
	for k, v := range state.Seen {
		if k != "" && v > 0 {
			seen[k] = v
		}
	}
	return teamCatchUpView{
		DefaultPrompt:       teamCatchUpDefaultPrompt,
		TeamPrompt:          cfg.TeamPrompt,
		PersonalPrompt:      state.Prompt,
		EffectivePrompt:     effective,
		PromptSource:        source,
		CanEditTeam:         canEditTeam,
		Seen:                seen,
		PrivateHelpers:      viewerOnly.helpers,
		PrivateChatKeys:     viewerOnly.privateChatKeys,
		NewChatViewerOnly:   viewerOnly.newChatViewerOnly,
		PrivateHelperReason: viewerOnly.reason,
	}
}

func (api *StreamingAPI) teamCatchUpAction(ctx context.Context, claims *UserClaims, project, action string, args map[string]any) (any, error) {
	write := action != "catch_up_get"
	team, hasTeam, err := teamCatchUpAdmitted(claims, project, write)
	if err != nil {
		return nil, err
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		return nil, fmt.Errorf("Catch up storage is unavailable")
	}
	lock := crewTeamRecordMutex(dir)
	lock.Lock()
	defer lock.Unlock()

	userID := claims.UserID
	canEditTeam := teamCatchUpCanEditTeam(team, hasTeam, project, userID)

	switch action {
	case "catch_up_get":
		cfg, err := readTeamCatchUpTeamConfig(dir)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up settings. Try again")
		}
		state, err := readTeamCatchUpUserState(dir, userID)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up settings. Try again")
		}
		viewerOnly := teamCatchUpViewerOnlyState(ctx, team, hasTeam, project, userID)
		return buildTeamCatchUpView(cfg, state, canEditTeam, viewerOnly), nil

	case "catch_up_save_prompt":
		scope := strings.ToLower(strings.TrimSpace(externalArg(args, "scope")))
		if scope == "" {
			scope = "personal"
		}
		if scope != "personal" && scope != "team" {
			log.Printf("[TEAM_CATCH_UP] event=prompt_refused scope=%q project=%s user=%s reason=invalid_scope", scope, teamLogID(project), logUsernameForUserID(userID))
			return nil, fmt.Errorf("Choose scope personal or team")
		}
		prompt := ""
		if raw, ok := args["prompt"]; ok && raw != nil {
			s, ok := raw.(string)
			if !ok {
				log.Printf("[TEAM_CATCH_UP] event=prompt_refused scope=%s project=%s user=%s reason=invalid_prompt", scope, teamLogID(project), logUsernameForUserID(userID))
				return nil, fmt.Errorf("Provide prompt as plain text")
			}
			prompt = strings.TrimSpace(s)
		}
		if utf8.RuneCountInString(prompt) > teamCatchUpPromptMax {
			log.Printf("[TEAM_CATCH_UP] event=prompt_refused scope=%s project=%s user=%s reason=too_long", scope, teamLogID(project), logUsernameForUserID(userID))
			return nil, fmt.Errorf("Keep the Catch up prompt under %d characters", teamCatchUpPromptMax)
		}
		if scope == "team" && !canEditTeam {
			log.Printf("[TEAM_CATCH_UP] event=prompt_refused scope=team project=%s user=%s reason=owner_or_co_owner_required", teamLogID(project), logUsernameForUserID(userID))
			return nil, crewChecklistRefusal{"owner_or_co_owner_required", "Only project owners and co-owners can edit the Team Catch up prompt"}
		}

		cfg, err := readTeamCatchUpTeamConfig(dir)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up settings. Try again")
		}
		state, err := readTeamCatchUpUserState(dir, userID)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up settings. Try again")
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if scope == "team" {
			cfg.TeamPrompt = prompt
			cfg.UpdatedBy = userID
			cfg.UpdatedAt = now
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, fmt.Errorf("Couldn't save the Team Catch up prompt. Try again")
			}
			if err := fsutil.WriteJSONAtomic(filepath.Join(dir, teamCatchUpTeamFile), cfg, 0o600); err != nil {
				return nil, fmt.Errorf("Couldn't save the Team Catch up prompt. Try again")
			}
		} else {
			state.Prompt = prompt
			state.UpdatedAt = now
			userPath := teamCatchUpUserFilePath(dir, userID)
			if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
				return nil, fmt.Errorf("Couldn't save your Catch up prompt. Try again")
			}
			if err := fsutil.WriteJSONAtomic(userPath, state, 0o600); err != nil {
				return nil, fmt.Errorf("Couldn't save your Catch up prompt. Try again")
			}
		}
		log.Printf("[TEAM_CATCH_UP] event=prompt_saved scope=%s project=%s user=%s reset=%t len=%d", scope, teamLogID(project), logUsernameForUserID(userID), prompt == "", utf8.RuneCountInString(prompt))
		viewerOnly := teamCatchUpViewerOnlyState(ctx, team, hasTeam, project, userID)
		return buildTeamCatchUpView(cfg, state, canEditTeam, viewerOnly), nil

	case "catch_up_mark_seen":
		rawSeen, ok := args["seen"]
		if !ok || rawSeen == nil {
			return nil, fmt.Errorf("Give seen timestamps as a map of person ID to unix milliseconds")
		}
		encoded, err := json.Marshal(rawSeen)
		if err != nil {
			return nil, fmt.Errorf("Give seen timestamps as a map of person ID to unix milliseconds")
		}
		var updates map[string]int64
		if err := json.Unmarshal(encoded, &updates); err != nil || len(updates) == 0 || len(updates) > teamCatchUpSeenMax {
			return nil, fmt.Errorf("Give between 1 and %d seen timestamps", teamCatchUpSeenMax)
		}
		state, err := readTeamCatchUpUserState(dir, userID)
		if err != nil {
			return nil, fmt.Errorf("Couldn't read Catch up state. Try again")
		}
		if state.Seen == nil {
			state.Seen = map[string]int64{}
		}
		changed := 0
		for personID, ts := range updates {
			personID = strings.TrimSpace(personID)
			if personID == "" || len(personID) > 128 || ts <= 0 {
				continue
			}
			if ts > state.Seen[personID] {
				state.Seen[personID] = ts
				changed++
			}
		}
		if changed > 0 {
			state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			userPath := teamCatchUpUserFilePath(dir, userID)
			if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
				return nil, fmt.Errorf("Couldn't save Catch up progress. Try again")
			}
			if err := fsutil.WriteJSONAtomic(userPath, state, 0o600); err != nil {
				return nil, fmt.Errorf("Couldn't save Catch up progress. Try again")
			}
		}
		log.Printf("[TEAM_CATCH_UP] event=seen_updated project=%s user=%s people=%d changed=%d", teamLogID(project), logUsernameForUserID(userID), len(updates), changed)
		outSeen := make(map[string]int64, len(state.Seen))
		for k, v := range state.Seen {
			if k != "" && v > 0 {
				outSeen[k] = v
			}
		}
		return map[string]any{"seen": outSeen}, nil
	}
	return nil, fmt.Errorf("Unknown Catch up action")
}
