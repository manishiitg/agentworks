package musecli

import (
	"context"
	"sync"
	"testing"
)

// Stop pressed while turn/start had not answered yet was dropped (no turn id),
// so the reply ran to the end. It is now held and applied once the turn starts.
func TestMuseMSPStopWhileTurnStartsIsHeld(t *testing.T) {
	var mu sync.Mutex
	var interrupts []string
	rpc := museMSPTestHost(t, func(method string, params map[string]any) any {
		if method == "turn/interrupt" {
			mu.Lock()
			interrupts = append(interrupts, params["turnId"].(string))
			mu.Unlock()
		}
		return map[string]any{"commandId": params["commandId"], "status": "accepted"}
	})
	s := museMSPTestSession(t, "owner-stop", rpc)
	s.starting = true
	if err := InterruptMuseMSP(context.Background(), "owner-stop"); err != nil {
		t.Fatal(err)
	}
	if !s.stopPending {
		t.Fatal("Stop during turn start was dropped")
	}
	s.starting, s.stopPending, s.turnID = false, false, "turn-1"
	if err := InterruptMuseMSP(context.Background(), "owner-stop"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(interrupts) != 1 || interrupts[0] != "turn-1" {
		t.Fatalf("interrupts: %v", interrupts)
	}
}
