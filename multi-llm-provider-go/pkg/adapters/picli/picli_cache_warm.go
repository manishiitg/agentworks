package picli

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// piCacheWarmingMode is the Pi `cacheWarming` setting every AgentWorks Pi session runs with. Pi's default since 1.5.1 is
// "idle", which also re-sends the prompt to keep caches warm for up to 30 minutes between turns. A Pi chat process here
// stays alive idle for hours, and spend between turns has no turn to be counted against, so AgentWorks keeps warming to
// "streaming": refreshes only while a turn is running (long tool runs), where the spend is counted in that turn's cost.
const piCacheWarmingMode = "streaming"

// piDefaultHTTPIdleTimeoutMS is the default Pi `httpIdleTimeoutMs` AgentWorks stages into managed sessions (2 minutes).
// Pi's own default is 5 minutes (300_000 ms), so two stalled upstream attempts inside silent provider retries (e.g.
// google-ai-ultra / google-interactions) reach AgentWorks' 10-minute PLAT-153 wedge silence watchdog before Pi's own
// visible auto_retry recovery fires. At 2 minutes, a hung request times out promptly and recovers via auto_retry.
const piDefaultHTTPIdleTimeoutMS = 120_000

func piHTTPIdleTimeoutMS() int {
	if raw := strings.TrimSpace(os.Getenv("PI_HTTP_IDLE_TIMEOUT_MS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			return n
		}
	}
	return piDefaultHTTPIdleTimeoutMS
}

// piSessionEntry is the part of a Pi session entry (RPC entry_appended) AgentWorks reads.
type piSessionEntry struct {
	Type  string      `json:"type"`
	Kind  string      `json:"kind"`
	Model string      `json:"model"`
	Usage *piRPCUsage `json:"usage"`
}

// mergePiCacheWarmingSettings sets AgentWorks' managed session defaults (`cacheWarming` and `httpIdleTimeoutMs` when
// not already set) over a deployment's validated settings.json (thinking keys only).
func mergePiCacheWarmingSettings(template []byte) ([]byte, error) {
	settings := map[string]json.RawMessage{}
	if len(template) > 0 {
		if err := json.Unmarshal(template, &settings); err != nil {
			return nil, fmt.Errorf("%s: settings.json: invalid JSON: %w", EnvPiAgentTemplateDir, err)
		}
	}
	settings["cacheWarming"] = json.RawMessage(`"` + piCacheWarmingMode + `"`)
	if _, exists := settings["httpIdleTimeoutMs"]; !exists {
		settings["httpIdleTimeoutMs"] = json.RawMessage(strconv.Itoa(piHTTPIdleTimeoutMS()))
	}
	return json.Marshal(settings)
}

// addPiCacheWarmUsage adds a cache-warming usage entry's spend to the turn's usage. Pi records warm-up requests as
// `usage` entries of kind `cache_warm`, not as assistant messages, so without this their cost never reaches the chat.
// Only the cost and cache tokens are added: the warm-up re-sends the conversation, so counting its input as new input
// would overstate what the turn read.
func addPiCacheWarmUsage(s *piRPCSession, usage *piRPCUsage, entry *piSessionEntry) bool {
	if entry == nil || entry.Type != "usage" || entry.Kind != "cache_warm" || entry.Usage == nil {
		return false
	}
	w := entry.Usage
	usage.CacheRead += w.CacheRead
	usage.CacheWrite += w.CacheWrite
	usage.Cost.CacheRead += w.Cost.CacheRead
	usage.Cost.CacheWrite += w.Cost.CacheWrite
	usage.Cost.Input += w.Cost.Input
	usage.Cost.Output += w.Cost.Output
	usage.Cost.Total += w.Cost.Total
	log.Printf("[PI_CLI] event=cache_warm session=%s model=%s cache_read=%d cache_write=%d input=%d output=%d cost_usd=%.6f turn_cost_usd=%.6f",
		s.nativeID, entry.Model, w.CacheRead, w.CacheWrite, w.Input, w.Output, w.Cost.Total, usage.Cost.Total)
	return true
}

func emitPiRPCStatus(s *piRPCSession, usage *piRPCUsage, emit func(llmtypes.StreamChunk)) {
	status := &llmtypes.StatusLine{Provider: "pi-cli", Model: s.model, Metadata: piRPCMetadata(s)}
	status.InputTokens = usage.Input
	status.OutputTokens = usage.Output
	status.CacheReadInputTokens = usage.CacheRead
	status.CacheCreationInputTokens = usage.CacheWrite
	status.CostUSD = usage.Cost.Total
	s.mu.Lock()
	s.status = status
	s.mu.Unlock()
	emit(llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeStatusLine, StatusLine: status})
}

// logPiProcessStart logs the Pi version and cache-warming mode once per Pi process, so a report can be matched to a
// Pi release. The version is read from the installed package.json beside the binary, not by running `pi --version`.
func logPiProcessStart(prefix []string, nativeID, provider string) {
	version := "unknown"
	if len(prefix) == 1 {
		version = piInstalledVersion(prefix[0])
	} else if len(prefix) > 1 {
		version = "npx-latest"
	}
	log.Printf("[PI_CLI] event=process_start session=%s provider=%s pi_version=%s cache_warming=%s http_idle_timeout_ms=%d", nativeID, provider, version, piCacheWarmingMode, piHTTPIdleTimeoutMS())
}

// piInstalledVersion walks up from the resolved pi binary to the @earendil-works/pi-coding-agent package.json.
func piInstalledVersion(bin string) string {
	resolved, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return "unknown"
	}
	dir := filepath.Dir(resolved)
	for i := 0; i < 4; i++ {
		raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err == nil {
			var pkg struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}
			if json.Unmarshal(raw, &pkg) == nil && pkg.Name == "@earendil-works/pi-coding-agent" && strings.TrimSpace(pkg.Version) != "" {
				return strings.TrimSpace(pkg.Version)
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "unknown"
}
