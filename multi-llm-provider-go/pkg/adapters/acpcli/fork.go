package acpcli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// ErrForkUnsupported means the chat has no running ACP session that advertises
// standard ACP session/fork (sessionCapabilities.fork).
var ErrForkUnsupported = errors.New("ACP session/fork is not available on this session")

var (
	forkCallTimeout  = 15 * time.Second
	forkCloseTimeout = 5 * time.Second
)

// AgentSessionCanFork reports whether owner runs agentID in a live ACP process
// that advertised sessionCapabilities.fork.
func AgentSessionCanFork(owner, agentID string) bool {
	sessions.Lock()
	s := sessions.m[owner]
	sessions.Unlock()
	if s == nil || s.agent.ID != agentID || s.caps.SessionCapabilities.Fork == nil {
		return false
	}
	select {
	case <-s.rpc.done:
		return false
	default:
		return s.currentSessionID() != ""
	}
}

// ForkAgentSession asks owner's running ACP process to branch its active native
// session via standard ACP session/fork (#5593). It is safe to call while a turn
// is running: the JSON-RPC connection multiplexes responses and the active turn
// ignores updates for other session IDs.
//
// If expectedNativeID is non-empty and does not match the running session's
// native ID, ForkAgentSession returns ErrForkUnsupported rather than branching a
// different conversation. When the agent also advertises sessionCapabilities.close,
// the newly forked session is closed on the source process immediately so the
// forked tab's own process can load it cleanly without sharing a writer.
func ForkAgentSession(ctx context.Context, owner, agentID, expectedNativeID, workdir string) (string, error) {
	sessions.Lock()
	s := sessions.m[owner]
	sessions.Unlock()
	if s == nil || s.agent.ID != agentID {
		return "", ErrForkUnsupported
	}
	select {
	case <-s.rpc.done:
		return "", ErrForkUnsupported
	default:
	}
	if s.caps.SessionCapabilities.Fork == nil {
		return "", ErrForkUnsupported
	}
	sourceID := s.currentSessionID()
	if sourceID == "" {
		return "", ErrForkUnsupported
	}
	if want := strings.TrimSpace(expectedNativeID); want != "" && sourceID != want {
		log.Printf("[ACP_CLI] session=%s agent=%s action=fork_skipped reason=native_session_mismatch active=%s expected=%s", owner, agentID, sourceID, want)
		return "", ErrForkUnsupported
	}
	cwd := strings.TrimSpace(workdir)
	if cwd == "" {
		cwd = s.workdir
	}
	callCtx, cancel := context.WithTimeout(ctx, forkCallTimeout)
	defer cancel()
	var forked sessionSetup
	params := map[string]any{
		"sessionId":  sourceID,
		"cwd":        cwd,
		"mcpServers": []any{},
	}
	if err := s.rpc.call(callCtx, "session/fork", params, &forked); err != nil {
		log.Printf("[ACP_CLI] session=%s agent=%s action=fork_failed source_native=%s err=%q", owner, agentID, sourceID, err.Error())
		return "", err
	}
	forkID := strings.TrimSpace(forked.SessionID)
	if forkID == "" || forkID == sourceID {
		log.Printf("[ACP_CLI] session=%s agent=%s action=fork_failed source_native=%s reason=invalid_fork_id", owner, agentID, sourceID)
		return "", fmt.Errorf("%s returned an invalid forked session id", s.agent.Label)
	}
	if s.caps.SessionCapabilities.Close != nil {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), forkCloseTimeout)
		if err := s.rpc.call(closeCtx, "session/close", map[string]any{"sessionId": forkID}, nil); err != nil {
			log.Printf("[ACP_CLI] session=%s agent=%s action=fork_close_failed fork_native=%s err=%q", owner, agentID, forkID, err.Error())
		}
		cancelClose()
	}
	log.Printf("[ACP_CLI] session=%s agent=%s action=forked source_native=%s fork_native=%s", owner, agentID, sourceID, forkID)
	return forkID, nil
}
