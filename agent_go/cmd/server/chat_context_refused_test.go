package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
)

// A refused context read says why, so a screen showing a teammate's chat can stop asking while one whose chat is not
// saved yet still tries again.
func TestChatContextReadSaysWhyItIsRefused(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	api := &StreamingAPI{
		eventStore: events.NewEventStore(10),
		activeSessions: map[string]*ActiveSessionInfo{
			"live-chat": {SessionID: "live-chat", UserID: "owner"},
		},
	}
	api.eventStore.SetSessionOwner("idle-chat", "owner")
	read := func(user, session string) (int, string) {
		r := httptest.NewRequest(http.MethodGet, "/api/chat-context?session_id="+session, nil)
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user}))
		w := httptest.NewRecorder()
		api.handleChatContext(w, r)
		var body struct {
			Error  string `json:"error"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error == "" {
			t.Fatalf("refusal without a message: %q %v", w.Body.String(), err)
		}
		return w.Code, body.Reason
	}
	for _, tc := range []struct{ user, session, reason string }{
		{"teammate", "live-chat", chatContextNotOwner},
		{"teammate", "idle-chat", chatContextNotOwner},
		{"owner", "live-chat", chatContextNotSaved},
		{"owner", "new-chat", chatContextNotSaved},
	} {
		if status, reason := read(tc.user, tc.session); status != http.StatusNotFound || reason != tc.reason {
			t.Fatalf("%s reading %s: %d %q, want 404 %q", tc.user, tc.session, status, reason, tc.reason)
		}
	}
	// A list that could not be read says nothing about whose chat it is.
	if status, reason := api.chatContextRefusal("teammate", "live-chat", errors.New("read failed")); status != http.StatusInternalServerError || reason != chatContextUnreadable {
		t.Fatalf("unreadable list: %d %q", status, reason)
	}
	// With one person on the app, two names for them must not read as two people.
	t.Setenv("MULTI_USER_MODE", "false")
	if _, reason := api.chatContextRefusal("default", "live-chat", nil); reason != chatContextNotSaved {
		t.Fatalf("single-user refusal = %q", reason)
	}
}
