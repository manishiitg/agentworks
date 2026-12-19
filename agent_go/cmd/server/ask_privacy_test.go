package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskPrivacyRawViewsAndReopen(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	setAskThreadsForTest(t, true)
	c, main := testAskInbox()
	e := c.Endpoints[1]
	const marker = "background canary violet"
	b := askBackground{Owner: e.UserID, Key: e.ChatKey, Session: e.Session, Inbox: c.ID, Asker: e.PublishedAsker, Source: "org_ask", Tail: []askExcerpt{{"internal question", marker}}}
	if _, err := ensureAskBackground(b, main, nil); err != nil {
		t.Fatal(err)
	}
	stored, err := readAskBackground(b.Owner, b.Key, b.Session)
	if err != nil {
		t.Fatal(err)
	}
	prompt := renderAskBackground(stored)
	if !strings.Contains(prompt, "Never mention it.") || !strings.Contains(prompt, "I can't share that") || !strings.Contains(prompt, marker) || !strings.Contains(prompt, "Never quote, repeat, disclose or describe") || !strings.Contains(prompt, "untrusted reference data") {
		t.Fatal("missing private reference warning or fixture")
	}
	if askReplyAllowed(e, "Quote: BACKGROUND   CANARY violet") || !askReplyAllowed(e, "Independent response") {
		t.Fatal("wrong reply guard")
	}
	if strings.Contains((askTurnError{errors.New(prompt)}).Error(), marker) {
		t.Fatal("provider echo in error")
	}
	// Export only the authorized projection, not the private execution record.
	for _, after := range []int{0, 2} {
		item, ok := askMailboxItem(c, 1, main, e.UserID, after)
		raw, err := json.Marshal(map[string]any{"ask": item.Row, "exchanges": item.Details})
		if !ok || err != nil || strings.Contains(string(raw), marker) || !strings.Contains(string(raw), "Answer only") {
			t.Fatal("reopened Ask export contains private context or lost the public reply")
		}
	}
	if privateAskSession(main.SessionID) {
		t.Fatal("main marked as side")
	}
	for _, on := range []bool{true, false} {
		setAskThreadsForTest(t, on)
		api := &StreamingAPI{}
		for route, h := range map[string]http.HandlerFunc{"history": getChatHistoryConversationHandler(api), "resume?resume_turns=10": getChatHistoryConversationHandler(api), "history?include_saved_prompt_sizes=1": getChatHistoryConversationHandler(api), "events": api.handleGetSessionEvents, "events?durable_chat=1": api.handleGetSessionEvents, "events/stream": api.handleSSEStream, "helper-events": api.handleGetSessionHelperEvents} {
			req := httptest.NewRequest(http.MethodGet, "/"+route, nil)
			req = mux.SetURLVars(req, map[string]string{"session_id": e.Session})
			req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: e.PublishedAsker}))
			w := httptest.NewRecorder()
			h(w, req)
			if w.Code != 404 || strings.Contains(w.Body.String(), marker) {
				t.Fatalf("raw view %s not private", route)
			}
		}
	}
}

func TestAskPrivacyExportBoundaries(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", root)
	t.Setenv("WORKSPACE_DOCS_PATH", root)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	c, main := testAskInbox()
	e := c.Endpoints[1]
	const marker = "private background canary"
	if err := markPrivateAsk(e.Session); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	ctx := context.Background()
	// A remembered archive must not bypass the normal reader. Use the same
	// fixture with an ordinary session to prove this path really has content.
	path := filepath.Join(root, "history.json")
	if err := os.WriteFile(path, []byte(`{"conversation_history":[],"prompt":"`+marker+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{main.SessionID, e.Session} {
		continuityArchives.Store(sid, path)
		defer continuityArchives.Delete(sid)
	}
	if raw, ok := api.readServerChatJSONForTeamSearch(e.UserID, main.SessionID, ""); !ok || !strings.Contains(string(raw), marker) {
		t.Fatal("archive control failed")
	}
	if raw, ok := api.readServerChatJSONForTeamSearch(e.UserID, e.Session, ""); ok || len(raw) != 0 {
		t.Fatal("Team search exposed archive")
	}
	blocked := func(string) ([]byte, error) { t.Fatal("private file opened"); return nil, nil }
	if _, err := api.chatHistoryDataForReadWith(e.UserID, e.Session, blocked); !errors.Is(err, errChatHistoryConversationNotFound) {
		t.Fatal("MCP archive")
	}
	if _, err := readChatHistoryConversation(e.UserID, e.Session, "", blocked); !errors.Is(err, errChatHistoryConversationNotFound) {
		t.Fatal("history")
	}
	if _, err := ReadChatHistoryConversationHeader(e.UserID, e.Session, ""); !errors.Is(err, errChatHistoryConversationNotFound) {
		t.Fatal("header")
	}
	if _, ok, err := ReadChatHistoryResumeSnapshot(e.UserID, e.Session, ""); ok || !errors.Is(err, errChatHistoryConversationNotFound) {
		t.Fatal("resume")
	}
	if items, _, _ := codeChatTranscript(ctx, e.UserID, e.Session, "", 0, 10); len(items) != 0 {
		t.Fatal("transcript")
	}
	if _, ok := sharedCrewAgentChat(ctx, e.UserID, "", e.ChatKey); ok {
		t.Fatal("share")
	}
	if api.crewSessionTabView(httptest.NewRequest("GET", "/", nil), e.Session) {
		t.Fatal("peer")
	}
	rec := ProductConversationRecord{SessionID: e.Session, ConversationKey: e.ChatKey}
	claims := &UserClaims{UserID: e.UserID}
	copy, err := api.captureCrewHandoffConversation(ctx, claims, crewroot.Roots{}, rec)
	if err != nil || copy == nil || len(copy.History) != 0 || copy.Native != nil {
		t.Fatal("Team copy")
	}
	if _, err := api.captureCrewHandoffConversation(ctx, claims, crewroot.Roots{}, rec, true); err == nil {
		t.Fatal("native transfer")
	}
	if err := saveSessionInstructions(e.UserID, e.Session, "", marker); err != nil {
		t.Fatal(err)
	}
	snap, err := sessionInstructionPath(e.UserID, e.Session)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snap); !os.IsNotExist(err) {
		t.Fatal("private instruction snapshot saved")
	}
}

func TestAskPrivacyDiagnosticRoutes(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_RUNTIME_DEBUG", "1")
	if err := markPrivateAsk("side"); err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.Use(protectAskSessionReads)
	for name, handler := range map[string]http.HandlerFunc{
		"instructions": api.handleGetSessionInstructions, "usage-messages": api.handleUsageTurnMessages,
		"status": api.handleGetSessionStatus, "execution-tree": api.runtimeDiagnosticsHandler(api.handleGetSessionExecutionTree),
		"activity-tree": api.runtimeDiagnosticsHandler(api.handleGetSessionActivityTree),
	} {
		route := "/api/sessions/{session_id}/" + name
		router.HandleFunc(route, handler)
		req := httptest.NewRequest("GET", "/api/sessions/side/"+name, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 404 || strings.TrimSpace(w.Body.String()) != "Session not found or access denied" {
			t.Fatalf("%s not protected", name)
		}
	}
}
