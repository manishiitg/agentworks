package codexcli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Minimal valid 1x1 PNG bytes.
var testCodexPNGBytes = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

func TestCodexNativeImageGenerationFeaturePolicy(t *testing.T) {
	contains := func(list []string, want string) bool {
		for _, f := range list {
			if f == want {
				return true
			}
		}
		return false
	}
	if !contains(codexBridgeOnlyDisabledFeatures, "image_generation") {
		t.Fatalf("bridge-only mode must keep image_generation disabled: %v", codexBridgeOnlyDisabledFeatures)
	}
	if contains(CodexNativeDisabledFeatures(), "image_generation") {
		t.Fatalf("Full CLI mode must re-enable image_generation, got disabled list: %v", CodexNativeDisabledFeatures())
	}
}

func TestCodexAppServerImageGenerationSavedPathRewritesAndAppends(t *testing.T) {
	codexHome := t.TempDir()
	srcDir := filepath.Join(codexHome, "generated_images")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(srcDir, "sunset_logo.png")
	if err := os.WriteFile(srcPath, testCodexPNGBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	targetDir := filepath.Join(t.TempDir(), "outputs", "generated-images")
	target := llmtypes.CodingAgentGeneratedImagesTarget{
		Dir:             targetDir,
		WorkspacePrefix: "Crew/proj-1/_files/outputs/generated-images",
	}
	ctx := llmtypes.WithCodingAgentGeneratedImagesTarget(context.Background(), target)

	r := &codexRPC{events: make(chan codexRPCMessage, 16), done: make(chan struct{})}
	send := func(method string, payload map[string]any) {
		payload["threadId"] = "thread"
		payload["turnId"] = "turn"
		raw, _ := json.Marshal(payload)
		r.events <- codexRPCMessage{Method: method, Params: raw}
	}

	send("item/started", map[string]any{
		"item": map[string]any{
			"id":     "img-1",
			"type":   "imageGeneration",
			"status": "in_progress",
		},
	})
	send("item/completed", map[string]any{
		"item": map[string]any{
			"id":            "img-1",
			"type":          "imageGeneration",
			"status":        "completed",
			"revisedPrompt": "A sunset logo",
			"savedPath":     srcPath,
			"result":        base64.StdEncoding.EncodeToString(testCodexPNGBytes),
		},
	})
	// Split temp path across two streaming deltas to verify live prefix holding + rewrite.
	splitAt := len(srcPath) / 2
	send("item/started", map[string]any{
		"item": map[string]any{"id": "msg-1", "type": "agentMessage"},
	})
	send("item/agentMessage/delta", map[string]any{
		"itemId": "msg-1",
		"delta":  "Created at " + srcPath[:splitAt],
	})
	send("item/agentMessage/delta", map[string]any{
		"itemId": "msg-1",
		"delta":  srcPath[splitAt:] + ".",
	})
	send("item/completed", map[string]any{
		"item": map[string]any{
			"id":    "msg-1",
			"type":  "agentMessage",
			"phase": "final_answer",
			"text":  "Created at " + srcPath + ".",
		},
	})
	send("turn/completed", map[string]any{
		"turn": map[string]any{"id": "turn", "status": "completed"},
	})

	var streamed strings.Builder
	var toolStarts, toolEnds []llmtypes.StreamChunk
	var blockEnds []llmtypes.StreamChunk
	resp, err := (&CodexCLIAdapter{}).consumeAppTurn(ctx, &codexAppSession{owner: "sess-1", threadID: "thread"}, r, "thread", "turn", func(ch llmtypes.StreamChunk) {
		switch ch.Type {
		case llmtypes.StreamChunkTypeContent:
			streamed.WriteString(ch.Content)
		case llmtypes.StreamChunkTypeToolCallStart:
			toolStarts = append(toolStarts, ch)
		case llmtypes.StreamChunkTypeToolCallEnd:
			toolEnds = append(toolEnds, ch)
		case llmtypes.StreamChunkTypeAssistantBlock:
			if ch.Metadata[llmtypes.AssistantBlockPhaseMetadataKey] == "end" {
				blockEnds = append(blockEnds, ch)
			}
		}
	})
	if err != nil {
		t.Fatalf("consumeAppTurn error = %v", err)
	}

	wantWorkspacePath := "Crew/proj-1/_files/outputs/generated-images/sunset_logo.png"
	savedFile := filepath.Join(targetDir, "sunset_logo.png")
	gotBytes, err := os.ReadFile(savedFile)
	if err != nil {
		t.Fatalf("expected persisted file at %q: %v", savedFile, err)
	}
	if !bytes.Equal(gotBytes, testCodexPNGBytes) {
		t.Fatalf("persisted bytes mismatch")
	}

	if len(toolStarts) != 1 || toolStarts[0].ToolName != "image_gen" {
		t.Fatalf("toolStarts = %+v, want 1 image_gen", toolStarts)
	}
	if len(toolEnds) != 1 || toolEnds[0].ToolName != "image_gen" {
		t.Fatalf("toolEnds = %+v, want 1 image_gen", toolEnds)
	}
	if !strings.Contains(toolEnds[0].ToolResult, wantWorkspacePath) {
		t.Fatalf("toolEnd result missing workspace_path: %q", toolEnds[0].ToolResult)
	}
	if strings.Contains(toolEnds[0].ToolResult, base64.StdEncoding.EncodeToString(testCodexPNGBytes)) {
		t.Fatalf("toolEnd result must not leak raw base64: %q", toolEnds[0].ToolResult)
	}

	wantReply := "Created at " + wantWorkspacePath + ".\n\n![Generated image](" + wantWorkspacePath + ")"
	if resp.Choices[0].Content != wantReply {
		t.Fatalf("final content = %q, want %q", resp.Choices[0].Content, wantReply)
	}
	if strings.Contains(streamed.String(), srcPath) {
		t.Fatalf("streamed output leaked temp path %q: %q", srcPath, streamed.String())
	}
	if !strings.Contains(streamed.String(), "![Generated image]("+wantWorkspacePath+")") {
		t.Fatalf("streamed output missing appended markdown: %q", streamed.String())
	}
	if len(blockEnds) < 1 || strings.Contains(blockEnds[0].Content, srcPath) {
		t.Fatalf("assistant block end leaked temp path: %+v", blockEnds)
	}
}

func TestCodexAppServerImageGenerationAlreadyEmbeddedNoDuplicate(t *testing.T) {
	srcPath := filepath.Join(t.TempDir(), "banner.png")
	if err := os.WriteFile(srcPath, testCodexPNGBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	target := llmtypes.CodingAgentGeneratedImagesTarget{
		Dir:             filepath.Join(t.TempDir(), "generated-images"),
		WorkspacePrefix: "Chats/generated-images",
	}
	ctx := llmtypes.WithCodingAgentGeneratedImagesTarget(context.Background(), target)

	r := &codexRPC{events: make(chan codexRPCMessage, 10), done: make(chan struct{})}
	send := func(method string, payload map[string]any) {
		payload["threadId"] = "thread"
		payload["turnId"] = "turn"
		raw, _ := json.Marshal(payload)
		r.events <- codexRPCMessage{Method: method, Params: raw}
	}

	send("item/completed", map[string]any{
		"item": map[string]any{
			"id":        "img-2",
			"type":      "imageGeneration",
			"status":    "completed",
			"savedPath": srcPath,
		},
	})
	markdown := "Here it is:\n\n![Banner](file://" + srcPath + ")"
	send("item/agentMessage/delta", map[string]any{
		"itemId": "msg-1",
		"delta":  "Here it is:\n\n![Banner](file://" + srcPath[:len(srcPath)/2],
	})
	send("item/agentMessage/delta", map[string]any{
		"itemId": "msg-1",
		"delta":  srcPath[len(srcPath)/2:] + ")",
	})
	send("item/completed", map[string]any{
		"item": map[string]any{
			"id":    "msg-1",
			"type":  "agentMessage",
			"phase": "final_answer",
			"text":  markdown,
		},
	})
	send("turn/completed", map[string]any{
		"turn": map[string]any{"id": "turn", "status": "completed"},
	})

	var streamed strings.Builder
	resp, err := (&CodexCLIAdapter{}).consumeAppTurn(ctx, &codexAppSession{owner: "sess-2", threadID: "thread"}, r, "thread", "turn", func(ch llmtypes.StreamChunk) {
		if ch.Type == llmtypes.StreamChunkTypeContent {
			streamed.WriteString(ch.Content)
		}
	})
	if err != nil {
		t.Fatalf("consumeAppTurn error = %v", err)
	}
	want := "Here it is:\n\n![Banner](Chats/generated-images/banner.png)"
	if resp.Choices[0].Content != want {
		t.Fatalf("final = %q, want %q", resp.Choices[0].Content, want)
	}
	if streamed.String() != want {
		t.Fatalf("streamed = %q, want %q", streamed.String(), want)
	}
}

func TestCodexAppServerImageGenerationBase64ResultFallback(t *testing.T) {
	targetDir := filepath.Join(t.TempDir(), "generated-images")
	target := llmtypes.CodingAgentGeneratedImagesTarget{
		Dir:             targetDir,
		WorkspacePrefix: "Chats/generated-images",
	}
	ctx := llmtypes.WithCodingAgentGeneratedImagesTarget(context.Background(), target)

	r := &codexRPC{events: make(chan codexRPCMessage, 10), done: make(chan struct{})}
	send := func(method string, payload map[string]any) {
		payload["threadId"] = "thread"
		payload["turnId"] = "turn"
		raw, _ := json.Marshal(payload)
		r.events <- codexRPCMessage{Method: method, Params: raw}
	}

	b64 := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testCodexPNGBytes)
	send("item/completed", map[string]any{
		"item": map[string]any{
			"id":           "img-b64",
			"generationId": "gen_42",
			"type":         "imageGeneration",
			"status":       "completed",
			"result":       b64,
		},
	})
	send("item/completed", map[string]any{
		"item": map[string]any{
			"id":    "msg-1",
			"type":  "agentMessage",
			"phase": "final_answer",
			"text":  "Done.",
		},
	})
	send("turn/completed", map[string]any{
		"turn": map[string]any{"id": "turn", "status": "completed"},
	})

	resp, err := (&CodexCLIAdapter{}).consumeAppTurn(ctx, &codexAppSession{owner: "sess-3", threadID: "thread"}, r, "thread", "turn", func(llmtypes.StreamChunk) {})
	if err != nil {
		t.Fatalf("consumeAppTurn error = %v", err)
	}
	wantPath := "Chats/generated-images/gen_42.png"
	if resp.Choices[0].Content != "Done.\n\n![Generated image]("+wantPath+")" {
		t.Fatalf("final = %q", resp.Choices[0].Content)
	}
	got, err := os.ReadFile(filepath.Join(targetDir, "gen_42.png"))
	if err != nil || !bytes.Equal(got, testCodexPNGBytes) {
		t.Fatalf("persisted base64 file mismatch: err=%v len=%d", err, len(got))
	}
}

func TestCodexAppServerImageGenerationNoTargetSkipsCleanly(t *testing.T) {
	r := &codexRPC{events: make(chan codexRPCMessage, 10), done: make(chan struct{})}
	send := func(method string, payload map[string]any) {
		payload["threadId"] = "thread"
		payload["turnId"] = "turn"
		raw, _ := json.Marshal(payload)
		r.events <- codexRPCMessage{Method: method, Params: raw}
	}

	send("item/completed", map[string]any{
		"item": map[string]any{
			"id":        "img-notarget",
			"type":      "imageGeneration",
			"status":    "completed",
			"savedPath": "/tmp/nowhere.png",
		},
	})
	send("item/completed", map[string]any{
		"item": map[string]any{
			"id":    "msg-1",
			"type":  "agentMessage",
			"phase": "final_answer",
			"text":  "Plain reply.",
		},
	})
	send("turn/completed", map[string]any{
		"turn": map[string]any{"id": "turn", "status": "completed"},
	})

	resp, err := (&CodexCLIAdapter{}).consumeAppTurn(context.Background(), &codexAppSession{owner: "sess-4", threadID: "thread"}, r, "thread", "turn", func(llmtypes.StreamChunk) {})
	if err != nil {
		t.Fatalf("consumeAppTurn error = %v", err)
	}
	if resp.Choices[0].Content != "Plain reply." {
		t.Fatalf("final = %q, want %q", resp.Choices[0].Content, "Plain reply.")
	}
}
