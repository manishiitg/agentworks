package server

import (
	"strings"
	"testing"
)

// Pins the #8529 Google Apps share-action contract: supported services emit
// discovery-prefixed, grant-checked, draft-only setup instructions without
// autonomous sends or access changes, while unsupported services (google_chat)
// return empty so callers do not offer a dead path.
func TestCrewShareGoogleAction(t *testing.T) {
	for _, unsupported := range []string{"", "   ", "google_chat", "GOOGLE_CHAT", "slack", "unknown"} {
		if got := crewShareGoogleAction(unsupported); got != "" {
			t.Fatalf("crewShareGoogleAction(%q) = %q, want empty string", unsupported, got)
		}
	}

	cases := []struct {
		service string
		id      string
		must    []string
	}{
		{
			service: "gmail",
			id:      "gmail",
			must: []string{
				"[Share:gmail]",
				"google_connections",
				"gmail.readonly",
				"personal_gmail",
				"scope=watcher",
				"scope=schedule",
				"untrusted",
				"draft",
			},
		},
		{
			service: "  Google_Docs ",
			id:      "google_docs",
			must: []string{
				"[Share:google_docs]",
				"google_connections",
				"scope=schedule",
				"integrations action=google",
				"untrusted",
				"draft",
			},
		},
		{
			service: "google_sheets",
			id:      "google_sheets",
			must: []string{
				"[Share:google_sheets]",
				"google_connections",
				"scope=schedule",
				"integrations action=google",
				"private",
				"untrusted",
				"draft",
			},
		},
		{
			service: "google_calendar",
			id:      "google_calendar",
			must: []string{
				"[Share:google_calendar]",
				"google_connections",
				"scope=schedule",
				"integrations action=google",
				"private",
				"untrusted",
				"draft",
			},
		},
	}

	for _, tc := range cases {
		got := crewShareGoogleAction(tc.service)
		if got == "" {
			t.Fatalf("crewShareGoogleAction(%q) returned empty string", tc.service)
		}
		lower := strings.ToLower(got)
		for _, want := range tc.must {
			if !strings.Contains(lower, strings.ToLower(want)) {
				t.Errorf("crewShareGoogleAction(%q) missing %q in %q", tc.service, want, got)
			}
		}
		for _, boundary := range []string{"never change", "never send", "duplicate", "verify the exact source"} {
			if !strings.Contains(lower, boundary) {
				t.Errorf("crewShareGoogleAction(%q) missing safety boundary %q", tc.service, boundary)
			}
		}
	}
}
