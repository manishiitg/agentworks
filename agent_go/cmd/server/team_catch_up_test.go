package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestTeamCatchUpPromptPrecedenceAndAccess(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"member","products":["work"]},{"id":"outsider","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "member")
	if err := writeCrewTeamAgentFixture(crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member"}},
		Folder:    crewTeamFolder{ID: "shared", Folders: []string{"team"}},
	}); err != nil {
		t.Fatal(err)
	}

	call := func(person, body string, wantCode int) teamCatchUpView {
		t.Helper()
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(rec, adminRequest(http.MethodPost, "/api/crew-teams/team/checklists", body, &UserClaims{UserID: person, Username: person}, map[string]string{"project": "team"}))
		if rec.Code != wantCode {
			t.Fatalf("%s (%s): got %d want %d: %s", person, body, rec.Code, wantCode, rec.Body.String())
		}
		var v teamCatchUpView
		if wantCode == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
				t.Fatalf("decode view: %v (%s)", err, rec.Body.String())
			}
		}
		return v
	}

	// Outsider refused for read, prompt write, and seen update.
	call("outsider", `{"action":"catch_up_get"}`, http.StatusForbidden)
	call("outsider", `{"action":"catch_up_save_prompt","scope":"personal","prompt":"hi"}`, http.StatusForbidden)
	call("outsider", `{"action":"catch_up_mark_seen","seen":{"owner":1000}}`, http.StatusForbidden)

	// Built-in default out of the box; owner can edit Team, member cannot.
	ownerView := call("owner", `{"action":"catch_up_get"}`, http.StatusOK)
	if ownerView.PromptSource != "default" || ownerView.EffectivePrompt != teamCatchUpDefaultPrompt || !ownerView.CanEditTeam {
		t.Fatalf("unexpected initial owner view: %+v", ownerView)
	}
	memberView := call("member", `{"action":"catch_up_get"}`, http.StatusOK)
	if memberView.PromptSource != "default" || memberView.EffectivePrompt != teamCatchUpDefaultPrompt || memberView.CanEditTeam {
		t.Fatalf("unexpected initial member view: %+v", memberView)
	}

	// Member cannot edit Team default.
	call("member", `{"action":"catch_up_save_prompt","scope":"team","prompt":"Team focus"}`, http.StatusForbidden)

	// Owner sets Team default -> applies to both owner and member.
	ownerView = call("owner", `{"action":"catch_up_save_prompt","scope":"team","prompt":"Focus on merged PRs and blockers."}`, http.StatusOK)
	if ownerView.PromptSource != "team" || ownerView.EffectivePrompt != "Focus on merged PRs and blockers." {
		t.Fatalf("expected team prompt for owner: %+v", ownerView)
	}
	memberView = call("member", `{"action":"catch_up_get"}`, http.StatusOK)
	if memberView.PromptSource != "team" || memberView.EffectivePrompt != "Focus on merged PRs and blockers." {
		t.Fatalf("expected member to inherit team prompt: %+v", memberView)
	}

	// Member sets personal override -> only affects member, owner stays on team default.
	memberView = call("member", `{"action":"catch_up_save_prompt","scope":"personal","prompt":"Only items waiting on me."}`, http.StatusOK)
	if memberView.PromptSource != "personal" || memberView.EffectivePrompt != "Only items waiting on me." {
		t.Fatalf("expected personal prompt for member: %+v", memberView)
	}
	ownerView = call("owner", `{"action":"catch_up_get"}`, http.StatusOK)
	if ownerView.PromptSource != "team" || ownerView.PersonalPrompt != "" {
		t.Fatalf("member personal prompt leaked to owner: %+v", ownerView)
	}

	// Empty personal prompt resets member back to Team default.
	memberView = call("member", `{"action":"catch_up_save_prompt","scope":"personal","prompt":""}`, http.StatusOK)
	if memberView.PromptSource != "team" || memberView.EffectivePrompt != "Focus on merged PRs and blockers." {
		t.Fatalf("expected reset to team default: %+v", memberView)
	}

	// Empty Team prompt resets back to built-in default.
	ownerView = call("owner", `{"action":"catch_up_save_prompt","scope":"team","prompt":""}`, http.StatusOK)
	if ownerView.PromptSource != "default" || ownerView.EffectivePrompt != teamCatchUpDefaultPrompt {
		t.Fatalf("expected reset to built-in default: %+v", ownerView)
	}

	// Over-length prompt rejected.
	tooLong := `{"action":"catch_up_save_prompt","scope":"personal","prompt":"` + strings.Repeat("a", teamCatchUpPromptMax+1) + `"}`
	call("member", tooLong, http.StatusForbidden)

	// Shared-agent chat guard: another person asking a shared agent cannot read or mutate Catch up.
	if _, err := f.api.crewChecklistChat(context.Background(), &UserClaims{UserID: "owner"}, nil, "team", "team", "s1", "member", "", false, "catch_up_get", map[string]any{}); err == nil {
		t.Fatalf("expected sharedSender catch_up_get to be refused")
	}
	if _, err := f.api.crewChecklistChat(context.Background(), &UserClaims{UserID: "owner"}, nil, "team", "team", "s1", "", "src-1", false, "catch_up_save_prompt", map[string]any{"scope": "personal", "prompt": "x"}); err == nil {
		t.Fatalf("expected sourceKey catch_up_save_prompt to be refused")
	}
}

func TestTeamCatchUpSeenMonotonicityAndIsolation(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"member","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "member")
	if err := writeCrewTeamAgentFixture(crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member"}},
		Folder:    crewTeamFolder{ID: "shared", Folders: []string{"team"}},
	}); err != nil {
		t.Fatal(err)
	}

	post := func(person, body string) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(rec, adminRequest(http.MethodPost, "/api/crew-teams/team/checklists", body, &UserClaims{UserID: person, Username: person}, map[string]string{"project": "team"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: got %d: %s", person, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	post("owner", `{"action":"catch_up_mark_seen","seen":{"member":5000}}`)
	// Rewinding to an older timestamp must not move the marker backward.
	post("owner", `{"action":"catch_up_mark_seen","seen":{"member":3000}}`)
	// Advancing to a newer timestamp updates it.
	post("owner", `{"action":"catch_up_mark_seen","seen":{"member":7000}}`)

	ownerRaw, _ := json.Marshal(post("owner", `{"action":"catch_up_get"}`))
	var ownerView teamCatchUpView
	_ = json.Unmarshal(ownerRaw, &ownerView)
	if ownerView.Seen["member"] != 7000 {
		t.Fatalf("expected monotonic seen=7000, got %+v", ownerView.Seen)
	}

	// Member's seen state is completely isolated from owner's.
	memberRaw, _ := json.Marshal(post("member", `{"action":"catch_up_get"}`))
	var memberView teamCatchUpView
	_ = json.Unmarshal(memberRaw, &memberView)
	if len(memberView.Seen) != 0 {
		t.Fatalf("expected empty seen for member, got %+v", memberView.Seen)
	}
}

func TestTeamCatchUpCoOwnedProjectViewerOnlyHelper(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"dave","username":"dave","role":"member","products":["work"]},
		{"id":"member","username":"member","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "dave", "member")
	for _, u := range []string{"dave", "member"} {
		if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", u); err != nil {
			t.Fatal(err)
		}
	}
	resetCrewOwnerCache()

	createChat := func(user, rawID, title string) ProductConversationRecord {
		t.Helper()
		profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, user)
		if err != nil {
			t.Fatal(err)
		}
		ctx := internalBotRequestContext(t.Context(), user)
		key := "team" + codeChatSideMarker + rawID
		binding, _, err := resolveConversationBindingForUser(ctx, user, profile, key)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, user, profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		crewServerRegisterNewAgent(ctx, "team", user, key, title)
		return rec
	}

	get := func(person string) teamCatchUpView {
		t.Helper()
		rec := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(rec, adminRequest(http.MethodPost, "/api/crew-teams/team/checklists", `{"action":"catch_up_get"}`, &UserClaims{UserID: person, Username: person}, map[string]string{"project": "team"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s catch_up_get: got %d: %s", person, rec.Code, rec.Body.String())
		}
		var v teamCatchUpView
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	ownerChat := createChat("owner", "c1", "Owner Helper")
	daveChat := createChat("dave", "d1", "Dave Helper")
	memberChat := createChat("member", "m1", "Member Helper")

	// Before adding a co-owner, owner's unpaired online chat is strictly viewer-only.
	ownerBefore := get("owner")
	if len(ownerBefore.PrivateHelpers) != 1 || !slices.Contains(ownerBefore.PrivateChatKeys, ownerChat.ConversationKey) || !ownerBefore.NewChatViewerOnly || ownerBefore.PrivateHelperReason != "" {
		t.Fatalf("expected owner to have viewer-only helper before co-owner added: %+v", ownerBefore)
	}

	// Promote dave to co-owner (#8491): crewCoOwnerReadsChat now allows owner and dave to read each other's online project chats.
	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "dave"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	if !crewCoOwnerReadsChat("team", "owner", "dave", ownerChat) {
		t.Fatal("expected crewCoOwnerReadsChat to be true for owner -> dave")
	}
	if !crewCoOwnerReadsChat("team", "dave", "owner", daveChat) {
		t.Fatal("expected crewCoOwnerReadsChat to be true for dave -> owner")
	}

	// Neither builder has a strictly private Catch up helper or Continue-in-chat target in the co-owned project.
	for _, builder := range []string{"owner", "dave"} {
		v := get(builder)
		if len(v.PrivateHelpers) != 0 || len(v.PrivateChatKeys) != 0 || v.NewChatViewerOnly || v.PrivateHelperReason != "co_owner_reads_chat" {
			t.Fatalf("%s on co-owned project must have no viewer-only helper: %+v", builder, v)
		}
	}

	// A regular Member's unpaired chat in the same co-owned project remains strictly viewer-only.
	memberView := get("member")
	if len(memberView.PrivateHelpers) != 1 || !slices.Contains(memberView.PrivateChatKeys, memberChat.ConversationKey) || !memberView.NewChatViewerOnly || memberView.PrivateHelperReason != "" {
		t.Fatalf("expected regular member to keep viewer-only helper on co-owned project: %+v", memberView)
	}

	// Pairing the member's chat revokes its viewer-only helper status immediately on recheck.
	savedTeam, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	reg, ok := savedTeam.registeredAgent("member", memberChat.ConversationKey)
	if !ok {
		t.Fatal("expected registered member agent")
	}
	reg.InTeam = true
	savedTeam.Agents[reg.ID] = reg
	if err := writeCrewTeamAgentFixture(savedTeam); err != nil {
		t.Fatal(err)
	}
	memberAfterPair := get("member")
	if len(memberAfterPair.PrivateHelpers) != 0 || len(memberAfterPair.PrivateChatKeys) != 0 || memberAfterPair.PrivateHelperReason != "no_private_helper" {
		t.Fatalf("expected paired member chat to lose viewer-only eligibility: %+v", memberAfterPair)
	}
}
