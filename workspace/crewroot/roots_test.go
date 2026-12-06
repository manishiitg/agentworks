package crewroot

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// PLAT-856-145: selecting a folder must neither shadow its files with managed
// state nor let a file tool escape it or remove the selected root. PLAT-746-924:
// records and the database live in its .agentworks; only chats stay private.
func TestBoundCrewPreservesProjectAndConfinesIssuedPaths(t *testing.T) {
	base := t.TempDir()
	docs := filepath.Join(base, "docs")
	project := filepath.Join(base, "project")
	state := filepath.Join(base, "state")
	for _, dir := range []string{filepath.Join(docs, "Crew", "example"), filepath.Join(project, ".agentworks"), filepath.Join(state, "ownership")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// macOS temp paths can have a canonical /private prefix.
	var err error
	docs, err = filepath.EvalSymlinks(docs)
	if err != nil {
		t.Fatal(err)
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	raw, _ := json.Marshal(map[string]any{"projects": map[string]Record{"work/example": {Product: "work", Folder: "example", Owner: "owner", ID: "stable-id", LocalRoot: project}}})
	if err := os.WriteFile(filepath.Join(state, "ownership", "projects.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "product.json"} {
		if err := os.WriteFile(filepath.Join(project, name), []byte("person's original file"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	private, err := EnsurePrivateRoot(docs, "stable-id", filepath.Join(docs, "Crew", "example"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"Crew/example/_files":                         project,
		"Crew/example/_files/product.json":            filepath.Join(project, "product.json"),
		"Crew/example/product.json":                   filepath.Join(project, ".agentworks", "settings", "product.json"),
		"Crew/example/runs/run-1/log.txt":             filepath.Join(project, ".agentworks", "runs", "run-1", "log.txt"),
		"Crew/example/builder/conversation/chat.json": filepath.Join(private, "builder", "conversation", "chat.json"),
		"Crew/example/skills/research/SKILL.md":       filepath.Join(project, ".agentworks", "skills", "research", "SKILL.md"),
		"Crew/example/db/db.sqlite":                   filepath.Join(project, ".agentworks", "db", "db.sqlite"),
	}
	for virtual, want := range cases {
		got, bound, err := Resolve(docs, virtual)
		if err != nil || !bound || got != want {
			t.Fatalf("%s: %q bound=%v err=%v", virtual, got, bound, err)
		}
		// PLAT-856-422: listings reverse physical paths before resolving them again.
		reversed, _, found, reverseErr := Reverse(docs, want)
		if reverseErr != nil || !found || reversed != virtual {
			t.Fatalf("reverse %s: %q %v", want, reversed, reverseErr)
		}
	}
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, "escape")); err != nil {
		t.Fatal(err)
	}
	// Records are reached by their own names, never through settings/ (they change only through their tools).
	for _, virtual := range []string{"Crew/example/_files/../outside", "Crew/example/_files/escape/secret.txt", "Crew/example/_files/.agentworks/db/db.sqlite", "Crew/example/settings/schedules.json", "Crew/example/Settings"} {
		if _, _, err := Resolve(docs, virtual); err == nil {
			t.Fatalf("accepted escape %s", virtual)
		}
	}
	if _, bound, err := Resolve(docs, filepath.Join(project, "AGENTS.md")); bound || err != nil {
		t.Fatal("absolute input became an issued Crew path")
	}
	for _, root := range []string{project, filepath.Join(project, ".agentworks"), filepath.Join(docs, "Crew", "example")} {
		if err := CheckRootMutation(docs, root); err == nil {
			t.Fatalf("root mutation allowed: %s", root)
		}
	}
	if err := CheckRootMutation(docs, filepath.Join(project, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "product.json"} {
		data, err := os.ReadFile(filepath.Join(project, name))
		if err != nil || string(data) != "person's original file" {
			t.Fatalf("original file changed: %s", name)
		}
	}
	for _, virtual := range []string{"crew/example/_files", "CREW/example/workflow.json", "Crew/EXAMPLE/_files", "Crew/example/_FILES/a"} {
		if _, _, err := Resolve(docs, virtual); err == nil {
			t.Fatalf("case alias admitted: %s", virtual)
		}
	}
	for _, root := range []string{project, filepath.Join(project, ".agentworks"), filepath.Join(docs, "Crew", "example")} {
		if err := CheckRootMutation(docs, strings.ToUpper(root)); err == nil {
			t.Fatalf("case-alias root deletion admitted: %s", root)
		}
	}
	if err := os.RemoveAll(filepath.Join(project, ".agentworks")); err != nil {
		t.Fatal(err)
	}
	if _, bound, err := LookupForRemoval(docs, "Crew/example"); err != nil || !bound {
		t.Fatalf("partial removal cannot retry: %v", err)
	}
	if _, _, err := Lookup(docs, "Crew/example"); err == nil {
		t.Fatal("missing resource root granted access")
	}
	// #4105: a deleted Crew still in the registry reads as "file does not exist", not a server error.
	if _, _, err := Resolve(docs, "Crew/example/product.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing Crew folder: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".agentworks")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LookupForRemoval(docs, "Crew/example"); err == nil {
		t.Fatal("removal accepted replacement symlink")
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if _, bound, err := Resolve(docs, "Crew/example/_files"); !bound || err == nil {
		t.Fatal("hosted mode admitted local binding")
	}
}

// #3147: every path lookup calls EnsureAutomation. A repeated no-op chmod moved
// settings/'s ctime, which made the server forget absent schedule, function and
// webhook files every few seconds for every Crew without them.
func TestEnsureAutomationLeavesSettingsFolderUnchanged(t *testing.T) {
	r := Roots{Automation: filepath.Join(t.TempDir(), AutomationFolder)}
	if err := r.EnsureAutomation(); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(r.Automation, SettingsFolder)
	before, err := os.Stat(settings)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := r.EnsureAutomation(); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(settings)
	if err != nil {
		t.Fatal(err)
	}
	change := func(info os.FileInfo) any {
		v := reflect.ValueOf(info.Sys()).Elem()
		for _, name := range []string{"Ctim", "Ctimespec"} {
			if f := v.FieldByName(name); f.IsValid() {
				return f.Interface()
			}
		}
		t.Skip("no change time on this platform")
		return nil
	}
	if change(before) != change(after) {
		t.Fatalf("settings folder changed on a repeated lookup: %v -> %v", change(before), change(after))
	}
	if got := after.Mode() & (os.ModePerm | os.ModeSetgid); got != 0o750|os.ModeSetgid {
		t.Fatalf("settings mode = %v", got)
	}
}

// #5868: per-request Resolver hoisting must reuse root checks within a single
// request, avoid provisioning on read-only lookups, stay race-free across
// concurrent goroutines, and still reject every symlink escape and root swap.
func TestResolverHoistRejectsSymlinkSwapsAndConfinesFinalPath(t *testing.T) {
	base := t.TempDir()
	docs := filepath.Join(base, "docs")
	project := filepath.Join(base, "project")
	state := filepath.Join(base, "state")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{
		filepath.Join(docs, "Crew", "example"),
		filepath.Join(project, ".agentworks", "settings"),
		filepath.Join(state, "ownership"),
		outside,
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	docs, err = filepath.EvalSymlinks(docs)
	if err != nil {
		t.Fatal(err)
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	outside, err = filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	raw, _ := json.Marshal(map[string]any{"projects": map[string]Record{
		"work/example": {Product: "work", Folder: "example", Owner: "owner", ID: "hoist-id", LocalRoot: project},
	}})
	if err := os.WriteFile(filepath.Join(state, "ownership", "projects.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".agentworks", "settings", "product.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".agentworks", "settings", "workflow.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "notes.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Read-only hoisted resolver must reuse roots/unchanged checks without
	// provisioning .agentworks/.gitignore or private dirs.
	before := SnapshotMetrics()
	reqCtx := WithReadResolver(context.Background(), docs)
	q1, hoisted1, err := ReadResolverForContext(reqCtx, docs)
	if err != nil || !hoisted1 {
		t.Fatalf("first ReadResolverForContext: hoisted=%v err=%v", hoisted1, err)
	}
	q2, hoisted2, err := ReadResolverForContext(reqCtx, docs)
	if err != nil || !hoisted2 || q1 != q2 {
		t.Fatalf("second ReadResolverForContext did not reuse same Resolver: hoisted=%v same=%v err=%v", hoisted2, q1 == q2, err)
	}
	for _, virtual := range []string{"Crew/example/product.json", "Crew/example/workflow.json", "Crew/example/_files/notes.txt"} {
		if _, bound, rerr := q1.Resolve(virtual); rerr != nil || !bound {
			t.Fatalf("Resolve(%q): bound=%v err=%v", virtual, bound, rerr)
		}
	}
	if _, statErr := os.Stat(filepath.Join(project, ".agentworks", ".gitignore")); !os.IsNotExist(statErr) {
		t.Fatalf("read-only Resolver provisioned .gitignore: err=%v", statErr)
	}
	after := SnapshotMetrics()
	if after.RootsReused <= before.RootsReused || after.UnchangedReused <= before.UnchangedReused {
		t.Fatalf("expected root and unchanged reuse: before=%+v after=%+v", before, after)
	}
	if after.ReadOnlyResolves-before.ReadOnlyResolves < 3 {
		t.Fatalf("expected read-only resolve count >= 3: before=%+v after=%+v", before, after)
	}

	// 2. WithoutReadResolver and mismatched docs dir must never reuse reqCtx's Resolver.
	detachedQ, detachedHoisted, err := ReadResolverForContext(WithoutReadResolver(reqCtx), docs)
	if err != nil || detachedHoisted || detachedQ == q1 {
		t.Fatalf("WithoutReadResolver reused Resolver: hoisted=%v same=%v err=%v", detachedHoisted, detachedQ == q1, err)
	}
	otherQ, otherHoisted, err := ReadResolverForContext(reqCtx, outside)
	if err != nil || otherHoisted || otherQ == q1 {
		t.Fatalf("mismatched docs reused Resolver: hoisted=%v same=%v err=%v", otherHoisted, otherQ == q1, err)
	}

	// 3. Mid-request symlink planted on a file/subdir MUST still be rejected by the
	// same reused Resolver (per-file containment check on final path).
	if err := os.Symlink(outside, filepath.Join(project, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, _, rerr := q1.Resolve("Crew/example/_files/escape/secret.txt"); rerr == nil {
		t.Fatal("same-request Resolver admitted planted outside symlink")
	}
	// Symlink inside _files pointing into .agentworks must also be rejected.
	if err := os.Symlink(filepath.Join(project, ".agentworks"), filepath.Join(project, "sneaky")); err != nil {
		t.Fatal(err)
	}
	if _, _, rerr := q1.Resolve("Crew/example/_files/sneaky/settings/product.json"); rerr == nil {
		t.Fatal("same-request Resolver admitted symlink from _files into .agentworks")
	}

	// 4. Concurrent goroutines sharing one request-scoped Resolver must be race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, virtual := range []string{"Crew/example/product.json", "Crew/example/workflow.json", "Crew/example/_files/notes.txt"} {
				if p, bound, rerr := q1.Resolve(virtual); rerr != nil || !bound || p == "" {
					t.Errorf("concurrent Resolve(%q): p=%q bound=%v err=%v", virtual, p, bound, rerr)
				}
			}
			if _, _, _, rerr := q1.Reverse(filepath.Join(project, "notes.txt")); rerr != nil {
				t.Errorf("concurrent Reverse: %v", rerr)
			}
		}()
	}
	wg.Wait()

	// 5. Replacing .agentworks/settings with a symlink to outside MUST be rejected
	// on the next request by BOTH NewReadResolver and full NewResolver (EnsureAutomation
	// must never bypass checkUnchanged on SettingsDir).
	if err := os.RemoveAll(filepath.Join(project, ".agentworks", "settings")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".agentworks", "settings")); err != nil {
		t.Fatal(err)
	}
	nextReqCtx := WithReadResolver(context.Background(), docs)
	nextQ, _, err := ReadResolverForContext(nextReqCtx, docs)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, rerr := nextQ.Resolve("Crew/example/product.json"); rerr == nil {
		t.Fatal("next-request read Resolver admitted swapped settings symlink")
	}
	if _, _, rerr := Resolve(docs, "Crew/example/product.json"); rerr == nil {
		t.Fatal("full Resolve admitted swapped settings symlink")
	}

	// 6. Replacing .agentworks itself with a symlink MUST be rejected on the next request.
	if err := os.RemoveAll(filepath.Join(project, ".agentworks")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".agentworks")); err != nil {
		t.Fatal(err)
	}
	nextReqCtx2 := WithReadResolver(context.Background(), docs)
	nextQ2, _, err := ReadResolverForContext(nextReqCtx2, docs)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, rerr := nextQ2.Resolve("Crew/example/product.json"); rerr == nil {
		t.Fatal("next-request read Resolver admitted swapped .agentworks symlink")
	}
}
