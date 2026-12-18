package brainrepo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const defaultEmbeddingDims = 512

// Embedder computes dense vector embeddings for hybrid FTS5 + vector search.
// Implementations must be safe for concurrent use.
type Embedder interface {
	Model() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// AutoEmbedderFromEnv returns an Embedder configured from environment variables,
// or nil to stay in pure FTS5 mode.
// Priority:
//  1. AGENTWORKS_BRAIN_EMBEDDING_DISABLED=true -> nil
//  2. AGENTWORKS_BRAIN_EMBEDDING_BASE_URL (e.g. Ollama http://127.0.0.1:11434/v1)
//     with optional AGENTWORKS_BRAIN_EMBEDDING_API_KEY and AGENTWORKS_BRAIN_EMBEDDING_MODEL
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
		client:   &http.Client{Timeout: 60 * time.Second},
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
		client: &http.Client{Timeout: 60 * time.Second},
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
