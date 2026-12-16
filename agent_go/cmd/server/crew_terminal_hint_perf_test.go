package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #7140: Verify that:
//  1. crewTeamAdmittedTeam and crewTeamMessageInstructions eliminate the duplicate
//     back-to-back terminalCrewForNamed call (1 scan on legacy hint_miss, 0 scans on hint_hit).
//  2. TeamProjectID on agentMessageEndpoint is strictly a locator hint (never authority):
//     stale, forged, non-terminal, path-traversal, and corrupt hints can never admit anyone,
//     and member removal revokes access on the very next call.
//  3. withTerminalCrewScanScope deduplicates conversation contact checks and shares at most
//     one full membership scan across all pending messages in a single wake/mailbox pass.
func TestCrewTeamTerminalHintAdmissionAndWakeDedup(t *testing.T) {
	logs := captureLogs(t)
	_ = newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "team-terminal-hint-fixture")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]},
		{"id":"outsider","username":"outsider","can_create":true,"products":["work"]}
	]}`)

	ctx := context.Background()
	oauth, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer oauth.Close()

	device, verify, err := oauth.CreateCLIDevice(ctx, "messages:send", "messages:read", "crews:run")
	if err != nil {
		t.Fatal(err)
	}
	if err := oauth.DecideCLIDevice(ctx, verify, &UserClaims{UserID: "owner", Username: "owner"}, true); err != nil {
		t.Fatal(err)
	}
	grant, _, _, err := oauth.PollCLIDevice(ctx, device, "https://example.com/api/external/v1")
	if err != nil {
		t.Fatal(err)
	}
	connID := "oauth-" + grant.FamilyID
	now := time.Now().UTC()

	// Seed the attached terminal named agent.
	agentMessageMu.Lock()
	store, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	store.Agents = append(store.Agents, namedMessageAgent{
		ID:          "na-term-1",
		UserID:      "owner",
		Name:        "term-one",
		Connections: []string{connID},
		Attachment: &namedAgentAttachment{
			ID:               "att-1",
			DeliveryContract: 2,
			ConnectionID:     connID,
			SessionID:        "sess-1",
			Provider:         "claude",
			Activity:         "idle",
			ActivityAt:       now,
		},
	})
	if err := saveAgentMessageStore(ctx, store); err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	agentMessageMu.Unlock()

	// Seed 12 unrelated filler Teams + team-a (holds na-term-1, admits member)
	// + team-forged (admits outsider, contains a non-terminal decoy row with Terminal set)
	// + team-b (used later when na-term-1 moves).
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
		// Online membership comes from the project roster. Replace it with
		// the fixture on each write so revocation is real, not just a UI edit.
		root := "Crew/" + project
		stopCrewUsersForTest(t, root)
		for _, p := range team.People {
			if p.UserID != team.OwnerID && !p.Invited {
				shareCrewUsersForTest(t, root, p.UserID)
			}
		}
		dir, err := crewTeamDir(project)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeCrewTeamFileAtomic(dir, team); err != nil {
			t.Fatal(err)
		}
	}

	for i := 0; i < 12; i++ {
		pid := fmt.Sprintf("filler-team-%02d", i)
		writeTeam(pid, crewTeam{
			RegistryVersion: 1,
			ProjectID:       pid,
			Name:            pid,
			OwnerID:         "owner",
			On:              true,
			People:          []crewTeamPerson{{UserID: "owner"}},
		})
	}

	teamAgentID := crewTeamAgentIDPrefix + "11111111-2222-4333-8444-555555555555"
	teamA := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-a",
		Name:            "Team A",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "owner"}, {UserID: "member"}},
		Agents: map[string]crewTeamRegisteredAgent{
			teamAgentID: {
				ID:      teamAgentID,
				OwnerID: "owner",
				Tab:     "terminal-1",
				ChatKey: "sess-1",
				Name:    "Term One",
				Place:   "mac",
				Kind:    "terminal",
				InTeam:  true,
				Rule:    crewTeamAgentRule{WhenOthersAsk: "Answer briefly"},
				Terminal: &crewTeamTerminal{
					NamedAgentID: "na-term-1",
					AttachmentID: "att-1",
					Provider:     "claude",
				},
			},
		},
	}
	writeTeam("team-a", teamA)

	// team-forged admits outsider and contains a decoy row whose Kind is NOT "terminal".
	writeTeam("team-forged", crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-forged",
		Name:            "Team Forged",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "owner"}, {UserID: "outsider"}},
		Agents: map[string]crewTeamRegisteredAgent{
			teamAgentID: {
				ID:      teamAgentID,
				OwnerID: "owner",
				Tab:     "app-decoy",
				ChatKey: "sess-1",
				Name:    "Decoy",
				Place:   "mac",
				Kind:    "app", // NOT terminal — must never match!
				InTeam:  true,
				Terminal: &crewTeamTerminal{
					NamedAgentID: "na-term-1",
					AttachmentID: "att-1",
					Provider:     "claude",
				},
			},
		},
	})

	hintedEP := agentMessageEndpoint{
		TeamAgentID:   teamAgentID,
		TeamProjectID: "team-a",
		NamedAgentID:  "na-term-1",
		UserID:        "owner",
		Kind:          triggerCallerUser,
		ID:            "owner",
		External:      true,
	}
	legacyEP := hintedEP
	legacyEP.TeamProjectID = ""

	// 0. Endpoint equality: TeamProjectID is a locator hint, not part of endpoint identity.
	if !sameAgentMessageEndpoint(hintedEP, legacyEP) {
		t.Fatal("sameAgentMessageEndpoint must ignore TeamProjectID locator hint")
	}

	// 1. Hinted admission: after the one-time post-write duplicate check, steady-state
	//    crewTeamAdmittedTeam and crewTeamMessageInstructions run 0 full directory scans.
	gotTeam, err := crewTeamAdmittedTeam(ctx, "member", hintedEP)
	if err != nil {
		t.Fatalf("crewTeamAdmittedTeam(hinted warm): %v", err)
	}
	if gotTeam.ProjectID != "team-a" {
		t.Fatalf("got project %q, want team-a", gotTeam.ProjectID)
	}
	before := terminalCrewFullScans.Load()
	gotTeam, err = crewTeamAdmittedTeam(ctx, "member", hintedEP)
	if err != nil {
		t.Fatalf("crewTeamAdmittedTeam(hinted steady): %v", err)
	}
	if gotTeam.ProjectID != "team-a" {
		t.Fatalf("got project %q, want team-a", gotTeam.ProjectID)
	}
	if delta := terminalCrewFullScans.Load() - before; delta != 0 {
		t.Fatalf("steady hinted crewTeamAdmittedTeam ran %d full scans, want 0", delta)
	}
	if !strings.Contains(logs.String(), "[TEAM_TERMINAL_ADMIT] event=lookup named=na-term-1 team=team-a scans=0 reason=hint_hit") {
		t.Fatalf("expected hint_hit log line, got:\n%s", logs.String())
	}

	convHinted := agentConversation{
		ID: "inbox-hinted",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "member", Kind: triggerCallerUser, ID: "member", External: true},
			hintedEP,
		},
	}
	before = terminalCrewFullScans.Load()
	note := crewTeamMessageInstructions(ctx, convHinted, agentMessage{From: 0})
	if !strings.Contains(note, "Answer briefly") {
		t.Fatalf("crewTeamMessageInstructions = %q, want rule text", note)
	}
	if delta := terminalCrewFullScans.Load() - before; delta != 0 {
		t.Fatalf("hinted crewTeamMessageInstructions ran %d full scans, want 0", delta)
	}

	// 2. Legacy endpoint (no TeamProjectID): exactly 1 full scan (no duplicate 2nd scan!), logs reason=hint_miss.
	logOffset := len(logs.String())
	before = terminalCrewFullScans.Load()
	gotTeam, err = crewTeamAdmittedTeam(ctx, "member", legacyEP)
	if err != nil {
		t.Fatalf("crewTeamAdmittedTeam(legacy): %v", err)
	}
	if gotTeam.ProjectID != "team-a" {
		t.Fatalf("legacy got project %q, want team-a", gotTeam.ProjectID)
	}
	if delta := terminalCrewFullScans.Load() - before; delta != 1 {
		t.Fatalf("legacy crewTeamAdmittedTeam ran %d full scans, want 1 (no duplicate call)", delta)
	}
	if !strings.Contains(logs.String()[logOffset:], "scans=1 reason=hint_miss") {
		t.Fatalf("expected hint_miss log line, got:\n%s", logs.String()[logOffset:])
	}

	convLegacy := agentConversation{
		ID: "inbox-legacy",
		Endpoints: [2]agentMessageEndpoint{
			{UserID: "member", Kind: triggerCallerUser, ID: "member", External: true},
			legacyEP,
		},
	}
	before = terminalCrewFullScans.Load()
	note = crewTeamMessageInstructions(ctx, convLegacy, agentMessage{From: 0})
	if !strings.Contains(note, "Answer briefly") {
		t.Fatalf("legacy crewTeamMessageInstructions = %q, want rule text", note)
	}
	if delta := terminalCrewFullScans.Load() - before; delta != 1 {
		t.Fatalf("legacy crewTeamMessageInstructions ran %d full scans, want 1 (no duplicate call)", delta)
	}

	// 3. Forged hints cannot admit outsider:
	//    (a) forged hint pointing to team-forged (non-terminal decoy row where outsider is a member)
	//    (b) forged path-traversal hint "../team-forged"
	//    (c) forged hint pointing to a nonexistent team
	for _, forgedHint := range []string{"team-forged", "../team-forged", "does-not-exist"} {
		forgedEP := hintedEP
		forgedEP.TeamProjectID = forgedHint
		if _, err := crewTeamAdmittedTeam(ctx, "outsider", forgedEP); err == nil {
			t.Fatalf("forged hint %q unexpectedly admitted outsider", forgedHint)
		}
	}

	//    (d) forged hint pointing to a corrupt team.json must fail closed immediately (even for member).
	corruptDir, err := crewTeamDir("team-corrupt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(corruptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptDir, "team.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptEP := hintedEP
	corruptEP.TeamProjectID = "team-corrupt"
	if _, err := crewTeamAdmittedTeam(ctx, "member", corruptEP); err == nil {
		t.Fatal("corrupt hint team.json must fail closed")
	}
	if err := os.RemoveAll(corruptDir); err != nil {
		t.Fatal(err)
	}

	//    (e) forged hint pointing to a Team with a Kind=="terminal" row whose TeamAgentID/OwnerID do not match
	//        must still be refused (binding_changed) — hint never bypasses row ID/owner/audience checks.
	writeTeam("team-wrong-row", crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-wrong-row",
		Name:            "Team Wrong Row",
		OwnerID:         "outsider",
		On:              true,
		People:          []crewTeamPerson{{UserID: "outsider"}},
		Agents: map[string]crewTeamRegisteredAgent{
			crewTeamAgentIDPrefix + "99999999-2222-4333-8444-555555555555": {
				ID:      crewTeamAgentIDPrefix + "99999999-2222-4333-8444-555555555555",
				OwnerID: "outsider",
				Tab:     "terminal-wrong",
				ChatKey: "sess-1",
				Name:    "Wrong Owner",
				Place:   "mac",
				Kind:    "terminal",
				InTeam:  true,
				Terminal: &crewTeamTerminal{
					NamedAgentID: "na-term-1",
					AttachmentID: "att-1",
					Provider:     "claude",
				},
			},
		},
	})
	wrongRowEP := hintedEP
	wrongRowEP.TeamProjectID = "team-wrong-row"
	if _, err := crewTeamAdmittedTeam(ctx, "outsider", wrongRowEP); err == nil {
		t.Fatal("forged hint pointing to wrong TeamAgentID/OwnerID terminal row must be refused")
	}
	if wrongDir, err := crewTeamDir("team-wrong-row"); err == nil {
		_ = os.RemoveAll(wrongDir)
	}

	//    (f) duplicate membership parity: same named terminal in TWO Teams, with a hint pointing at one,
	//        must return the exact same refusal as the full scan and log reason=duplicate_membership.
	dupTeamAgentID := crewTeamAgentIDPrefix + "88888888-2222-4333-8444-555555555555"
	writeTeam("team-dup", crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-dup",
		Name:            "Team Dup",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "owner"}, {UserID: "member"}},
		Agents: map[string]crewTeamRegisteredAgent{
			dupTeamAgentID: {
				ID:      dupTeamAgentID,
				OwnerID: "owner",
				Tab:     "terminal-dup",
				ChatKey: "sess-1",
				Name:    "Term Dup",
				Place:   "mac",
				Kind:    "terminal",
				InTeam:  true,
				Terminal: &crewTeamTerminal{
					NamedAgentID: "na-term-1",
					AttachmentID: "att-1",
					Provider:     "claude",
				},
			},
		},
	})
	logOffset = len(logs.String())
	_, hintedDupErr := crewTeamAdmittedTeam(ctx, "member", hintedEP)
	_, scanDupErr := crewTeamAdmittedTeam(ctx, "member", legacyEP)
	if !errors.Is(hintedDupErr, errTerminalDuplicateMembership) {
		t.Fatalf("hinted duplicate membership err = %v, want errTerminalDuplicateMembership", hintedDupErr)
	}
	if !errors.Is(scanDupErr, errTerminalDuplicateMembership) {
		t.Fatalf("scan duplicate membership err = %v, want errTerminalDuplicateMembership", scanDupErr)
	}
	if hintedDupErr.Error() != scanDupErr.Error() {
		t.Fatalf("hinted err %q != scan err %q", hintedDupErr.Error(), scanDupErr.Error())
	}
	if !strings.Contains(logs.String()[logOffset:], "reason=duplicate_membership") {
		t.Fatalf("expected reason=duplicate_membership in logs, got:\n%s", logs.String()[logOffset:])
	}
	// Clean up team-dup and confirm steady-state hinted admission recovers cleanly with 0 scans.
	if dupDir, err := crewTeamDir("team-dup"); err == nil {
		_ = os.RemoveAll(dupDir)
		evictCrewTeamParsed(filepath.Join(dupDir, "team.json"))
	}
	if _, err := crewTeamAdmittedTeam(ctx, "member", hintedEP); err != nil {
		t.Fatalf("crewTeamAdmittedTeam after removing duplicate: %v", err)
	}

	// 4. Wake-pass scan scope deduplicates conversation contact checks and caps legacy full scans at 1.
	scanCtx, scanScope := withTerminalCrewScanScope(ctx)
	before = terminalCrewFullScans.Load()
	for i := 0; i < 10; i++ {
		if err := recheckAgentConversationContact(scanCtx, convLegacy); err != nil {
			t.Fatalf("wake scan legacy msg %d: %v", i, err)
		}
	}
	if delta := terminalCrewFullScans.Load() - before; delta != 1 {
		t.Fatalf("10 legacy messages in one scan ran %d full scans, want 1", delta)
	}
	admissions, scans, hintHits, hintMisses, hintStale, contactDeduped := scanScope.stats()
	if admissions != 1 || scans != 1 || hintHits != 0 || hintMisses != 1 || hintStale != 0 || contactDeduped != 9 {
		t.Fatalf("legacy scanScope.stats = (admissions=%d scans=%d hits=%d misses=%d stale=%d deduped=%d), want (1,1,0,1,0,9)",
			admissions, scans, hintHits, hintMisses, hintStale, contactDeduped)
	}

	scanCtx2, scanScope2 := withTerminalCrewScanScope(ctx)
	before = terminalCrewFullScans.Load()
	for i := 0; i < 10; i++ {
		if err := recheckAgentConversationContact(scanCtx2, convHinted); err != nil {
			t.Fatalf("wake scan hinted msg %d: %v", i, err)
		}
	}
	if delta := terminalCrewFullScans.Load() - before; delta != 0 {
		t.Fatalf("10 hinted messages in one scan ran %d full scans, want 0", delta)
	}
	admissions, scans, hintHits, hintMisses, hintStale, contactDeduped = scanScope2.stats()
	if admissions != 1 || scans != 0 || hintHits != 1 || hintMisses != 0 || hintStale != 0 || contactDeduped != 9 {
		t.Fatalf("hinted scanScope.stats = (admissions=%d scans=%d hits=%d misses=%d stale=%d deduped=%d), want (1,0,1,0,0,9)",
			admissions, scans, hintHits, hintMisses, hintStale, contactDeduped)
	}

	// 5. Instant revocation: removing member from team-a refuses hinted endpoint on the very next call.
	teamARevoked := teamA
	teamARevoked.People = []crewTeamPerson{{UserID: "owner"}}
	writeTeam("team-a", teamARevoked)
	if _, err := crewTeamAdmittedTeam(ctx, "member", hintedEP); err == nil {
		t.Fatal("removed member was still admitted via hinted endpoint")
	}

	// Restore member, then test stale hints:
	// (a) terminal moves from team-a to team-b with a new TeamAgentID -> stale hint refuses (binding_changed).
	teamANoTerm := teamA
	teamANoTerm.Agents = map[string]crewTeamRegisteredAgent{}
	writeTeam("team-a", teamANoTerm)

	newTeamAgentID := crewTeamAgentIDPrefix + "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	writeTeam("team-b", crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-b",
		Name:            "Team B",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "owner"}, {UserID: "member"}},
		Agents: map[string]crewTeamRegisteredAgent{
			newTeamAgentID: {
				ID:      newTeamAgentID,
				OwnerID: "owner",
				Tab:     "terminal-2",
				ChatKey: "sess-1",
				Name:    "Term One",
				Place:   "mac",
				Kind:    "terminal",
				InTeam:  true,
				Terminal: &crewTeamTerminal{
					NamedAgentID: "na-term-1",
					AttachmentID: "att-1",
					Provider:     "claude",
				},
			},
		},
	})
	logOffset = len(logs.String())
	if _, err := crewTeamAdmittedTeam(ctx, "member", hintedEP); err == nil {
		t.Fatal("stale hint after terminal moved to team-b must be refused (binding_changed)")
	}
	if !strings.Contains(logs.String()[logOffset:], "reason=hint_stale") {
		t.Fatalf("expected hint_stale log line, got:\n%s", logs.String()[logOffset:])
	}

	// (b) terminal leaves team-b completely -> stale hint refuses (binding_changed).
	writeTeam("team-b", crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-b",
		Name:            "Team B",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "owner"}, {UserID: "member"}},
	})
	if _, err := crewTeamAdmittedTeam(ctx, "member", hintedEP); err == nil {
		t.Fatal("stale hint after terminal left all Teams must be refused")
	}
}

// #7140 follow-up: Verify that legacy conversations in mailbox.sqlite with
// TeamProjectID == "" converge to TeamProjectID = "team-a" on send/reuse/reply,
// persist the hint to SQLite, subsequently hit reason=hint_hit with scans=0,
// and stop flapping scans=1/scans=0 on scope-deduped polls.
func TestCrewTeamTerminalHintPersistedOnSendReuseAndReply(t *testing.T) {
	logs := captureLogs(t)
	env := newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "team-terminal-hint-persist-fixture")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]}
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
	ownerConn := issueOAuth("owner")
	memberConn := issueOAuth("member")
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
	}

	teamAgentID := crewTeamAgentIDPrefix + "22222222-3333-4444-8555-666666666666"
	writeTeam("team-a", crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-a",
		Name:            "Team A",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "owner"}, {UserID: "member"}},
		Agents: map[string]crewTeamRegisteredAgent{
			teamAgentID: {
				ID:      teamAgentID,
				OwnerID: "owner",
				Tab:     "terminal-1",
				ChatKey: "sess-1",
				Name:    "Term One",
				Place:   "mac",
				Kind:    "terminal",
				InTeam:  true,
				Terminal: &crewTeamTerminal{
					NamedAgentID: "na-term-1",
					AttachmentID: "att-1",
					Provider:     "claude",
				},
			},
		},
	})

	// Seed a legacy conversation (exact pre-#7144 shape: TeamAgentID set, TeamProjectID empty).
	legacyConv := agentConversation{
		ID:   "inbox-legacy-term",
		Next: 1,
		Endpoints: [2]agentMessageEndpoint{
			{
				UserID:       "member",
				Kind:         triggerCallerUser,
				ID:           "member",
				External:     true,
				NamedAgentID: "na-member-1",
				Label:        "member-cli",
			},
			{
				UserID:       "owner",
				Kind:         triggerCallerUser,
				ID:           "owner",
				External:     true,
				NamedAgentID: "na-term-1",
				TeamAgentID:  teamAgentID,
				// TeamProjectID intentionally empty (legacy pre-#7144 row).
				Label: "Term One",
			},
		},
	}

	agentMessageMu.Lock()
	store := agentMessageStore{
		Agents: []namedMessageAgent{
			{
				ID: "na-term-1", UserID: "owner", Name: "term-one", Connections: []string{ownerConn},
				Attachment: &namedAgentAttachment{ID: "att-1", DeliveryContract: 2, ConnectionID: ownerConn, SessionID: "sess-1", Provider: "claude", Activity: "idle", ActivityAt: now},
			},
			{
				ID: "na-member-1", UserID: "member", Name: "member-cli", Connections: []string{memberConn},
				Attachment: &namedAgentAttachment{ID: "att-m1", DeliveryContract: 2, ConnectionID: memberConn, SessionID: "sess-m1", Provider: "claude", Activity: "idle", ActivityAt: now},
			},
		},
		Conversations: []agentConversation{legacyConv},
	}
	if err := saveAgentMessageStore(ctx, store); err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	agentMessageMu.Unlock()

	t.Cleanup(func() {
		logOnChangeLast.Delete("team_reach|terminal_lookup|member|na-term-1")
	})

	// 1. Before any send/reply: two lookups in one scan scope must NOT flap scans=1/scans=0 in logs.
	logOnChangeLast.Delete("team_reach|terminal_lookup|member|na-term-1")
	logOffset := len(logs.String())
	pollCtx, pollScope := withTerminalCrewScanScope(ctx)
	if err := recheckAgentConversationContact(pollCtx, legacyConv); err != nil {
		t.Fatalf("legacy poll 1: %v", err)
	}
	// Second admission in same scope (simulating externalAuthorizeConversationPeer right after recheck):
	if _, err := crewTeamConversationAdmission(pollCtx, legacyConv); err != nil {
		t.Fatalf("legacy poll 2: %v", err)
	}
	if _, scans, hits, misses, _, _ := pollScope.stats(); scans != 1 || hits != 0 || misses != 2 {
		t.Fatalf("legacy poll scope stats = (scans=%d hits=%d misses=%d), want (1,0,2)", scans, hits, misses)
	}
	pollLogs := logs.String()[logOffset:]
	if strings.Contains(pollLogs, "scans=0 reason=hint_miss") {
		t.Fatalf("scope-deduped hint_miss repeat flapped scans=0 into log:\n%s", pollLogs)
	}

	// 2. Real reply into the legacy inbox via sendAgentMessage: must stamp and persist TeamProjectID="team-a".
	memberClaims, err := agentMessageConnectionClaims(ctx, memberConn)
	if err != nil {
		t.Fatalf("member claims: %v", err)
	}
	sendCtx := context.WithValue(ctx, UserContextKey, memberClaims)
	caller := triggerLinkCaller{
		Stamp:        triggerCaller{Type: triggerCallerUser, ID: "member"},
		NamedAgentID: "na-member-1",
		Label:        "member-cli",
	}
	if _, err := env.api.sendAgentMessage(sendCtx, "member", caller, triggerTarget{}, "ping on legacy thread", "inbox-legacy-term", ""); err != nil {
		t.Fatalf("sendAgentMessage reply on legacy inbox: %v", err)
	}

	// Reload from mailbox.sqlite (readAgentMessageSnapshot) and verify TeamProjectID persisted.
	snap, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Conversations) != 1 || snap.Conversations[0].Endpoints[1].TeamProjectID != "team-a" {
		t.Fatalf("persisted Endpoints[1].TeamProjectID = %q, want team-a", snap.Conversations[0].Endpoints[1].TeamProjectID)
	}

	// 3. Subsequent wake/read admission on the persisted conversation MUST hit reason=hint_hit!
	// The first hinted call in a fresh stateRoot may perform 1 scan to initialize the deny-only
	// terminalCrewDupWatch; steady subsequent wake passes MUST do scans=0 with reason=hint_hit.
	warmCtx, warmScope := withTerminalCrewScanScope(ctx)
	if err := recheckAgentConversationContact(warmCtx, snap.Conversations[0]); err != nil {
		t.Fatalf("post-reply wake admission (warm): %v", err)
	}
	if admissions, _, hits, misses, stale, _ := warmScope.stats(); admissions != 1 || hits != 1 || misses != 0 || stale != 0 {
		t.Fatalf("post-reply warm wake stats = (adm=%d hits=%d misses=%d stale=%d), want (1,1,0,0)", admissions, hits, misses, stale)
	}
	logOnChangeLast.Delete("team_reach|terminal_lookup|member|na-term-1")
	logOffset = len(logs.String())
	wakeCtx, wakeScope := withTerminalCrewScanScope(ctx)
	if err := recheckAgentConversationContact(wakeCtx, snap.Conversations[0]); err != nil {
		t.Fatalf("post-reply wake admission (steady): %v", err)
	}
	if admissions, scans, hits, misses, stale, _ := wakeScope.stats(); admissions != 1 || scans != 0 || hits != 1 || misses != 0 || stale != 0 {
		t.Fatalf("post-reply steady wake stats = (adm=%d scans=%d hits=%d misses=%d stale=%d), want (1,0,1,0,0)", admissions, scans, hits, misses, stale)
	}
	if !strings.Contains(logs.String()[logOffset:], "[TEAM_TERMINAL_ADMIT] event=lookup named=na-term-1 team=team-a scans=0 reason=hint_hit") {
		t.Fatalf("expected hint_hit log line after sendAgentMessage reply, got:\n%s", logs.String()[logOffset:])
	}

	// 4. Reuse path (inboxID == "" from a Crew sender to a legacy conversation with empty TeamProjectID)
	// must also stamp TeamProjectID onto Endpoints[1-side] and persist it.
	crewCaller := triggerLinkCaller{
		Stamp: triggerCaller{Type: triggerCallerCrew, ID: "team-a", ProfileID: crewProfileID},
		Label: "Helper",
		Chat:  &codeChat{SessionID: "sess-crew-1", Key: "team-a:chat:helper"},
	}
	legacyCrewConv := agentConversation{
		ID:   "inbox-legacy-crew",
		Next: 1,
		Endpoints: [2]agentMessageEndpoint{
			callerMessageEndpoint("member", crewCaller),
			{
				UserID:       "owner",
				Kind:         triggerCallerUser,
				ID:           "owner",
				External:     true,
				NamedAgentID: "na-term-1",
				TeamAgentID:  teamAgentID,
				Label:        "Term One",
			},
		},
	}
	agentMessageMu.Lock()
	s2, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	s2.Conversations = append(s2.Conversations, legacyCrewConv)
	if err := saveAgentMessageStore(ctx, s2); err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	agentMessageMu.Unlock()

	destTarget := triggerTarget{
		TeamAgentID:      teamAgentID,
		TeamProjectID:    "team-a",
		NamedAgentID:     "na-term-1",
		ShareOwnerUserID: "owner",
		Kind:             triggerCallerUser,
		Label:            "Term One",
	}
	crewCtx := context.WithValue(ctx, UserContextKey, &UserClaims{UserID: "member", Username: "member"})
	if _, err := env.api.sendAgentMessage(crewCtx, "member", crewCaller, destTarget, "hello from crew", "", ""); err != nil {
		t.Fatalf("sendAgentMessage crew reuse: %v", err)
	}
	snap, err = readAgentMessageSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var foundCrew *agentConversation
	for i := range snap.Conversations {
		if snap.Conversations[i].ID == "inbox-legacy-crew" {
			foundCrew = &snap.Conversations[i]
			break
		}
	}
	if foundCrew == nil || foundCrew.Endpoints[1].TeamProjectID != "team-a" {
		t.Fatalf("crew reuse did not persist TeamProjectID=team-a: %+v", foundCrew)
	}
	reuseCtx, reuseScope := withTerminalCrewScanScope(ctx)
	if err := recheckAgentConversationContact(reuseCtx, *foundCrew); err != nil {
		t.Fatalf("post-reuse admission: %v", err)
	}
	if _, scans, hits, misses, _, _ := reuseScope.stats(); scans != 0 || hits != 1 || misses != 0 {
		t.Fatalf("post-reuse stats = (scans=%d hits=%d misses=%d), want (0,1,0)", scans, hits, misses)
	}
}
