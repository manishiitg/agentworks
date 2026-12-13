package server

import (
	"context"
	"errors"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"strings"
	"testing"
)

type pluginMCPFixture struct {
	authority    pluginReadAuthority
	opens, calls int
	mode         string
}

func (f *pluginMCPFixture) Inspect(ctx context.Context, t pluginReadTarget) (pluginReadAuthority, error) {
	if f.mode == "offline" {
		return pluginReadAuthority{}, errors.New("offline")
	}
	return f.authority, nil
}
func (f *pluginMCPFixture) OpenRead(ctx context.Context, d pluginReadDecision) (*mcpclient.Client, error) {
	f.opens++
	s := server.NewMCPServer("plugin-read-fixture", "1", server.WithToolCapabilities(false))
	handler := func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		f.calls++
		args := req.GetArguments()
		if len(args) != 3 || args["owner"] != "example" || args["repo"] != "demo" || req.GetInt("pull_number", 0) != 42 {
			return mcp.NewToolResultError("wrong arguments"), nil
		}
		switch f.mode {
		case "changed_after":
			f.authority.AccessRevision = "revoked"
		case "large":
			return mcp.NewToolResultText(strings.Repeat("a", pluginReadLimit+1)), nil
		case "error":
			return mcp.NewToolResultError("not returned"), nil
		}
		return mcp.NewToolResultText("review fixture"), nil
	}
	s.AddTool(mcp.NewTool(pluginPullReadTool), handler)
	if f.mode == "extra" {
		s.AddTool(mcp.NewTool("write"), handler)
	}
	if f.mode == "changed_before" {
		f.authority.Host = "different"
	}
	return mcpclient.NewInProcessClient(s)
}
func TestGuardedPluginMCP(t *testing.T) {
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	target := pluginReadTarget{"project", "plugin", "run", "example/demo", 42}
	current := pluginbundle.Release{ID: "plugin", Digest: "version", ComponentDigest: "bundle", Unavailable: []string{"mcpServers"}}
	catalog := map[string]any{"installed": []any{map[string]any{"activation": "active", "current": current}}}
	a, err := bindPluginRead(pluginReadAuthority{Actor: "owner", Project: "project", Package: "plugin", Account: "account", Host: "host", Repository: target.Repository, PolicyRevision: "policy", AccessRevision: "access"}, catalog)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"success", "offline", "extra", "changed_before", "changed_after", "large", "error"} {
		t.Run(mode, func(t *testing.T) {
			f := &pluginMCPFixture{authority: a}
			b := newPluginReadBroker(pluginMCPConnector{f})
			b.inventory = func(context.Context, string) (map[string]any, error) { return catalog, nil }
			if _, err := b.readGranted(ctx, target); err == nil || f.opens != 0 {
				t.Fatal("unauthorized server startup")
			}
			key, err := b.propose(ctx, target)
			if err != nil || f.opens != 0 {
				t.Fatalf("proposal %v", err)
			}
			f.mode = mode
			value, err := b.confirm(ctx, key, false)
			if mode == "success" {
				if err != nil || value != "review fixture" || f.calls != 1 {
					t.Fatalf("unexpected result %v calls=%d", err, f.calls)
				}
			} else if err == nil || value != "" {
				t.Fatal("unsafe result returned")
			}
			if mode == "offline" && f.opens != 0 {
				t.Fatal("opened while offline")
			}
			if (mode == "extra" || mode == "changed_before") && f.calls != 0 {
				t.Fatal("unexpected tool dispatch")
			}
		})
	}
}
