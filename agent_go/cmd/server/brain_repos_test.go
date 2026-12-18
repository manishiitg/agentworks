package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/brainrepo"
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

func TestEnrichBrainSearchHitsAttachesSource(t *testing.T) {
	effective := []effectiveBrainRepo{
		{Repo: "example-org/handbook", Source: brainSourceOrganization, Sources: []string{brainSourceOrganization, brainSourceProject}},
		{Repo: "example-org/service-docs", Source: brainSourceProject, Sources: []string{brainSourceProject}},
	}
	hits := []brainrepo.SearchHit{
		{Repo: "EXAMPLE-ORG/HANDBOOK", Path: "README.md", Title: "Handbook"},
		{Repo: "example-org/service-docs", Path: "runbook.md", Title: "Runbook"},
	}
	enriched := enrichBrainSearchHits(hits, effective)
	if len(enriched) != 2 {
		t.Fatalf("got %d hits, want 2", len(enriched))
	}
	if enriched[0].Source != brainSourceOrganization || !reflect.DeepEqual(enriched[0].Sources, []string{brainSourceOrganization, brainSourceProject}) {
		t.Fatalf("hit[0] source=%q sources=%v", enriched[0].Source, enriched[0].Sources)
	}
	if enriched[1].Source != brainSourceProject || !reflect.DeepEqual(enriched[1].Sources, []string{brainSourceProject}) {
		t.Fatalf("hit[1] source=%q sources=%v", enriched[1].Source, enriched[1].Sources)
	}
}

func TestEffectiveBrainReposIncludesOrganizationRepos(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateDir)
	raw, err := json.Marshal(companyBrainReposState{
		Repos: []orgBrainRepo{
			{Repo: "example-org/zeta", Description: "Zeta docs", Access: orgBrainAccessEveryone},
			{Repo: "example-org/alpha", Description: "Alpha handbook", Access: orgBrainAccessEveryone},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, companyBrainReposFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	got := effectiveBrainRepos(context.Background(), "alice", "")
	if len(got) != 2 {
		t.Fatalf("effectiveBrainRepos = %+v, want 2 org repos", got)
	}
	if got[0].Repo != "example-org/alpha" || got[0].Source != brainSourceOrganization || got[0].Description != "Alpha handbook" {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if got[1].Repo != "example-org/zeta" || got[1].Source != brainSourceOrganization {
		t.Fatalf("got[1] = %+v", got[1])
	}
}

func TestAppendUniqueReadPaths(t *testing.T) {
	got := appendUniqueReadPaths(
		[]string{"/workspace/project", "/state/brain-repos/acme__docs/repo"},
		[]string{"/state/brain-repos/acme__docs/repo/", "/state/brain-repos/acme__handbook/repo", "", "."},
	)
	want := []string{"/workspace/project", "/state/brain-repos/acme__docs/repo", "/state/brain-repos/acme__handbook/repo"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("appendUniqueReadPaths = %v, want %v", got, want)
	}
}

func TestResolveBrainRepoAuthLocalFallbackWorksFromSource(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	oldAccounts := githubReadCLIAccounts
	githubReadCLIAccounts = func(context.Context) ([]string, error) { return nil, nil }
	t.Cleanup(func() {
		githubReadCLIAccounts = oldAccounts
		brainLocalGHCLICache.mu.Lock()
		brainLocalGHCLICache.fetched = time.Time{}
		brainLocalGHCLICache.items = nil
		brainLocalGHCLICache.mu.Unlock()
	})
	brainLocalGHCLICache.mu.Lock()
	brainLocalGHCLICache.fetched = time.Time{}
	brainLocalGHCLICache.items = nil
	brainLocalGHCLICache.mu.Unlock()

	_, acc := resolveBrainRepoAuth(context.Background(), GetDefaultUserID(), "", "acme/private-brain")
	if !acc.Pull {
		t.Fatalf("expected local fallback Pull=true on single-user local mode, got %+v", acc)
	}
}
