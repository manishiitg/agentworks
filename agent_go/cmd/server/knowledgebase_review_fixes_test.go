package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
)

func TestKnowledgebaseAccessRequiresFrozenInteractiveConfirmation(t *testing.T) {
	api, s := knowledgebaseServerTest(t)
	admin := &UserClaims{UserID: "admin", Username: "admin"}
	ctx := context.WithValue(t.Context(), UserContextKey, admin)
	acl, err := s.Call(ctx, knowledgebase.Principal{IdentityID: "admin", IsAdmin: true}, "get_knowledgebase_access", map[string]any{"folder_path": "Payments/Checkout"})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"action": "grant", "folder_path": "Payments/Checkout", "identity_id": "outsider", "role": "Reader", "expected_acl_version": knowledgeMap(acl)["acl_version"], "request_id": "approval-grant"}
	result, err := knowledgebaseAccessExecutor(ctx, agentprofiles.ToolRuntimeContext{UserID: "admin", Product: "knowledgebase"}, args)
	if err != nil {
		t.Fatal(err)
	}
	var pending struct {
		ID string `json:"proposal_id"`
	}
	if err := json.Unmarshal([]byte(result), &pending); err != nil {
		t.Fatal(err)
	}
	// Wire contract: the pending list decodes strictly into apicontract and never carries the stored backup credential.
	listReq := httptest.NewRequest(http.MethodGet, "/api/knowledgebase/access-proposals", nil)
	listReq = listReq.WithContext(context.WithValue(listReq.Context(), UserContextKey, admin))
	listed := httptest.NewRecorder()
	api.handleKnowledgebaseAccessProposals(listed, listReq)
	listBody := listed.Body.String()
	strict := json.NewDecoder(strings.NewReader(listBody))
	strict.DisallowUnknownFields()
	var proposals apicontract.KnowledgeAccessProposalsResponse
	if err := strict.Decode(&proposals); err != nil || len(proposals.Proposals) != 1 || proposals.Proposals[0].ID != pending.ID || proposals.Proposals[0].Owner != "admin" {
		t.Fatalf("access proposals do not match the contract: %v %s", err, listBody)
	}
	if strings.Contains(listBody, "encrypted_pat") {
		t.Fatal("access proposals exposed the stored backup credential field")
	}
	outsider := knowledgebase.Principal{IdentityID: "outsider"}
	if _, err := s.Call(ctx, outsider, "read_knowledgebase", map[string]any{"path": "Payments/Checkout/retries.md"}); err == nil {
		t.Fatal("grant executed before human confirmation")
	}
	approve := func(claims *UserClaims, id string, approve bool) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"id": id, "approve": approve})
		req := httptest.NewRequest(http.MethodPost, "/api/knowledgebase/access-proposals", strings.NewReader(string(body)))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		w := httptest.NewRecorder()
		api.handleKnowledgebaseAccessProposals(w, req)
		return w
	}
	if w := approve(&UserClaims{UserID: "outsider", Username: "outsider"}, pending.ID, true); w.Code != 404 {
		t.Fatal("other user confirmed proposal", w.Code, w.Body.String())
	}
	if w := approve(&UserClaims{UserID: "admin", ExecutionPrincipal: &ExecutionPrincipal{Kind: "scheduled"}}, pending.ID, true); w.Code != 403 {
		t.Fatal("unattended caller approved proposal", w.Code)
	}
	if w := approve(admin, pending.ID, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := s.Call(ctx, outsider, "read_knowledgebase", map[string]any{"path": "Payments/Checkout/retries.md"}); err != nil {
		t.Fatal("approved grant not live", err)
	}
	if w := approve(admin, pending.ID, true); w.Code != 404 {
		t.Fatal("consumed proposal replayed", w.Code)
	}
}

func TestKnowledgebaseToolsFollowProjectAccessAndOAuthIsExplicit(t *testing.T) {
	s, p, workspace, _ := knowledgeIntegrationFixture(t)
	if tools, _, _ := createKnowledgebaseTools("admin", "no-config"); len(tools) != 0 {
		t.Fatal("ambient tools registered")
	}
	project, err := knowledgeProjectLoad(t.Context(), "admin", workspace, true)
	if err != nil {
		t.Fatal(err)
	}
	p.AccessOnly = true
	knowledgeDispatchTest(t, s, p, "brain_access", map[string]any{"action": "set_project_access", "workspace_path": workspace, "mode": "read", "expected_manifest_version": project.Version, "request_id": "review-binding"})
	tools, _, _ := createKnowledgebaseTools("admin", "initial-registration", workspace)
	// browse, read, and access (inspect) for a read-only project.
	if len(tools) != 3 {
		t.Fatalf("bound project has %d tools", len(tools))
	}
	scopes, ok := validMCPOAuthScopes("knowledgebase:read knowledgebase:write")
	if !ok || len(scopes) != 2 {
		t.Fatal(scopes, ok)
	}
	if _, ok := validMCPOAuthScopes("knowledgebase:write"); ok {
		t.Fatal("write scope without read accepted")
	}
	if slices.Contains(mcpOAuthDefaultScopes, "knowledgebase:write") {
		t.Fatal("ambient OAuth write grant")
	}
	config, err := knowledgebaseConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cliSeatbeltProtectedRoots(), config.Root) {
		t.Fatal("custom root unprotected")
	}
}

func TestKnowledgebaseEmptyDirectoryDoesNotDisableLastSnapshot(t *testing.T) {
	_, s := knowledgebaseServerTest(t)
	withMemoryUserDirectory(t, `{"users":[]}`)
	if err := knowledgebaseSyncIdentities(t.Context(), s); err == nil {
		t.Fatal("empty authority snapshot accepted")
	}
	if _, err := s.Call(t.Context(), knowledgebase.Principal{IdentityID: "priya"}, "read_knowledgebase", map[string]any{"path": "Payments/Checkout/retries.md"}); err != nil {
		t.Fatal("last known identity snapshot erased", err)
	}
}

func TestKnowledgebaseActivityEndpointRemoved(t *testing.T) {
	api, _ := knowledgebaseServerTest(t)
	req := httptest.NewRequest(http.MethodGet, "/api/knowledgebase/activity", nil).WithContext(context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "admin", Username: "admin"}))
	w := httptest.NewRecorder()
	api.handleKnowledgebaseViewer(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("activity endpoint remains available: %d", w.Code)
	}
}
