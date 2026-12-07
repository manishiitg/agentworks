//go:build linux

package clisandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// shellWrapDisabledEnv matches workspace/security's emergency kill-switch so
// disabling private /tmp namespaces also skips CLI ShellWrap / PrivatePTS.
const shellWrapDisabledEnv = "AGENTWORKS_SANDBOX_PRIVATE_TMP_DISABLED"

var (
	shellWrapProbeMu      sync.Mutex
	shellWrapProbeCache   = map[string]bool{}
	shellWrapEnvLogged    = map[string]bool{}
	probeShellWrapRunner  = defaultProbeShellWrapRunner
)

// shellWrapAvailable reports, once per process (per runner binary path),
// whether runner can enter its own user+mount namespaces for ShellWrap /
// PrivateTmp / PrivatePTS. When restricted (for example Ubuntu 24.04 AppArmor
// kernel.apparmor_restrict_unprivileged_userns=1 without a profile for the
// launcher), CLI launches keep Landlock filesystem confinement and omit
// ShellWrap / PrivatePTS instead of failing with exit 125.
func shellWrapAvailable(runner string) bool {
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
		return false
	}

	shellWrapProbeMu.Lock()
	if cached, ok := shellWrapProbeCache[key]; ok {
		shellWrapProbeMu.Unlock()
		return cached
	}
	shellWrapProbeMu.Unlock()

	err := probeShellWrapRunner(key)
	available := err == nil

	shellWrapProbeMu.Lock()
	if cached, ok := shellWrapProbeCache[key]; ok {
		shellWrapProbeMu.Unlock()
		return cached
	}
	shellWrapProbeCache[key] = available
	if available {
		log.Printf("[SANDBOX] event=shell_wrap_checked shell_wrap=on runner=%s", key)
	} else {
		log.Printf("[SANDBOX] event=shell_wrap_skipped reason=userns_restricted runner=%s detail=%q", key, err.Error())
	}
	shellWrapProbeMu.Unlock()
	return available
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
		if detail := strings.TrimSpace(string(out)); detail != "" {
			return fmt.Errorf("%v: %s", err, detail)
		}
		return err
	}
	return nil
}
