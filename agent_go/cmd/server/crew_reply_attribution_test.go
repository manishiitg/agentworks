package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
)

// Which files are a reply's own is decided from the saved turns (owner, 2 Dec):
// with no other chat's turn running at the same time every changed file is
// this chat's; a file an overlapping turn also changed is kept aside unless
// this turn's edit tool wrote it; a still-running overlap leaves the reply
// pending. A Whole chat once showed 190 files because older replies counted
// everything that changed in the folder.
func TestReplyFileAttributionByTurnOverlap(t *testing.T) {
	s := filesnapshots.Store{Root: t.TempDir(), Private: t.TempDir()}
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(s.Root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tick := func() { time.Sleep(10 * time.Millisecond) }
	begin := func(name string) {
		t.Helper()
		if _, err := s.Begin(t.Context(), name); err != nil {
			t.Fatal(err)
		}
		tick()
	}
	finish := func(name string) string {
		t.Helper()
		tick()
		r, err := s.Finish(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		tick()
		return r.ID
	}
	all := func(string) bool { return true }
	sorted := func(list []string) string {
		list = append([]string{}, list...)
		sort.Strings(list)
		return strings.Join(list, ",")
	}
	for _, name := range []string{"app/prices.py", "app/notes.md", "deployments/ticket.md", "app/alone.py", "app/later.py"} {
		write(name, "old\n")
	}

	// This chat's turn: another chat's turn runs in the middle of it.
	begin("mine")
	write("app/prices.py", "mine\n") // before the other turn started
	begin("theirs")
	write("deployments/ticket.md", "theirs\n") // the other chat's edit
	write("app/notes.md", "mine\n")            // ours, by Edit, while both ran
	theirs := finish("theirs")
	mine := finish("mine")
	a, err := decideReplyFiles(t.Context(), s, mine, nil, all, []string{"app/notes.md"})
	if err != nil {
		t.Fatal(err)
	}
	if sorted(a.Mine) != "app/notes.md,app/prices.py" || sorted(a.Others) != "deployments/ticket.md" || a.Overlaps != 1 || a.Pending {
		t.Fatalf("overlap: %+v", a)
	}
	// The other chat sees the mirror image: notes.md also changed in its window.
	// Without its edit tool's paths it would keep both shared files aside.
	if b, _ := decideReplyFiles(t.Context(), s, theirs, nil, all, nil); len(b.Mine) != 0 || b.OthersCount != 2 {
		t.Fatalf("other chat without edits: %+v", b)
	}
	if b, _ := decideReplyFiles(t.Context(), s, theirs, nil, all, []string{"deployments/ticket.md"}); sorted(b.Mine) != "deployments/ticket.md" || sorted(b.Others) != "app/notes.md" {
		t.Fatalf("other chat: %+v", b)
	}

	// Alone: every changed file is this chat's, no tool calls needed.
	begin("alone")
	write("app/alone.py", "mine\n")
	alone := finish("alone")
	if a, _ := decideReplyFiles(t.Context(), s, alone, nil, all, nil); sorted(a.Mine) != "app/alone.py" || a.OthersCount != 0 || a.Overlaps != 0 {
		t.Fatalf("alone: %+v", a)
	}

	// Another chat's turn still running: pending, nothing counted but edit-tool files.
	begin("running")
	begin("late")
	write("app/later.py", "mine\n")
	late := finish("late")
	a, _ = decideReplyFiles(t.Context(), s, late, nil, all, nil)
	if !a.Pending || len(a.Mine) != 0 || sorted(a.Others) != "app/later.py" {
		t.Fatalf("running overlap: %+v", a)
	}
	// The chat's own replies never count as overlap.
	if a, _ := decideReplyFiles(t.Context(), s, late, map[string]bool{filesnapshots.ID("running"): true}, all, nil); a.Pending || sorted(a.Mine) != "app/later.py" {
		t.Fatalf("own replies: %+v", a)
	}
	running := finish("running")

	// A turn cut off by a restart stays "capturing" forever: it must not keep
	// later replies pending (decided again on every read, 2 Dec).
	write("app/restart.py", "old\n")
	begin("cut-off")
	defer func(was time.Time) { replyServerStarted = was }(replyServerStarted)
	replyServerStarted = time.Now()
	tick()
	begin("after-restart")
	write("app/restart.py", "mine\n")
	afterRestart := finish("after-restart")
	if a, _ := decideReplyFiles(t.Context(), s, afterRestart, nil, all, nil); a.Pending || sorted(a.Mine) != "app/restart.py" || a.stale != 1 {
		t.Fatalf("cut-off turn: %+v", a)
	}

	// On read: a card saved by the old rule (or pending) is decided again; an
	// undecidable reply is never written by Revert. A read whose screen moved
	// on (request cancelled) still decides: the work is shared and kept, not
	// failed (20 replies failed that way, 2 Dec).
	saved, _ := json.Marshal(map[string]any{"attribution": replyAttribution{Mine: []string{"deployments/ticket.md"}, Others: []string{}, Edited: []string{"app/notes.md"}}})
	h := chatFileReview{Replies: []chatSnapshotReference{{ID: mine}, {ID: late}, {ID: running}}, replyData: map[string]json.RawMessage{mine: saved}}
	replyChangedPaths.Clear() // compare again, under the cancelled request
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	decisions := h.replyFileDecisions(gone, s, []string{mine, late, "missing"}, all)
	if got := otherChatPaths(decisions); len(got) != 1 || !got["deployments/ticket.md"] {
		t.Fatalf("read-time others: %v", got)
	}
	if replyWriteGuard(all, decisions["missing"])("app/prices.py") {
		t.Fatal("Revert must not write for a reply it could not decide")
	}
	if guard := replyWriteGuard(all, decisions[mine]); guard("deployments/ticket.md") || !guard("app/prices.py") {
		t.Fatal("Revert guard must keep only this chat's files")
	}
}

// Only an edit tool's own file argument (or apply_patch's files) is exact.
func TestReplyEditedPaths(t *testing.T) {
	root := "/work/project"
	cases := []struct {
		tool, args string
		want       string
	}{
		{"Edit", `{"file_path":"/work/project/app/prices.py","old_string":"a","new_string":"b"}`, "app/prices.py"},
		{"Write", `{"file_path":"/elsewhere/x.md","content":"x"}`, ""},
		{"Bash", `{"command":"echo hi > /work/project/app/prices.py"}`, ""},
		{"apply_patch", `{"input":"*** Begin Patch\n*** Update File: app/a.go\n@@\n*** Add File: app/b.go\n*** End Patch"}`, "app/a.go,app/b.go"},
	}
	for _, c := range cases {
		if got := strings.Join(editedPaths(c.tool, c.args, root), ","); got != c.want {
			t.Errorf("%s: got %q, want %q", c.tool, got, c.want)
		}
	}
}
