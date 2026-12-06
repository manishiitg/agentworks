package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/caplayerproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
)

func TestRunRetainedPolicyAndSecretsPrepRunsInParallel(t *testing.T) {
	overlapCh := make(chan struct{})
	var sawOverlap atomic.Bool

	res := runRetainedPolicyAndSecretsPrep(
		true,
		func() (bool, bool, error) {
			select {
			case <-overlapCh:
				sawOverlap.Store(true)
			case <-time.After(150 * time.Millisecond):
			}
			time.Sleep(60 * time.Millisecond)
			return true, false, nil
		},
		func() map[string]string {
			close(overlapCh)
			time.Sleep(60 * time.Millisecond)
			return map[string]string{"SECRET_API_KEY": "test-val"}
		},
	)
	if !sawOverlap.Load() {
		t.Fatalf("expected policy and secrets prep to overlap concurrently")
	}
	if !res.compatible || res.policyErr != nil || !res.secretsReady || res.turnSecrets["SECRET_API_KEY"] != "test-val" {
		t.Fatalf("unexpected parallel prep result: %+v", res)
	}
	if res.policyMS >= 50 && res.secretsMS >= 50 && res.wallMS >= res.policyMS+res.secretsMS {
		t.Fatalf("expected wall_ms (%d) < policy_ms (%d) + secrets_ms (%d)", res.wallMS, res.policyMS, res.secretsMS)
	}
}

func TestRunRetainedPolicyAndSecretsPrepSkipsSecretsWhenNotParallel(t *testing.T) {
	var secretsCalled atomic.Int32
	res := runRetainedPolicyAndSecretsPrep(
		false,
		func() (bool, bool, error) {
			return false, false, nil
		},
		func() map[string]string {
			secretsCalled.Add(1)
			return map[string]string{"SECRET_UNUSED": "1"}
		},
	)
	if secretsCalled.Load() != 0 || res.secretsReady || res.turnSecrets != nil {
		t.Fatalf("secrets should not run when parallel=false: called=%d res=%+v", secretsCalled.Load(), res)
	}
}

func TestRunRetainedPolicyAndSecretsPrepPreservesPolicyErrorBeforeApplyingSecrets(t *testing.T) {
	policyDenied := errors.New("workflow access denied")
	res := runRetainedPolicyAndSecretsPrep(
		true,
		func() (bool, bool, error) {
			return false, false, policyDenied
		},
		func() map[string]string {
			return map[string]string{"SECRET_NEW": "must-not-be-applied"}
		},
	)
	if !errors.Is(res.policyErr, policyDenied) || res.compatible {
		t.Fatalf("expected policy error preserved, got %+v", res)
	}
}

func TestWorkflowRetainedPolicyRefusalWithParallelSecretPrep(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_edit":true}]}`)
	ws, docs := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	docs.files["Workflow/test-parallel/workflow.json"] = `{"id":"wf_test","access":{"owners":["another"]}}`

	sessionID := "sess-retained-refusal-202"
	api := &StreamingAPI{
		lastChatPolicyBySession: map[string]string{sessionID: "stale-policy"},
	}
	ctx := withVaultPermittedNamesMemo(context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"}))
	req := QueryRequest{
		SelectedFolder: "Workflow/test-parallel",
		Query:          "hello",
	}

	res := runRetainedPolicyAndSecretsPrep(
		true,
		func() (bool, bool, error) {
			return api.prepareWorkflowRetainedDeliveryWithProfile(ctx, sessionID, req, nil, true)
		},
		func() map[string]string {
			return api.turnSelectedSecretEnv(ctx, sessionID, "owner", req, nil, false, nil)
		},
	)
	if res.policyErr == nil || res.compatible {
		t.Fatalf("expected revoked workflow access to fail retained policy check, got %+v", res)
	}
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(`{}`)).WithContext(ctx)
	logQueryAdmissionRefusal(rec, httpReq, "retained_tool_policy")
	http.Error(rec, res.policyErr.Error(), http.StatusForbidden)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d, want 403", rec.Code)
	}
}

func TestResolveAgentProfileForQueryParallelPrepRaceSafe(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"admin","role":"admin","products":[]}]}`)
	registry := agentprofiles.NewRegistry()
	profile := caplayerproduct.BuiltinAgentProfile()
	profile.Product = "mcp-gateway"
	if err := registry.RegisterProfile(profile); err != nil {
		t.Fatal(err)
	}
	workspace := httptest.NewServer(&mockWorkspaceAPI{files: map[string]string{}})
	defer workspace.Close()
	t.Setenv("WORKSPACE_API_URL", workspace.URL)
	api := &StreamingAPI{agentProfiles: registry}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			selectedGlobals := []string{"EXAMPLE_SECRET"}
			req := QueryRequest{
				AgentMode:             "multi-agent",
				AgentProfileID:        profile.ID,
				SelectedFolder:        caplayerproduct.WorkspaceRoot,
				AgentProfileContext:   agentprofiles.PromptContext{ProjectTitle: "CapLayer"},
				SelectedGlobalSecrets: &selectedGlobals,
			}
			ctx := withVaultPermittedNamesMemo(context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "admin"}))
			resolved, err := api.resolveAgentProfileForQuery(ctx, &req, "admin", "caplayer-race-test")
			if err != nil {
				errs <- err
				return
			}
			if req.SelectedGlobalSecrets == nil || len(*req.SelectedGlobalSecrets) != 0 || len(resolved.ChatSecrets) != 0 {
				errs <- errors.New("expected disabled profile secrets to stay empty")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
