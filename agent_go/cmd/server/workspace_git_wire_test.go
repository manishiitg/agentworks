package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestWorkspaceGitWireContractsMatch ensures non-aliased workspaceGitRepo
// stays field-and-tag-identical to apicontract.GitRepo, aliased chat checkouts
// and review thread structs stay aligned, and WorktreeJob preserves explicit
// exit_code:0 / ready:false wire semantics.
func TestWorkspaceGitWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "workspaceGitRepo", reflect.TypeOf(workspaceGitRepo{}), "apicontract.GitRepo", reflect.TypeOf(apicontract.GitRepo{}))
	assertWireStructFieldParity(t, "chatCheckoutFile", reflect.TypeOf(chatCheckoutFile{}), "apicontract.ChatCheckoutFile", reflect.TypeOf(apicontract.ChatCheckoutFile{}))
	assertWireStructFieldParity(t, "chatCheckoutBase", reflect.TypeOf(chatCheckoutBase{}), "apicontract.CheckoutBaseState", reflect.TypeOf(apicontract.CheckoutBaseState{}))
	assertWireStructFieldParity(t, "chatCheckout", reflect.TypeOf(chatCheckout{}), "apicontract.ChatCheckout", reflect.TypeOf(apicontract.ChatCheckout{}))
	assertWireStructFieldParity(t, "otherCheckout", reflect.TypeOf(otherCheckout{}), "apicontract.OtherCheckout", reflect.TypeOf(apicontract.OtherCheckout{}))
	assertWireStructFieldParity(t, "chatCheckoutsResult", reflect.TypeOf(chatCheckoutsResult{}), "apicontract.ChatCheckoutsResult", reflect.TypeOf(apicontract.ChatCheckoutsResult{}))
	assertWireStructFieldParity(t, "reviewThreadReply", reflect.TypeOf(reviewThreadReply{}), "apicontract.ReviewThreadReply", reflect.TypeOf(apicontract.ReviewThreadReply{}))
	assertWireStructFieldParity(t, "reviewThread", reflect.TypeOf(reviewThread{}), "apicontract.ReviewThread", reflect.TypeOf(apicontract.ReviewThread{}))
	assertWireStructFieldParity(t, "reviewThreadRequest", reflect.TypeOf(reviewThreadRequest{}), "apicontract.ReviewThreadRequest", reflect.TypeOf(apicontract.ReviewThreadRequest{}))
	assertWireStructFieldParity(t, "reviewThreadsResponse", reflect.TypeOf(reviewThreadsResponse{}), "apicontract.ReviewThreadsResponse", reflect.TypeOf(apicontract.ReviewThreadsResponse{}))
	assertWireStructFieldParity(t, "workspaceGitStatusReply", reflect.TypeOf(workspaceGitStatusReply{}), "apicontract.GitStatusResponse", reflect.TypeOf(apicontract.GitStatusResponse{}))

	// op=status decodes strictly into the contract the Changes panel reads, with the server's repo record inside.
	rawStatus, err := json.Marshal(workspaceGitStatusReply{Repos: []workspaceGitRepo{{Root: "app", Branch: "main", Files: []workspaceGitFile{{Path: "a.go", Status: "modified"}}}}, MoreRepos: true})
	if err != nil {
		t.Fatal(err)
	}
	statusDecoder := json.NewDecoder(strings.NewReader(string(rawStatus)))
	statusDecoder.DisallowUnknownFields()
	var status apicontract.GitStatusResponse
	if err := statusDecoder.Decode(&status); err != nil || len(status.Repos) != 1 || !status.MoreRepos || status.Repos[0].Files[0].Path != "a.go" {
		t.Fatalf("status reply = %s (%v)", rawStatus, err)
	}

	// ChatCheckoutsResult wire shape: outside object + base_state + others.
	rawCheckouts, err := json.Marshal(chatCheckoutsResult{
		Checkouts: []chatCheckout{{
			Root:      "app",
			Name:      "app",
			Branch:    "fix",
			Sync:      "up to date",
			Files:     []string{"a.go"},
			Changed:   []chatCheckoutFile{{Path: "a.go", Status: "modified"}},
			BaseState: &chatCheckoutBase{Base: "origin/main", Behind: 2, Ahead: 1, Conflict: "would_conflict", ConflictFiles: []string{"a.go"}, FetchedAt: 1700000000},
		}},
		Outside: apicontract.ChatCheckoutsOutside{Count: 1, Paths: []string{"notes.md"}},
		Others:  []otherCheckout{{Root: "wt-2", Chat: "API Contracts"}},
	})
	if err != nil {
		t.Fatalf("marshal chatCheckoutsResult: %v", err)
	}
	checkoutsJSON := string(rawCheckouts)
	for _, want := range []string{`"outside":{"count":1,"paths":["notes.md"]}`, `"base_state":{"base":"origin/main"`, `"conflict":"would_conflict"`, `"others":[{"root":"wt-2","chat":"API Contracts"}]`} {
		if !strings.Contains(checkoutsJSON, want) {
			t.Fatalf("expected %s in chatCheckoutsResult JSON, got %s", want, checkoutsJSON)
		}
	}

	// ReviewThreadsResponse wire shape: threads + can_review + RFC3339 timestamps.
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	rawThreads, err := json.Marshal(reviewThreadsResponse{
		CanReview: true,
		Threads: []reviewThread{{
			ID:        "thr-123456",
			File:      "a.go",
			Side:      "after",
			StartLine: 10,
			EndLine:   12,
			Body:      "check nil",
			State:     "sent",
			CreatedAt: now,
			UpdatedAt: now,
			Replies:   []reviewThreadReply{{Who: "agent", Text: "fixed", At: now, Status: "addressed"}},
		}},
	})
	if err != nil {
		t.Fatalf("marshal reviewThreadsResponse: %v", err)
	}
	threadsJSON := string(rawThreads)
	for _, want := range []string{`"can_review":true`, `"state":"sent"`, `"side":"after"`, `"status":"addressed"`, `"created_at":"2026-12-06T00:00:00Z"`} {
		if !strings.Contains(threadsJSON, want) {
			t.Fatalf("expected %s in reviewThreadsResponse JSON, got %s", want, threadsJSON)
		}
	}

	zero := 0
	readyFalse := false
	raw, err := json.Marshal(apicontract.WorktreeJob{
		ID:         "job-1",
		Name:       "dev",
		State:      "done",
		Background: true,
		Port:       3000,
		Ready:      &readyFalse,
		ExitCode:   &zero,
	})
	if err != nil {
		t.Fatalf("marshal WorktreeJob: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, `"exit_code":0`) {
		t.Fatalf("expected explicit exit_code:0 in JSON, got %s", s)
	}
	if !strings.Contains(s, `"ready":false`) {
		t.Fatalf("expected explicit ready:false in JSON, got %s", s)
	}
}
