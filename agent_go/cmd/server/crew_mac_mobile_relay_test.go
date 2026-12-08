package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestCrewMacMobileRelayModelsOrderAndReports(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"editor","products":["work"]},{"id":"other","role":"editor","products":["work"]}]}`)

	project := "team"
	macProject := "mac-team"
	pair := "pair-mobile-1"
	if err := crewroot.WriteSync(project, crewroot.SyncBinding{
		PairID:        pair,
		Mode:          "relay",
		Side:          "server",
		Editing:       "local",
		PeerProjectID: macProject,
	}); err != nil {
		t.Fatal(err)
	}

	owner := &UserClaims{UserID: "owner", Username: "owner"}
	other := &UserClaims{UserID: "other", Username: "other"}
	tokenOwner := &UserClaims{UserID: "owner", Username: "owner", AccessToken: &accesstokens.Token{Scopes: []string{"crews:write"}, AllCrews: true}}

	commands := make(chan crewRelayMessage, 8)
	sock, err := f.api.crewRelayRegister(t.Context(), owner, crewRelayMessage{
		Type: "hello", DeviceID: "mac", Crews: []crewRelayCrew{{Project: project, Pair: pair}},
	}, func(m crewRelayMessage) error { commands <- m; return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.unregister()

	expectRelay := func(expectedOp string, replyStatus int, replyBody any) crewRelayMessage {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		var cmd crewRelayMessage
		select {
		case cmd = <-commands:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for Mac op %q", expectedOp)
		}
		if cmd.Call == nil || cmd.Call.Operation != expectedOp {
			t.Fatalf("got op=%+v want %q", cmd.Call, expectedOp)
		}
		raw, _ := json.Marshal(replyBody)
		f.api.crewRelayHandle(t.Context(), sock, crewRelayMessage{
			Type:    "ack",
			Project: project,
			Result:  &crewChatResult{ID: cmd.Call.ID, Status: replyStatus, Body: raw},
		})
		return cmd
	}

	// 1. GET chat-models relays to Mac and maps Mac conversation keys back to server project keys.
	getModelsDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := adminRequest(http.MethodGet, "/api/agent-profiles/work/chat-models?project_id="+project, "", owner, map[string]string{"id": "work"})
		w := httptest.NewRecorder()
		f.api.handleAgentProfileChatModels(w, r)
		getModelsDone <- w
	}()
	expectRelay("chat_models", http.StatusOK, map[string]any{
		"chat_models": []map[string]any{
			{"conversation_key": macProject + ":chat:side1", "engine": "agy-cli", "model_id": "gemini-4-neon-high", "reasoning_effort": "high", "display_label": "Gemini 4 Neon"},
		},
		"effective_chat_models": []map[string]any{
			{"conversation_key": macProject, "engine": "claude-code", "model_id": "claude-sonnet-4-6", "reasoning_effort": "high", "display_label": "Sonnet 4.6", "own_model": false},
			{"conversation_key": macProject + ":chat:side1", "engine": "agy-cli", "model_id": "gemini-4-neon-high", "reasoning_effort": "high", "display_label": "Gemini 4 Neon", "own_model": true},
		},
		"can_open_models": true,
		"mac_models":      map[string]any{"options": []any{}, "accounts": []any{}, "provider_manifest": []any{}},
	})
	if w := <-getModelsDone; w.Code != http.StatusOK {
		t.Fatalf("GET mac chat-models = %d %s", w.Code, w.Body.String())
	} else if !strings.Contains(w.Body.String(), `"conversation_key":"team:chat:side1"`) || !strings.Contains(w.Body.String(), `"can_open_models":true`) {
		t.Fatalf("unexpected GET mac chat-models body: %s", w.Body.String())
	}

	// 2. POST chat-models rewrites server key -> Mac key and returns mapped keys.
	postModelsDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := adminRequest(http.MethodPost, "/api/agent-profiles/work/chat-models", `{"project_id":"team","conversation_key":"team:chat:side1","engine":"agy-cli","model_id":"gemini-4-neon-low","reasoning_effort":"low"}`, owner, map[string]string{"id": "work"})
		w := httptest.NewRecorder()
		f.api.handleAgentProfileChatModels(w, r)
		postModelsDone <- w
	}()
	cmd := expectRelay("set_chat_model", http.StatusOK, map[string]any{
		"chat_models":           []map[string]any{{"conversation_key": macProject + ":chat:side1", "engine": "agy-cli", "model_id": "gemini-4-neon-low", "reasoning_effort": "low", "display_label": "Gemini 4 Neon"}},
		"effective_chat_models": []map[string]any{{"conversation_key": macProject + ":chat:side1", "engine": "agy-cli", "model_id": "gemini-4-neon-low", "reasoning_effort": "low", "display_label": "Gemini 4 Neon", "own_model": true}},
		"can_open_models":       true,
	})
	if !strings.Contains(string(cmd.Call.Args), `"conversation_key":"mac-team:chat:side1"`) {
		t.Fatalf("expected rewritten Mac conversation key, got %s", string(cmd.Call.Args))
	}
	if w := <-postModelsDone; w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"reasoning_effort":"low"`) {
		t.Fatalf("POST mac chat-models = %d %s", w.Code, w.Body.String())
	}

	// 3. Provider models relay enforces owner-only and forwards to Mac.
	refusedProv := httptest.NewRecorder()
	f.api.handleGetProviderModels(refusedProv, adminRequest(http.MethodGet, "/api/llm-config/providers/agy-cli/models?latest=true&mac_project="+project, "", other, map[string]string{"provider": "agy-cli"}))
	if refusedProv.Code != http.StatusForbidden {
		t.Fatalf("non-owner provider_models = %d want 403", refusedProv.Code)
	}
	provDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := adminRequest(http.MethodGet, "/api/llm-config/providers/agy-cli/models?latest=true&mac_project="+project+"&connection_id=global:agy-cli", "", owner, map[string]string{"provider": "agy-cli"})
		w := httptest.NewRecorder()
		f.api.handleGetProviderModels(w, r)
		provDone <- w
	}()
	expectRelay("provider_models", http.StatusOK, map[string]any{"models": []map[string]any{{"model_id": "gemini-4-neon-high", "model_name": "Gemini 4 Neon (High)"}}})
	if w := <-provDone; w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "gemini-4-neon-high") {
		t.Fatalf("owner provider_models = %d %s", w.Code, w.Body.String())
	}

	// 4. Sidebar order relay maps Mac tab_order back to server project keys, and refuses POST on Mac twin.
	orderDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := adminRequest(http.MethodGet, "/api/agent-profiles/work/side-chats/order?project_id="+project, "", owner, map[string]string{"id": "work"})
		w := httptest.NewRecorder()
		f.api.handleSidebarAgentOrder(w, r)
		orderDone <- w
	}()
	expectRelay("sidebar_order", http.StatusOK, map[string]any{
		"tab_order": []string{"group:CLIAGENTS", "agent:" + macDefaultTab, "agent:side1"},
	})
	if w := <-orderDone; w.Code != http.StatusOK {
		t.Fatalf("GET mac sidebar order = %d %s", w.Code, w.Body.String())
	} else {
		var resp struct {
			Order []string `json:"order"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Order) != 3 || resp.Order[0] != "group:CLIAGENTS" || resp.Order[1] != "agent:team" || resp.Order[2] != "agent:team:chat:side1" {
			t.Fatalf("unexpected mapped sidebar order: %+v (%s)", resp.Order, w.Body.String())
		}
	}
	postOrder := httptest.NewRecorder()
	f.api.handleSidebarAgentOrder(postOrder, adminRequest(http.MethodPost, "/api/agent-profiles/work/side-chats/order", `{"project_id":"team","order":["agent:team"]}`, owner, map[string]string{"id": "work"}))
	if postOrder.Code != http.StatusConflict {
		t.Fatalf("POST mac twin sidebar order = %d want 409", postOrder.Code)
	}

	// 5. Mac dashboard short link & report file relay enforce owner-only website claims and stream HTML safely.
	nonOwnerCode := httptest.NewRecorder()
	f.api.handleDashboardByCode(nonOwnerCode, adminRequest(http.MethodGet, "/api/dashboards/by-code/23456789ab?mac_project="+project, "", other, map[string]string{"code": "23456789ab"}))
	if nonOwnerCode.Code != http.StatusNotFound {
		t.Fatalf("non-owner mac by-code = %d want 404", nonOwnerCode.Code)
	}
	tokenCode := httptest.NewRecorder()
	f.api.handleDashboardByCode(tokenCode, adminRequest(http.MethodGet, "/api/dashboards/by-code/23456789ab?mac_project="+project, "", tokenOwner, map[string]string{"code": "23456789ab"}))
	if tokenCode.Code != http.StatusNotFound {
		t.Fatalf("token-owner mac by-code = %d want 404", tokenCode.Code)
	}
	codeDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := adminRequest(http.MethodGet, "/api/dashboards/by-code/23456789ab?mac_project="+project, "", owner, map[string]string{"code": "23456789ab"})
		w := httptest.NewRecorder()
		f.api.handleDashboardByCode(w, r)
		codeDone <- w
	}()
	expectRelay("dashboard_by_code", http.StatusOK, map[string]any{
		"resource_id": "res-1", "project_id": macProject, "root": "Crew/demo", "document_path": "db/reports/managed/demo/index.html", "title": "Demo",
	})
	if w := <-codeDone; w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"mac_project":"team"`) {
		t.Fatalf("owner mac by-code = %d %s", w.Code, w.Body.String())
	}

	badPath := httptest.NewRecorder()
	f.api.handleReportPreviewFile(badPath, adminRequest(http.MethodGet, "/api/workflow/report-preview/file?mac_project="+project+"&path=../../etc/passwd", "", owner, nil))
	if badPath.Code != http.StatusBadRequest {
		t.Fatalf("bad report_file path = %d want 400", badPath.Code)
	}
	fileDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := adminRequest(http.MethodGet, "/api/workflow/report-preview/file?mac_project="+project+"&path=db/reports/managed/demo/index.html", "", owner, nil)
		w := httptest.NewRecorder()
		f.api.handleReportPreviewFile(w, r)
		fileDone <- w
	}()
	expectRelay("report_file", http.StatusOK, map[string]any{
		"content_type": "text/html; charset=utf-8",
		"body_base64":  base64.StdEncoding.EncodeToString([]byte("<html><title>Demo</title><body>OK</body></html>")),
	})
	if w := <-fileDone; w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<body>OK</body>") {
		t.Fatalf("owner mac report_file = %d %s", w.Code, w.Body.String())
	}
}

func TestSidebarOrderEncodingAndSanitization(t *testing.T) {
	if got := encodeMacSidebarOrderEntry("proj-a", "group:CLIAGENTS"); got != "group:CLIAGENTS" {
		t.Fatalf("group encode = %q", got)
	}
	if got := encodeMacSidebarOrderEntry("proj-a", "agent:proj-a"); got != "agent:"+macDefaultTab {
		t.Fatalf("default encode = %q", got)
	}
	if got := encodeMacSidebarOrderEntry("proj-a", "agent:proj-a:chat:abc12345"); got != "agent:abc12345" {
		t.Fatalf("side encode = %q", got)
	}
	if got := encodeMacSidebarOrderEntry("proj-a", "agent:other-proj:chat:abc12345"); got != "" {
		t.Fatalf("foreign encode should be empty, got %q", got)
	}
	clean := sanitizeSidebarOrder([]string{"", "  ", "group:A", "agent:1", "group:A", "agent:2"})
	if len(clean) != 3 || clean[0] != "group:A" || clean[1] != "agent:1" || clean[2] != "agent:2" {
		t.Fatalf("unexpected sanitizeSidebarOrder: %+v", clean)
	}
}
