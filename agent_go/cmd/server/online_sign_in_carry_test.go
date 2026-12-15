package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Owner, 15 Dec: "people log in on their Mac and it should automatically work online". Moving a chat online moves a
// sign-in app with its sign-in to the person's own Vault on that server; only when that can't be done is the app added
// to the online project for one sign-in there. Key apps keep going to the online project with their key.
func TestContinueOnlineMovesSignInAppsWithTheirSignIn(t *testing.T) {
	var imported []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in vaultMoveRequest
		if r.URL.Path != "/api/vault/me/connections/import" || json.NewDecoder(r.Body).Decode(&in) != nil || in.CrewID != "crew-1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		imported = append(imported, in.Label)
		if in.OAuthServer != "" {
			_, _ = w.Write([]byte(`{"id":"c-new","needs_sign_in":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"c-key"}`))
	}))
	defer ts.Close()

	var moves []string
	orig := continueOnlineMoveSignIn
	defer func() { continueOnlineMoveSignIn = orig }()
	continueOnlineMoveSignIn = func(_ *StreamingAPI, _ context.Context, person, appID, serverID string) (vaultPlaceOutcome, error) {
		moves = append(moves, person+"|"+appID+"|"+serverID)
		if appID == "c-slack" {
			return vaultPlaceOutcome{Moved: true}, nil
		}
		return vaultPlaceOutcome{}, errors.New("renewal failed")
	}

	plan := &continueOnlinePlan{ProjectID: "crew-1", conn: desktopConnection{ID: "conn-1", Server: ts.URL, Token: "tok"}}
	apps := []onlineAppItem{
		{name: "Slack", vaultID: "c-slack", in: vaultMoveRequest{Label: "Slack", OAuthServer: "slack", UpstreamURL: "https://mcp.example.com/slack"}},
		{name: "Notion", vaultID: "c-notion", in: vaultMoveRequest{Label: "Notion", OAuthServer: "notion", UpstreamURL: "https://mcp.example.com/notion"}},
		{name: "Jam", vaultID: "c-jam", in: vaultMoveRequest{Label: "Jam", Provider: "jam", Credential: "k", UpstreamURL: "https://mcp.example.com/jam"}},
	}
	saved, failed, signIn := (&StreamingAPI{}).continueOnlineCarryApps(context.Background(), "owner", plan, apps)

	if saved != 3 || len(failed) != 0 {
		t.Fatalf("saved=%d failed=%v, want 3 and none", saved, failed)
	}
	// Only sign-in apps try the move, to the server the chat moves to.
	if len(moves) != 2 || moves[0] != "owner|c-slack|conn-1" || moves[1] != "owner|c-notion|conn-1" {
		t.Fatalf("moves = %v", moves)
	}
	// Slack moved with its sign-in, so the online project gets nothing to sign in to; Notion fell back; Jam took its key.
	if len(imported) != 2 || imported[0] != "Notion" || imported[1] != "Jam" {
		t.Fatalf("imported to the online project = %v, want Notion then Jam", imported)
	}
	if len(signIn) != 1 || signIn[0] != "Notion" {
		t.Fatalf("sign in once online = %v, want only Notion", signIn)
	}
}
