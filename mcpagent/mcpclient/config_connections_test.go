package mcpclient

import (
	"github.com/manishiitg/mcpagent/oauth"
	"testing"
)

func TestMergeMCPConfigsPreservesDistinctAccounts(t *testing.T) {
	base := &MCPConfig{MCPServers: map[string]MCPServerConfig{"Linear": {OAuth: &oauth.OAuthConfig{TokenFile: "base.json"}}}}
	overlay := &MCPConfig{MCPServers: map[string]MCPServerConfig{"Linear": {OAuth: &oauth.OAuthConfig{TokenFile: "other.json"}}, "Linear-base": {Description: "existing"}}}
	merged := MergeMCPConfigs(base, overlay)
	if merged.MCPServers["Linear"].OAuth.TokenFile != "other.json" || merged.MCPServers["Linear-base-2"].OAuth.TokenFile != "base.json" || merged.MCPServers["Linear-base"].Description != "existing" {
		t.Fatal("lost or replaced an account")
	}
	overlay.MCPServers["Linear"] = base.MCPServers["Linear"]
	if len(MergeMCPConfigs(base, overlay).MCPServers) != 2 {
		t.Fatal("same credentials duplicated")
	}
	if len(base.MCPServers) != 1 {
		t.Fatal("mutated source")
	}
}

// A server's overlay held an app entry with only its address, which wiped the
// built-in sign-in so nobody could connect the app.
func TestMergeMCPConfigsKeepsBuiltinSignInForAddressOnlyOverlay(t *testing.T) {
	base := &MCPConfig{MCPServers: map[string]MCPServerConfig{"Jam": {URL: "https://mcp.example.com/mcp", Protocol: ProtocolHTTP, OAuth: &oauth.OAuthConfig{AuthURL: "https://example.com/authorize"}}}}
	overlay := &MCPConfig{MCPServers: map[string]MCPServerConfig{"Jam": {URL: "https://mcp.example.com/mcp/"}}}
	got := MergeMCPConfigs(base, overlay).MCPServers["Jam"]
	if got.OAuth == nil || got.OAuth.AuthURL != "https://example.com/authorize" || got.Protocol != ProtocolHTTP {
		t.Fatalf("built-in sign-in lost: %+v", got)
	}
	overlay.MCPServers["Jam"] = MCPServerConfig{URL: "https://other.example.com/mcp"}
	if MergeMCPConfigs(base, overlay).MCPServers["Jam"].OAuth != nil {
		t.Fatal("a custom address must keep its own (absent) sign-in")
	}
}
