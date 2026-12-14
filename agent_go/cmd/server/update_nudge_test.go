package server

import "testing"

// A Mac older than a connected server's minimum is told which version that
// server needs; a Mac at or past it is not. A server that nudges turns the
// nudge on for a customer Mac too (#8071).
func TestUpdateNudgeShowsTheMinimumOnlyForAnOlderMac(t *testing.T) {
	t.Setenv("AGENTWORKS_INSTALL_RING", "")
	desktopUpdatePolicies.Range(func(key, _ any) bool { desktopUpdatePolicies.Delete(key); return true })
	t.Cleanup(func() { desktopUpdatePolicies.Delete("conn-a") })

	if view := desktopUpdateNudgeView("1.39.1"); view.Nudge || view.Minimum != "" {
		t.Fatalf("customer Mac with no server policy: got %+v, want nothing shown", view)
	}
	desktopUpdatePolicySet("conn-a", "Example server", crewRelayMessage{Type: "update.policy", UpdateNudge: true, MinAppVersion: "1.10.0"})

	cases := []struct {
		current, minimum string
	}{
		{"1.9.4", "1.10.0"}, // 9 < 10 numerically, not as text
		{"1.10.0", ""},
		{"1.11.2", ""},
	}
	for _, c := range cases {
		view := desktopUpdateNudgeView(c.current)
		if !view.Nudge || view.Minimum != c.minimum {
			t.Fatalf("current %s: got %+v, want nudge on and minimum %q", c.current, view, c.minimum)
		}
		if c.minimum != "" && view.Server != "Example server" {
			t.Fatalf("current %s: server %q, want the server that needs it", c.current, view.Server)
		}
	}
}
