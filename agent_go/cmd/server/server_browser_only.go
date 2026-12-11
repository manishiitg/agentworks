package server

import (
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/browser"
)

const serverBrowserOnlyMessage = "Agents in an online project use the server's browser, not a person's own Chrome. To work in your own Chrome, ask an agent on your computer."

// serverBrowserOnly: a project on the server never uses a person's own Chrome (owner, 11 Dec, #7022). Workflows
// outside a project and projects on a Mac or a machine keep their browser choices.
func serverBrowserOnly(workspace string) bool {
	return browser.ManagedEnabled() && isCrewProjectPath(workspace)
}

func workspaceBrowserModes(workspace string) []string {
	if serverBrowserOnly(workspace) {
		return []string{"headless"}
	}
	return browser.VisibleModes()
}

// applyServerBrowserOnly turns any saved choice into the server's browser as settings are read, so every caller
// (chats, runs, schedules, MCP) sees the same. Off ("none") stays off.
func applyServerBrowserOnly(workspace string, caps *WorkflowCapabilities) {
	if !serverBrowserOnly(workspace) {
		return
	}
	saved := strings.ToLower(strings.TrimSpace(caps.BrowserMode))
	if (saved == "" || saved == "none" || saved == "headless") && len(caps.BrowserAlsoModes) == 0 {
		return
	}
	logOnChange("browser-server-only:"+workspace, "[BROWSER_MODE] event=server_browser_only workspace=%q saved_mode=%q saved_also_modes=%v", workspace, saved, caps.BrowserAlsoModes)
	if saved != "none" {
		caps.BrowserMode = "headless"
	}
	caps.BrowserAlsoModes = nil
}

// crewPanelBrowserRow says, in the right menu, which browser this project's agents use and what that means.
func crewPanelBrowserRow(settings workspaceBrowserSettings, chromeName string, chromeConnected, open bool) (crewPanelRow, string) {
	row := crewPanelRow{ID: "browser", Label: "Browser", Destination: "browser", Connected: open}
	switch {
	case settings.Mode == "none":
		row.Detail = "Off"
		return row, "Agents here don't use a browser."
	case settings.Mode == "headless":
		row.Detail = "On the server"
		return row, "Your computer's browser and sign-ins are not used."
	case settings.Mode == "cdp":
		row.Detail = "AgentWorks' own Chrome"
		return row, "A separate Chrome on this computer, without your sign-ins."
	case chromeName != "":
		row.Label, row.Connected = chromeName, chromeConnected
		row.Detail = "Your Chrome"
		if !chromeConnected {
			return row, "Not connected. Open " + chromeName + " to connect it."
		}
		return row, "Uses the sites you are signed in to."
	}
	row.Detail = "Not chosen"
	return row, "Choose the browser agents here should use."
}
