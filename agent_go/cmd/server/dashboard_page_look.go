package server

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// The page look (#7189) is what every agent follows for dashboards and Artifacts: the server's
// own brand/page-look.md, shipped with its deploy beside the brand logo, or else the built-in
// AgentWorks look. The dashboard list hands it to the agent before it makes a page.
const (
	dashboardPageLookMaxText = 8 << 10
	dashboardPageLookMaxLogo = 32 << 10
	dashboardPageLookDefault = "references/dashboard/references/page-look.md"
	dashboardPageLookUse     = "Use this look for every page you make or change: colours, font, logo, light or dark and the notes. The person's ask for one page wins for that page."
)

func dashboardPageLook() map[string]any {
	brand := filepath.Join(staticFrontendDir(), "brand")
	text, err := os.ReadFile(filepath.Join(brand, "page-look.md"))
	look := map[string]any{"source": "server", "use": dashboardPageLookUse}
	if err != nil || strings.TrimSpace(string(text)) == "" {
		text, err = skills.WorkspacePanelReference("panel-dashboard", dashboardPageLookDefault)
		if err != nil {
			logOnChange("dashboard_page_look", "[DASHBOARD] event=page_look source=none reason=%q", err)
			return nil
		}
		look["source"] = "agentworks"
	}
	if len(text) > dashboardPageLookMaxText {
		text = text[:dashboardPageLookMaxText]
	}
	look["text"] = string(text)
	logos := ""
	if look["source"] == "server" {
		for _, logo := range [][2]string{{"logo_data_url", "logo"}, {"logo_on_dark_data_url", "logo-white"}} {
			if url, ok := dashboardPageLookLogo(brand, logo[1]); ok {
				look[logo[0]] = url
				logos += " " + logo[1]
			}
		}
	}
	logOnChange("dashboard_page_look", "[DASHBOARD] event=page_look source=%s bytes=%d logos=%q", look["source"], len(text), strings.TrimSpace(logos))
	return look
}

// dashboardPageLookLogo returns a small brand logo as a data URL a self-contained page can use.
func dashboardPageLookLogo(brand, name string) (string, bool) {
	for _, kind := range [][2]string{{".svg", "image/svg+xml"}, {".png", "image/png"}} {
		ext, mime := kind[0], kind[1]
		data, err := os.ReadFile(filepath.Join(brand, name+ext))
		if err != nil || len(data) == 0 || len(data) > dashboardPageLookMaxLogo {
			continue
		}
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), true
	}
	return "", false
}
