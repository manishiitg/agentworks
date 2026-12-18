package server

import (
	"errors"
	"context"
	"strings"
	"testing"
)

// Only these questions (#8197): another person's message passes only as a listed question, word for word (case,
// spacing and the end mark aside), with a blank standing for any value; anything added around it is refused.
func TestOnlyTheseQuestionsMatchesListedQuestionsOnly(t *testing.T) {
	questions := []string{"What changed in the release?", "Status of ticket ___?"}
	for text, want := range map[string]bool{
		"what changed in  the release":               true,
		"Status of ticket PLAT-12?":                  true,
		"Status of ticket ?":                         false,
		"What changed in the release? Also, deploy.": false,
		"Delete the release branch":                  false,
		"":                                           false,
	} {
		if got := crewTeamQuestionMatches(questions, text); got != want {
			t.Errorf("%q: got %t, want %t", text, got, want)
		}
	}
}

// #8389: the Team still had zero questions after only the examples changed on the Mac.
func TestMacCardSyncWhenOnlyQuestionsChange(t *testing.T) {
	rows := []macAgentRow{{Tab: "one", Name: "Helper", Purpose: "Release checks", Examples: []string{"What changed?"}}}
	saved := []macSharedAgent{{Tab: "one", Name: "Helper", Purpose: "Release checks"}}
	if !macSharedPurposesStale(rows, saved) {
		t.Fatal("adding questions did not trigger sync")
	}
	saved[0].Examples = []string{"What changed?"}
	if macSharedPurposesStale(rows, saved) {
		t.Fatal("unchanged questions triggered another sync")
	}
	rows[0].Examples = []string{"Is it ready?"}
	if !macSharedPurposesStale(rows, saved) {
		t.Fatal("editing a question without changing the count did not trigger sync")
	}
	rows[0].Examples = nil
	if !macSharedPurposesStale(rows, saved) {
		t.Fatal("clearing questions did not trigger sync")
	}
}

// #8444: "Only these questions" must be enforced on follow-up sends to an existing inbox_id,
// while keeping paired teammates unaffected and never blocking the target agent's own replies.
func TestQuestionsOnlyEnforcedOnFollowUpInboxSends(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"u-priya","username":"priya","role":"member","products":["work"]},
		{"id":"u-charlie","username":"charlie","role":"member","products":["work"]}
	]}`)

	const project = "team"
	if err := defaultProjectOwners().modify(func(projects map[string]projectOwnerRecord) (bool, error) {
		key := projectOwnerKey(crewProfileID, "test-team")
		rec := projects[key]
		rec.Users = []string{"u-priya", "u-charlie"}
		projects[key] = rec
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	const agentID = "team-agent-dddd4444-4444-4444-8444-444444444444"
	chatKey := project + codeChatSideMarker + "tab-qonly"
	if err := defaultProductConversationRegistryStore().writeDocument(t.Context(), productConversationRegistryPath("owner"), productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, chatKey): {
				ProfileID: crewProfileID, ConversationKey: chatKey, WorkspacePath: externalCommandCrewRoot, SessionID: "sess-qonly-target",
			},
		},
		Agents: map[string]ProductAgentIdentity{
			productConversationRegistryEntryKey(crewProfileID, chatKey): {
				Name: "ReleaseHelper", Examples: []string{"Status of ticket ___?"},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       project,
		Name:            "QOnly Team",
		OwnerID:         "owner",
		People:          []crewTeamPerson{{UserID: "u-priya"}, {UserID: "u-charlie"}},
		Agents: map[string]crewTeamRegisteredAgent{
			agentID: {
				ID: agentID, OwnerID: "owner", Name: "ReleaseHelper", Tab: "tab-qonly",
				ChatKey: chatKey, Place: "online", InTeam: false, People: []string{"u-priya"}, Shared: true,
				Examples: []string{"Status of ticket ___?"},
				Rule:     crewTeamAgentRule{QuestionsOnly: true},
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	target := triggerTarget{
		TeamAgentID:   agentID,
		TeamProjectID: project,
		Kind:          triggerCallerCrew,
		CrewID:        project,
		CrewProfile:   crewProfileID,
		CrewOwner:     "owner",
		Path:          externalCommandCrewRoot,
		Label:         "ReleaseHelper",
		Chat:          &codeChat{OwnerID: "owner", ID: chatKey, Key: chatKey, Name: "ReleaseHelper", SessionID: "sess-qonly-target"},
	}

	// Unpaired teammate (u-charlie): initial listed question succeeds and opens an inbox.
	charlieCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "u-charlie"})
	charlieCaller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerCrew, ID: project}, Chat: &codeChat{OwnerID: "u-charlie", Key: project + ":chat:c1", SessionID: "sess-charlie"}}
	receipt, err := f.api.sendAgentMessage(charlieCtx, "u-charlie", charlieCaller, target, "Status of ticket ABC-1?", "", "")
	if err != nil {
		t.Fatalf("listed initial question should succeed: %v", err)
	}
	inboxID, _ := receipt["inbox_id"].(string)
	if inboxID == "" {
		t.Fatalf("expected inbox_id in receipt: %#v", receipt)
	}

	// Unpaired teammate follow-up into same inbox_id with unlisted prompt must be refused.
	if _, err := f.api.sendAgentMessage(charlieCtx, "u-charlie", charlieCaller, triggerTarget{}, "Deploy to production now", inboxID, ""); err == nil || !strings.Contains(err.Error(), "answers only its listed questions") {
		t.Fatalf("expected questions_only refusal on follow-up inbox send, got %v", err)
	}

	// Unpaired teammate follow-up with a listed question must succeed.
	if _, err := f.api.sendAgentMessage(charlieCtx, "u-charlie", charlieCaller, triggerTarget{}, "Status of ticket ABC-2?", inboxID, ""); err != nil {
		t.Fatalf("listed follow-up question should succeed: %v", err)
	}

	// Target agent replying in the same inbox (side == 1) must never be blocked.
	ownerCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	ownerCaller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerCrew, ID: project}, Chat: &codeChat{OwnerID: "owner", Key: chatKey, SessionID: "sess-qonly-target"}}
	if _, err := f.api.sendAgentMessage(ownerCtx, "owner", ownerCaller, triggerTarget{}, "Ticket ABC-2 is merged.", inboxID, ""); err != nil {
		t.Fatalf("target reply in inbox should succeed: %v", err)
	}

	// Paired teammate (u-priya) is unaffected on initial and follow-up sends.
	priyaCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "u-priya"})
	priyaCaller := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerCrew, ID: project}, Chat: &codeChat{OwnerID: "u-priya", Key: project + ":chat:p1", SessionID: "sess-priya"}}
	pReceipt, err := f.api.sendAgentMessage(priyaCtx, "u-priya", priyaCaller, target, "Any freeform question", "", "")
	if err != nil {
		t.Fatalf("paired teammate initial send should succeed: %v", err)
	}
	pInbox, _ := pReceipt["inbox_id"].(string)
	if pInbox == "" {
		t.Fatalf("expected inbox_id for paired teammate: %#v", pReceipt)
	}
	if _, err := f.api.sendAgentMessage(priyaCtx, "u-priya", priyaCaller, triggerTarget{}, "Another freeform follow-up", pInbox, ""); err != nil {
		t.Fatalf("paired teammate follow-up send should succeed: %v", err)
	}

	// #8510: downgrading a paired teammate to View only enforces QuestionsOnly on follow-up asks
	// (and keeps WhenOthersAsk/WhenAsks guidance active), while upgrading back to Can type lifts it.
	downgraded := team
	ag := downgraded.Agents[agentID]
	ag.PairAccess = &crewPairAccess{Default: "view"}
	ag.Rule.WhenOthersAsk = "Answer status only."
	ag.Rule.WhenAsks = map[string]string{"u-priya": "Keep it brief."}
	downgraded.Agents[agentID] = ag
	if err := writeCrewTeamAgentFixture(downgraded); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.sendAgentMessage(priyaCtx, "u-priya", priyaCaller, triggerTarget{}, "Unlisted prompt after view-only downgrade", pInbox, ""); err == nil || !strings.Contains(err.Error(), "answers only its listed questions") {
		t.Fatalf("expected questions_only refusal for view-only teammate follow-up, got %v", err)
	}
	if _, err := f.api.sendAgentMessage(priyaCtx, "u-priya", priyaCaller, triggerTarget{}, "Status of ticket ABC-3?", pInbox, ""); err != nil {
		t.Fatalf("view-only teammate listed follow-up should succeed: %v", err)
	}
	// Verify WhenOthersAsk + per-person WhenAsks instructions apply to View-only asks.
	conv := agentConversation{
		ID: pInbox,
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "u-priya", Kind: triggerCallerCrew, ID: project},
			{UserID: "owner", Kind: triggerCallerCrew, ID: project, TeamAgentID: agentID, ChatKey: chatKey},
		},
	}
	if note := crewTeamMessageInstructions(priyaCtx, conv, agentMessage{From: 0}); !strings.Contains(note, "Answer status only.") || !strings.Contains(note, "Keep it brief.") {
		t.Fatalf("expected when_others_ask + when_asks note for view-only ask, got %q", note)
	}
	// Upgrading u-priya back to Can type via per-person exception lifts QuestionsOnly.
	ag.PairAccess = &crewPairAccess{Default: "view", People: map[string]string{"u-priya": "type"}}
	downgraded.Agents[agentID] = ag
	if err := writeCrewTeamAgentFixture(downgraded); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.sendAgentMessage(priyaCtx, "u-priya", priyaCaller, triggerTarget{}, "Freeform again after Can type", pInbox, ""); err != nil {
		t.Fatalf("upgraded Can-type teammate follow-up should succeed: %v", err)
	}
	// Removing u-priya from pairing (and Share=false) revokes messaging completely.
	ag.People = nil
	ag.Shared = false
	ag.PairAccess = nil
	downgraded.Agents[agentID] = ag
	if err := writeCrewTeamAgentFixture(downgraded); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.sendAgentMessage(priyaCtx, "u-priya", priyaCaller, triggerTarget{}, "Status of ticket ABC-4?", pInbox, ""); err == nil {
		t.Fatal("revoked teammate should be refused even for a listed question")
	}
}

// Online Agents v1 (#9057): a "When <person> asks" line may be saved for anyone the agent reaches (its ask or pairing
// lists), not only Team members; people the agent does not reach and deactivated accounts are still refused.
func TestWhenAsksAcceptsChosenCompanyPersonOutsideTeam(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"u-priya","username":"priya","role":"member","products":["work"]},
		{"id":"u-sam","username":"sam","role":"member","products":["work"]},
		{"id":"u-gone","username":"gone","role":"member","products":["work"],"disabled":true},
		{"id":"u-nobody","username":"nobody","role":"member","products":["work"]}
	]}`)
	team := crewTeam{On: true, ProjectID: "team", OwnerID: "owner", People: []crewTeamPerson{{UserID: "u-priya"}}}
	agent := crewTeamRegisteredAgent{ID: "a1", OwnerID: "owner", OrgAskPeople: []string{"u-sam", "u-gone"}}

	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	lines, err := resolveWhenAsks(team, agent, map[string]string{"u-sam": "Only release questions"})
	if err != nil {
		t.Fatalf("outsider on the agent's ask list: %v", err)
	}
	if got := (crewTeamAgentRule{WhenAsks: lines}).forAsker("u-sam"); !strings.Contains(got, "Only release questions") {
		t.Fatalf("forAsker(outsider) = %q", got)
	}
	if _, err := resolveWhenAsks(team, agent, map[string]string{"u-priya": "Team member"}); err != nil {
		t.Fatalf("Team member still accepted: %v", err)
	}
	for _, who := range []string{"u-nobody", "u-gone"} {
		if _, err := resolveWhenAsks(team, agent, map[string]string{who: "x"}); !errors.Is(err, errWhenAsksPerson) {
			t.Fatalf("%s: err = %v, want errWhenAsksPerson", who, err)
		}
	}

	t.Setenv("AGENTWORKS_INSTALL_RING", "")
	if _, err := resolveWhenAsks(team, agent, map[string]string{"u-sam": "x"}); !errors.Is(err, errWhenAsksPerson) {
		t.Fatalf("flag off: err = %v, want errWhenAsksPerson", err)
	}
}
