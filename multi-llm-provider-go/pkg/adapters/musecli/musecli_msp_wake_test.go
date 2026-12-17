package musecli

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"testing"
)

// A Monitor that fires between the chat's turns makes Muse run a turn of its
// own; its reply must reach the chat with the Monitor that woke it, not only
// the log.
func TestMuseMSPWakeTurnReplyReachesTheHost(t *testing.T) {
	var got []MuseMSPReply
	SetMuseMSPReplyHandler(func(reply MuseMSPReply) { got = append(got, reply) })
	t.Cleanup(func() { SetMuseMSPReplyHandler(nil) })
	s := &museMSPSession{owner: "chat-1", sessionID: "native-1"}
	event := func(method string, params any) museRPCMessage {
		raw, _ := json.Marshal(params)
		return museRPCMessage{Method: method, Params: raw}
	}
	a := &MuseCLIAdapter{}
	a.handleIdleMuseMSP(s, event("turn/started", map[string]any{"turnId": "wake-1"}))
	a.handleIdleMuseMSP(s, event("item/completed", map[string]any{"item": map[string]any{"itemId": "i1", "kind": "agentMessage", "turnId": "wake-1", "text": "Build finished: 3 tests failed.", "wakeSourceDescriptions": []string{"CI build"}}}))
	a.handleIdleMuseMSP(s, event("turn/completed", map[string]any{"turnId": "wake-1", "terminal": "completed"}))
	if len(got) != 1 || got[0].Owner != "chat-1" || got[0].Text != "Build finished: 3 tests failed." || len(got[0].Sources) != 1 || got[0].Sources[0] != "CI build" {
		t.Fatalf("wake reply = %+v", got)
	}
	// A start notification can precede the foreground RPC response. Once the
	// response identifies that turn, even a late idle completion is not a wake.
	a.handleIdleMuseMSP(s, event("turn/started", map[string]any{"turnId": "foreground"}))
	s.mu.Lock()
	s.turnID = "foreground"
	s.lastForegroundTurnID = "foreground"
	delete(s.wake, "foreground") // same admission as turn/start's response
	s.turnID = ""                // foreground consumer already finished
	s.mu.Unlock()
	a.handleIdleMuseMSP(s, event("turn/completed", map[string]any{"turnId": "foreground", "terminal": "completed"}))
	if len(got) != 1 {
		t.Fatalf("foreground turn handed off as wake: %+v", got)
	}

	// PLAT-746-941: a completed native wake with no assistant text must still
	// reach the shared continuation queue; duplicate terminal events cannot wake twice.
	for _, terminal := range []string{"completed", "cancelled", "failed"} {
		a.handleIdleMuseMSP(s, event("turn/started", map[string]any{"turnId": terminal}))
		a.handleIdleMuseMSP(s, event("turn/completed", map[string]any{"turnId": terminal, "terminal": terminal}))
		a.handleIdleMuseMSP(s, event("turn/completed", map[string]any{"turnId": terminal, "terminal": terminal}))
	}
	if len(got) != 4 || got[1].Text != "" || got[1].Terminal != "completed" || got[2].Terminal != "cancelled" || got[3].Terminal != "failed" || len(s.wake) != 0 {
		t.Fatalf("empty/terminal wake handoff = %+v; pending=%d", got, len(s.wake))
	}

}

// Muse's inputTokens already includes the cached part; adding cacheRead again doubled every msp turn's prompt
// tokens and halved its cache share (server B, 3 Nov: 100.9M recorded against 50.8M in Muse's own file).
func TestMuseMSPTurnCountsCachedTokensOnce(t *testing.T) {
	a := &MuseCLIAdapter{modelID: "muse-model"}
	resp := a.museMSPResponse(&museMSPSession{sessionID: "s"}, "ok", "ok", "muse-model", 314134, 151, 313460, 0)
	gi := resp.Choices[0].GenerationInfo
	if gi.PromptTokens == nil || *gi.PromptTokens != 314134 {
		t.Fatalf("prompt tokens = %v, want 314134", gi.PromptTokens)
	}
	if gi.Additional["prompt_tokens_include_cache"] != true {
		t.Fatal("prompt tokens not marked as including the cached part")
	}
}

// #8735: idle own-turn failures always log a safe reason= category and never
// emit raw error text or credentials.
func TestMuseMSPIdleOwnTurnFailureLogsSafeReason(t *testing.T) {
	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	a := &MuseCLIAdapter{}
	s := &museMSPSession{owner: "chat-1", sessionID: "native-1"}
	event := func(params any) museRPCMessage {
		raw, _ := json.Marshal(params)
		return museRPCMessage{Method: "turn/completed", Params: raw}
	}

	a.handleIdleMuseMSP(s, event(map[string]any{"turnId": "t-empty", "terminal": "failed"}))
	a.handleIdleMuseMSP(s, event(map[string]any{"turnId": "t-quota", "terminal": "failed", "error": map[string]any{"quota": map[string]any{"limitKind": "five_hour"}}}))
	a.handleIdleMuseMSP(s, event(map[string]any{"turnId": "t-kind", "terminal": "failed", "error": map[string]any{"kind": "rate_limit", "message": "Bearer sk-secret-value-999"}}))
	a.handleIdleMuseMSP(s, event(map[string]any{"turnId": "t-raw", "terminal": "failed", "reason": "unexpected crash for alice@example.com with sk-secret-value-999"}))
	a.handleIdleMuseMSP(s, event(map[string]any{"turnId": "t-cancel", "terminal": "cancelled"}))
	a.handleIdleMuseMSP(s, event(map[string]any{"turnId": "t-ok", "terminal": "completed"}))

	out := buf.String()
	for _, want := range []string{
		"own turn t-empty turn/completed failed reason=unspecified",
		"own turn t-quota turn/completed failed reason=quota_five_hour",
		"own turn t-kind turn/completed failed reason=rate_limit",
		"own turn t-raw turn/completed failed reason=provider_error",
		"own turn t-cancel turn/completed cancelled reason=cancelled",
		"own turn t-ok turn/completed completed (between chat turns)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in logs:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"sk-secret-value-999", "alice@example.com"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("leaked %q in logs:\n%s", forbidden, out)
		}
	}
}
