package picli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func TestPiSessionSettingsDefaultHTTPIdleTimeout(t *testing.T) {
	t.Setenv(EnvPiAgentTemplateDir, "")
	t.Setenv("PI_HTTP_IDLE_TIMEOUT_MS", "")

	agentDir, _, cleanup, err := preparePiNativeMCPConfig(t.TempDir(), "session-http-timeout", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup != nil {
		cleanup()
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("unmarshal settings.json: %v", err)
	}
	if got, ok := settings["httpIdleTimeoutMs"].(float64); !ok || int(got) != piDefaultHTTPIdleTimeoutMS {
		t.Fatalf("httpIdleTimeoutMs = %v, want %d", settings["httpIdleTimeoutMs"], piDefaultHTTPIdleTimeoutMS)
	}

	// Env override (including 0 = disabled for slow local models) must be honored.
	t.Setenv("PI_HTTP_IDLE_TIMEOUT_MS", "0")
	merged, err := mergePiCacheWarmingSettings(nil)
	if err != nil {
		t.Fatal(err)
	}
	settings = map[string]any{}
	if err := json.Unmarshal(merged, &settings); err != nil {
		t.Fatal(err)
	}
	if got, ok := settings["httpIdleTimeoutMs"].(float64); !ok || int(got) != 0 {
		t.Fatalf("httpIdleTimeoutMs with env=0 = %v, want 0", settings["httpIdleTimeoutMs"])
	}
}

func TestPiRPCStallClassifiedAsTimeoutAndTracksOutput(t *testing.T) {
	t.Setenv("PI_STRUCTURED_WEDGE_SILENCE", "30ms")

	adapter := &PiCLIAdapter{modelID: "google-ai-ultra/gemini-4-neon"}

	// Case 1: stall before any text or tool call → KindTimeout, streamed=false, retryable.
	{
		s := &piRPCSession{nativeID: "sess-1", model: "google-ai-ultra/gemini-4-neon", turnID: "turn-1"}
		r := &piRPC{
			stdin:  nopWriteCloser{io.Discard},
			events: make(chan piRPCRecord, 4),
			done:   make(chan struct{}),
			exited: make(chan struct{}),
			stop:   func() {},
		}
		close(r.exited)
		accepted := make(chan piRPCAccepted, 1)
		accepted <- piRPCAccepted{Disposition: "started"}

		_, err := adapter.consumeRPCTurn(context.Background(), s, r, func(llmtypes.StreamChunk) {}, accepted)
		var stall *piRPCStallError
		if !errors.As(err, &stall) {
			t.Fatalf("expected *piRPCStallError, got %T: %v", err, err)
		}
		if stall.streamed {
			t.Fatal("expected streamed=false when stall occurred before assistant text or tool call")
		}
		if stall.lastEvent != "prompt_accepted" {
			t.Fatalf("lastEvent = %q, want prompt_accepted", stall.lastEvent)
		}
		if got := llmerrors.KindOf(err); got != llmerrors.KindTimeout {
			t.Fatalf("KindOf(err) = %s, want %s", got, llmerrors.KindTimeout)
		}
		if pres := llmerrors.ProviderDisplay(err); !pres.Retryable {
			t.Fatalf("ProviderDisplay(err).Retryable = false, want true (%+v)", pres)
		}
	}

	// Case 2: stall after assistant text streamed → KindTimeout, streamed=true (must not auto-replay).
	{
		s := &piRPCSession{nativeID: "sess-2", model: "google-ai-ultra/gemini-4-neon", turnID: "turn-2"}
		r := &piRPC{
			stdin:  nopWriteCloser{io.Discard},
			events: make(chan piRPCRecord, 4),
			done:   make(chan struct{}),
			exited: make(chan struct{}),
			stop:   func() {},
		}
		close(r.exited)
		accepted := make(chan piRPCAccepted, 1)
		accepted <- piRPCAccepted{Disposition: "started"}
		r.events <- piRPCRecord{
			Type: "message_update",
			piJSONEvent: piJSONEvent{
				Type:                "message_update",
				AssistantMessageEvt: &piAssistantEvent{Type: "text_delta", Delta: "partial answer"},
			},
		}

		_, err := adapter.consumeRPCTurn(context.Background(), s, r, func(llmtypes.StreamChunk) {}, accepted)
		var stall *piRPCStallError
		if !errors.As(err, &stall) {
			t.Fatalf("expected *piRPCStallError, got %T: %v", err, err)
		}
		if !stall.streamed {
			t.Fatal("expected streamed=true after text_delta was emitted")
		}
		if stall.lastEvent != "message_update:text_delta" {
			t.Fatalf("lastEvent = %q, want message_update:text_delta", stall.lastEvent)
		}
		if got := llmerrors.KindOf(err); got != llmerrors.KindTimeout {
			t.Fatalf("KindOf(err) = %s, want %s", got, llmerrors.KindTimeout)
		}
	}
}
