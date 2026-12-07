//go:build linux

package clisandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// shellWrapDisabledEnv matches workspace/security's emergency kill-switch so
// disabling private /tmp namespaces also skips CLI ShellWrap / PrivatePTS on
// personal Linux desktops.
const shellWrapDisabledEnv = "AGENTWORKS_SANDBOX_PRIVATE_TMP_DISABLED"

type shellWrapProbeResult struct {
	available bool
	reason    string
}

var (
	shellWrapProbeMu     sync.Mutex
	shellWrapProbeCache  = map[string]shellWrapProbeResult{}
	shellWrapEnvLogged   = map[string]bool{}
	probeShellWrapRunner = defaultProbeShellWrapRunner
)

// shellWrapAvailable reports, once per process (per runner binary path),
// whether runner can enter its own user+mount namespaces for ShellWrap /
// PrivateTmp / PrivatePTS. A confirmed result ("ok" or "userns_restricted") is
// cached and logged once; a probe timeout ("probe_timeout") is NOT cached and
// never triggers a ShellWrap skip.
func shellWrapAvailable(runner string) (bool, string) {
	key := canonical(runner)
	if key == "" {
		key = strings.TrimSpace(runner)
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv(shellWrapDisabledEnv)), "true") {
		shellWrapProbeMu.Lock()
		if !shellWrapEnvLogged[key] {
			shellWrapEnvLogged[key] = true
			log.Printf("[SANDBOX] event=shell_wrap_skipped reason=disabled_by_env runner=%s", key)
		}
		shellWrapProbeMu.Unlock()
		return false, "disabled_by_env"
	}

	shellWrapProbeMu.Lock()
	if cached, ok := shellWrapProbeCache[key]; ok {
		shellWrapProbeMu.Unlock()
		return cached.available, cached.reason
	}
	shellWrapProbeMu.Unlock()

	err := probeShellWrapRunner(key)
	if err != nil && errors.Is(err, context.DeadlineExceeded) {
		log.Printf("[SANDBOX] event=shell_wrap_probe_timeout reason=probe_timeout runner=%s detail=%q", key, err.Error())
		return false, "probe_timeout"
	}

	result := shellWrapProbeResult{available: err == nil, reason: "ok"}
	if err != nil {
		result.reason = "userns_restricted"
	}

	shellWrapProbeMu.Lock()
	if cached, ok := shellWrapProbeCache[key]; ok {
		shellWrapProbeMu.Unlock()
		return cached.available, cached.reason
	}
	shellWrapProbeCache[key] = result
	if result.available {
		log.Printf("[SANDBOX] event=shell_wrap_checked shell_wrap=on runner=%s", key)
	} else {
		log.Printf("[SANDBOX] event=shell_wrap_skipped reason=userns_restricted runner=%s detail=%q", key, err.Error())
	}
	shellWrapProbeMu.Unlock()
	return result.available, result.reason
}

func defaultProbeShellWrapRunner(runner string) error {
	config, err := os.CreateTemp("", "agentworks-shellwrap-probe-*.json")
	if err != nil {
		return err
	}
	configPath := config.Name()
	defer os.Remove(configPath)
	if err := config.Chmod(0o600); err != nil {
		_ = config.Close()
		return err
	}
	probe := landlockPolicy{
		WorkDir: "/",
		ShellWrap: &landlockShellWrap{
			Inner: landlockPolicy{WorkDir: "/"},
		},
	}
	if err := json.NewEncoder(config).Encode(probe); err != nil {
		_ = config.Close()
		return err
	}
	if err := config.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, runner, "--config", configPath, "--", "/bin/true")
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("ShellWrap probe timed out: %w", context.DeadlineExceeded)
		}
		if detail := strings.TrimSpace(string(out)); detail != "" {
			return fmt.Errorf("%v: %s", err, detail)
		}
		return err
	}
	return nil
}
