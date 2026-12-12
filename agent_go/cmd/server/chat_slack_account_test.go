package server

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/manishiitg/mcpagent/mcpclient"
)

func TestChatSlackSelectionSwapsOnlyPersonalSlack(t *testing.T) {
	provider := func(id string) string {
		switch id {
		case "slackA", "slackB":
			return "slack"
		case "jam1":
			return "jam"
		}
		return ""
	}
	project := []string{"github", "vault_slackA", "vault_jam1", mcpclient.NoServers}

	got, replaced, reason := chatSlackSelection(project, "slackB", provider)
	want := []string{"github", "vault_jam1", mcpclient.NoServers, "vault_slackB"}
	if !slices.Equal(got, want) || replaced != 1 || reason != "applied" {
		t.Fatalf("swap: got %v replaced=%d reason=%s, want %v", got, replaced, reason, want)
	}
	// The chat picked the project's own workspace: nothing changes.
	if got, replaced, _ := chatSlackSelection(project, "slackA", provider); !slices.Equal(got, project) || replaced != 0 {
		t.Fatalf("same workspace changed the list: %v replaced=%d", got, replaced)
	}
	// The project has no personal Slack: the chat's is added.
	if got, _, _ := chatSlackSelection([]string{"github", mcpclient.NoServers}, "slackB", provider); !slices.Contains(got, "vault_slackB") {
		t.Fatalf("chat Slack not added: %v", got)
	}
	// Every Vault app is used automatically: the list is left as it is.
	auto := []string{"github"}
	if got, _, reason := chatSlackSelection(auto, "slackB", provider); !slices.Equal(got, auto) || reason != "automatic_apps" {
		t.Fatalf("automatic apps changed: %v %s", got, reason)
	}
	if _, _, reason := chatSlackSelection(project, "", provider); reason != "no_chat_choice" {
		t.Fatalf("empty choice reason = %s", reason)
	}
}

func TestChatSlackChoiceIsSavedOnTheChat(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")
	f, _ := newExternalCrewCommandFixture(t)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:chat:slack-choice")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, got, found := chatSlackConnectionFor(ctx, "owner", chat.SessionID); !found || got != "" {
		t.Fatalf("new chat has a Slack choice: %q found=%t", got, found)
	}
	choice := "slackB"
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, "owner", profile.ID, chat.ConversationKey, chatContextChange{SlackConnection: &choice}, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, got, _ := chatSlackConnectionFor(ctx, "owner", chat.SessionID); got != "slackB" {
		t.Fatalf("saved choice = %q", got)
	}
	// Another person's registry never has this chat.
	if _, _, found := chatSlackConnectionFor(ctx, "teammate", chat.SessionID); found {
		t.Fatal("teammate found the owner's chat")
	}
	// An unknown chat is refused before any Slack account is looked at.
	r := httptest.NewRequest("POST", "/", nil).WithContext(ctx)
	if _, err := f.api.setChatSlackAccount(r, "product-unknown", "slackB", true); err == nil {
		t.Fatal("unknown chat was accepted")
	}
}
