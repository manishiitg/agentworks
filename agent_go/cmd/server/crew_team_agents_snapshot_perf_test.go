package server

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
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
	wantLog := fmt.Sprintf("[CREW_TEAM] project=%s event=agents_build people=2 terminals=6 snapshot_agents=6 store_reads=1 claims_reads=2", project)
	if !strings.Contains(logText, wantLog) {
		t.Fatalf("expected log line containing %q, got:\n%s", wantLog, logText)
	}
}

func makeCrewTeamBenchmarkSnapshot(totalAgents int) agentMessageStore {
	now := time.Now().UTC()
	agents := make([]namedMessageAgent, 0, totalAgents)
	for i := 0; i < totalAgents; i++ {
		user := fmt.Sprintf("user-%02d", i%20)
		connID := fmt.Sprintf("oauth-fam-%02d", i%20)
		agents = append(agents, namedMessageAgent{
			ID:          fmt.Sprintf("na-%04d", i),
			UserID:      user,
			Name:        fmt.Sprintf("agent-%04d", i),
			Label:       fmt.Sprintf("Agent %04d", i),
			Purpose:     "Handles team notifications and background checks",
			Examples:    []string{"Check status", "Summarize recent updates"},
			Connections: []string{connID},
			Attachment: &namedAgentAttachment{
				ID:               fmt.Sprintf("att-%04d", i),
				DeliveryContract: 2,
				ConnectionID:     connID,
				SessionID:        fmt.Sprintf("sess-%04d", i),
				Provider:         "claude",
				Repository:       "example/repo",
				Branch:           "main",
				Activity:         "idle",
				ActivityAt:       now,
			},
		})
	}
	return agentMessageStore{Agents: agents}
}

// Legacy PR #6953 map-index strategy kept test-local only for apples-to-apples
// before/after allocation benchmarking (#6933).
func buildLegacySnapshotIndexes(snap agentMessageStore) (map[string]namedMessageAgent, map[string][]namedMessageAgent) {
	byID := make(map[string]namedMessageAgent, len(snap.Agents))
	byName := make(map[string][]namedMessageAgent, len(snap.Agents))
	for _, a := range snap.Agents {
		byID[a.UserID+"\x00"+a.ID] = a
		nameKey := a.UserID + "\x00" + a.Name
		byName[nameKey] = append(byName[nameKey], a)
	}
	return byID, byName
}

// #6933: ensureSnapshot must not allocate/copy server-wide agent maps, and
// direct lookups across a realistic 500-agent snapshot must cut allocations by
// >95% compared to full-snapshot indexing.
func TestCrewTeamTerminalLookupAllocsBenchmark(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	var usersJSON strings.Builder
	usersJSON.WriteString(`{"users":[`)
	for i := 0; i < 20; i++ {
		if i > 0 {
			usersJSON.WriteByte(',')
		}
		fmt.Fprintf(&usersJSON, `{"id":"user-%02d","username":"user-%02d","can_create":true,"products":["work"]}`, i, i)
	}
	usersJSON.WriteString(`]}`)
	withMemoryUserDirectory(t, usersJSON.String())
	snap := makeCrewTeamBenchmarkSnapshot(500)
	ctx := context.Background()

	type target struct {
		user, id, name string
		claims         *UserClaims
	}
	targets := make([]target, 0, 6)
	for i := 0; i < 6; i++ {
		idx := i * 80
		a := snap.Agents[idx]
		targets = append(targets, target{
			user: a.UserID,
			id:   a.ID,
			name: a.Name,
			claims: &UserClaims{
				UserID: a.UserID,
				AccessToken: &accesstokens.Token{
					ID: a.Attachment.ConnectionID,
				},
			},
		})
	}

	beforeZero := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			byID, byName := buildLegacySnapshotIndexes(snap)
			if len(byID) == 0 || len(byName) == 0 {
				b.Fatal("empty index")
			}
		}
	})
	afterZero := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			lookup := crewTeamTerminalLookup{snapshot: snap, loaded: true}
			got, err := lookup.ensureSnapshot(ctx)
			if err != nil || len(got.Agents) != len(snap.Agents) {
				b.Fatalf("unexpected snapshot: err=%v len=%d", err, len(got.Agents))
			}
		}
	})

	beforeSix := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			byID, byName := buildLegacySnapshotIndexes(snap)
			for _, tc := range targets {
				a, ok := byID[tc.user+"\x00"+tc.id]
				if !ok {
					b.Fatalf("missing %s", tc.id)
				}
				_ = cloneNamedAgent(a)
				found := false
				for _, cand := range byName[tc.user+"\x00"+tc.name] {
					if namedAgentConnectionAllowed(cand, tc.claims) {
						_ = cloneNamedAgent(cand)
						found = true
						break
					}
				}
				if !found {
					b.Fatalf("missing by name %s", tc.name)
				}
			}
		}
	})
	afterSix := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			lookup := crewTeamTerminalLookup{snapshot: snap, loaded: true}
			for _, tc := range targets {
				ref, err := lookup.namedByIDRef(ctx, tc.user, tc.id)
				if err != nil || ref == nil || ref.ID != tc.id {
					b.Fatalf("namedByIDRef(%s) failed: %v", tc.id, err)
				}
				got, err := lookup.namedForClaims(ctx, tc.claims, tc.name)
				if err != nil || got.ID != tc.id {
					b.Fatalf("namedForClaims(%s) failed: %v", tc.name, err)
				}
			}
		}
	})

	t.Logf("[BENCH_6933] 500_agents zero_terminals: before=%d B/op (%d allocs/op, %d ns/op) -> after=%d B/op (%d allocs/op, %d ns/op)",
		beforeZero.AllocedBytesPerOp(), beforeZero.AllocsPerOp(), beforeZero.NsPerOp(),
		afterZero.AllocedBytesPerOp(), afterZero.AllocsPerOp(), afterZero.NsPerOp())
	t.Logf("[BENCH_6933] 500_agents six_terminals: before=%d B/op (%d allocs/op, %d ns/op) -> after=%d B/op (%d allocs/op, %d ns/op)",
		beforeSix.AllocedBytesPerOp(), beforeSix.AllocsPerOp(), beforeSix.NsPerOp(),
		afterSix.AllocedBytesPerOp(), afterSix.AllocsPerOp(), afterSix.NsPerOp())

	if afterZero.AllocedBytesPerOp() != 0 {
		t.Fatalf("expected 0 B/op for zero-terminal ensureSnapshot, got %d B/op (%d allocs/op)", afterZero.AllocedBytesPerOp(), afterZero.AllocsPerOp())
	}
	if afterSix.AllocedBytesPerOp()*20 >= beforeSix.AllocedBytesPerOp() {
		t.Fatalf("expected >95%% allocation drop for 6 terminals across 500 agents: before=%d B/op after=%d B/op", beforeSix.AllocedBytesPerOp(), afterSix.AllocedBytesPerOp())
	}
}

func BenchmarkCrewTeamTerminalLookupSixTerminals(b *testing.B) {
	snap := makeCrewTeamBenchmarkSnapshot(500)
	ctx := context.Background()
	claims := &UserClaims{
		UserID: snap.Agents[0].UserID,
		AccessToken: &accesstokens.Token{
			ID: snap.Agents[0].Attachment.ConnectionID,
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lookup := crewTeamTerminalLookup{snapshot: snap, loaded: true}
		for k := 0; k < 6; k++ {
			a := snap.Agents[k*20]
			if _, err := lookup.namedByIDRef(ctx, a.UserID, a.ID); err != nil {
				b.Fatal(err)
			}
			if _, err := lookup.namedForClaims(ctx, claims, a.Name); err != nil {
				b.Fatal(err)
			}
		}
	}
}
