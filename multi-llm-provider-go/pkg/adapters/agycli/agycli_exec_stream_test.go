package agycli

import (
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestAgyExecStreamEmitterLiveUpdates(t *testing.T) {
	var chunks []llmtypes.StreamChunk
	emitter := newAgyExecStreamEmitter(func(chunk llmtypes.StreamChunk) {
		chunks = append(chunks, chunk)
	})

	lines := []string{
		`{"event":"init","conversation_id":"conv-1"}`,
		`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"thinking","text_delta":"Checking bank login..."}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -la"}}}}`,
		// Repeated ACTIVE update for the same step_index must not duplicate ToolCallStart.
		`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -la"}}}}`,
		`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","duration_seconds":0.75,"tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -la"},"output":"total 4\n"}}}`,
		// MCP wrapper unwraps inner ToolName and Arguments, and handles DONE without prior ACTIVE.
		`{"event":"step_update","step_update":{"step_index":3,"state":"ERROR","step_type":"tool","tool_name":"call_mcp_tool","tool_info":{"name":"call_mcp_tool","parameters":{"ToolName":"browser","ServerName":"bridge","Arguments":{"action":"open","url":"https://example.com"}},"error":"navigation timed out"}}}`,
		`{"event":"step_update","step_update":{"step_index":4,"state":"ACTIVE","step_type":"agent_response","text_delta":"Downloaded statement."}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"Downloaded statement."}}`,
	}
	for _, line := range lines {
		emitter.consumeLine([]byte(line))
	}

	if emitter.streamedTools != 2 {
		t.Fatalf("streamedTools = %d, want 2", emitter.streamedTools)
	}
	if !emitter.streamedContent {
		t.Fatalf("expected streamedContent=true")
	}
	if len(chunks) != 6 {
		t.Fatalf("got %d chunks, want 6: %+v", len(chunks), chunks)
	}

	// 0: thinking
	if chunks[0].Type != llmtypes.StreamChunkTypeReasoning || chunks[0].Content != "Checking bank login..." {
		t.Fatalf("chunk[0] = %+v", chunks[0])
	}
	// 1: tool start (run_command)
	if chunks[1].Type != llmtypes.StreamChunkTypeToolCallStart || chunks[1].ToolCallID != "agy-step-2" || chunks[1].ToolName != "run_command" || chunks[1].ToolArgs != `{"CommandLine":"ls -la"}` {
		t.Fatalf("chunk[1] = %+v", chunks[1])
	}
	// 2: tool end (run_command)
	if chunks[2].Type != llmtypes.StreamChunkTypeToolCallEnd || chunks[2].ToolCallID != "agy-step-2" || chunks[2].ToolResult != "total 4\n" || chunks[2].ToolDuration != 750*time.Millisecond {
		t.Fatalf("chunk[2] = %+v", chunks[2])
	}
	// 3 & 4: unwrapped MCP tool start + error end
	if chunks[3].Type != llmtypes.StreamChunkTypeToolCallStart || chunks[3].ToolCallID != "agy-step-3" || chunks[3].ToolName != "browser" || chunks[3].ToolArgs != `{"action":"open","url":"https://example.com"}` {
		t.Fatalf("chunk[3] = %+v", chunks[3])
	}
	if chunks[4].Type != llmtypes.StreamChunkTypeToolCallEnd || chunks[4].ToolCallID != "agy-step-3" || chunks[4].ToolName != "browser" || chunks[4].ToolResult != "navigation timed out" {
		t.Fatalf("chunk[4] = %+v", chunks[4])
	}
	// 5: agent_response text_delta
	if chunks[5].Type != llmtypes.StreamChunkTypeContent || chunks[5].Content != "Downloaded statement." {
		t.Fatalf("chunk[5] = %+v", chunks[5])
	}
}
