package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkContextExtractIssueLinks(t *testing.T) {
	cases := []struct {
		name     string
		texts    []string
		repo     string
		wantRef  string
		wantURL  string
	}{
		{
			name:    "github_issue_url",
			texts:   []string{"Investigating https://github.com/example/acme/issues/5071."},
			wantRef: "#5071",
			wantURL: "https://github.com/example/acme/issues/5071",
		},
		{
			name:    "linear_issue_url",
			texts:   []string{"Working on https://linear.app/acme/issue/eng-142/fix-webhooks"},
			wantRef: "ENG-142",
			wantURL: "https://linear.app/acme/issue/eng-142/fix-webhooks",
		},
		{
			name:    "jira_issue_url",
			texts:   []string{"See https://acme.atlassian.net/browse/pay-88)"},
			wantRef: "PAY-88",
			wantURL: "https://acme.atlassian.net/browse/pay-88",
		},
		{
			name:    "gitlab_issue_url",
			texts:   []string{"Ticket https://gitlab.com/example/core/web/-/issues/91"},
			wantRef: "#91",
			wantURL: "https://gitlab.com/example/core/web/-/issues/91",
		},
		{
			name:    "notion_page_slug",
			texts:   []string{"Spec: https://www.notion.so/acme/Checkout-Timeout-Fix-0123456789abcdef0123456789abcdef?pvs=4"},
			wantRef: "Checkout Timeout Fix",
			wantURL: "https://www.notion.so/acme/Checkout-Timeout-Fix-0123456789abcdef0123456789abcdef?pvs=4",
		},
		{
			name:    "pr_fixes_fallback",
			texts:   []string{"Fixes #42 in billing retry"},
			repo:    "example/acme",
			wantRef: "#42",
			wantURL: "https://github.com/example/acme/issues/42",
		},
		{
			name:    "newest_link_wins",
			texts:   []string{"Older https://github.com/example/acme/issues/10", "Now on https://linear.app/acme/issue/CORE-99"},
			wantRef: "CORE-99",
			wantURL: "https://linear.app/acme/issue/CORE-99",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, link := extractIssueLink(tc.texts, tc.repo)
			if ref != tc.wantRef || link != tc.wantURL {
				t.Fatalf("got (%q, %q), want (%q, %q)", ref, link, tc.wantRef, tc.wantURL)
			}
		})
	}
}

func TestWorkContextLinkedWorktreeDetection(t *testing.T) {
	base := t.TempDir()
	mainGit := filepath.Join(base, "repo", ".git")
	wtGit := filepath.Join(mainGit, "worktrees", "wt-auth")
	if err := os.MkdirAll(wtGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainGit, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainGit, "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:example/acme-app.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGit, "HEAD"), []byte("ref: refs/heads/fix/auth-retry\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGit, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(base, "wt-auth")
	wtFile := filepath.Join(wtDir, "pkg", "auth", "login.go")
	if err := os.MkdirAll(filepath.Dir(wtFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+wtGit+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wtFile, []byte("package auth\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Main checkout returns empty branch (main is ignored).
	if _, b := detectTurnGitBranch([]string{"read " + filepath.Join(base, "repo", "README.md")}, base); b != "" {
		t.Fatalf("expected main branch to be ignored, got %q", b)
	}
	// Linked worktree file edit returns its exact feature branch and repo.
	repo, branch := detectTurnGitBranch([]string{"edit " + wtFile}, base)
	if repo != "example/acme-app" || branch != "fix/auth-retry" {
		t.Fatalf("got (%q, %q), want (example/acme-app, fix/auth-retry)", repo, branch)
	}
	// #5349: a Homebrew install is a git checkout on "stable"; running brew made it the agent's repo.
	if !workContextToolingPath("/opt/homebrew/Library/Homebrew/brew.sh") || workContextToolingPath("/home/dev/src/app/main.go") {
		t.Fatal("tool folders must not count as the agent's checkout, and a worktree must")
	}
	// #5349: a removed worktree's branch is not kept: the checkout the session last used no longer reads that branch.
	recordSessionTurnCheckouts(t.Context(), "s-5349", "", []detectedGitCheckout{{dir: wtDir, gitDir: wtGit, commonDir: mainGit, repo: "example/acme-app", branch: "fix/auth-retry"}}, "", time.Now())
	if err := os.RemoveAll(wtDir); err != nil {
		t.Fatal(err)
	}
	if dir := sessionCheckoutDir("s-5349", "example/acme-app"); dir != wtDir {
		t.Fatalf("session checkout dir = %q, want the worktree", dir)
	}
	if _, ok := inspectGitCheckout(wtDir); ok {
		t.Fatal("a removed worktree still reads as a checkout")
	}
}

func TestWorkContextTeamAdmissionAndExpiry(t *testing.T) {
	now := time.Now().UTC()
	team := crewTeam{
		ProjectID: "proj-1",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "teammate"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"a-only-me": {
				ID: "a-only-me", OwnerID: "owner", ChatKey: "proj-1:side:only", InTeam: false,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent},
			},
			"a-agent-only": {
				ID: "a-agent-only", OwnerID: "owner", ChatKey: "proj-1:side:agent", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent},
			},
			"a-full": {
				ID: "a-full", OwnerID: "owner", ChatKey: "proj-1:side:full", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}

	activeWC := &crewTeamWorkContext{
		Repo:      "example/acme",
		Branch:    "feat/work-context",
		IssueRef:  "ENG-142",
		IssueURL:  "https://linear.app/acme/issue/ENG-142",
		PRNumber:  482,
		PRState:   "open",
		PRURL:     "https://github.com/example/acme/pull/482",
		CIState:   "pass",
		UpdatedAt: now.Format(time.RFC3339),
	}

	forTeammate := crewTeamAgentWorkContexts(context.Background(), team, "teammate")
	if got := forTeammate("owner", crewTeamAgent{ID: "a-only-me", ChatKey: "proj-1:side:only", Place: "mac", WorkContext: activeWC}); got != nil {
		t.Fatalf("only_me agent work_context leaked to teammate: %+v", got)
	}
	if got := forTeammate("owner", crewTeamAgent{ID: "a-agent-only", ChatKey: "proj-1:side:agent", Place: "mac", WorkContext: activeWC}); got == nil || got.PRNumber != 482 || got.IssueRef != "ENG-142" {
		t.Fatalf("agent_only In-team agent should expose metadata work_context to teammate, got %+v", got)
	}
	if got := forTeammate("owner", crewTeamAgent{ID: "a-full", ChatKey: "proj-1:side:full", Place: "mac", WorkContext: activeWC}); got == nil || got.CIState != "pass" {
		t.Fatalf("full_chat In-team agent should expose work_context to teammate, got %+v", got)
	}

	forOwner := crewTeamAgentWorkContexts(context.Background(), team, "owner")
	if got := forOwner("owner", crewTeamAgent{ID: "a-only-me", ChatKey: "proj-1:side:only", Place: "mac", WorkContext: activeWC}); got == nil {
		t.Fatalf("owner should still see their own only_me agent work_context")
	}

	// Merged PR expires after 24 hours; javascript URLs are stripped.
	expiredMerged := &crewTeamWorkContext{
		Repo:      "example/acme",
		PRNumber:  480,
		PRState:   "merged",
		PRURL:     "javascript:alert(1)",
		UpdatedAt: now.Add(-25 * time.Hour).Format(time.RFC3339),
	}
	if clean := workContextSanitize(expiredMerged); clean == nil || clean.PRURL != "" {
		t.Fatalf("unsafe PR URL was not stripped: %+v", clean)
	}
	if !workContextExpired(expiredMerged, now) {
		t.Fatalf("merged PR older than 24h should expire")
	}
}

// Only an issue in the tracker the Team agreed on shows its number on the Team's screens (owner, 11 Dec).
func TestOnlyAnIssueInTheTeamsTrackerShows(t *testing.T) {
	for _, c := range []struct {
		issue, tracker string
		want           bool
	}{
		{"https://linear.app/acme/issue/ENG-142", "https://linear.app/acme", true},
		{"https://github.com/acme/app/issues/12", "https://github.com/acme/app/issues", true},
		{"https://github.com/acme/app-two/issues/12", "https://github.com/acme/app", false},
		{"https://linear.app/other/issue/ENG-142", "https://linear.app/acme", false},
		{"https://linear.app/acme/issue/ENG-142", "", false},
		{"", "https://linear.app/acme", false},
	} {
		if got := issueInTracker(c.issue, c.tracker); got != c.want {
			t.Errorf("issue %q in tracker %q: got %v", c.issue, c.tracker, got)
		}
	}
}
