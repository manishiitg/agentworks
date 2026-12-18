package server

import (
	"reflect"
	"testing"
)

func TestExternalAgentRuleRecipientPatch(t *testing.T) {
	if !agentSourceMutates(externalCrewTeamSyncTool, "agent_rule", false) {
		t.Fatal("a sharing change must require write access")
	}
	changes := []any{
		map[string]any{"target": "team", "level": "ask"},
		map[string]any{"target": "person", "id": "member", "level": "collaborate"},
	}
	args := map[string]any{"agent_key": "agent", "access_changes": changes}
	if out, ok := externalAgentRuleArgs(args, true); !ok || !reflect.DeepEqual(out, args) {
		t.Fatal("send one complete patch to the agent-rule validator")
	}
	if _, ok := externalAgentRuleArgs(args, false); ok {
		t.Fatal("unsupported recipient patch was silently dropped")
	}
	args["share"] = true
	if _, ok := externalAgentRuleArgs(args, true); ok {
		t.Fatal("a scoped change must never fall back to a broad grant")
	}
	delete(args, "access_changes")
	if _, ok := externalAgentRuleArgs(map[string]any{"share": true, "ask_people": []string{"member"}}, true); ok {
		t.Fatal("do not ignore an unsupported recipient list and share with the Team")
	}
	if out, ok := externalAgentRuleArgs(args, false); !ok || !reflect.DeepEqual(out, args) {
		t.Fatal("existing whole-Team requests must still work")
	}
}
