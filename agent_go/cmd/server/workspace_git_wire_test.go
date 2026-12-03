package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestWorkspaceGitWireContractsMatch ensures non-aliased workspaceGitRepo
// stays field-and-tag-identical to apicontract.GitRepo and that WorktreeJob
// preserves explicit exit_code:0 / ready:false wire semantics.
func TestWorkspaceGitWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "workspaceGitRepo", reflect.TypeOf(workspaceGitRepo{}), "apicontract.GitRepo", reflect.TypeOf(apicontract.GitRepo{}))

	zero := 0
	readyFalse := false
	raw, err := json.Marshal(apicontract.WorktreeJob{
		ID:         "job-1",
		Name:       "dev",
		State:      "done",
		Background: true,
		Port:       3000,
		Ready:      &readyFalse,
		ExitCode:   &zero,
	})
	if err != nil {
		t.Fatalf("marshal WorktreeJob: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, `"exit_code":0`) {
		t.Fatalf("expected explicit exit_code:0 in JSON, got %s", s)
	}
	if !strings.Contains(s, `"ready":false`) {
		t.Fatalf("expected explicit ready:false in JSON, got %s", s)
	}
}
