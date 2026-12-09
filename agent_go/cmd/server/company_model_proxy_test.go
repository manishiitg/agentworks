package server

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
)

// Mac use of a company account counts toward the person's token limits only if the proxy reads the reply's usage:
// from the final event of a stream (split across writes) or from a plain JSON reply.
func TestProxyUsageReadsFinalUsage(t *testing.T) {
	stream := &proxyUsage{stream: true}
	_, _ = stream.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"model\":\"muse-spark-1.3-contributor\",\"usage\":{\"input_tokens\":120,"))
	_, _ = stream.Write([]byte("\"output_tokens\":30,\"input_tokens_details\":{\"cached_tokens\":100},\"output_tokens_details\":{\"reasoning_tokens\":7}}}}\n\n"))
	if in, out, reasoning, cached, ok := stream.tokens(); !ok || in != 120 || out != 30 || reasoning != 7 || cached != 100 {
		t.Fatalf("stream usage = %d %d %d %d %v", in, out, reasoning, cached, ok)
	}
	if got := stream.servedModel(); got != "muse-spark-1.3-contributor" {
		t.Fatalf("stream servedModel = %q, want muse-spark-1.3-contributor", got)
	}
	// Anthropic: input (with cache reads) on message_start, the output total on the last message_delta.
	claude := &proxyUsage{stream: true}
	_, _ = claude.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":10,\"cache_read_input_tokens\":90,\"output_tokens\":1}}}\n\n"))
	_, _ = claude.Write([]byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":42}}\n\n"))
	if in, out, _, cached, ok := claude.tokens(); !ok || in != 100 || out != 42 || cached != 90 {
		t.Fatalf("anthropic stream usage = %d %d %d %v", in, out, cached, ok)
	}
	if got := claude.servedModel(); got != "claude-sonnet-4-6" {
		t.Fatalf("anthropic servedModel = %q, want claude-sonnet-4-6", got)
	}
	plain := &proxyUsage{}
	_, _ = plain.Write([]byte(`{"id":"r1","model":"muse-ember-1.0","usage":{"input_tokens":5,"output_tokens":2}}`))
	if in, out, _, _, ok := plain.tokens(); !ok || in != 5 || out != 2 {
		t.Fatalf("plain usage = %d %d %v", in, out, ok)
	}
	if got := plain.servedModel(); got != "muse-ember-1.0" {
		t.Fatalf("plain servedModel = %q, want muse-ember-1.0", got)
	}
}

// The server refuses a Cursor run on a model the account does not allow (PLAT-856-474); the model sits in the
// hex-encoded client message of the run's BidiAppend, captured from a real Cursor SDK run.
func TestCursorAppendModel(t *testing.T) {
	field := func(num int, value []byte) []byte {
		out := binary.AppendUvarint(nil, uint64(num<<3|2))
		out = binary.AppendUvarint(out, uint64(len(value)))
		return append(out, value...)
	}
	run := append(field(2, field(1, field(1, []byte("hello")))), field(9, field(1, []byte("composer-2.5")))...)
	body := append(field(1, []byte(hex.EncodeToString(field(1, run)))), field(2, field(1, []byte("request-id")))...)
	if got := cursorAppendModel(body); got != "composer-2.5" {
		t.Fatalf("model = %q", got)
	}
	if got := cursorAppendModel(field(1, []byte(hex.EncodeToString(field(2, []byte("tool result")))))); got != "" {
		t.Fatalf("non-run append model = %q", got)
	}
}

// A used-up model with no other allowed model left (applyModelTokenLimit returns an error) was let through
// unlimited (review finding 1); both outcomes of the limit check refuse.
func TestModelLimitRefuses(t *testing.T) {
	if !modelLimitRefuses(true, nil) || !modelLimitRefuses(false, errors.New("no other model")) || modelLimitRefuses(false, nil) {
		t.Fatal("a used-up model must be refused whether or not another model is left")
	}
}

// A person at their token limit keeps the company account on the Mac (review of 6): the server answers a limit with
// 429, not the 403 that means "no longer yours", and the Mac leaves the account as it is on a 429.
func TestTokenLimitKeepsCompanyAccount(t *testing.T) {
	if got := admissionStatus(&sharedAccountTokenLimitError{"limit"}); got != http.StatusTooManyRequests {
		t.Fatalf("limit status = %d", got)
	}
	if got := admissionStatus(errors.New("not available to you")); got != http.StatusForbidden {
		t.Fatalf("refusal status = %d", got)
	}
	for _, status := range []int{http.StatusTooManyRequests, http.StatusForbidden} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		offered, known, _ := companyAccountOffered(context.Background(), "", desktopConnection{Server: server.URL, Name: "test"}, "codex-cli")
		server.Close()
		if offered || known != (status == http.StatusForbidden) {
			t.Fatalf("probe status=%d offered=%v known=%v: only 403 is a known not-offered outcome", status, offered, known)
		}
	}
}

// #6715: a personal single-user SSH machine has no Mac Electron bootstrap pipe (desktopBootstrapHost == ""),
// so it uses its own loopback port (setLocalModelProxyHost) to sync and proxy company AI accounts.
func TestSSHMachineSyncsAndProxiesCompanyAccountsWithoutDesktopBootstrap(t *testing.T) {
	_ = newProviderAccountsEnv(t, "")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	oldBootstrapHost := desktopBootstrapHost
	desktopBootstrapHost = ""
	setLocalModelProxyHost("127.0.0.1:18080")
	t.Cleanup(func() {
		desktopBootstrapHost = oldBootstrapHost
		setLocalModelProxyHost("")
		forgetCompanySync("default")
	})
	forgetCompanySync("default")

	if got := companyAccountProxyHost(); got != "127.0.0.1:18080" {
		t.Fatalf("companyAccountProxyHost() = %q, want 127.0.0.1:18080", got)
	}
	if got := modelProxyBinary(); got != "" {
		t.Fatalf("modelProxyBinary() on SSH machine = %q, want empty", got)
	}

	var gotUpstreamAuth string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/provider-connections":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"connections": []map[string]any{
					{"provider": "claude-code", "relation": "server", "allowed_models": []string{"claude-sonnet-4-6"}},
				},
			})
		case "/api/model-proxy/claude-code/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-6"}]}`))
		case "/api/model-proxy/claude-code/v1/messages":
			gotUpstreamAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg-ssh-1","type":"message"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()

	if err := writeDesktopConnections("default", []desktopConnection{{
		ID:     "srv-company-ssh",
		Name:   "Example Corp",
		Server: remote.URL,
		Token:  "company-server-jwt",
		User:   UserInfo{ID: "u1", Username: "alex"},
	}}); err != nil {
		t.Fatalf("writeDesktopConnections: %v", err)
	}

	api := &StreamingAPI{}
	api.syncCompanyAccounts(context.Background(), "default")

	records, err := loadProviderConnections(context.Background())
	if err != nil {
		t.Fatalf("loadProviderConnections: %v", err)
	}
	var synced *storedProviderConnection
	for i := range records {
		if records[i].ViaConnection == "srv-company-ssh" && records[i].Provider == "claude-code" {
			synced = &records[i]
			break
		}
	}
	if synced == nil {
		t.Fatalf("expected synced claude-code company account on SSH machine, records = %+v", records)
	}
	wantBase := "http://127.0.0.1:18080/api/desktop-model-proxy/" + synced.ID + "/v1"
	if got := companyAccountBaseURL(*synced); got != wantBase {
		t.Fatalf("companyAccountBaseURL = %q, want %q", got, wantBase)
	}

	// Non-loopback caller is refused (403).
	nonLoopback := httptest.NewRequest(http.MethodPost, "/api/desktop-model-proxy/"+synced.ID+"/v1/messages", strings.NewReader(`{}`))
	nonLoopback.RemoteAddr = "203.0.113.10:54321"
	nonLoopback.Header.Set("x-api-key", synced.Credential)
	nonLoopback = mux.SetURLVars(nonLoopback, map[string]string{"account": synced.ID, "path": "messages"})
	recDenied := httptest.NewRecorder()
	api.handleDesktopModelProxy(recDenied, nonLoopback)
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("non-loopback proxy status = %d, want 403", recDenied.Code)
	}

	// Loopback caller with valid account key proxies to the company server with the saved connection token.
	okReq := httptest.NewRequest(http.MethodPost, "/api/desktop-model-proxy/"+synced.ID+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6"}`))
	okReq.RemoteAddr = "127.0.0.1:54321"
	okReq.Header.Set("x-api-key", synced.Credential)
	okReq = mux.SetURLVars(okReq, map[string]string{"account": synced.ID, "path": "messages"})
	recOK := httptest.NewRecorder()
	api.handleDesktopModelProxy(recOK, okReq)
	if recOK.Code != http.StatusOK || !strings.Contains(recOK.Body.String(), "msg-ssh-1") {
		t.Fatalf("loopback proxy status = %d body = %s", recOK.Code, recOK.Body.String())
	}
	if gotUpstreamAuth != "Bearer company-server-jwt" {
		t.Fatalf("upstream auth = %q, want Bearer company-server-jwt", gotUpstreamAuth)
	}
}
