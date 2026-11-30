package acpcli

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A stopped turn the agent answered in time must not leave its kill timer behind: the next message reuses the
// process, and the old timer would kill that turn ("agent did not stop in time").
func TestACPAnsweredCancelLeavesNoKillTimer(t *testing.T) {
	wait := cancelWait
	cancelWait = 100 * time.Millisecond
	t.Cleanup(func() { cancelWait = wait })
	var logs syncBuffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	workdir, owner := t.TempDir(), "chat-cancel-timer"
	peer := installReplay(t, "cancel", workdir)
	adapter, err := NewAdapter("grok", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := make(chan llmtypes.StreamChunk, 256)
	done := make(chan error, 1)
	go func() {
		_, err := adapter.GenerateContent(ctx, human("hello"), WithInteractiveSessionID(owner), WithWorkingDir(workdir), llmtypes.WithStreamingChan(stream))
		done <- err
	}()
	for finished := false; !finished; {
		select {
		case c := <-stream:
			if c.Type == llmtypes.StreamChunkTypeContent {
				cancel()
			}
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			finished = true
		case <-time.After(10 * time.Second):
			t.Fatal("turn did not finish")
		}
	}
	time.Sleep(4 * cancelWait)
	if strings.Contains(logs.String(), "reason=cancel_timeout") {
		t.Fatal("the ended turn's kill timer fired on the reused process")
	}
	CloseSession(owner)
	peer.wait(t)
}
