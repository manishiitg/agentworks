package server

import (
	"reflect"
	"testing"
)

func TestNormalizeBrainRepoListDeterministic(t *testing.T) {
	in := []string{
		"https://github.com/example-org/zeta.git",
		"example-org/alpha",
		"EXAMPLE-ORG/ALPHA",
		"bad/slug/extra",
		"example-org/beta",
	}
	got := normalizeBrainRepoList(in)
	want := []string{"example-org/alpha", "example-org/beta", "example-org/zeta"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeBrainRepoList = %v, want %v", got, want)
	}
}

func TestMergeWorkflowCapabilitiesPreservesBrainRepos(t *testing.T) {
	existing := WorkflowCapabilities{
		GitHubConnectionID: "11111111111111111111111111111111",
		BrainRepos:         []string{"example-org/handbook"},
	}
	incoming := &WorkflowCapabilities{
		SelectedServers: []string{"github"},
	}
	merged := mergeWorkflowCapabilitiesUpdate(existing, incoming)
	if !reflect.DeepEqual(merged.BrainRepos, existing.BrainRepos) {
		t.Fatalf("merged.BrainRepos = %v, want preserved %v", merged.BrainRepos, existing.BrainRepos)
	}
}
