package server

import "testing"

// #7300: the Slack manifest carries the app name, this server's redirect URL and exactly the guide's user scopes.
func TestSlackAppManifestCarriesRedirectAndGuideScopes(t *testing.T) {
	groups := withSlackAppManifest([]mcpAppGroup{
		{Key: "google", Scopes: []string{"x"}},
		{Key: "slack", Scopes: []string{"channels:history", "search:read.public"}},
	}, "https://agentworks.example.com/api/oauth/callback")
	if groups[0].Manifest != "" {
		t.Fatalf("Google got a manifest: %q", groups[0].Manifest)
	}
	want := `display_information:
  name: AgentWorks
  description: Lets each person use their own Slack from AgentWorks.
oauth_config:
  redirect_urls:
    - "https://agentworks.example.com/api/oauth/callback"
  scopes:
    user:
      - "channels:history"
      - "search:read.public"
settings:
  org_deploy_enabled: false
  socket_mode_enabled: false
  token_rotation_enabled: false
`
	if groups[1].Manifest != want {
		t.Fatalf("Slack manifest:\n%s\nwant:\n%s", groups[1].Manifest, want)
	}
}
