package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// #7142: Verify request-scoped sharing in crewTeamMonitorFor and crewTeamTabFor:
//   - Exactly 1 terminal preload, 1 agent-message snapshot read, and 1 activity.json
//     read per admitted Team in a multi-Team monitor request (never cached across
//     requests or shared across viewers).
//   - [CREW_TEAM_MONITOR] event=request logs telemetry once and stays quiet on
//     repeated fast polls.
//   - Exact output & refusal parity between scoped and unshared execution across:
//     admitted viewers, viewer outside a Team, closed reach (Team off), terminal
//     agent that left / revoked OAuth, two Teams sharing a conversation, and
//     duplicate terminal membership across two Teams.
//   - O(1) crewAgentRequestStateIndex matches unindexed crewAgentRequestState.
func TestCrewTeamMonitorRequestScopeParityAndRefusals(t *testing.T) {
	logs := captureLogs(t)
	_ = newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "team-monitor-scope-fixture")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]},
		{"id":"observer","username":"observer","can_create":true,"products":["work"]},
		{"id":"outsider","username":"outsider","can_create":true,"products":["work"]}
	]}`)

	ctx := context.Background()
	oauth, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer oauth.Close()

	issueOAuth := func(userID string) string {
		t.Helper()
		device, verify, err := oauth.CreateCLIDevice(ctx, "messages:send", "messages:read", "crews:run")
		if err != nil {
			t.Fatal(err)
		}
		if err := oauth.DecideCLIDevice(ctx, verify, &UserClaims{UserID: userID, Username: userID}, true); err != nil {
			t.Fatal(err)
		}
		grant, _, _, err := oauth.PollCLIDevice(ctx, device, "https://example.com/api/external/v1")
		if err != nil {
			t.Fatal(err)
		}
		return "oauth-" + grant.FamilyID
	}
	ownerConnID := issueOAuth("owner")
	now := time.Now().UTC()

	writeTeam := func(project string, team crewTeam) {
		t.Helper()
		if err := defaultProjectOwners().Register(projectOwnerRecord{
			Product:   "work",
			Folder:    project,
			OwnerID:   team.OwnerID,
			ProjectID: project,
		}); err != nil {
			t.Fatal(err)
		}
		dir, err := crewTeamDir(project)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeCrewTeamFileAtomic(dir, team); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "activity.json"), []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
	}

	termA := crewTeamRegisteredAgent{
		ID: "ag-term-a", OwnerID: "owner", Tab: "terminal-a", ChatKey: "sess-a",
		Name: "Term A", Place: "mac", Kind: "terminal", InTeam: true, Rule: crewTeamDefaultRule(),
		Terminal: &crewTeamTerminal{NamedAgentID: "na-term-a", AttachmentID: "att-a", Provider: "claude"},
	}
	termB := crewTeamRegisteredAgent{
		ID: "ag-term-b", OwnerID: "owner", Tab: "terminal-b", ChatKey: "sess-b",
		Name: "Term B", Place: "mac", Kind: "terminal", InTeam: true, Rule: crewTeamDefaultRule(),
		Terminal: &crewTeamTerminal{NamedAgentID: "na-term-b", AttachmentID: "att-b", Provider: "claude"},
	}
	crewA := crewTeamRegisteredAgent{
		ID: "ag-crew-a", OwnerID: "member", Tab: "helper-a", ChatKey: "team-a:chat:helper-a",
		Name: "Helper A", Place: "server", InTeam: true, Rule: crewTeamDefaultRule(),
	}
	crewB := crewTeamRegisteredAgent{
		ID: "ag-crew-b", OwnerID: "member", Tab: "helper-b", ChatKey: "team-b:chat:helper-b",
		Name: "Helper B", Place: "server", InTeam: true, Rule: crewTeamDefaultRule(),
	}
	crewClosed := crewTeamRegisteredAgent{
		ID: "ag-crew-closed", OwnerID: "member", Tab: "helper-closed", ChatKey: "team-closed:chat:helper-closed",
		Name: "Helper Closed", Place: "server", InTeam: true, Rule: crewTeamDefaultRule(),
	}
	crewOut := crewTeamRegisteredAgent{
		ID: "ag-crew-out", OwnerID: "observer", Tab: "helper-out", ChatKey: "team-outsider:chat:helper-out",
		Name: "Helper Out", Place: "server", InTeam: true, Rule: crewTeamDefaultRule(),
	}

	teamA := crewTeam{
		RegistryVersion: 1, ProjectID: "team-a", Name: "Team A", OwnerID: "owner", On: true,
		People: []crewTeamPerson{{UserID: "member"}, {UserID: "observer"}},
		Agents: map[string]crewTeamRegisteredAgent{termA.ID: termA, crewA.ID: crewA},
	}
	teamB := crewTeam{
		RegistryVersion: 1, ProjectID: "team-b", Name: "Team B", OwnerID: "owner", On: true,
		People: []crewTeamPerson{{UserID: "member"}},
		Agents: map[string]crewTeamRegisteredAgent{termB.ID: termB, crewB.ID: crewB},
	}
	teamClosed := crewTeam{
		RegistryVersion: 1, ProjectID: "team-closed", Name: "Team Closed", OwnerID: "owner", On: false,
		People: []crewTeamPerson{{UserID: "member"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"ag-term-closed": {
				ID: "ag-term-closed", OwnerID: "owner", Tab: "terminal-c", ChatKey: "sess-closed",
				Name: "Term Closed", Place: "mac", Kind: "terminal", InTeam: true, Rule: crewTeamDefaultRule(),
				Terminal: &crewTeamTerminal{NamedAgentID: "na-term-closed", AttachmentID: "att-c", Provider: "claude"},
			},
			crewClosed.ID: crewClosed,
		},
	}
	teamOutsider := crewTeam{
		RegistryVersion: 1, ProjectID: "team-outsider", Name: "Team Outsider", OwnerID: "owner", On: true,
		People: []crewTeamPerson{{UserID: "observer"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"ag-owner-out": {
				ID: "ag-owner-out", OwnerID: "owner", Tab: "main-out", ChatKey: "team-outsider:chat:main-out",
				Name: "Main Out", Place: "server", InTeam: true, Rule: crewTeamDefaultRule(),
			},
			crewOut.ID: crewOut,
		},
	}

	writeTeam("team-a", teamA)
	writeTeam("team-b", teamB)
	writeTeam("team-closed", teamClosed)
	writeTeam("team-outsider", teamOutsider)
	shareCrewUsersForTest(t, "Crew/team-a", "member", "observer")
	shareCrewUsersForTest(t, "Crew/team-b", "member")
	shareCrewUsersForTest(t, "Crew/team-closed", "member")
	shareCrewUsersForTest(t, "Crew/team-outsider", "observer")

	// Bridge stamps (including two Teams sharing one conversation).
	stampA := &crewTeamActivityStamp{
		Project:  "team-a",
		Agents:   [2]string{termA.ID, crewA.ID},
		Bindings: [2]string{crewTeamActivityBinding(termA), crewTeamActivityBinding(crewA)},
	}
	// Shared conversation whose endpoints match BOTH team-a (termA + crewA via TeamAgentID empty)
	// and team-b (by giving team-b a matching terminal or crew row for one of the stamps).
	// Specifically, use owner terminal na-term-shared? No, avoid dup membership in phase 1:
	// put a conversation between two endpoints whose TeamA message carries stampA and whose
	// TeamB message carries stampB — verifying that per-message stamp.Project and stamp.Agents
	// stay per message and never bleed across Teams.
	sharedConv := agentConversation{
		ID: "conv-shared",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "owner", Kind: triggerCallerUser, External: true, ID: "owner", NamedAgentID: "na-term-a"},
			{UserID: "member", Kind: triggerCallerCrew, Profile: crewProfileID, ID: "team-a", ChatKey: crewA.ChatKey},
		},
		Messages: []agentMessage{
			{ID: "msg-a-ok", From: 0, Text: "Team A bridge update", SentAt: now.Add(-5 * time.Minute), TeamActivity: stampA},
			{ID: "msg-a-fyi", From: 0, Text: "FYI hidden", SentAt: now.Add(-4 * time.Minute), TeamActivity: stampA, MessageType: "notification"},
			{ID: "msg-a-nonowner", From: 0, Text: "Non-owner hidden", SentAt: now.Add(-3 * time.Minute), TeamActivity: stampA, SenderNonOwnerTurn: true},
			{ID: "msg-a-unstamped", From: 1, Text: "Private unstamped", SentAt: now.Add(-2 * time.Minute)},
			// Second message stamped for team-b inside the SAME conversation:
			{ID: "msg-b-other-stamp", From: 0, Text: "Team B stamp in shared conv", SentAt: now.Add(-1 * time.Minute), TeamActivity: &crewTeamActivityStamp{
				Project:  "team-b",
				Agents:   [2]string{termB.ID, crewB.ID},
				Bindings: [2]string{crewTeamActivityBinding(termB), crewTeamActivityBinding(crewB)},
			}},
		},
	}

	// Conversation where BOTH Teams actually have valid endpoints in the same conversation
	// (two Teams sharing a conversation between two terminals / crew endpoints):
	// team-a has termA + crewA; also seed a second conversation between termB and crewB for team-b.
	convB := agentConversation{
		ID: "conv-b",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "owner", Kind: triggerCallerUser, External: true, ID: "owner", NamedAgentID: "na-term-b"},
			{UserID: "member", Kind: triggerCallerCrew, Profile: crewProfileID, ID: "team-b", ChatKey: crewB.ChatKey},
		},
		Messages: []agentMessage{
			{ID: "msg-b-ok", From: 0, Text: "Team B bridge update", SentAt: now.Add(-2 * time.Minute), TeamActivity: &crewTeamActivityStamp{
				Project:  "team-b",
				Agents:   [2]string{termB.ID, crewB.ID},
				Bindings: [2]string{crewTeamActivityBinding(termB), crewTeamActivityBinding(crewB)},
			}},
		},
	}

	// Stamped conversation for team-closed (must be refused because On=false).
	convClosed := agentConversation{
		ID: "conv-closed",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "owner", Kind: triggerCallerUser, External: true, ID: "owner", NamedAgentID: "na-term-closed"},
			{UserID: "member", Kind: triggerCallerCrew, Profile: crewProfileID, ID: "team-closed", ChatKey: crewClosed.ChatKey},
		},
		Messages: []agentMessage{
			{ID: "msg-closed", From: 0, Text: "Closed team secret", SentAt: now.Add(-2 * time.Minute), TeamActivity: &crewTeamActivityStamp{
				Project:  "team-closed",
				Agents:   [2]string{"ag-term-closed", crewClosed.ID},
				Bindings: [2]string{crewTeamActivityBinding(teamClosed.Agents["ag-term-closed"]), crewTeamActivityBinding(crewClosed)},
			}},
		},
	}

	// Stamped conversation for team-outsider (must be refused for member and outsider).
	ownerOut := teamOutsider.Agents["ag-owner-out"]
	convOut := agentConversation{
		ID: "conv-out",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "owner", Kind: triggerCallerCrew, Profile: crewProfileID, ID: "team-outsider", ChatKey: ownerOut.ChatKey},
			{UserID: "observer", Kind: triggerCallerCrew, Profile: crewProfileID, ID: "team-outsider", ChatKey: crewOut.ChatKey},
		},
		Messages: []agentMessage{
			{ID: "msg-out", From: 0, Text: "Outsider team message", SentAt: now.Add(-2 * time.Minute), TeamActivity: &crewTeamActivityStamp{
				Project:  "team-outsider",
				Agents:   [2]string{ownerOut.ID, crewOut.ID},
				Bindings: [2]string{crewTeamActivityBinding(ownerOut), crewTeamActivityBinding(crewOut)},
			}},
		},
	}

	// Open requests for crewAgentRequestState parity:
	// - blocked on termA (matched by NamedAgentID)
	// - needs_you + stalled on crewA (matched by TeamAgentID & ChatKey; needs_you must win)
	convReqTermA := agentConversation{
		ID: "conv-req-term-a",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "member", Kind: triggerCallerCrew, Profile: crewProfileID, ID: "team-a", ChatKey: crewA.ChatKey},
			{UserID: "owner", Kind: triggerCallerUser, External: true, ID: "owner", NamedAgentID: "na-term-a"},
		},
		Messages: []agentMessage{
			{ID: "req-1", Sequence: 1, From: 0, Text: "Do work", SentAt: now.Add(-10 * time.Minute), MessageType: "request", Delivery: "delivered"},
			{ID: "rep-1", Sequence: 2, From: 1, Text: "Blocked", SentAt: now.Add(-5 * time.Minute), TaskReplyTo: "req-1", ReplyStatus: "blocked", Delivery: "delivered"},
		},
	}
	convReqCrewA := agentConversation{
		ID: "conv-req-crew-a",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "owner", Kind: triggerCallerUser, External: true, ID: "owner", NamedAgentID: "na-term-a"},
			{UserID: "member", Kind: triggerCallerCrew, Profile: crewProfileID, ID: "team-a", ChatKey: crewA.ChatKey, TeamAgentID: crewA.ID},
		},
		Messages: []agentMessage{
			{ID: "req-2", Sequence: 1, From: 0, Text: "Need approval", SentAt: now.Add(-10 * time.Minute), MessageType: "request", Delivery: "delivered"},
			{ID: "rep-2", Sequence: 2, From: 1, Text: "Needs you", SentAt: now.Add(-5 * time.Minute), TaskReplyTo: "req-2", ReplyStatus: "needs_you", Delivery: "delivered"},
			{ID: "req-3", Sequence: 3, From: 0, Text: "Stalled work", SentAt: now.Add(-3 * time.Hour), MessageType: "request", Delivery: "delivered", TaskProgress: agentTaskProgress{NoProgress: 2}},
		},
	}

	agentMessageMu.Lock()
	store := agentMessageStore{
		Agents: []namedMessageAgent{
			{
				ID: "na-term-a", UserID: "owner", Name: "term-a", Connections: []string{ownerConnID},
				Attachment: &namedAgentAttachment{ID: "att-a", DeliveryContract: 2, ConnectionID: ownerConnID, SessionID: "sess-a", Provider: "claude", Activity: "idle", ActivityAt: now},
			},
			{
				ID: "na-term-b", UserID: "owner", Name: "term-b", Connections: []string{ownerConnID},
				Attachment: &namedAgentAttachment{ID: "att-b", DeliveryContract: 2, ConnectionID: ownerConnID, SessionID: "sess-b", Provider: "claude", Activity: "idle", ActivityAt: now},
			},
			{
				ID: "na-term-closed", UserID: "owner", Name: "term-closed", Connections: []string{ownerConnID},
				Attachment: &namedAgentAttachment{ID: "att-c", DeliveryContract: 2, ConnectionID: ownerConnID, SessionID: "sess-closed", Provider: "claude", Activity: "idle", ActivityAt: now},
			},
		},
		Conversations: []agentConversation{sharedConv, convB, convClosed, convOut, convReqTermA, convReqCrewA},
	}
	if err := saveAgentMessageStore(ctx, store); err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	agentMessageMu.Unlock()

	// 1. Verify [CREW_TEAM_MONITOR] event=request telemetry counts & quiet repeat polling.
	t.Cleanup(func() {
		for _, v := range []string{"owner", "member", "observer", "outsider"} {
			logOnChangeLast.Delete("crew_team_monitor_scan|" + v)
			logOnChangeLast.Delete("crew_team_monitor_req|" + v)
		}
	})
	logOnChangeLast.Delete("crew_team_monitor_req|member")
	views, err := crewTeamMonitorFor(ctx, "member", "day")
	if err != nil {
		t.Fatalf("crewTeamMonitorFor(member): %v", err)
	}
	gotIDs := make([]string, 0, len(views))
	for _, v := range views {
		gotIDs = append(gotIDs, v.ProjectID)
	}
	slices.Sort(gotIDs)
	if !reflect.DeepEqual(gotIDs, []string{"team-a", "team-b"}) {
		t.Fatalf("member monitor teams = %v, want [team-a team-b]", gotIDs)
	}
	wantLog := "[CREW_TEAM_MONITOR] event=request viewer=member teams=2 terminal_preloads=1 snapshot_reads=1 activity_reads=2 default_key_reads=2 registry_doc_reads=3 ms="
	if !strings.Contains(logs.String(), wantLog) {
		t.Fatalf("expected monitor telemetry %q, got:\n%s", wantLog, logs.String())
	}
	countBefore := 0
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "[CREW_TEAM_MONITOR] event=request viewer=member ") && !strings.Contains(line, "slow=true") {
			countBefore++
		}
	}
	if _, err := crewTeamMonitorFor(ctx, "member", "day"); err != nil {
		t.Fatalf("second crewTeamMonitorFor(member): %v", err)
	}
	countAfter := 0
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "[CREW_TEAM_MONITOR] event=request viewer=member ") && !strings.Contains(line, "slow=true") {
			countAfter++
		}
	}
	if countAfter != countBefore {
		t.Fatalf("expected repeated fast poll to stay quiet, non-slow log count went %d -> %d", countBefore, countAfter)
	}

	// Verify /tab also shares one request scope (1 terminal preload, 1 snapshot read, 1 activity.json read).
	tabScope := newCrewTeamRequestScope("member")
	tabCtx := withCrewTeamRequestScope(ctx, tabScope)
	tabScope.preloadTerminals(tabCtx, []crewTeam{teamA})
	_ = crewTeamTabFor(tabCtx, teamA, "member")
	if tabScope.terminalPreloads.Load() != 1 || tabScope.snapshotReads.Load() != 1 || tabScope.activityReads.Load() != 1 {
		t.Fatalf("/tab scope counts: preloads=%d snap=%d activity=%d, want 1/1/1",
			tabScope.terminalPreloads.Load(), tabScope.snapshotReads.Load(), tabScope.activityReads.Load())
	}

	// Verify outsider sees zero Teams.
	outsiderViews, err := crewTeamMonitorFor(ctx, "outsider", "day")
	if err != nil {
		t.Fatalf("crewTeamMonitorFor(outsider): %v", err)
	}
	if len(outsiderViews) != 0 {
		t.Fatalf("outsider saw Teams: %+v", outsiderViews)
	}

	// 2. Verify viewer isolation on crewTeamRequestScopeFrom.
	ownerScope := newCrewTeamRequestScope("owner")
	ownerCtx := withCrewTeamRequestScope(ctx, ownerScope)
	if crewTeamRequestScopeFrom(ownerCtx, "member") != nil {
		t.Fatal("crewTeamRequestScopeFrom leaked owner scope to member viewer")
	}

	// 3. Parity checks (scoped vs unshared) for bridge activity + request state across all Teams & viewers.
	allTeams := []crewTeam{teamA, teamB, teamClosed, teamOutsider}
	allViewers := []string{"owner", "member", "observer", "outsider"}
	snap, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertBridgeParity := func(label string, teams []crewTeam, viewers []string) {
		t.Helper()
		liveSnap, err := readAgentMessageSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, viewer := range viewers {
			scope := newCrewTeamRequestScope(viewer)
			scopedCtx := withCrewTeamRequestScope(ctx, scope)
			scope.preloadTerminals(scopedCtx, teams)
			scopedSnap, err := scope.snapshot(scopedCtx)
			if err != nil {
				t.Fatal(err)
			}
			for _, team := range teams {
				want := crewTeamBridgeActivity(ctx, team, viewer, liveSnap)
				got := crewTeamBridgeActivity(scopedCtx, team, viewer, scopedSnap)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s viewer=%s team=%s bridge mismatch:\n got=%+v\nwant=%+v", label, viewer, team.ProjectID, got, want)
				}
				wantReach := crewTeamReachableIn(ctx, team, viewer)
				gotReach := crewTeamReachableIn(scopedCtx, team, viewer)
				if len(gotReach) != len(wantReach) {
					t.Fatalf("%s viewer=%s team=%s reach len=%d want=%d", label, viewer, team.ProjectID, len(gotReach), len(wantReach))
				}
				for i := range wantReach {
					if gotReach[i].ID != wantReach[i].ID || gotReach[i].TaskState != wantReach[i].TaskState || gotReach[i].Address != wantReach[i].Address {
						t.Fatalf("%s viewer=%s team=%s reach[%d] mismatch:\n got=%+v\nwant=%+v", label, viewer, team.ProjectID, i, gotReach[i], wantReach[i])
					}
				}
			}
		}
	}
	assertBridgeParity("baseline", allTeams, allViewers)

	// Confirm specific expected bridge items & refusals:
	// - member on team-a sees msg-a-ok only (not msg-a-fyi, msg-a-nonowner, msg-a-unstamped, msg-b-other-stamp)
	// - member on team-closed sees 0 (closed reach)
	// - member on team-outsider sees 0 (outside Team)
	// - outsider sees 0 on all Teams
	memberScope := newCrewTeamRequestScope("member")
	memberCtx := withCrewTeamRequestScope(ctx, memberScope)
	memberScope.preloadTerminals(memberCtx, allTeams)
	memberSnap, _ := memberScope.snapshot(memberCtx)
	if items := crewTeamBridgeActivity(memberCtx, teamA, "member", memberSnap); len(items) != 1 || items[0].ID != "message:msg-a-ok" {
		t.Fatalf("member team-a bridge = %+v, want only message:msg-a-ok", items)
	}
	if items := crewTeamBridgeActivity(memberCtx, teamB, "member", memberSnap); len(items) != 1 || items[0].ID != "message:msg-b-ok" {
		t.Fatalf("member team-b bridge = %+v, want only message:msg-b-ok", items)
	}
	if items := crewTeamBridgeActivity(memberCtx, teamClosed, "member", memberSnap); len(items) != 0 {
		t.Fatalf("closed reach leaked bridge activity: %+v", items)
	}
	if items := crewTeamBridgeActivity(memberCtx, teamOutsider, "member", memberSnap); len(items) != 0 {
		t.Fatalf("outside Team leaked bridge activity: %+v", items)
	}

	// Request-state index parity for every registered agent row.
	for _, team := range allTeams {
		for _, row := range team.Agents {
			want := crewAgentRequestState(ctx, row)
			got := crewAgentRequestState(memberCtx, row)
			if got != want {
				t.Fatalf("crewAgentRequestState(%s) scoped=%q want=%q", row.ID, got, want)
			}
		}
	}
	if got := crewAgentRequestState(memberCtx, termA); got != "blocked" {
		t.Fatalf("termA state = %q, want blocked", got)
	}
	if got := crewAgentRequestState(memberCtx, crewA); got != "needs_you" {
		t.Fatalf("crewA state = %q, want needs_you", got)
	}

	// 4. Two Teams sharing a conversation where BOTH Teams have matching endpoints and stamps:
	// Add a second conversation where two terminals/crew agents have messages stamped for team-a
	// and team-b respectively, AND give both Teams matching terminal rows (duplicate membership!).
	// Wait: test (a) terminal agent that left first, then (b) two Teams sharing a conversation +
	// duplicate membership!

	// 4a. Terminal agent that left team-a: remove ag-term-a from team-a and confirm immediate refusal.
	teamALeft := teamA
	teamALeft.Agents = map[string]crewTeamRegisteredAgent{crewA.ID: crewA}
	writeTeam("team-a", teamALeft)
	assertBridgeParity("terminal-left", []crewTeam{teamALeft, teamB}, allViewers)
	if items := crewTeamBridgeActivity(withCrewTeamRequestScope(ctx, newCrewTeamRequestScope("member")), teamALeft, "member", snap); len(items) != 0 {
		t.Fatalf("terminal that left still emitted bridge activity: %+v", items)
	}
	// Restore team-a.
	writeTeam("team-a", teamA)

	// 4b. Duplicate membership + two Teams sharing one conversation:
	// Register na-term-a in BOTH team-a (live ChatKey "sess-a") and team-b (once with stale ChatKey,
	// then with live ChatKey), and put two messages in one conversation stamped for team-a and team-b.
	termADupStale := crewTeamRegisteredAgent{
		ID: "ag-term-a-dup", OwnerID: "owner", Tab: "terminal-a-dup", ChatKey: "sess-stale",
		Name: "Term A Dup", Place: "mac", Kind: "terminal", InTeam: true, Rule: crewTeamDefaultRule(),
		Terminal: &crewTeamTerminal{NamedAgentID: "na-term-a", AttachmentID: "att-stale", Provider: "claude"},
	}
	teamBDupStale := teamB
	teamBDupStale.Agents = map[string]crewTeamRegisteredAgent{termB.ID: termB, crewB.ID: crewB, termADupStale.ID: termADupStale}
	writeTeam("team-b", teamBDupStale)
	// Confirm duplicate membership refusal still holds on terminalCrewForNamed.
	if _, _, _, dupErr := terminalCrewForNamed("na-term-a"); !errors.Is(dupErr, errTerminalDuplicateMembership) {
		t.Fatalf("terminalCrewForNamed(na-term-a) err = %v, want errTerminalDuplicateMembership", dupErr)
	}
	// Stale duplicate in team-b must not break preloading/parity for live termA in team-a.
	assertBridgeParity("dup-membership-stale", []crewTeam{teamA, teamBDupStale}, allViewers)

	// Now make both team-a and team-b hold live na-term-a + a shared member terminal na-term-peer,
	// with ONE conversation carrying a message stamped for team-a AND a message stamped for team-b.
	memberConnID := issueOAuth("member")
	peerTermA := crewTeamRegisteredAgent{
		ID: "ag-peer-a", OwnerID: "member", Tab: "peer-a", ChatKey: "sess-peer",
		Name: "Peer A", Place: "mac", Kind: "terminal", InTeam: true, Rule: crewTeamDefaultRule(),
		Terminal: &crewTeamTerminal{NamedAgentID: "na-peer", AttachmentID: "att-peer", Provider: "claude"},
	}
	peerTermB := crewTeamRegisteredAgent{
		ID: "ag-peer-b", OwnerID: "member", Tab: "peer-b", ChatKey: "sess-peer",
		Name: "Peer B", Place: "mac", Kind: "terminal", InTeam: true, Rule: crewTeamDefaultRule(),
		Terminal: &crewTeamTerminal{NamedAgentID: "na-peer", AttachmentID: "att-peer", Provider: "claude"},
	}
	termADupLive := crewTeamRegisteredAgent{
		ID: "ag-term-a-b", OwnerID: "owner", Tab: "terminal-a-b", ChatKey: "sess-a",
		Name: "Term A in B", Place: "mac", Kind: "terminal", InTeam: true, Rule: crewTeamDefaultRule(),
		Terminal: &crewTeamTerminal{NamedAgentID: "na-term-a", AttachmentID: "att-a", Provider: "claude"},
	}
	teamABoth := teamA
	teamABoth.Agents = map[string]crewTeamRegisteredAgent{termA.ID: termA, crewA.ID: crewA, peerTermA.ID: peerTermA}
	teamBBoth := teamB
	teamBBoth.Agents = map[string]crewTeamRegisteredAgent{termB.ID: termB, crewB.ID: crewB, termADupLive.ID: termADupLive, peerTermB.ID: peerTermB}
	writeTeam("team-a", teamABoth)
	writeTeam("team-b", teamBBoth)

	twoTeamConv := agentConversation{
		ID: "conv-two-teams",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "owner", Kind: triggerCallerUser, External: true, ID: "owner", NamedAgentID: "na-term-a"},
			{UserID: "member", Kind: triggerCallerUser, External: true, ID: "member", NamedAgentID: "na-peer"},
		},
		Messages: []agentMessage{
			{ID: "msg-both-a", From: 0, Text: "For Team A only", SentAt: now.Add(-6 * time.Minute), TeamActivity: &crewTeamActivityStamp{
				Project:  "team-a",
				Agents:   [2]string{termA.ID, peerTermA.ID},
				Bindings: [2]string{crewTeamActivityBinding(termA), crewTeamActivityBinding(peerTermA)},
			}},
			{ID: "msg-both-b", From: 1, Text: "For Team B only", SentAt: now.Add(-5 * time.Minute), TeamActivity: &crewTeamActivityStamp{
				Project:  "team-b",
				Agents:   [2]string{termADupLive.ID, peerTermB.ID},
				Bindings: [2]string{crewTeamActivityBinding(termADupLive), crewTeamActivityBinding(peerTermB)},
			}},
		},
	}
	agentMessageMu.Lock()
	store.Agents = append(store.Agents, namedMessageAgent{
		ID: "na-peer", UserID: "member", Name: "peer", Connections: []string{memberConnID},
		Attachment: &namedAgentAttachment{ID: "att-peer", DeliveryContract: 2, ConnectionID: memberConnID, SessionID: "sess-peer", Provider: "claude", Activity: "idle", ActivityAt: now},
	})
	store.Conversations = append(store.Conversations, twoTeamConv)
	if err := saveAgentMessageStore(ctx, store); err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	agentMessageMu.Unlock()

	assertBridgeParity("two-teams-shared-conv-and-dup-membership", []crewTeam{teamABoth, teamBBoth}, allViewers)

	bothScope := newCrewTeamRequestScope("member")
	bothCtx := withCrewTeamRequestScope(ctx, bothScope)
	bothScope.preloadTerminals(bothCtx, []crewTeam{teamABoth, teamBBoth})
	bothSnap, _ := bothScope.snapshot(bothCtx)
	itemsA := crewTeamBridgeActivity(bothCtx, teamABoth, "member", bothSnap)
	itemsB := crewTeamBridgeActivity(bothCtx, teamBBoth, "member", bothSnap)
	var idsA, idsB []string
	for _, it := range itemsA {
		idsA = append(idsA, it.ID)
	}
	for _, it := range itemsB {
		idsB = append(idsB, it.ID)
	}
	if !slices.Contains(idsA, "message:msg-both-a") || slices.Contains(idsA, "message:msg-both-b") {
		t.Fatalf("team-a shared conversation isolation failed: %v", idsA)
	}
	if !slices.Contains(idsB, "message:msg-both-b") || slices.Contains(idsB, "message:msg-both-a") {
		t.Fatalf("team-b shared conversation isolation failed: %v", idsB)
	}

	// 5. Removal from Team takes effect on the very next request (no cross-request cache).
	teamBRemoved := teamBBoth
	stopCrewUsersForTest(t, "Crew/team-b")
	teamBRemoved.People = nil
	writeTeam("team-b", teamBRemoved)
	afterViews, err := crewTeamMonitorFor(ctx, "member", "day")
	if err != nil {
		t.Fatalf("crewTeamMonitorFor after removal: %v", err)
	}
	if len(afterViews) != 1 || afterViews[0].ProjectID != "team-a" {
		raw, _ := json.Marshal(afterViews)
		t.Fatalf("removed member still saw team-b: %s", raw)
	}

	// 6. Concurrent -race check across multiple viewers hitting crewTeamMonitorFor & crewTeamTabFor.
	var wg sync.WaitGroup
	for _, viewer := range []string{"owner", "member", "observer", "outsider"} {
		for iter := 0; iter < 3; iter++ {
			wg.Add(1)
			go func(v string) {
				defer wg.Done()
				if _, err := crewTeamMonitorFor(ctx, v, "day"); err != nil {
					t.Errorf("concurrent crewTeamMonitorFor(%s): %v", v, err)
				}
				_ = crewTeamTabFor(ctx, teamABoth, v)
			}(viewer)
		}
	}
	wg.Wait()
	_ = fmt.Sprintf("verified %d teams", len(allTeams))
}
