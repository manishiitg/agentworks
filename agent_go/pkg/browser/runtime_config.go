package browser

import (
	"strings"
	"sync"
)

const MaxCDPPorts = 4

// CDPEntry identifies one configured local CDP Chrome port and its optional label.
type CDPEntry struct {
	Port int    `json:"port"`
	Name string `json:"name,omitempty"`
}

func sanitizeCDPName(name string) string {
	name = strings.TrimSpace(name)
	runes := []rune(name)
	if len(runes) > 60 {
		return strings.TrimSpace(string(runes[:60]))
	}
	return name
}

// NormalizeCDPEntries deduplicates valid CDP port entries (1..65535), trims
// optional names, and caps the list at MaxCDPPorts. If entries is empty and
// primaryPort is valid, a single unnamed entry for primaryPort is returned.
func NormalizeCDPEntries(primaryPort int, entries []CDPEntry) []CDPEntry {
	seen := make(map[int]bool, len(entries)+1)
	out := make([]CDPEntry, 0, len(entries)+1)
	add := func(port int, name string) {
		if port < 1 || port > 65535 || seen[port] || len(out) >= MaxCDPPorts {
			return
		}
		seen[port] = true
		out = append(out, CDPEntry{Port: port, Name: sanitizeCDPName(name)})
	}
	for _, entry := range entries {
		add(entry.Port, entry.Name)
	}
	if len(out) == 0 && primaryPort >= 1 && primaryPort <= 65535 {
		add(primaryPort, "")
	}
	return out
}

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
	cdpNames  map[int]string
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

// SetCDPNames records optional user-defined names for configured CDP ports.
func (c *BrowserRuntimeConfig) SetCDPNames(entries []CDPEntry) {
	if c == nil {
		return
	}
	names := make(map[int]string, len(entries))
	for _, entry := range entries {
		if entry.Port >= 1 && entry.Port <= 65535 {
			if name := sanitizeCDPName(entry.Name); name != "" {
				names[entry.Port] = name
			}
		}
	}
	c.mu.Lock()
	c.cdpNames = names
	c.mu.Unlock()
}

// CDPName returns the optional label for a CDP port.
func (c *BrowserRuntimeConfig) CDPName(port int) string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cdpNames[port]
}

// CDPPortByName resolves a configured CDP port by its optional label (case-insensitive).
func (c *BrowserRuntimeConfig) CDPPortByName(name string) (int, bool) {
	if c == nil {
		return 0, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, port := range c.cdpPorts {
		if label := c.cdpNames[port]; label != "" && strings.EqualFold(label, name) {
			return port, true
		}
	}
	return 0, false
}
