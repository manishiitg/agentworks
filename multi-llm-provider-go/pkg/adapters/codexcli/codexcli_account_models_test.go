package codexcli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type codexModelListMockWriter struct {
	rpc         *codexRPC
	accountType string
	pages       []map[string]any
	pageIdx     int
}

func (w *codexModelListMockWriter) Close() error { return nil }
func (w *codexModelListMockWriter) Write(raw []byte) (int, error) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return 0, err
	}
	var result []byte
	switch req.Method {
	case "account/read":
		result, _ = json.Marshal(map[string]any{
			"account": map[string]any{"type": w.accountType, "email": "person@example.com"},
		})
	case "model/list":
		page := map[string]any{"data": []any{}, "nextCursor": nil}
		if w.pageIdx < len(w.pages) {
			page = w.pages[w.pageIdx]
			w.pageIdx++
		}
		result, _ = json.Marshal(page)
	}
	w.rpc.mu.Lock()
	ch := w.rpc.pending[string(req.ID)]
	w.rpc.mu.Unlock()
	ch <- codexRPCMessage{Result: result}
	return len(raw), nil
}

func TestListCodexAccountModelsRPCFiltersHiddenAndChatGPTSparkAndPages(t *testing.T) {
	cursor := "page-2"
	r := &codexRPC{
		events:  make(chan codexRPCMessage, 4),
		done:    make(chan struct{}),
		pending: map[string]chan codexRPCMessage{},
	}
	r.stdin = &codexModelListMockWriter{
		rpc:         r,
		accountType: "chatgpt",
		pages: []map[string]any{
			{
				"data": []map[string]any{
					{
						"id":          "gpt-6.3-nova",
						"displayName": "GPT-6.3-Nova",
						"isDefault":   true,
						"supportedReasoningEfforts": []map[string]string{
							{"reasoningEffort": "low"},
							{"reasoningEffort": "high"},
						},
					},
					{
						"id":          "gpt-5.3-codex-spark",
						"displayName": "GPT-5.3 Codex Spark",
					},
					{
						"id":          "codex-auto-review",
						"displayName": "Auto Review",
						"hidden":      true,
					},
				},
				"nextCursor": &cursor,
			},
			{
				"data": []map[string]any{
					{
						"id":          "gpt-6.1-sol",
						"displayName": "GPT-6.1-Sol",
						"upgrade":     "gpt-6.2-sol",
					},
				},
				"nextCursor": nil,
			},
		},
	}

	models, raw, err := listCodexAccountModelsRPC(context.Background(), r)
	if err != nil {
		t.Fatalf("listCodexAccountModelsRPC error = %v", err)
	}
	if strings.Contains(raw, "example.com") {
		t.Fatalf("raw output must not leak account email")
	}
	if len(models) != 2 {
		t.Fatalf("got %d models (%+v), want 2", len(models), models)
	}
	if models[0].ID != "gpt-6.3-nova" || !models[0].IsDefault || len(models[0].ReasoningEffortLevels) != 2 {
		t.Fatalf("unexpected first model: %+v", models[0])
	}
	if models[1].ID != "gpt-6.1-sol" || models[1].Upgrade != "gpt-6.2-sol" {
		t.Fatalf("unexpected second model: %+v", models[1])
	}
}
