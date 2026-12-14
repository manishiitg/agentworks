package crewroot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Showcase, 5 Nov: a Team member's turn in a Mac Crew's relay copy ran as the owner's slot, whose launcher made each
// missing write grant as an empty file, so db/, assets/… showed in Files as files that could not be opened. The
// source-locked Crew's runtime folders are folders before they are granted, and a left-over empty file becomes one.
func TestSourceLockedCrewGrantsRuntimeFoldersAsFolders(t *testing.T) {
	base := t.TempDir()
	docs := filepath.Join(base, "docs")
	state := filepath.Join(base, "state")
	root := filepath.Join(docs, "Crew", "example")
	for _, dir := range []string{root, filepath.Join(state, "ownership")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	if docs, err = filepath.EvalSymlinks(docs); err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(docs, "Crew", "example")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	raw, _ := json.Marshal(map[string]any{"projects": map[string]Record{"work/example": {Product: "work", Folder: "example", Owner: "owner", ID: "stable-id"}}})
	if err = os.WriteFile(filepath.Join(state, "ownership", "projects.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = EnsurePrivateRoot(docs, "stable-id", root); err != nil {
		t.Fatal(err)
	}
	// The relay copy of a Crew edited on its owner's Mac.
	if err = WriteSync("stable-id", SyncBinding{Side: "server", Editing: "local", Mode: "relay", PairID: "pair", PeerProjectID: "mac-project"}); err != nil {
		t.Fatal(err)
	}
	// What the slot launcher left on Showcase.
	if err = os.WriteFile(filepath.Join(root, "assets"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A turn's write grant names the Crew by its virtual root, as the server's turn setup does.
	if grants := SyncWriteGrants(docs, []string{"Crew/example/"}); len(grants) != len(SyncRuntimeDirectories) {
		t.Fatalf("source-locked grants: %v", grants)
	}
	for _, runtime := range SyncRuntimeDirectories {
		if info, err := os.Lstat(filepath.Join(root, runtime)); err != nil || !info.IsDir() {
			t.Fatalf("runtime grant %s is not a folder: %v", runtime, err)
		}
	}
	// Showcase, 6 Nov: a member saving their own copy through Files got 409 "moving online". Team sync owns
	// team-copies/, so the Mac editing lock leaves it writable; the rest of the Crew folder stays locked.
	if err = os.MkdirAll(filepath.Join(root, TeamCopiesFolder, "member"), 0o700); err != nil {
		t.Fatal(err)
	}
	for virtual, allowed := range map[string]bool{"Crew/example/" + TeamCopiesFolder + "/member/merge.txt": true, "Crew/example/uploads/screenshot.png": true, "Crew/example/notes.md": false} {
		physical, found, err := Resolve(docs, virtual)
		if err != nil || !found {
			t.Fatalf("resolve %s: %v %v", virtual, found, err)
		}
		if err = CheckSyncWrite(docs, physical); (err == nil) != allowed {
			t.Fatalf("write %s while the Mac edits: %v", virtual, err)
		}
	}
	if grants := SyncWriteGrants(docs, []string{"Crew/example/" + TeamCopiesFolder + "/member/"}); len(grants) != 1 {
		t.Fatalf("member copy grant dropped: %v", grants)
	}
}

// PLAT-856-509: a member's copy folder is named by the path-safe form of their id (team-copies/<sanitized id>), but
// the listing matched the raw id, so a member whose id is not path-safe could not see their own copy.
func TestTeamCopyHiddenUsesThePathSafeMemberFolder(t *testing.T) {
	own := "Crew/Example/team-copies/default/notes.md" // the folder of the id "first.last" (not path-safe)
	if TeamCopyHidden(own, "Crew/Example/team-copies/default", "first.last") {
		t.Fatal("a member's own copy is hidden from them")
	}
	if !TeamCopyHidden("Crew/Example/team-copies/other/notes.md", "Crew/Example/team-copies/other", "first.last") {
		t.Fatal("another member's copy is listed")
	}
}

func TestReadSyncCacheRefreshesOnWriteAndRemove(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	const id = "cache-sync-crew"

	if got, err := ReadSync(id); err != nil || got != nil {
		t.Fatalf("missing sync read: got=%+v err=%v", got, err)
	}
	// #8001: every write tells the server, which wakes crew-sync readers instead of their 5 s polling.
	var written []string
	OnSyncWritten = func(project string) { written = append(written, project) }
	t.Cleanup(func() { OnSyncWritten = nil })
	if err := WriteSync(id, SyncBinding{PairID: "pair-1", PeerProjectID: "peer-1", Side: "local", Editing: "local"}); err != nil {
		t.Fatal(err)
	}
	if len(written) != 1 || written[0] != id {
		t.Fatalf("OnSyncWritten calls = %v, want [%s]", written, id)
	}
	first, err := ReadSync(id)
	if err != nil || first == nil || first.PairID != "pair-1" {
		t.Fatalf("first ReadSync: got=%+v err=%v", first, err)
	}
	// Mutating the returned copy must not poison the cache.
	first.PairID = "mutated"
	second, err := ReadSync(id)
	if err != nil || second == nil || second.PairID != "pair-1" {
		t.Fatalf("cached ReadSync poisoned by caller mutation: got=%+v err=%v", second, err)
	}
	if err := WriteSync(id, SyncBinding{PairID: "pair-2", PeerProjectID: "peer-2", Side: "local", Editing: "server"}); err != nil {
		t.Fatal(err)
	}
	third, err := ReadSync(id)
	if err != nil || third == nil || third.PairID != "pair-2" || third.Editing != "server" {
		t.Fatalf("updated ReadSync: got=%+v err=%v", third, err)
	}
	p, err := syncPath(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if afterRemove, err := ReadSync(id); err != nil || afterRemove != nil {
		t.Fatalf("ReadSync after remove: got=%+v err=%v", afterRemove, err)
	}
}
