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
	// later replies pending (decided again on every read, 2 Dec), and a reply
	// that ran beside it before the restart must not claim its files (another
	// chat's worktree was credited to a chat after a restart, 3 Dec).
	write("app/restart.py", "old\n")
	begin("cut-off")
	begin("before-restart")
	write("app/theirs.py", "theirs\n")
	beforeRestart := finish("before-restart")
	defer func(was time.Time) { replyServerStarted = was }(replyServerStarted)
	tick()
	replyServerStarted = time.Now()
	tick()
	if a, _ := decideReplyFiles(t.Context(), s, beforeRestart, nil, all, nil); a.Pending || len(a.Mine) != 0 || sorted(a.Others) != "app/theirs.py" || a.stale != 1 {
		t.Fatalf("beside a cut-off turn: %+v", a)
	}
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
		// AGY native edit_file / write_file pass capitalized "Path" (#5821).
		{"edit_file", `{"Path":"/work/project/app/main.go","Target":"old","Replacement":"new"}`, "app/main.go"},
		{"write_file", `{"Path":"/work/project/app/new.go","Content":"package app\n"}`, "app/new.go"},
		// AGY over ACP reports tool title "File <path>" for both reads and edits (#5821).
		{"File app/main.go", `{"Path":"/work/project/app/main.go","Target":"old","Replacement":"new"}`, "app/main.go"},
		{"File app/edits.go", `{"Path":"/work/project/app/edits.go","Edits":[{"Target":"a","Replacement":"b"}]}`, "app/edits.go"},
		{"File app/new.go", `{"Path":"/work/project/app/new.go","Content":"package app\n"}`, "app/new.go"},
		// ACP read_file uses the same "File <path>" title without write/edit payload keys and must not match.
		{"File app/readonly.go", `{"Path":"/work/project/app/readonly.go","StartLine":1,"EndLine":80}`, ""},
		// ACP title path fallback when write args omit Path; never fall back when Path explicitly pointed outside storeRoot.
		{"File app/fallback.go", `{"Edits":[{"Target":"a","Replacement":"b"}]}`, "app/fallback.go"},
		{"File app/outside.go", `{"Path":"/elsewhere/outside.go","Content":"x"}`, ""},
		{"replace_file_content", `{"TargetFile":"/work/project/app/ui.tsx","ReplacementContent":"x"}`, "app/ui.tsx"},
	}
	for _, c := range cases {
		if got := strings.Join(editedPaths(c.tool, c.args, root), ","); got != c.want {
			t.Errorf("%s: got %q, want %q", c.tool, got, c.want)
		}
	}
}

func TestReplyAttributionPersistsSettledDecisionsAcrossRestart(t *testing.T) {
	root := t.TempDir()
	priv := t.TempDir()
	s := filesnapshots.Store{Root: root, Private: priv}
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	begin := func(exec string) {
		t.Helper()
		if _, err := s.Begin(t.Context(), exec); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	finish := func(exec string) string {
		t.Helper()
		time.Sleep(10 * time.Millisecond)
		rec, err := s.Finish(t.Context(), exec)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		return rec.ID
	}

	write("app/a.txt", "v0\n")
	write("app/b.txt", "v0\n")
	write("app/c.txt", "v0\n")

	begin("settled-1")
	write("app/a.txt", "v1\n")
	id1 := finish("settled-1")
	time.Sleep(25 * time.Millisecond)

	begin("settled-2")
	write("app/b.txt", "v1\n")
	id2 := finish("settled-2")
	time.Sleep(25 * time.Millisecond)

	// Overlapping active turn keeps idPending unsettled (Pending=true) so it must not be persisted.
	begin("still-running")
	time.Sleep(25 * time.Millisecond)
	begin("pending-turn")
	write("app/c.txt", "v1\n")
	idPending := finish("pending-turn")

	replyDecisions.Clear()
	replyChangedPaths.Clear()
	replyAttributionDiskStores.Clear()

	first := decideReplies(t.Context(), s, []string{id1, id2, idPending}, map[string]bool{id1: true, id2: true, idPending: true}, map[string]replyAttribution{})
	if first[id1].Pending || strings.Join(first[id1].Mine, ",") != "app/a.txt" {
		t.Fatalf("first[id1] = %+v, want settled [app/a.txt]", first[id1])
	}
	if first[id2].Pending || strings.Join(first[id2].Mine, ",") != "app/b.txt" {
		t.Fatalf("first[id2] = %+v, want settled [app/b.txt]", first[id2])
	}
	if !first[idPending].Pending {
		t.Fatalf("first[idPending] = %+v, want Pending=true", first[idPending])
	}

	cachePath := filepath.Join(priv, replyAttributionDiskCacheFile)
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("expected persisted attribution cache at %s: %v", cachePath, err)
	}
	var disk replyAttributionDiskFile
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("unmarshal attribution cache: %v", err)
	}
	if _, ok := disk.Decisions[id1]; !ok {
		t.Fatalf("expected settled %s in disk cache", id1)
	}
	if _, ok := disk.Decisions[id2]; !ok {
		t.Fatalf("expected settled %s in disk cache", id2)
	}
	if _, ok := disk.Decisions[idPending]; ok {
		t.Fatalf("pending reply %s must not be persisted in disk cache", idPending)
	}

	// Simulate server restart: clear all in-memory maps and verify settled replies reload with zero git compares.
	replyDecisions.Clear()
	replyChangedPaths.Clear()
	replyAttributionDiskStores.Clear()

	second := decideReplies(t.Context(), s, []string{id1, id2}, map[string]bool{id1: true, id2: true}, map[string]replyAttribution{})
	if second[id1].compares != 0 || second[id2].compares != 0 {
		t.Fatalf("expected zero git compares after disk reload, got id1=%d id2=%d", second[id1].compares, second[id2].compares)
	}
	if strings.Join(second[id1].Mine, ",") != "app/a.txt" || strings.Join(second[id2].Mine, ",") != "app/b.txt" {
		t.Fatalf("reloaded decisions mismatch: id1=%+v id2=%+v", second[id1], second[id2])
	}

	// Changing saved Edited paths must bypass the persisted decision instead of returning a mismatched cache entry.
	replyDecisions.Clear()
	if _, ok := loadPersistedReplyDecision(s, id1, []string{"app/different.txt"}); ok {
		t.Fatal("loadPersistedReplyDecision must reject mismatched Edited paths")
	}
}

func TestReplyAttributionDiskCacheEvictsOldestAtCap(t *testing.T) {
	prevMax := replyAttributionDiskMaxItems
	replyAttributionDiskMaxItems = 2
	t.Cleanup(func() { replyAttributionDiskMaxItems = prevMax })

	priv := t.TempDir()
	s := filesnapshots.Store{Root: t.TempDir(), Private: priv}

	// Seed a legacy full cache file (no order arrays), matching production files wedged at cap (#7604).
	legacy := replyAttributionDiskFile{
		Rule: replyAttributionRule,
		Decisions: map[string]replyAttribution{
			"old-1": {Mine: []string{"a.txt"}, Rule: replyAttributionRule},
			"old-2": {Mine: []string{"b.txt"}, Rule: replyAttributionRule},
		},
		ChangedPaths: map[string][]string{
			"old-1": {"a.txt"},
			"old-2": {"b.txt"},
		},
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(priv, replyAttributionDiskCacheFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	replyAttributionDiskStores.Clear()

	recordPersistedReplyDecision(s, "new-3", replyAttribution{Mine: []string{"c.txt"}, Rule: replyAttributionRule})
	recordPersistedChangedPaths(s, "new-3", map[string]bool{"c.txt": true})
	evicted := flushPersistedReplyAttributionCache(s)
	if evicted != 2 {
		t.Fatalf("evicted = %d, want 2 (1 decision + 1 changed_paths)", evicted)
	}

	// Simulate restart: clear in-memory store and verify new-3 reloads while old-1 was evicted.
	replyAttributionDiskStores.Clear()
	gotDec, ok := loadPersistedReplyDecision(s, "new-3", nil)
	if !ok || strings.Join(gotDec.Mine, ",") != "c.txt" {
		t.Fatalf("expected new-3 decision persisted after eviction, got ok=%t dec=%+v", ok, gotDec)
	}
	if _, ok := loadPersistedReplyDecision(s, "old-1", nil); ok {
		t.Fatal("expected oldest decision old-1 to be evicted at cap")
	}
	gotPaths, ok := loadPersistedChangedPaths(s, "new-3")
	if !ok || !gotPaths["c.txt"] {
		t.Fatalf("expected new-3 changed_paths persisted after eviction, got ok=%t paths=%+v", ok, gotPaths)
	}
	if _, ok := loadPersistedChangedPaths(s, "old-1"); ok {
		t.Fatal("expected oldest changed_paths old-1 to be evicted at cap")
	}
}

func TestAbandonedCapturingTurnDoesNotKeepReplyPending(t *testing.T) {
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
	write("app/base.txt", "base\n")
	if _, err := s.BeginGitTurn(t.Context(), "failed-turn"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginGitTurn(t.Context(), "good-turn"); err != nil {
		t.Fatal(err)
	}
	write("app/good.txt", "good\n")
	goodRec, err := s.FinishGitTurn(t.Context(), "good-turn")
	if err != nil {
		t.Fatal(err)
	}

	// Before Abandon, the still-capturing turn keeps good-turn pending.
	replyDecisions.Clear()
	replyChangedPaths.Clear()
	replyAttributionDiskStores.Clear()
	before := decideReplies(t.Context(), s, []string{goodRec.ID}, map[string]bool{goodRec.ID: true}, map[string]replyAttribution{})
	if !before[goodRec.ID].Pending {
		t.Fatalf("expected Pending=true while overlapping turn is capturing, got %+v", before[goodRec.ID])
	}

	// Once finishCrewTurnSnapshot abandons the failed turn, good-turn settles immediately.
	s.Abandon("failed-turn")
	replyDecisions.Clear()
	replyChangedPaths.Clear()
	replyAttributionDiskStores.Clear()
	after := decideReplies(t.Context(), s, []string{goodRec.ID}, map[string]bool{goodRec.ID: true}, map[string]replyAttribution{})
	if after[goodRec.ID].Pending {
		t.Fatalf("expected Pending=false after abandoning failed capturing turn, got %+v", after[goodRec.ID])
	}
}
