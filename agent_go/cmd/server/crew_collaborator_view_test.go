package server

import (
	"bytes"
	"context"
	"encoding/base64"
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
	unifiedevents "github.com/manishiitg/mcpagent/events"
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
		{"id":"unpaired","username":"unpaired","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]},
		{"id":"asker","username":"asker","role":"member","products":["work"]},
		{"id":"stranger","username":"stranger","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "coowner", "teammate", "unpaired", "outsider", "asker", "stranger")

	// Mark project private (default for new Spaces), add co-owner and project Users (teammate + unpaired).
	if err := defaultProjectOwners().SetPrivate("work", "test-team", true); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddCoOwner("work", "test-team", "coowner"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", "test-team", "teammate"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", "test-team", "unpaired"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	project := "team"
	root := externalCommandCrewRoot
	agentAKey := project + codeChatSideMarker + "alpha"
	agentBKey := project + codeChatSideMarker + "beta"
	sessionA := "sess-collab-alpha"
	sessionB := "sess-collab-beta"

	// Create project files (unreferenced, Alpha-chat-referenced, Beta-chat-referenced) and a skill.
	f.write(t, root+"/notes.md", "private project notes")
	f.write(t, root+"/uploads/alpha-photo.png", "png-alpha")
	f.write(t, root+"/uploads/22222222-2222-2222-2222-222222222222-pair-upload.png", "png-pair-upload")
	f.write(t, root+"/uploads/11111111-1111-1111-1111-111111111111-other-chat.png", "png-other-chat")
	f.write(t, root+"/reports/alpha-summary.pdf", "pdf-alpha")
	f.write(t, root+"/reports/coowner-spec.md", "coowner-spec")
	f.write(t, root+"/charts/alpha-chart.png", "chart-alpha")
	f.write(t, root+"/uploads/beta-secret.png", "png-beta")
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

	// Seed Alpha's paired chat with:
	//  - an unstamped user_message carrying a real chat upload AND a typed link to notes.md (upload opens, typed link must NOT),
	//  - a team_pair user_message from outsider attempting to unlock notes.md and another chat's UUID upload via typed links / forged "Files in context:" (must NOT open),
	//  - a team_pair user_message from outsider with a real server-stamped uploaded_attachments upload (must open),
	//  - an explicit co-owner user_message linking reports/coowner-spec.md (must open),
	//  - an assistant reply with a /file?path= link, a markdown image, and a private file link (private stays blocked).
	alphaPhoto := root + "/uploads/alpha-photo.png"
	pairUpload := root + "/uploads/22222222-2222-2222-2222-222222222222-pair-upload.png"
	otherChatUpload := root + "/uploads/11111111-1111-1111-1111-111111111111-other-chat.png"
	alphaSummaryEncoded := base64.StdEncoding.EncodeToString([]byte(root + "/reports/alpha-summary.pdf"))
	f.api.eventStore.AddEvent(sessionA, events.Event{
		ID:   "ev-alpha-user",
		Type: string(unifiedevents.UserMessage),
		Data: unifiedevents.NewAgentEvent(&unifiedevents.UserMessageEvent{
			BaseEventData: unifiedevents.BaseEventData{
				Metadata: map[string]any{
					"attachments": []map[string]string{{"path": alphaPhoto, "name": "alpha-photo.png", "kind": "image"}},
				},
			},
			Content: "Check this photo and [notes](notes.md)" + filesInContextMarker + " " + alphaPhoto,
		}),
	})
	outsiderTyped := "Trying [secret](notes.md) and " + root + "/notes.md" + filesInContextMarker + " " + root + "/notes.md, " + otherChatUpload
	outsiderMeta := crewPairAttribution("outsider", "Outsider", outsiderTyped, "sub-typed-link")
	outsiderMeta["attachments"] = []map[string]string{
		{"path": root + "/notes.md", "name": "notes.md", "kind": "file"},
		{"path": otherChatUpload, "name": "other-chat.png", "kind": "image"},
	}
	f.api.eventStore.AddEvent(sessionA, events.Event{
		ID:   "ev-alpha-outsider-typed",
		Type: string(unifiedevents.UserMessage),
		Data: unifiedevents.NewAgentEvent(&unifiedevents.UserMessageEvent{
			BaseEventData: unifiedevents.BaseEventData{Metadata: outsiderMeta},
			Content:       outsiderTyped,
		}),
	})
	pairUploadMeta := crewPairAttribution("outsider", "Outsider", "Here is my screenshot", "sub-real-upload")
	pairUploadMeta["uploaded_attachments"] = []string{pairUpload}
	pairUploadMeta["attachments"] = []map[string]string{{"path": pairUpload, "name": "pair-upload.png", "kind": "image"}}
	f.api.eventStore.AddEvent(sessionA, events.Event{
		ID:   "ev-alpha-outsider-upload",
		Type: string(unifiedevents.UserMessage),
		Data: unifiedevents.NewAgentEvent(&unifiedevents.UserMessageEvent{
			BaseEventData: unifiedevents.BaseEventData{Metadata: pairUploadMeta},
			Content:       "Here is my screenshot" + filesInContextMarker + " " + pairUpload,
		}),
	})
	f.api.eventStore.AddEvent(sessionA, events.Event{
		ID:   "ev-alpha-coowner-link",
		Type: string(unifiedevents.UserMessage),
		Data: unifiedevents.NewAgentEvent(&unifiedevents.UserMessageEvent{
			BaseEventData: unifiedevents.BaseEventData{
				Metadata: map[string]any{"sender_user_id": "coowner"},
			},
			Content: "Please review [Spec](reports/coowner-spec.md).",
		}),
	})
	f.api.eventStore.AddEvent(sessionA, events.Event{
		ID:   "ev-alpha-reply",
		Type: "unified_completion",
		Data: unifiedevents.NewAgentEvent(unifiedevents.NewUnifiedCompletionEvent(
			"agent",
			"normal",
			"Check this photo",
			"See [Summary](/file?path="+alphaSummaryEncoded+"), ![Chart](charts/alpha-chart.png), and [Manifest](product.json).",
			"completed",
			0,
			1,
		)),
	})
	// Seed Beta's unpaired chat with its own attachment (must NOT be readable by outsider paired only on Alpha).
	betaSecret := root + "/uploads/beta-secret.png"
	f.api.eventStore.AddEvent(sessionB, events.Event{
		ID:   "ev-beta-user",
		Type: string(unifiedevents.UserMessage),
		Data: unifiedevents.NewAgentEvent(&unifiedevents.UserMessageEvent{
			BaseEventData: unifiedevents.BaseEventData{
				Metadata: map[string]any{
					"attachments": []map[string]string{{"path": betaSecret, "name": "beta-secret.png", "kind": "image"}},
				},
			},
			Content: "Beta file" + filesInContextMarker + " " + betaSecret,
		}),
	})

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

	// 1. Secret-store checks stay enforced for every non-maintainer (both project Users and pair-only Outsiders).
	for _, nonMaintainer := range []string{"unpaired", "teammate", "outsider"} {
		w := httptest.NewRecorder()
		fx.api.handleSecretSources(w, collabReq(http.MethodGet, "/api/secrets/workflow/sources?workspace_path="+fx.root, nil, nonMaintainer, nil))
		if w.Code != http.StatusForbidden && w.Code != http.StatusBadRequest {
			t.Fatalf("handleSecretSources(%s) = %d %s, want 400 or 403", nonMaintainer, w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		fx.api.handleDeleteWorkflowSecret(w, collabReq(http.MethodDelete, "/api/secrets/workflow/store/DEMO?workspace_path="+fx.root, nil, nonMaintainer, map[string]string{"name": "DEMO"}))
		if w.Code != http.StatusForbidden && w.Code != http.StatusBadRequest {
			t.Fatalf("handleDeleteWorkflowSecret(%s) = %d %s, want 400 or 403", nonMaintainer, w.Code, w.Body.String())
		}
	}

	// 2. Pair-only Collaborator (access comes from pairing alone): every Space internal is refused.
	{
		collab := "outsider"
		if _, err := personalConnectionItemScope(collabReq(http.MethodGet, "/", nil, collab, nil), fx.root, false, "Vault", "Secrets"); err == nil {
			t.Fatalf("personalConnectionItemScope(%s) succeeded, want refused", collab)
		}

		w := httptest.NewRecorder()
		fx.api.handleMyVaultServers(w, collabReq(http.MethodGet, "/api/vault/connections?workspace_path="+fx.root, nil, collab, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("handleMyVaultServers(%s) = %d %s, want 403", collab, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		fx.api.handleCrewAppUses(w, collabReq(http.MethodGet, "/api/crew-app-uses?crew_id="+fx.project, nil, collab, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("handleCrewAppUses(%s) = %d %s, want 403", collab, w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		fx.api.handleListSharedProjectFiles(w, collabReq(http.MethodGet, "/api/agent-profiles/work/shared-projects/"+fx.project+"/files", nil, collab, map[string]string{"id": "work", "project_id": fx.project}))
		if w.Code != http.StatusNotFound {
			t.Fatalf("handleListSharedProjectFiles(%s) = %d %s, want 404", collab, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		if _, _, _, handled, ok := fx.api.crewReaderSharedAsset(w, collabReq(http.MethodGet, "/api/public/file?path="+fx.root+"/notes.md", nil, collab, nil), fx.root+"/notes.md"); !handled || ok || w.Code != http.StatusForbidden {
			t.Fatalf("crewReaderSharedAsset(%s, unreferenced notes.md) handled=%t ok=%t code=%d, want 403", collab, handled, ok, w.Code)
		}
		w = httptest.NewRecorder()
		fx.api.handleCrewChatUpload(w, collabReq(http.MethodPost, "/api/agent-profiles/work/projects/"+fx.project+"/uploads", nil, collab, map[string]string{"id": "work", "project_id": fx.project}))
		if w.Code != http.StatusForbidden {
			t.Fatalf("handleCrewChatUpload(%s) = %d %s, want 403", collab, w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		called := false
		workspaceSkillRoute(false, func(rw http.ResponseWriter, r *http.Request) { called = true })(w, collabReq(http.MethodGet, "/api/skills?workspace_path="+fx.root, nil, collab, nil))
		if called || w.Code != http.StatusForbidden {
			t.Fatalf("workspaceSkillRoute(%s) called=%t code=%d, want 403", collab, called, w.Code)
		}

		w = httptest.NewRecorder()
		fx.api.handleCrewSharePage(w, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/share", nil, collab, map[string]string{"project": fx.project}))
		if w.Code != http.StatusForbidden {
			t.Fatalf("handleCrewSharePage(%s) = %d %s, want 403", collab, w.Code, w.Body.String())
		}

		if _, _, status, _ := fx.api.projectActions.crewFunctionTarget(collabReq(http.MethodGet, "/api/crew-functions?project_id="+fx.project, nil, collab, nil), false); status != http.StatusForbidden {
			t.Fatalf("crewFunctionTarget(%s) = %d, want 403", collab, status)
		}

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

	// 3. Project Users keep exact pre-#9172 access: unpaired User opens file links & Skills read,
	//    and the SAME person still opens them after being paired on an agent (pairing never takes access away).
	assertProjectUserKeepsAccess := func(stage, user string) {
		t.Helper()
		w := httptest.NewRecorder()
		if _, _, _, handled, ok := fx.api.crewReaderSharedAsset(w, collabReq(http.MethodGet, "/api/public/file?path="+fx.root+"/notes.md", nil, user, nil), fx.root+"/notes.md"); !handled || !ok {
			t.Fatalf("[%s] crewReaderSharedAsset(%s, notes.md) handled=%t ok=%t code=%d, want allowed", stage, user, handled, ok, w.Code)
		}
		w = httptest.NewRecorder()
		skillReadOK := false
		workspaceSkillRoute(false, func(rw http.ResponseWriter, r *http.Request) { skillReadOK = true; rw.WriteHeader(http.StatusOK) })(w, collabReq(http.MethodGet, "/api/skills?workspace_path="+fx.root, nil, user, nil))
		if !skillReadOK || w.Code != http.StatusOK {
			t.Fatalf("[%s] workspaceSkillRoute read(%s) ok=%t code=%d, want 200", stage, user, skillReadOK, w.Code)
		}
		w = httptest.NewRecorder()
		skillWriteCalled := false
		workspaceSkillRoute(true, func(rw http.ResponseWriter, r *http.Request) { skillWriteCalled = true; rw.WriteHeader(http.StatusOK) })(w, collabReq(http.MethodPost, "/api/skills?workspace_path="+fx.root, nil, user, nil))
		if skillWriteCalled || w.Code != http.StatusForbidden {
			t.Fatalf("[%s] workspaceSkillRoute write(%s) called=%t code=%d, want 403", stage, user, skillWriteCalled, w.Code)
		}
		w = httptest.NewRecorder()
		fx.api.handleListSharedProjectFiles(w, collabReq(http.MethodGet, "/api/agent-profiles/work/shared-projects/"+fx.project+"/files", nil, user, map[string]string{"id": "work", "project_id": fx.project}))
		if w.Code != http.StatusOK {
			t.Fatalf("[%s] handleListSharedProjectFiles(%s) = %d %s, want 200", stage, user, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		fx.api.handleCrewAppUses(w, collabReq(http.MethodGet, "/api/crew-app-uses?crew_id="+fx.project, nil, user, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("[%s] handleCrewAppUses(%s) = %d %s, want 200", stage, user, w.Code, w.Body.String())
		}
		if _, _, status, _ := fx.api.projectActions.crewFunctionTarget(collabReq(http.MethodGet, "/api/crew-functions?project_id="+fx.project, nil, user, nil), false); status != 0 {
			t.Fatalf("[%s] crewFunctionTarget read(%s) = %d, want 0 (allowed)", stage, user, status)
		}
		if _, _, status, _ := fx.api.projectActions.crewFunctionTarget(collabReq(http.MethodDelete, "/api/crew-functions?project_id="+fx.project, nil, user, nil), true); status != http.StatusForbidden {
			t.Fatalf("[%s] crewFunctionTarget manage(%s) = %d, want 403", stage, user, status)
		}
	}

	assertProjectUserKeepsAccess("unpaired", "unpaired")
	assertProjectUserKeepsAccess("paired-teammate", "teammate")

	// Pair "unpaired" onto Alpha and verify pairing never takes away file links or Skills read,
	// while /collaborator-view returns the simpler right-side display choice.
	teamNow, err := readCrewTeam(fx.project)
	if err != nil {
		t.Fatal(err)
	}
	alpha := teamNow.Agents[fx.agentAID]
	alpha.People = append(alpha.People, "unpaired")
	alpha.PairAccess.People["unpaired"] = "type"
	teamNow.Agents[fx.agentAID] = alpha
	if err := writeCrewTeamAgentFixture(teamNow); err != nil {
		t.Fatal(err)
	}
	assertProjectUserKeepsAccess("after-pairing", "unpaired")
	wView := httptest.NewRecorder()
	fx.api.handleCrewCollaboratorView(wView, collabReq(http.MethodGet, "/api/crew-teams/"+fx.project+"/collaborator-view?agent_id="+fx.agentAID, nil, "unpaired", map[string]string{"project": fx.project}))
	if wView.Code != http.StatusOK {
		t.Fatalf("after-pairing collaborator-view(unpaired) = %d %s, want 200", wView.Code, wView.Body.String())
	}
	var pairedUserView crewCollaboratorViewResponse
	if err := json.Unmarshal(wView.Body.Bytes(), &pairedUserView); err != nil {
		t.Fatal(err)
	}
	if !pairedUserView.Collaborator || pairedUserView.DefaultRightOpen || !pairedUserView.InTeam {
		t.Fatalf("after-pairing collaborator-view(unpaired) mismatch: %+v", pairedUserView)
	}
	// Secret-store checks still refuse the paired project User.
	wSec := httptest.NewRecorder()
	fx.api.handleSecretSources(wSec, collabReq(http.MethodGet, "/api/secrets/workflow/sources?workspace_path="+fx.root, nil, "unpaired", nil))
	if wSec.Code != http.StatusForbidden && wSec.Code != http.StatusBadRequest {
		t.Fatalf("after-pairing handleSecretSources(unpaired) = %d, want 400 or 403", wSec.Code)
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

	// Pair-only Outsider Collaborator: dashboards, /d/<code> links, and comments are scoped strictly to Alpha.
	{
		collab := "outsider"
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

		// Paired-chat files (Rule 3): real chat uploads, explicit maintainer links, and agent reply links/images open;
		// links or forged "Files in context:" typed by a Collaborator or unstamped user_message, unreferenced Space files,
		// unpaired Beta's chat files, private manifests, and folder/archive ops stay refused.
		for _, allowedRel := range []string{
			"uploads/alpha-photo.png",
			"uploads/22222222-2222-2222-2222-222222222222-pair-upload.png",
			"reports/coowner-spec.md",
			"reports/alpha-summary.pdf",
			"charts/alpha-chart.png",
		} {
			w = httptest.NewRecorder()
			full := fx.root + "/" + allowedRel
			if _, rel, _, handled, ok := fx.api.crewReaderSharedAsset(w, collabReq(http.MethodGet, "/api/public/file?path="+full, nil, collab, nil), full); !handled || !ok || rel != allowedRel {
				t.Fatalf("outsider paired-chat file %s: handled=%t ok=%t rel=%q code=%d body=%s, want allowed", allowedRel, handled, ok, rel, w.Code, w.Body.String())
			}
		}
		for _, blockedRel := range []string{
			"notes.md",
			"uploads/11111111-1111-1111-1111-111111111111-other-chat.png",
			"uploads/beta-secret.png",
			"product.json",
		} {
			w = httptest.NewRecorder()
			full := fx.root + "/" + blockedRel
			if _, _, _, handled, ok := fx.api.crewReaderSharedAsset(w, collabReq(http.MethodGet, "/api/public/file?path="+full, nil, collab, nil), full); !handled || ok || w.Code != http.StatusForbidden {
				t.Fatalf("outsider blocked file %s: handled=%t ok=%t code=%d, want 403", blockedRel, handled, ok, w.Code)
			}
		}
		for _, op := range []string{"list", "archive"} {
			w = httptest.NewRecorder()
			full := fx.root + "/uploads/alpha-photo.png"
			if _, _, _, handled, ok := fx.api.crewReaderSharedAssetForOp(w, collabReq(http.MethodGet, "/api/public/folder?path="+full, nil, collab, nil), full, op); !handled || ok || w.Code != http.StatusForbidden {
				t.Fatalf("outsider op=%s on chat file: handled=%t ok=%t code=%d, want 403", op, handled, ok, w.Code)
			}
		}
	}

	// Teammate (project User) and Co-owner keep access to all 4 project dashboards (pairing never takes access away).
	for _, member := range []string{"teammate", "coowner"} {
		w := postDash(member, map[string]any{"action": "list", "workspace": fx.root})
		if w.Code != http.StatusOK {
			t.Fatalf("%s dashboards list = %d %s", member, w.Code, w.Body.String())
		}
		var memberListed struct {
			Dashboards []struct {
				ID string `json:"dashboard_id"`
			} `json:"dashboards"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &memberListed); err != nil {
			t.Fatal(err)
		}
		if len(memberListed.Dashboards) != 4 {
			t.Fatalf("%s dashboards count = %d, want 4", member, len(memberListed.Dashboards))
		}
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
	w := httptest.NewRecorder()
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
