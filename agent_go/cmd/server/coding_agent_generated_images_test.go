package server

import (
	"path/filepath"
	"testing"
)

func TestCodingAgentGeneratedImagesTargetForTurn(t *testing.T) {
	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)

	if _, ok := codingAgentGeneratedImagesTargetForTurn("", "alice", true); ok {
		t.Fatal("read-only turn should not return a writable generated-images target")
	}

	target, ok := codingAgentGeneratedImagesTargetForTurn("", "alice", false)
	if !ok {
		t.Fatal("expected generated-images target for non-project chat")
	}
	wantDir := filepath.Join(docs, "_users", "alice", "Chats", "generated-images")
	if target.Dir != wantDir {
		t.Fatalf("Dir = %q, want %q", target.Dir, wantDir)
	}
	if target.WorkspacePrefix != "Chats/generated-images" {
		t.Fatalf("WorkspacePrefix = %q, want Chats/generated-images", target.WorkspacePrefix)
	}
}
