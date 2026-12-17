package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/mark3labs/mcp-go/mcp"
)

func TestExternalVaultMCPToolsAndSearch(t *testing.T) {
	rows := []vaultRuntimeServer{
		{
			ID:       "c-linear-1",
			Label:    "Linear",
			Provider: "linear",
			Tools: []vaultRuntimeTool{
				{
					Name:        "list_issues",
					Description: "List Linear issues for a team.\nExtra detail.",
					InputSchema: json.RawMessage(`{"type":"object","properties":{"team":{"type":"string"}}}`),
				},
			},
		},
		{
			ID:       "c-slack-1",
			Label:    "Company Slack",
			Provider: "slack",
			Tools: []vaultRuntimeTool{
				{
					Name:        "post_message",
					Description: "",
				},
			},
		},
	}

	tools := externalVaultMCPToolsFromRows(rows)
	if len(tools) != 2 {
		t.Fatalf("got %d tools, want 2", len(tools))
	}
	if tools[0].Name != "vault.linear.list_issues" {
		t.Fatalf("tool[0].Name = %q, want vault.linear.list_issues", tools[0].Name)
	}
	if !strings.Contains(tools[0].Description, "[Vault · Linear]") {
		t.Fatalf("tool[0].Description = %q, want Vault label prefix", tools[0].Description)
	}
	if tools[1].Name != "vault.slack.post_message" {
		t.Fatalf("tool[1].Name = %q, want vault.slack.post_message", tools[1].Name)
	}

	res := externalMCPSearchTools(map[string]any{"query": "linear issues"}, tools)
	if res == nil || res.IsError {
		t.Fatalf("search failed: %+v", res)
	}
	var text string
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			text = tc.Text
			break
		}
	}
	if !strings.Contains(text, "vault.linear.list_issues") {
		t.Fatalf("search result %q did not match vault.linear.list_issues", text)
	}
}

func TestExternalVaultMCPHelpersAndSharedURISegment(t *testing.T) {
	alias, name, ok := parseExternalVaultMCPToolName("vault.linear.list_issues")
	if !ok || alias != "linear" || name != "list_issues" {
		t.Fatalf("parseExternalVaultMCPToolName = (%q, %q, %v)", alias, name, ok)
	}
	if _, _, ok := parseExternalVaultMCPToolName("vault.broken"); ok {
		t.Fatal("expected invalid vault tool name to fail")
	}
	if !externalMCPAPISpecNeedsVault(map[string]any{}) {
		t.Fatal("expected omitted names to include Vault tools")
	}
	if externalMCPAPISpecNeedsVault(map[string]any{"names": []any{"messages", "company_skills"}}) {
		t.Fatal("expected non-vault names not to query Vault")
	}
	if !externalMCPAPISpecNeedsVault(map[string]any{"names": []any{"messages", "vault.linear.list_issues"}}) {
		t.Fatal("expected vault name in names to query Vault")
	}

	seg := externalMCPSharedSegment("eng-plugin:deploy-check")
	if seg != "eng-plugin--deploy-check" {
		t.Fatalf("segment = %q", seg)
	}
	if _, err := mcpclient.ValidateRemoteSkillName(seg); err != nil {
		t.Fatalf("ValidateRemoteSkillName(%q) failed: %v", seg, err)
	}
	uri := "skill://shared/" + seg + "/SKILL.md"
	if _, err := mcpclient.ValidateSkillURI(uri); err != nil {
		t.Fatalf("ValidateSkillURI(%q) failed: %v", uri, err)
	}
}
