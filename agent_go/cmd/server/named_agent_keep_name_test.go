package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Reconnecting AgentWorks in a native chat (a new MCP process) re-registered the chat under a made-up default name,
// dropping the name the person chose and breaking its earlier message threads. A name the CLI chose keeps the chat's
// current name; only a typed attach NAME renames it.
func TestAutomaticAttachKeepsTheChatsChosenName(t *testing.T) {
	const session = "11111111-2222-4333-8444-555555555555"
	for _, tc := range []struct {
		source, want string
	}{
		{source: "auto", want: "chosen-name"},
		{source: "", want: "claude-folder-0a1b2c3d"}, // agentworks attach NAME: the person's rename
	} {
		t.Run("source="+tc.source, func(t *testing.T) {
			t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
			t.Setenv("MULTI_USER_MODE", "true")
			withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"Owner"}]}`)
			state := agentMessageStore{Agents: []namedMessageAgent{
				{ID: "agent-chosen", UserID: "owner", Name: "chosen-name", EverAttached: true, Attachment: &namedAgentAttachment{ID: "attach-chosen", Provider: "claude", SessionID: session}},
				{ID: "agent-other-chat", UserID: "owner", Name: "other-chat", Attachment: &namedAgentAttachment{ID: "attach-other", Provider: "claude", SessionID: "another-session"}},
			}}
			if err := saveAgentMessageStore(t.Context(), state); err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"action": "register", "agent_name": "claude-folder-0a1b2c3d", "provider": "claude", "native_session_id": session}
			if tc.source != "" {
				args["name_source"] = tc.source
			}
			request := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", nil)
			request = request.WithContext(context.WithValue(request.Context(), UserContextKey, &UserClaims{UserID: "owner"}))
			response := httptest.NewRecorder()
			(&StreamingAPI{}).externalNamedAgentRegistration(response, request, args)
			var out struct {
				Name string `json:"agent_name"`
				ID   string `json:"agent_id"`
			}
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &out) != nil || out.Name != tc.want {
				t.Fatalf("registered %q, want %q: %d %s", out.Name, tc.want, response.Code, response.Body.String())
			}
			if tc.source == "auto" && out.ID != "agent-chosen" {
				t.Fatalf("kept name must be the same agent (old threads keep working), got %s", out.ID)
			}
		})
	}
}
