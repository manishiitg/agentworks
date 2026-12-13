package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
}

// Protects #5088 git-truth file capture across linked worktrees, multiple
// sub-repos, lockfile filtering, and automatic clearing when a worktree is deleted.
func TestOverlapGitWorktreeMultiRepoCapture(t *testing.T) {
	base := t.TempDir()
	repoA := filepath.Join(base, "core-app")
	repoB := filepath.Join(base, "billing-api")
	if err := os.MkdirAll(repoA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoB, 0o755); err != nil {
		t.Fatal(err)
	}

	// Repo A with GitHub remote + linked worktree on feat/oauth.
	runTestGit(t, repoA, "init", "-b", "main")
	runTestGit(t, repoA, "remote", "add", "origin", "git@github.com:example/core-app.git")
	if err := os.WriteFile(filepath.Join(repoA, "README.md"), []byte("# core\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoA, "server.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoA, "add", ".")
	runTestGit(t, repoA, "commit", "-m", "initial")

	wtA := filepath.Join(base, "wt-oauth")
	runTestGit(t, repoA, "worktree", "add", "-b", "feat/oauth", wtA, "main")
	// Committed change on branch + uncommitted change + ignored lockfile.
	if err := os.WriteFile(filepath.Join(wtA, "server.go"), []byte("package main // oauth\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, wtA, "add", "server.go")
	runTestGit(t, wtA, "commit", "-m", "oauth change")
	if err := os.WriteFile(filepath.Join(wtA, "README.md"), []byte("# updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtA, "go.sum"), []byte("ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Repo B with non-GitHub remote (GitLab) on feature branch.
	runTestGit(t, repoB, "init", "-b", "main")
	runTestGit(t, repoB, "remote", "add", "origin", "https://gitlab.example.com/team/billing-api.git")
	if err := os.WriteFile(filepath.Join(repoB, "README.md"), []byte("# billing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repoB, "add", ".")
	runTestGit(t, repoB, "commit", "-m", "initial")
	runTestGit(t, repoB, "checkout", "-b", "fix/webhooks")
	if err := os.WriteFile(filepath.Join(repoB, "README.md"), []byte("# billing updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	toolTexts := []string{
		"edit " + filepath.Join(wtA, "server.go"),
		"edit " + filepath.Join(repoB, "README.md"),
		"read " + filepath.Join(repoA, "README.md"), // main checkout must be ignored
	}
	checkouts := detectTurnGitCheckouts(toolTexts, base)
	if len(checkouts) != 2 {
		t.Fatalf("expected 2 non-main checkouts, got %d: %+v", len(checkouts), checkouts)
	}

	sessionID := "test-overlap-session-" + t.Name()
	t.Cleanup(func() {
		sessionWorkFilesStore.mu.Lock()
		delete(sessionWorkFilesStore.sessions, sessionID)
		sessionWorkFilesStore.mu.Unlock()
	})

	now := time.Now().UTC()
	recordSessionTurnCheckouts(context.Background(), sessionID, base, checkouts, "", now)
	sets := getSessionWorkFiles(context.Background(), sessionID, now.Add(time.Second))
	if len(sets) != 2 {
		t.Fatalf("expected 2 work file sets, got %+v", sets)
	}

	byRepo := map[string]crewTeamWorkFileSet{}
	for _, s := range sets {
		byRepo[s.Repo] = s
	}
	aSet, ok := byRepo["example/core-app"]
	if !ok {
		t.Fatalf("missing example/core-app in %+v", sets)
	}
	if aSet.Branch != "feat/oauth" {
		t.Fatalf("core-app branch = %q, want feat/oauth", aSet.Branch)
	}
	wantA := "README.md,server.go"
	if got := strings.Join(aSet.Files, ","); got != wantA {
		t.Fatalf("core-app files = %q, want %q (go.sum must be filtered)", got, wantA)
	}
	bSet, ok := byRepo["gitlab.example.com/team/billing-api"]
	if !ok {
		t.Fatalf("missing gitlab.example.com/team/billing-api in %+v", sets)
	}
	if bSet.Branch != "fix/webhooks" || strings.Join(bSet.Files, ",") != "README.md" {
		t.Fatalf("unexpected billing-api set: %+v", bSet)
	}

	// Deleting worktree clears repoA automatically on next refresh.
	runTestGit(t, repoA, "worktree", "remove", "--force", wtA)
	afterDelete := getSessionWorkFiles(context.Background(), sessionID, now.Add(time.Minute))
	if len(afterDelete) != 1 || afterDelete[0].Repo != "gitlab.example.com/team/billing-api" {
		t.Fatalf("expected deleted worktree to clear immediately, got %+v", afterDelete)
	}
}

// Protects #5088 overlap detection rules: teammate + own parallel tab file
// collisions, same-branch collisions, multi-repo separation, Only-me privacy,
// settled PR exclusion, and ephemeral-only JSON serialization.
func TestOverlapDetectionPrivacyAndRules(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339)
	team := crewTeam{
		On:        true,
		ProjectID: "proj-overlap",
		OwnerID:   "owner",
		People:    []crewTeamPerson{{UserID: "teammate"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"own-auth":     {ID: "own-auth", OwnerID: "owner", ChatKey: "proj-overlap:side:auth", InTeam: true, Rule: crewTeamAgentRule{}},
			"own-billing":  {ID: "own-billing", OwnerID: "owner", ChatKey: "proj-overlap:side:billing", InTeam: true, Rule: crewTeamAgentRule{}},
			"maya-nav":     {ID: "maya-nav", OwnerID: "teammate", ChatKey: "proj-overlap:side:nav", InTeam: true, Rule: crewTeamAgentRule{}},
			"maya-private": {ID: "maya-private", OwnerID: "teammate", ChatKey: "proj-overlap:side:priv", InTeam: false, Rule: crewTeamAgentRule{}},
			"maya-merged":  {ID: "maya-merged", OwnerID: "teammate", ChatKey: "proj-overlap:side:merged", InTeam: true, Rule: crewTeamAgentRule{}},
			"maya-other":   {ID: "maya-other", OwnerID: "teammate", ChatKey: "proj-overlap:side:other", InTeam: true, Rule: crewTeamAgentRule{}},
		},
	}

	people := []crewTeamAgentsPerson{
		{
			UserID: "owner", Name: "You", Owner: true, MacOn: true,
			Agents: []crewTeamAgent{
				{
					ID: "own-auth", Name: "Auth Refresh", Tab: "auth", ChatKey: "proj-overlap:side:auth", Place: "mac", InTeam: true,
					WorkContext: &crewTeamWorkContext{Repo: "example/core-app", Branch: "feat/oauth", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core-app", Branch: "feat/oauth", Files: []string{"README.md", "server/session.go", "server/team_tab.go"}, UpdatedAt: now}},
				},
				{
					ID: "own-billing", Name: "Billing Retry", Tab: "billing", ChatKey: "proj-overlap:side:billing", Place: "mac", InTeam: true,
					WorkContext: &crewTeamWorkContext{Repo: "example/core-app", Branch: "feat/billing", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core-app", Branch: "feat/billing", Files: []string{"server/session.go"}, UpdatedAt: now}},
				},
			},
		},
		{
			UserID: "teammate", Name: "Maya", MacOn: true,
			Agents: []crewTeamAgent{
				{
					ID: "maya-nav", Name: "Team Nav", Tab: "nav", ChatKey: "proj-overlap:side:nav", Place: "mac", InTeam: true, Address: "agent:maya/nav",
					WorkContext: &crewTeamWorkContext{Repo: "example/core-app", Branch: "feat/nav", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core-app", Branch: "feat/nav", Files: []string{"server/team_tab.go"}, UpdatedAt: now}},
				},
				{
					// Only-me agent touching the exact same file & branch must NEVER appear in owner's overlaps.
					ID: "maya-private", Name: "Secret Tab", Tab: "priv", ChatKey: "proj-overlap:side:priv", Place: "mac", InTeam: false,
					WorkContext: &crewTeamWorkContext{Repo: "example/core-app", Branch: "feat/oauth", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core-app", Branch: "feat/oauth", Files: []string{"server/team_tab.go"}, UpdatedAt: now}},
				},
				{
					// Merged PR must not trigger overlap warnings.
					ID: "maya-merged", Name: "Old PR", Tab: "merged", ChatKey: "proj-overlap:side:merged", Place: "mac", InTeam: true,
					WorkContext: &crewTeamWorkContext{Repo: "example/core-app", Branch: "feat/oauth", PRNumber: 99, PRState: "merged", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core-app", Branch: "feat/oauth", Files: []string{"server/team_tab.go"}, UpdatedAt: now}},
				},
				{
					// Different repo editing README.md must NOT false-match example/core-app README.md.
					ID: "maya-other", Name: "Billing Docs", Tab: "other", ChatKey: "proj-overlap:side:other", Place: "mac", InTeam: true,
					WorkContext: &crewTeamWorkContext{Repo: "example/billing-api", Branch: "docs/readme", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/billing-api", Branch: "docs/readme", Files: []string{"README.md"}, UpdatedAt: now}},
				},
			},
		},
	}

	resolveWC := crewTeamAgentWorkContexts(context.Background(), team, "owner")
	overlaps := crewTeamComputeOverlaps(context.Background(), team, people, "owner", resolveWC)

	ownAuth := overlaps["own-auth"]
	if len(ownAuth) != 2 {
		t.Fatalf("expected 2 overlaps for own-auth (maya-nav + own-billing), got %d: %+v", len(ownAuth), ownAuth)
	}
	// Teammate collision sorts before own parallel tab when file counts tie.
	if ownAuth[0].PeerID != "maya-nav" || ownAuth[0].Kind != "file" || ownAuth[0].PeerMine || strings.Join(ownAuth[0].Files, ",") != "server/team_tab.go" {
		t.Fatalf("unexpected first overlap: %+v", ownAuth[0])
	}
	if ownAuth[1].PeerID != "own-billing" || ownAuth[1].Kind != "file" || !ownAuth[1].PeerMine || strings.Join(ownAuth[1].Files, ",") != "server/session.go" {
		t.Fatalf("unexpected second overlap: %+v", ownAuth[1])
	}
	if len(overlaps["maya-other"]) != 0 {
		t.Fatalf("separate repo README.md must not collide, got %+v", overlaps["maya-other"])
	}
	if len(overlaps["maya-private"]) != 0 || len(overlaps["maya-merged"]) != 0 {
		t.Fatalf("only_me and merged agents must not have overlaps, got priv=%+v merged=%+v", overlaps["maya-private"], overlaps["maya-merged"])
	}

	// Same-branch overlap works even when workFiles is empty (e.g. attached CLI).
	people[1].Agents[0].WorkContext.Branch = "feat/oauth"
	people[1].Agents[0].workFiles = nil
	branchOverlaps := crewTeamComputeOverlaps(context.Background(), team, people, "owner", resolveWC)
	foundBranch := false
	for _, o := range branchOverlaps["own-auth"] {
		if o.PeerID == "maya-nav" && o.Kind == "branch" && o.PeerBranch == "feat/oauth" {
			foundBranch = true
		}
	}
	if !foundBranch {
		t.Fatalf("expected same-branch overlap for own-auth <-> maya-nav, got %+v", branchOverlaps["own-auth"])
	}

	// #7756: reading an open PR produced a same-branch warning with zero checkouts.
	peer := &people[1].Agents[0]
	peer.WorkContext.PRNumber, peer.WorkContext.PRState = 42, "open"
	if got := crewTeamComputeOverlaps(context.Background(), team, people, "owner", resolveWC); len(got[peer.ID]) != 0 {
		t.Fatalf("PR reference fabricated a checkout: %+v", got[peer.ID])
	}
	peer.workFiles = []crewTeamWorkFileSet{{Repo: "example/core-app", Branch: "feat/oauth", UpdatedAt: now}}
	if got := crewTeamComputeOverlaps(context.Background(), team, people, "owner", resolveWC); len(got[peer.ID]) == 0 {
		t.Fatal("real checkout with an open PR lost its warning")
	}

	// Ephemeral-only guarantee: WorkFiles must NEVER marshal into *-mac-tabs.json.
	tab := crewMacTeamTab{
		Person:    "owner",
		Tab:       "auth",
		WorkFiles: []crewTeamWorkFileSet{{Repo: "example/core-app", Branch: "feat/oauth", Files: []string{"secret-path.go"}}},
	}
	encoded, err := json.Marshal(tab)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret-path.go") || strings.Contains(string(encoded), "work_files") {
		t.Fatalf("crewMacTeamTab must never serialize WorkFiles to disk: %s", string(encoded))
	}
}

// #7078: a file modified in the main checkout (a generated one, on two people's Macs) showed every chat as editing it
// against every teammate's chat. Main never counts, from this Mac or from an older app's report; a branch still does.
func TestOverlapMainCheckoutNeverCounts(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "app")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(repo, "auth.go")
	runTestGit(t, repo, "init", "-b", "main")
	runTestGit(t, repo, "remote", "add", "origin", "git@github.com:example/core-app.git")
	if err := os.WriteFile(file, []byte("package auth\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "initial")
	if err := os.WriteFile(file, []byte("package auth // modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectTurnGitCheckouts([]string{"edit " + file}, base); len(got) != 0 {
		t.Fatalf("the main checkout must not count, got %+v", got)
	}

	team := crewTeam{
		ProjectID: "p-main", On: true, OwnerID: "owner",
		People: []crewTeamPerson{{UserID: "maya"}},
		Agents: map[string]crewTeamRegisteredAgent{"maya-a": {ID: "maya-a", OwnerID: "maya", ChatKey: "maya-a", InTeam: true}},
	}
	overlapsOn := func(ownBranch, peerBranch, name string) map[string][]crewTeamOverlap {
		set := func(branch string) []crewTeamWorkFileSet {
			return []crewTeamWorkFileSet{{Repo: "example/core-app", Branch: branch, Files: []string{name}, UpdatedAt: time.Now().UTC().Format(time.RFC3339)}}
		}
		people := []crewTeamAgentsPerson{
			{UserID: "owner", Name: "Owner", Agents: []crewTeamAgent{{ID: "own-a", ChatKey: "own-a", Place: "mac", workFiles: set(ownBranch)}}},
			{UserID: "maya", Name: "Maya", MacOn: true, Agents: []crewTeamAgent{{ID: "maya-a", ChatKey: "maya-a", Place: "mac", InTeam: true, workFiles: set(peerBranch)}}},
		}
		return crewTeamComputeOverlaps(context.Background(), team, people, "owner", func(string, crewTeamAgent) *crewTeamWorkContext { return nil })
	}
	for _, tc := range []struct {
		own, peer, file string
		want            int
	}{
		{"main", "main", "auth.go", 0},
		{"fix/auth", "main", "auth.go", 0},
		{"fix/auth", "fix/login", "src/generated/types.ts", 0},
		{"fix/auth", "fix/login", "src/version.ts", 0},
		{"fix/auth", "fix/login", "auth.go", 1},
	} {
		if got := overlapsOn(tc.own, tc.peer, tc.file)["own-a"]; len(got) != tc.want {
			t.Errorf("%s vs %s on %s: %d overlaps, want %d", tc.own, tc.peer, tc.file, len(got), tc.want)
		}
	}
}

func TestTurnCheckoutPRDoesNotPreferUnrelatedOpenPR(t *testing.T) {
	links := []linkedPullRequest{{Repository: "example/app", Branch: "done", State: "merged"}, {Repository: "example/app", Branch: "other", State: "open"}}
	if turnCheckoutPR(links, nil) != nil {
		t.Fatal("ambiguous PR links without a checkout")
	}
	if got := turnCheckoutPR(links, []detectedGitCheckout{{repo: "example/app", branch: "done"}}); got != &links[0] {
		t.Fatal("open PR overrode actual checkout")
	}
}
