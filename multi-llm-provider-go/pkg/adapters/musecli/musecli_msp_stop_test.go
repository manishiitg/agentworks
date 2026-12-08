package musecli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"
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

// If turn/interrupt fails on the serve connection, museMSPInterrupt must fall
// back to closing the serve session so Muse cannot keep generating in the
// background (#6331).
func TestMuseMSPInterruptFailureClosesServeSession(t *testing.T) {
	toHost, hostIn := io.Pipe()
	fromHost, hostOut := io.Pipe()
	exited := make(chan struct{})
	var stopped atomic.Bool
	var stopOnce sync.Once
	rpc := &museRPC{
		stdin:   hostIn,
		pending: map[string]chan museRPCMessage{},
		events:  make(chan museRPCMessage, 8),
		done:    make(chan struct{}),
		exited:  exited,
		stop: func() {
			stopped.Store(true)
			stopOnce.Do(func() { close(exited) })
		},
	}
	go rpc.read(fromHost)
	t.Cleanup(func() { _ = hostIn.Close(); _ = hostOut.Close() })
	go func() {
		in := bufio.NewScanner(toHost)
		for in.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(in.Bytes(), &req) != nil || len(req.ID) == 0 {
				continue
			}
			var raw []byte
			if req.Method == "turn/interrupt" {
				raw, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "interrupt rejected"}})
			} else {
				raw, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"status": "ok"}})
			}
			_, _ = hostOut.Write(append(raw, '\n'))
		}
	}()

	s := museMSPTestSession(t, "owner-stop-fallback", rpc)
	museMSPInterrupt(s, "turn-9", "turn_canceled")
	if MuseMSPSessionActive("owner-stop-fallback") {
		t.Fatal("expected failed turn/interrupt to close and unregister the serve session")
	}
	if !stopped.Load() {
		t.Fatal("expected failed turn/interrupt fallback to stop the muse serve process")
	}
	select {
	case <-rpc.done:
	default:
		t.Fatal("expected rpc connection to close after failed turn/interrupt fallback")
	}
}
