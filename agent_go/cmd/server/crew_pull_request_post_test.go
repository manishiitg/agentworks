package server

import (
	"strings"
	"testing"
)

func TestPRReviewPostNeverApproves(t *testing.T) {
	for kind, want := range map[string]string{"": "COMMENT", "comment": "COMMENT", "REQUEST_CHANGES": "REQUEST_CHANGES"} {
		if got, ok := prReviewEvent(kind); !ok || got != want {
			t.Fatalf("prReviewEvent(%q) = %q, %t; want %q", kind, got, ok, want)
		}
	}
	for _, kind := range []string{"APPROVE", "approve", "PENDING", "merge"} {
		if _, ok := prReviewEvent(kind); ok {
			t.Fatalf("prReviewEvent(%q) allowed; reviews from another model are never approvals", kind)
		}
	}
}

func TestPRReviewPostDiffLines(t *testing.T) {
	patch := "@@ -1,3 +1,4 @@ func a() {\n line1\n-old\n+new\n+added\n line3\n@@ -20,2 +21,2 @@\n ctx\n-gone\n+here\n\\ No newline at end of file"
	lines := prDiffLines(patch)
	for _, n := range []int{1, 2, 3, 4, 21, 22} {
		if !lines[n] {
			t.Fatalf("line %d should be commentable; got %v", n, lines)
		}
	}
	for _, n := range []int{0, 5, 10, 20, 23} {
		if lines[n] {
			t.Fatalf("line %d is outside the hunks; got %v", n, lines)
		}
	}
	if len(prDiffLines("")) != 0 {
		t.Fatal("a file without a patch has no commentable lines")
	}
}

func TestPRReviewPostSplitsCommentsOutsideTheDiff(t *testing.T) {
	diff := map[string]map[int]bool{"src/a.go": prDiffLines("@@ -1,1 +1,2 @@\n keep\n+new")}
	inline, rest := splitPRComments([]prPostComment{
		{Path: "./src/a.go", Line: 2, Body: "on the diff"},
		{Path: "src/a.go", Line: 40, Body: "not in a hunk"},
		{Path: "src/other.go", Line: 1, Body: "file not in the PR"},
		{Body: "no line"},
	}, diff)
	if len(inline) != 1 || inline[0].Path != "src/a.go" || inline[0].Line != 2 {
		t.Fatalf("inline = %+v", inline)
	}
	if len(rest) != 3 {
		t.Fatalf("rest = %+v", rest)
	}
	body := prReviewBody("Summary.", rest)
	for _, want := range []string{"Summary.", "**Other findings**", "`src/a.go:40` not in a hunk", "`src/other.go:1`", "- no line"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q:\n%s", want, body)
		}
	}
	if prReviewBody(" Only summary ", nil) != "Only summary" {
		t.Fatal("no extra section without moved findings")
	}
}

func TestPRReviewPostValidation(t *testing.T) {
	ok := prPostRequest{Repository: "acme/app", Number: 3, Body: "x"}
	if why := validPRPost(ok); why != "" {
		t.Fatalf("valid post refused: %s", why)
	}
	cases := map[string]prPostRequest{
		"invalid_pull_request": {Repository: "acme/../x", Number: 3, Body: "x"},
		"empty_review":         {Repository: "acme/app", Number: 3},
		"invalid_comment":      {Repository: "acme/app", Number: 3, Comments: []prPostComment{{Path: "../etc/passwd", Line: 1, Body: "x"}}},
	}
	for want, in := range cases {
		if got := validPRPost(in); got != want {
			t.Fatalf("validPRPost(%+v) = %q, want %q", in, got, want)
		}
	}
}

func TestReviewPRTarget(t *testing.T) {
	pr := &chatReviewPR{Repository: "acme/app", Number: 42}
	if normalizeReviewTarget("PR") != "pr" {
		t.Fatal("pr target not recognised")
	}
	if name := reviewChatName("gpt-5.5", "pr", "", pr); name != "Review (gpt-5.5): PR #42" {
		t.Fatalf("name = %q", name)
	}
	msg := reviewTurnMessage("pr", "auth paths", "", reviewPRWork(pr))
	for _, want := range []string{reviewPromptAnchorTag, "gh pr diff 42 -R acme/app", "path:line", "Focus especially on: auth paths"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message missing %q:\n%s", want, msg)
		}
	}
	if (&chatReviewPR{Repository: "bad", Number: 1}).valid() || (*chatReviewPR)(nil).valid() || reviewPRWork(nil) != "" {
		t.Fatal("invalid pull requests must not be reviewed")
	}
}
