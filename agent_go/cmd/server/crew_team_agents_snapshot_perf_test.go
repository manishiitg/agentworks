package server

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// #6933: teamAgentsByPersonWithDefault must load readAgentMessageSnapshot once
// per call (shared by all missing terminal agents and crewTeamMessageWaitStarts)
// and deduplicate agentMessageConnectionClaims per ConnectionID while preserving
// identical terminal attachment validation and refusal semantics.
func TestTeamAgentsByPersonSingleSnapshotParityAndReadCount(t *testing.T) {
	logs := captureLogs(t)
	_ = newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "team-agents-snapshot-fixture")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]}
	]}`)

	oauth, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer oauth.Close()

	createConn := func(user string) string {
		t.Helper()
		device, verify, err := oauth.CreateCLIDevice(context.Background(), "messages:send", "messages:read", "crews:run")
		if err != nil {
			t.Fatal(err)
		}
		if err := oauth.DecideCLIDevice(context.Background(), verify, &UserClaims{UserID: user, Username: user}, true); err != nil {
			t.Fatal(err)
		}
		grant, _, _, err := oauth.PollCLIDevice(context.Background(), device, "https://example.com/api/external/v1")
		if err != nil {
			t.Fatal(err)
		}
		return "oauth-" + grant.FamilyID
	}

	connA := createConn("owner")
	connB := createConn("member")
	now := time.Now().UTC()

	// Seed agent_messages store with 4 valid terminal attachments across 2 connections
	// plus 1 conversation between two Team chats to exercise crewTeamMessageWaitStarts.
	agentMessageMu.Lock()
	store, err := readAgentMessageStore(context.Background())
	if err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	addNamed := func(id, user, name, connID, session, attID string) {
		store.Agents = append(store.Agents, namedMessageAgent{
			ID:     id,
			UserID: user,
			Name:   name,
			Attachment: &namedAgentAttachment{
				ID:               attID,
				DeliveryContract: 2,
				ConnectionID:     connID,
				SessionID:        session,
				Provider:         "claude",
				Activity:         "idle",
				ActivityAt:       now,
			},
		})
	}
	addNamed("na-1", "owner", "term-one", connA, "sess-1", "att-1")
	addNamed("na-2", "owner", "term-two", connA, "sess-2", "att-2")
	addNamed("na-3", "owner", "term-three", connA, "sess-3", "att-3")
	addNamed("na-4", "member", "term-four", connB, "sess-4", "att-4")
	addNamed("na-bad-sess", "owner", "term-bad-sess", connA, "sess-other", "att-bad")
	addNamed("na-6", "member", "term-six", connB, "sess-6", "att-6")

	project := "snap-team"
	store.Conversations = append(store.Conversations, agentConversation{
		ID: "conv-wait-1",
		Endpoints: [2]agentMessageEndpoint{
			{Kind: triggerCallerCrew, ID: project, ChatKey: "sess-1"},
			{Kind: triggerCallerCrew, ID: project, ChatKey: "sess-4"},
		},
		Messages: []agentMessage{
			{ID: "m1", From: 0, Kind: "ask", SentAt: now.Add(-2 * time.Minute)},
		},
	})
	if err := saveAgentMessageStore(context.Background(), store); err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	agentMessageMu.Unlock()

	id1 := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111111"
	id2 := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111112"
	id3 := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111113"
	id4 := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111114"
	id5 := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111115"
	id6 := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111116"
	team := crewTeam{
		ProjectID: project,
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member", MacPair: "pair-member"}},
		Agents: map[string]crewTeamRegisteredAgent{
			id1: {ID: id1, OwnerID: "owner", Tab: "terminal-1", ChatKey: "sess-1", Name: "Term 1", Place: "mac", Kind: "terminal", InTeam: true, Terminal: &crewTeamTerminal{NamedAgentID: "na-1", AttachmentID: "att-1", Provider: "claude"}},
			id2: {ID: id2, OwnerID: "owner", Tab: "terminal-2", ChatKey: "sess-2", Name: "Term 2", Place: "mac", Kind: "terminal", InTeam: true, Terminal: &crewTeamTerminal{NamedAgentID: "na-2", AttachmentID: "att-2", Provider: "claude"}},
			id3: {ID: id3, OwnerID: "owner", Tab: "terminal-3", ChatKey: "sess-3", Name: "Term 3", Place: "mac", Kind: "terminal", InTeam: true, Terminal: &crewTeamTerminal{NamedAgentID: "na-3", AttachmentID: "att-3", Provider: "claude"}},
			id4: {ID: id4, OwnerID: "member", Tab: "terminal-4", ChatKey: "sess-4", Name: "Term 4", Place: "mac", Kind: "terminal", InTeam: true, Terminal: &crewTeamTerminal{NamedAgentID: "na-4", AttachmentID: "att-4", Provider: "claude", MacPair: "pair-member"}},
			id5: {ID: id5, OwnerID: "owner", Tab: "terminal-5", ChatKey: "sess-expected", Name: "Term Bad Sess", Place: "mac", Kind: "terminal", InTeam: true, Terminal: &crewTeamTerminal{NamedAgentID: "na-bad-sess", AttachmentID: "att-bad", Provider: "claude"}},
			id6: {ID: id6, OwnerID: "member", Tab: "terminal-6", ChatKey: "sess-6", Name: "Term Bad Pair", Place: "mac", Kind: "terminal", InTeam: true, Terminal: &crewTeamTerminal{NamedAgentID: "na-6", AttachmentID: "att-6", Provider: "claude", MacPair: "wrong-pair"}},
		},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}

	// 1. Direct parity check across all 6 terminal rows (4 valid, 2 refused).
	lookup := &crewTeamTerminalLookup{}
	for _, id := range []string{id1, id2, id3, id4, id5, id6} {
		a := team.Agents[id]
		pairFor := func() (string, bool) { return crewMacPairForTeam(a.OwnerID, team) }
		wantNamed, wantErr := currentCrewTeamTerminalWithPair(context.Background(), team, a, pairFor)
		gotNamed, gotErr := currentCrewTeamTerminalWithLookup(context.Background(), team, a, pairFor, lookup)
		if (wantErr == nil) != (gotErr == nil) {
			t.Fatalf("terminal %s error parity mismatch: gotErr=%v wantErr=%v", id, gotErr, wantErr)
		}
		if wantErr == nil && (gotNamed.ID != wantNamed.ID || gotNamed.Name != wantNamed.Name || gotNamed.Attachment.ID != wantNamed.Attachment.ID) {
			t.Fatalf("terminal %s result mismatch: got=%+v want=%+v", id, gotNamed, wantNamed)
		}
	}
	if lookup.storeReads != 1 {
		t.Fatalf("expected exactly 1 snapshot store read across 6 terminal checks, got %d", lookup.storeReads)
	}
	if lookup.claimsReads != 2 {
		t.Fatalf("expected exactly 2 connection claims reads across 2 unique connections, got %d", lookup.claimsReads)
	}

	// 2. crewTeamMessageWaitStartsWithSnapshot matches crewTeamMessageWaitStarts and reuses same snapshot.
	people := teamAgentsByPersonWithDefault(context.Background(), team, "owner", "default-key")
	snap, err := lookup.ensureSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantWaits := crewTeamMessageWaitStarts(context.Background(), project, people)
	gotWaits := crewTeamMessageWaitStartsWithSnapshot(project, people, snap)
	if !reflect.DeepEqual(gotWaits, wantWaits) {
		t.Fatalf("wait starts parity mismatch: got=%+v want=%+v", gotWaits, wantWaits)
	}
	if lookup.storeReads != 1 {
		t.Fatalf("expected ensureSnapshot reuse to keep storeReads=1, got %d", lookup.storeReads)
	}

	// 3. Verify teamAgentsByPersonWithDefault logged store_reads=1 for 6 terminals.
	logText := logs.String()
	wantLog := fmt.Sprintf("[CREW_TEAM] project=%s event=agents_build people=2 terminals=6 store_reads=1 claims_reads=2", project)
	if !strings.Contains(logText, wantLog) {
		t.Fatalf("expected log line containing %q, got:\n%s", wantLog, logText)
	}
}
