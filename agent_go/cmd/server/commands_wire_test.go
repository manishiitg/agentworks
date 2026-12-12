package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/commands"
)

// TestCommandsWireContractsMatch verifies that User Commands DTOs in
// pkg/commands stay 1:1 on JSON tags with pkg/apicontract and round-trip cleanly.
func TestCommandsWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "commands.CommandFrontmatter", reflect.TypeOf(commands.CommandFrontmatter{}), "apicontract.CommandFrontmatter", reflect.TypeOf(apicontract.CommandFrontmatter{}))
	assertWireStructFieldParity(t, "commands.Command", reflect.TypeOf(commands.Command{}), "apicontract.UserCommand", reflect.TypeOf(apicontract.UserCommand{}))
	assertWireStructFieldParity(t, "commands.CreateCommandRequest", reflect.TypeOf(commands.CreateCommandRequest{}), "apicontract.CreateCommandRequest", reflect.TypeOf(apicontract.CreateCommandRequest{}))
	assertWireStructFieldParity(t, "commands.UpdateCommandRequest", reflect.TypeOf(commands.UpdateCommandRequest{}), "apicontract.UpdateCommandRequest", reflect.TypeOf(apicontract.UpdateCommandRequest{}))
	assertWireStructFieldParity(t, "commands.ListCommandsResponse", reflect.TypeOf(commands.ListCommandsResponse{}), "apicontract.ListCommandsResponse", reflect.TypeOf(apicontract.ListCommandsResponse{}))

	listResp := commands.ListCommandsResponse{
		Commands: []commands.Command{{
			Frontmatter: commands.CommandFrontmatter{
				Name:        "review",
				Description: "Review the diff",
				Icon:        "search",
				Modes:       []string{"multi-agent"},
				ShowOnCard:  false,
			},
			Content:    "Review all changed files.",
			FolderName: "review",
			FilePath:   "commands/custom/review/COMMAND.md",
		}},
		Total: 1,
	}
	rawList, err := json.Marshal(listResp)
	if err != nil {
		t.Fatalf("marshal commands.ListCommandsResponse: %v", err)
	}
	if !strings.Contains(string(rawList), `"show_on_card":false`) {
		t.Fatalf("expected show_on_card to always serialize on wire: %s", string(rawList))
	}
	var decodedList apicontract.ListCommandsResponse
	if err := json.Unmarshal(rawList, &decodedList); err != nil {
		t.Fatalf("unmarshal into apicontract.ListCommandsResponse: %v", err)
	}
	if decodedList.Total != 1 || len(decodedList.Commands) != 1 || decodedList.Commands[0].Frontmatter.Name != "review" || decodedList.Commands[0].FolderName != "review" {
		t.Fatalf("round-trip mismatch: %+v", decodedList)
	}

	rawCreate, err := json.Marshal(apicontract.CreateCommandRequest{Name: "deploy", Content: "---\nname: deploy\n---\n"})
	if err != nil {
		t.Fatalf("marshal apicontract.CreateCommandRequest: %v", err)
	}
	var decodedCreate commands.CreateCommandRequest
	if err := json.Unmarshal(rawCreate, &decodedCreate); err != nil {
		t.Fatalf("unmarshal into commands.CreateCommandRequest: %v", err)
	}
	if decodedCreate.Name != "deploy" || decodedCreate.Content == "" {
		t.Fatalf("CreateCommandRequest round-trip mismatch: %+v", decodedCreate)
	}

	rawUpdate, err := json.Marshal(apicontract.UpdateCommandRequest{Content: "Updated prompt"})
	if err != nil {
		t.Fatalf("marshal apicontract.UpdateCommandRequest: %v", err)
	}
	var decodedUpdate commands.UpdateCommandRequest
	if err := json.Unmarshal(rawUpdate, &decodedUpdate); err != nil {
		t.Fatalf("unmarshal into commands.UpdateCommandRequest: %v", err)
	}
	if decodedUpdate.Content != "Updated prompt" {
		t.Fatalf("UpdateCommandRequest round-trip mismatch: %+v", decodedUpdate)
	}
}
