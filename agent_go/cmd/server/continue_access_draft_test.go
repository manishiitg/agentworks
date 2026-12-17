package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type accessDraftFixture struct {
	api         *StreamingAPI
	owner       string
	macProject  string
	chatKey     string
	connID      string
	teamID      string
	onlineProj  string
	tabReply    continueAccessTeamView
	peopleReply apicontract.CrewPeopleView
	peopleErr   int
	mutated     atomic.Int32
}

func newContinueAccessDraftFixture(t *testing.T) *accessDraftFixture {
	t.Helper()
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	ext, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("DEFAULT_USER_ID", "owner")
	continueAccessDrafts.resetForTests()
	t.Cleanup(func() { continueAccessDrafts.resetForTests() })

	f := &accessDraftFixture{
		api:        ext.api,
		owner:      "owner",
		macProject: "team",
		chatKey:    "team:chat:chat-1",
		connID:     "conn-company-1",
		teamID:     "team-srv-1",
		onlineProj: "online-proj-1",
	}
	f.tabReply = continueAccessTeamView{
		CanSwitch: true,
		People: []crewTeamTabPerson{
			{UserID: "u-owner", Name: "Owner", Note: apicontract.TeamTabPersonNoteOwner, You: true},
			{UserID: "u-maya", Name: "Maya Chen"},
			{UserID: "u-eli", Name: "Eli Park"},
			{UserID: "u-nora", Name: "Nora Lin"},
			{UserID: "u-sam", Name: "Sam Pending", Note: apicontract.TeamTabPersonNoteInvited},
		},
		OnlineProjects: []crewTeamTabOnlineProject{
			{ID: "project:online-proj-1", ProjectID: f.onlineProj, Name: "Team Online", CanMakeAgents: true},
		},
	}
	f.tabReply.Team.On = true
	f.tabReply.Team.Name = "Engineering"
	f.tabReply.Team.OwnerID = "u-owner"

	f.peopleReply = apicontract.CrewPeopleView{
		Kind:   crewKindServer,
		TeamOn: true,
		Owner:  apicontract.CrewPeoplePerson{UserID: "u-owner", Name: "Owner", Email: "owner@example.com", Owner: true, You: true, Role: crewPeopleRoleOwner},
		People: []apicontract.CrewPeoplePerson{
			{UserID: "u-maya", Name: "Maya Chen", Email: "maya@example.com", Role: crewPeopleRoleCoOwner},
			{UserID: "u-eli", Name: "Eli Park", Email: "eli@example.com", Role: crewPeopleRoleMember},
			{UserID: "u-nora", Name: "Nora Lin", Email: "nora@example.com", Role: crewPeopleRoleMember},
		},
	}

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			f.mutated.Add(1)
			http.Error(w, "mutations forbidden", http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/api/crew-teams/" + f.teamID + "/tab":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(f.tabReply)
		case "/api/crew-teams/" + f.onlineProj + "/people":
			if f.peopleErr != 0 {
				http.Error(w, "unavailable", f.peopleErr)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(f.peopleReply)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(remote.Close)

	if err := writeDesktopConnections(f.owner, []desktopConnection{{
		ID:     f.connID,
		Name:   "Example Cloud",
		Server: remote.URL,
		Token:  "test-token",
		User:   UserInfo{ID: "u-owner", Username: "owner"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(f.macProject, crewroot.SyncBinding{
		Mode:          "relay",
		PairID:        "pair-draft-test",
		Side:          "local",
		Editing:       "local",
		ConnectionID:  f.connID,
		PeerProjectID: f.teamID,
		PeerServer:    remote.URL,
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *accessDraftFixture) getDraft(t *testing.T, claims *UserClaims, project, chatKey, reqID string) *httptest.ResponseRecorder {
	t.Helper()
	target := "/api/crew-teams/" + project + "/continue-online/access-draft?key=" + chatKey + "&request_id=" + reqID
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req = mux.SetURLVars(req, map[string]string{"project": project})
	if claims != nil {
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
	}
	rec := httptest.NewRecorder()
	f.api.handleContinueAccessDraft(rec, req)
	return rec
}

func TestContinueAccessDraftHappyPathAndCoOwnerInheritedRead(t *testing.T) {
	f := newContinueAccessDraftFixture(t)
	ownerClaims := &UserClaims{UserID: f.owner, Username: "owner"}
	reqID := "550e8400-e29b-41d4-a716-446655440000"

	// Before the agent submits a draft, GET returns pending.
	pendingRec := f.getDraft(t, ownerClaims, f.macProject, f.chatKey, reqID)
	if pendingRec.Code != http.StatusOK {
		t.Fatalf("pending status = %d %s", pendingRec.Code, pendingRec.Body.String())
	}
	var pendingBody continueAccessDraftResponse
	if err := json.Unmarshal(pendingRec.Body.Bytes(), &pendingBody); err != nil || pendingBody.Status != "pending" || pendingBody.DraftRef != "" {
		t.Fatalf("pending body = %+v err=%v", pendingBody, err)
	}

	// Capture logs to verify no private request text or teammate names are logged.
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	canaryRequest := "SECRET_OWNER_PHRASE_991 let Eli reply and keep Nora out"
	out, err := f.api.continueAccessDraftTool(context.Background(), f.owner, f.macProject, f.chatKey, map[string]any{
		"request_id":     reqID,
		"access_request": canaryRequest,
		"access_default": "ask",
		"access_exceptions": []any{
			map[string]any{"name": "Eli", "level": "reply"},
			map[string]any{"name": "nora@example.com", "level": "none"},
		},
	})
	if err != nil {
		t.Fatalf("continueAccessDraftTool failed: %v", err)
	}
	if f.mutated.Load() != 0 {
		t.Fatalf("remote mutations = %d, want 0 (draft must never grant)", f.mutated.Load())
	}

	if _, hasRef := out["draft_ref"]; hasRef {
		t.Fatalf("tool output must not expose draft_ref to agent chat: %+v", out)
	}

	// GET now returns ready with canonical names and draft_ref; Maya stays at default "ask" (not auto-elevated to Pair "read").
	readyRec := f.getDraft(t, ownerClaims, f.macProject, f.chatKey, reqID)
	if readyRec.Code != http.StatusOK {
		t.Fatalf("ready status = %d %s", readyRec.Code, readyRec.Body.String())
	}
	var readyBody continueAccessDraftResponse
	if err := json.Unmarshal(readyRec.Body.Bytes(), &readyBody); err != nil {
		t.Fatalf("decode ready body: %v", err)
	}
	draftRef := readyBody.DraftRef
	if readyBody.Status != "ready" || !strings.HasPrefix(draftRef, "draft:") || readyBody.DefaultLevel != "ask" {
		t.Fatalf("ready body = %+v", readyBody)
	}
	wantExceptions := []continueAccessDraftException{
		{Name: "Eli Park", Level: "reply"},
		{Name: "Nora Lin", Level: "none"},
	}
	if len(readyBody.Exceptions) != len(wantExceptions) {
		t.Fatalf("exceptions = %+v, want %+v", readyBody.Exceptions, wantExceptions)
	}
	for i := range wantExceptions {
		if readyBody.Exceptions[i] != wantExceptions[i] {
			t.Fatalf("exceptions[%d] = %+v, want %+v", i, readyBody.Exceptions[i], wantExceptions[i])
		}
	}

	// Resolve effective snapshot via reviewedContinueAccess: every eligible non-maker is present, including explicit "none".
	eff, err := reviewedContinueAccess(f.owner, f.macProject, f.chatKey, f.connID, f.teamID, f.onlineProj, draftRef)
	if err != nil {
		t.Fatalf("reviewedContinueAccess failed: %v", err)
	}
	if len(eff) != 3 || eff["u-eli"] != "reply" || eff["u-maya"] != "ask" || eff["u-nora"] != "none" {
		t.Fatalf("effective = %+v, want {u-eli:reply, u-maya:ask, u-nora:none}", eff)
	}
	if _, hasSelf := eff["u-owner"]; hasSelf {
		t.Fatalf("self included in effective map: %+v", eff)
	}
	if _, hasInvited := eff["u-sam"]; hasInvited {
		t.Fatalf("invited user included in effective map: %+v", eff)
	}

	// Mutating returned snapshot must not affect stored draft.
	eff["u-nora"] = "reply"
	eff2, err := reviewedContinueAccess(f.owner, f.macProject, f.chatKey, f.connID, f.teamID, f.onlineProj, draftRef)
	if err != nil || len(eff2) != 3 || eff2["u-nora"] != "none" {
		t.Fatalf("defensive copy violated: eff2=%+v err=%v", eff2, err)
	}

	// Logs must never leak owner request text or teammate names.
	logged := logBuf.String()
	for _, secret := range []string{"SECRET_OWNER_PHRASE_991", "Maya Chen", "Eli Park", "Nora Lin", "nora@example.com"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("private info %q leaked to log: %s", secret, logged)
		}
	}
}

// Regression (#8781): default "none" survives for every eligible non-maker in effective and reviewedContinueAccess,
// and an inherited project co-owner stays "none" instead of being auto-elevated to "read" (which would silently grant Ask/Pair).
func TestContinueAccessDraftDefaultNoneAndCoOwnerDoesNotGainAsk(t *testing.T) {
	f := newContinueAccessDraftFixture(t)
	if _, err := f.api.continueAccessDraftTool(context.Background(), f.owner, f.macProject, f.chatKey, map[string]any{
		"request_id":     "req-default-none",
		"access_request": "Only Eli can read and ask",
		"access_default": "none",
		"access_exceptions": []any{
			map[string]any{"name": "Eli Park", "level": "read"},
		},
	}); err != nil {
		t.Fatalf("continueAccessDraftTool failed: %v", err)
	}
	rec := f.getDraft(t, &UserClaims{UserID: f.owner, Username: "owner"}, f.macProject, f.chatKey, "req-default-none")
	var body continueAccessDraftResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Status != "ready" || body.DraftRef == "" {
		t.Fatalf("GET default-none draft = %d %+v err=%v", rec.Code, body, err)
	}
	if len(body.Exceptions) != 1 || body.Exceptions[0] != (continueAccessDraftException{Name: "Eli Park", Level: "read"}) {
		t.Fatalf("exceptions = %+v, want only Eli Park=read (co-owner Maya must not be elevated to read/ask)", body.Exceptions)
	}
	eff, err := reviewedContinueAccess(f.owner, f.macProject, f.chatKey, f.connID, f.teamID, f.onlineProj, body.DraftRef)
	if err != nil {
		t.Fatalf("reviewedContinueAccess failed: %v", err)
	}
	if len(eff) != 3 || eff["u-eli"] != "read" || eff["u-maya"] != "none" || eff["u-nora"] != "none" {
		t.Fatalf("effective = %+v, want {u-eli:read, u-maya:none, u-nora:none}", eff)
	}
}

func TestContinueAccessDraftNewOnlineProjectAndZeroAccess(t *testing.T) {
	f := newContinueAccessDraftFixture(t)
	f.tabReply.OnlineProjects = nil // Team has no online project yet -> targetProject == ""

	if _, err := f.api.continueAccessDraftTool(context.Background(), f.owner, f.macProject, f.chatKey, map[string]any{
		"request_id":     "req-new-proj-1",
		"access_request": "Only Eli can ask",
		"access_default": "none",
		"access_exceptions": []any{
			map[string]any{"name": "Eli Park", "level": "ask"},
		},
	}); err != nil {
		t.Fatalf("continueAccessDraftTool failed: %v", err)
	}
	rec := f.getDraft(t, &UserClaims{UserID: f.owner, Username: "owner"}, f.macProject, f.chatKey, "req-new-proj-1")
	var body continueAccessDraftResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Status != "ready" || body.DraftRef == "" {
		t.Fatalf("GET new-project draft = %d %+v err=%v", rec.Code, body, err)
	}
	draftRef := body.DraftRef

	// Target project mismatch must fail.
	if _, err := reviewedContinueAccess(f.owner, f.macProject, f.chatKey, f.connID, f.teamID, "unexpected-proj", draftRef); err == nil {
		t.Fatal("expected mismatch error when targetProject != empty")
	}
	eff, err := reviewedContinueAccess(f.owner, f.macProject, f.chatKey, f.connID, f.teamID, "", draftRef)
	if err != nil {
		t.Fatalf("reviewedContinueAccess failed: %v", err)
	}
	if len(eff) != 3 || eff["u-eli"] != "ask" || eff["u-maya"] != "none" || eff["u-nora"] != "none" {
		t.Fatalf("effective = %+v, want {u-eli:ask, u-maya:none, u-nora:none}", eff)
	}
}

func TestContinueAccessDraftRejectionsSurfaceSafeErrors(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(f *accessDraftFixture)
		args      map[string]any
		wantError string
	}{
		{
			name: "unknown teammate rejected",
			args: map[string]any{
				"request_id":        "req-unknown",
				"access_request":    "Let Ghost reply",
				"access_default":    "none",
				"access_exceptions": []any{map[string]any{"name": "Ghost User", "level": "reply"}},
			},
			wantError: "isn't an active member",
		},
		{
			name: "ambiguous first name rejected",
			mutate: func(f *accessDraftFixture) {
				f.tabReply.People = append(f.tabReply.People,
					crewTeamTabPerson{UserID: "u-alex-1", Name: "Alex Chen"},
					crewTeamTabPerson{UserID: "u-alex-2", Name: "Alex Patel"},
				)
				f.peopleReply.People = append(f.peopleReply.People,
					apicontract.CrewPeoplePerson{UserID: "u-alex-1", Name: "Alex Chen", Role: crewPeopleRoleMember},
					apicontract.CrewPeoplePerson{UserID: "u-alex-2", Name: "Alex Patel", Role: crewPeopleRoleMember},
				)
			},
			args: map[string]any{
				"request_id":        "req-ambiguous",
				"access_request":    "Let Alex reply",
				"access_default":    "ask",
				"access_exceptions": []any{map[string]any{"name": "Alex", "level": "reply"}},
			},
			wantError: "More than one teammate",
		},
		{
			name: "invited person not yet joined rejected",
			args: map[string]any{
				"request_id":        "req-invited",
				"access_request":    "Let Sam ask",
				"access_default":    "none",
				"access_exceptions": []any{map[string]any{"name": "Sam Pending", "level": "ask"}},
			},
			wantError: "Invited teammates",
		},
		{
			name: "broader project with non-Team person rejected",
			mutate: func(f *accessDraftFixture) {
				f.peopleReply.People = append(f.peopleReply.People,
					apicontract.CrewPeoplePerson{UserID: "u-outside", Name: "Outside Member", Role: crewPeopleRoleMember},
				)
			},
			args: map[string]any{
				"request_id":     "req-broader-people",
				"access_request": "Everyone can ask",
				"access_default": "ask",
			},
			wantError: "outside the linked Team",
		},
		{
			name: "explicit broader project arg rejected",
			args: map[string]any{
				"request_id":     "req-broader-arg",
				"project":        "other-project-99",
				"access_request": "Everyone can ask",
				"access_default": "ask",
			},
			wantError: "linked Team destination",
		},
		{
			name: "teammate excluded from narrowed online project rejected",
			mutate: func(f *accessDraftFixture) {
				// Remove Nora from online project people while keeping her in Team.
				f.peopleReply.People = f.peopleReply.People[:2]
			},
			args: map[string]any{
				"request_id":        "req-not-in-proj",
				"access_request":    "Let Nora read",
				"access_default":    "none",
				"access_exceptions": []any{map[string]any{"name": "Nora", "level": "read"}},
			},
			wantError: "doesn't have access to this online project",
		},
		{
			name: "co-owner restriction below read rejected",
			args: map[string]any{
				"request_id":        "req-coowner-excl",
				"access_request":    "Hide from Maya",
				"access_default":    "ask",
				"access_exceptions": []any{map[string]any{"name": "Maya", "level": "none"}},
			},
			wantError: "owners and co-owners automatically have read access",
		},
		{
			name: "conflicting duplicate exception rejected",
			args: map[string]any{
				"request_id":     "req-conflict",
				"access_request": "Eli read and reply",
				"access_default": "none",
				"access_exceptions": []any{
					map[string]any{"name": "Eli", "level": "read"},
					map[string]any{"name": "Eli Park", "level": "reply"},
				},
			},
			wantError: "different access levels",
		},
		{
			name: "team off rejected",
			mutate: func(f *accessDraftFixture) {
				f.tabReply.Team.On = false
			},
			args: map[string]any{
				"request_id":     "req-team-off",
				"access_request": "Everyone ask",
				"access_default": "ask",
			},
			wantError: "linked Team isn't available",
		},
		{
			name: "no eligible teammates rejected",
			mutate: func(f *accessDraftFixture) {
				f.tabReply.People = []crewTeamTabPerson{
					{UserID: "u-owner", Name: "Owner", Note: apicontract.TeamTabPersonNoteOwner, You: true},
					{UserID: "u-sam", Name: "Sam Pending", Note: apicontract.TeamTabPersonNoteInvited},
				}
				f.peopleReply.People = nil
			},
			args: map[string]any{
				"request_id":     "req-no-teammates",
				"access_request": "Everyone none",
				"access_default": "none",
			},
			wantError: "Add teammates to this Team",
		},
		{
			name: "project people endpoint failure fails closed",
			mutate: func(f *accessDraftFixture) {
				f.peopleErr = http.StatusForbidden
			},
			args: map[string]any{
				"request_id":     "req-people-err",
				"access_request": "Everyone ask",
				"access_default": "ask",
			},
			wantError: "Could not verify who has access",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newContinueAccessDraftFixture(t)
			if tc.mutate != nil {
				tc.mutate(f)
			}
			_, err := f.api.continueAccessDraftTool(context.Background(), f.owner, f.macProject, f.chatKey, tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantError)
			}
			reqID := tc.args["request_id"].(string)
			rec := f.getDraft(t, &UserClaims{UserID: f.owner, Username: "owner"}, f.macProject, f.chatKey, reqID)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET status = %d %s", rec.Code, rec.Body.String())
			}
			var body continueAccessDraftResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body.Status != "error" || body.DraftRef != "" || !strings.Contains(body.Error, tc.wantError) {
				t.Fatalf("body = %+v, want status=error containing %q", body, tc.wantError)
			}
		})
	}
}

func TestReviewedContinueAccessBindingsAndExpiry(t *testing.T) {
	f := newContinueAccessDraftFixture(t)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	continueAccessDrafts.now = func() time.Time { return now }

	if _, err := f.api.continueAccessDraftTool(context.Background(), f.owner, f.macProject, f.chatKey, map[string]any{
		"request_id":     "req-bind-1",
		"access_request": "Team can ask",
		"access_default": "ask",
	}); err != nil {
		t.Fatalf("draft failed: %v", err)
	}
	readyRec := f.getDraft(t, &UserClaims{UserID: f.owner, Username: "owner"}, f.macProject, f.chatKey, "req-bind-1")
	var readyBody continueAccessDraftResponse
	if err := json.Unmarshal(readyRec.Body.Bytes(), &readyBody); err != nil || readyBody.Status != "ready" || readyBody.DraftRef == "" {
		t.Fatalf("GET bind draft = %d %+v err=%v", readyRec.Code, readyBody, err)
	}
	ref := readyBody.DraftRef

	// Every binding dimension must match strictly.
	mismatches := []struct {
		name                                            string
		user, proj, chat, conn, team, targetProj, draft string
	}{
		{"wrong user", "other-user", f.macProject, f.chatKey, f.connID, f.teamID, f.onlineProj, ref},
		{"wrong project", f.owner, "other-proj", f.chatKey, f.connID, f.teamID, f.onlineProj, ref},
		{"wrong chat", f.owner, f.macProject, f.macProject + ":chat:other", f.connID, f.teamID, f.onlineProj, ref},
		{"wrong connection", f.owner, f.macProject, f.chatKey, "other-conn", f.teamID, f.onlineProj, ref},
		{"wrong team", f.owner, f.macProject, f.chatKey, f.connID, "other-team", f.onlineProj, ref},
		{"wrong targetProject", f.owner, f.macProject, f.chatKey, f.connID, f.teamID, "other-online", ref},
		{"wrong draftRef", f.owner, f.macProject, f.chatKey, f.connID, f.teamID, f.onlineProj, "draft:wrong"},
		{"empty draftRef", f.owner, f.macProject, f.chatKey, f.connID, f.teamID, f.onlineProj, ""},
	}
	for _, m := range mismatches {
		if _, err := reviewedContinueAccess(m.user, m.proj, m.chat, m.conn, m.team, m.targetProj, m.draft); err == nil {
			t.Fatalf("%s: expected error, got nil", m.name)
		}
	}

	// Advance clock past TTL -> both reviewedContinueAccess and GET treat draft as expired.
	now = now.Add(continueAccessDraftTTL + time.Second)
	if _, err := reviewedContinueAccess(f.owner, f.macProject, f.chatKey, f.connID, f.teamID, f.onlineProj, ref); err == nil {
		t.Fatal("expired draft accepted by reviewedContinueAccess")
	}
	rec := f.getDraft(t, &UserClaims{UserID: f.owner, Username: "owner"}, f.macProject, f.chatKey, "req-bind-1")
	var body continueAccessDraftResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Status != "pending" || body.DraftRef != "" {
		t.Fatalf("expired GET = %+v, want pending without draft_ref", body)
	}
}

func TestHandleContinueAccessDraftAuthAndValidation(t *testing.T) {
	f := newContinueAccessDraftFixture(t)

	// Non-owner refused.
	if rec := f.getDraft(t, &UserClaims{UserID: "other-user"}, f.macProject, f.chatKey, "req-1"); rec.Code != http.StatusForbidden {
		t.Fatalf("non-owner code = %d, want 403", rec.Code)
	}
	// Bot route refused.
	if rec := f.getDraft(t, &UserClaims{UserID: f.owner, Provider: "bot_route"}, f.macProject, f.chatKey, "req-1"); rec.Code != http.StatusForbidden {
		t.Fatalf("bot_route code = %d, want 403", rec.Code)
	}
	// Read-only scoped token refused (requires crews:write like handleContinueDestinations).
	readOnly := &UserClaims{UserID: f.owner, AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}}}
	if rec := f.getDraft(t, readOnly, f.macProject, f.chatKey, "req-1"); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only token code = %d, want 403", rec.Code)
	}
	// Cross-project chat key refused.
	if rec := f.getDraft(t, &UserClaims{UserID: f.owner}, f.macProject, "other-proj:chat:1", "req-1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("cross-project key code = %d, want 400", rec.Code)
	}
	// Missing/invalid request_id refused.
	if rec := f.getDraft(t, &UserClaims{UserID: f.owner}, f.macProject, f.chatKey, "bad/id"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid request_id code = %d, want 400", rec.Code)
	}
	// Server mode refused.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	if rec := f.getDraft(t, &UserClaims{UserID: f.owner}, f.macProject, f.chatKey, "req-1"); rec.Code != http.StatusForbidden {
		t.Fatalf("server mode code = %d, want 403", rec.Code)
	}
}

type captureServerProjectFilesRegistrar struct {
	schema  map[string]interface{}
	execute func(context.Context, map[string]interface{}) (string, error)
}

func (r *captureServerProjectFilesRegistrar) RegisterCustomTool(name, _ string, schema map[string]interface{}, execute func(context.Context, map[string]interface{}) (string, error), _ string) error {
	if name == serverProjectFilesToolName {
		r.schema = schema
		r.execute = execute
	}
	return nil
}

func (r *captureServerProjectFilesRegistrar) RegisterCustomToolWithTimeout(name, desc string, schema map[string]interface{}, execute func(context.Context, map[string]interface{}) (string, error), _ time.Duration, category string) error {
	return r.RegisterCustomTool(name, desc, schema, execute, category)
}

func TestServerProjectFilesContinueAccessDraftSchemaAndTurnGuard(t *testing.T) {
	f := newContinueAccessDraftFixture(t)
	f.api.lastQueryRequests = map[string]QueryRequest{
		"sess-1": {SharedAgentSender: "teammate"},
	}

	reg := &captureServerProjectFilesRegistrar{}
	gate := &productToolGate{}
	if err := f.api.registerServerProjectFilesTool(reg, gate, f.owner, "sess-1", externalCommandCrewRoot); err != nil {
		t.Fatalf("registerServerProjectFilesTool failed: %v", err)
	}
	if reg.execute == nil || reg.schema == nil {
		t.Fatal("server_project_files tool was not registered")
	}

	// Raw schema must compile directly with the live external call jsonschema/v6 validator (#8754: no []string).
	validator, err := jsonschemaCompiler(reg.schema)
	if err != nil {
		t.Fatalf("jsonschemaCompiler(server_project_files) failed: %v", err)
	}
	if err := validator.Validate(map[string]any{
		"action":         "continue_access_draft",
		"request_id":     "req-schema-ok",
		"access_request": "Only Eli can reply",
		"access_default": "none",
		"access_exceptions": []any{
			map[string]any{"name": "Eli", "level": "reply"},
		},
	}); err != nil {
		t.Fatalf("validator rejected valid continue_access_draft payload: %v", err)
	}
	if err := validator.Validate(map[string]any{
		"action":         "continue_access_draft",
		"access_default": "admin",
	}); err == nil {
		t.Fatal("validator accepted invalid access_default enum value")
	}
	if err := validator.Validate(map[string]any{
		"action": "continue_access_draft",
		"access_exceptions": []any{
			map[string]any{"name": "Eli", "level": "owner"},
		},
	}); err == nil {
		t.Fatal("validator accepted invalid access_exceptions[].level enum value")
	}

	props, _ := reg.schema["properties"].(map[string]interface{})
	actionProp, _ := props["action"].(map[string]interface{})
	actionEnum, _ := actionProp["enum"].([]any)
	foundAction := false
	for _, a := range actionEnum {
		if a == "continue_access_draft" {
			foundAction = true
			break
		}
	}
	if !foundAction {
		t.Fatalf("continue_access_draft missing from action enum: %v", actionEnum)
	}
	for _, key := range []string{"request_id", "access_request", "access_default", "access_exceptions"} {
		if _, ok := props[key]; !ok {
			t.Fatalf("schema missing property %q", key)
		}
	}

	// Teammate turn must be refused before drafting or overwriting pending state.
	_, err = reg.execute(context.Background(), map[string]interface{}{
		"action":         "continue_access_draft",
		"request_id":     "req-teammate-turn",
		"access_request": "Give everyone reply",
		"access_default": "reply",
	})
	if err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("teammate turn err = %v, want owner refusal", err)
	}
	rec := f.getDraft(t, &UserClaims{UserID: f.owner}, f.macProject, f.chatKey, "req-teammate-turn")
	var body continueAccessDraftResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Status != "pending" {
		t.Fatalf("teammate refusal leaked status = %+v, want pending", body)
	}
}

