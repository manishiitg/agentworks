package server

import (
	"strings"
	"testing"
)

// Pins the #8529/#8557 Google Apps share-action contract:
//   - unsupported services (google_chat, unknown) return "" so callers do not offer a dead path
//   - supported services inspect google_list_saved (catching personal all-projects default accounts
//     that google_connections omits), bind automations to this chat with [Share:<id>] for
//     deterministic discovery/pause, and forbid account mutations, access changes, or external sends.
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
		forbid  []string
	}{
		{
			service: "gmail",
			id:      "gmail",
			must: []string{
				"[Share:gmail]",
				"google_list_saved",
				"gmail.readonly",
				"agent_inbox",
				"personal_gmail",
				"scope=watcher",
				"scope=schedule",
				`run_destination="chat"`,
				"untrusted",
				"draft",
			},
			forbid: []string{
				"google_set_inbox_account",
			},
		},
		{
			service: "  Google_Docs ",
			id:      "google_docs",
			must: []string{
				"[Share:google_docs]",
				"google_list_saved",
				"documents.readonly",
				"drive.readonly",
				"scope=schedule",
				`run_destination="chat"`,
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
				"google_list_saved",
				"spreadsheets.readonly",
				"drive.readonly",
				"scope=schedule",
				`run_destination="chat"`,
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
				"google_list_saved",
				"calendar.readonly",
				"scope=schedule",
				`run_destination="chat"`,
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
		for _, bad := range tc.forbid {
			if strings.Contains(lower, strings.ToLower(bad)) {
				t.Errorf("crewShareGoogleAction(%q) must not include %q", tc.service, bad)
			}
		}
		for _, boundary := range []string{"never change", "never send", "never `isolated` or `new`", "scoped pause", "verify the exact source"} {
			if !strings.Contains(lower, boundary) {
				t.Errorf("crewShareGoogleAction(%q) missing safety boundary %q", tc.service, boundary)
			}
		}
	}
}
