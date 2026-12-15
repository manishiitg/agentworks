package executor

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestMCPImageResultsPreserveValueAndPointerBlocks(t *testing.T) {
	first := mcp.ImageContent{Type: "image", MIMEType: "image/png", Data: "first"}
	second := mcp.ImageContent{Type: "image", MIMEType: "image/jpeg", Data: "second"}
	result := mcp.NewToolResultText("6 frames (3x2 grid)")
	result.Content = append(result.Content, first, &second)
	if got := mcpResultImages(result); !reflect.DeepEqual(got, []mcp.ImageContent{first, second}) {
		t.Fatalf("images changed: %#v", got)
	}
	if got := ConvertMCPResultToString(result); got != "6 frames (3x2 grid)" {
		t.Fatalf("legacy text changed: %q", got)
	}
	result.Content = []mcp.Content{first}
	if got := ConvertMCPResultToString(result); got == "Tool execution completed (no output returned)" {
		t.Fatal("image-only output reported as empty")
	}
	if mcpResultImages(nil) != nil {
		t.Fatal("nil result has images")
	}
}

// A PDF read from Slack came back as an embedded blob resource and was dropped: the agent saw only its name and
// size. Parsed results hold value types, so the blob and the text resource must both survive.
func TestMCPFileResultsKeepParsedBlobResources(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"text","text":"Title: bill.pdf"},` +
		`{"type":"resource","resource":{"uri":"slack://file/F1","mimeType":"application/pdf","blob":"JVBERi0="}},` +
		`{"type":"resource","resource":{"uri":"slack://file/F2","mimeType":"text/plain","text":"notes"}}]}`)
	result, err := mcp.ParseCallToolResult(&raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := mcpResultFiles(result); !reflect.DeepEqual(got, []MCPResultFile{{URI: "slack://file/F1", MIMEType: "application/pdf", Blob: "JVBERi0="}}) {
		t.Fatalf("files = %#v", got)
	}
	if got := ConvertMCPResultToString(result); got != "Title: bill.pdf\nnotes" {
		t.Fatalf("text = %q", got)
	}
}
