package server

import "testing"

func TestClientEventAcceptsNotifyOpenTiming(t *testing.T) {
	if !clientEventKinds["notify_open"] {
		t.Fatalf("expected notify_open to be in clientEventKinds")
	}
	for _, detail := range []string{
		"mode=spa_chat_hit,ms=14,tab=1,ev=42",
		"mode=spa_route,ms=85,tab=0,ev=0",
		"mode=spa_needs,ms=7",
	} {
		if !clientEventDetail.MatchString(detail) {
			t.Fatalf("expected clientEventDetail to allow %q", detail)
		}
	}
}
