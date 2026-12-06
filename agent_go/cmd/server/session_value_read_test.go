package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

// `mcpbridge secret NAME` (decisions log, 5 Nov): only the chat's own secret-read token reads, and only while its reply
// runs; the bridge's tool token is refused; a Run turn gets nothing; a selected secret returns its current value, and an
// unselected name is refused.
func TestSessionSecretReadFollowsTheChatsOwnSelection(t *testing.T) {
	common.SetBridgeTokenSecret("test-bridge-secret")
	previous := sessionSecretsResolver
	t.Cleanup(func() { sessionSecretsResolver = previous })
	sessionSecretsResolver = func(_ *StreamingAPI, _ context.Context, source sessionSecretSource) []resolvedSecret {
		if source.RunMode {
			t.Fatal("a Run turn's secrets were resolved")
		}
		return []resolvedSecret{{Name: "GITHUB_TOKEN", Value: "current-value"}}
	}
	recordSessionSecretSource("chat-owner", sessionSecretSource{User: "owner"})
	recordSessionSecretSource("chat-run", sessionSecretSource{User: "reader", RunMode: true})
	api := &StreamingAPI{}
	api.setSessionBusy("chat-owner", true)
	api.setSessionBusy("chat-run", true)
	readToken := func(session string) string {
		return common.BridgeTokenForSession(session + mcpagent.SecretReadTokenSuffix)
	}
	read := func(token, name string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "/bridge/secret-read", strings.NewReader(`{"name":"`+name+`"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		api.handleSessionSecretRead(w, r)
		return w.Code, w.Body.String()
	}
	if code, body := read(readToken("chat-owner"), "GITHUB_TOKEN"); code != 200 || !strings.Contains(body, "current-value") {
		t.Fatalf("selected secret: %d %s", code, body)
	}
	if code, body := read(common.BridgeTokenForSession("chat-owner"), "GITHUB_TOKEN"); code != 401 || strings.Contains(body, "current-value") {
		t.Fatalf("the bridge's tool token read a secret: %d %s", code, body)
	}
	if code, body := read(readToken("chat-owner"), "OTHER_TOKEN"); code != 404 || strings.Contains(body, "current-value") {
		t.Fatalf("an unselected name was answered: %d %s", code, body)
	}
	if code, body := read(readToken("chat-run"), "GITHUB_TOKEN"); code != 403 || strings.Contains(body, "current-value") {
		t.Fatalf("a Run turn got a secret: %d %s", code, body)
	}
	api.setSessionBusy("chat-owner", false)
	if code, body := read(readToken("chat-owner"), "GITHUB_TOKEN"); code != 403 || strings.Contains(body, "current-value") {
		t.Fatalf("a secret was read after the chat's reply ended: %d %s", code, body)
	}
	if code, _ := read("not-a-session-token", "GITHUB_TOKEN"); code != 401 {
		t.Fatalf("a token that is not a session token was accepted: %d", code)
	}
}

func TestSessionSecretReadServerCrewOwnKeyParity(t *testing.T) {
	common.SetBridgeTokenSecret("test-bridge-secret")
	f := newServerCrewVaultTestFixture(t)
	markCompanyKeysMoved("test")

	crewFull, err := vaultSecretName(f.crewVault, "CREW_KEY")
	if err != nil {
		t.Fatal(err)
	}
	crewSharedFull, err := vaultSecretName(f.crewVault, "SHARED_KEY")
	if err != nil {
		t.Fatal(err)
	}
	ownFull, err := vaultSecretName("v-personal-owner", "OWN_KEY")
	if err != nil {
		t.Fatal(err)
	}
	ownSharedFull, err := vaultSecretName("v-personal-owner", "SHARED_KEY")
	if err != nil {
		t.Fatal(err)
	}
	const compName = "COMP_KEY"

	prevGlobals := managedGlobals
	managedGlobals = map[string]string{
		crewFull:       "crew-val",
		crewSharedFull: "crew-shared-val",
		ownFull:        "own-val",
		ownSharedFull:  "own-shared-val",
		compName:       "comp-val",
	}
	t.Cleanup(func() { managedGlobals = prevGlobals })

	f.crewVaultSecrets = []string{crewFull, crewSharedFull}
	f.personalApps["owner"] = []map[string]any{{"id": "c-personal-dummy"}}
	f.runtimeSecrets["owner|"+f.crewVault] = []string{crewFull, crewSharedFull, compName}
	f.runtimeSecrets["owner|"] = []string{ownFull, ownSharedFull, compName}

	const sessionID = "chat-server-crew-parity"
	recordSessionSecretSource(sessionID, sessionSecretSource{
		User:        "owner",
		Folder:      f.crewRoot,
		CrewProfile: true,
		ProfileID:   crewProfileID,
	})
	f.api.setSessionBusy(sessionID, true)
	t.Cleanup(func() {
		sessionSecretSources.Delete(sessionID)
		ownChatTurns.Delete(sessionID)
		ownerOriginatedTurns.Delete(sessionID)
		f.api.setSessionBusy(sessionID, false)
	})

	token := common.BridgeTokenForSession(sessionID + mcpagent.SecretReadTokenSuffix)
	read := func(name string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "/bridge/secret-read", strings.NewReader(`{"name":"`+name+`"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		f.api.handleSessionSecretRead(w, r)
		return w.Code, w.Body.String()
	}

	// Owner-eligible turn: personal key resolves alongside Crew vault + company keys, and Crew vault wins on clash.
	markOwnChatTurn(sessionID, "owner", f.crewRoot, true)
	if code, body := read("CREW_KEY"); code != 200 || !strings.Contains(body, `"crew-val"`) {
		t.Fatalf("CREW_KEY on allowed turn: %d %s", code, body)
	}
	if code, body := read("OWN_KEY"); code != 200 || !strings.Contains(body, `"own-val"`) {
		t.Fatalf("OWN_KEY on allowed turn: %d %s", code, body)
	}
	if code, body := read("SHARED_KEY"); code != 200 || !strings.Contains(body, `"crew-shared-val"`) {
		t.Fatalf("SHARED_KEY precedence on allowed turn: %d %s", code, body)
	}
	if code, body := read(compName); code != 200 || !strings.Contains(body, `"comp-val"`) {
		t.Fatalf("COMP_KEY on allowed turn: %d %s", code, body)
	}

	// Blocked turn (teammate ask / bot / webhook): personal key must NOT resolve; Crew vault key still resolves.
	markOwnChatTurn(sessionID, "owner", f.crewRoot, false)
	if code, body := read("CREW_KEY"); code != 200 || !strings.Contains(body, `"crew-val"`) {
		t.Fatalf("CREW_KEY on blocked turn: %d %s", code, body)
	}
	if code, body := read("OWN_KEY"); code != 404 || strings.Contains(body, "own-val") {
		t.Fatalf("OWN_KEY leaked on blocked turn: %d %s", code, body)
	}

	// Different person marked on turn must never unlock owner's personal key.
	markOwnChatTurn(sessionID, "cara", f.crewRoot, true)
	if code, body := read("OWN_KEY"); code != 404 || strings.Contains(body, "own-val") {
		t.Fatalf("OWN_KEY leaked when another person was marked on turn: %d %s", code, body)
	}
}
