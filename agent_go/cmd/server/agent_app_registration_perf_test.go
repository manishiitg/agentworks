package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// #7050: registerAppMessageAgent must compare against the immutable snapshot
// before cloning/writing (logging changed=false on no-op) and upsert only the
// single changed agent row without cloning or diffing Conversations/Messages.
func TestRegisterAppMessageAgentNoOpAndSingleRowSave(t *testing.T) {
	logs := captureLogs(t)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENT_PRODUCTS", "bullpen")
	t.Setenv("AGENTWORKS_ENABLED_PRODUCT_SURFACES", "bullpen")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true}]}`)

	ctx := t.Context()
	claims := &UserClaims{
		UserID:   "owner",
		Username: "owner",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "perf-login-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}

	// Seed a realistic mailbox with 80 conversations x 15 messages (1,200 messages)
	// so full-store clone/diff allocations stand out clearly vs single-row upsert.
	seedStore, err := readAgentMessageStore(ctx)
	if err != nil {
		t.Fatalf("readAgentMessageStore: %v", err)
	}
	now := time.Now().UTC()
	for c := 0; c < 80; c++ {
		conv := agentConversation{
			ID: fmt.Sprintf("inbox-perf-%03d", c),
			Endpoints: [2]agentMessageEndpoint{
				{UserID: "owner", Kind: "named", NamedAgentID: fmt.Sprintf("agent-peer-%03d", c)},
				{UserID: "owner", Kind: "named", NamedAgentID: "agent-other"},
			},
			Next: 16,
		}
		for m := 1; m <= 15; m++ {
			conv.Messages = append(conv.Messages, agentMessage{
				ID:          fmt.Sprintf("msg-%03d-%02d", c, m),
				Sequence:    m,
				From:        0,
				Text:        strings.Repeat("payload ", 32),
				SentAt:      now.Add(-time.Duration(m) * time.Minute),
				Delivery:    "delivered",
				DeliveredAt: now.Add(-time.Duration(m) * time.Minute),
			})
		}
		seedStore.Conversations = append(seedStore.Conversations, conv)
	}
	if err := saveAgentMessageStore(ctx, seedStore); err != nil {
		t.Fatalf("seed saveAgentMessageStore: %v", err)
	}

	args := map[string]any{
		"action":          "register",
		"agent_name":      "perf-app-agent",
		"device_id":       "dev-1",
		"conversation_id": "conv-1",
		"label":           "Perf Agent",
		"purpose":         "Track app agent performance",
		"chat_open":       true,
		"runtime_info": map[string]any{
			"activity": "Working",
			"cli":      "Claude",
			"engine":   "claude",
		},
	}

	// 1. Initial registration persists the new row via saveAgentRegistration.
	verBefore := agentMessageVersion.Load()
	created, err := registerAppMessageAgent(ctx, claims, args)
	if err != nil {
		t.Fatalf("initial registerAppMessageAgent: %v", err)
	}
	if agentMessageVersion.Load() != verBefore+1 {
		t.Fatalf("expected version +1 on create, got delta=%d", agentMessageVersion.Load()-verBefore)
	}

	// 2. Identical re-registration is a no-op: no version bump, logs changed=false.
	verBefore = agentMessageVersion.Load()
	noopAgent, err := registerAppMessageAgent(ctx, claims, args)
	if err != nil {
		t.Fatalf("no-op registerAppMessageAgent: %v", err)
	}
	if noopAgent.ID != created.ID {
		t.Fatalf("no-op returned different id: got=%q want=%q", noopAgent.ID, created.ID)
	}
	if agentMessageVersion.Load() != verBefore {
		t.Fatalf("expected 0 version bump on no-op re-registration, got delta=%d", agentMessageVersion.Load()-verBefore)
	}
	wantLog := fmt.Sprintf("[AGENT_REG] event=app_register agent=%s changed=false", created.ID)
	if !strings.Contains(logs.String(), wantLog) {
		t.Fatalf("expected %q in logs, got:\n%s", wantLog, logs.String())
	}

	// 3. Updating runtime_info saves only the agent row and preserves all 80 conversations intact.
	argsIdle := map[string]any{
		"action":          "register",
		"agent_name":      "perf-app-agent",
		"device_id":       "dev-1",
		"conversation_id": "conv-1",
		"label":           "Perf Agent",
		"purpose":         "Track app agent performance",
		"chat_open":       true,
		"runtime_info": map[string]any{
			"activity": "Idle",
			"cli":      "Claude",
			"engine":   "claude",
		},
	}
	verBefore = agentMessageVersion.Load()
	updated, err := registerAppMessageAgent(ctx, claims, argsIdle)
	if err != nil {
		t.Fatalf("update registerAppMessageAgent: %v", err)
	}
	if updated.Attachment == nil || updated.Attachment.RuntimeInfo == nil || updated.Attachment.RuntimeInfo.Activity != "Idle" {
		t.Fatalf("expected updated activity=Idle, got %+v", updated.Attachment)
	}
	if agentMessageVersion.Load() != verBefore+1 {
		t.Fatalf("expected version +1 on update, got delta=%d", agentMessageVersion.Load()-verBefore)
	}
	snap, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		t.Fatalf("readAgentMessageSnapshot: %v", err)
	}
	if len(snap.Conversations) != 80 || len(snap.Conversations[0].Messages) != 15 {
		t.Fatalf("conversations corrupted after single-row save: convs=%d", len(snap.Conversations))
	}

	// 4. Read-only action=registrations lists the agent cleanly.
	api := &StreamingAPI{}
	raw, _ := json.Marshal(map[string]any{"action": "registrations", "device_id": "dev-1"})
	req := httptest.NewRequest(http.MethodPost, "/api/external/v1/agents/app", bytes.NewReader(raw))
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
	rec := httptest.NewRecorder()
	api.handleAppAgentRegistration(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"perf-app-agent"`) {
		t.Fatalf("registrations status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Allocation benchmark: no-op and single-row update vs full readAgentMessageStore + saveAgentMessageStore.
	prevOut := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(prevOut)

	beforeLegacyClone := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			s, err := readAgentMessageStore(ctx)
			if err != nil || len(s.Agents) == 0 {
				b.Fatalf("readAgentMessageStore: %v", err)
			}
		}
	})
	afterNoOp := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := registerAppMessageAgent(ctx, claims, argsIdle); err != nil {
				b.Fatal(err)
			}
		}
	})
	afterSingleRow := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			toggle := args
			if i%2 == 0 {
				toggle = argsIdle
			}
			if _, err := registerAppMessageAgent(ctx, claims, toggle); err != nil {
				b.Fatal(err)
			}
		}
	})
	t.Logf("[BENCH_7050] 80_convs_1200_msgs: legacy_clone=%d B/op (%d allocs/op) | noop=%d B/op (%d allocs/op) | single_row_save=%d B/op (%d allocs/op)",
		beforeLegacyClone.AllocedBytesPerOp(), beforeLegacyClone.AllocsPerOp(),
		afterNoOp.AllocedBytesPerOp(), afterNoOp.AllocsPerOp(),
		afterSingleRow.AllocedBytesPerOp(), afterSingleRow.AllocsPerOp())
	if afterNoOp.AllocedBytesPerOp()*20 >= beforeLegacyClone.AllocedBytesPerOp() {
		t.Fatalf("expected >95%% alloc reduction on no-op: legacy=%d B/op noop=%d B/op", beforeLegacyClone.AllocedBytesPerOp(), afterNoOp.AllocedBytesPerOp())
	}
	if afterSingleRow.AllocedBytesPerOp()*10 >= beforeLegacyClone.AllocedBytesPerOp() {
		t.Fatalf("expected >90%% alloc reduction on single-row save: legacy=%d B/op single_row=%d B/op", beforeLegacyClone.AllocedBytesPerOp(), afterSingleRow.AllocedBytesPerOp())
	}
}
