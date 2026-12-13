package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestClassifyCrewMacCommandErrorUnregistersDeadSocketAndLogsReason(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	var closed atomic.Bool
	sock := &crewMacSocket{
		owner:   "owner-t2",
		device:  "dev-t2",
		twins:   map[string]string{"proj-t2": "pair-t2"},
		pending: map[string]chan crewChatResult{},
		close:   func() { closed.Store(true) },
	}
	key := sock.owner + "/" + sock.device
	crewMacSockets.Lock()
	crewMacSockets.byDevice[key] = sock
	crewMacSockets.Unlock()
	t.Cleanup(func() {
		crewMacSockets.Lock()
		if crewMacSockets.byDevice[key] == sock {
			delete(crewMacSockets.byDevice, key)
		}
		crewMacSockets.Unlock()
	})

	// 1. Socket write failure (!dispatched) -> 503, dead socket unregistered + closed, reason=socket_write_error.
	res := classifyCrewMacCommandError(context.Background(), "owner-t2", "proj-t2", "file", sock, false, errors.New("broken pipe"), time.Now(), "timeout msg")
	if res.Status != 503 {
		t.Fatalf("write error status=%d, want 503", res.Status)
	}
	if !closed.Load() {
		t.Fatal("expected dead socket close() to be called on write error")
	}
	if crewMacSocketFor("owner-t2", "proj-t2", "pair-t2") != nil {
		t.Fatal("expected dead socket to be unregistered on write error")
	}
	if !strings.Contains(buf.String(), "[CREW_CHAT_RELAY] event=command_failed") || !strings.Contains(buf.String(), "reason=socket_write_error") {
		t.Fatalf("missing socket_write_error log line:\n%s", buf.String())
	}

	// 2. Client request cancellation -> 499, reason=client_canceled (no fake 504).
	buf.Reset()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	resCancel := classifyCrewMacCommandError(canceledCtx, "owner-t2", "proj-t2", "file", nil, true, context.Canceled, time.Now(), "timeout msg")
	if resCancel.Status != 499 {
		t.Fatalf("client cancel status=%d, want 499", resCancel.Status)
	}
	if !strings.Contains(buf.String(), "reason=client_canceled") {
		t.Fatalf("missing client_canceled log line:\n%s", buf.String())
	}

	// 3. True command timeout -> 504, reason=timeout.
	buf.Reset()
	resTimeout := classifyCrewMacCommandError(context.Background(), "owner-t2", "proj-t2", "send", nil, true, context.DeadlineExceeded, time.Now(), "timeout msg")
	if resTimeout.Status != 504 {
		t.Fatalf("timeout status=%d, want 504", resTimeout.Status)
	}
	if !strings.Contains(buf.String(), "reason=timeout") {
		t.Fatalf("missing timeout log line:\n%s", buf.String())
	}
}

func TestCrewRelayConfirmedOwnerUsesLogOnChange(t *testing.T) {
	const project = "missing-owner-proj-t2"
	key := "crew_relay_owner_unconfirmed|" + project
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	for range 5 {
		if _, ok := crewRelayConfirmedOwner(project); ok {
			t.Fatal("expected missing project to be unconfirmed")
		}
	}
	if got := strings.Count(buf.String(), "owner_unconfirmed"); got != 1 {
		t.Fatalf("expected 5 unconfirmed checks to emit 1 log line via logOnChange, got %d:\n%s", got, buf.String())
	}
}

func TestServeChatFileReviewPairedMacSignalsSnapshotsUnsupported(t *testing.T) {
	api := &StreamingAPI{}
	roots := crewroot.Roots{Virtual: "Crew/example"}
	for _, op := range []string{"reply_card", "chat_checkouts", "review_threads"} {
		req := httptest.NewRequest(http.MethodGet, "/api/workspace-snapshots?workspace_path=Crew/example&session_id=paired-mac-proj-1&op="+op, nil)
		rec := httptest.NewRecorder()
		api.serveChatFileReview(rec, req, roots, "", op, "snap-1", "", filesnapshots.Store{}, func(string) bool { return true })
		if rec.Code != http.StatusOK {
			t.Fatalf("op=%s status=%d body=%s, want 200", op, rec.Code, rec.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("op=%s invalid json: %v", op, err)
		}
		if supported, ok := payload["snapshots_supported"].(bool); !ok || supported {
			t.Fatalf("op=%s expected snapshots_supported=false, got %+v", op, payload)
		}
		if payload["reason"] != "paired_mac_session" {
			t.Fatalf("op=%s expected reason=paired_mac_session, got %+v", op, payload)
		}
	}
}
