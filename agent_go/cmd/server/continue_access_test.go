package server

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

func TestContinuedAccessBoundPick(t *testing.T) {
	place := continuePlace{Connection: "cloud", Team: "team", Project: "target", Kind: "server", Space: "team"}
	for _, c := range []continuedChoice{{Mode: "ask"}, {Mode: "collaborate"}, {Mode: "custom", Draft: "review"}} {
		if !c.valid(place) {
			t.Fatal("valid Team pick refused")
		}
		bad := place
		bad.Space = "mine"
		if c.valid(bad) {
			t.Fatal("personal access")
		}
		bad = place
		bad.Kind = "ssh"
		if c.valid(bad) {
			t.Fatal("machine access")
		}
	}
	for _, c := range []continuedChoice{{Mode: "custom"}, {Mode: "ask", Draft: "other"}, {Mode: "private"}, {Mode: "unknown"}} {
		if c.valid(place) {
			t.Fatal("invalid review")
		}
	}
	src := continueSource{"user", "mac", "mac:chat:source"}
	a := &continuedSelection{src, place, "https://example.com", "maker", "hidden-ticket"}
	p := &continueOnlinePlan{access: a, accessReceipt: "hidden-receipt", team: "team", Space: "team", ProjectID: "target", macProject: "mac", sourceKey: src.chat}
	p.conn.ID, p.conn.Server, p.conn.User.ID = "cloud", a.server, "maker"
	if !a.matches(src, p) {
		t.Fatal("pick not matched")
	}
	body, err := json.Marshal(p)
	if err != nil || strings.Contains(string(body), "hidden-") {
		t.Fatal("card exposed review")
	}
	for _, change := range []func(*continueOnlinePlan){
		func(q *continueOnlinePlan) { q.conn.User.ID = "another" },
		func(q *continueOnlinePlan) { q.team = "another" },
		func(q *continueOnlinePlan) { q.App = "app" },
		func(q *continueOnlinePlan) { q.ProjectID = "other" },
		func(q *continueOnlinePlan) { q.sourceKey = "other" },
	} {
		q := *p
		change(&q)
		if a.matches(src, &q) {
			t.Fatal("changed pick matched")
		}
	}
}

func TestContinuedAccessExactGrantAndReplay(t *testing.T) {
	r := &continuedReview{team: "team", maker: "maker", source: "mac", key: "source", target: "target", mode: "custom", scope: map[string]string{"maker": "owner", "a": "member", "b": "member"}, grants: map[string]string{"a": "ask", "b": "none"}}
	if !r.valid() {
		t.Fatal("exact review refused")
	}
	for _, grants := range []map[string]string{{"a": "ask"}, {"a": "ask", "b": "none", "extra": "read"}, {"a": "all", "b": "none"}} {
		bad := *r
		bad.grants = grants
		if bad.valid() {
			t.Fatal("accepted changed roster or level")
		}
	}
	id := storeContinuedReview(r)
	for _, mismatch := range [][5]string{{"other", "maker", "target", "mac", "source"}, {"team", "other", "target", "mac", "source"}, {"team", "maker", "other", "mac", "source"}, {"team", "maker", "target", "mac", "other"}} {
		if takeContinuedReview(id, mismatch[0], mismatch[1], mismatch[2], mismatch[3], mismatch[4], "") != nil {
			t.Fatal("changed binding")
		}
	}
	if takeContinuedReview(id, "team", "maker", "target", "mac", "source", "") != r || takeContinuedReview(id, "team", "maker", "target", "mac", "source", "") != nil {
		t.Fatal("ticket not single-use")
	}
	receipt := *r
	receipt.chat = "new"
	id = storeContinuedReview(&receipt)
	for _, chat := range []string{"", "old", "target:chat:new"} {
		if takeContinuedReview(id, "team", "maker", "target", "", "", chat) != nil {
			t.Fatal("substituted sibling")
		}
	}
	if takeContinuedReview(id, "team", "maker", "target", "", "", "new") != &receipt || takeContinuedReview(id, "team", "maker", "target", "", "", "new") != nil {
		t.Fatal("receipt not single-use")
	}
}

func TestContinuedAccessNotReady(t *testing.T) {
	key := continueOnlineCardKey("maker", "access-test")
	defer func() {
		continueOnlineCards.Lock()
		delete(continueOnlineCards.plans, key)
		continueOnlineCards.Unlock()
	}()
	for _, why := range []string{"missing", "failed_step", "no_receipt", "incomplete"} {
		p := &continueOnlinePlan{access: &continuedSelection{}, accessReceipt: "unused", macProject: "mac", ProjectID: "srv", Status: "moved", Done: &continueOnlineDone{ChatID: "new", SetupState: "checking"}}
		switch why {
		case "failed_step":
			p.Steps = []continueOnlineStep{{State: "failed"}}
		case "no_receipt":
			p.accessReceipt = ""
		case "incomplete":
			p.setupIncomplete = true
		}
		continueOnlineCards.Lock()
		continueOnlineCards.plans[key] = p
		continueOnlineCards.Unlock()
		state := "ready"
		if why == "missing" {
			state = "missing"
		}
		if err := recordContinueSetup("maker", "access-test", "mac", "srv", "new", state); err != nil {
			t.Fatal(err)
		}
		result := new(StreamingAPI).finishContinuationReview(context.Background(), "maker", "access-test", "mac", "srv", "new")
		if result["failed"] != 1 || result["setup_state"] != "missing" || p.Status != "moved" || p.Done.SetupState != "missing" || p.accessReceipt != "" || len(p.Steps) == 0 || p.Steps[len(p.Steps)-1].State != "failed" {
			t.Fatalf("%s: failure not surfaced", why)
		}
	}
}

func TestContinuedAccessOnlySelectedTeam(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	activateTestAccounts(t, "owner", "other")
	registry := defaultProjectOwners()
	for _, id := range []string{"mac", "other-team"} {
		if err := registry.Register(projectOwnerRecord{Product: "work", Folder: id + "-12345678", OwnerID: "owner", Shared: true, ProjectID: id}); err != nil {
			t.Fatal(err)
		}
	}
	resetCrewOwnerCache()
	macCrewOnlineCopy(t, "mac")
	team := crewTeam{ProjectID: "mac", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Projects: []crewTeamProject{{ProjectID: "team"}}}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	r := &continuedReview{team: "mac", maker: "owner", scope: continuedScope("mac", "owner", "team")}
	if !maps.Equal(r.scope, map[string]string{"owner": "owner", "other": "member"}) {
		t.Fatal("wrong roster")
	}
	// Use the actual authenticated route, with only the fresh side-open step
	// represented by a fixture. A receipt cannot authorize another caller or tab.
	call := func(actor string, in continuedAccessRequest, status int) continuedAccessResult {
		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
		req = mux.SetURLVars(req, map[string]string{"project": "mac"})
		if actor != "" {
			req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: actor}))
		}
		w := httptest.NewRecorder()
		f.api.handleContinuedAccess(w, req)
		if w.Code != status {
			t.Fatalf("access got %d, want %d: %s", w.Code, status, w.Body.String())
		}
		var result continuedAccessResult
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	prepare := continuedAccessRequest{Project: "team", Source: "local", Key: "local:chat:original", Mode: "ask"}
	call("", prepare, 403)
	for _, limited := range []*UserClaims{
		{UserID: "owner", Provider: "bot_route"},
		{UserID: "owner", Scope: "report-preview"},
		{UserID: "owner", AccessToken: &accesstokens.Token{ProjectKind: "work", ProjectIdentity: "team"}},
	} {
		if personalContinuationCaller(limited, "mac") {
			t.Fatal("limited caller admitted as personal session")
		}
	}
	out := call("owner", prepare, 200)
	fork := consumeContinuedReview(out.Ticket, "mac", "owner", "team", prepare.Source, prepare.Key)
	if fork == nil {
		t.Fatal("matching reviewed fork refused")
	}
	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	ctx := internalBotRequestContext(t.Context(), "owner")
	const tab = "abcd1234"
	key := "team" + codeChatSideMarker + tab
	binding, _, err := resolveConversationBindingForUser(ctx, "owner", profile, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, ""); err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ctx, "team", "owner", key, "Example")
	fork.chat = tab
	apply := continuedAccessRequest{Project: "team", Receipt: storeContinuedReview(fork), Chat: "other"}
	call("owner", apply, 409)
	apply.Chat = tab
	call("other", apply, 409)
	// A receipt issued against a different roster cannot grant access,
	// even to the right maker and private chat.
	stale := *fork
	stale.scope = maps.Clone(fork.scope)
	stale.scope["former"] = "member"
	changed := apply
	changed.Receipt = storeContinuedReview(&stale)
	call("owner", changed, 409)
	tampered := apply
	tampered.Mode = "collaborate"
	call("owner", tampered, 400)
	if row, ok := crewTeamProjectRecordAgent("team", "owner", key); !ok || !row.private() {
		t.Fatal("sibling was not private before confirmation")
	}
	if !call("owner", apply, 200).Applied {
		t.Fatal("missing acknowledgement")
	}
	call("owner", apply, 409)
	if row, ok := crewTeamProjectRecordAgent("team", "owner", key); !ok || !row.Shared || row.InTeam || len(row.People) > 0 {
		t.Fatal("ask must not grant chat access")
	}
	team.ProjectID = "other-team"
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if r.current("team") {
		t.Fatal("second Team with identical members widened scope")
	}
}

func TestContinuedAccessRequiresRemoteAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name, probe, apply string
		supported, applied bool
	}{
		{"legacy", `{}`, `{"ok":true}`, false, false},
		{"mismatched account", `{"access_supported":true,"maker":"other"}`, `{"applied":false}`, false, false},
		{"missing acknowledgment", `{"access_supported":true,"maker":"maker"}`, `{"access_supported":true}`, true, false},
		{"supported", `{"access_supported":true,"maker":"maker"}`, `{"applied":true}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != continuedAccessRoute("team") {
					http.NotFound(w, r)
					return
				}
				if r.Method == http.MethodGet {
					w.Write([]byte(tc.probe))
					return
				}
				w.Write([]byte(tc.apply))
			}))
			defer srv.Close()
			c := desktopConnection{ID: "cloud", Server: srv.URL, User: UserInfo{ID: "maker"}}
			rows := []continuePlace{{Connection: "cloud", Kind: "server", Team: "team", Space: "team"}}
			if supportsContinuedAccess(t.Context(), "owner", c, rows) != tc.supported {
				t.Fatal("wrong destination capability")
			}
			key := continueOnlineCardKey("owner", "ack")
			p := &continueOnlinePlan{conn: c, team: "team", access: &continuedSelection{}, accessReceipt: "one-use", Status: "moved", ProjectID: "target", Done: &continueOnlineDone{ChatID: "new", SetupState: "ready"}}
			continueOnlineCards.Lock()
			continueOnlineCards.plans[key] = p
			continueOnlineCards.Unlock()
			defer func() {
				continueOnlineCards.Lock()
				delete(continueOnlineCards.plans, key)
				continueOnlineCards.Unlock()
			}()
			if finishContinuedAccess(t.Context(), "owner", key, p, "ready", 0) != tc.applied || (p.Done.SetupState == "ready") != tc.applied {
				t.Fatal("apply was not confirmed correctly")
			}
			want := "failed"
			if tc.applied {
				want = "done"
			}
			if len(p.Steps) != 1 || p.Steps[0].State != want || p.Steps[0].Text == "" || p.Status != "moved" {
				t.Fatal("access result missing or incorrect on the moved card")
			}
		})
	}
}

// The draft is resolved while no online project exists. Only the same
// people on the newly linked Team project may redeem the resulting pick.
func TestContinuedAccessFirstProjectFromReviewedDraft(t *testing.T) {
	var review continuedReview
	var members []crewTeamPerson
	if !t.Run("local draft", func(t *testing.T) {
		f := newContinueAccessDraftFixture(t)
		f.tabReply.OnlineProjects = nil
		f.tabReply.People[1].Name = "Reviewer"
		for _, p := range f.tabReply.People[1:4] {
			members = append(members, crewTeamPerson{UserID: p.UserID})
		}
		const request = "req-first-project"
		_, err := f.api.continueAccessDraftTool(t.Context(), f.owner, f.macProject, f.chatKey, map[string]any{
			"request_id": request, "access_request": "Only Reviewer may ask", "access_default": "none",
			"access_exceptions": []any{map[string]any{"name": "Reviewer", "level": "ask"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		response := f.getDraft(t, &UserClaims{UserID: f.owner, Username: f.owner}, f.macProject, f.chatKey, request)
		var draft continueAccessDraftResponse
		if json.Unmarshal(response.Body.Bytes(), &draft) != nil || draft.Status != "ready" {
			t.Fatal("draft not ready")
		}
		grants, err := reviewedContinueAccess(f.owner, f.macProject, f.chatKey, f.connID, f.teamID, "", draft.DraftRef)
		if err != nil {
			t.Fatal(err)
		}
		review = continuedReview{team: f.teamID, maker: f.tabReply.People[0].UserID, source: f.macProject, key: f.chatKey, mode: "custom", grants: grants}
		if len(grants) != 3 || grants[f.tabReply.People[1].UserID] != "ask" || grants[f.tabReply.People[2].UserID] != "none" || grants[f.tabReply.People[3].UserID] != "none" {
			t.Fatal("draft lost explicit denials")
		}
	}) {
		return
	}

	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	owners := withProjectOwnerRegistry(t)
	register := func(id string) {
		t.Helper()
		if err := owners.Register(projectOwnerRecord{Product: crewProfileID, Folder: id + "-12345678", OwnerID: review.maker, Shared: true, ProjectID: id}); err != nil {
			t.Fatal(err)
		}
		resetCrewOwnerCache()
	}
	team := crewTeam{ProjectID: review.team, OwnerID: review.maker, On: true}
	team.People = members
	users := []map[string]any{}
	for _, id := range []string{review.maker, members[0].UserID, members[1].UserID, members[2].UserID} {
		users = append(users, map[string]any{"id": id, "username": id, "products": []string{"work"}})
	}
	directory, err := json.Marshal(map[string]any{"users": users})
	if err != nil {
		t.Fatal(err)
	}
	withMemoryUserDirectory(t, string(directory))
	register(review.team)
	macCrewOnlineCopy(t, review.team)
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	review.scope = continuedScope(review.team, review.maker, "")
	if !review.valid() {
		t.Fatal("review not admitted before project creation")
	}
	ticket := storeContinuedReview(&review)
	const dest = "first-online"
	register(dest)
	if review.current(dest) {
		t.Fatal("unlinked personal project matched Team scope")
	}
	team.Projects = []crewTeamProject{{ProjectID: dest}}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if !review.current(dest) || continuedScope(review.team, review.maker, "") != nil {
		t.Fatal("first link changed scope or empty destination remained eligible")
	}
	fork := consumeContinuedReview(ticket, review.team, review.maker, dest, review.source, review.key)
	if fork == nil || !maps.Equal(fork.grants, review.grants) {
		t.Fatal("review lost on first project")
	}
	fork.target, fork.chat = dest, "fresh"
	receipt := storeContinuedReview(fork)
	if takeContinuedReview(receipt, "other-team", review.maker, dest, "", "", fork.chat) != nil || takeContinuedReview(receipt, review.team, review.maker, "personal", "", "", fork.chat) != nil {
		t.Fatal("receipt worked outside reviewed Team project")
	}
	if takeContinuedReview(receipt, review.team, review.maker, dest, "", "", fork.chat) != fork {
		t.Fatal("matching Team receipt refused")
	}
}
