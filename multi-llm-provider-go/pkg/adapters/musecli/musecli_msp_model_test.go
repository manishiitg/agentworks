package musecli

import (
	"context"
	"sync"
	"testing"
)

// A model change keeps the live serve process and switches the session with
// session/setModel instead of restarting Muse.
func TestMuseMSPModelChangeSwitchesLiveSession(t *testing.T) {
	t.Setenv(EnvMuseCLIExecProvider, "meta")
	if museMSPFingerprint([]string{"serve", "--model", "a", "--trust-workspace"}, "/w", "") != museMSPFingerprint([]string{"serve", "--model", "b", "--trust-workspace"}, "/w", "") {
		t.Fatal("a model change would restart Muse")
	}
	if museMSPFingerprint([]string{"serve"}, "/w", "") == museMSPFingerprint([]string{"serve"}, "/other", "") {
		t.Fatal("a folder change must still restart Muse")
	}
	var mu sync.Mutex
	var got []map[string]any
	rpc := museMSPTestHost(t, func(method string, params map[string]any) any {
		if method == "session/setModel" {
			mu.Lock()
			got = append(got, params)
			mu.Unlock()
		}
		return map[string]any{"commandId": params["commandId"], "status": "accepted"}
	})
	s := museMSPTestSession(t, "owner-model", rpc)
	s.sessionModel = "model-a"
	a := &MuseCLIAdapter{}
	a.museMSPSwitchModel(context.Background(), s, "model-b")
	a.museMSPSwitchModel(context.Background(), s, "model-b") // already there: no second call
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0]["sessionId"] != "parent-1" || got[0]["model"].(map[string]any)["modelId"] != "model-b" {
		t.Fatalf("setModel calls: %+v", got)
	}
	if s.sessionModel != "model-b" || s.requestedModel != "model-b" {
		t.Fatalf("session model %q requested %q", s.sessionModel, s.requestedModel)
	}
}
