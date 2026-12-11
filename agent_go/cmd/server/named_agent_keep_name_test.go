package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Reconnecting AgentWorks in a native chat (a new MCP process) re-registered the chat under a made-up default name,
// dropping the name the person chose and breaking its earlier message threads. A name the CLI chose keeps the chat's
// current name. A typed attach NAME renames the same agent in place (owner, 8 Dec): it keeps its ID (threads, Team
// row, pairing, Catch up choice), the old address stops resolving, and a name another chat holds is refused.
func TestAutomaticAttachKeepsTheChatsChosenName(t *testing.T) {
	const session = "11111111-2222-4333-8444-555555555555"
	for _, tc := range []struct {
		label, source, name string
		code                int
		wantName, wantID    string
		oldGone             bool
	}{
		{label: "auto keeps the chosen name", source: "auto", name: "claude-folder-0a1b2c3d", code: 200, wantName: "chosen-name", wantID: "agent-chosen"},
		{label: "omitted source with auto-shaped name keeps the chosen name even if taken (#7016)", name: "claude-workspace-0a1b2c3d", code: 200, wantName: "chosen-name", wantID: "agent-chosen"},
		{label: "typed name renames in place", name: "renamed-chat", code: 200, wantName: "renamed-chat", wantID: "agent-chosen", oldGone: true},
		{label: "typed name of another chat is refused", name: "other-chat", code: 409},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
			t.Setenv("MULTI_USER_MODE", "true")
			withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"Owner"}]}`)
			state := agentMessageStore{Agents: []namedMessageAgent{
				{ID: "agent-chosen", UserID: "owner", Name: "chosen-name", EverAttached: true, CreatedAt: time.Now().UTC(), Attachment: &namedAgentAttachment{ID: "attach-chosen", Provider: "claude", SessionID: session}},
				{ID: "agent-other-chat", UserID: "owner", Name: "other-chat", CreatedAt: time.Now().UTC(), Attachment: &namedAgentAttachment{ID: "attach-other", Provider: "claude", SessionID: "another-session"}},
				{ID: "agent-taken-auto", UserID: "owner", Name: "claude-workspace-0a1b2c3d", CreatedAt: time.Now().UTC(), Attachment: &namedAgentAttachment{ID: "attach-taken", Provider: "claude", SessionID: "third-session"}},
			}}
			if err := saveAgentMessageStore(t.Context(), state); err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"action": "register", "agent_name": tc.name, "provider": "claude", "native_session_id": session}
			if tc.source != "" {
				args["name_source"] = tc.source
			}
			request := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", nil)
			request = request.WithContext(context.WithValue(request.Context(), UserContextKey, &UserClaims{UserID: "owner"}))
			response := httptest.NewRecorder()
			(&StreamingAPI{}).externalNamedAgentRegistration(response, request, args)
			if response.Code != tc.code {
				t.Fatalf("status %d, want %d: %s", response.Code, tc.code, response.Body.String())
			}
			if tc.code != 200 {
				// Refused: the chat keeps its name and the other chat keeps its own.
				if target, err := resolveNamedMessageAgent(t.Context(), "owner", "chosen-name", ""); err != nil || target.NamedAgentID != "agent-chosen" {
					t.Fatalf("a refused rename must keep the old name: %+v %v", target, err)
				}
				return
			}
			var out struct {
				Name string `json:"agent_name"`
				ID   string `json:"agent_id"`
			}
			if json.Unmarshal(response.Body.Bytes(), &out) != nil || out.Name != tc.wantName || out.ID != tc.wantID {
				t.Fatalf("registered %q (%s), want %q (%s)", out.Name, out.ID, tc.wantName, tc.wantID)
			}
			if tc.oldGone {
				if _, err := resolveNamedMessageAgent(t.Context(), "owner", "chosen-name", ""); err == nil {
					t.Fatal("the old address must stop resolving after a rename (no alias)")
				}
				saved, err := readAgentMessageStore(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				records := 0
				for _, a := range saved.Agents {
					if a.Attachment != nil && a.Attachment.SessionID == session {
						records++
					}
				}
				if records != 1 {
					t.Fatalf("one native chat must stay one agent after a rename, got %d records", records)
				}
				// The agent list shows the chat once, under its new name.
				rows := 0
				for _, item := range namedMessageAgentDirectory(t.Context(), "owner", saved, false)["agents"].([]map[string]interface{}) {
					if item["agent_id"] == "agent-chosen" {
						rows++
						if item["agent_name"] != tc.wantName {
							t.Fatalf("directory shows %v, want %q", item["agent_name"], tc.wantName)
						}
					}
					if item["agent_name"] == "chosen-name" {
						t.Fatal("the old name must not stay listed")
					}
				}
				if rows != 1 {
					t.Fatalf("the renamed chat must be listed once, got %d", rows)
				}
			}
		})
	}
}
