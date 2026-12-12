package agycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/procshutdown"
)

const agyUsageProbeTimeout = 20 * time.Second

// runAgyUsageCommand runs `agy usage --json` with the prepared account environment.
// Swapped in unit tests to verify parsing, environment isolation, and error mapping.
var runAgyUsageCommand = runAgyUsageCLI

// ReadAccountUsage asks `agy usage --json` (agy 1.5.22+) for the selected account's
// plan allowance: the 5-hour and weekly windows of each model group. It starts no
// conversation, runs no model turn, and relies on the unmodified CLI so OAuth token
// refresh and endpoint selection stay in agy itself.
func ReadAccountUsage(ctx context.Context, environment []string) (llmtypes.AccountUsage, error) {
	result := llmtypes.AccountUsage{CheckedAt: time.Now().UTC()}
	home := agyEnvValue(environment, "HOME")
	if UsesAPIKey(home, agyEnvValue(environment, "GEMINI_API_KEY")) {
		return result, nil
	}
	if home == "" {
		return result, llmtypes.AccountUsageFailure("no_account_home")
	}
	userHome, _ := os.UserHomeDir()
	env := agyUsageEnv(environment, home, userHome)
	requestedAt := time.Now().UTC()
	stdout, stderr, err := runAgyUsageCommand(ctx, env)
	if err != nil {
		var failure llmtypes.AccountUsageFailure
		if errors.As(err, &failure) {
			return result, failure
		}
		if len(bytes.TrimSpace(stdout)) > 0 {
			if parsed, parseErr := parseAgyAccountUsage(stdout, requestedAt); parseErr == nil {
				return parsed, nil
			} else if errors.As(parseErr, &failure) && failure != "unreadable" {
				return result, failure
			}
		}
		return result, classifyAgyUsageError(string(stderr) + "\n" + string(stdout))
	}
	return parseAgyAccountUsage(stdout, requestedAt)
}

func runAgyUsageCLI(ctx context.Context, env []string) ([]byte, []byte, error) {
	binary, err := exec.LookPath("agy")
	if err != nil {
		return nil, nil, llmtypes.AccountUsageFailure("cli_unavailable")
	}
	dir, err := os.MkdirTemp("", "agy-account-usage-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, agyUsageProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "usage", "--json")
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	procshutdown.SetGroup(cmd)
	procshutdown.KillGroupOnCancel(cmd)
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, nil, llmtypes.AccountUsageFailure("timeout")
	}
	return stdout.Bytes(), stderr.Bytes(), err
}

// agyUsageEnv prepares the subprocess environment for `agy usage --json`.
// Auto-updates and browser popups are always disabled, and TERM is forced to
// "dumb" (dropping any inherited TERM/COLORTERM) because agy 1.5.22 hangs inside
// CLI store initialization on `agy usage --json` when TERM is a color terminal
// such as xterm-256color without an interactive TTY. When probing a separate
// per-connection account HOME (different from the host's own home), file storage
// is forced (matching provider_setup.go and agyAccountEnv) so agy never reads
// the shared system keychain instead of that account's own login file.
func agyUsageEnv(environment []string, home, userHome string) []string {
	separateHome := home != "" && (userHome == "" || filepath.Clean(home) != filepath.Clean(userHome))
	out := make([]string, 0, len(environment)+5)
	ssh := ""
	for _, entry := range environment {
		if strings.HasPrefix(entry, agyDisableAutoUpdateEnv+"=") ||
			strings.HasPrefix(entry, "NO_OPEN_BROWSER=") ||
			strings.HasPrefix(entry, "TERM=") ||
			strings.HasPrefix(entry, "COLORTERM=") ||
			strings.HasPrefix(entry, "GEMINI_API_KEY=") ||
			strings.HasPrefix(entry, "GOOGLE_API_KEY=") {
			continue
		}
		if separateHome {
			if strings.HasPrefix(entry, "AGY_ACP_FORCE_FILE_STORAGE=") {
				continue
			}
			if value, ok := strings.CutPrefix(entry, "SSH_CONNECTION="); ok {
				ssh = value
				continue
			}
		}
		out = append(out, entry)
	}
	if separateHome {
		if strings.TrimSpace(ssh) == "" {
			ssh = AgyFileLoginSSHConnection
		}
		out = append(out, "SSH_CONNECTION="+ssh, "AGY_ACP_FORCE_FILE_STORAGE=1")
	}
	return append(out, agyDisableAutoUpdateEnv+"=true", "NO_OPEN_BROWSER=1", "TERM=dumb")
}

func agyEnvValue(environment []string, key string) string {
	prefix := key + "="
	value := ""
	for _, entry := range environment {
		if v, ok := strings.CutPrefix(entry, prefix); ok {
			value = strings.TrimSpace(v)
		}
	}
	return value
}

func classifyAgyUsageError(text string) llmtypes.AccountUsageFailure {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "please sign in"),
		strings.Contains(lower, "not signed in"),
		strings.Contains(lower, "authentication required"),
		strings.Contains(lower, "unauthenticated"):
		return llmtypes.AccountUsageFailure("not_signed_in")
	case strings.Contains(lower, "unknown command"),
		strings.Contains(lower, "usage of agy"):
		return llmtypes.AccountUsageFailure("unsupported")
	default:
		return llmtypes.AccountUsageFailure("probe_failed")
	}
}

type agyUsageBucket struct {
	ID                string   `json:"id"`
	Window            string   `json:"window"`
	Description       *string  `json:"description"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
	Disabled          bool     `json:"disabled"`
}

type agyUsageGroup struct {
	Name    string           `json:"name"`
	Buckets []agyUsageBucket `json:"buckets"`
}

type agyQuotaWindow struct {
	label  string
	used   float64
	resets time.Time
}

func parseAgyAccountUsage(raw []byte, requestedAt time.Time) (llmtypes.AccountUsage, error) {
	result := llmtypes.AccountUsage{CheckedAt: requestedAt.UTC()}
	var response struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		Command *struct {
			Name string `json:"name"`
			Data *struct {
				Groups  []agyUsageGroup  `json:"groups"`
				Buckets []agyUsageBucket `json:"buckets"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return result, llmtypes.AccountUsageFailure("unreadable")
	}
	if response.Status != "" && !strings.EqualFold(response.Status, "SUCCESS") {
		return result, classifyAgyUsageError(response.Error)
	}
	if response.Command == nil || response.Command.Data == nil {
		return result, llmtypes.AccountUsageFailure("unreadable")
	}
	groups := response.Command.Data.Groups
	if len(groups) == 0 && len(response.Command.Data.Buckets) > 0 {
		groups = []agyUsageGroup{{Buckets: response.Command.Data.Buckets}}
	}
	seen := map[string]bool{}
	for _, window := range agyUsageWindows(groups, requestedAt) {
		if seen[window.label] {
			continue
		}
		seen[window.label] = true
		percent := window.used
		result.AddWindow(window.label, &percent, window.resets)
	}
	return result, nil
}

// agyUsageWindows maps `agy usage --json` groups into plan-limit windows.
// Gemini comes first so a chat's plan line, which keeps the first 5-hour and
// weekly window, shows the default models' allowance.
func agyUsageWindows(groups []agyUsageGroup, requestedAt time.Time) []agyQuotaWindow {
	var gemini, others []agyQuotaWindow
	for _, group := range groups {
		for _, b := range group.Buckets {
			if b.Disabled || b.RemainingFraction == nil || math.IsNaN(*b.RemainingFraction) {
				continue
			}
			var minutes int
			label := ""
			switch b.Window {
			case "5h":
				minutes, label = 5*60, "5-hour limit"
			case "weekly":
				minutes, label = 7*24*60, "Weekly limit"
			default:
				continue
			}
			family := strings.TrimSpace(group.Name)
			switch {
			case strings.HasPrefix(b.ID, "gemini-argon-"):
				family = firstNonEmpty(family, "Gemini Argon")
			case strings.HasPrefix(b.ID, "gemini-carbon-"):
				family = firstNonEmpty(family, "Gemini Carbon")
			case strings.HasPrefix(b.ID, "gemini-"):
				family = "Gemini"
			case strings.HasPrefix(b.ID, "3p-"):
				family = "Claude & GPT"
			}
			family = firstNonEmpty(family, b.ID)
			remaining := math.Max(0, math.Min(1, *b.RemainingFraction))
			reset, parseErr := time.Parse(time.RFC3339, b.ResetTime)
			// `agy usage --json` reports Unix epoch (1970-01-01T00:00:00Z) for untouched buckets,
			// and some endpoints report a rolling full-window reset; neither has a real reset time yet.
			if parseErr != nil || reset.Unix() <= 0 {
				reset = time.Time{}
			} else if remaining == 1 && (b.Description == nil || strings.TrimSpace(*b.Description) == "") && math.Abs(reset.Sub(requestedAt).Minutes()-float64(minutes)) <= 1 {
				reset = time.Time{}
			}
			window := agyQuotaWindow{label: family + " · " + label, used: (1 - remaining) * 100, resets: reset}
			if family == "Gemini" {
				gemini = append(gemini, window)
			} else {
				others = append(others, window)
			}
		}
	}
	return append(gemini, others...)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
