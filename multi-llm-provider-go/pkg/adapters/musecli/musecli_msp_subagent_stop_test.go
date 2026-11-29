package musecli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"
)

// The chat's Stop on a Muse helper row stops that one helper (subagent/stop
// with Muse's own child id), and only while it runs (#4701).
func TestMuseMSPHelperStopsOnItsOwn(t *testing.T) {
	toHost, hostIn := io.Pipe()
	fromHost, hostOut := io.Pipe()
	rpc := &museRPC{stdin: hostIn, pending: map[string]chan museRPCMessage{}, events: make(chan museRPCMessage, 8), done: make(chan struct{}), exited: make(chan struct{}), stop: func() {}}
	go rpc.read(fromHost)
	t.Cleanup(func() { rpc.finish(fmt.Errorf("test over")); _ = hostOut.Close() })
	stops := make(chan map[string]any, 1)
	go func() {
		in := bufio.NewScanner(toHost)
		for in.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if json.Unmarshal(in.Bytes(), &req) != nil || len(req.ID) == 0 {
				continue
			}
			if req.Method == "subagent/stop" {
				stops <- req.Params
			}
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"status": "accepted"}})
			_, _ = hostOut.Write(append(raw, '\n'))
		}
	}()
	s := &museMSPSession{owner: "chat-stop", sessionID: "parent-1", rpc: rpc}
	museMSPSessions.Lock()
	museMSPSessions.m["chat-stop"] = s
	museMSPSessions.Unlock()
	t.Cleanup(func() { museMSPSessions.Lock(); delete(museMSPSessions.m, "chat-stop"); museMSPSessions.Unlock() })
	send := func(status string) {
		params, _ := json.Marshal(map[string]any{"sessionId": "parent-1", "item": map[string]any{"itemId": "item-1", "kind": "subagent", "subagentId": "subagent-1", "objective": "check the logs", "status": "inProgress", "controlStatus": status}})
		observeMuseMSPSubagent(s, museRPCMessage{Method: "item/updated", Params: params})
	}
	send("running")
	if !MuseSubagentCanStop("chat-stop", "item-1") || MuseSubagentCanStop("another-chat", "item-1") {
		t.Fatal("a running helper of this chat only should be stoppable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := StopMuseSubagent(ctx, "chat-stop", "item-1"); err != nil {
		t.Fatal(err)
	}
	if got := <-stops; got["sessionId"] != "parent-1" || got["subagentId"] != "subagent-1" {
		t.Fatalf("subagent/stop params = %v", got)
	}
	send("resultReady")
	if MuseSubagentCanStop("chat-stop", "item-1") || StopMuseSubagent(ctx, "chat-stop", "item-1") == nil {
		t.Fatal("a finished helper offered Stop")
	}
}
