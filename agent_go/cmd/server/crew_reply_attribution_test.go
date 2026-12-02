package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
)

// A reply's card counts only files its own tool calls named; another chat's
// edit in the same window stays off the card and out of Revert (owner, 2 Dec).
func TestReplyFileAttribution(t *testing.T) {
	texts := []string{`{"command":"cd review-loop-check && cat > prices.py <<eof"}`}
	for file, want := range map[string]bool{
		"review-loop-check/prices.py": true,
		"prices.py":                   true, // a root file is matched by its name alone
		"deployments/tickets/pulse_platform/plat-872.md": false,
		"other-repo/prices.py":                           false,
		"review-loop-check/README.md":                    false,
	} {
		if got := namedByTurn(texts, file); got != want {
			t.Errorf("namedByTurn(%q) = %v, want %v", file, got, want)
		}
	}
	if !namedByTurn([]string{`{"path":"/work/project/_files/notes/plan.md"}`}, "_files/notes/plan.md") {
		t.Fatal("a full path in a tool call must count")
	}

	// mine wins: a file this chat named in one reply stays even when another
	// reply of the range saw it as someone else's.
	raw := func(mine, others []string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"attribution": replyAttribution{Mine: mine, Others: others, OthersCount: len(others)}})
		return b
	}
	h := chatFileReview{replyData: map[string]json.RawMessage{
		"r1":  raw([]string{"a.go"}, []string{"ticket.md", "b.go"}),
		"r2":  raw([]string{"b.go"}, nil),
		"old": json.RawMessage(`{"summary":{}}`),
	}}
	others := h.otherChatPaths([]string{"r1", "r2", "old"})
	if len(others) != 1 || !others["ticket.md"] {
		t.Fatalf("others = %v, want only ticket.md", others)
	}
	if got := h.otherChatPaths([]string{"old"}); len(got) != 0 {
		t.Fatalf("a card saved before attribution must keep every file: %v", got)
	}
	allow := withoutOtherChats(func(string) bool { return true }, others)
	if allow("ticket.md") || !allow("a.go") {
		t.Fatal("filter must drop only other chats' files")
	}

	// Revert, on a real snapshot store: the other chat's file is left as it is.
	s := filesnapshots.Store{Root: t.TempDir(), Private: t.TempDir()}
	write := func(name, body string) {
		p := filepath.Join(s.Root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("review-loop-check/prices.py", "old\n")
	write("deployments/plat-872.md", "old\n")
	if _, err := s.Begin(t.Context(), "turn"); err != nil {
		t.Fatal(err)
	}
	write("review-loop-check/prices.py", "mine\n")
	write("deployments/plat-872.md", "theirs\n")
	r, err := s.Finish(t.Context(), "turn")
	if err != nil {
		t.Fatal(err)
	}
	all := func(string) bool { return true }
	comparison, err := s.Compare(t.Context(), r.ID, "", all)
	if err != nil || len(comparison.Changes) != 2 {
		t.Fatalf("compare: %v %+v", err, comparison.Changes)
	}
	split := replyAttribution{Mine: []string{}, Others: []string{}}
	for _, change := range comparison.Changes {
		if namedByTurn(texts, change.Path) {
			split.Mine = append(split.Mine, change.Path)
		} else {
			split.Others = append(split.Others, change.Path)
		}
	}
	if len(split.Mine) != 1 || split.Mine[0] != "review-loop-check/prices.py" || len(split.Others) != 1 || split.Others[0] != "deployments/plat-872.md" {
		t.Fatalf("split = %+v", split)
	}
	h = chatFileReview{replyData: map[string]json.RawMessage{r.ID: raw(split.Mine, split.Others)}}
	guard := withoutOtherChats(all, h.otherChatPaths([]string{r.ID}))
	plan, err := s.ApplyUndo(t.Context(), r.ID, guard, guard)
	if err != nil || len(plan.Restore) != 1 || plan.Restore[0].Path != "review-loop-check/prices.py" {
		t.Fatalf("undo plan: %v %+v", err, plan)
	}
	for name, want := range map[string]string{"review-loop-check/prices.py": "old\n", "deployments/plat-872.md": "theirs\n"} {
		got, _ := os.ReadFile(filepath.Join(s.Root, name))
		if string(got) != want {
			t.Fatalf("%s = %q after revert, want %q", name, got, want)
		}
	}
}
