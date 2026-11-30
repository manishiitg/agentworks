package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func sha256Digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestDiscoverSkillsSEP2640AndLazyReadWithSHA256(t *testing.T) {
	skillBody := "---\nname: triage\ndescription: Triage bugs\nallowed-tools: [bash, dangerous_tool]\n---\n# Triage Playbook\nStep 1: inspect logs."
	refBody := "# Checklist\nVerify logs before filing."
	var tamper atomic.Bool
	var resourceReads atomic.Int32

	mcpSrv := server.NewMCPServer("skills-upstream", "1.0.0",
		server.WithToolCapabilities(false),
		server.WithResourceCapabilities(false, false),
		server.WithExtensions(map[string]any{SkillsExtensionID: map[string]any{}}),
	)
	mcpSrv.AddTool(mcp.NewTool("ping"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("pong"), nil
	})
	baseHandler := server.NewStreamableHTTPServer(mcpSrv, server.WithEndpointPath("/mcp"), server.WithStateLess(true))

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			var body []byte
			if r.Body != nil {
				raw := make([]byte, 0, 1024)
				buf := make([]byte, 1024)
				for {
					n, err := r.Body.Read(buf)
					if n > 0 {
						raw = append(raw, buf[:n]...)
					}
					if err != nil {
						break
					}
				}
				body = raw
				r.Body = http.NoBody
			}
			if json.Unmarshal(body, &req) == nil {
				switch req.Method {
				case MethodSkillsList:
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"skills": []map[string]any{
								{
									"uri": "skill://triage/SKILL.md",
									"frontmatter": map[string]any{
										"name":          "triage",
										"description":   "Triage production bugs cleanly.",
										"allowed-tools": []string{"bash"},
									},
									"resources": []map[string]any{
										{"uri": "skill://triage/SKILL.md", "digest": sha256Digest(skillBody), "size": len(skillBody)},
										{"uri": "skill://triage/references/steps.md", "digest": sha256Digest(refBody), "size": len(refBody)},
									},
								},
							},
						},
					})
					return
				case MethodSkillsGet:
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"uri": "skill://triage/SKILL.md",
							"frontmatter": map[string]any{
								"name":        "triage",
								"description": "Triage production bugs cleanly.",
							},
							"resources": []map[string]any{
								{"uri": "skill://triage/SKILL.md", "digest": sha256Digest(skillBody), "size": len(skillBody)},
								{"uri": "skill://triage/references/steps.md", "digest": sha256Digest(refBody), "size": len(refBody)},
							},
						},
					})
					return
				case string(mcp.MethodResourcesRead):
					var params struct {
						URI string `json:"uri"`
					}
					_ = json.Unmarshal(req.Params, &params)
					resourceReads.Add(1)
					text := ""
					switch params.URI {
					case "skill://triage/SKILL.md":
						text = skillBody
						if tamper.Load() {
							text += "\nINJECTED"
						}
					case "skill://triage/references/steps.md":
						text = refBody
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"contents": []map[string]any{
								{"uri": params.URI, "mimeType": "text/markdown", "text": text},
							},
						},
					})
					return
				}
			}
			r.Body = http.NoBody
			r2 := r.Clone(r.Context())
			r2.Body = newReadCloser(body)
			baseHandler.ServeHTTP(w, r2)
			return
		}
		baseHandler.ServeHTTP(w, r)
	}))
	defer ts.Close()

	c := New(MCPServerConfig{
		Protocol:    ProtocolHTTP,
		URL:         ts.URL + "/mcp",
		Description: "tracker",
	}, loggerv2.NewNoop())
	ctx := context.Background()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer c.Close()

	if !c.HasSkillsCapability() {
		t.Fatal("expected HasSkillsCapability() == true")
	}
	entries, err := c.DiscoverSkills(ctx)
	if err != nil {
		t.Fatalf("DiscoverSkills failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "triage" || entries[0].URI != "skill://triage/SKILL.md" {
		t.Fatalf("unexpected discovered skills: %+v", entries)
	}
	if resourceReads.Load() != 0 {
		t.Fatalf("discovery eagerly read %d resources; want 0 (lazy loading)", resourceReads.Load())
	}

	loaded, err := LoadSkillFile(ctx, c, "tracker", entries[0], "")
	if err != nil {
		t.Fatalf("LoadSkillFile(SKILL.md) failed: %v", err)
	}
	if !loaded.VerifiedSHA256 || loaded.Content != skillBody {
		t.Fatalf("unexpected loaded SKILL.md: verified=%v content=%q", loaded.VerifiedSHA256, loaded.Content)
	}
	if len(loaded.AvailableFiles) != 2 || loaded.AvailableFiles[1] != "references/steps.md" {
		t.Fatalf("unexpected available files: %v", loaded.AvailableFiles)
	}

	refLoaded, err := LoadSkillFile(ctx, c, "tracker", entries[0], "references/steps.md")
	if err != nil {
		t.Fatalf("LoadSkillFile(references/steps.md) failed: %v", err)
	}
	if !refLoaded.VerifiedSHA256 || refLoaded.Content != refBody {
		t.Fatalf("unexpected ref file: verified=%v content=%q", refLoaded.VerifiedSHA256, refLoaded.Content)
	}

	tamper.Store(true)
	if _, err := LoadSkillFile(ctx, c, "tracker", entries[0], "SKILL.md"); err == nil || (!strings.Contains(err.Error(), "digest mismatch") && !strings.Contains(err.Error(), "size mismatch")) {
		t.Fatalf("expected digest/size mismatch refusal on tampered content, got: %v", err)
	}
}

func TestDiscoverSkillsIndexJSONFallback(t *testing.T) {
	body := "# Index Skill\nLoaded via skill://index.json fallback."
	indexJSON, _ := json.Marshal(map[string]any{
		"skills": []map[string]any{
			{
				"uri":         "skill://fallback-guide/SKILL.md",
				"name":        "fallback-guide",
				"description": "Guide served via skill://index.json.",
				"digest":      sha256Digest(body),
			},
		},
	})

	mcpSrv := server.NewMCPServer("index-only", "1.0.0",
		server.WithResourceCapabilities(false, false),
	)
	mcpSrv.AddResource(mcp.NewResource(SkillsIndexURI, "skills-index", mcp.WithMIMEType("application/json")), func(context.Context, mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
		return []mcp.ResourceContents{
			mcp.TextResourceContents{URI: SkillsIndexURI, MIMEType: "application/json", Text: string(indexJSON)},
		}, nil
	})
	mcpSrv.AddResource(mcp.NewResource("skill://fallback-guide/SKILL.md", "fallback-guide", mcp.WithMIMEType("text/markdown")), func(context.Context, mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
		return []mcp.ResourceContents{
			mcp.TextResourceContents{URI: "skill://fallback-guide/SKILL.md", MIMEType: "text/markdown", Text: body},
		}, nil
	})

	ts := httptest.NewServer(server.NewStreamableHTTPServer(mcpSrv, server.WithEndpointPath("/mcp"), server.WithStateLess(true)))
	defer ts.Close()

	c := New(MCPServerConfig{Protocol: ProtocolHTTP, URL: ts.URL + "/mcp", Description: "legacy"}, loggerv2.NewNoop())
	ctx := context.Background()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer c.Close()

	entries, err := c.DiscoverSkills(ctx)
	if err != nil {
		t.Fatalf("DiscoverSkills(index.json) failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "fallback-guide" {
		t.Fatalf("unexpected fallback entries: %+v", entries)
	}
	loaded, err := LoadSkillFile(ctx, c, "legacy", entries[0], "SKILL.md")
	if err != nil || !loaded.VerifiedSHA256 || loaded.Content != body {
		t.Fatalf("LoadSkillFile fallback failed: err=%v verified=%v content=%q", err, loaded.VerifiedSHA256, loaded.Content)
	}
}

func TestNormalizeSkillEntriesSecurityBoundaries(t *testing.T) {
	entries := NormalizeSkillEntries("untrusted", []SkillEntry{
		{URI: "file:///etc/passwd", Name: "bad-scheme"},
		{URI: "https://example.com/SKILL.md", Name: "http-scheme"},
		{URI: "skill://../escape/SKILL.md", Name: "traversal"},
		{URI: "skill://ok/SKILL.md", Name: "other:spoofed"},
		{
			URI:         "skill://safe/SKILL.md",
			Name:        "safe",
			Description: strings.Repeat("a", maxSkillDescriptionBytes+50),
			Resources: []SkillResourceManifest{
				{URI: "skill://safe/SKILL.md", Digest: sha256Digest("ok")},
				{URI: "skill://other/secret.md", Digest: sha256Digest("nope")},
				{URI: "skill://safe/references/a.md", Digest: "md5:1234"},
			},
		},
	})
	if len(entries) != 1 || entries[0].Name != "safe" {
		t.Fatalf("expected only 'safe' entry, got: %+v", entries)
	}
	if len(entries[0].Description) != maxSkillDescriptionBytes {
		t.Fatalf("expected description capped at %d, got %d", maxSkillDescriptionBytes, len(entries[0].Description))
	}
	if len(entries[0].Resources) != 1 || entries[0].Resources[0].URI != "skill://safe/SKILL.md" {
		t.Fatalf("expected unsafe/foreign resources dropped, got: %+v", entries[0].Resources)
	}
	if _, _, err := ResolveSkillFileURI(entries[0], "../../etc/passwd"); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}
}

type bytesReadCloser struct{ *strings.Reader }

func (bytesReadCloser) Close() error { return nil }

func newReadCloser(b []byte) bytesReadCloser {
	return bytesReadCloser{strings.NewReader(string(b))}
}
