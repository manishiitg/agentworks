package musecli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
)

// museMSPTestHost is a fake `muse serve` that answers each request with
// answer(method, params) as its result.
func museMSPTestHost(t *testing.T, answer func(method string, params map[string]any) any) *museRPC {
	t.Helper()
	toHost, hostIn := io.Pipe()
	fromHost, hostOut := io.Pipe()
	rpc := &museRPC{stdin: hostIn, pending: map[string]chan museRPCMessage{}, events: make(chan museRPCMessage, 8), done: make(chan struct{}), exited: make(chan struct{}), stop: func() {}}
	go rpc.read(fromHost)
	t.Cleanup(func() { rpc.finish(fmt.Errorf("test over")); _ = hostOut.Close() })
	go func() {
		in := bufio.NewScanner(toHost)
		in.Buffer(make([]byte, 0, 1<<20), 32<<20) // a video chunk line is several MB
		for in.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if json.Unmarshal(in.Bytes(), &req) != nil || len(req.ID) == 0 {
				continue
			}
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": answer(req.Method, req.Params)})
			_, _ = hostOut.Write(append(raw, '\n'))
		}
	}()
	return rpc
}

func museMSPTestSession(t *testing.T, owner string, rpc *museRPC) *museMSPSession {
	t.Helper()
	s := &museMSPSession{owner: owner, sessionID: "parent-1", rpc: rpc}
	museMSPSessions.Lock()
	museMSPSessions.m[owner] = s
	museMSPSessions.Unlock()
	t.Cleanup(func() { museMSPSessions.Lock(); delete(museMSPSessions.m, owner); museMSPSessions.Unlock() })
	return s
}

// A Muse command sent to the background is listed for the chat with its own
// Stop (task/stop); the running turn's foreground work is not (#4711).
func TestMuseMSPBackgroundCommandsListAndStop(t *testing.T) {
	stopped := make(chan map[string]any, 1)
	museMSPTestSession(t, "chat-tasks", museMSPTestHost(t, func(method string, params map[string]any) any {
		switch method {
		case "task/list":
			return map[string]any{"tasks": []map[string]any{
				{"taskId": "item-fg", "command": "go test ./...", "executionMode": "foreground", "status": "inProgress"},
				{"taskId": "item-bg", "command": "npm run dev", "executionMode": "background", "status": "inProgress", "startedAt": "2026-11-29T10:00:00Z"},
			}}
		case "task/stop":
			stopped <- params
		}
		return map[string]any{"status": "accepted"}
	}))
	commands := MuseBackgroundCommands("chat-tasks")
	if len(commands) != 1 || commands[0].ID != "item-bg" || commands[0].Label != "npm run dev" || commands[0].StartedAt.IsZero() {
		t.Fatalf("commands = %+v", commands)
	}
	if MuseBackgroundCommands("another-chat") != nil {
		t.Fatal("another chat saw this chat's commands")
	}
	if !StopMuseBackgroundCommand("chat-tasks", "item-bg") {
		t.Fatal("stop refused")
	}
	if got := <-stopped; got["sessionId"] != "parent-1" || got["taskId"] != "item-bg" {
		t.Fatalf("task/stop params = %v", got)
	}
}

// Muse trims a tool's output to its transcript budget (a fetched page: 4.7 KB
// shown of 116 KB stored); the chat shows the whole stored output (#4711).
func TestMuseMSPToolShowsItsWholeOutput(t *testing.T) {
	s := museMSPTestSession(t, "chat-output", museMSPTestHost(t, func(method string, params map[string]any) any {
		if method == "item/readOutput" && params["outputRef"] == "ref-1" && params["itemId"] == "item-1" {
			return map[string]any{"content": "aGVhZCBhbmQgdGhlIHdob2xlIHJlc3Q=", "encoding": "base64", "byteLen": 23, "offsetBytes": 0, "eof": true, "mediaType": "text/plain"}
		}
		return map[string]any{}
	}))
	item := museMSPItem{ItemID: "item-1", Kind: "toolCall", VisibleOutput: "head", OutputRef: &museMSPOutputRef{ID: "ref-1", ByteLen: 23, Availability: "available", MediaType: "text/plain"}}
	if got := museMSPFullOutput(context.Background(), s, item); got != "head and the whole rest" {
		t.Fatalf("output = %q", got)
	}
	item.OutputRef.Availability = "evicted"
	if got := museMSPFullOutput(context.Background(), s, item); got != "head" {
		t.Fatalf("unavailable output = %q", got)
	}
}
