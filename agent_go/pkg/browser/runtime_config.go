package browser

import (
	"strings"
	"sync"
)

// BrowserRuntimeConfig stores browser intent, not browser availability.
//
// Mode is the user/workflow primary configuration (extension, cdp, headless,
// auto, or none), AlsoModes are any additional modes enabled for the same
// project (targeted explicitly via browser="cdp", browser="headless", or
// browser="<extension-name>"), and CDPPorts is the configured allow-list.
// Whether any configured CDP endpoint is reachable is deliberately resolved by
// Executor at tool-call time and is never written back into this object or
// persisted with chat history.
type BrowserRuntimeConfig struct {
	mu        sync.RWMutex
	mode      string
	cdpPorts  []int
	alsoModes []string
}

func NewBrowserRuntimeConfig(mode string, cdpPorts []int, alsoModes ...string) *BrowserRuntimeConfig {
	cfg := &BrowserRuntimeConfig{}
	cfg.Update(mode, cdpPorts, alsoModes...)
	return cfg
}

// NormalizeAlsoModes returns a deduplicated, lowercased list of additional
// browser modes, excluding empty values, "none", and the primary mode.
func NormalizeAlsoModes(primary string, modes []string) []string {
	primary = strings.ToLower(strings.TrimSpace(primary))
	if primary == "none" {
		return nil
	}
	seen := make(map[string]bool, len(modes))
	var out []string
	for _, raw := range modes {
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == "" || m == "none" || m == primary || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// Update replaces configured browser intent without recording a resolved
// cdp/headless availability result.
func (c *BrowserRuntimeConfig) Update(mode string, cdpPorts []int, alsoModes ...string) {
	if c == nil {
		return
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "headless"
	}
	c.mu.Lock()
	c.mode = mode
	c.cdpPorts = normalizeCDPPorts(cdpPorts)
	c.alsoModes = NormalizeAlsoModes(mode, alsoModes)
	c.mu.Unlock()
}

// Snapshot returns the configured mode and candidate CDP ports. The returned
// values say nothing about current reachability.
func (c *BrowserRuntimeConfig) Snapshot() (string, []int) {
	if c == nil {
		return "", nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.mode, append([]int(nil), c.cdpPorts...)
}

// AlsoModes returns any additional browser modes enabled alongside the primary mode.
func (c *BrowserRuntimeConfig) AlsoModes() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.alsoModes) == 0 {
		return nil
	}
	return append([]string(nil), c.alsoModes...)
}

// AllowsMode reports whether target is either the primary mode or an enabled additional mode.
func (c *BrowserRuntimeConfig) AllowsMode(target string) bool {
	if c == nil {
		return false
	}
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" || target == "none" {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.mode == target {
		return true
	}
	for _, m := range c.alsoModes {
		if m == target {
			return true
		}
	}
	return false
}
