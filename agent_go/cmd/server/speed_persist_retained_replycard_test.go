package server

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/commands"
)

func TestChatSnapshotMessageKeyCompactAndTraceEnrichment(t *testing.T) {
	compact := json.RawMessage(`{"Role":"human","Parts":[{"Text":"hello world"}]}`)
	indented := json.RawMessage("{\n  \"Role\": \"human\",\n  \"Parts\": [\n    {\n      \"Text\": \"hello world\"\n    }\n  ]\n}")
	enriched := json.RawMessage(`{"Role":"human","Parts":[{"Text":"hello world"}],"trace_id":"t1","timestamp":"2026-11-30T00:00:00Z"}`)
	different := json.RawMessage(`{"Role":"human","Parts":[{"Text":"different"}]}`)

	var buf bytes.Buffer
	k1, err := chatSnapshotMessageKey(compact, &buf)
	if err != nil {
		t.Fatalf("compact key: %v", err)
	}
	k2, err := chatSnapshotMessageKey(indented, &buf)
	if err != nil {
		t.Fatalf("indented key: %v", err)
	}
	k3, err := chatSnapshotMessageKey(enriched, &buf)
	if err != nil {
		t.Fatalf("enriched key: %v", err)
	}
	k4, err := chatSnapshotMessageKey(different, &buf)
	if err != nil {
		t.Fatalf("different key: %v", err)
	}
	if k1 != k2 {
		t.Fatal("indented and compact messages produced different keys")
	}
	if k1 != k3 {
		t.Fatal("top-level trace enrichment changed message key")
	}
	if k1 == k4 {
		t.Fatal("distinct messages produced the same key")
	}

	aligned, err := alignChatHistories([]json.RawMessage{enriched}, []json.RawMessage{compact, different})
	if err != nil {
		t.Fatalf("alignChatHistories: %v", err)
	}
	if len(aligned) != 2 {
		t.Fatalf("expected 2 aligned messages, got %d", len(aligned))
	}
	if !bytes.Contains(aligned[0], []byte(`"trace_id":"t1"`)) {
		t.Fatalf("canonical trace enrichment was lost: %s", string(aligned[0]))
	}
}

func TestReplyCardCommandsCacheCoalescesAndCaches(t *testing.T) {
	orig := replyCardCommandsDiscoverFn
	defer func() {
		replyCardCommandsDiscoverFn = orig
		replyCardCommandsCache.Lock()
		clear(replyCardCommandsCache.entries)
		replyCardCommandsCache.Unlock()
	}()
	replyCardCommandsCache.Lock()
	clear(replyCardCommandsCache.entries)
	replyCardCommandsCache.Unlock()

	var calls atomic.Int32
	gate := make(chan struct{})
	replyCardCommandsDiscoverFn = func(apiURL, path string) ([]commands.Command, error) {
		calls.Add(1)
		<-gate
		return []commands.Command{{FolderName: "test-cmd"}}, nil
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := cachedReplyCardCommands("Crew/test-project")
			if len(got) != 1 || got[0].FolderName != "test-cmd" {
				t.Errorf("unexpected commands: %+v", got)
			}
		}()
	}
	time.Sleep(15 * time.Millisecond)
	close(gate)
	wg.Wait()

	// Follow-up warm call must hit cache without calling DiscoverCommandsAt again.
	got := cachedReplyCardCommands("Crew/test-project")
	if len(got) != 1 || got[0].FolderName != "test-cmd" {
		t.Fatalf("unexpected cached commands: %+v", got)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("expected 1 coalesced discovery call, got %d", n)
	}
}

func TestPrepareWorkflowRetainedDeliveryReusesResolvedProfile(t *testing.T) {
	api := &StreamingAPI{
		launchedAgentProfileKeyBySession: map[string]string{},
	}
	profile := &resolvedAgentProfile{}
	key := agentProfileSessionKey(profile)
	api.launchedAgentProfileKeyBySession["sess-1"] = key

	req := QueryRequest{AgentProfileID: "work"}
	compatible, runtimeChanged, err := api.prepareWorkflowRetainedDeliveryWithProfile(context.Background(), "sess-1", req, profile, true)
	if err != nil || !compatible || runtimeChanged {
		t.Fatalf("expected compatible=true runtimeChanged=false err=nil, got %v %v %v", compatible, runtimeChanged, err)
	}

	api.launchedAgentProfileKeyBySession["sess-1"] = key + "-different"
	compatible, runtimeChanged, err = api.prepareWorkflowRetainedDeliveryWithProfile(context.Background(), "sess-1", req, profile, true)
	if err != nil || compatible || runtimeChanged {
		t.Fatalf("expected compatible=false runtimeChanged=false err=nil, got %v %v %v", compatible, runtimeChanged, err)
	}
}
