package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A chat on a linked SSH machine (#6758) is its person's alone until they share it, and a call naming one that is gone
// must not open a new chat on the Mac.
func TestMachineChatsArePrivateAndNeverOpenAMacChat(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	prefix := crewMachineTabPrefix("conn-1", "machine-project")
	if (crewTeam{}).agentInTeam("owner", prefix+"abc") || (crewTeam{}).agentInTeam("owner", "mac-project:chat:"+prefix+"abc") {
		t.Fatal("a machine chat is shared before its person shares it")
	}
	if !(crewTeam{}).agentInTeam("owner", "abcd1234") {
		t.Fatal("the owner's own Mac chat lost its Team default")
	}
	crewMachineChatsStates.Store("mac-project", &crewMachineChatsState{loaded: true, readAt: time.Now(), projects: []crewMachineProject{{ConnectionID: "conn-1", ProjectID: "machine-project", MachineName: "devbox", Chats: []crewMachineChat{{Tab: "abc", ConversationID: "conv-1"}}}}})
	defer crewMachineChatsStates.Delete("mac-project")
	api := &StreamingAPI{}
	for _, c := range []struct {
		call           crewChatCall
		found, missing bool
	}{
		{crewChatCall{Operation: "resolve", Tab: prefix + "abc"}, true, false},
		{crewChatCall{Operation: "events", ConversationID: "conv-1"}, true, false},
		{crewChatCall{Operation: "resolve", Tab: prefix + "gone"}, false, true},
		{crewChatCall{Operation: "resolve", Tab: "abcd1234"}, false, false},
		{crewChatCall{Operation: "events", ConversationID: "conv-mac"}, false, false},
	} {
		_, _, found, missing := api.crewMachineChatFor(t.Context(), "owner", "mac-project", c.call)
		if found != c.found || missing != c.missing {
			t.Fatalf("%+v: found=%v missing=%v", c.call, found, missing)
		}
	}
}

// Only the person's Mac, over its SSH connection, may hand this machine a chat call.
func TestMachineChatCallRefusedOutsideSSH(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	w := httptest.NewRecorder()
	(&StreamingAPI{}).handleCrewMachineChat(w, httptest.NewRequest(http.MethodPost, "/api/crew-machine-chat", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
}

// A phone on Remote Control reaches its person's chats in other places, nothing else on those connections.
func TestDirectTunnelReachesOnlyChatsElsewhere(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/connections/abc123/api/sessions/s1/events":             true,
		"/api/connections/abc123/api/agent-profiles/work/side-chats": true,
		"/api/connections/abc123/api/crew-teams/p1/tab":              true,
		"/api/connections/abc123/api/crew-teams/p1/share":            false,
		"/api/connections/abc123/api/secrets":                        false,
		"/api/connections/abc123/api/desktop-connections":            false,
		"/api/desktop-connections":                                   false,
	} {
		if got := directTunnelPlaceChatPath(httptest.NewRequest(http.MethodGet, path, nil)); got != want {
			t.Errorf("%s: allowed=%v, want %v", path, got, want)
		}
	}
}

// #7601: both boxes are connected but only their exact linked folders belong in this sidebar.
func TestMachineContinuationRequiresExactLinkedFolder(t *testing.T) {
	targets := []machineChatTarget{{desktopConnection{ID: "box-a"}, savedLinkedMachineProject{ProjectID: "work"}}, {desktopConnection{ID: "box-b"}, savedLinkedMachineProject{ProjectID: "demo"}}}
	if !linkedChatDestination(targets, "box-a", "work") || linkedChatDestination(targets, "box-a", "demo") || linkedChatDestination(targets, "box-b", "work") || linkedChatDestination(nil, "box-a", "work") {
		t.Fatal("continuation did not respect the source project's machine links")
	}
}
