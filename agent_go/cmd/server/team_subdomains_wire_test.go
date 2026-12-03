package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestTeamSubdomainsWireContractsMatch ensures every non-aliased Team sub-domain
// server struct (those carrying unexported helper fields like lastWorkedAt)
// stays field-and-tag-identical to its apicontract projection, and that
// CrewPeopleReply preserves explicit `"changed": false` vs omitted `changed`.
func TestTeamSubdomainsWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "crewTeamCatchUpOwnAgent", reflect.TypeOf(crewTeamCatchUpOwnAgent{}), "apicontract.TeamCatchUpOwnAgent", reflect.TypeOf(apicontract.TeamCatchUpOwnAgent{}))
	assertWireStructFieldParity(t, "crewTeamCatchUpView", reflect.TypeOf(crewTeamCatchUpView{}), "apicontract.TeamCatchUpView", reflect.TypeOf(apicontract.TeamCatchUpView{}))
	assertWireStructFieldParity(t, "crewTeamAskTeamView", reflect.TypeOf(crewTeamAskTeamView{}), "apicontract.TeamAskTeamView", reflect.TypeOf(apicontract.TeamAskTeamView{}))
	assertWireStructFieldParity(t, "crewTeamDigestView", reflect.TypeOf(crewTeamDigestView{}), "apicontract.TeamDigestView", reflect.TypeOf(apicontract.TeamDigestView{}))
	assertWireStructFieldParity(t, "crewTeamMemoryDistillBrief", reflect.TypeOf(crewTeamMemoryDistillBrief{}), "apicontract.TeamMemoryDistillBrief", reflect.TypeOf(apicontract.TeamMemoryDistillBrief{}))

	// Explicit false must serialize as `"changed":false`, whereas preview replies omit `changed`.
	unchanged := false
	rawUnchanged, err := json.Marshal(apicontract.CrewPeopleReply{Changed: &unchanged, Note: "Already there."})
	if err != nil {
		t.Fatalf("marshal CrewPeopleReply(changed=false): %v", err)
	}
	if !strings.Contains(string(rawUnchanged), `"changed":false`) {
		t.Fatalf("expected explicit changed:false in JSON, got %s", string(rawUnchanged))
	}

	rawPreview, err := json.Marshal(apicontract.CrewPeopleReply{ConfirmNeeded: true})
	if err != nil {
		t.Fatalf("marshal CrewPeopleReply(confirm_needed=true): %v", err)
	}
	if strings.Contains(string(rawPreview), `"changed"`) {
		t.Fatalf("expected changed to be omitted on preview reply, got %s", string(rawPreview))
	}
}
