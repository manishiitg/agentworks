package server

import (
	"context"
	"encoding/json"
	"github.com/gorilla/mux"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testAskInbox() (agentConversation, ProductConversationRecord) {
	main := ProductConversationRecord{SessionID: "main", ConversationKey: "project:chat:helper"}
	e := agentMessageEndpoint{ID: "project", UserID: "maker", PublishedAgent: main.ConversationKey, PublishedAsker: "sender", ReplyInbox: "inbox", Session: "side", AskMainSession: main.SessionID}
	e.ChatKey = askThreadKey(e)
	c := agentConversation{ID: e.ReplyInbox, Endpoints: [2]agentMessageEndpoint{{External: true, UserID: "sender", Label: "Requester"}, e}}
	c.Messages = []agentMessage{{ID: "q", MessageType: "request", Text: "Check the work", Delivery: "delivered", Sequence: 1, SentAt: time.Now()}, {ID: "a", From: 1, Text: "Answer only", Delivery: "delivered", TaskReplyTo: "q", ReplyStatus: "done", Sequence: 2}}
	return c, main
}
func TestAskListProjection(t *testing.T) {
	c, main := testAskInbox()
	item, ok := askMailboxItem(c, 1, main, "maker", 0)
	if !ok || item.Row.Status != "finished" || item.Row.Source != "org_ask" || item.Row.QuestionPreview != "Check the work" || item.Revision != 2 {
		t.Fatalf("unexpected projection: %+v", item.Row)
	}
	raw, _ := json.Marshal(item.Row)
	if strings.Contains(string(raw), "Answer only") || strings.Contains(string(raw), "inbox") {
		t.Fatal("private field in row")
	}
	if _, ok := askMailboxItem(c, 1, main, "another", 0); ok {
		t.Fatal("agent mismatch")
	}
	c.Messages[0].Text = "Password: omitted"
	item, _ = askMailboxItem(c, 1, main, "maker", 2)
	if !item.Row.Synced || item.Row.QuestionPreview != "Question omitted" || len(item.Exchanges) != 0 {
		t.Fatal("checkpoint or preview")
	}
	c.Messages = append(c.Messages, agentMessage{ID: "followup", Sequence: 3, MessageType: "request", Delivery: "pending"})
	item, _ = askMailboxItem(c, 1, main, "maker", 2)
	if item.Row.Status != "queued" || item.Row.Synced {
		t.Fatal("new request inherited synced status")
	}
}

func TestAskListRefusesUnauthenticatedAndNonMaintainer(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	setAskThreadsForTest(t, true)
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"viewer","username":"viewer","role":"member","products":["work"]}]}`)
	activateTestAccounts(t, "viewer")
	for _, suffix := range []string{"", "?thread_id=other"} {
		for _, status := range []int{401, 403} {
			r := httptest.NewRequest(http.MethodGet, "/api/org-agents/project/helper/asks"+suffix, nil)
			r = mux.SetURLVars(r, map[string]string{"project": "project", "agent": "helper"})
			if status == 403 {
				r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: "viewer"}))
			}
			w := httptest.NewRecorder()
			f.api.handleAskThreads(w, r)
			if w.Code != status {
				t.Fatalf("got %d want %d", w.Code, status)
			}
		}
	}
}
func TestAskDetailRetainsSyncedAndPendingWithoutPrivateFields(t *testing.T) {
	c, main := testAskInbox()
	c.Messages = append(c.Messages, agentMessage{ID: "later", Sequence: 3, MessageType: "request", Text: "password: omitted", Delivery: "pending"})
	item, ok := askMailboxItem(c, 1, main, "maker", 2)
	if !ok || len(item.Details) != 2 || item.Details[0].Answer != "Answer only" || item.Details[1].Question != "Question omitted" || item.Details[1].Answer != "" || len(item.Exchanges) != 0 {
		t.Fatal("detail and sync projections mixed")
	}
	raw, _ := json.Marshal(item.Details)
	if strings.Contains(string(raw), "password") || strings.Contains(string(raw), "inbox") || !strings.Contains(string(raw), "sent_at") {
		t.Fatal("unexpected detail fields")
	}
}
