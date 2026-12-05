package server

import (
	"testing"
	"time"

	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	agentevents "github.com/manishiitg/mcpagent/events"
)

// #5428: a reply that made a worktree and changed no file still gets a card.
// With no other chat's turn running it is this reply's; while another ran, only
// a worktree this reply's tool calls name is.
func TestReplyNewCheckoutOwnership(t *testing.T) {
	defer func(was time.Time) { replyServerStarted = was }(replyServerStarted)
	at := time.Now().Add(-time.Hour)
	replyServerStarted = at.Add(-time.Hour)
	end := func(d time.Duration) *time.Time { t := at.Add(d); return &t }
	times := []filesnapshots.TurnTime{
		{ID: "mine", StartedAt: at, CompletedAt: end(10 * time.Minute), Status: "complete"},
		{ID: "before", StartedAt: at.Add(-20 * time.Minute), CompletedAt: end(-10 * time.Minute), Status: "complete"},
		{ID: "failed", StartedAt: at.Add(time.Minute), CompletedAt: end(2 * time.Minute), Status: "failed"},
	}
	if n := replyTurnOverlaps(times, "mine"); n != 0 {
		t.Fatalf("overlaps alone = %d", n)
	}
	times = append(times, filesnapshots.TurnTime{ID: "other", StartedAt: at.Add(5 * time.Minute), Status: "capturing"})
	if n := replyTurnOverlaps(times, "mine"); n != 1 {
		t.Fatalf("overlaps with a running turn = %d", n)
	}
	if n := replyTurnOverlaps(times, "missing"); n != -1 {
		t.Fatalf("unknown turn = %d", n)
	}
	texts := []string{"{\"command\":\"git worktree add .worktrees/maker-label-test -b maker-label-test\"}\n"}
	if !toolTextsName(texts, "Maker-Label-Test") || toolTextsName(texts, "docs") || toolTextsName(texts, ".") || toolTextsName(nil, "x") {
		t.Fatal("tool texts name only the folder they mention")
	}
}

// A worktree this chat made but has not edited in is listed as its own, once.
func TestChatCheckoutsListMadeWorktrees(t *testing.T) {
	repos := []workspaceGitRepo{
		{Root: "app", Branch: "main", Repository: "app"},
		{Root: "app/.worktrees/new", Branch: "new", Repository: "app", Worktree: true},
		{Root: "app/.worktrees/theirs", Branch: "theirs", Repository: "app", Worktree: true},
	}
	listed := []chatCheckout{newChatCheckout(repos[0], "Crew/example")}
	others := []otherCheckout{{Root: "app/.worktrees/new", ThisChat: true}, {Root: "app/.worktrees/theirs", Chat: "Docs"}, {Root: "app/.worktrees/gone", ThisChat: true}}
	got, made := withMadeCheckouts(listed, others, repos, "Crew/example")
	if made != 1 || len(got) != 2 || got[1].Root != "app/.worktrees/new" || !got[1].Made || got[1].FilesCount != 0 || got[1].Name != "new" || got[1].Files == nil {
		t.Fatalf("made = %d checkouts = %+v", made, got)
	}
	if again, n := withMadeCheckouts(got, others, repos, "Crew/example"); n != 0 || len(again) != 2 {
		t.Fatalf("listed twice: %+v", again)
	}
}

// #5785: "git worktree list" prints sibling worktrees created by other chats in
// tool_call_end stdout. Matching only tool_call_start avoids claiming them, while
// replyTurnToolTexts still keeps tool_call_end for PR URL detection.
func TestReplyNewCheckoutIgnoresToolCallEndOutput(t *testing.T) {
	store := storeevents.NewEventStore(20)
	t.Cleanup(store.Stop)
	api := &StreamingAPI{eventStore: store}
	now := time.Now()
	const session = "chat-worktree-list"

	store.AddEvent(session, storeevents.Event{
		ID: "e1", Type: "tool_call_start", Timestamp: now,
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallStartEvent{
			ToolName: "run_command", ToolCallID: "call-add",
			ToolParams: agentevents.ToolParams{Arguments: `{"CommandLine":"git worktree add ../wt-mine -b feat/mine origin/main"}`},
		}),
	})
	store.AddEvent(session, storeevents.Event{
		ID: "e2", Type: "tool_call_end", Timestamp: now,
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallEndEvent{
			ToolName: "run_command", ToolCallID: "call-add",
			Result: "Preparing worktree (new branch 'feat/mine')",
		}),
	})
	store.AddEvent(session, storeevents.Event{
		ID: "e3", Type: "tool_call_start", Timestamp: now,
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallStartEvent{
			ToolName: "run_command", ToolCallID: "call-list",
			ToolParams: agentevents.ToolParams{Arguments: `{"CommandLine":"git worktree list"}`},
		}),
	})
	store.AddEvent(session, storeevents.Event{
		ID: "e4", Type: "tool_call_end", Timestamp: now,
		Data: agentevents.NewAgentEvent(&agentevents.ToolCallEndEvent{
			ToolName: "run_command", ToolCallID: "call-list",
			Result: "/workspace/repo 1111111 [main]\n/workspace/wt-other-agent 2222222 [feat/other]\nhttps://github.com/example/app/pull/99",
		}),
	})

	startOnly := api.replyTurnToolStartTexts(session, 0, 10)
	if !toolTextsName(startOnly, "wt-mine") {
		t.Fatalf("expected tool_call_start texts to match wt-mine, got %v", startOnly)
	}
	if toolTextsName(startOnly, "wt-other-agent") {
		t.Fatalf("tool_call_start texts must not match worktree from tool_call_end stdout: %v", startOnly)
	}

	withEnd := api.replyTurnToolTexts(session, 0, 10)
	if !replyTurnNamesPR(withEnd, "example/app", 99, "feat/other") {
		t.Fatalf("expected replyTurnToolTexts to retain tool_call_end output for PR URLs")
	}
}
