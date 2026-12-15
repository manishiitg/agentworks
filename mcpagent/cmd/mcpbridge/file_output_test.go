package main

import (
	"os"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// A PDF a tool returns is saved where the agent can open it, and the reply names that path.
func TestBridgeSavesReturnedFileForTheAgent(t *testing.T) {
	dir := t.TempDir()
	result := appendBridgeFiles(mcp.NewToolResultText("Title: bill.pdf"), []bridgeFile{{URI: "slack://file/F1", MIMEType: "application/pdf", Blob: "JVBERi0="}}, dir)
	last := result.Content[len(result.Content)-1].(mcp.TextContent).Text
	_, after, ok := strings.Cut(last, "saved to: ")
	saved, _, _ := strings.Cut(after, "\n")
	if !ok || !strings.HasPrefix(saved, dir) || !strings.HasSuffix(saved, ".pdf") {
		t.Fatalf("reply = %q", last)
	}
	if data, err := os.ReadFile(saved); err != nil || string(data) != "%PDF-" {
		t.Fatalf("saved file = %q, %v", data, err)
	}
}
