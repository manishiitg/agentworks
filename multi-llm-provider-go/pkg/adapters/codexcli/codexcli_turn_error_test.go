package codexcli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmerrors"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type modelListWriter struct {
	rpc    *codexRPC
	models []string
}

func (w *modelListWriter) Close() error { return nil }
func (w *modelListWriter) Write(raw []byte) (int, error) {
	var request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return 0, err
	}
	var result []byte
	switch request.Method {
	case "model/list":
		data := []map[string]string{}
		for _, model := range w.models {
			data = append(data, map[string]string{"id": model, "model": model})
		}
		result, _ = json.Marshal(map[string]any{"data": data, "nextCursor": nil})
	case "account/read":
		result, _ = json.Marshal(map[string]any{"account": map[string]any{"type": "chatgpt", "email": "person@example.com", "planType": "plus"}})
	}
	w.rpc.mu.Lock()
	ch := w.rpc.pending[string(request.ID)]
	w.rpc.mu.Unlock()
	ch <- codexRPCMessage{Result: result}
	return len(raw), nil
}

// #5679: a turn Codex fails with a bare "Bad Request" says whether the account
// is offered the model (a model/plan problem) or not (something else in the
// request), with Codex's fuller reason from the retried request's error.
func TestCodexBadRequestSaysWhetherAccountHasModel(t *testing.T) {
	for _, tc := range []struct {
		models []string
		want   string
	}{
		{models: []string{"gpt-other"}, want: "codex-cli model not available: gpt-test is not offered to this Codex account (ChatGPT plus) on Codex CLI 9.9.9"},
		{models: []string{"gpt-test"}, want: "codex-cli request rejected: Bad Request (HTTP 400): unexpected body"},
	} {
		r := &codexRPC{events: make(chan codexRPCMessage, 4), done: make(chan struct{}), pending: map[string]chan codexRPCMessage{}, version: "9.9.9"}
		r.stdin = &modelListWriter{rpc: r, models: tc.models}
		r.events <- codexRPCMessage{Method: "error", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","willRetry":true,"error":{"message":"Reconnecting","additionalDetails":"unexpected body"}}`)}
		r.events <- codexRPCMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"turn","status":"failed","error":{"message":"Bad Request","codexErrorInfo":{"httpConnectionFailed":{"httpStatusCode":400}}}}}`)}
		_, err := (&CodexCLIAdapter{}).consumeAppTurn(context.Background(), &codexAppSession{threadID: "thread", turnID: "turn", model: "gpt-test"}, r, "thread", "turn", func(llmtypes.StreamChunk) {})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("models=%v err=%v, want %q", tc.models, err, tc.want)
		}
		if strings.Contains(err.Error(), "example.com") {
			t.Fatalf("error must not carry the account email: %v", err)
		}
	}
}

// #7377: Codex modelNotFound / unlisted model must classify as model_not_found (never unknown),
// while preserving errors.As(*CodexTurnError).
func TestWrapCodexTurnErrorClassifiesModelNotFound(t *testing.T) {
	cases := []struct {
		name     string
		err      *CodexTurnError
		wantKind llmerrors.Kind
	}{
		{
			name:     "modelNotFound info",
			err:      &CodexTurnError{Message: "unknown provider for model gpt-6.1-sol", Info: "modelNotFound", Model: "gpt-6.1-sol", Status: 400},
			wantKind: llmerrors.KindModelNotFound,
		},
		{
			name:     "unlisted model",
			err:      &CodexTurnError{Message: "Bad Request", Model: "gpt-test", ModelListed: "no", Status: 400},
			wantKind: llmerrors.KindModelNotFound,
		},
		{
			name:     "unauthorized",
			err:      &CodexTurnError{Message: "Unauthorized", Info: "unauthorized", Model: "gpt-test", Status: 401},
			wantKind: llmerrors.KindAuth,
		},
		{
			name:     "server_overloaded capacity",
			err:      &CodexTurnError{Message: "Selected model is at capacity.", Info: codexErrorInfoServerOverloaded, Model: "gpt-test"},
			wantKind: llmerrors.KindRateLimit,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := wrapCodexTurnError(tc.err)
			if got := llmerrors.KindOf(wrapped); got != tc.wantKind {
				t.Fatalf("KindOf = %s, want %s (err=%v)", got, tc.wantKind, wrapped)
			}
			var unwrapped *CodexTurnError
			if !errors.As(wrapped, &unwrapped) || unwrapped != tc.err {
				t.Fatalf("errors.As(*CodexTurnError) did not unwrap original error")
			}
		})
	}
}
