package server

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/terminals"
)

func TestRetainedSecretStateReuseAndRevocationTTL(t *testing.T) {
	resetRetainedSecretStatesForTest()
	t.Cleanup(resetRetainedSecretStatesForTest)

	api := &StreamingAPI{}
	selA := []string{"VLT_1__ALPHA", "VLT_1__BETA"}
	selB := []string{"VLT_1__ALPHA"}
	reqA := QueryRequest{SelectedFolder: "Crew/proj-s3", SelectedGlobalSecrets: &selA}
	reqB := QueryRequest{SelectedFolder: "Crew/proj-s3", SelectedGlobalSecrets: &selB}

	fpA, _ := api.turnSecretSelectionFingerprint(context.Background(), "sess-s3", "owner", reqA, nil, false)
	fpB, _ := api.turnSecretSelectionFingerprint(context.Background(), "sess-s3", "owner", reqB, nil, false)
	if fpA == fpB {
		t.Fatalf("expected different fingerprints for different selections, got %q", fpA)
	}

	now := time.Now()
	mutVer := currentSecretMutationVersion()

	// Without remote secrets, unchanged selection stays reusable even past 30s.
	recordSessionRetainedSecretState("sess-s3", fpA, mutVer, false, now.Add(-5*time.Minute))
	if ok, hasRemote, _, reason := canReuseSessionRetainedSecrets("sess-s3", fpA, now); !ok || hasRemote || reason != "unchanged" {
		t.Fatalf("expected local-only retained state reuse, got ok=%t hasRemote=%t reason=%q", ok, hasRemote, reason)
	}

	// Selection change invalidates reuse immediately.
	if ok, _, _, reason := canReuseSessionRetainedSecrets("sess-s3", fpB, now); ok || reason != "selection_changed" {
		t.Fatalf("expected selection_changed, got ok=%t reason=%q", ok, reason)
	}

	// Local/project/connection mutation invalidates reuse immediately.
	markSecretStateChanged()
	if ok, _, _, reason := canReuseSessionRetainedSecrets("sess-s3", fpA, now); ok || reason != "secrets_mutated" {
		t.Fatalf("expected secrets_mutated, got ok=%t reason=%q", ok, reason)
	}

	// With a remote Vault secret held, reuse is allowed strictly within the #5996 30s TTL
	// and forces synchronous revalidation once serverVaultSecretFresh elapses.
	mutVer = currentSecretMutationVersion()
	recordSessionRetainedSecretState("sess-s3", fpA, mutVer, true, now.Add(-10*time.Second))
	if ok, hasRemote, _, reason := canReuseSessionRetainedSecrets("sess-s3", fpA, now); !ok || !hasRemote || reason != "unchanged" {
		t.Fatalf("expected remote retained state reuse within 30s, got ok=%t hasRemote=%t reason=%q", ok, hasRemote, reason)
	}
	recordSessionRetainedSecretState("sess-s3", fpA, mutVer, true, now.Add(-serverVaultSecretFresh-time.Second))
	if ok, hasRemote, _, reason := canReuseSessionRetainedSecrets("sess-s3", fpA, now); ok || !hasRemote || reason != "remote_ttl_expired" {
		t.Fatalf("expected remote_ttl_expired after 30s (#5996), got ok=%t hasRemote=%t reason=%q", ok, hasRemote, reason)
	}
}

func TestHasRetainedLiveTargetCandidate(t *testing.T) {
	store := terminals.NewStore()
	api := &StreamingAPI{
		terminalStore: store,
	}
	if api.hasRetainedLiveTargetCandidate("sess-cold") {
		t.Fatal("expected cold session without tmux/session/agent to have no retained live target")
	}

	// Registering an active main coding-agent tmux makes it a live target candidate.
	snap, ok := store.UpsertStaticSnapshot("sess-warm", terminals.Snapshot{
		SessionID:     "sess-warm",
		OwnerID:       "main:sess-warm",
		ExecutionKind: "main_agent",
		Content:       "ready",
	})
	if !ok {
		t.Fatal("UpsertStaticSnapshot failed")
	}
	if _, ok := store.RebindLiveTmux(snap.TerminalID, "mlp-claude-code-sess-warm"); !ok {
		t.Fatal("RebindLiveTmux failed")
	}
	if !api.hasRetainedLiveTargetCandidate("sess-warm") {
		t.Fatal("expected live main coding tmux session to be detected as retained live target candidate")
	}
}

func TestServerVaultGetCapsHalfOpenProbeTimeout(t *testing.T) {
	resetDesktopProxyCircuitForTest(t)
	oldReqTimeout := serverVaultRequestTimeout
	oldHalfOpen := serverVaultHalfOpenProbeTimeout
	desktopProxyCooldown = 15 * time.Millisecond
	serverVaultRequestTimeout = 2 * time.Second
	serverVaultHalfOpenProbeTimeout = 60 * time.Millisecond
	t.Cleanup(func() {
		serverVaultRequestTimeout = oldReqTimeout
		serverVaultHalfOpenProbeTimeout = oldHalfOpen
	})

	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	conn := desktopConnection{ID: "conn-half-open-probe", Server: upstream.URL, Token: "tok"}
	// Seed prior failure and let cooldown expire so the next call enters half-open probe mode.
	markDesktopProxyUnreachable(conn.ID)
	time.Sleep(25 * time.Millisecond)

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), serverVaultRequestTimeout)
	defer cancel()
	_, res := serverVaultGet(ctx, "owner", conn, "/api/vault/me/secret/VLT_HALF_OPEN")
	elapsed := time.Since(start)
	if res != "unreachable" {
		t.Fatalf("expected unreachable on slow half-open probe, got %q", res)
	}
	if elapsed >= 400*time.Millisecond {
		t.Fatalf("half-open probe waited %v; expected cap near %v (not full %v)", elapsed, serverVaultHalfOpenProbeTimeout, serverVaultRequestTimeout)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 probe hit, got %d", hits.Load())
	}
}

func TestLogServerVaultDeduplicatesRepeatedFailuresAndResetsOnOK(t *testing.T) {
	conn := desktopConnection{ID: "0c4e595736b74ca1b24b0b885904c32a"}
	key := "vault_remote|owner|0c4e5957|secret|VLT_LOG_DEDUPE"
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	for range 5 {
		logServerVault("owner", conn, "secret", "VLT_LOG_DEDUPE", "refused", time.Now())
	}
	if got := strings.Count(buf.String(), "VLT_LOG_DEDUPE"); got != 1 {
		t.Fatalf("expected 5 identical refused calls to emit 1 log line via logOnChange, got %d:\n%s", got, buf.String())
	}

	// Recovery to ok logs and resets state so a subsequent refusal logs again.
	logServerVault("owner", conn, "secret", "VLT_LOG_DEDUPE", "ok", time.Now())
	logServerVault("owner", conn, "secret", "VLT_LOG_DEDUPE", "refused", time.Now())
	logServerVault("owner", conn, "secret", "VLT_LOG_DEDUPE", "refused", time.Now())
	if got := strings.Count(buf.String(), "result=refused"); got != 2 {
		t.Fatalf("expected 2 refused lines (before and after ok recovery), got %d:\n%s", got, buf.String())
	}
}
