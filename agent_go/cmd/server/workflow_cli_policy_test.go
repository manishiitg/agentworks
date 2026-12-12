package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/clisecurity"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// PLAT-746-355: Workshop children had grants but no enforced launch policy,
// so native Codex became read-only. The child must get its guard, not its parent's.
func TestWorkflowChildPolicyUsesDedicatedGuard(t *testing.T) {
	docs, state := t.TempDir(), t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	t.Setenv("AGENTWORKS_STATE_ROOT", state)
	t.Setenv("MULTI_USER_MODE", "")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	store, err := clisecurity.NewStore(filepath.Join(state, "security"))
	if err != nil {
		t.Fatal(err)
	}
	api := &StreamingAPI{cliSecurityStore: store}
	oldOS, oldRunner, oldShellWrap, oldSeatbelt := cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable, cliSeatbeltAvailable
	cliLandlockShellWrapAvailable = func(string) (bool, string) { return true, "ok" }
	t.Cleanup(func() {
		cliHostOS, cliLandlockRunner, cliLandlockShellWrapAvailable, cliSeatbeltAvailable = oldOS, oldRunner, oldShellWrap, oldSeatbelt
	})
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	for _, workflow := range []string{"Workflow/example", "Crew/example"} {
		t.Run(workflow, func(t *testing.T) {
			session := t.Name()
			output := workflow + "/runs/run-one/execution/step-one"
			if workflow == "Crew/example" {
				if err := os.MkdirAll(filepath.Join(docs, "Crew/example"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(docs, "_system/crew-data/example"), 0700); err != nil {
					t.Fatal(err)
				}
				registry := filepath.Join(state, "ownership")
				if err := os.MkdirAll(registry, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(registry, "projects.json"), []byte(`{"projects":{"example":{"product":"work","folder":"example","owner_id":"owner","project_id":"example"}}}`), 0600); err != nil {
					t.Fatal(err)
				}
				if _, found, err := crewStorageRoots(workflow); err != nil || !found {
					t.Fatalf("missing Crew binding: found=%v error=%v", found, err)
				}
			}
			common.SetSessionFolderGuard(session, []string{workflow}, []string{output})
			common.SetSessionWorkflowPath(session, workflow)
			// The database exists, so its block is mounted over; a missing one is left out (PLAT-746-924).
			database := codingAgentWorkspaceWorkingDir(workflow + "/db/db.sqlite")
			if err := os.MkdirAll(filepath.Dir(database), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(database, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			common.SetSessionFolderGuardBlockedPaths(session, []string{workflow + "/db/db.sqlite"})
			common.SetSessionFolderGuardBlockedWritePaths(session, []string{workflow + "/planning"})
			t.Cleanup(func() { common.ClearSessionShellConfig(session) })
			for _, tc := range []struct {
				host       string
				deployMode string
				lock       bool
				want       string
			}{
				{"darwin", "local", false, "personal_host"},
				{"linux", "local", false, "personal_host"},
				{"windows", "local", false, "personal_host"},
				{"linux", "server", true, "landlock"},
				{"linux", "server", false, "bridge"},
				{"windows", "server", false, "bridge"},
			} {
				t.Run(tc.host+"-"+tc.deployMode+"-"+tc.want, func(t *testing.T) {
					cliHostOS = tc.host
					t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", tc.deployMode)
					cliSeatbeltAvailable = func() bool { return tc.lock }
					cliLandlockRunner = func() (string, bool) { return "/launcher", tc.lock }
					p, err := api.resolveWorkflowCLIPolicy(ctx, session, "codex-cli", codingAgentWorkspaceWorkingDir(workflow))
					if err != nil {
						t.Fatal(err)
					}
					if tc.want == "bridge" {
						if p != nil {
							t.Fatal("unconfined server child received native policy")
						}
						return
					}
					if tc.want == "personal_host" {
						if p == nil || !p.PersonalHostUnconfined() {
							t.Fatalf("expected personal_host policy, got %#v", p)
						}
						return
					}
					if p.Mode != llmtypes.CLISecurityModeIsolated || p.PrivateHome == "" || p.LandlockRunner != "/launcher" {
						t.Fatalf("missing server confinement: %#v", p)
					}
					if !slices.Contains(p.WorkspaceWritePaths, codingAgentWorkspaceWorkingDir(output)) || slices.Contains(p.WorkspaceWritePaths, docs) || slices.Contains(p.WorkspaceWritePaths, filepath.Join(docs, workflow)) {
						t.Fatalf("child write grant widened: %v", p.WorkspaceWritePaths)
					}
					if !slices.Contains(p.BlockedPaths, codingAgentWorkspaceWorkingDir(workflow+"/db/db.sqlite")) || !slices.Contains(p.BlockedWritePaths, codingAgentWorkspaceWorkingDir(workflow+"/planning")) {
						t.Fatalf("blocked paths dropped: %#v", p)
					}
					if !p.RunAs.Declared || p.RunAs.User != "" || p.RunAs.Root != codingAgentWorkspaceWorkingDir(workflow) {
						t.Fatalf("child borrowed parent slot: %#v", p.RunAs)
					}
				})
			}
		})
	}
}
