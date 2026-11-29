package musecli

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// The chat's Stop on a Muse helper row stops that one helper (subagent/stop
// with Muse's own child id), and only while it runs (#4701).
func TestMuseMSPHelperStopsOnItsOwn(t *testing.T) {
	stops := make(chan map[string]any, 1)
	s := museMSPTestSession(t, "chat-stop", museMSPTestHost(t, func(method string, params map[string]any) any {
		if method == "subagent/stop" {
			stops <- params
		}
		return map[string]any{"status": "accepted"}
	}))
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
