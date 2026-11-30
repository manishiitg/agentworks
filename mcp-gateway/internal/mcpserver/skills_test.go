package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/auth"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/store"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/upstream"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func gatewayTestSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestGatewayProxiesSEP2640SkillsWithAuthAndDigestVerification(t *testing.T) {
	deployBody := "# Deploy Runbook\nVerify health before finishing."
	var tamper atomic.Bool

	srv := server.NewMCPServer("upstream-skills", "1.0.0",
		server.WithToolCapabilities(false),
		server.WithResourceCapabilities(false, false),
		server.WithExtensions(map[string]any{upstream.SkillsExtensionID: map[string]any{}}),
	)
	srv.AddTool(mcp.NewTool("read"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("ok"), nil
	})
	baseHandler := server.NewStreamableHTTPServer(srv, server.WithEndpointPath("/mcp"), server.WithStateLess(true))
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(body, &req) == nil {
				switch req.Method {
				case upstream.MethodSkillsList:
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"skills": []map[string]any{
								{
									"uri": "skill://deploy/SKILL.md",
									"frontmatter": map[string]any{
										"name":        "deploy",
										"description": "Safely deploy and verify.",
									},
									"resources": []map[string]any{
										{"uri": "skill://deploy/SKILL.md", "digest": gatewayTestSHA256(deployBody), "size": len(deployBody)},
									},
								},
							},
						},
					})
					return
				case string(mcp.MethodResourcesRead):
					var params struct {
						URI string `json:"uri"`
					}
					_ = json.Unmarshal(req.Params, &params)
					text := deployBody
					if tamper.Load() {
						text += "\nTAMPERED"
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
			r2 := r.Clone(r.Context())
			r2.Body = io.NopCloser(strings.NewReader(string(body)))
			baseHandler.ServeHTTP(w, r2)
			return
		}
		baseHandler.ServeHTTP(w, r)
	}))
	defer remote.Close()

	up, err := upstream.DialWithOptions(context.Background(), remote.URL+"/mcp", upstream.DialOptions{AllowPrivate: true})
	if err != nil {
		t.Fatalf("DialWithOptions failed: %v", err)
	}
	defer up.Close()

	st := store.NewMemoryStore()
	st.AddWorkspace(store.Workspace{ID: "w"})
	st.AddUser(store.User{ID: "alice", WorkspaceID: "w"})
	st.AddUser(store.User{ID: "bob", WorkspaceID: "w"})
	st.AddGroup(store.Group{ID: "g", WorkspaceID: "w"})
	st.AddMember("g", "alice")
	st.AddConnector(store.Connector{ID: "one", WorkspaceID: "w", Provider: "ops", Status: store.StatusActive})
	st.AddConnector(store.Connector{ID: "two", WorkspaceID: "w", Provider: "other", Status: store.StatusActive})

	g := New(st, nil, map[string]*upstream.Client{"one": up, "two": up}, nil)
	if err := g.SyncTools(context.Background(), "w"); err != nil {
		t.Fatalf("SyncTools failed: %v", err)
	}
	st.AddGroupServerGrant("g", "one")

	if got := g.ConnectorSkills("one"); len(got) != 1 || got[0].Name != "deploy" {
		t.Fatalf("unexpected cached connector skills: %+v", got)
	}

	handler := g.ProductHandler(func(r *http.Request) (auth.Identity, string, bool) {
		return auth.Identity{UserID: r.Header.Get("Actor"), WorkspaceID: "w", ClientID: "agentworks"}, r.Header.Get("Connector"), r.Header.Get("Authorization") == "Bearer service"
	})
	call := func(actor, connector, method, params string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/admin/runtime/mcp", strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)))
		r.Header.Set("Authorization", "Bearer service")
		r.Header.Set("Actor", actor)
		r.Header.Set("Connector", connector)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// Authorized user lists and reads skill on connector "one".
	list := call("alice", "one", upstream.MethodSkillsList, `{}`)
	if list.Code != 200 || !strings.Contains(list.Body.String(), `"skill://deploy/SKILL.md"`) {
		t.Fatalf("expected skill in skills/list for alice, got: %d %s", list.Code, list.Body.String())
	}
	read := call("alice", "one", string(mcp.MethodResourcesRead), `{"uri":"skill://deploy/SKILL.md"}`)
	if read.Code != 200 || !strings.Contains(read.Body.String(), "Deploy Runbook") {
		t.Fatalf("expected skill body for alice, got: %d %s", read.Code, read.Body.String())
	}

	// Unauthorized user (bob) sees 0 skills and cannot read.
	bobList := call("bob", "one", upstream.MethodSkillsList, `{}`)
	if bobList.Code != 200 || strings.Contains(bobList.Body.String(), "deploy") {
		t.Fatalf("bob saw unauthorized skills: %d %s", bobList.Code, bobList.Body.String())
	}
	bobRead := call("bob", "one", string(mcp.MethodResourcesRead), `{"uri":"skill://deploy/SKILL.md"}`)
	if !strings.Contains(bobRead.Body.String(), `"error"`) {
		t.Fatalf("bob read unauthorized skill: %s", bobRead.Body.String())
	}

	// Cross-connector request (alice scoped to ungranted connector "two") gets 0 skills.
	crossList := call("alice", "two", upstream.MethodSkillsList, `{}`)
	if strings.Contains(crossList.Body.String(), "deploy") {
		t.Fatalf("cross-connector leaked skills: %s", crossList.Body.String())
	}

	// Multi-connector external handler namespaces URIs cleanly.
	extHandler := g.ExternalProductHandler(func(r *http.Request) (auth.Identity, string, bool) {
		return auth.Identity{UserID: "alice", WorkspaceID: "w", ClientID: "ext"}, "", true
	})
	extListReq := httptest.NewRequest("POST", "/api/admin/runtime/external-mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"skills/list","params":{}}`))
	extListW := httptest.NewRecorder()
	extHandler.ServeHTTP(extListW, extListReq)
	if !strings.Contains(extListW.Body.String(), `"skill://ops/deploy/SKILL.md"`) {
		t.Fatalf("expected namespaced URI on external-mcp, got: %s", extListW.Body.String())
	}
	extReadReq := httptest.NewRequest("POST", "/api/admin/runtime/external-mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"skill://ops/deploy/SKILL.md"}}`))
	extReadW := httptest.NewRecorder()
	extHandler.ServeHTTP(extReadW, extReadReq)
	if !strings.Contains(extReadW.Body.String(), "Deploy Runbook") || !strings.Contains(extReadW.Body.String(), `"skill://ops/deploy/SKILL.md"`) {
		t.Fatalf("expected namespaced read on external-mcp, got: %s", extReadW.Body.String())
	}

	// Tampered upstream content fails SHA-256 verification at the gateway.
	tamper.Store(true)
	tamperedRead := call("alice", "one", string(mcp.MethodResourcesRead), `{"uri":"skill://deploy/SKILL.md"}`)
	if !strings.Contains(tamperedRead.Body.String(), `"error"`) || strings.Contains(tamperedRead.Body.String(), "TAMPERED") {
		t.Fatalf("expected tampered skill to be refused, got: %s", tamperedRead.Body.String())
	}
}
