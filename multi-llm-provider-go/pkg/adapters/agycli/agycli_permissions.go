package agycli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
)

// agy 1.5.30 fixed `agy acp` ignoring saved `permissions` rules in settings.json.
// From 1.5.30 onward, Full-access ACP launches can omit --dangerously-skip-permissions,
// run in `accept-edits` mode (with granted write folders in additionalDirectories),
// and pre-allow ordinary reads/commands in private settings.json so normal work runs
// silently while agy's own sensitive-path guards (.env, .git, ~/.gemini, and edits
// outside granted folders) reach the approval card on attended turns (#6883 / #6873).
// Unattended turns keep auto-allowing inside acpcli with zero warm-session restarts.
const (
	agySettingsPermMinMajor = 1
	agySettingsPermMinMinor = 5
	agySettingsPermMinPatch = 30
	agyACPPreapprovedMode   = "accept-edits"
)

// agyFullModePreapprovedRules pre-allow ordinary reads and shell commands without
// adding write_file(*) — live-verified on agy 1.5.30 that write_file(*) would
// bypass .env and .git protection, whereas accept-edits + additionalDirectories
// auto-approves workspace/granted edits while keeping sensitive paths asking.
var agyFullModePreapprovedRules = []string{
	"read_file(*)",
	"command(*)",
}

var (
	agyVersionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

	agyVersionCacheMu sync.Mutex
	agyVersionCache   struct {
		path    string
		modTime time.Time
		size    int64
		version string
	}

	// agySupportsACPSettingsPermissions reports whether the installed agy binary
	// is >= 1.5.30 (where `agy acp` honors settings.json permissions rules).
	// Tests replace this hook to exercise both >= 1.5.30 and older-CLI fallback.
	agySupportsACPSettingsPermissions = detectAgySupportsACPSettingsPermissions
)

func agyVersionAtLeast(raw string, minMajor, minMinor, minPatch int) bool {
	m := agyVersionRe.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 4 {
		return false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	patch, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	if major != minMajor {
		return major > minMajor
	}
	if minor != minMinor {
		return minor > minMinor
	}
	return patch >= minPatch
}

func detectAgySupportsACPSettingsPermissions() bool {
	bin, err := exec.LookPath("agy")
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(bin); err == nil {
		bin = resolved
	}
	info, err := os.Stat(bin)
	if err != nil {
		return false
	}
	agyVersionCacheMu.Lock()
	if agyVersionCache.path == bin && agyVersionCache.modTime.Equal(info.ModTime()) && agyVersionCache.size == info.Size() {
		ver := agyVersionCache.version
		agyVersionCacheMu.Unlock()
		return agyVersionAtLeast(ver, agySettingsPermMinMajor, agySettingsPermMinMinor, agySettingsPermMinPatch)
	}
	agyVersionCacheMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").CombinedOutput()
	if err != nil {
		return false
	}
	ver := strings.TrimSpace(string(out))
	agyVersionCacheMu.Lock()
	agyVersionCache.path = bin
	agyVersionCache.modTime = info.ModTime()
	agyVersionCache.size = info.Size()
	agyVersionCache.version = ver
	agyVersionCacheMu.Unlock()
	return agyVersionAtLeast(ver, agySettingsPermMinMajor, agySettingsPermMinMinor, agySettingsPermMinPatch)
}

func agyUseACPPreapprovedPermissions(req acpcli.LaunchRequest) (bool, string) {
	if req.AutoReview {
		return false, "auto_review"
	}
	if !agyFullNativeToolsMode(req.ToolsMode) {
		return false, "not_full_tools"
	}
	if !agySupportsACPSettingsPermissions() {
		return false, "cli_below_1_5_30"
	}
	return true, "agy_1_5_30_settings_permissions"
}

func agyAppendUniqueAllowRules(allows []interface{}, extra ...string) []interface{} {
	seen := make(map[string]bool, len(allows)+len(extra))
	for _, entry := range allows {
		if s, ok := entry.(string); ok {
			seen[s] = true
		}
	}
	for _, rule := range extra {
		if rule == "" || seen[rule] {
			continue
		}
		seen[rule] = true
		allows = append(allows, rule)
	}
	return allows
}

// agyAdditionalWriteDirs returns existing granted write folders beyond workingDir
// so agy's accept-edits mode allows edits in attached read_write folders without
// prompting while still escalating sensitive paths (.env, .git) inside them.
func agyAdditionalWriteDirs(opts *llmtypes.CallOptions, workingDir string) []string {
	if opts == nil || opts.CLISecurity == nil {
		return nil
	}
	var dirs []string
	seen := map[string]bool{}
	if wd := strings.TrimSpace(workingDir); wd != "" {
		seen[filepath.Clean(wd)] = true
	}
	// A personal machine edits anywhere in the person's home without asking, like
	// agy run directly; agy's own guards (.env, .git, ~/.gemini) still ask.
	lists := [][]string{opts.CLISecurity.PersonalHostRoots()}
	if !opts.CLISecurity.PersonalHostUnconfined() {
		lists = [][]string{opts.CLISecurity.WorkspaceWritePaths, opts.CLISecurity.HostWritePaths}
	}
	for _, list := range lists {
		for _, dir := range list {
			dir = filepath.Clean(strings.TrimSpace(dir))
			if dir == "." || dir == "" || seen[dir] {
				continue
			}
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				continue
			}
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	return dirs
}
