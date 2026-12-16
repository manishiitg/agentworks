package mcpagent

import (
	"context"
	"github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"testing"
	"time"
)

// PLAT-746-990: a later account selection must not relabel an earlier stream.
func TestStatusLineKeepsGenerationAccountIdentity(t *testing.T) {
	listener := &recordingAgentEventListener{}
	a := &Agent{sessionID: "chat", listeners: []AgentEventListener{listener}, llmConfig: AgentLLMConfiguration{Primary: LLMModel{ConnectionID: "next-account"}}}
	sm := &streamingManager{accountConnectionID: "running-account", streamChan: make(chan llmtypes.StreamChunk, 1), streamingDone: make(chan bool, 1), startTime: time.Now()}
	sm.streamChan <- llmtypes.StreamChunk{Type: llmtypes.StreamChunkTypeStatusLine, StatusLine: &llmtypes.StatusLine{Provider: "codex-cli"}}
	close(sm.streamChan)
	go sm.processChunks(context.Background(), a)
	<-sm.streamingDone
	for _, event := range listener.events {
		if status, ok := event.Data.(*events.StreamingStatusLineEvent); ok {
			if status.ConnectionID != "running-account" {
				t.Fatalf("misattributed status: %q", status.ConnectionID)
			}
			return
		}
	}
	t.Fatal("status event missing")
}

func TestStartStreamingStampsDefaultGlobalAccount(t *testing.T) {
	a := &Agent{
		sessionID:       "chat",
		provider:        "claude-code",
		enableStreaming: true,
	}
	var opts []llmtypes.CallOption
	sm := a.startStreaming(context.Background(), 0, 1, &opts)
	if sm == nil {
		t.Fatal("expected streamingManager")
	}
	close(sm.streamChan)
	<-sm.streamingDone
	if sm.accountConnectionID != "global:claude-code" {
		t.Fatalf("default accountConnectionID = %q, want global:claude-code", sm.accountConnectionID)
	}

	a.llmConfig = AgentLLMConfiguration{Primary: LLMModel{ConnectionID: "personal-acct-1"}}
	opts = nil
	sm2 := a.startStreaming(context.Background(), 0, 2, &opts)
	if sm2 == nil {
		t.Fatal("expected streamingManager")
	}
	close(sm2.streamChan)
	<-sm2.streamingDone
	if sm2.accountConnectionID != "personal-acct-1" {
		t.Fatalf("explicit accountConnectionID = %q, want personal-acct-1", sm2.accountConnectionID)
	}
}
