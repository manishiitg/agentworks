package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/server"
)

// The AgentWorks MCP server inside a Claude Code or Codex chat is this stdio
// process (`agentworks plugin mcp PROVIDER`), started once when the chat opens.
// When the agentworks file it was started from is replaced (an app update or a
// rebuilt source CLI), it re-execs the new file in place between requests, so
// the open chat gets the new tools and handlers without /mcp or a restart.
// The new process restores the session from the old one's handshake and tells
// the client its tool list changed.

const (
	mcpResumeEnv        = "AGENTWORKS_MCP_RESUME"
	mcpReloadInitID     = "agentworks-reload-init"
	mcpReloadMaxPending = 128 << 10 // unread input carried in the environment (macOS ARG_MAX is 1 MiB)
	mcpReloadEvery      = 30 * time.Second
	mcpReloadSettle     = 2 * time.Second // a file still being written is not started
	mcpReloadQuiet      = 300 * time.Millisecond
)

// mcpResumeState is what the old process hands to the new one.
type mcpResumeState struct {
	From        string `json:"from"`
	Init        []byte `json:"init,omitempty"`        // the client's initialize request
	Initialized []byte `json:"initialized,omitempty"` // its notifications/initialized
	Pending     []byte `json:"pending,omitempty"`     // input read but not yet handed to the server
}

type mcpReloader struct {
	provider, version, exe string
	started                os.FileInfo
	in                     *os.File // stdin with read deadlines, so the pump is never inside a read when it re-execs
	out                    *mcpReloadWriter
	logf                   func(format string, args ...any)
	probe                  func(exe string) (string, error) // runs the new file and returns its version
	exec                   func(exe string, env []string) error

	buf               []byte
	lastLine          time.Time
	lastCheck         time.Time
	target            os.FileInfo
	targetVersion     string
	refused           os.FileInfo
	init, initialized []byte
}

// serveMCPStdio serves the plugin MCP server on stdio and reloads it when the
// agentworks file is replaced. Where stdin cannot be read with deadlines
// (Windows, a terminal), it serves exactly as before without reloading.
func serveMCPStdio(ctx context.Context, s *server.MCPServer, o *options, root, provider string) error {
	logf := func(format string, args ...any) { mcpLog(o.stderr, root, format, args...) }
	logf("event=start version=%q provider=%s pid=%d", cliVersionLabel(), provider, os.Getpid())
	state, resumed := takeMCPResumeState()
	exe, err := os.Executable()
	var started os.FileInfo
	if err == nil {
		started, err = os.Stat(exe)
	}
	in, ok := reloadableStdin(o.stdin)
	if err != nil || !ok {
		return server.NewStdioServer(s).Listen(ctx, o.stdin, o.stdout)
	}
	r := &mcpReloader{provider: provider, version: cliVersionLabel(), exe: exe, started: started, in: in, out: newMCPReloadWriter(o.stdout), logf: logf, probe: mcpReloadProbe, exec: execMCPReload}
	var resume *mcpResumeState
	if resumed {
		resume = &state
	}
	return r.serve(ctx, s, resume)
}

func (r *mcpReloader) serve(ctx context.Context, s *server.MCPServer, resume *mcpResumeState) error {
	reader, writer := io.Pipe()
	served := make(chan error, 1)
	go func() { served <- server.NewStdioServer(s).Listen(ctx, reader, r.out) }()
	if resume != nil {
		r.resume(*resume, writer)
	}
	// Closing with nil ends the server's input with EOF, as stdin closing did.
	go func() { _ = writer.CloseWithError(r.pump(ctx, writer)) }()
	return <-served
}

// resume replays the client's handshake into the new server (its reply is not
// sent; the client already has one), then announces the changed tool list.
func (r *mcpReloader) resume(state mcpResumeState, toServer io.Writer) {
	if len(state.Init) > 0 {
		if line, err := withJSONRPCID(state.Init, mcpReloadInitID); err == nil {
			done := r.out.drop(strconv.Quote(mcpReloadInitID))
			if _, err = toServer.Write(line); err == nil {
				select {
				case <-done:
				case <-time.After(5 * time.Second):
				}
			}
		}
		r.init = state.Init
	}
	if len(state.Initialized) > 0 {
		_, _ = toServer.Write(state.Initialized)
		r.initialized = state.Initialized
		_, _ = r.out.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n"))
	}
	r.buf = state.Pending
	r.logf("event=reload from=%q to=%q provider=%s outcome=reloaded reason=program_replaced pending_bytes=%d", state.From, r.version, r.provider, len(state.Pending))
}

// pump hands complete input lines to the server and checks for a replaced
// program before each request and on an idle timer.
func (r *mcpReloader) pump(ctx context.Context, toServer io.Writer) error {
	chunk := make([]byte, 64<<10)
	for {
		for {
			i := bytes.IndexByte(r.buf, '\n')
			if i < 0 {
				break
			}
			line := r.buf[:i+1]
			id, method := jsonRPCHead(line)
			if id != "" && method != "" && method != "initialize" && r.due(true) {
				r.reload() // returns only when it did not re-exec; the old program serves this request
			}
			switch method {
			case "initialize":
				r.init = append([]byte(nil), line...)
			case "notifications/initialized":
				r.initialized = append([]byte(nil), line...)
			}
			r.out.observe(line, true)
			if _, err := toServer.Write(line); err != nil {
				return err
			}
			r.buf = r.buf[i+1:]
			r.lastLine = time.Now()
		}
		if r.due(false) {
			r.reload()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = r.in.SetReadDeadline(time.Now().Add(time.Second))
		n, err := r.in.Read(chunk)
		r.buf = append(r.buf, chunk[:n]...)
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				continue
			}
			if len(r.buf) > 0 { // a final message without a newline
				if _, werr := toServer.Write(r.buf); werr != nil {
					return werr
				}
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// due reports whether a checked new program is ready and the server is idle.
func (r *mcpReloader) due(onRequest bool) bool {
	if r.target == nil {
		now := time.Now()
		if !onRequest && now.Sub(r.lastCheck) < mcpReloadEvery {
			return false
		}
		r.lastCheck = now
		info, err := os.Stat(r.exe)
		if err != nil || sameMCPProgram(info, r.started) || r.refused != nil && sameMCPProgram(info, r.refused) {
			return false
		}
		if now.Sub(info.ModTime()) < mcpReloadSettle {
			r.lastCheck = now.Add(time.Second - mcpReloadEvery) // look again shortly
			return false
		}
		version, err := r.probe(r.exe)
		if err != nil {
			r.refused = info
			r.logf("event=reload from=%q to=unknown provider=%s outcome=kept_old reason=new_program_failed detail=%.200q", r.version, r.provider, err.Error())
			return false
		}
		if version == r.version && !strings.HasPrefix(version, "dev") {
			r.started = info // the same release reinstalled
			return false
		}
		r.target, r.targetVersion = info, version
	}
	return len(r.buf) <= mcpReloadMaxPending && time.Since(r.lastLine) >= mcpReloadQuiet && r.out.idle()
}

// reload re-execs the new program with the session state. It returns only when
// it did not: a request or reply was still under way, or the exec failed.
func (r *mcpReloader) reload() {
	raw, err := json.Marshal(mcpResumeState{From: r.version, Init: r.init, Initialized: r.initialized, Pending: r.buf})
	if err != nil {
		return
	}
	env := append(withoutEnv(os.Environ(), mcpResumeEnv), mcpResumeEnv+"="+string(raw))
	r.out.mu.Lock()
	if len(r.out.pending) > 0 {
		r.out.mu.Unlock()
		return
	}
	err = r.exec(r.exe, env) // holding the output lock: nothing is half written when the process is replaced
	r.out.mu.Unlock()
	r.refused, r.target = r.target, nil
	r.logf("event=reload from=%q to=%q provider=%s outcome=kept_old reason=exec_failed detail=%.200q", r.version, r.targetVersion, r.provider, fmt.Sprint(err))
}

// sameMCPProgram reports whether a file is still the one a process started from.
func sameMCPProgram(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size()
}

func mcpReloadProbe(exe string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--json", "version")
	cmd.Env = withoutEnv(os.Environ(), mcpResumeEnv)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	var v struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(out, &v) != nil || v.Version == "" {
		return "", errors.New("the new agentworks program did not report its version")
	}
	return v.Version, nil
}

func takeMCPResumeState() (mcpResumeState, bool) {
	raw, ok := os.LookupEnv(mcpResumeEnv)
	if !ok {
		return mcpResumeState{}, false
	}
	_ = os.Unsetenv(mcpResumeEnv)
	var state mcpResumeState
	if json.Unmarshal([]byte(raw), &state) != nil {
		return mcpResumeState{}, false
	}
	return state, true
}

func withoutEnv(env []string, name string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// jsonRPCHead returns a message's id (raw JSON, "" when absent) and method.
func jsonRPCHead(line []byte) (string, string) {
	var head struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if json.Unmarshal(line, &head) != nil {
		return "", ""
	}
	id := string(bytes.TrimSpace(head.ID))
	if id == "null" {
		id = ""
	}
	return id, head.Method
}

func withJSONRPCID(line []byte, id string) ([]byte, error) {
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil, err
	}
	msg["id"] = json.RawMessage(strconv.Quote(id))
	out, err := json.Marshal(msg)
	return append(out, '\n'), err
}

// mcpReloadWriter writes the server's output and tracks requests under way in
// either direction, so a reload never drops a reply.
type mcpReloadWriter struct {
	mu      sync.Mutex
	w       io.Writer
	pending map[string]bool
	partial []byte
	dropID  string
	dropped chan struct{}
}

func newMCPReloadWriter(w io.Writer) *mcpReloadWriter {
	return &mcpReloadWriter{w: w, pending: map[string]bool{}}
}

func (w *mcpReloadWriter) drop(id string) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dropID, w.dropped = id, make(chan struct{})
	return w.dropped
}

func (w *mcpReloadWriter) idle() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.pending) == 0
}

func (w *mcpReloadWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dropID != "" && len(w.partial) == 0 && bytes.HasSuffix(p, []byte("\n")) {
		if id, method := jsonRPCHead(p); method == "" && id == w.dropID {
			w.dropID = ""
			close(w.dropped)
			return len(p), nil
		}
	}
	n, err := w.w.Write(p)
	w.partial = append(w.partial, p[:n]...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		w.track(w.partial[:i], false)
		w.partial = w.partial[i+1:]
	}
	if len(w.partial) == 0 {
		w.partial = nil
	}
	return n, err
}

// observe records an incoming line (from the client).
func (w *mcpReloadWriter) observe(line []byte, incoming bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.track(line, incoming)
}

func (w *mcpReloadWriter) track(line []byte, incoming bool) {
	id, method := jsonRPCHead(line)
	if id == "" {
		return
	}
	mine, theirs := "server:"+id, "client:"+id
	if incoming {
		mine, theirs = theirs, mine
	}
	if method != "" {
		w.pending[mine] = true // a request this side sent waits for the other side's reply
	} else {
		delete(w.pending, theirs)
	}
}

func mcpLog(stderr io.Writer, root, format string, args ...any) {
	line := "[AGENTWORKS_MCP] " + fmt.Sprintf(format, args...)
	if stderr != nil {
		fmt.Fprintln(stderr, line)
	}
	if root == "" {
		return
	}
	if f, err := os.OpenFile(filepath.Join(root, "bridge.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006/01/02 15:04:05"), line)
		f.Close()
	}
}
