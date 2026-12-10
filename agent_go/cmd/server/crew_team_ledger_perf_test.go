package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewsync"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// #6917: SQL aggregate in readCrewTeamLedgerSummary must match crewTeamFolder.holds
// across private paths, setup paths, prefix boundaries (e.g. team-other/ vs team0/),
// deleted rows (hash NULL), multi-folder selections, and unshared folders.
func TestCrewTeamLedgerSummarySQLMatchesFolderHolds(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	folder := crewTeamFolder{ID: "f1", Folders: []string{"team", "docs/shared"}}
	if err := writeCrewTeam(crewTeam{ProjectID: "sql-summary", OwnerID: "owner", On: true, Folder: folder}); err != nil {
		t.Fatal(err)
	}
	mkFile := func(size int64) *crewsync.File {
		return &crewsync.File{Hash: crewTransferDigest("h"), Size: size}
	}
	versions := map[string]crewTeamVersion{
		"MEMORY.md":                      {File: mkFile(100), Revision: 1},
		"PROJECT_INSTRUCTIONS.md":        {File: mkFile(200), Revision: 1},
		"memory":                         {File: mkFile(300), Revision: 1},
		"memory/note.md":                 {File: mkFile(400), Revision: 1},
		"memory0/allowed-if-folder.md":   {File: mkFile(500), Revision: 1},
		crewroot.TeamCopiesFolder:        {File: mkFile(600), Revision: 1},
		crewroot.TeamCopiesFolder + "/a": {File: mkFile(700), Revision: 1},
		crewTeamSetupFile:                {File: mkFile(11), Revision: 1},
		crewTeamInstructionsFile:         {File: mkFile(13), Revision: 1},
		crewTeamDigestInstructionsFile:   {File: mkFile(17), Revision: 1},
		crewTeamDigestsDir + "/2026.md":  {File: mkFile(19), Revision: 1},
		"skills/my-skill/SKILL.md":       {File: mkFile(23), Revision: 1},
		"skills0/not-a-skill.md":         {File: mkFile(29), Revision: 1},
		"team":                           {File: mkFile(31), Revision: 1},
		"team/a.md":                      {File: mkFile(37), Revision: 1},
		"team/sub/b.md":                  {File: mkFile(41), Revision: 1},
		"team/deleted.md":                {File: nil, Revision: 2},
		"team-other/c.md":                {File: mkFile(43), Revision: 1},
		"team0/d.md":                     {File: mkFile(47), Revision: 1},
		"docs/shared/spec.md":            {File: mkFile(53), Revision: 1},
		"docs/shared-other/nope.md":      {File: mkFile(59), Revision: 1},
		"private/secret.txt":             {File: mkFile(61), Revision: 1},
	}
	dir, err := crewTeamDir("sql-summary")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := wf.LockWorkspace(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	err = saveCrewTeamFileState("sql-summary", crewTeamFileState{
		Revision: 2,
		Versions: versions,
		Events:   []crewTeamEvent{{Path: "team/a.md", Kind: "write", Revision: 2, Actor: "owner", At: "2026-12-10T00:00:00Z"}},
		Clashes:  []crewTeamClash{{Path: "team/a.md", WinningRevision: 2, LosingRevision: 1, Resolved: false}},
	})
	unlock()
	if err != nil {
		t.Fatal(err)
	}

	var wantFiles int
	var wantBytes int64
	for p, v := range versions {
		if v.File != nil && folder.holds(p) {
			wantFiles++
			wantBytes += v.File.Size
		}
	}

	got, err := readCrewTeamLedgerSummary("sql-summary", folder, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.files != wantFiles || got.bytes != wantBytes {
		t.Fatalf("SQL summary mismatch: got files=%d bytes=%d, want files=%d bytes=%d", got.files, got.bytes, wantFiles, wantBytes)
	}
	if got.last.Path != "team/a.md" || len(got.clashes) != 1 || got.clashes[0] != "team/a.md" {
		t.Fatalf("unexpected last/clashes: %+v", got)
	}

	// Unshared folder returns zero files/bytes without error.
	empty, err := readCrewTeamLedgerSummary("sql-summary", crewTeamFolder{ID: "f1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if empty.files != 0 || empty.bytes != 0 {
		t.Fatalf("unshared folder expected 0/0, got %+v", empty)
	}
}

// #6917: viewLedger must populate ServerData without opening or creating team.sqlite.
func TestCrewTeamViewLedgerSkipsSQLiteOpen(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	team := crewTeam{
		ProjectID: "view-no-sqlite",
		OwnerID:   "owner",
		On:        true,
		Folder:    crewTeamFolder{ID: "f1", Folders: []string{"team"}},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	dir, err := crewTeamDir("view-no-sqlite")
	if err != nil {
		t.Fatal(err)
	}
	view := team.view("owner")
	if view.ServerData == nil || view.ServerData.Kind != "team_folder" || view.ServerData.Name != "team/" || view.ServerData.TeamProjectID != "view-no-sqlite" {
		t.Fatalf("unexpected ServerData: %+v", view.ServerData)
	}
	if _, err := os.Stat(filepath.Join(dir, "team.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("view() should not create/open team.sqlite, stat err=%v", err)
	}
}

// #6917: read-only ledger open skips unnecessary chmod/O_CREATE when modes are
// already 0700/0600, repairs drifted permissions, and still rejects symlinks.
func TestCrewTeamLedgerReadOnlyOpenPreservesSecurityInvariants(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	if err := writeCrewTeam(crewTeam{ProjectID: "ro-open", OwnerID: "owner", On: true, Folder: crewTeamFolder{ID: "f1", Folders: []string{"team"}}}); err != nil {
		t.Fatal(err)
	}
	l, err := openCrewTeamLedger("ro-open", false)
	if err != nil {
		t.Fatal(err)
	}
	l.db.Close()

	dir, _ := crewTeamDir("ro-open")
	dbPath := filepath.Join(dir, "team.sqlite")

	// Steady read-only open succeeds with existing 0700/0600 modes.
	ro, err := openCrewTeamLedgerReadOnly("ro-open", false)
	if err != nil {
		t.Fatal(err)
	}
	ro.db.Close()

	// Drifted file mode (0644) is repaired back to 0600 even on read-only open.
	if err := os.Chmod(dbPath, 0644); err != nil {
		t.Fatal(err)
	}
	ro, err = openCrewTeamLedgerReadOnly("ro-open", false)
	if err != nil {
		t.Fatal(err)
	}
	ro.db.Close()
	if info, err := os.Stat(dbPath); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected db mode 0600 after repair, got %v err=%v", info.Mode().Perm(), err)
	}

	// Non-private dir mode (0755) is refused by EnsurePrivateDirectory on read-only open.
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := openCrewTeamLedgerReadOnly("ro-open", false); err == nil {
		t.Fatal("expected non-private 0755 ledger dir to be refused")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}

	// Symlink at team.sqlite is still refused on read-only open.
	target := filepath.Join(t.TempDir(), "other.sqlite")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dbPath); err != nil {
		t.Fatal(err)
	}
	if _, err := openCrewTeamLedgerReadOnly("ro-open", false); err == nil {
		t.Fatal("expected symlink team.sqlite to be refused")
	}
}

// #6917: syncCrewTeamRound reuses the fresh crewTeam prefetched by startCrewTeamSync
// and skips the inner mount re-fetch GET when /sync/changes returns 0 files.
func TestSyncCrewTeamRoundSkipsRedundantTeamGetsWhenIdle(t *testing.T) {
	root := t.TempDir()
	syncDir := t.TempDir()
	teamDir := filepath.Join(root, "team")
	if err := os.MkdirAll(teamDir, 0755); err != nil {
		t.Fatal(err)
	}

	var teamGets atomic.Int32
	var lastCaller atomic.Value
	var returnFiles atomic.Bool
	teamPayload := crewTeam{
		ProjectID:    "proj-1",
		OwnerID:      "owner-1",
		On:           true,
		FolderAccess: true,
		Folder: crewTeamFolder{
			ID:      "folder-1",
			Folders: []string{"team"},
			Paths:   []crewTeamSharedPath{{ID: "p1", Path: "team"}},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/crew-teams/proj-1":
			teamGets.Add(1)
			lastCaller.Store(r.Header.Get(crewTeamCallerHeader))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(teamPayload)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/crew-teams/proj-1/sync/changes"):
			w.Header().Set("Content-Type", "application/json")
			reply := crewTeamChangesReply{Through: 1}
			if returnFiles.Load() {
				reply.Files = []crewTeamRemoteFile{{Path: "team/hello.txt", Version: nil}}
			}
			_ = json.NewEncoder(w).Encode(reply)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	conn := desktopConnection{
		ID:     "conn-1",
		Server: srv.URL,
		User:   UserInfo{ID: "member-1"},
	}
	b := crewTeamLocal{
		FolderID:   "folder-1",
		Connection: "conn-1",
		Project:    "proj-1",
		RemoteUser: "member-1",
		Client:     "client-1",
		Root:       root,
		Downloaded: true,
		Mounted:    true,
		Mounts:     map[string]crewTeamMount{"p1": {Remote: "team", Local: "team"}},
		Revision:   1,
		Status:     "up_to_date",
	}

	// 1. Prefetched fresh team + 0 files returned => 0 GET /api/crew-teams/{project} calls.
	ctx := withCrewTeamPrefetched(context.Background(), teamPayload)
	if err := syncCrewTeamRound(ctx, "member-1", conn, syncDir, &b); err != nil {
		t.Fatalf("idle syncCrewTeamRound failed: %v", err)
	}
	if got := teamGets.Load(); got != 0 {
		t.Fatalf("expected 0 GET /api/crew-teams/proj-1 on prefetched idle round, got %d", got)
	}

	// 2. When /sync/changes returns changed files on a mounted copy, the inner mount recheck runs once.
	returnFiles.Store(true)
	if err := syncCrewTeamRound(ctx, "member-1", conn, syncDir, &b); err != nil {
		t.Fatalf("changed syncCrewTeamRound failed: %v", err)
	}
	if got := teamGets.Load(); got != 1 {
		t.Fatalf("expected 1 GET /api/crew-teams/proj-1 on mounted round with files, got %d", got)
	}
	if caller, _ := lastCaller.Load().(string); caller != "sync_mount_recheck" {
		t.Fatalf("expected X-Crew-Team-Caller=sync_mount_recheck, got %q", caller)
	}
}

// #6917: desktopCrewTeamTabMetadataWithPolicy applies a server-delivered relay
// policy directly without making a boomerang GET /api/crew-teams/{project} call,
// while still enforcing fail-closed visibility when On=false or Member=false.
func TestDesktopCrewTeamTabMetadataUsesRelayPolicyWithoutHTTPBoomerang(t *testing.T) {
	var teamGets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		teamGets.Add(1)
		http.Error(w, "should not be called when relay policy is supplied", http.StatusInternalServerError)
	}))
	defer srv.Close()

	conn := desktopConnection{
		ID:     "conn-1",
		Server: srv.URL,
		User:   UserInfo{ID: "owner-1"},
	}
	api := &StreamingAPI{}
	rows := []AgentProfileSideChat{
		{ConversationKey: "local-proj:chat:tab-a", SessionID: "sess-a"},
		{ConversationKey: "local-proj:chat:tab-priv", SessionID: "sess-priv"},
	}

	// Off/non-member policy returns empty maps and makes 0 HTTP calls.
	p, wc, wf := api.desktopCrewTeamTabMetadataWithPolicy(context.Background(), "owner-1", "local-proj", "srv-proj", conn, rows, &crewTeamTabPolicy{
		On:     false,
		Member: true,
	})
	if len(p) != 0 || len(wc) != 0 || len(wf) != 0 {
		t.Fatalf("expected empty metadata when Team is off, got previews=%d wc=%d wf=%d", len(p), len(wc), len(wf))
	}
	if got := teamGets.Load(); got != 0 {
		t.Fatalf("expected 0 HTTP boomerang calls, got %d", got)
	}

	// Active policy runs with 0 HTTP calls.
	_, _, _ = api.desktopCrewTeamTabMetadataWithPolicy(context.Background(), "owner-1", "local-proj", "srv-proj", conn, rows, &crewTeamTabPolicy{
		On:           true,
		Member:       true,
		InTeamTabs:   []string{"tab-a"},
		ReadableTabs: []string{"tab-a"},
	})
	if got := teamGets.Load(); got != 0 {
		t.Fatalf("expected 0 HTTP boomerang calls with active policy, got %d", got)
	}
}
