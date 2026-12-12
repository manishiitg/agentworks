package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	mcpagent "github.com/manishiitg/mcpagent/agent"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
)

func newSingleUserAgyForkFixture(t *testing.T, convKey, nativeID, connectionID string) (*externalToolsFixture, ProductConversationRecord, context.Context) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "agy-cli")
	f, _ := newExternalCrewCommandFixture(t)
	// Switch to single-user local Mac mode so crewProgramStore resolves the shared account store.
	t.Setenv("MULTI_USER_MODE", "")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	clearCrewOwnerCache := func() {
		crewOwners.mu.Lock()
		delete(crewOwners.entries, "Crew/test-team")
		crewOwners.mu.Unlock()
	}
	clearCrewOwnerCache()
	t.Cleanup(clearCrewOwnerCache)
	owners := withProjectOwnerRegistry(t)
	if err := owners.Register(projectOwnerRecord{Product: "work", Folder: "test-team", ProjectID: "team", OwnerID: "default", Shared: true}); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "default"})
	profile, err := f.api.agentProfiles.Resolve("work", 0, "default")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ctx, "default", profile, convKey)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "default", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	private, ok := resolveLocalWorkflowDir(parent.WorkspacePath)
	if !ok {
		t.Fatal("missing private history root")
	}
	historyFile := filepath.Join(private, "builder", "conversation", time.Now().Format("2006-01-02"), chatHistoryConversationFileName(parent.SessionID))
	if err := os.MkdirAll(filepath.Dir(historyFile), 0700); err != nil {
		t.Fatal(err)
	}
	origRuntime := ChatHistoryAgentRuntime{
		Provider:          "agy-cli",
		ModelID:           "gemini-4-neon-high",
		ExternalSessionID: nativeID,
		ResumeSupported:   true,
		AgentSessionHandle: &mcpagent.AgentSessionHandle{
			ConnectionID: connectionID,
			SessionID:    parent.SessionID,
			OwnerID:      parent.SessionID,
			Scope:        "coding_agent",
			Provider: llmtypes.CodingProviderSessionHandle{
				Provider:        "agy-cli",
				Transport:       llmtypes.CodingProviderTransportACP,
				NativeFormat:    "agy-conversation",
				NativeSessionID: nativeID,
				Model:           "gemini-4-neon-high",
			},
		},
	}
	raw, err := json.Marshal(map[string]any{
		"session_id":           parent.SessionID,
		"conversation_history": []any{},
		"runtime":              origRuntime,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(historyFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	parent.Provider = "agy-cli"
	parent.ModelID = "gemini-4-neon-high"
	parent.ConnectionID = connectionID
	return f, parent, ctx
}

func TestForkAgyACPNativeUsesSessionForkWhenSharedStoreMatches(t *testing.T) {
	f, parent, ctx := newSingleUserAgyForkFixture(t, "team:chat:agy-live-src", "11111111-aaaa-4bbb-8ccc-222222222222", "")
	origOS, origSeatbelt := cliHostOS, cliSeatbeltAvailable
	cliHostOS = "darwin"
	cliSeatbeltAvailable = func() bool { return true }
	t.Cleanup(func() { cliHostOS, cliSeatbeltAvailable = origOS, origSeatbelt })

	prevCan, prevFork := agyACPSessionCanFork, agyACPForkSession
	t.Cleanup(func() { agyACPSessionCanFork, agyACPForkSession = prevCan, prevFork })

	var calledOwner, calledExpected, calledCWD string
	agyACPSessionCanFork = func(owner string) bool { return owner == parent.SessionID }
	agyACPForkSession = func(_ context.Context, owner, expectedNativeID, workdir string) (string, error) {
		calledOwner, calledExpected, calledCWD = owner, expectedNativeID, workdir
		return "99999999-aaaa-4bbb-8ccc-888888888888", nil
	}

	req := httptest.NewRequest("POST", "/", nil).WithContext(ctx)
	dest := ProductConversationRecord{
		SessionID:     "agy-fork-dest",
		Provider:      "agy-cli",
		ModelID:       "gemini-4-neon-high",
		WorkspacePath: parent.WorkspacePath,
	}

	got, err := f.api.forkCrewNativeRuntimeCut(req, parent, dest, forkCutPoint{})
	if err != nil || got == nil {
		t.Fatalf("forkCrewNativeRuntimeCut failed: runtime=%+v err=%v", got, err)
	}
	if calledOwner != parent.SessionID || calledExpected != "11111111-aaaa-4bbb-8ccc-222222222222" || calledCWD == "" {
		t.Fatalf("unexpected ForkAgyACPSession call: owner=%q expected=%q cwd=%q", calledOwner, calledExpected, calledCWD)
	}
	if got.ExternalSessionID != "99999999-aaaa-4bbb-8ccc-888888888888" {
		t.Fatalf("ExternalSessionID = %q, want forked id", got.ExternalSessionID)
	}
	if got.AgentSessionHandle == nil || got.AgentSessionHandle.Provider.NativeSessionID != "99999999-aaaa-4bbb-8ccc-888888888888" {
		t.Fatalf("AgentSessionHandle = %+v, want forked native id", got.AgentSessionHandle)
	}
	if got.AgentSessionHandle.Provider.Transport != llmtypes.CodingProviderTransportACP || !got.ResumeSupported {
		t.Fatalf("unexpected runtime handle: %+v", got)
	}
}

func TestForkAgyACPNativeSkipsWhenTruncatedOrDifferentAccountAndFallsBackOnError(t *testing.T) {
	f, parent, ctx := newSingleUserAgyForkFixture(t, "team:chat:agy-fallback-src", "11111111-aaaa-4bbb-8ccc-222222222222", "")
	origOS, origRunner, origShellWrap, origSeatbelt := cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable, cliSeatbeltAvailable
	cliHostOS = "darwin"
	cliSeatbeltAvailable = func() bool { return true }
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return true, "ok" }
	t.Cleanup(func() {
		cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable, cliSeatbeltAvailable = origOS, origRunner, origShellWrap, origSeatbelt
	})

	prevCan, prevFork := agyACPSessionCanFork, agyACPForkSession
	t.Cleanup(func() { agyACPSessionCanFork, agyACPForkSession = prevCan, prevFork })

	calls := 0
	agyACPSessionCanFork = func(owner string) bool { return owner == parent.SessionID }
	agyACPForkSession = func(_ context.Context, _, _, _ string) (string, error) {
		calls++
		return "", acpcli.ErrForkUnsupported
	}

	req := httptest.NewRequest("POST", "/", nil).WithContext(ctx)
	dest := ProductConversationRecord{
		SessionID:     "agy-fork-dest-2",
		Provider:      "agy-cli",
		ModelID:       "gemini-4-neon-high",
		WorkspacePath: parent.WorkspacePath,
	}

	// 1. Truncated fork-from-point must skip ACP session/fork (never calls it) and fall through to SQLite cut.
	if _, err := f.api.forkCrewNativeRuntimeCut(req, parent, dest, forkCutPoint{truncated: true, cutText: "Second", cutFromEnd: 1}); err == nil {
		t.Fatal("expected SQLite export error when no .db exists")
	}
	if calls != 0 {
		t.Fatalf("truncated fork called ACP session/fork %d times, want 0", calls)
	}

	// 2. Different account connection must skip ACP session/fork.
	otherAcct := dest
	otherAcct.ConnectionID = "acct-other"
	if _, err := f.api.forkCrewNativeRuntimeCut(req, parent, otherAcct, forkCutPoint{}); err == nil {
		t.Fatal("expected fallback error when no .db exists")
	}
	if calls != 0 {
		t.Fatalf("different-account fork called ACP session/fork %d times, want 0", calls)
	}

	// 3. Confined Linux server per-session private stores differ (sourceStore != destStore), so ACP session/fork is skipped.
	cliHostOS = "linux"
	cliLandlockRunner = func() (string, bool) { return "/usr/lib/agentworks/landlock-run", true }
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if _, err := f.api.forkCrewNativeRuntimeCut(req, parent, dest, forkCutPoint{}); err == nil {
		t.Fatal("expected SQLite export error on confined Linux when no .db exists")
	}
	if calls != 0 {
		t.Fatalf("confined Linux fork called ACP session/fork %d times, want 0", calls)
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	cliHostOS, cliLandlockRunner = "darwin", origRunner

	// 4. When ACP session/fork returns an error, it falls back cleanly to SQLite export (which here fails because no .db exists).
	_, err := f.api.forkCrewNativeRuntimeCut(req, parent, dest, forkCutPoint{})
	if err == nil || errors.Is(err, acpcli.ErrForkUnsupported) {
		t.Fatalf("expected SQLite fallback error after ACP fork error, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 ACP session/fork attempt before fallback, got %d", calls)
	}
}
