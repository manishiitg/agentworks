package knowledgebase

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// topicEmbedder maps concepts to a deterministic 4D vector space so tests can
// verify semantic similarity, RRF fusion, ACL isolation, and caching without network calls.
// Dim 0: video/streaming/latency/webrtc
// Dim 1: billing/payments/invoice/stripe
// Dim 2: auth/oauth/login/session
// Dim 3: deploy/release/rollback/ci
type topicEmbedder struct {
	model     string
	fail      atomic.Bool
	callCount atomic.Int64
	textCount atomic.Int64
}

func (m *topicEmbedder) Model() string { return m.model }

func (m *topicEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	m.callCount.Add(1)
	m.textCount.Add(int64(len(texts)))
	if m.fail.Load() {
		return nil, errors.New("simulated embedder outage")
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		lower := strings.ToLower(text)
		v := []float32{0.01, 0.01, 0.01, 0.01}
		for _, kw := range []string{"video", "lag", "spike", "webrtc", "frame", "drop", "stream"} {
			if strings.Contains(lower, kw) {
				v[0] += 1.0
			}
		}
		for _, kw := range []string{"billing", "payment", "invoice", "stripe", "refund"} {
			if strings.Contains(lower, kw) {
				v[1] += 1.0
			}
		}
		for _, kw := range []string{"auth", "oauth", "login", "session", "token"} {
			if strings.Contains(lower, kw) {
				v[2] += 1.0
			}
		}
		for _, kw := range []string{"deploy", "release", "rollback", "pipeline"} {
			if strings.Contains(lower, kw) {
				v[3] += 1.0
			}
		}
		out[i] = v
	}
	return out, nil
}

func hybridFixture(t *testing.T, emb Embedder) (*Service, Principal, Principal) {
	t.Helper()
	s, err := New(Config{Root: t.TempDir(), OrganizationID: "org1", Embedder: emb})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.SyncPlatformIdentities(context.Background(), []Identity{
		{ID: "admin", Name: "Admin", Type: "user"},
		{ID: "priya", Name: "Priya", Type: "user"},
	}); err != nil {
		t.Fatal(err)
	}
	return s, Principal{IdentityID: "admin", IsAdmin: true}, Principal{IdentityID: "priya"}
}

func TestBrainHybridSearchSemanticRRFAndACLs(t *testing.T) {
	emb := &topicEmbedder{model: "test:topic-4d"}
	s, admin, priya := hybridFixture(t, emb)

	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "", "name": "Engineering"})
	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "", "name": "SecretOps"})
	grant(t, s, admin, "priya", "Engineering", "Reader", "grant-priya-eng")

	// Engineering notes:
	// 1. Conceptual match only (no "lag" or "spike" words, only "WebRTC frame drops").
	webrtcNote := mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":  "create",
		"path":    "Engineering/webrtc-diagnostics.md",
		"content": "# WebRTC Diagnostics\n\nInvestigate p95 WebRTC frame drops on low-bandwidth links.\n",
	})
	// 2. Unrelated billing note.
	mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":  "create",
		"path":    "Engineering/billing-faq.md",
		"content": "# Billing FAQ\n\nStripe invoice and refund processing steps.\n",
	})
	// 3. Restricted SecretOps note that matches video lag strongly — must stay hidden from priya.
	mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":  "create",
		"path":    "SecretOps/video-lag-root-cause.md",
		"content": "# Video Lag Root Cause\n\nVideo lag spike caused by WebRTC stream frame drops.\n",
	})

	// Conceptual search as priya: zero keyword overlap with webrtc-diagnostics.md,
	// yet vector search finds it and NEVER leaks SecretOps/video-lag-root-cause.md.
	res := mcpCall(t, s, priya, "brain_read", map[string]any{
		"action": "search",
		"query":  "why did video lag spike",
	})
	if res["mode"] != "hybrid" {
		t.Fatalf("expected mode=hybrid, got %v", res["mode"])
	}
	matches, _ := res["matches"].([]any)
	if len(matches) == 0 {
		t.Fatalf("expected semantic match for conceptual query, got 0 matches")
	}
	first := matches[0].(map[string]any)
	if first["path"] != "Engineering/webrtc-diagnostics.md" {
		t.Fatalf("expected Engineering/webrtc-diagnostics.md first, got %v", first["path"])
	}
	if first["match_source"] != "vector" {
		t.Fatalf("expected match_source=vector, got %v", first["match_source"])
	}
	for _, raw := range matches {
		m := raw.(map[string]any)
		if strings.HasPrefix(m["path"].(string), "SecretOps/") {
			t.Fatalf("ACL leak: restricted note appeared in vector search: %v", m["path"])
		}
	}

	// Caching: second identical search should only embed the 1 query text (not re-embed entries).
	beforeTexts := emb.textCount.Load()
	_ = mcpCall(t, s, priya, "brain_read", map[string]any{
		"action": "search",
		"query":  "why did video lag spike",
	})
	if delta := emb.textCount.Load() - beforeTexts; delta != 1 {
		t.Fatalf("expected cached search to embed only 1 query text, embedded %d", delta)
	}

	// RRF fusion: a query matching both keyword + concept produces match_source=both.
	bothRes := mcpCall(t, s, priya, "brain_read", map[string]any{
		"action": "search",
		"query":  "WebRTC frame drops",
	})
	bothMatches := bothRes["matches"].([]any)
	if len(bothMatches) == 0 || bothMatches[0].(map[string]any)["match_source"] != "both" {
		t.Fatalf("expected match_source=both for hybrid FTS+vector hit, got %+v", bothMatches)
	}

	// Updating an entry invalidates its cached fingerprint and re-embeds on next search.
	updated := mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":           "update",
		"path":             "Engineering/webrtc-diagnostics.md",
		"expected_version": webrtcNote["version"],
		"old_string":       "low-bandwidth links",
		"new_string":       "congested mobile links",
	})
	beforeAfterUpdate := emb.textCount.Load()
	_ = mcpCall(t, s, priya, "brain_read", map[string]any{
		"action": "search",
		"query":  "WebRTC frame drops",
	})
	if delta := emb.textCount.Load() - beforeAfterUpdate; delta < 2 {
		t.Fatalf("expected updated entry + query to be embedded (>=2 texts), got %d", delta)
	}

	// Graceful fallback to FTS5 when embedder errors.
	emb.fail.Store(true)
	fallbackRes := mcpCall(t, s, priya, "brain_read", map[string]any{
		"action": "search",
		"query":  "Stripe invoice",
	})
	if fallbackRes["mode"] != "fts" {
		t.Fatalf("expected graceful fallback to mode=fts on embedder error, got %v", fallbackRes["mode"])
	}
	if len(fallbackRes["matches"].([]any)) == 0 {
		t.Fatalf("expected FTS fallback to still return keyword hits")
	}

	// Deleting an entry cleans up its entry_chunks rows.
	emb.fail.Store(false)
	mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":           "delete",
		"path":             "Engineering/webrtc-diagnostics.md",
		"expected_version": updated["version"],
	})
	var remaining int
	if err := s.idx.QueryRow(`SELECT COUNT(*) FROM entry_chunks WHERE entry_id = ?`, webrtcNote["entry_id"]).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expected 0 entry_chunks after delete, got %d", remaining)
	}
}

func TestBrainHybridModeFallsBackWhenUnconfigured(t *testing.T) {
	s, admin, _ := hybridFixture(t, nil)
	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "", "name": "Shared"})
	mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":  "create",
		"path":    "Shared/guide.md",
		"content": "# Guide\n\nDeployment checklist.\n",
	})

	res := mcpCall(t, s, admin, "brain_read", map[string]any{
		"action": "search",
		"query":  "deployment",
		"mode":   "hybrid",
	})
	if res["mode"] != "fts" {
		t.Fatalf("expected fallback to fts when embedder is nil, got %v", res["mode"])
	}
	if len(res["matches"].([]any)) != 1 {
		t.Fatalf("expected 1 FTS match, got %+v", res["matches"])
	}
}

func TestBrainAutoEmbedderCustomLocalBaseURL(t *testing.T) {
	var gotAuth, gotModel, gotPath string
	var gotHasDims bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotModel, _ = req["model"].(string)
		_, gotHasDims = req["dimensions"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[0.6,0.8]}]}`))
	}))
	defer srv.Close()

	// Custom local endpoint takes priority over OPENAI_API_KEY, sends no Auth header when key is empty, defaults to nomic-embed-text.
	t.Setenv("AGENTWORKS_BRAIN_EMBEDDING_DISABLED", "")
	t.Setenv("AGENTWORKS_BRAIN_EMBEDDING_BASE_URL", srv.URL+"/v1")
	t.Setenv("AGENTWORKS_BRAIN_EMBEDDING_API_KEY", "")
	t.Setenv("AGENTWORKS_BRAIN_EMBEDDING_MODEL", "")
	t.Setenv("OPENAI_API_KEY", "sk-should-not-win")

	emb := AutoEmbedderFromEnv()
	if emb == nil {
		t.Fatal("expected custom embedder, got nil")
	}
	if emb.Model() != "custom:nomic-embed-text" {
		t.Fatalf("unexpected model id: %q", emb.Model())
	}
	vecs, err := emb.Embed(context.Background(), []string{"hello local brain"})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) != 2 {
		t.Fatalf("unexpected vecs: %+v", vecs)
	}
	if gotPath != "/v1/embeddings" || gotAuth != "" || gotModel != "nomic-embed-text" || gotHasDims {
		t.Fatalf("unexpected request: path=%q auth=%q model=%q hasDims=%v", gotPath, gotAuth, gotModel, gotHasDims)
	}

	// Optional API key + explicit model override.
	t.Setenv("AGENTWORKS_BRAIN_EMBEDDING_API_KEY", "local-token")
	t.Setenv("AGENTWORKS_BRAIN_EMBEDDING_MODEL", "bge-m3")
	emb2 := AutoEmbedderFromEnv()
	if emb2 == nil || emb2.Model() != "custom:bge-m3" {
		t.Fatalf("unexpected override embedder: %v", emb2)
	}
	if _, err := emb2.Embed(context.Background(), []string{"hello"}); err != nil {
		t.Fatalf("Embed with token failed: %v", err)
	}
	if gotAuth != "Bearer local-token" || gotModel != "bge-m3" {
		t.Fatalf("expected Bearer local-token and bge-m3, got auth=%q model=%q", gotAuth, gotModel)
	}
}
