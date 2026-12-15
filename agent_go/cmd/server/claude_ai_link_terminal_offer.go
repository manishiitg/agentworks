package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

const (
	claudeAITerminalOfferNeedID = "claude-ai-terminal-offer"
	claudeAITerminalSettingKey  = "remoteControlAtStartup"
)

var claudeAITerminalOfferButtons = []string{"Turn on", "Not now"}

type claudeAITerminalOfferRecord struct {
	Status string `json:"status"` // "accepted" or "dismissed"
	Reason string `json:"reason,omitempty"`
	At     string `json:"at,omitempty"`
}

type claudeAITerminalOfferStore struct {
	Users map[string]claudeAITerminalOfferRecord `json:"users,omitempty"`
}

var claudeAITerminalOfferMu sync.Mutex
var claudeAITerminalOfferShownAt = map[string]time.Time{}

// claudeAITerminalOfferStatePath stores the per-person one-time decision outside
// the per-chat claude-ai-link directory so it never collides with chat state files.
func claudeAITerminalOfferStatePath() string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(base, "agentworks", "claude-ai-link-terminal-offer.json")
}

// claudeUserSettingsPath returns ~/.claude/settings.json, the only settings
// file where Claude Code honours remoteControlAtStartup (verified against
// Claude Code binary: repo-scoped settings cannot enable Remote Control).
func claudeUserSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "settings.json")
}

func claudeAITerminalEnvRefusal() string {
	if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" || strings.TrimSpace(os.Getenv("ANTHROPIC_AUTH_TOKEN")) != "" {
		return "api_key"
	}
	if strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")) != "" ||
		strings.TrimSpace(os.Getenv("CLAUDE_CODE_USE_BEDROCK")) != "" ||
		strings.TrimSpace(os.Getenv("CLAUDE_CODE_USE_VERTEX")) != "" {
		return "proxy"
	}
	if strings.TrimSpace(os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")) != "" {
		return "shared_org"
	}
	return ""
}

func claudeAITerminalHasInstallOrLink(userID, settingsPath string) bool {
	if settingsPath != "" {
		if info, err := os.Stat(filepath.Dir(settingsPath)); err == nil && info.IsDir() {
			return true
		}
	}
	claudeAILinkChats.Lock()
	linked := claudeAILinkChats.notified[userID]
	claudeAILinkChats.Unlock()
	if linked {
		return true
	}
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(base, "agentworks", "claude-ai-link"))
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			return true
		}
	}
	return false
}

// inspectClaudeTerminalRemoteControlSetting checks whether remoteControlAtStartup
// is unset, already set (with its value), or unparseable in settingsPath.
func inspectClaudeTerminalRemoteControlSetting(settingsPath string) (state string, detail string) {
	if strings.TrimSpace(settingsPath) == "" {
		return "skipped", "no_home"
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "unset", ""
		}
		return "skipped", "read_error"
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "unset", ""
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return "skipped", "unparseable_settings"
	}
	if val, exists := obj[claudeAITerminalSettingKey]; exists && val != nil {
		return "already_set", fmt.Sprint(val)
	}
	return "unset", ""
}

// writeClaudeTerminalRemoteControlSetting sets remoteControlAtStartup: true in
// settingsPath while preserving all other user settings. Refuses to overwrite
// corrupt/non-object JSON.
func writeClaudeTerminalRemoteControlSetting(settingsPath string) error {
	if strings.TrimSpace(settingsPath) == "" {
		return fmt.Errorf("Could not find your home folder for ~/.claude/settings.json.")
	}
	obj := map[string]any{}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(settingsPath); err == nil {
		mode = info.Mode().Perm()
		if mode == 0 {
			mode = 0o600
		}
		raw, readErr := os.ReadFile(settingsPath)
		if readErr != nil {
			return fmt.Errorf("Could not read ~/.claude/settings.json: %w", readErr)
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
			if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
				return fmt.Errorf("Could not update ~/.claude/settings.json because it is not valid JSON.")
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("Could not inspect ~/.claude/settings.json: %w", err)
	}
	obj[claudeAITerminalSettingKey] = true
	encoded, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	dir := filepath.Dir(settingsPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, settingsPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func readClaudeAITerminalOfferStore(statePath string) claudeAITerminalOfferStore {
	out := claudeAITerminalOfferStore{Users: map[string]claudeAITerminalOfferRecord{}}
	if strings.TrimSpace(statePath) == "" {
		return out
	}
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return out
	}
	var loaded claudeAITerminalOfferStore
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return out
	}
	if loaded.Users == nil {
		loaded.Users = map[string]claudeAITerminalOfferRecord{}
	}
	return loaded
}

func saveClaudeAITerminalOfferDecision(statePath, userID, status, reason string) error {
	if strings.TrimSpace(statePath) == "" {
		return fmt.Errorf("Could not find config directory to save your choice.")
	}
	store := readClaudeAITerminalOfferStore(statePath)
	store.Users[userID] = claudeAITerminalOfferRecord{
		Status: status,
		Reason: reason,
		At:     time.Now().UTC().Format(time.RFC3339),
	}
	encoded, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	dir := filepath.Dir(statePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".terminal-offer-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, statePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// claudeAITerminalOfferNeed returns the one-time Needs-you offer card to turn
// on remoteControlAtStartup for terminal Claude (owner D3, #8241), or nil when
// ineligible, already set, or already answered.
func (api *StreamingAPI) claudeAITerminalOfferNeed(ctx context.Context, userID string) (*soloWorkNeed, bool) {
	userID = strings.TrimSpace(userID)
	if userID == "" || !featureflags.On(claudeAILinkFlag) || !IsLocalMode() || IsMultiUserMode() {
		return nil, false
	}
	if reason := claudeAITerminalEnvRefusal(); reason != "" {
		logOnChange("claude_ai_link_terminal_offer|"+userID, "[CLAUDE_AI_LINK] event=terminal_offer action=skipped person=%s reason=%s", userID, reason)
		return nil, false
	}
	accounts, err := api.listClaudeAILinkAccounts(ctx, userID)
	if err != nil || len(accounts) == 0 {
		logOnChange("claude_ai_link_terminal_offer|"+userID, "[CLAUDE_AI_LINK] event=terminal_offer action=skipped person=%s reason=no_eligible_account", userID)
		return nil, false
	}
	settingsPath := claudeUserSettingsPath()
	if !claudeAITerminalHasInstallOrLink(userID, settingsPath) {
		logOnChange("claude_ai_link_terminal_offer|"+userID, "[CLAUDE_AI_LINK] event=terminal_offer action=skipped person=%s reason=no_claude_install", userID)
		return nil, false
	}
	statePath := claudeAITerminalOfferStatePath()
	claudeAITerminalOfferMu.Lock()
	defer claudeAITerminalOfferMu.Unlock()

	if statePath == "" {
		logOnChange("claude_ai_link_terminal_offer|"+userID, "[CLAUDE_AI_LINK] event=terminal_offer action=skipped person=%s reason=no_state_dir", userID)
		return nil, false
	}
	store := readClaudeAITerminalOfferStore(statePath)
	if rec, answered := store.Users[userID]; answered && strings.TrimSpace(rec.Status) != "" {
		return nil, false
	}
	state, detail := inspectClaudeTerminalRemoteControlSetting(settingsPath)
	switch state {
	case "already_set":
		logOnChange("claude_ai_link_terminal_offer|"+userID, "[CLAUDE_AI_LINK] event=terminal_offer action=already_set person=%s reason=%s", userID, detail)
		return nil, false
	case "skipped":
		logOnChange("claude_ai_link_terminal_offer|"+userID, "[CLAUDE_AI_LINK] event=terminal_offer action=skipped person=%s reason=%s", userID, detail)
		return nil, false
	}
	shownAt, ok := claudeAITerminalOfferShownAt[userID]
	if !ok {
		shownAt = time.Now().UTC()
		claudeAITerminalOfferShownAt[userID] = shownAt
	}
	logOnChange("claude_ai_link_terminal_offer|"+userID, "[CLAUDE_AI_LINK] event=terminal_offer action=shown person=%s reason=unset", userID)
	ownerLabel := firstNonEmptyTrimmed(shareOwnerLabel(userID), "You")
	return &soloWorkNeed{
		ID:      claudeAITerminalOfferNeedID,
		Line:    "Also show your terminal Claude on claude.ai?",
		Message: "Turns on remoteControlAtStartup in ~/.claude/settings.json so new terminal Claude sessions appear on claude.ai and in the Claude app too.",
		For:     ownerLabel,
		ForMe:   true,
		Buttons: append([]string(nil), claudeAITerminalOfferButtons...),
		Agent:   "AgentWorks",
		Person:  ownerLabel,
		Mine:    true,
		Solo:    true,
		State:   "open",
		At:      shownAt,
	}, true
}

// answerClaudeAITerminalOffer handles Turn on / Not now / Dismiss for the
// one-time terminal Claude Remote Control offer (#8241).
func (api *StreamingAPI) answerClaudeAITerminalOffer(_ context.Context, userID, button string) (apicontract.NeedAnswerResponse, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || !featureflags.On(claudeAILinkFlag) || !IsLocalMode() || IsMultiUserMode() {
		return apicontract.NeedAnswerResponse{}, crewWorkRefusal{"not_waiting", "That offer is no longer available"}
	}
	return answerClaudeAITerminalOfferWithPaths(userID, button, claudeUserSettingsPath(), claudeAITerminalOfferStatePath(), func() {
		livefeed.Default.PublishToUser(livefeed.NeedsYou, userID, "")
	})
}

func answerClaudeAITerminalOfferWithPaths(userID, button, settingsPath, statePath string, publish func()) (apicontract.NeedAnswerResponse, error) {
	btn := strings.TrimSpace(button)
	claudeAITerminalOfferMu.Lock()
	defer claudeAITerminalOfferMu.Unlock()

	store := readClaudeAITerminalOfferStore(statePath)
	if rec, answered := store.Users[userID]; answered && strings.TrimSpace(rec.Status) != "" {
		return apicontract.NeedAnswerResponse{}, crewWorkRefusal{"not_waiting", "That offer was already answered"}
	}
	switch {
	case strings.EqualFold(btn, "Turn on"):
		if err := writeClaudeTerminalRemoteControlSetting(settingsPath); err != nil {
			log.Printf("[CLAUDE_AI_LINK] event=terminal_offer action=skipped person=%s reason=write_failed", userID)
			return apicontract.NeedAnswerResponse{}, err
		}
		if err := saveClaudeAITerminalOfferDecision(statePath, userID, "accepted", "turn_on"); err != nil {
			return apicontract.NeedAnswerResponse{}, err
		}
		delete(claudeAITerminalOfferShownAt, userID)
		log.Printf("[CLAUDE_AI_LINK] event=terminal_offer action=accepted person=%s reason=turn_on", userID)
		if publish != nil {
			publish()
		}
		return apicontract.NeedAnswerResponse{
			Answer:    "Turn on",
			Delivered: true,
			Note:      "Turned on remoteControlAtStartup in ~/.claude/settings.json. New terminal Claude sessions will show on claude.ai.",
		}, nil
	case strings.EqualFold(btn, "Not now") || crewWorkDismissing(btn, claudeAITerminalOfferButtons):
		reason := "not_now"
		answer := "Not now"
		if !strings.EqualFold(btn, "Not now") {
			reason = "dismiss"
			answer = firstNonEmptyTrimmed(btn, "Dismiss")
		}
		if err := saveClaudeAITerminalOfferDecision(statePath, userID, "dismissed", reason); err != nil {
			return apicontract.NeedAnswerResponse{}, err
		}
		delete(claudeAITerminalOfferShownAt, userID)
		log.Printf("[CLAUDE_AI_LINK] event=terminal_offer action=dismissed person=%s reason=%s", userID, reason)
		if publish != nil {
			publish()
		}
		return apicontract.NeedAnswerResponse{
			Answer:    answer,
			Delivered: true,
			Note:      "Got it — won't ask again.",
		}, nil
	default:
		return apicontract.NeedAnswerResponse{}, fmt.Errorf("Answer with one of its buttons: %s", strings.Join(claudeAITerminalOfferButtons, ", "))
	}
}
