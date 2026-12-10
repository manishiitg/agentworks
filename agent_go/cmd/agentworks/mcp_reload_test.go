//go:build !windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// An open chat's MCP process kept serving an older agentworks build after the
// command was updated, so a new tool argument never left the Mac (#6290). When
// its file is replaced, the process hands the session and the request it just
// read to the new program, which answers it with the new tools without a new
// handshake and asks the client to list tools again.
func TestReplacedProgramHandsMCPSessionToNewBuild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exe := filepath.Join(t.TempDir(), "agentworks")
	if err := os.WriteFile(exe, []byte("old build"), 0o755); err != nil {
		t.Fatal(err)
	}
	started, _ := os.Stat(exe)
	toolServer := func(names ...string) *server.MCPServer {
		s := server.NewMCPServer("test", "1", server.WithToolCapabilities(true))
		for _, name := range names {
			s.AddTool(mcp.NewTool(name), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return mcp.NewToolResultText("ok"), nil
			})
		}
		return s
	}
	lines := func(r io.Reader) <-chan string {
		ch := make(chan string, 16)
		go func() {
			scan := bufio.NewScanner(r)
			for scan.Scan() {
				ch <- scan.Text()
			}
			close(ch)
		}()
		return ch
	}
	next := func(ch <-chan string) string {
		select {
		case line := <-ch:
			return line
		case <-time.After(5 * time.Second):
			t.Fatal("no output from the MCP server")
			return ""
		}
	}

	// The process the chat started, from the old build.
	inR, inW, _ := os.Pipe()
	outR, outW := io.Pipe()
	execs := make(chan []string, 1)
	old := &mcpReloader{provider: "claude", version: "v1", exe: exe, started: started, in: inR, out: newMCPReloadWriter(outW), logf: t.Logf,
		probe: func(string) (string, error) { return "v2", nil },
		exec: func(_ string, env []string) error {
			execs <- env
			return errors.New("test does not replace the process")
		}}
	oldDone := make(chan error, 1)
	go func() { oldDone <- old.serve(ctx, toolServer("work_brief"), nil) }()
	oldOut := lines(outR)
	io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"example-client","version":"1"}}}`+"\n")
	if id, _ := jsonRPCHead([]byte(next(oldOut))); id != "1" {
		t.Fatalf("initialize reply id = %s", id)
	}
	io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")

	// The command is updated: a new file replaces the old one.
	if err := os.WriteFile(exe+".new", []byte("new build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(exe+".new", exe); err != nil {
		t.Fatal(err)
	}
	settled := time.Now().Add(-time.Minute)
	_ = os.Chtimes(exe, settled, settled)
	time.Sleep(mcpReloadQuiet + 100*time.Millisecond)
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	io.WriteString(inW, list)

	var env []string
	select {
	case env = <-execs:
	case <-time.After(5 * time.Second):
		t.Fatal("the replaced program was not started")
	}
	var state mcpResumeState
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, mcpResumeEnv+"="); ok {
			if err := json.Unmarshal([]byte(value), &state); err != nil {
				t.Fatal(err)
			}
		}
	}
	if state.From != "v1" || !strings.Contains(string(state.Init), `"initialize"`) || len(state.Initialized) == 0 || string(state.Pending) != list {
		t.Fatalf("handed-over session = %+v", state)
	}
	inW.Close()
	go func() {
		for range oldOut {
		}
	}()
	<-oldDone

	// The new build resumes on the same stdio with the state it was given.
	newIn, newInW, _ := os.Pipe()
	defer newInW.Close()
	newOutR, newOutW := io.Pipe()
	current, _ := os.Stat(exe)
	fresh := &mcpReloader{provider: "claude", version: "v2", exe: exe, started: current, in: newIn, out: newMCPReloadWriter(newOutW), logf: t.Logf,
		probe: old.probe, exec: old.exec}
	go func() { _ = fresh.serve(ctx, toolServer("work_brief", "chat_level"), &state) }()
	freshOut := lines(newOutR)
	if _, method := jsonRPCHead([]byte(next(freshOut))); method != "notifications/tools/list_changed" {
		t.Fatal("the new build did not announce its changed tools first (or leaked the replayed handshake reply)")
	}
	reply := next(freshOut)
	if id, _ := jsonRPCHead([]byte(reply)); id != "2" || !strings.Contains(reply, `"chat_level"`) {
		t.Fatalf("the pending request was not answered by the new build: %s", reply)
	}
}
