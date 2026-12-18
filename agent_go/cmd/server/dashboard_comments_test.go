package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// Comments on an Artifact (#7168): anyone who can open it comments; only its project's people send to the agent or
// resolve someone else's comment; a stranger gets nothing; a live dashboard takes none.
func TestArtifactCommentsFollowWhoMayOpenAndChangeThePage(t *testing.T) {
	f := newExternalToolsFixture(t)
	withProjectOwnerRegistry(t)
	t.Setenv("AUTH_SECRET", "artifact-comments-test-secret")
	t.Setenv("PUBLIC_URL", "https://example.com")
	router := mux.NewRouter()
	routes := router.PathPrefix("/api").Subrouter()
	routes.HandleFunc("/dashboards", f.api.handleDashboards).Methods(http.MethodPost)
	f.api.registerDashboardQuestionRoutes(routes)
	server := httptest.NewServer(AuthMiddleware(router))
	t.Cleanup(server.Close)
	do := func(user, method, path string, status int, body any) map[string]any {
		t.Helper()
		token, err := GenerateJWT(user, user, "")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(body)
		req, err := http.NewRequest(method, server.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		if response.StatusCode != status {
			t.Fatalf("%s %s %v as %s: %d %s, want %d", method, path, body, user, response.StatusCode, data, status)
		}
		out := map[string]any{}
		_ = json.Unmarshal(data, &out)
		return out
	}
	page := func(id string, artifact bool) string {
		t.Helper()
		call := map[string]any{"action": "create", "description": testPageDescription, "icon": testPageIcon, "image": testPageImage, "workspace": "Workflow/invoices", "dashboard_id": id, "title": "Plan", "artifact": artifact, "files": map[string]string{"index.html": "<p>Launch on 7 October</p>"}}
		do("owner", http.MethodPost, "/api/dashboards", 200, call)
		got := do("owner", http.MethodPost, "/api/dashboards", 200, map[string]any{"action": "get", "workspace": "Workflow/invoices", "dashboard_id": id})
		return "/api/dashboards/" + got["resource_id"].(string) + "/comments"
	}
	live, plan := page("sales", false), page("plan", true)
	do("owner", http.MethodGet, live, 404, nil)
	do("outsider", http.MethodGet, plan, 404, nil)
	do("outsider", http.MethodPost, plan, 404, map[string]any{"action": "add", "text": "Hello"})

	last := func(view map[string]any) map[string]any {
		t.Helper()
		comments := view["comments"].([]any)
		return comments[len(comments)-1].(map[string]any)
	}
	mine := last(do("reader", http.MethodPost, plan, 200, map[string]any{"action": "add", "text": "Use the 14th", "quote": "7 October", "where": map[string]any{"path": []int{1, 0}, "tag": "p"}}))
	theirs := last(do("owner", http.MethodPost, plan, 200, map[string]any{"action": "add", "text": "Add a sign-off column"}))
	if mine["status"] != artifactCommentNew || mine["can_resolve"] != true || theirs["where"] != nil {
		t.Fatalf("saved comments: %v %v", mine, theirs)
	}
	// A tag from someone who doesn't build the page waits for its makers (#8970).
	if asked := last(do("reader", http.MethodPost, plan, 200, map[string]any{"action": "add", "text": "@Agent add a total", "ask": true})); asked["status"] != artifactCommentAsked {
		t.Fatalf("a reader's tag: %v", asked)
	}
	do("reader", http.MethodPost, plan, 400, map[string]any{"action": "add", "text": " "})
	do("reader", http.MethodPost, plan, 403, map[string]any{"action": "send"})
	do("reader", http.MethodPost, plan, 403, map[string]any{"action": "resolve", "comment_id": theirs["comment_id"]})

	// The agent answers with its tool; a reply makes the comment new again; only people resolve it.
	answer := map[string]any{"action": "answer_comment", "workspace": "Workflow/invoices", "dashboard_id": "plan", "comment_id": mine["comment_id"], "text": "Moved to 14 October."}
	do("reader", http.MethodPost, "/api/dashboards", 403, answer)
	if got := do("owner", http.MethodPost, "/api/dashboards", 200, answer); got["status"] != artifactCommentAnswered {
		t.Fatalf("answer: %v", got)
	}
	view := do("reader", http.MethodPost, plan, 200, map[string]any{"action": "reply", "comment_id": mine["comment_id"], "text": "The 15th, sorry"})
	if first := view["comments"].([]any)[0].(map[string]any); first["status"] != artifactCommentNew || len(first["replies"].([]any)) != 2 || view["can_send"] != false {
		t.Fatalf("reply: %v", view)
	}
	view = do("reader", http.MethodPost, plan, 200, map[string]any{"action": "resolve", "comment_id": mine["comment_id"]})
	if first := view["comments"].([]any)[0].(map[string]any); first["status"] != artifactCommentResolved {
		t.Fatalf("resolve: %v", view)
	}
	if got := do("owner", http.MethodPost, "/api/dashboards", 200, answer); got["status"] != artifactCommentResolved {
		t.Fatalf("an agent's answer reopened a resolved comment: %v", got)
	}
}

// Sent comments go to the chat that last saved the page, as one message, and stay new if that chat refuses them.
func TestArtifactCommentsGoToTheAgentThatMadeThePage(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AUTH_SECRET", "artifact-comments-test-secret")
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	entries := map[string]ProductConversationRecord{}
	agents := map[string]ProductAgentIdentity{}
	for session, title := range map[string]string{"sess-main": "Main agent", "sess-plan": "Launch agent"} {
		key := "team" + codeChatSideMarker + session
		entryKey := productConversationRegistryEntryKey(crewProfileID, key)
		entries[entryKey] = ProductConversationRecord{ProfileID: crewProfileID, ConversationKey: key, ResourceID: "team", SessionID: session, Title: title, WorkspacePath: externalCommandCrewRoot}
		agents[entryKey] = ProductAgentIdentity{Name: title}
	}
	if err := defaultProductConversationRegistryStore().writeDocument(ctx, productConversationRegistryPath("owner"), productConversationRegistryDocument{Version: productConversationRegistryVersion, Entries: entries, Agents: agents}); err != nil {
		t.Fatal(err)
	}
	dashboard := func(body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		body["workspace"], body["dashboard_id"] = externalCommandCrewRoot, "plan"
		raw, _ := json.Marshal(body)
		r := adminRequest(http.MethodPost, "/api/dashboards", string(raw), owner, nil)
		w := httptest.NewRecorder()
		f.api.handleDashboards(w, r.WithContext(context.WithValue(r.Context(), common.ChatSessionIDKey, "sess-plan")))
		if w.Code != http.StatusOK {
			t.Fatalf("%v: %d %s", body["action"], w.Code, w.Body.String())
		}
		return w
	}
	dashboard(map[string]any{"action": "create", "description": testPageDescription, "icon": testPageIcon, "image": testPageImage, "title": "Plan", "artifact": true, "files": map[string]string{"index.html": "<p>Launch on 7 October</p>"}})
	target, err := f.api.dashboardTarget(ctx, owner, externalCommandCrewRoot)
	if err != nil {
		t.Fatal(err)
	}
	added, err := addArtifactComment(ctx, target.Root, "plan", "owner", "Use the 14th", "7 October", json.RawMessage(`{"tag":"span","location":{"context":"Launch dates"},"preview":"invalid-encoded-pixels"}`))
	if err != nil {
		t.Fatal(err)
	}
	var sentTo, message string
	var refused error
	previous := sendToProjectChat
	sendToProjectChat = func(_ *StreamingAPI, chat crewOwnerChat, text, _, _ string) error {
		sentTo, message = chat.Record.SessionID, text
		return refused
	}
	t.Cleanup(func() { sendToProjectChat = previous })
	var listed struct {
		Comments []artifactComment `json:"comments"`
		Agent    string            `json:"agent"`
	}
	list := func() artifactComment {
		t.Helper()
		if err := json.Unmarshal(dashboard(map[string]any{"action": "comments"}).Body.Bytes(), &listed); err != nil || len(listed.Comments) != 1 {
			t.Fatalf("comments: %v %+v", err, listed)
		}
		return listed.Comments[0]
	}
	page := map[string]any{}
	_ = json.Unmarshal(dashboard(map[string]any{"action": "get"}).Body.Bytes(), &page)
	resolved, err := f.api.resolveDashboardQuestion(ctx, owner, page["resource_id"].(string), "")
	if err != nil {
		t.Fatal(err)
	}
	// A teammate's comment on the Team's copy goes with them, marked on the Team's server (#7175).
	theirs := artifactComment{ID: "t-1", Status: artifactCommentNew, By: "teammate", ByName: "teammate", Text: "Add a budget", Replies: []artifactCommentReply{}}
	var told []artifactCommentChange
	teamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/crew-teams/online/artifact-comments/plan" || r.URL.Query().Get("folder_id") != "f1" {
			t.Errorf("Team server asked for %s", r.URL)
		}
		if r.Method == http.MethodPost {
			var change artifactCommentChange
			_ = json.NewDecoder(r.Body).Decode(&change)
			told = append(told, change)
			switch change.Action {
			case "sent":
				theirs.Status = artifactCommentSent
			case "unsent":
				theirs.Status = artifactCommentNew
			case "answer":
				theirs.Status = artifactCommentAnswered
			}
		}
		externalJSON(w, artifactCommentsPage{Comments: []artifactComment{theirs}, Me: "remote-owner", Builder: true})
	}))
	t.Cleanup(teamServer.Close)
	if err := writeDesktopConnections(GetDefaultUserID(), []desktopConnection{{ID: "saved", Server: teamServer.URL, Token: "test-session", User: UserInfo{ID: "remote-owner"}}}); err != nil {
		t.Fatal(err)
	}
	realPage := artifactTeamPageOf
	artifactTeamPageOf = func(*UserClaims, dashboardTarget, string) (artifactTeamPage, bool) {
		return artifactTeamPage{crewTeamLocal{Connection: "saved", Project: "online", FolderID: "f1"}, "plan"}, true
	}
	t.Cleanup(func() { artifactTeamPageOf = realPage })
	if n, err := f.api.sendArtifactComments(ctx, owner, resolved.Target, resolved.Document, []string{"t-1"}); err != nil || n != 1 || theirs.Status != artifactCommentSent || !strings.Contains(message, "teammate: Add a budget") || strings.Contains(message, added.ID) {
		t.Fatalf("a teammate's comment: %d %v %+v %s", n, err, told, message)
	}
	dashboard(map[string]any{"action": "answer_comment", "comment_id": "t-1", "text": "Added one."})
	if last := told[len(told)-1]; last.Action != "answer" || last.Text != "Added one." || last.Agent != "Launch agent" {
		t.Fatalf("the agent's answer to a teammate: %+v", told)
	}
	// A comment on a named-people or public share goes with them too, marked and answered on its share (#8943).
	sid := "s" + strings.Repeat("a", 22)
	onShare := artifactComment{ID: "c-9", Status: artifactCommentNew, By: "reader", ByName: "reader", Text: "Fix the date", Replies: []artifactCommentReply{}}
	var shareTold []artifactCommentChange
	shareServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/dashboards/by-code/"+sid+"/comments" {
			t.Errorf("share server asked for %s", r.URL)
		}
		if r.Method == http.MethodPost {
			var change artifactCommentChange
			_ = json.NewDecoder(r.Body).Decode(&change)
			shareTold = append(shareTold, change)
			switch change.Action {
			case "sent":
				onShare.Status = artifactCommentSent
			case "unsent":
				onShare.Status = artifactCommentNew
			case "answer":
				onShare.Status = artifactCommentAnswered
			}
		}
		externalJSON(w, artifactCommentsPage{Comments: []artifactComment{onShare}, Me: "remote-owner", Builder: true})
	}))
	t.Cleanup(shareServer.Close)
	realShares := artifactSharePagesOf
	artifactSharePagesOf = func(*UserClaims, dashboardTarget, string) (artifactSharePages, bool) {
		return artifactSharePages{user: GetDefaultUserID(), conn: desktopConnection{ID: "share", Server: shareServer.URL, Token: "test-session", User: UserInfo{ID: "remote-owner"}}, ids: []string{sid}}, true
	}
	t.Cleanup(func() { artifactSharePagesOf = realShares })
	shareComment := artifactShareCommentID + sid + ".c-9"
	if n, err := f.api.sendArtifactComments(ctx, owner, resolved.Target, resolved.Document, []string{shareComment}); err != nil || n != 1 || onShare.Status != artifactCommentSent || !strings.Contains(message, "Fix the date") {
		t.Fatalf("a comment on a share: %d %v %+v %s", n, err, shareTold, message)
	}
	dashboard(map[string]any{"action": "answer_comment", "comment_id": shareComment, "text": "Fixed."})
	if last := shareTold[len(shareTold)-1]; last.Action != "answer" || last.Comment != "c-9" || last.Text != "Fixed." {
		t.Fatalf("the agent's answer on a share: %+v", shareTold)
	}
	// Tagged comments go when none are named (#8970): the Team's at once, a share's only when the maker names it.
	theirs.Status, onShare.Status = artifactCommentAsked, artifactCommentAsked
	if n, err := f.api.sendArtifactComments(ctx, owner, resolved.Target, resolved.Document, nil); err != nil || n != 1 || theirs.Status != artifactCommentSent || onShare.Status != artifactCommentAsked {
		t.Fatalf("tagged comments: %d %v team=%s share=%s", n, err, theirs.Status, onShare.Status)
	}
	artifactSharePagesOf = realShares
	artifactTeamPageOf = realPage
	refused = io.ErrUnexpectedEOF
	if _, err := f.api.sendArtifactComments(ctx, owner, resolved.Target, resolved.Document, []string{added.ID}); err == nil || !strings.Contains(err.Error(), "Launch agent is not running") || list().Status != artifactCommentAsked {
		t.Fatalf("a refused send waits for the agent: %v %+v", err, listed)
	}
	refused = nil
	if n, err := f.api.sendArtifactComments(ctx, owner, resolved.Target, resolved.Document, nil); err != nil || n != 1 {
		t.Fatalf("send: %d %v", n, err)
	}
	shown, forAgent, _ := strings.Cut(message, agentOnlyMarker)
	if !strings.Contains(forAgent, "Launch dates") || strings.Contains(message, "invalid-encoded-pixels") || sentTo != "sess-plan" || strings.Contains(shown, added.ID) || !strings.Contains(forAgent, added.ID) || !strings.Contains(message, "7 October") || list().Status != artifactCommentSent || listed.Agent != "Launch agent" {
		t.Fatalf("sent to %q: %s %+v", sentTo, message, listed)
	}
}

// Regression tests for A1 (co-owner comments must not reach owner's Only-me chat or arbitrary latest_agent)
// and A2 (non-builder viewers must not see Agent; private chat Title must never leak as Agent name) (#7599).
func TestArtifactCommentsA1A2VisibilityAndTitlePrivacy(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "artifact-comments-a1a2-secret")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]},{"id":"coowner","username":"coowner","role":"member","products":["work"]},{"id":"viewer","username":"viewer","role":"member","products":["work"]}]}`)
	if _, err := defaultProjectOwners().AddCoOwner("work", "test-team", "coowner"); err != nil {
		t.Fatal(err)
	}

	owner := &UserClaims{UserID: "owner", Username: "owner"}
	coowner := &UserClaims{UserID: "coowner", Username: "coowner"}
	viewer := &UserClaims{UserID: "viewer", Username: "viewer"}
	ownerCtx := context.WithValue(context.Background(), UserContextKey, owner)
	coownerCtx := context.WithValue(context.Background(), UserContextKey, coowner)
	viewerCtx := context.WithValue(context.Background(), UserContextKey, viewer)

	// Owner has a private (Only-me, InTeam: false) chat whose Title contains sensitive text and no Identity.Name,
	// plus a non-default visible side chat (to verify latest_agent fallback is removed).
	privKey := "team" + codeChatSideMarker + "sess-private"
	privEntryKey := productConversationRegistryEntryKey(crewProfileID, privKey)
	sideKey := "team" + codeChatSideMarker + "sess-side"
	sideEntryKey := productConversationRegistryEntryKey(crewProfileID, sideKey)
	if err := defaultProductConversationRegistryStore().writeDocument(ownerCtx, productConversationRegistryPath("owner"), productConversationRegistryDocument{
		Version: productConversationRegistryVersion,
		Entries: map[string]ProductConversationRecord{
			privEntryKey: {
				ProfileID:       crewProfileID,
				ConversationKey: privKey,
				ResourceID:      "team",
				SessionID:       "sess-private",
				Title:           "Secret board acquisition notes",
				WorkspacePath:   externalCommandCrewRoot,
				UpdatedAt:       "2026-12-13T05:00:00Z",
			},
			sideEntryKey: {
				ProfileID:       crewProfileID,
				ConversationKey: sideKey,
				ResourceID:      "team",
				SessionID:       "sess-side",
				Title:           "Side chat",
				WorkspacePath:   externalCommandCrewRoot,
				UpdatedAt:       "2026-12-13T05:05:00Z",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeam(crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		Agents: map[string]crewTeamRegisteredAgent{
			"priv-agent": {ID: "priv-agent", OwnerID: "owner", ChatKey: privKey, Name: "Private agent", InTeam: false},
			"side-agent": {ID: "side-agent", OwnerID: "owner", ChatKey: sideKey, Name: "Side agent", InTeam: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Owner creates an Artifact from that private chat (so artifact_agents points to owner's Only-me chat).
	raw, _ := json.Marshal(map[string]any{"action": "create", "description": testPageDescription, "icon": testPageIcon, "image": testPageImage, "workspace": externalCommandCrewRoot, "dashboard_id": "plan", "title": "Plan", "artifact": true, "files": map[string]string{"index.html": "<p>Draft</p>"}})
	w := httptest.NewRecorder()
	req := adminRequest(http.MethodPost, "/api/dashboards", string(raw), owner, nil)
	f.api.handleDashboards(w, req.WithContext(context.WithValue(req.Context(), common.ChatSessionIDKey, "sess-private")))
	if w.Code != http.StatusOK {
		t.Fatalf("create artifact: %d %s", w.Code, w.Body.String())
	}

	target, err := f.api.dashboardTarget(ownerCtx, owner, externalCommandCrewRoot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addArtifactComment(coownerCtx, target.Root, "plan", "coowner", "Please update Q4", "Draft", nil); err != nil {
		t.Fatal(err)
	}

	// A2: Owner's own view sees CanSend=true, but unnamed private chat falls back to "The agent", NEVER Record.Title.
	ownerView, err := artifactCommentsView(ownerCtx, owner, target, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if !ownerView.CanSend || ownerView.Agent != "The agent" || strings.Contains(ownerView.Agent, "Secret") {
		t.Fatalf("A2 owner view leaked private title or broke CanSend: %+v", ownerView)
	}

	// A2: Non-builder viewer must not receive Agent name at all.
	viewerTarget := target
	viewerTarget.Edit = false
	viewerView, err := artifactCommentsView(viewerCtx, viewer, viewerTarget, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if viewerView.CanSend || viewerView.Agent != "" {
		t.Fatalf("A2 non-builder viewer received agent info: %+v", viewerView)
	}

	// A1: Co-owner must NOT see or send comments to owner's Only-me chat (and no latest_agent fallback).
	if chat, source, ok := artifactCommentAgent(coownerCtx, "coowner", target, "plan"); ok || source != "no_visible_agent" {
		t.Fatalf("A1 coowner reached owner Only-me chat: ok=%t source=%q chat=%+v", ok, source, chat)
	}
	coownerView, err := artifactCommentsView(coownerCtx, coowner, target, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if coownerView.CanSend || coownerView.Agent != "" {
		t.Fatalf("A1 coowner view advertised Only-me agent: %+v", coownerView)
	}
	sentToPrivate := false
	prevSend := sendToProjectChat
	sendToProjectChat = func(_ *StreamingAPI, chat crewOwnerChat, _, _, _ string) error {
		sentToPrivate = true
		return nil
	}
	t.Cleanup(func() { sendToProjectChat = prevSend })
	if _, err := f.api.sendArtifactComments(coownerCtx, coowner, target, dashboards.Dashboard{ID: "plan", Title: "Plan"}, nil); err == nil || sentToPrivate {
		t.Fatalf("A1 coowner sent comment to owner Only-me chat: err=%v sent=%t", err, sentToPrivate)
	}
}
