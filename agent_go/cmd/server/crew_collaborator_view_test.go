package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

type collaboratorViewFixture struct {
	api         *StreamingAPI
	project     string
	root        string
	agentAKey   string
	agentBKey   string
	agentAID    string
	agentBID    string
	sessionA    string
	sessionB    string
	artifactA   string
	artifactB   string
	liveAppA    string
	liveAppB    string
	shortCodeA  string
	shortCodeB  string
	resourceIDA string
	resourceIDB string
}

func setupCollaboratorViewFixture(t *testing.T) collaboratorViewFixture {
	t.Helper()
	f, _ := newExternalCrewCommandFixture(t)
	if f.api.projectActions == nil {
		f.api.projectActions = &ProjectActionDispatcher{registry: f.api.agentProfiles}
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "test-collaborator-view-auth-secret-value")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"coowner","username":"coowner","role":"member","products":["work"]},
		{"id":"teammate","username":"teammate","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]},
		{"id":"asker","username":"asker","role":"member","products":["work"]},
		{"id":"stranger","username":"stranger","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "coowner", "teammate", "outsider", "asker", "stranger")

	// Mark project private (default for new Spaces), add co-owner and Team member (User).
	if err := defaultProjectOwners().SetPrivate("work", "test-team", true); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddCoOwner("work", "test-team", "coowner"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", "test-team", "teammate"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	project := "team"
	root := externalCommandCrewRoot
	agentAKey := project + codeChatSideMarker + "alpha"
	agentBKey := project + codeChatSideMarker + "beta"
	sessionA := "sess-collab-alpha"
	sessionB := "sess-collab-beta"

	// Create a project file and a project skill to prove Collaborators cannot read Space internals.
	f.write(t, root+"/notes.md", "private project notes")
	f.write(t, root+"/skills/deploy/SKILL.md", "---\nname: deploy\ndescription: deploy\n---\nDeploy steps")

	saveTestConversationRecord(t, "owner", ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: agentAKey,
		ConversationID:  "conv-alpha",
		SessionID:       sessionA,
		WorkspacePath:   root,
		Title:           "Alpha Agent",
	})
	saveTestConversationRecord(t, "owner", ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: agentBKey,
		ConversationID:  "conv-beta",
		SessionID:       sessionB,
		WorkspacePath:   root,
		Title:           "Beta Agent",
	})
	if f.api.eventStore == nil {
		f.api.eventStore = events.NewEventStore(100)
	}
	f.api.eventStore.SetSessionOwner(sessionA, "owner")
	f.api.eventStore.SetSessionOwner(sessionB, "owner")

	agentAID := "team-agent-aaaa1111-1111-1111-1111-111111111111"
	agentBID := "team-agent-bbbb2222-2222-2222-2222-222222222222"
	team := crewTeam{
		ProjectID:       project,
		OwnerID:         "owner",
		Name:            "Space Alpha",
		On:              false,
		RegistryVersion: 1,
		SharingModel:    crewTeamSharingModel,
		People:          []crewTeamPerson{{UserID: "coowner"}, {UserID: "teammate"}},
		Agents: map[string]crewTeamRegisteredAgent{
			agentAID: {
				ID:           agentAID,
				OwnerID:      "owner",
				Tab:          "alpha",
				ChatKey:      agentAKey,
				Name:         "Alpha Agent",
				Place:        "server",
				People:       []string{"teammate", "outsider"},
				PairAccess:   &crewPairAccess{Default: "type", People: map[string]string{"teammate": "type", "outsider": "type"}},
				AskPeople:    []string{"asker"},
				AccessEdited: true,
			},
			agentBID: {
				ID:           agentBID,
				OwnerID:      "owner",
				Tab:          "beta",
				ChatKey:      agentBKey,
				Name:         "Beta Agent",
				Place:        "server",
				AccessEdited: true,
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	// Create two Artifacts (one owned by Alpha, one by Beta) and two Live Apps (one linked to Alpha, one to Beta).
	createDash := func(id, title string, artifact bool) dashboards.Dashboard {
		t.Helper()
		res, err := dashboardWorkspaceRequest(context.Background(), dashboards.Request{
			Root:     root,
			Action:   "create",
			ID:       id,
			Title:    title,
			Artifact: &artifact,
			Edit:     true,
			Files:    map[string]string{"index.html": "<!doctype html><html><body><h1>" + title + "</h1></body></html>"},
		})
		if err != nil || res.Dashboard == nil {
			t.Fatalf("create dashboard %s failed: %v", id, err)
		}
		return *res.Dashboard
	}
	artA := createDash("art-alpha", "Alpha Artifact", true)
	artB := createDash("art-beta", "Beta Artifact", true)
	appA := createDash("app-alpha", "Alpha Live App", false)
	appB := createDash("app-beta", "Beta Live App", false)

	// Record artifact_agents ownership for art-alpha -> Alpha, art-beta -> Beta.
	store, err := openArtifactCommentStore()
	if err != nil {
		t.Fatal(err)
	}
	target := dashboardTarget{Root: root, Kind: "crew", ID: project}
	saveArtifactAgent(context.Background(), store, target, artA.ID, "owner", agentAKey)
	saveArtifactAgent(context.Background(), store, target, artB.ID, "owner", agentBKey)
	store.Close()

	// Link Live Apps via appLinks receipt: app-alpha -> alpha, app-beta -> beta.
	saveLinks := func(dashID, tab string) {
		t.Helper()
		r, err := openAppReceipt("links:" + project + ":" + dashID)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(r.file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := fsutil.WriteJSONAtomic(r.file, appLinks{Agents: []string{tab}}, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saveLinks(appA.ID, "alpha")
	saveLinks(appB.ID, "beta")

	// Register short links / resource IDs for artA and artB.
	registerCode := func(d dashboards.Dashboard) (string, string) {
		row := map[string]any{}
		addDashboardQuestionResource(context.Background(), target, d, row)
		resID, _ := row["resource_id"].(string)
		shortPath, _ := row["short_path"].(string)
		return resID, strings.TrimPrefix(shortPath, "/d/")
	}
	resA, codeA := registerCode(artA)
	resB, codeB := registerCode(artB)
	_, _ = registerCode(appA)
	_, _ = registerCode(appB)

	return collaboratorViewFixture{
		api:         f.api,
		project:     project,
		root:        root,
		agentAKey:   agentAKey,
		agentBKey:   agentBKey,
		agentAID:    agentAID,
		agentBID:    agentBID,
		sessionA:    sessionA,
		sessionB:    sessionB,
		artifactA:   artA.ID,
		artifactB:   artB.ID,
		liveAppA:    appA.ID,
		liveAppB:    appB.ID,
		shortCodeA:  codeA,
		shortCodeB:  codeB,
		resourceIDA: resA,
		resourceIDB: resB,
	}
}

func collabReq(method, url string, body any, userID string, vars map[string]string) *http.Request {
	var rBody *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rBody = bytes.NewReader(raw)
	} else {
		rBody = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, url, rBody)
	if len(vars) > 0 {
		req = mux.SetURLVars(req, vars)
	}
	req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{
		UserID:   userID,
		Username: userID,
		Provider: "web",
	}))
	return req
}

func TestCollaboratorViewEndpointAndPanels(t *testing.T) {
	fx := setupCollaboratorViewFixture(t)

	getView := func(user, agent string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/collaborator-view?agent_id="+agent, nil, user, map[string]string{"project": fx.project})
		fx.api.handleCrewCollaboratorView(w, req)
		return w
	}

	// Owner & Co-owner keep full maintainer workbench unchanged.
	for _, maintainer := range []string{"owner", "coowner"} {
		w := getView(maintainer, fx.agentAID)
		if w.Code != http.StatusOK {
			t.Fatalf("%s collaborator-view = %d %s", maintainer, w.Code, w.Body.String())
		}
		var resp crewCollaboratorViewResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Collaborator || !resp.DefaultRightOpen {
			t.Fatalf("%s must not be restricted as collaborator: %+v", maintainer, resp)
		}
	}

	// Team-member Collaborator: right pane closed by default, Artifacts/Apps scoped ONLY to Alpha, plus Team panel.
	w := getView("teammate", fx.agentAID)
	if w.Code != http.StatusOK {
		t.Fatalf("teammate collaborator-view = %d %s", w.Code, w.Body.String())
	}
	var mateResp crewCollaboratorViewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &mateResp); err != nil {
		t.Fatal(err)
	}
	if !mateResp.Collaborator || mateResp.DefaultRightOpen || !mateResp.InTeam || !mateResp.CanType {
		t.Fatalf("teammate view mismatch: %+v", mateResp)
	}
	if !slices.Equal(mateResp.Panels, []string{collaboratorPanelArtifactsApps, collaboratorPanelTeam}) {
		t.Fatalf("teammate panels = %v, want [artifacts_apps team]", mateResp.Panels)
	}
	gotIDs := make([]string, 0, len(mateResp.ArtifactsApps))
	for _, it := range mateResp.ArtifactsApps {
		gotIDs = append(gotIDs, it.ID)
	}
	slices.Sort(gotIDs)
	if !slices.Equal(gotIDs, []string{fx.liveAppA, fx.artifactA}) {
		t.Fatalf("teammate artifacts_apps = %v, want [%s %s]", gotIDs, fx.liveAppA, fx.artifactA)
	}

	// Outsider Collaborator: right pane closed by default, ONLY artifacts_apps (NO team panel), scoped ONLY to Alpha.
	w = getView("outsider", fx.agentAKey)
	if w.Code != http.StatusOK {
		t.Fatalf("outsider collaborator-view = %d %s", w.Code, w.Body.String())
	}
	var outResp crewCollaboratorViewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &outResp); err != nil {
		t.Fatal(err)
	}
	if !outResp.Collaborator || outResp.DefaultRightOpen || outResp.InTeam || !outResp.CanType {
		t.Fatalf("outsider view mismatch: %+v", outResp)
	}
	if !slices.Equal(outResp.Panels, []string{collaboratorPanelArtifactsApps}) {
		t.Fatalf("outsider panels = %v, want [artifacts_apps]", outResp.Panels)
	}
	outIDs := make([]string, 0, len(outResp.ArtifactsApps))
	for _, it := range outResp.ArtifactsApps {
		outIDs = append(outIDs, it.ID)
	}
	slices.Sort(outIDs)
	if !slices.Equal(outIDs, []string{fx.liveAppA, fx.artifactA}) {
		t.Fatalf("outsider artifacts_apps = %v, want [%s %s]", outIDs, fx.liveAppA, fx.artifactA)
	}

	// Ask-only, stranger, and unpaired agentB are refused with 403 not_paired.
	for _, tc := range []struct {
		user, agent string
	}{
		{"asker", fx.agentAID},
		{"stranger", fx.agentAID},
		{"teammate", fx.agentBID},
		{"outsider", fx.agentBID},
	} {
		w := getView(tc.user, tc.agent)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s on %s: got %d %s, want 403", tc.user, tc.agent, w.Code, w.Body.String())
		}
	}
}

func TestCollaboratorSpaceInternalsRefusedAndCoOwnerUnchanged(t *testing.T) {
	fx := setupCollaboratorViewFixture(t)

	// 1. Secrets: GET /api/secrets/workflow/sources & DELETE /api/secrets/workflow/store/KEY refused for both Collaborators, allowed for Co-owner.
	for _, collab := range []string{"teammate", "outsider"} {
		w := httptest.NewRecorder()
		fx.api.handleSecretSources(w, collabReq(http.MethodGet, "/api/secrets/workflow/sources?workspace_path="+fx.root, nil, collab, nil))
		if w.Code != http.StatusForbidden && w.Code != http.StatusBadRequest {
			t.Fatalf("handleSecretSources(%s) = %d %s, want 400 or 403", collab, w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		fx.api.handleDeleteWorkflowSecret(w, collabReq(http.MethodDelete, "/api/secrets/workflow/store/DEMO?workspace_path="+fx.root, nil, collab, map[string]string{"name": "DEMO"}))
		if w.Code != http.StatusForbidden && w.Code != http.StatusBadRequest {
			t.Fatalf("handleDeleteWorkflowSecret(%s) = %d %s, want 400 or 403", collab, w.Code, w.Body.String())
		}

		// Project Vault & Company Apps scope refused for both Collaborators.
		if _, err := personalConnectionItemScope(collabReq(http.MethodGet, "/", nil, collab, nil), fx.root, false, "Vault", "Secrets"); err == nil {
			t.Fatalf("personalConnectionItemScope(%s) succeeded, want refused", collab)
		}

		// MCP connections & crew-app-uses refused.
		w = httptest.NewRecorder()
		fx.api.handleMyVaultServers(w, collabReq(http.MethodGet, "/api/vault/connections?workspace_path="+fx.root, nil, collab, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("handleMyVaultServers(%s) = %d %s, want 403", collab, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		fx.api.handleCrewAppUses(w, collabReq(http.MethodGet, "/api/crew-app-uses?crew_id="+fx.project, nil, collab, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("handleCrewAppUses(%s) = %d %s, want 403", collab, w.Code, w.Body.String())
		}

		// Files & direct file links refused.
		w = httptest.NewRecorder()
		fx.api.handleListSharedProjectFiles(w, collabReq(http.MethodGet, "/api/agent-profiles/work/shared-projects/"+fx.project+"/files", nil, collab, map[string]string{"id": "work", "project_id": fx.project}))
		if w.Code != http.StatusNotFound {
			t.Fatalf("handleListSharedProjectFiles(%s) = %d %s, want 404", collab, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		if _, _, _, handled, ok := fx.api.crewReaderSharedAsset(w, collabReq(http.MethodGet, "/api/public/file?path="+fx.root+"/notes.md", nil, collab, nil), fx.root+"/notes.md"); !handled || ok || w.Code != http.StatusForbidden {
			t.Fatalf("crewReaderSharedAsset(%s) handled=%t ok=%t code=%d, want 403", collab, handled, ok, w.Code)
		}
		w = httptest.NewRecorder()
		fx.api.handleCrewChatUpload(w, collabReq(http.MethodPost, "/api/agent-profiles/work/projects/"+fx.project+"/uploads", nil, collab, map[string]string{"id": "work", "project_id": fx.project}))
		if w.Code != http.StatusForbidden {
			t.Fatalf("handleCrewChatUpload(%s) = %d %s, want 403", collab, w.Code, w.Body.String())
		}

		// Skills refused.
		w = httptest.NewRecorder()
		called := false
		workspaceSkillRoute(false, func(rw http.ResponseWriter, r *http.Request) { called = true })(w, collabReq(http.MethodGet, "/api/skills?workspace_path="+fx.root, nil, collab, nil))
		if called || w.Code != http.StatusForbidden {
			t.Fatalf("workspaceSkillRoute(%s) called=%t code=%d, want 403", collab, called, w.Code)
		}

		// Share settings refused.
		w = httptest.NewRecorder()
		fx.api.handleCrewSharePage(w, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/share", nil, collab, map[string]string{"project": fx.project}))
		if w.Code != http.StatusForbidden {
			t.Fatalf("handleCrewSharePage(%s) = %d %s, want 403", collab, w.Code, w.Body.String())
		}

		// Functions refused.
		if _, _, status, _ := fx.api.projectActions.crewFunctionTarget(collabReq(http.MethodGet, "/api/crew-functions?project_id="+fx.project, nil, collab, nil), false); status != http.StatusForbidden {
			t.Fatalf("crewFunctionTarget(%s) = %d, want 403", collab, status)
		}

		// # menu (pair-refs) returns empty projects, agents, and skills; pair-send refuses #project/#agent/!skill.
		w = httptest.NewRecorder()
		fx.api.handleCrewTeamPairRefs(w, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/pair-refs?agent_id="+fx.agentAID, nil, collab, map[string]string{"project": fx.project}))
		if w.Code != http.StatusOK {
			t.Fatalf("handleCrewTeamPairRefs(%s) = %d %s", collab, w.Code, w.Body.String())
		}
		var refsBody struct {
			Projects []any `json:"projects"`
			Agents   []any `json:"agents"`
			Skills   struct {
				Skills []any `json:"skills"`
			} `json:"skills"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &refsBody); err != nil {
			t.Fatal(err)
		}
		if len(refsBody.Projects) != 0 || len(refsBody.Agents) != 0 || len(refsBody.Skills.Skills) != 0 {
			t.Fatalf("pair-refs(%s) leaked projects=%d agents=%d skills=%d", collab, len(refsBody.Projects), len(refsBody.Agents), len(refsBody.Skills.Skills))
		}
		admitted, status, _, _ := admitCrewPairChat(collabReq(http.MethodPost, "/api/crew-teams/"+fx.project+"/pair-send", nil, collab, nil), fx.project, fx.agentAID)
		if status != 0 {
			t.Fatalf("admitCrewPairChat(%s) failed with %d", collab, status)
		}
		w = httptest.NewRecorder()
		if _, _, ok := fx.api.crewPairRefsFromRequest(w, collabReq(http.MethodPost, "/", nil, collab, nil), fx.project, admitted, nil, nil, "deploy"); ok || w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "not_in_scope") {
			t.Fatalf("pair-send skill tag(%s) = ok:%t code:%d body:%s, want 403 not_in_scope", collab, ok, w.Code, w.Body.String())
		}
	}

	// Co-owner keeps full Space access unchanged.
	w := httptest.NewRecorder()
	fx.api.handleSecretSources(w, collabReq(http.MethodGet, "/api/secrets/workflow/sources?workspace_path="+fx.root, nil, "coowner", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("coowner handleSecretSources = %d %s, want 200", w.Code, w.Body.String())
	}
	if _, err := personalConnectionItemScope(collabReq(http.MethodGet, "/", nil, "coowner", nil), fx.root, false, "Vault", "Secrets"); err != nil {
		t.Fatalf("coowner personalConnectionItemScope failed: %v", err)
	}
	w = httptest.NewRecorder()
	fx.api.handleListSharedProjectFiles(w, collabReq(http.MethodGet, "/api/agent-profiles/work/shared-projects/"+fx.project+"/files", nil, "coowner", map[string]string{"id": "work", "project_id": fx.project}))
	if w.Code != http.StatusOK {
		t.Fatalf("coowner handleListSharedProjectFiles = %d %s, want 200", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	coSkillOK := false
	workspaceSkillRoute(false, func(rw http.ResponseWriter, r *http.Request) { coSkillOK = true; rw.WriteHeader(http.StatusOK) })(w, collabReq(http.MethodGet, "/api/skills?workspace_path="+fx.root, nil, "coowner", nil))
	if !coSkillOK {
		t.Fatalf("coowner workspaceSkillRoute blocked: %d", w.Code)
	}
	w = httptest.NewRecorder()
	fx.api.handleCrewSharePage(w, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/share", nil, "coowner", map[string]string{"project": fx.project}))
	if w.Code != http.StatusOK {
		t.Fatalf("coowner handleCrewSharePage = %d %s, want 200", w.Code, w.Body.String())
	}

	// Team panel: refused for Outsider, allowed for Team-member Collaborator and Co-owner.
	w = httptest.NewRecorder()
	fx.api.handleCrewTeamTab(w, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/tab", nil, "outsider", map[string]string{"project": fx.project}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("outsider /tab = %d, want 403", w.Code)
	}
	for _, inTeamUser := range []string{"teammate", "coowner"} {
		w = httptest.NewRecorder()
		fx.api.handleCrewTeamTab(w, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/tab", nil, inTeamUser, map[string]string{"project": fx.project}))
		if w.Code != http.StatusOK {
			t.Fatalf("%s /tab = %d %s, want 200", inTeamUser, w.Code, w.Body.String())
		}
	}
}

func TestCollaboratorArtifactsLiveAppsDirectLinksAndOutsiderSessionRead(t *testing.T) {
	fx := setupCollaboratorViewFixture(t)

	postDash := func(user string, body map[string]any) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		fx.api.handleDashboards(w, collabReq(http.MethodPost, "/api/dashboards", body, user, nil))
		return w
	}

	for _, collab := range []string{"teammate", "outsider"} {
		// List returns ONLY Alpha's Artifact and Alpha's Live App (never Beta's).
		w := postDash(collab, map[string]any{"action": "list", "workspace": fx.root})
		if w.Code != http.StatusOK {
			t.Fatalf("%s dashboards list = %d %s", collab, w.Code, w.Body.String())
		}
		var listed struct {
			Dashboards []struct {
				ID string `json:"dashboard_id"`
			} `json:"dashboards"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(listed.Dashboards))
		for _, d := range listed.Dashboards {
			ids = append(ids, d.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, []string{fx.liveAppA, fx.artifactA}) {
			t.Fatalf("%s dashboards list = %v, want [%s %s]", collab, ids, fx.liveAppA, fx.artifactA)
		}

		// Get Alpha's Artifact & Live App succeeds; Beta's returns 404.
		for _, allowed := range []string{fx.artifactA, fx.liveAppA} {
			w = postDash(collab, map[string]any{"action": "get", "workspace": fx.root, "dashboard_id": allowed})
			if w.Code != http.StatusOK {
				t.Fatalf("%s get %s = %d %s, want 200", collab, allowed, w.Code, w.Body.String())
			}
		}
		for _, blocked := range []string{fx.artifactB, fx.liveAppB} {
			w = postDash(collab, map[string]any{"action": "get", "workspace": fx.root, "dashboard_id": blocked})
			if w.Code != http.StatusNotFound {
				t.Fatalf("%s get %s = %d %s, want 404", collab, blocked, w.Code, w.Body.String())
			}
		}

		// Direct short link /d/<code>: Alpha succeeds (even for Outsider on Private Space); Beta returns 404.
		w = httptest.NewRecorder()
		fx.api.handleDashboardByCode(w, collabReq(http.MethodGet, "/api/dashboards/by-code/"+fx.shortCodeA, nil, collab, map[string]string{"code": fx.shortCodeA}))
		if w.Code != http.StatusOK {
			t.Fatalf("%s /d/%s = %d %s, want 200", collab, fx.shortCodeA, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		fx.api.handleDashboardByCode(w, collabReq(http.MethodGet, "/api/dashboards/by-code/"+fx.shortCodeB, nil, collab, map[string]string{"code": fx.shortCodeB}))
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s /d/%s = %d %s, want 404", collab, fx.shortCodeB, w.Code, w.Body.String())
		}

		// Comments on Alpha's Artifact: GET + add allowed, send refused (403); Beta's Artifact refused (404).
		w = httptest.NewRecorder()
		fx.api.handleDashboardComments(w, collabReq(http.MethodPost, "/api/dashboards/"+fx.resourceIDA+"/comments", map[string]any{"action": "add", "text": "Looks good from " + collab}, collab, map[string]string{"dashboard": fx.resourceIDA}))
		if w.Code != http.StatusOK {
			t.Fatalf("%s add comment on artA = %d %s, want 200", collab, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		fx.api.handleDashboardComments(w, collabReq(http.MethodPost, "/api/dashboards/"+fx.resourceIDA+"/comments", map[string]any{"action": "send"}, collab, map[string]string{"dashboard": fx.resourceIDA}))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s send comment on artA = %d %s, want 403", collab, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		fx.api.handleDashboardComments(w, collabReq(http.MethodGet, "/api/dashboards/"+fx.resourceIDB+"/comments", nil, collab, map[string]string{"dashboard": fx.resourceIDB}))
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s get comments on artB = %d %s, want 404", collab, w.Code, w.Body.String())
		}
	}

	// Co-owner still sees all 4 dashboards/artifacts in the Space.
	w := postDash("coowner", map[string]any{"action": "list", "workspace": fx.root})
	if w.Code != http.StatusOK {
		t.Fatalf("coowner dashboards list = %d %s", w.Code, w.Body.String())
	}
	var coListed struct {
		Dashboards []struct {
			ID string `json:"dashboard_id"`
		} `json:"dashboards"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &coListed); err != nil {
		t.Fatal(err)
	}
	if len(coListed.Dashboards) != 4 {
		t.Fatalf("coowner dashboards count = %d, want 4", len(coListed.Dashboards))
	}

	// Outsider Collaborator can read ONLY Alpha's session, binding, and chat presence — never Beta's.
	if _, ok := projectAgentForViewer(context.Background(), fx.project, "outsider", fx.agentAKey); !ok {
		t.Fatal("outsider must be admitted to paired agent Alpha via projectAgentForViewer")
	}
	if _, ok := projectAgentForViewer(context.Background(), fx.project, "outsider", fx.agentBKey); ok {
		t.Fatal("outsider must be refused unpaired agent Beta via projectAgentForViewer")
	}
	if !fx.api.crewSessionTabPeer(collabReq(http.MethodGet, "/api/sessions/"+fx.sessionA+"/events", nil, "outsider", nil), fx.sessionA) {
		t.Fatal("outsider must be admitted to paired agent Alpha session via crewSessionTabPeer")
	}
	if fx.api.crewSessionTabPeer(collabReq(http.MethodGet, "/api/sessions/"+fx.sessionB+"/events", nil, "outsider", nil), fx.sessionB) {
		t.Fatal("outsider must be refused unpaired agent Beta session via crewSessionTabPeer")
	}
	w = httptest.NewRecorder()
	fx.api.handleCrewTeamChatPresence(w, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/chat-presence?agent_id="+fx.agentAID, nil, "outsider", map[string]string{"project": fx.project}))
	if w.Code != http.StatusOK {
		t.Fatalf("outsider chat-presence Alpha = %d %s, want 200", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	fx.api.handleCrewTeamChatPresence(w, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/chat-presence?agent_id="+fx.agentBID, nil, "outsider", map[string]string{"project": fx.project}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("outsider chat-presence Beta = %d %s, want 403", w.Code, w.Body.String())
	}
}
