package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// #8781: server audience enforcement for Run online continued access:
// explicit ask-only allowlist (never Shared=true for a subset) alongside chosen Pair view/type,
// covering discovery, asks, queued turns, read, typing, future Share/Pair edits, revocation,
// exact replay idempotency, and protection against overwriting manual changes.
func TestApplyContinuedAccessCustomMixedAudienceAndEnforcement(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"alice","username":"alice","role":"member","products":["work"]},
		{"id":"bob","username":"bob","role":"member","products":["work"]},
		{"id":"carol","username":"carol","role":"member","products":["work"]},
		{"id":"dave","username":"dave","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	activateTestAccounts(t, "owner", "alice", "bob", "carol", "dave", "outsider")

	// Set up an online Team project ("team", folder "test-team"):
	// owner = maker/owner, alice = User, bob = User, carol = User, dave = User.
	// Also link a Mac Team ("linked-team", On=true) containing owner, alice, bob, carol, dave,
	// and an unrelated Team ("other-team", On=true) containing owner and outsider.
	for _, u := range []string{"alice", "bob", "carol", "dave"} {
		if _, err := defaultProjectOwners().AddUser(crewProfileID, "test-team", u); err != nil {
			t.Fatal(err)
		}
	}
	resetCrewOwnerCache()

	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: "linked-team-folder", OwnerID: "owner", ProjectID: "linked-team",
	}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"alice", "bob", "carol", "dave"} {
		if _, err := defaultProjectOwners().AddUser(crewProfileID, "linked-team-folder", u); err != nil {
			t.Fatal(err)
		}
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: "other-team-folder", OwnerID: "owner", ProjectID: "other-team",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser(crewProfileID, "other-team-folder", "outsider"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := internalBotRequestContext(t.Context(), "owner")
	createChat := func(rawID, title string) ProductConversationRecord {
		t.Helper()
		key := "team" + codeChatSideMarker + rawID
		binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, key)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		crewServerRegisterNewAgent(ownerCtx, "team", "owner", key, title)
		return rec
	}

	customChat := createChat("c1", "Custom Agent")
	askPresetChat := createChat("c2", "Ask Preset Agent")
	collabPresetChat := createChat("c3", "Collab Preset Agent")

	// Linked Mac Team (On=true) with a projected row for customChat.
	teamRec, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	customReg, ok := teamRec.registeredAgent("owner", customChat.ConversationKey)
	if !ok || !customReg.private() {
		t.Fatalf("expected fresh private registered agent, got ok=%v reg=%+v", ok, customReg)
	}
	linkedDir, err := crewTeamDir("linked-team")
	if err != nil {
		t.Fatal(err)
	}
	linkedTeam := crewTeam{
		RegistryVersion: 1,
		SharingModel:    crewTeamSharingModel,
		ProjectID:       "linked-team",
		Name:            "Linked Team",
		OwnerID:         "owner",
		On:              true,
		People: []crewTeamPerson{
			{UserID: "alice"},
			{UserID: "bob"},
			{UserID: "carol"},
			{UserID: "dave"},
		},
		Projects: []crewTeamProject{{ProjectID: "team", Name: "Test Team"}},
		Agents: map[string]crewTeamRegisteredAgent{
			customReg.ID: {
				ID:      customReg.ID,
				OwnerID: crewTeamProjectMakerID("team", "owner"),
				Tab:     "c1",
				ChatKey: customChat.ConversationKey,
				Name:    "Custom Agent",
				Place:   "server",
			},
		},
	}
	if err := writeCrewTeamFileAtomic(linkedDir, linkedTeam); err != nil {
		t.Fatal(err)
	}
	otherDir, err := crewTeamDir("other-team")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(otherDir, crewTeam{
		RegistryVersion: 1,
		SharingModel:    crewTeamSharingModel,
		ProjectID:       "other-team",
		Name:            "Other Team",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "outsider"}},
		Agents:          map[string]crewTeamRegisteredAgent{},
	}); err != nil {
		t.Fatal(err)
	}

	// Validation refusals before any valid apply.
	for _, tc := range []struct {
		name   string
		proj   string
		maker  string
		chatID string
		mode   string
		grants map[string]string
	}{
		{"full_key_not_raw", "team", "owner", customChat.ConversationKey, "ask", nil},
		{"empty_chat_id", "team", "owner", "", "ask", nil},
		{"invalid_mode_private", "team", "owner", "c1", "private", nil},
		{"invalid_mode_empty", "team", "owner", "c1", "", nil},
		{"preset_with_grants", "team", "owner", "c1", "ask", map[string]string{"alice": "ask"}},
		{"wrong_maker", "team", "alice", "c1", "ask", nil},
		{"outsider_from_unrelated_team", "team", "owner", "c1", "custom", map[string]string{"alice": "ask", "bob": "read", "carol": "reply", "dave": "none", "outsider": "ask"}},
		{"maker_in_grants", "team", "owner", "c1", "custom", map[string]string{"owner": "reply", "alice": "ask", "bob": "read", "carol": "reply", "dave": "none"}},
		{"stale_missing_member", "team", "owner", "c1", "custom", map[string]string{"alice": "ask", "bob": "read", "carol": "reply"}},
		{"invalid_grant_level", "team", "owner", "c1", "custom", map[string]string{"alice": "write", "bob": "read", "carol": "reply", "dave": "none"}},
	} {
		if err := applyContinuedAccess(tc.proj, tc.maker, tc.chatID, tc.mode, tc.grants); err == nil {
			t.Fatalf("%s: expected error, got nil", tc.name)
		}
	}

	// Apply custom mixed audience: alice=ask, bob=read, carol=reply, dave=none.
	customGrants := map[string]string{
		"alice": "ask",
		"bob":   "read",
		"carol": "reply",
		"dave":  "none",
	}
	if err := applyContinuedAccess("team", "owner", "c1", "custom", customGrants); err != nil {
		t.Fatalf("applyContinuedAccess(custom) failed: %v", err)
	}

	// Verify saved record: never Shared=true or InTeam=true for a subset.
	savedTeam, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	saved, ok := savedTeam.registeredAgent("owner", customChat.ConversationKey)
	if !ok {
		t.Fatal("saved custom agent missing")
	}
	if saved.Shared || saved.InTeam {
		t.Fatalf("subset widened to whole-team: Shared=%v InTeam=%v", saved.Shared, saved.InTeam)
	}
	if !slices.Equal(saved.AskPeople, []string{"alice"}) {
		t.Fatalf("AskPeople = %v, want [alice]", saved.AskPeople)
	}
	if !slices.Equal(saved.People, []string{"bob", "carol"}) {
		t.Fatalf("People = %v, want [bob carol]", saved.People)
	}
	if saved.PairAccess == nil || saved.PairAccess.Default != "view" || saved.PairAccess.People["carol"] != "type" || len(saved.PairAccess.People) != 1 {
		t.Fatalf("PairAccess = %+v, want default=view with carol=type", saved.PairAccess)
	}
	revAfterFirst := savedTeam.Revision

	// Exact replay is idempotent (no revision bump, no error).
	if err := applyContinuedAccess("team", "owner", "c1", "custom", customGrants); err != nil {
		t.Fatalf("idempotent exact replay failed: %v", err)
	}
	if afterReplay, err := readCrewTeam("team"); err != nil || afterReplay.Revision != revAfterFirst {
		t.Fatalf("idempotent replay rewrote team.json: rev %d -> %d err=%v", revAfterFirst, afterReplay.Revision, err)
	}

	// Different apply after already applied is refused.
	if err := applyContinuedAccess("team", "owner", "c1", "ask", nil); err == nil {
		t.Fatal("applyContinuedAccess overwrote already-applied agent with different mode")
	}

	// Presets: ask = whole Team ask (Shared=true, no Pair); collaborate = whole Team read+reply (InTeam=true, Shared=false).
	if err := applyContinuedAccess("team", "owner", "c2", "ask", nil); err != nil {
		t.Fatalf("applyContinuedAccess(ask) failed: %v", err)
	}
	if err := applyContinuedAccess("team", "owner", "c3", "collaborate", nil); err != nil {
		t.Fatalf("applyContinuedAccess(collaborate) failed: %v", err)
	}
	savedTeam, err = readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	askPreset, _ := savedTeam.registeredAgent("owner", askPresetChat.ConversationKey)
	if !askPreset.Shared || askPreset.InTeam || len(askPreset.People) != 0 || len(askPreset.AskPeople) != 0 {
		t.Fatalf("ask preset mismatch: %+v", askPreset)
	}
	collabPreset, _ := savedTeam.registeredAgent("owner", collabPresetChat.ConversationKey)
	if collabPreset.Shared || !collabPreset.InTeam || len(collabPreset.People) != 0 || collabPreset.PairAccess != nil || len(collabPreset.AskPeople) != 0 {
		t.Fatalf("collaborate preset mismatch: %+v", collabPreset)
	}

	// Whole-Team prompt and onboarding must never include the subset custom agent.
	loadedLinked, err := readCrewTeam("linked-team")
	if err != nil {
		t.Fatal(err)
	}
	for _, sa := range crewTeamSharedAgents(loadedLinked) {
		if sa.ID == saved.ID {
			t.Fatal("subset ask-only agent leaked into whole-Team shared agents prompt")
		}
	}
	for _, cand := range crewOnboardingCandidates(loadedLinked) {
		if cand.ID == saved.ID {
			t.Fatal("subset ask-only agent leaked into onboarding candidates")
		}
	}

	// Linked Team projection carries AskPeople, People, PairAccess, Shared=false.
	linkedRow := loadedLinked.withProjectRecord(loadedLinked.Agents[saved.ID])
	if linkedRow.Shared || !slices.Equal(linkedRow.AskPeople, []string{"alice"}) || !slices.Equal(linkedRow.People, []string{"bob", "carol"}) {
		t.Fatalf("linked Team projection lost custom audience: %+v", linkedRow)
	}

	// Discovery + Ask + Read + Typing matrix across alice (ask), bob (read), carol (reply), dave (none), outsider.
	customAddr := bridgeChatAddress("owner", crewProfileID, "team", customChat.ConversationKey)
	for _, tc := range []struct {
		user      string
		wantAsk   bool
		wantRead  bool
		wantReply bool
		inLinked  bool
	}{
		{"alice", true, false, false, true},
		{"bob", true, true, false, true},
		{"carol", true, true, true, true},
		{"dave", false, false, false, true},
		{"outsider", false, false, false, false},
	} {
		userCtx := internalBotRequestContext(t.Context(), tc.user)

		// 1. Linked Team reach & message admission.
		if got := crewTeamReachRow(loadedLinked, tc.user, loadedLinked.Agents[saved.ID]); got != tc.wantAsk {
			t.Fatalf("%s: crewTeamReachRow=%v want %v", tc.user, got, tc.wantAsk)
		}
		if err := crewTeamMessageAdmits(loadedLinked, loadedLinked.Agents[saved.ID], tc.user, "test"); (err == nil) != tc.wantAsk {
			if tc.inLinked {
				t.Fatalf("%s: crewTeamMessageAdmits err=%v wantAsk=%v", tc.user, err, tc.wantAsk)
			}
		}

		// 2. Standalone online project ask & bridge resolution + directory discovery.
		if _, err := f.api.resolveBridgeMessageAgent(userCtx, &UserClaims{UserID: tc.user, Username: tc.user}, customAddr, ""); (err == nil) != tc.wantAsk {
			t.Fatalf("%s: resolveBridgeMessageAgent err=%v wantAsk=%v", tc.user, err, tc.wantAsk)
		}
		dirOut, dirErr := listAgentDirectory(userCtx, &UserClaims{UserID: tc.user, Username: tc.user})
		if dirErr != nil {
			t.Fatalf("%s: listAgentDirectory failed: %v", tc.user, dirErr)
		}
		dirListed := false
		for _, item := range dirOut["agents"].([]map[string]interface{}) {
			if item["target"] == customAddr || item["id"] == saved.ID || item["chat_id"] == customChat.ConversationKey {
				dirListed = true
			}
		}
		if dirListed != tc.wantAsk {
			t.Fatalf("%s: listAgentDirectory listed=%v want %v", tc.user, dirListed, tc.wantAsk)
		}

		// 2b. Linked online schedule visibility: ask-only lists existence without read; none hides completely.
		schedRead, schedListed := crewTeamOnlineScheduleChatShared(loadedLinked, "team", "owner", tc.user, productschedule.Schedule{
			ChatKey: customChat.ConversationKey, RunAs: "owner",
		})
		if schedRead != tc.wantRead || schedListed != tc.wantAsk {
			t.Fatalf("%s: crewTeamOnlineScheduleChatShared=(%v,%v) want (%v,%v)", tc.user, schedRead, schedListed, tc.wantRead, tc.wantAsk)
		}

		// 3. Server Team tab discovery (when t.On == false): never Shared=true for subset; ask-only has WatchKey="" & ChatReadable=false.
		if tc.inLinked {
			tab := crewTeamTabFor(userCtx, savedTeam, tc.user)
			sawAskCard := false
			sawReach := false
			for _, a := range tab.Agents {
				if a.ID == saved.ID {
					sawAskCard = true
					if a.Shared {
						t.Fatalf("%s: subset ask-only card reported Shared=true", tc.user)
					}
					if a.WatchKey != "" || a.CanPairWrite || a.ChatInvited {
						t.Fatalf("%s: ask-only card leaked chat/pair fields: %+v", tc.user, a)
					}
				}
			}
			for _, r := range tab.Reachable {
				if r.ID == saved.ID {
					sawReach = true
					if r.ChatReadable != tc.wantRead {
						t.Fatalf("%s: Reachable.ChatReadable=%v want %v", tc.user, r.ChatReadable, tc.wantRead)
					}
				}
			}
			if sawReach != tc.wantAsk {
				t.Fatalf("%s: tab.Reachable contains agent=%v want %v", tc.user, sawReach, tc.wantAsk)
			}
			if sawAskCard != (tc.wantAsk && !tc.wantRead) {
				t.Fatalf("%s: ask-only card shown=%v want %v", tc.user, sawAskCard, tc.wantAsk && !tc.wantRead)
			}
		}

		// 4. Read checks: projectAgentForViewer, projectTeamAgentsFor, crewTeamViewerCanReadChat, crewTeamOnlineTeammateTabs.
		if _, ok := projectAgentForViewer(userCtx, "team", tc.user, customChat.ConversationKey); ok != tc.wantRead {
			t.Fatalf("%s: projectAgentForViewer=%v want %v", tc.user, ok, tc.wantRead)
		}
		_, inProjectList := projectTeamAgentsFor(userCtx, "team", tc.user)[customChat.ConversationKey]
		if inProjectList != tc.wantRead {
			t.Fatalf("%s: projectTeamAgentsFor=%v want %v", tc.user, inProjectList, tc.wantRead)
		}
		if got := crewTeamViewerCanReadChat(loadedLinked, loadedLinked.Agents[saved.ID], tc.user); got != tc.wantRead {
			t.Fatalf("%s: crewTeamViewerCanReadChat=%v want %v", tc.user, got, tc.wantRead)
		}
		if tc.inLinked {
			tabs := crewTeamOnlineTeammateTabs(userCtx, loadedLinked, tc.user)
			hasTab := slices.ContainsFunc(tabs, func(r AgentProfileSideChat) bool { return r.SessionID == customChat.SessionID })
			if hasTab != tc.wantRead {
				t.Fatalf("%s: crewTeamOnlineTeammateTabs=%v want %v", tc.user, hasTab, tc.wantRead)
			}
		}

		// 5. Typing checks: projectAgentCanType, admitCrewPairChat, queued pair recheck.
		if ok, why := projectAgentCanType(userCtx, "team", customChat.ConversationKey, customChat.SessionID, "owner", tc.user); ok != tc.wantReply {
			t.Fatalf("%s: projectAgentCanType=%v (%s) want %v", tc.user, ok, why, tc.wantReply)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/team/pair-send", nil).
			WithContext(context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: tc.user, Username: tc.user}))
		_, status, _, _ := admitCrewPairChat(req, "team", saved.ID)
		if (status == 0) != tc.wantReply {
			t.Fatalf("%s: admitCrewPairChat status=%d wantReply=%v", tc.user, status, tc.wantReply)
		}
		pairTurn := queuedConversationTurn{
			ID: "qp-" + tc.user, UserID: "owner", SessionID: customChat.SessionID,
			Request: QueryRequest{AgentProfileConversationKey: customChat.ConversationKey},
			Principal: queuedConversationPrincipal{
				DeliveredMessage:        crewPairAttribution(tc.user, tc.user, "hi", "sub-1"),
				DeliveredMessageUser:    "owner",
				DeliveredMessageSession: customChat.SessionID,
			},
		}
		if err := crewPairQueuedTurnRecheck(userCtx, pairTurn); (err == nil) != tc.wantReply {
			t.Fatalf("%s: crewPairQueuedTurnRecheck err=%v wantReply=%v", tc.user, err, tc.wantReply)
		}

		// 6. Queued agent_message ask recheck.
		askTurn := queuedConversationTurn{
			ID: "qa-" + tc.user, UserID: "owner", SessionID: customChat.SessionID,
			Request: QueryRequest{
				AgentProfileConversationKey: customChat.ConversationKey,
				AgentMessageFromOtherPerson: true,
				AskedBy:                     tc.user,
			},
			Principal: queuedConversationPrincipal{
				DeliveredMessage: map[string]interface{}{
					"source":         "agent_message",
					"sender_user_id": tc.user,
				},
				DeliveredMessageUser:    "owner",
				DeliveredMessageSession: customChat.SessionID,
			},
		}
		if err := f.api.crewAgentMessageQueuedTurnRecheck(userCtx, askTurn); (err == nil) != tc.wantAsk {
			t.Fatalf("%s: crewAgentMessageQueuedTurnRecheck err=%v wantAsk=%v", tc.user, err, tc.wantAsk)
		}
	}

	// Revocation via future explicit Share=false clears AskPeople and stops alice immediately (including queued ask).
	if err := setCrewTeamAgentShare(ownerCtx, "team", "owner", customChat.ConversationKey, false); err != nil {
		t.Fatalf("setCrewTeamAgentShare(false) failed: %v", err)
	}
	afterRevoke, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	revokedReg, _ := afterRevoke.registeredAgent("owner", customChat.ConversationKey)
	if len(revokedReg.AskPeople) != 0 || revokedReg.Shared || !revokedReg.AccessEdited {
		t.Fatalf("Share=false did not clear AskPeople or mark AccessEdited: %+v", revokedReg)
	}
	aliceCtx := internalBotRequestContext(t.Context(), "alice")
	if _, err := f.api.resolveBridgeMessageAgent(aliceCtx, &UserClaims{UserID: "alice", Username: "alice"}, customAddr, ""); err == nil {
		t.Fatal("alice still reached agent after Share=false revoked AskPeople")
	}
	aliceAskTurn := queuedConversationTurn{
		ID: "qa-alice-revoked", UserID: "owner", SessionID: customChat.SessionID,
		Request: QueryRequest{AgentProfileConversationKey: customChat.ConversationKey, AgentMessageFromOtherPerson: true, AskedBy: "alice"},
		Principal: queuedConversationPrincipal{
			DeliveredMessage:        map[string]interface{}{"source": "agent_message", "sender_user_id": "alice"},
			DeliveredMessageUser:    "owner",
			DeliveredMessageSession: customChat.SessionID,
		},
	}
	if err := f.api.crewAgentMessageQueuedTurnRecheck(aliceCtx, aliceAskTurn); err == nil {
		t.Fatal("alice's waiting queued ask ran after Share=false revoked AskPeople")
	}

	// Never overwrite manual changes: even if reverted back to private, applyContinuedAccess refuses!
	if err := setCrewTeamAgentAudience(ownerCtx, "team", "owner", customChat.ConversationKey, crewTeamAudienceOnlyMe, nil); err != nil {
		t.Fatal(err)
	}
	if err := applyContinuedAccess("team", "owner", "c1", "custom", customGrants); err == nil {
		t.Fatal("applyContinuedAccess overwrote an agent after manual Share/Pair edits")
	}
	if err := applyContinuedAccess("team", "owner", "c1", "ask", nil); err == nil {
		t.Fatal("applyContinuedAccess overwrote an agent reverted manually to private")
	}

	// Future explicit Pair edit: Whole Team clears AskPeople so revoking Pair later never resurrects AskPeople.
	pairClearChat := createChat("c4", "Pair Clear Agent")
	if err := applyContinuedAccess("team", "owner", "c4", "custom", map[string]string{
		"alice": "ask", "bob": "none", "carol": "none", "dave": "none",
	}); err != nil {
		t.Fatal(err)
	}
	if err := setCrewTeamAgentAudience(ownerCtx, "team", "owner", pairClearChat.ConversationKey, crewTeamAudienceWholeTeam, nil); err != nil {
		t.Fatal(err)
	}
	if err := setCrewTeamAgentAudience(ownerCtx, "team", "owner", pairClearChat.ConversationKey, crewTeamAudienceOnlyMe, nil); err != nil {
		t.Fatal(err)
	}
	if afterPairClear, _ := crewServerProjectAgent("team", "owner", pairClearChat.ConversationKey); !afterPairClear.private() {
		t.Fatalf("AskPeople resurrected after Whole Team Pair -> Only me: %+v", afterPairClear)
	}

	// Membership revocation: removing carol from project and linked Team revokes her read, typing, and queued turns immediately.
	memberRevokeChat := createChat("c5", "Member Revoke Agent")
	if err := applyContinuedAccess("team", "owner", "c5", "custom", map[string]string{
		"alice": "ask", "bob": "read", "carol": "reply", "dave": "none",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().RemoveUser(crewProfileID, "test-team", "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().RemoveUser(crewProfileID, "linked-team-folder", "carol"); err != nil {
		t.Fatal(err)
	}
	linkedTeam.People = []crewTeamPerson{{UserID: "alice"}, {UserID: "bob"}, {UserID: "dave"}}
	linkedTeam.Revision++
	if err := writeCrewTeamFileAtomic(linkedDir, linkedTeam); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	carolCtx := internalBotRequestContext(t.Context(), "carol")
	if _, ok := projectAgentForViewer(carolCtx, "team", "carol", memberRevokeChat.ConversationKey); ok {
		t.Fatal("removed member carol still read chat")
	}
	if ok, _ := projectAgentCanType(carolCtx, "team", memberRevokeChat.ConversationKey, memberRevokeChat.SessionID, "owner", "carol"); ok {
		t.Fatal("removed member carol still typed")
	}
	carolPairTurn := queuedConversationTurn{
		ID: "qp-carol-removed", UserID: "owner", SessionID: memberRevokeChat.SessionID,
		Request: QueryRequest{AgentProfileConversationKey: memberRevokeChat.ConversationKey},
		Principal: queuedConversationPrincipal{
			DeliveredMessage:        crewPairAttribution("carol", "carol", "hi", "sub-2"),
			DeliveredMessageUser:    "owner",
			DeliveredMessageSession: memberRevokeChat.SessionID,
		},
	}
	if err := crewPairQueuedTurnRecheck(carolCtx, carolPairTurn); err == nil {
		t.Fatal("removed member carol's queued turn still ran")
	}

	// Role drift refusal: if a User is promoted to co-owner before apply, none/ask for them is refused.
	coownerChat := createChat("c6", "Coowner Floor Agent")
	_ = coownerChat
	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "dave"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()
	if err := applyContinuedAccess("team", "owner", "c6", "custom", map[string]string{
		"alice": "ask", "bob": "read", "dave": "none",
	}); err == nil || !strings.Contains(err.Error(), "co-owners automatically have read access") {
		t.Fatalf("expected co_owner_exclusion refusal for builder set to none, got: %v", err)
	}
	if err := applyContinuedAccess("team", "owner", "c6", "custom", map[string]string{
		"alice": "ask", "bob": "read", "dave": "read",
	}); err != nil {
		t.Fatalf("expected co-owner with read to succeed, got: %v", err)
	}

	// Own-space refusal: a personal online project with no other people refuses applyContinuedAccess.
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: crewProfileID, Folder: "solo-online", OwnerID: "owner", ProjectID: "solo-online", Shared: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.write(t, filepath.Join("Crew", "solo-online", ".agentworks", "settings", "product.json"), `{"schema_version":1,"product":"work","id":"solo-online","title":"Solo Online","session_id":"sess-solo"}`)
	f.write(t, filepath.Join("Crew", "solo-online", ".agentworks", "settings", "workflow.json"), `{"id":"solo-online","label":"Solo Online","created_by":"owner"}`)
	resetCrewOwnerCache()
	soloKey := "solo-online" + codeChatSideMarker + "s1"
	soloBinding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, soloKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, soloBinding, ""); err != nil {
		t.Fatal(err)
	}
	crewServerRegisterNewAgent(ownerCtx, "solo-online", "owner", soloKey, "Solo Agent")
	if err := applyContinuedAccess("solo-online", "owner", "s1", "ask", nil); err == nil || !strings.Contains(err.Error(), "Only you") {
		t.Fatalf("expected own_space refusal on solo online project, got: %v", err)
	}
}
