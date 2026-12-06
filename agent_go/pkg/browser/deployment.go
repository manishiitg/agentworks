package browser

import (
	"fmt"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productpolicy"
)

// VisibleModes is the installation's browser choice contract. Personal browser
// identities remain in account connections; selecting a mode never pairs one.
func VisibleModes() []string {
	if productpolicy.Local() {
		return []string{"extension", "cdp"}
	}
	return []string{"extension", "headless"}
}

func ConfigurationModes() []string { return append(VisibleModes(), "none") }

func IsVisibleMode(mode string) bool {
	mode = strings.ToLower(strings.TrimSpace(mode))
	for _, allowed := range VisibleModes() {
		if mode == allowed {
			return true
		}
	}
	return false
}

func ValidateMode(mode string) error {
	for _, allowed := range ConfigurationModes() {
		if mode == allowed {
			return nil
		}
	}
	return fmt.Errorf("Choose a browser mode from %s", strings.Join(ConfigurationModes(), ", "))
}

// ValidateAlsoModes normalizes and validates additional browser modes against
// the installation's VisibleModes().
func ValidateAlsoModes(primary string, modes []string) ([]string, error) {
	normalized := NormalizeAlsoModes(primary, modes)
	for _, m := range normalized {
		if !IsVisibleMode(m) {
			return nil, fmt.Errorf("Choose additional browser modes from %s", strings.Join(VisibleModes(), ", "))
		}
	}
	return normalized, nil
}

// FilterVisibleAlsoModes keeps only additional modes supported on this installation.
func FilterVisibleAlsoModes(primary string, modes []string) []string {
	normalized := NormalizeAlsoModes(primary, modes)
	var out []string
	for _, m := range normalized {
		if IsVisibleMode(m) {
			out = append(out, m)
		}
	}
	return out
}

func ManagedEnabled() bool { return !productpolicy.Local() }

// DefaultMode preserves the installation's ordinary browser without selecting
// or pairing a personal account browser.
func DefaultMode() string {
	if ManagedEnabled() {
		return "headless"
	}
	return "extension"
}
