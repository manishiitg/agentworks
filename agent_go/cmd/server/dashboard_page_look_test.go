package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A server's own brand/page-look.md (with its logo) replaces the built-in AgentWorks look (#7189).
func TestDashboardPageLookPrefersServerBrand(t *testing.T) {
	static := t.TempDir()
	t.Setenv("STATIC_DIR", static)
	if look := dashboardPageLook(); look["source"] != "agentworks" || !strings.Contains(look["text"].(string), "AgentWorks") || look["logo_data_url"] != nil {
		t.Fatalf("without a server look the AgentWorks look is used: %v", look["source"])
	}
	brand := filepath.Join(static, "brand")
	if err := os.MkdirAll(brand, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"page-look.md": "# Page look: Example\nAccent #0f9d8a\n", "logo.svg": `<svg xmlns="http://www.w3.org/2000/svg"/>`} {
		if err := os.WriteFile(filepath.Join(brand, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	look := dashboardPageLook()
	if look["source"] != "server" || !strings.Contains(look["text"].(string), "#0f9d8a") || !strings.HasPrefix(look["logo_data_url"].(string), "data:image/svg+xml;base64,") || look["logo_on_dark_data_url"] != nil {
		t.Fatalf("the server look and its logo are used: %v", look)
	}
}
