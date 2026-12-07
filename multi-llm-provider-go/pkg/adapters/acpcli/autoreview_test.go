package acpcli

import (
	"encoding/json"
	"testing"
)

// agy 1.5.25's permission request (captured live) carries its Auto-review verdict; the card says why it asks.
func TestAgyAutoReviewEscalationExplainsThePermissionCard(t *testing.T) {
	raw := `{"sessionId":"s","toolCall":{"toolCallId":"c","title":"rm -rf junk","kind":"execute","rawInput":{"CommandLine":"rm -rf junk"}},"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"deny","name":"Deny","kind":"reject_once"}],"_meta":{"antigravity":{"autoReview":{"decision":"escalated","mode":"auto","trigger":{"type":"default_fallback"}}}}}`
	var req permissionRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	review, ok := parseAutoReview(req.Meta)
	if !ok || review.Decision != "escalated" || review.triggerType() != "default_fallback" {
		t.Fatalf("review = %+v ok=%t", review, ok)
	}
	if got, want := review.note(), "Auto-review asked you first: no rule allows this action, so Auto-review asks by default."; got != want {
		t.Fatalf("note = %q, want %q", got, want)
	}
	other, _ := parseAutoReview(json.RawMessage(`{"antigravity":{"autoReview":{"decision":"escalated","trigger":{"type":"vcs_push","rule":"git push"}}}}`))
	if got, want := other.note(), "Auto-review asked you first: vcs push; rule: git push."; got != want {
		t.Fatalf("note = %q, want %q", got, want)
	}
	approved, _ := parseAutoReview(json.RawMessage(`{"antigravity":{"autoReview":{"decision":"approved","trigger":{"type":"safe_command"}}}}`))
	if approved.note() != "" {
		t.Fatal("an approval added a line to the card")
	}
	if _, ok := parseAutoReview(nil); ok {
		t.Fatal("no _meta read as a verdict")
	}
}
