package server

import (
	"context"
	"errors"
	"log"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
)

// The trusted host supplies a *dedicated* client for one admitted read.
// Its factory owns account selection and credentials. Never accept a manifest
// command, URL, environment or an existing shared service's Close method.
type pluginMCPHost interface {
	Inspect(context.Context, pluginReadTarget) (pluginReadAuthority, error)
	OpenRead(context.Context, pluginReadDecision) (*mcpclient.Client, error)
}

type pluginMCPConnector struct{ host pluginMCPHost }

const pluginPullReadTool = "get_pull_request"
const pluginReadLimit = 256 << 10

var pluginRepo = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,99}$`)

func (c pluginMCPConnector) Inspect(ctx context.Context, t pluginReadTarget) (pluginReadAuthority, error) {
	if c.host == nil || !pluginRepo.MatchString(t.Repository) || strings.Contains(t.Repository, "..") || t.Pull < 1 {
		return pluginReadAuthority{}, errors.New("invalid repository or pull request")
	}
	return c.host.Inspect(ctx, t)
}

func (c pluginMCPConnector) ReadPull(parent context.Context, d pluginReadDecision) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	authorized := func() bool {
		if ctx.Err() != nil {
			return false
		}
		a, err := c.Inspect(ctx, d.Target)
		return err == nil && a == d.Authority && ctx.Err() == nil
	}
	if !authorized() {
		return "", pluginReadDenied("host_changed")
	}
	client, err := c.host.OpenRead(ctx, d)
	if err != nil || client == nil {
		return "", pluginReadDenied("host_unavailable")
	}
	defer client.Close()
	if ctx.Err() != nil || client.Start(ctx) != nil {
		return "", pluginReadDenied("mcp_start_failed")
	}
	init := mcp.InitializeRequest{}
	init.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	init.Params.ClientInfo = mcp.Implementation{Name: "agentworks-plugin-read", Version: "1"}
	if _, err = client.Initialize(ctx, init); err != nil {
		return "", pluginReadDenied("mcp_handshake_failed")
	}
	tools, err := client.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil || tools == nil || tools.NextCursor != "" || len(tools.Tools) != 1 || tools.Tools[0].Name != pluginPullReadTool {
		return "", pluginReadDenied("unexpected_capabilities")
	}
	if !authorized() {
		return "", pluginReadDenied("authority_changed")
	}
	owner, repo, _ := strings.Cut(d.Target.Repository, "/")
	// No model arguments are forwarded. The account, run and approval handle
	// deliberately do not travel as tool arguments.
	result, err := client.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name: pluginPullReadTool, Arguments: map[string]any{"owner": owner, "repo": repo, "pull_number": d.Target.Pull},
	}})
	if err != nil || result == nil || result.IsError || result.NeedsInput() || len(result.Content) != 1 || !authorized() {
		return "", pluginReadDenied("mcp_read_failed")
	}
	part, ok := result.Content[0].(mcp.TextContent)
	if !ok || len(part.Text) > pluginReadLimit || !utf8.ValidString(part.Text) {
		return "", pluginReadDenied("invalid_mcp_result")
	}
	log.Printf("[PLUGIN_READ] event=mcp_result bytes=%d", len(part.Text))
	return part.Text, nil
}
