package server

import (
	"errors"
	"testing"
)

func TestTeamKnowledgeNoImplicitStart(t *testing.T) {
	if knowledgeFolder([]teamSource{{Kind: brainPageKind, Path: "Shared/test.md"}}) != "" {
		t.Fatal("a company page is not Team Knowledge")
	}
	if _, err := newKnowledgeDraft("", "Change", "Reason", "https://github.com/example/project/pull/1"); err == nil {
		t.Fatal("proposal implicitly started Knowledge")
	}
	for _, bad := range []string{"https://example.com/example/project/pull/1", "https://github.com/example/project/pull/1?extra=1", "https://github.com/example/project/issues/1"} {
		if _, err := newKnowledgeDraft("Shared/Team", "Change", "Reason", bad); err == nil {
			t.Fatal("accepted an invalid PR source")
		}
	}
	if crewChecklistAction("knowledge_approve") || crewChecklistAction("knowledge_dismiss") || !crewChecklistAction("context_propose") || crewChecklistReadAction("context_propose") {
		t.Fatal("only review UI can decide; proposing is a write")
	}
}

func TestTeamKnowledgeQueueRequiresReview(t *testing.T) {
	var queue knowledgeQueue
	d, err := newKnowledgeDraft("Shared/Team", "Change", "Reason", "https://github.com/example/project/pull/1")
	if err != nil {
		t.Fatal(err)
	}
	if queue.add(d) != nil || queue.add(d) != nil || len(queue.Pending) != 1 {
		t.Fatal("expected one proposal")
	}
	calls := 0
	publish := func(knowledgeDraft) error { calls++; return nil }
	if queue.decide("Shared/Other", d.ID, true, publish) == nil || calls != 0 {
		t.Fatal("proposal changed folders")
	}
	if queue.decide(d.Folder, d.ID, true, func(knowledgeDraft) error { return errors.New("not available") }) == nil || len(queue.Pending) != 1 {
		t.Fatal("lost a failed write")
	}
	if queue.decide(d.Folder, d.ID, true, publish) != nil || calls != 1 || len(queue.Pending) != 0 {
		t.Fatal("expected one publication")
	}
	if queue.add(d) != nil || len(queue.Pending) != 0 || queue.decide(d.Folder, d.ID, true, publish) == nil || calls != 1 {
		t.Fatal("replayed approved suggestion")
	}
	other, _ := newKnowledgeDraft(d.Folder, "Another", "Reason", "https://github.com/example/project/pull/2")
	if queue.add(other) != nil || queue.decide(d.Folder, other.ID, false, publish) != nil || len(queue.Pending) != 0 || calls != 1 {
		t.Fatal("dismissal should never publish")
	}
}
