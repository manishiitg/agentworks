package server

import (
	"log"
	"strconv"
	"strings"
)

// Slack app manifest (#7300): instead of six manual steps, an admin copies this YAML into Slack's Create New App →
// From a manifest. It is built from the same scope list the setup guide shows and this server's redirect URL, so the
// two can't drift. Slack's MCP Server switch is not a manifest field, so that one step stays manual.

const slackAppManifestName = "AgentWorks"

// slackAppManifest is the YAML manifest for a Slack app whose people sign in as themselves (user token scopes only).
func slackAppManifest(redirectURI string, userScopes []string) string {
	var b strings.Builder
	b.WriteString("display_information:\n")
	b.WriteString("  name: " + slackAppManifestName + "\n")
	b.WriteString("  description: Lets each person use their own Slack from " + slackAppManifestName + ".\n")
	b.WriteString("oauth_config:\n")
	if uri := strings.TrimSpace(redirectURI); uri != "" {
		b.WriteString("  redirect_urls:\n")
		b.WriteString("    - " + strconv.Quote(uri) + "\n")
	}
	b.WriteString("  scopes:\n")
	b.WriteString("    user:\n")
	for _, scope := range userScopes {
		if scope = strings.TrimSpace(scope); scope != "" {
			b.WriteString("      - " + strconv.Quote(scope) + "\n")
		}
	}
	b.WriteString("settings:\n")
	b.WriteString("  org_deploy_enabled: false\n")
	b.WriteString("  socket_mode_enabled: false\n")
	b.WriteString("  token_rotation_enabled: false\n")
	return b.String()
}

// withSlackAppManifest fills the Slack sign-in app's manifest for this server's redirect URL.
func withSlackAppManifest(groups []mcpAppGroup, redirectURI string) []mcpAppGroup {
	for i := range groups {
		if groups[i].Key != "slack" {
			continue
		}
		groups[i].Manifest = slackAppManifest(redirectURI, groups[i].Scopes)
		logOnChange("slack_app_manifest", "[SIGN_IN_APPS] event=slack_manifest_offered scopes=%d redirect_set=%t configured=%t", len(groups[i].Scopes), strings.TrimSpace(redirectURI) != "", groups[i].Configured)
		if len(groups[i].Scopes) == 0 {
			log.Printf("[SIGN_IN_APPS] event=slack_manifest_without_scopes reason=catalog_has_no_slack_scopes")
		}
	}
	return groups
}
