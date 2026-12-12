package agycli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// `agy usage --json` (agy 1.5.22+) returns structured 5-hour and weekly quota
// windows without starting a conversation or needing direct internal RPC calls.
func TestAgyAccountUsageReadsCLIJSON(t *testing.T) {
	payload := `{
		"conversation_id": "",
		"status": "SUCCESS",
		"duration_seconds": 0,
		"num_turns": 0,
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Claude and GPT models",
						"buckets": [
							{"id": "3p-weekly", "window": "weekly", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"},
							{"id": "3p-5h", "window": "5h", "remaining_fraction": 1, "reset_time": "1970-01-01T00:00:00Z"}
						]
					},
					{
						"name": "Gemini Models",
						"buckets": [
							{"id": "gemini-weekly", "window": "weekly", "description": "refreshes in 5 days", "remaining_fraction": 0.86, "reset_time": "2026-12-08T06:04:11Z"},
							{"id": "gemini-5h", "window": "5h", "description": "refreshes in 4 hours", "remaining_fraction": 0.66, "reset_time": "2026-12-03T07:31:52Z"}
						]
					}
				]
			}
		}
	}`

	original := runAgyUsageCommand
	t.Cleanup(func() { runAgyUsageCommand = original })

	var gotEnv []string
	runAgyUsageCommand = func(_ context.Context, env []string) ([]byte, []byte, error) {
		gotEnv = append([]string(nil), env...)
		return []byte(payload), nil, nil
	}

	home := t.TempDir()
	usage, err := ReadAccountUsage(context.Background(), []string{"HOME=" + home, "PATH=/usr/bin", "TERM=xterm-256color", "COLORTERM=truecolor"})
	if err != nil {
		t.Fatal(err)
	}
	envJoined := "\n" + strings.Join(gotEnv, "\n") + "\n"
	for _, want := range []string{
		"\nHOME=" + home + "\n",
		"\nAGY_ACP_FORCE_FILE_STORAGE=1\n",
		"\nSSH_CONNECTION=" + AgyFileLoginSSHConnection + "\n",
		"\nAGY_CLI_DISABLE_AUTO_UPDATE=true\n",
		"\nNO_OPEN_BROWSER=1\n",
		"\nTERM=dumb\n",
	} {
		if !strings.Contains(envJoined, want) {
			t.Fatalf("separate account env missing %q; got %v", strings.TrimSpace(want), gotEnv)
		}
	}
	if strings.Contains(envJoined, "\nTERM=xterm-256color\n") || strings.Contains(envJoined, "\nCOLORTERM=") {
		t.Fatalf("must strip interactive TERM/COLORTERM so agy usage --json does not hang: %v", gotEnv)
	}

	if len(usage.Windows) != 4 {
		t.Fatalf("expected 4 windows, got %+v", usage.Windows)
	}
	if usage.Windows[0].Label != "Gemini · Weekly limit" || usage.Windows[1].Label != "Gemini · 5-hour limit" {
		t.Fatalf("Gemini windows must come first: %+v", usage.Windows)
	}
	for _, w := range usage.Windows {
		switch w.Label {
		case "Gemini · 5-hour limit":
			if w.UsedPercent < 33.9 || w.UsedPercent > 34.1 || w.ResetsAt == nil {
				t.Fatalf("Gemini 5-hour window: %+v", w)
			}
		case "Gemini · Weekly limit":
			if w.UsedPercent < 13.9 || w.UsedPercent > 14.1 || w.ResetsAt == nil {
				t.Fatalf("Gemini weekly window: %+v", w)
			}
		case "Claude & GPT · 5-hour limit", "Claude & GPT · Weekly limit":
			if w.UsedPercent != 0 || w.ResetsAt != nil {
				t.Fatalf("untouched 1970 epoch bucket must not report a reset time: %+v", w)
			}
		}
	}
}

func TestAgyAccountUsageEnvPreservesHostKeychainForDefaultHome(t *testing.T) {
	userHome, err := os.UserHomeDir()
	if err != nil || userHome == "" {
		t.Skip("no user home directory")
	}
	env := agyUsageEnv([]string{"HOME=" + userHome, "PATH=/usr/bin", "TERM=xterm-256color"}, userHome, userHome)
	joined := "\n" + strings.Join(env, "\n") + "\n"
	if strings.Contains(joined, "\nAGY_ACP_FORCE_FILE_STORAGE=") {
		t.Fatalf("default home must not force file storage: %v", env)
	}
	if !strings.Contains(joined, "\nAGY_CLI_DISABLE_AUTO_UPDATE=true\n") || !strings.Contains(joined, "\nNO_OPEN_BROWSER=1\n") || !strings.Contains(joined, "\nTERM=dumb\n") {
		t.Fatalf("default home must disable auto-update, browser launch, and interactive TERM: %v", env)
	}
}

func TestAgyAccountUsageSkipsCLIWhenGeminiAPIKeySet(t *testing.T) {
	original := runAgyUsageCommand
	t.Cleanup(func() { runAgyUsageCommand = original })
	called := false
	runAgyUsageCommand = func(_ context.Context, _ []string) ([]byte, []byte, error) {
		called = true
		return nil, nil, nil
	}
	usage, err := ReadAccountUsage(context.Background(), []string{"HOME=" + t.TempDir(), "GEMINI_API_KEY=example"})
	if err != nil || len(usage.Windows) != 0 || called {
		t.Fatalf("expected API-key account to skip agy usage probe, got usage=%+v err=%v called=%t", usage, err, called)
	}

	// A Google-signed-in home still probes plan limits even when an ambient GEMINI_API_KEY is exported,
	// and strips GEMINI_API_KEY from the probe subprocess environment.
	googleHome := t.TempDir()
	cliDir := filepath.Join(googleHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "antigravity-oauth-token"), []byte("oauth-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	var seenEnv []string
	runAgyUsageCommand = func(_ context.Context, env []string) ([]byte, []byte, error) {
		called = true
		seenEnv = env
		return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-5h","window":"5h","remaining_fraction":0.9,"reset_time":"2026-12-13T12:00:00Z"}]}]}}}`), nil, nil
	}
	usage, err = ReadAccountUsage(context.Background(), []string{"HOME=" + googleHome, "GEMINI_API_KEY=ambient-key"})
	if err != nil || !called || len(usage.Windows) == 0 {
		t.Fatalf("Google-signed-in home with ambient GEMINI_API_KEY should probe usage, got usage=%+v err=%v called=%t", usage, err, called)
	}
	if agyEnvValue(seenEnv, "GEMINI_API_KEY") != "" {
		t.Fatalf("expected GEMINI_API_KEY stripped from agy usage env, got %v", seenEnv)
	}
}

func TestAgyAccountUsageClassifiesFailures(t *testing.T) {
	original := runAgyUsageCommand
	t.Cleanup(func() { runAgyUsageCommand = original })

	called := false
	runAgyUsageCommand = func(_ context.Context, _ []string) ([]byte, []byte, error) {
		called = true
		return nil, nil, nil
	}
	if _, err := ReadAccountUsage(context.Background(), []string{"PATH=/usr/bin"}); !errors.Is(err, llmtypes.AccountUsageFailure("no_account_home")) || called {
		t.Fatalf("missing HOME should fail before running agy: err=%v called=%v", err, called)
	}

	cases := []struct {
		name   string
		stdout string
		stderr string
		err    error
		want   llmtypes.AccountUsageFailure
	}{
		{
			name:   "not signed in",
			stderr: "Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.\n",
			err:    errors.New("exit status 1"),
			want:   "not_signed_in",
		},
		{
			name:   "older agy without usage subcommand",
			stderr: "Error: unknown command \"usage\" for \"agy\"\n",
			err:    errors.New("exit status 1"),
			want:   "unsupported",
		},
		{
			name: "timeout",
			err:  llmtypes.AccountUsageFailure("timeout"),
			want: "timeout",
		},
		{
			name:   "unreadable json",
			stdout: "not-json",
			want:   "unreadable",
		},
	}
	home := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runAgyUsageCommand = func(_ context.Context, _ []string) ([]byte, []byte, error) {
				return []byte(tc.stdout), []byte(tc.stderr), tc.err
			}
			_, err := ReadAccountUsage(context.Background(), []string{"HOME=" + home})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err=%v, want %v", err, tc.want)
			}
		})
	}
}

func TestAgyAccountUsageClearsUntouchedRollingReset(t *testing.T) {
	now := time.Now().UTC()
	rolling := now.Add(5 * time.Hour).Format(time.RFC3339)
	payload := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Claude and GPT models","buckets":[{"id":"3p-5h","window":"5h","remaining_fraction":1,"reset_time":"` + rolling + `"}]}]}}}`
	usage, err := parseAgyAccountUsage([]byte(payload), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(usage.Windows) != 1 || usage.Windows[0].ResetsAt != nil {
		t.Fatalf("untouched rolling 5h window should clear ResetsAt: %+v", usage.Windows)
	}
}
