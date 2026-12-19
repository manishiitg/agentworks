package server

import (
	"strings"
	"testing"
)

// An icon is one emoji or a small picture, never text, markup, a link or a large file (#9057).
func TestCleanAgentIcon(t *testing.T) {
	for _, icon := range []string{"", "🚀", "🛠️", "👩‍💻", "🇮🇳", "data:image/png;base64,iVBORw0KGgo="} {
		if got, err := cleanAgentIcon(" " + icon + " "); err != nil || got != icon {
			t.Errorf("icon %q refused: got=%q err=%v", icon, got, err)
		}
	}
	for _, icon := range []string{"A", "12", "<b>", "https://example.com/a.png", "data:image/svg+xml;base64,PHN2Zz4=", "data:image/png;base64,***", "data:image/png;base64," + strings.Repeat("AAAA", agentPictureMaxBytes)} {
		if got, err := cleanAgentIcon(icon); err == nil {
			t.Errorf("icon accepted: %q", got[:min(len(got), 40)])
		}
	}
}
