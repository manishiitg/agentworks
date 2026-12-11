package knowledgebase

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// Embedder computes dense vector embeddings for Brain hybrid search.
// Implementations must be safe for concurrent use.
type Embedder interface {
	Model() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

const (
	defaultEmbeddingDims    = 512
	defaultChunkTargetChars = 1200
	defaultChunkOverlap     = 200
	maxChunksPerEntry       = 64
	maxEntriesPerEmbedBatch = 24
	maxChunksPerEmbedCall   = 64
	vectorMinSimilarity     = 0.25
	embedSyncTimeout        = 6 * time.Second
	embedQueryTimeout       = 4 * time.Second
)

// AutoEmbedderFromEnv returns an Embedder configured from environment variables,
// or nil to stay in pure FTS5 mode.
// Priority:
//  1. AGENTWORKS_BRAIN_EMBEDDING_DISABLED=true -> nil
//  2. AGENTWORKS_BRAIN_EMBEDDING_BASE_URL (e.g. Ollama http://127.0.0.1:11434/v1,
//     llama-server, vLLM, or HuggingFace TEI) with optional
//     AGENTWORKS_BRAIN_EMBEDDING_API_KEY and AGENTWORKS_BRAIN_EMBEDDING_MODEL
//     (defaults to "nomic-embed-text")
//  3. OPENAI_API_KEY (with optional OPENAI_BASE_URL)
//  4. GEMINI_API_KEY / GOOGLE_API_KEY
func AutoEmbedderFromEnv() Embedder {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AGENTWORKS_BRAIN_EMBEDDING_DISABLED")), "true") {
		return nil
	}
	overrideModel := strings.TrimSpace(os.Getenv("AGENTWORKS_BRAIN_EMBEDDING_MODEL"))
	if customBase := strings.TrimSpace(os.Getenv("AGENTWORKS_BRAIN_EMBEDDING_BASE_URL")); customBase != "" {
		apiKey := strings.TrimSpace(os.Getenv("AGENTWORKS_BRAIN_EMBEDDING_API_KEY"))
		model := overrideModel
		if model == "" {
			model = "nomic-embed-text"
		}
		return newOpenAICompatEmbedder("custom", apiKey, customBase, model)
	}
	if key := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); key != "" {
		baseURL := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
		return NewOpenAIEmbedder(key, baseURL, overrideModel)
	}
	if key := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); key != "" {
		return NewGeminiEmbedder(key, overrideModel)
	}
	if key := strings.TrimSpace(os.Getenv("GOOGLE_API_KEY")); key != "" {
		return NewGeminiEmbedder(key, overrideModel)
	}
	return nil
}

type openAIEmbedder struct {
	provider string
	apiKey   string
	baseURL  string
	model    string
	dims     int
	client   *http.Client
}

// NewOpenAIEmbedder creates an Embedder backed by an OpenAI-compatible /embeddings endpoint.
func NewOpenAIEmbedder(apiKey, baseURL, model string) Embedder {
	return newOpenAICompatEmbedder("openai", apiKey, baseURL, model)
}

func newOpenAICompatEmbedder(provider, apiKey, baseURL, model string) Embedder {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = "text-embedding-3-small"
	}
	if provider == "" {
		provider = "openai"
	}
	return &openAIEmbedder{
		provider: provider,
		apiKey:   strings.TrimSpace(apiKey),
		baseURL:  baseURL,
		model:    model,
		dims:     defaultEmbeddingDims,
		client:   &http.Client{Timeout: 10 * time.Second},
	}
}

func (e *openAIEmbedder) Model() string { return e.provider + ":" + e.model }

func (e *openAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	payload := map[string]any{
		"model": e.model,
		"input": texts,
	}
	if strings.HasPrefix(e.model, "text-embedding-3-") && e.dims > 0 {
		payload["dimensions"] = e.dims
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("openai embeddings HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if len(parsed.Data) != len(texts) {
		return nil, fmt.Errorf("openai embeddings count mismatch: got %d want %d", len(parsed.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for _, item := range parsed.Data {
		if item.Index < 0 || item.Index >= len(out) {
			return nil, fmt.Errorf("openai embeddings invalid index %d", item.Index)
		}
		out[item.Index] = item.Embedding
	}
	return out, nil
}

type geminiEmbedder struct {
	apiKey string
	model  string
	dims   int
	client *http.Client
}

// NewGeminiEmbedder creates an Embedder backed by the Gemini batchEmbedContents API.
func NewGeminiEmbedder(apiKey, model string) Embedder {
	model = strings.TrimSpace(model)
	if model == "" {
		model = "text-embedding-004"
	}
	model = strings.TrimPrefix(model, "models/")
	return &geminiEmbedder{
		apiKey: apiKey,
		model:  model,
		dims:   defaultEmbeddingDims,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (e *geminiEmbedder) Model() string { return "gemini:" + e.model }

func (e *geminiEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	reqs := make([]map[string]any, len(texts))
	for i, text := range texts {
		r := map[string]any{
			"model": "models/" + e.model,
			"content": map[string]any{
				"parts": []map[string]string{{"text": text}},
			},
		}
		if e.dims > 0 {
			r["outputDimensionality"] = e.dims
		}
		reqs[i] = r
	}
	body, err := json.Marshal(map[string]any{"requests": reqs})
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:batchEmbedContents", e.model)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", e.apiKey)
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("gemini embeddings HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Embeddings []struct {
			Values []float32 `json:"values"`
		} `json:"embeddings"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if len(parsed.Embeddings) != len(texts) {
		return nil, fmt.Errorf("gemini embeddings count mismatch: got %d want %d", len(parsed.Embeddings), len(texts))
	}
	out := make([][]float32, len(texts))
	for i, emb := range parsed.Embeddings {
		out[i] = emb.Values
	}
	return out, nil
}

type entryChunk struct {
	chunkIndex int
	startLine  int
	text       string
	snippet    string
}

// chunkEntryContent splits a text entry into heading-aware overlapping chunks
// with document title/path context so embeddings capture both topic and section.
func chunkEntryContent(e Entry, content string) []entryChunk {
	lines := contentLines(content)
	if len(lines) == 0 {
		header := strings.TrimSpace(e.Title + " — " + e.Path)
		if header == "" {
			return nil
		}
		return []entryChunk{{chunkIndex: 0, startLine: 1, text: header, snippet: truncateSnippet(header, 240)}}
	}

	var chunks []entryChunk
	currentHeading := ""
	var buf strings.Builder
	chunkStartLine := 1
	flush := func() {
		body := strings.TrimSpace(buf.String())
		if body == "" {
			return
		}
		prefix := e.Title + " (" + e.Path + ")"
		if currentHeading != "" {
			prefix += " > " + currentHeading
		}
		fullText := prefix + "\n" + body
		chunks = append(chunks, entryChunk{
			chunkIndex: len(chunks),
			startLine:  chunkStartLine,
			text:       fullText,
			snippet:    truncateSnippet(strings.ReplaceAll(body, "\n", " "), 240),
		})
	}

	for idx, line := range lines {
		lineNum := idx + 1
		trimmed := strings.TrimSpace(line)
		isHeading := strings.HasPrefix(trimmed, "#") && strings.Contains(trimmed, " ")
		if isHeading {
			if buf.Len() > 0 && buf.Len() >= 200 {
				flush()
				if len(chunks) >= maxChunksPerEntry {
					return chunks
				}
				buf.Reset()
				chunkStartLine = lineNum
			}
			currentHeading = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		}
		if buf.Len() == 0 {
			chunkStartLine = lineNum
		} else {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)
		if buf.Len() >= defaultChunkTargetChars {
			flush()
			if len(chunks) >= maxChunksPerEntry {
				return chunks
			}
			// Keep a short trailing overlap so sentences across boundaries stay searchable.
			prev := buf.String()
			buf.Reset()
			if len(prev) > defaultChunkOverlap {
				tail := prev[len(prev)-defaultChunkOverlap:]
				if nl := strings.IndexByte(tail, '\n'); nl >= 0 && nl+1 < len(tail) {
					tail = tail[nl+1:]
				}
				buf.WriteString(tail)
			}
			chunkStartLine = lineNum
		}
	}
	if buf.Len() > 0 && len(chunks) < maxChunksPerEntry {
		flush()
	}
	return chunks
}

func truncateSnippet(s string, maxLen int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxLen {
		return s
	}
	return strings.TrimSpace(s[:maxLen]) + "…"
}

func normalizeVector(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return v
	}
	inv := float32(1.0 / math.Sqrt(sum))
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

func encodeVector(v []float32) []byte {
	norm := normalizeVector(v)
	buf := make([]byte, len(norm)*4)
	for i, x := range norm {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(x))
	}
	return buf
}

func dotProductNormalized(query []float32, blob []byte) float64 {
	if len(query) == 0 || len(blob) != len(query)*4 {
		return 0
	}
	var sum float64
	for i, q := range query {
		bits := binary.LittleEndian.Uint32(blob[i*4:])
		sum += float64(q) * float64(math.Float32frombits(bits))
	}
	return sum
}

// syncEntryEmbeddingsLocked lazily embeds up to maxEntriesPerEmbedBatch missing or stale
// entries from allowed into entry_chunks. Caller must hold s.lock.
func (s *Service) syncEntryEmbeddingsLocked(ctx context.Context, allowed map[string]Entry) (int, int, error) {
	if s.cfg.Embedder == nil || s.idx == nil || len(allowed) == 0 {
		return 0, 0, nil
	}
	model := s.cfg.Embedder.Model()
	existing := map[string]string{}
	rows, err := s.idx.Query(`SELECT DISTINCT entry_id, fingerprint FROM entry_chunks WHERE model = ?`, model)
	if err == nil {
		for rows.Next() {
			var id, fp string
			if rows.Scan(&id, &fp) == nil {
				existing[id] = fp
			}
		}
		_ = rows.Close()
	}

	var stale []Entry
	for id, e := range allowed {
		if e.Binary {
			continue
		}
		if existing[id] == e.Fingerprint {
			continue
		}
		stale = append(stale, e)
	}
	if len(stale) == 0 {
		return 0, 0, nil
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].Path < stale[j].Path })
	if len(stale) > maxEntriesPerEmbedBatch {
		stale = stale[:maxEntriesPerEmbedBatch]
	}

	type pendingChunk struct {
		entry Entry
		chunk entryChunk
	}
	var pending []pendingChunk
	var texts []string
	embeddedEntries := map[string]bool{}
	for _, e := range stale {
		b, err := s.entryContent(e)
		if err != nil {
			continue
		}
		chunks := chunkEntryContent(e, string(b))
		if len(chunks) == 0 {
			continue
		}
		if len(pending)+len(chunks) > maxChunksPerEmbedCall && len(pending) > 0 {
			break
		}
		embeddedEntries[e.ID] = true
		for _, ch := range chunks {
			if len(pending) >= maxChunksPerEmbedCall {
				break
			}
			pending = append(pending, pendingChunk{entry: e, chunk: ch})
			texts = append(texts, ch.text)
		}
	}
	if len(pending) == 0 {
		return 0, 0, nil
	}

	embedCtx, cancel := context.WithTimeout(ctx, embedSyncTimeout)
	defer cancel()
	start := time.Now()
	vectors, err := s.cfg.Embedder.Embed(embedCtx, texts)
	if err != nil {
		log.Printf("[BRAIN] event=embed_sync model=%s entries=%d chunks=%d ms=%d err=%v", model, len(embeddedEntries), len(pending), time.Since(start).Milliseconds(), err)
		return 0, 0, err
	}
	if len(vectors) != len(pending) {
		return 0, 0, fmt.Errorf("embedder returned %d vectors for %d chunks", len(vectors), len(pending))
	}

	tx, err := s.idx.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	for id := range embeddedEntries {
		if _, err := tx.Exec(`DELETE FROM entry_chunks WHERE entry_id = ?`, id); err != nil {
			return 0, 0, err
		}
	}
	for i, item := range pending {
		vec := vectors[i]
		if len(vec) == 0 {
			continue
		}
		if _, err := tx.Exec(`
INSERT INTO entry_chunks(entry_id, chunk_index, start_line, snippet, model, dims, vector, fingerprint)
VALUES(?, ?, ?, ?, ?, ?, ?, ?)
`, item.entry.ID, item.chunk.chunkIndex, item.chunk.startLine, item.chunk.snippet, model, len(vec), encodeVector(vec), item.entry.Fingerprint); err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	log.Printf("[BRAIN] event=embed_sync model=%s entries=%d chunks=%d ms=%d", model, len(embeddedEntries), len(pending), time.Since(start).Milliseconds())
	return len(embeddedEntries), len(pending), nil
}

type vectorHit struct {
	entry      Entry
	similarity float64
	lineNumber int
	snippet    string
}

// vectorSearchLocked embeds query and computes cosine similarity against all cached chunks
// belonging to entries in allowed (ACL-filtered). Caller must hold s.lock.
func (s *Service) vectorSearchLocked(ctx context.Context, allowed map[string]Entry, query string) ([]vectorHit, error) {
	if s.cfg.Embedder == nil || s.idx == nil || len(allowed) == 0 {
		return nil, nil
	}
	// Best-effort lazy sync for unindexed/stale entries before scoring.
	_, _, _ = s.syncEntryEmbeddingsLocked(ctx, allowed)

	qCtx, cancel := context.WithTimeout(ctx, embedQueryTimeout)
	defer cancel()
	qVecs, err := s.cfg.Embedder.Embed(qCtx, []string{query})
	if err != nil || len(qVecs) != 1 || len(qVecs[0]) == 0 {
		if err == nil {
			err = fmt.Errorf("empty query embedding")
		}
		return nil, err
	}
	qNorm := normalizeVector(qVecs[0])
	model := s.cfg.Embedder.Model()

	rows, err := s.idx.Query(`
SELECT entry_id, start_line, snippet, vector
FROM entry_chunks
WHERE model = ? AND dims = ?
`, model, len(qNorm))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	bestByEntry := map[string]vectorHit{}
	for rows.Next() {
		var id, snip string
		var startLine int
		var blob []byte
		if rows.Scan(&id, &startLine, &snip, &blob) != nil {
			continue
		}
		e, ok := allowed[id]
		if !ok {
			continue
		}
		sim := dotProductNormalized(qNorm, blob)
		if sim < vectorMinSimilarity {
			continue
		}
		if prev, exists := bestByEntry[id]; !exists || sim > prev.similarity {
			bestByEntry[id] = vectorHit{
				entry:      e,
				similarity: sim,
				lineNumber: startLine,
				snippet:    snip,
			}
		}
	}
	if len(bestByEntry) == 0 {
		return nil, nil
	}
	hits := make([]vectorHit, 0, len(bestByEntry))
	for _, h := range bestByEntry {
		hits = append(hits, h)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].similarity != hits[j].similarity {
			return hits[i].similarity > hits[j].similarity
		}
		return hits[i].entry.Path < hits[j].entry.Path
	})
	return hits, nil
}
