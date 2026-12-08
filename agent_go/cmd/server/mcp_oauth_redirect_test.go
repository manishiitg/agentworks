package server

import (
	"testing"

	"github.com/manishiitg/coding-agent-loop/mcpoauth"
)

// A teammate's Claude Code sign-in got invalid_client: it reuses its cached client_id but listens on a new loopback
// port each time. RFC 8252 section 7.3: loopback redirects match ignoring the port only; everything else stays exact.
func TestMCPOAuthRedirectLoopbackIgnoresPortOnly(t *testing.T) {
	registered := []string{"http://localhost:51234/callback", "https://app.example.com/oauth/callback"}
	cases := []struct {
		requested string
		want      bool
	}{
		{"http://localhost:51234/callback", true},
		{"http://localhost:60001/callback", true},
		{"http://localhost/callback", true},
		{"http://127.0.0.1:60001/callback", false},             // a different loopback host is not the registered one
		{"http://localhost:60001/other", false},                // path must match
		{"http://localhost:60001/callback?x=1", false},         // query never allowed
		{"https://app.example.com/oauth/callback", true},       // exact https
		{"https://app.example.com:8443/oauth/callback", false}, // https port must match
		{"http://app.example.com:60001/callback", false},       // non-loopback http never
	}
	for _, c := range cases {
		if got := mcpoauth.RedirectAllowed(registered, c.requested); got != c.want {
			t.Errorf("RedirectAllowed(%q) = %v, want %v", c.requested, got, c.want)
		}
	}
}
