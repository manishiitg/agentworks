package server

import (
	"context"
	"encoding/json"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Real workspace handlers (not the in-memory workspace seam) prove a
// project-bound fork keeps history and listing without reading personal menu preferences.
func TestProjectBoundForkKeepsHistoryWithoutPersonalMenuDependency(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")
	f, _ := newExternalCrewCommandFixture(t)
	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	f.api.eventStore = storeevents.NewEventStore(100)
	defer f.api.eventStore.Stop()
	f.api.eventStore.SetDurableJournal(journal)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:chat:source")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}

	// The source transcript is in the Crew's private runtime storage, not the
	// public docs root used by f.write.
	private, ok := resolveLocalWorkflowDir(parent.WorkspacePath)
	if !ok {
		t.Fatal("missing private history root")
	}
	historyFile := filepath.Join(private, "builder", "conversation", time.Now().Format("2006-01-02"), chatHistoryConversationFileName(parent.SessionID))
	if err := os.MkdirAll(filepath.Dir(historyFile), 0700); err != nil {
		t.Fatal(err)
	}
	history := `{"session_id":"` + parent.SessionID + `","conversation_history":[{"Role":"human","Parts":[{"Text":"Review this design"}]},{"Role":"ai","Parts":[{"Text":"Reviewed"}]}]}`
	if err := os.WriteFile(historyFile, []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadChatHistoryConversation("owner", parent.SessionID, parent.WorkspacePath); err != nil {
		t.Fatalf("source fixture unreadable: %v", err)
	}

	// Same HTTP handler as UI and sessions fork; the token is bound to this Crew.
	claims := crewWriter("owner")
	claims.AccessToken.CrewIDs = []string{"team"}
	claims.AccessToken.AllCrews = false
	tokenCtx := context.WithValue(t.Context(), UserContextKey, claims)
	request := httptest.NewRequest("POST", "/", nil).WithContext(tokenCtx)
	status, body := scheduleHandler(request, f.api.handleForkCrewChat, "POST", "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{"conversation_key": parent.ConversationKey})
	if status != 200 {
		t.Fatalf("fork: %d %s", status, body)
	}
	var fork struct {
		ConversationKey string `json:"conversation_key"`
		Worker          bool   `json:"worker"`
	}
	if err := json.Unmarshal(body, &fork); err != nil {
		t.Fatal(err)
	}
	if !fork.Worker {
		t.Fatalf("fork response omitted worker=true: %s", string(body))
	}
	// Both external and native sessions still expose the admitted fork and source.
	rows := f.api.crewChats(request, "owner", "team", parent.WorkspacePath)
	seenParent, seenFork := false, false
	for _, row := range rows {
		if row.key == parent.ConversationKey {
			seenParent = true
		}
		if row.key == fork.ConversationKey {
			seenFork = true
		}
	}
	if !seenParent || !seenFork {
		t.Fatalf("external list missing chat: %+v", rows)
	}
	// #3288: the fork remembers its parent, defaults to worker ON (owner 8 Dec), and groups follow the server's name rules.
	if identity, err := defaultProductConversationRegistryStore().agentIdentity(ctx, "owner", "work", fork.ConversationKey); err != nil || identity.ForkedFrom != parent.ConversationKey || !identity.workerOn() {
		t.Fatalf("fork parent or default worker not recorded: %+v %v", identity, err)
	}
	// Guardrail 1: /btw and second-opinion reviews (hidden copies and "Open as tab") and cross-project forks stay non-worker.
	for _, tc := range []struct {
		name         string
		crossProject bool
		sideQuestion string
		reviewReq    *chatReviewRequest
		fromBtw      bool
		wantWorker   bool
		wantReason   string
	}{
		{"regular fork", false, "", nil, false, true, "fork_default"},
		{"cross-project fork", true, "", nil, false, false, "cross_project"},
		{"btw hidden copy", false, "Quick check?", nil, false, false, "btw_or_review"},
		{"review hidden copy", false, "", &chatReviewRequest{Target: "last"}, false, false, "btw_or_review"},
		{"open as tab from btw or review", false, "", nil, true, false, "btw_or_review"},
	} {
		gotWorker, gotReason := forkDefaultWorker(tc.crossProject, tc.sideQuestion, tc.reviewReq, tc.fromBtw)
		if gotWorker != tc.wantWorker || gotReason != tc.wantReason {
			t.Fatalf("%s: got (%t, %q), want (%t, %q)", tc.name, gotWorker, gotReason, tc.wantWorker, tc.wantReason)
		}
	}
	btwBinding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, "team:chat:btw-quick123")
	if err != nil {
		t.Fatal(err)
	}
	btwRecord, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, btwBinding, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, "owner", profile.ID, btwRecord.ConversationKey, chatContextChange{ForkedFrom: &parent.ConversationKey}, "owner"); err != nil {
		t.Fatal(err)
	}
	btwHistoryFile := filepath.Join(private, "builder", "conversation", time.Now().Format("2006-01-02"), chatHistoryConversationFileName(btwRecord.SessionID))
	btwHistory := `{"session_id":"` + btwRecord.SessionID + `","conversation_history":[{"Role":"human","Parts":[{"Text":"Quick check?"}]},{"Role":"ai","Parts":[{"Text":"Looks fine"}]}]}`
	if err := os.WriteFile(btwHistoryFile, []byte(btwHistory), 0600); err != nil {
		t.Fatal(err)
	}
	keptStatus, keptBody := scheduleHandler(request, f.api.handleForkCrewChat, "POST", "/api/agent-profiles/work/conversation/fork", map[string]string{"id": "work"}, nil, map[string]any{"conversation_key": btwRecord.ConversationKey, "name": "btw: Quick check?"})
	if keptStatus != 200 {
		t.Fatalf("btw open-as-tab fork: %d %s", keptStatus, keptBody)
	}
	var keptFork struct {
		ConversationKey string `json:"conversation_key"`
		Worker          bool   `json:"worker"`
	}
	if err := json.Unmarshal(keptBody, &keptFork); err != nil {
		t.Fatal(err)
	}
	if keptFork.Worker {
		t.Fatalf("btw open-as-tab fork response had worker=true: %s", string(keptBody))
	}
	if identity, err := defaultProductConversationRegistryStore().agentIdentity(ctx, "owner", "work", keptFork.ConversationKey); err != nil || identity.ForkedFrom != parent.ConversationKey || identity.workerOn() {
		t.Fatalf("btw open-as-tab fork should stay non-worker under parent: %+v %v", identity, err)
	}
	// #3329: the fork's first turn is told once that it is a fork, and the parent chat gets a "fork ready" line.
	if note := defaultProductConversationRegistryStore().takeForkNote(ctx, "owner", "work", fork.ConversationKey); !strings.Contains(note, "You are not") {
		t.Fatalf("fork got no first-turn note: %q", note)
	}
	if again := defaultProductConversationRegistryStore().takeForkNote(ctx, "owner", "work", fork.ConversationKey); again != "" {
		t.Fatalf("fork note was shown twice: %q", again)
	}
	if events, err := journal.LoadTail(parent.SessionID, 20); err != nil || len(events) == 0 || events[len(events)-1].Type != "chat_fork_created" {
		t.Fatalf("parent chat was not told the fork is ready: %v %v", events, err)
	}
	// An agent forking its own chat leaves the fork under its source; forking another chat files it under the maker,
	// and the fork's own note is kept.
	fileForkUnderMaker(ctx, "owner", "work", parent.ConversationKey, parent.ConversationKey, body)
	if identity, _ := defaultProductConversationRegistryStore().agentIdentity(ctx, "owner", "work", fork.ConversationKey); identity.ForkedFrom != parent.ConversationKey {
		t.Fatalf("self fork moved: %q", identity.ForkedFrom)
	}
	if _, err := defaultProductConversationRegistryStore().setChatContextOptions(ctx, "owner", "work", fork.ConversationKey, chatContextChange{ForkNote: &[]string{"note kept"}[0]}, "owner"); err != nil {
		t.Fatal(err)
	}
	fileForkUnderMaker(ctx, "owner", "work", "team:chat:maker", parent.ConversationKey, body)
	if identity, _ := defaultProductConversationRegistryStore().agentIdentity(ctx, "owner", "work", fork.ConversationKey); identity.ForkedFrom != "team:chat:maker" || identity.ForkNote != "note kept" {
		t.Fatalf("fork not filed under its maker: %+v", identity)
	}
	store := defaultProductConversationRegistryStore()
	live := livefeed.Default.Subscribe()
	defer livefeed.Default.Unsubscribe(live)
	if _, err := store.editAgentGroups(ctx, "owner", "work", "team", agentGroupEdit{Op: "new", Key: parent.ConversationKey, Name: "Design"}); err != nil {
		t.Fatal(err)
	}
	// The menu is told its groups changed: a fork put in a group after it appeared would otherwise show ungrouped.
	if notices, _ := live.Drain(); !slices.Contains(notices, livefeed.Notice{Kind: livefeed.AgentGroups, Project: "team", User: "owner"}) {
		t.Fatalf("no agent_groups notice for the owner: %+v", notices)
	}
	for _, refused := range []agentGroupEdit{
		{Op: "new", Key: "team:chat:other", Name: "design"},  // the name is taken, whatever its case
		{Op: "new", Key: "team:chat:other", Name: "  "},      // a group needs a name
		{Op: "move", Key: "team:chat:other", Group: "Later"}, // no such group
		{Op: "rename", Group: "Design", Name: "  "},          // empty new name
	} {
		if _, err := store.editAgentGroups(ctx, "owner", "work", "team", refused); err == nil {
			t.Fatalf("%+v was accepted", refused)
		}
	}
	if groups, err := store.editAgentGroups(ctx, "owner", "work", "team", agentGroupEdit{Op: "move", Key: "team:chat:teammate", Group: "DESIGN"}); err != nil || groups["team:chat:teammate"] != "Design" {
		t.Fatalf("move did not join the existing group: %v %v", groups, err)
	}
	native, err := f.api.codeChatsFor(ctx, "owner", parent.SessionID, parent.WorkspacePath)
	if err != nil {
		t.Fatal(err)
	}
	seenParent, seenFork = false, false
	for _, row := range native.Chats {
		if row.Key == parent.ConversationKey {
			seenParent = row.Group == "Design"
		}
		if row.Key == fork.ConversationKey {
			seenFork = row.ForkedFrom != "" && row.Group == ""
		}
	}
	if !seenParent || !seenFork {
		t.Fatalf("native list missing group or fork parent: %+v", native.Chats)
	}
	if groups, err := store.editAgentGroups(ctx, "owner", "work", "team", agentGroupEdit{Op: "ungroup", Group: "design"}); err != nil || len(groups) != 0 {
		t.Fatalf("ungroup: %v %v", groups, err)
	}
	if strings.Contains(string(body), "menu_groups") || strings.Contains(string(body), "group_names") {
		t.Fatal("scoped fork disclosed unrelated personal menu")
	}
}
