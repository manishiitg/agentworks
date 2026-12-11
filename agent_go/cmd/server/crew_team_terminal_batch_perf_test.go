package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

// #7065: preloadForTerminals + currentCrewTeamTerminalWithLookup must batch
// live OAuth (LiveFamiliesByIDs) and PAT (ActiveForUser) claims per owner
// instead of per terminal, avoid the second O(N_agents) scan in namedForClaims,
// preserve 100% parity with unbatched currentCrewTeamTerminalWithPair across
// allowed/revoked/cross-owner/duplicate-name cases, and reflect revocations
// and disabled accounts immediately on the very next request (zero auth cache).
func TestCrewTeamTerminalBatchClaimsParityAndInstantRevocation(t *testing.T) {
	logs := captureLogs(t)
	_ = newTriggerLinkEnv(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "team-terminal-batch-claims-fixture")

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"products":["work"]},
		{"id":"other","username":"other","can_create":true,"products":["work"]}
	]}`)

	ctx := context.Background()
	oauth, err := openMCPOAuthStore()
	if err != nil {
		t.Fatal(err)
	}
	defer oauth.Close()

	createOAuth := func(user string) (connID, familyID string) {
		t.Helper()
		device, verify, err := oauth.CreateCLIDevice(ctx, "messages:send", "messages:read", "crews:run")
		if err != nil {
			t.Fatal(err)
		}
		if err := oauth.DecideCLIDevice(ctx, verify, &UserClaims{UserID: user, Username: user}, true); err != nil {
			t.Fatal(err)
		}
		grant, _, _, err := oauth.PollCLIDevice(ctx, device, "https://example.com/api/external/v1")
		if err != nil {
			t.Fatal(err)
		}
		return "oauth-" + grant.FamilyID, grant.FamilyID
	}

	// 5 distinct live OAuth families + 1 revoked OAuth family for owner,
	// 1 live OAuth family for member, 1 live OAuth family for other (cross-owner).
	ownerOAuth1, ownerFam1 := createOAuth("owner")
	ownerOAuth2, _ := createOAuth("owner")
	ownerOAuth3, _ := createOAuth("owner")
	ownerOAuth4, _ := createOAuth("owner")
	ownerOAuth5, _ := createOAuth("owner")
	ownerOAuthRevoked, ownerFamRevoked := createOAuth("owner")
	if err := oauth.RevokeFamily(ctx, ownerFamRevoked, "owner"); err != nil {
		t.Fatal(err)
	}
	memberOAuth, _ := createOAuth("member")
	otherOAuth, _ := createOAuth("other")

	// 2 live PATs + 1 revoked PAT for owner (LocalPreset: true so multiple coexist).
	tokStore, err := openAccessTokens()
	if err != nil {
		t.Fatal(err)
	}
	defer tokStore.Close()
	now := time.Now().UTC()
	issuePAT := func(user, name string) string {
		t.Helper()
		tok, _, err := tokStore.Issue(ctx, accesstokens.Token{
			UserID:      user,
			Username:    user,
			Provider:    "simple",
			Name:        name,
			Scopes:      []string{"messages:send", "messages:read", "crews:run"},
			AllCrews:    true,
			ExpiresAt:   now.Add(24 * time.Hour),
			LocalPreset: true,
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		return tok.ID
	}
	ownerPAT1 := issuePAT("owner", "pat-one")
	ownerPAT2 := issuePAT("owner", "pat-two")
	ownerPATRevoked := issuePAT("owner", "pat-revoked")
	if err := tokStore.Revoke(ctx, ownerPATRevoked, "owner", now); err != nil {
		t.Fatal(err)
	}

	// Seed agent_messages store with 200 filler rows + test terminals (including a
	// duplicate-name row ahead of na-dup-target to verify first-match parity).
	agentMessageMu.Lock()
	store, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		store.Agents = append(store.Agents, namedMessageAgent{
			ID:     fmt.Sprintf("filler-%03d", i),
			UserID: "other",
			Name:   fmt.Sprintf("filler-%03d", i),
		})
	}
	addNamed := func(id, user, name, connID, session, attID string, allowConn bool) {
		var conns []string
		if allowConn {
			conns = []string{connID}
		}
		store.Agents = append(store.Agents, namedMessageAgent{
			ID:          id,
			UserID:      user,
			Name:        name,
			Connections: conns,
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
	// Earlier duplicate-name row sharing ("owner", "dup-name") and ownerOAuth5.
	addNamed("na-dup-first", "owner", "dup-name", ownerOAuth5, "sess-dup-first", "att-dup-first", true)
	addNamed("na-dup-target", "owner", "dup-name", ownerOAuth5, "sess-dup-target", "att-dup-target", true)

	addNamed("na-o1", "owner", "term-o1", ownerOAuth1, "sess-o1", "att-o1", true)
	addNamed("na-o2", "owner", "term-o2", ownerOAuth2, "sess-o2", "att-o2", true)
	addNamed("na-o3", "owner", "term-o3", ownerOAuth3, "sess-o3", "att-o3", true)
	addNamed("na-o4", "owner", "term-o4", ownerOAuth4, "sess-o4", "att-o4", true)
	addNamed("na-orev", "owner", "term-orev", ownerOAuthRevoked, "sess-orev", "att-orev", true)
	addNamed("na-p1", "owner", "term-p1", ownerPAT1, "sess-p1", "att-p1", true)
	addNamed("na-p2", "owner", "term-p2", ownerPAT2, "sess-p2", "att-p2", true)
	addNamed("na-prev", "owner", "term-prev", ownerPATRevoked, "sess-prev", "att-prev", true)
	addNamed("na-cross", "owner", "term-cross", otherOAuth, "sess-cross", "att-cross", true)
	addNamed("na-mem", "member", "term-mem", memberOAuth, "sess-mem", "att-mem", true)

	if err := saveAgentMessageStore(ctx, store); err != nil {
		agentMessageMu.Unlock()
		t.Fatal(err)
	}
	agentMessageMu.Unlock()

	project := "batch-claims-team"
	mkReg := func(suffix, owner, naID, sess, att string) crewTeamRegisteredAgent {
		id := crewTeamAgentIDPrefix + "22222222-2222-4222-8222-2222222222" + suffix
		return crewTeamRegisteredAgent{
			ID:      id,
			OwnerID: owner,
			Tab:     "terminal-" + suffix,
			ChatKey: sess,
			Name:    "Term " + suffix,
			Place:   "mac",
			Kind:    "terminal",
			InTeam:  true,
			Terminal: &crewTeamTerminal{
				NamedAgentID: naID,
				AttachmentID: att,
				Provider:     "claude",
			},
		}
	}
	regs := []crewTeamRegisteredAgent{
		mkReg("01", "owner", "na-o1", "sess-o1", "att-o1"),
		mkReg("02", "owner", "na-o2", "sess-o2", "att-o2"),
		mkReg("03", "owner", "na-o3", "sess-o3", "att-o3"),
		mkReg("04", "owner", "na-o4", "sess-o4", "att-o4"),
		mkReg("05", "owner", "na-orev", "sess-orev", "att-orev"),
		mkReg("06", "owner", "na-p1", "sess-p1", "att-p1"),
		mkReg("07", "owner", "na-p2", "sess-p2", "att-p2"),
		mkReg("08", "owner", "na-prev", "sess-prev", "att-prev"),
		mkReg("09", "owner", "na-cross", "sess-cross", "att-cross"),
		mkReg("10", "owner", "na-dup-target", "sess-dup-target", "att-dup-target"),
		mkReg("11", "member", "na-mem", "sess-mem", "att-mem"),
	}
	team := crewTeam{
		ProjectID: project,
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member"}},
		Agents:    map[string]crewTeamRegisteredAgent{},
	}
	for _, r := range regs {
		team.Agents[r.ID] = r
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}

	// 1. Parity across all 11 terminals (7 allowed, 4 refused: revoked OAuth,
	// revoked PAT, cross-owner OAuth, duplicate-name shadowed row).
	lookup := &crewTeamTerminalLookup{}
	lookup.preloadForTerminals(ctx, regs)
	allowedCount := 0
	for _, r := range regs {
		pairFor := func() (string, bool) { return crewMacPairForTeam(r.OwnerID, team) }
		wantNamed, wantErr := currentCrewTeamTerminalWithPair(ctx, team, r, pairFor)
		gotNamed, gotErr := currentCrewTeamTerminalWithLookup(ctx, team, r, pairFor, lookup)
		if (wantErr == nil) != (gotErr == nil) {
			t.Fatalf("terminal %s (%s) parity mismatch: gotErr=%v wantErr=%v", r.Terminal.NamedAgentID, r.OwnerID, gotErr, wantErr)
		}
		if wantErr == nil {
			allowedCount++
			if gotNamed.ID != wantNamed.ID || gotNamed.Name != wantNamed.Name || gotNamed.Attachment.ID != wantNamed.Attachment.ID {
				t.Fatalf("terminal %s result mismatch: got=%+v want=%+v", r.Terminal.NamedAgentID, gotNamed, wantNamed)
			}
		}
	}
	if allowedCount != 7 {
		t.Fatalf("expected 7 allowed terminals, got %d", allowedCount)
	}
	if lookup.storeReads != 1 {
		t.Fatalf("expected 1 snapshot read across 11 terminals, got %d", lookup.storeReads)
	}
	if lookup.oauthBatches != 2 {
		t.Fatalf("expected 2 OAuth batches (owner + member) across 8 OAuth terminals, got %d", lookup.oauthBatches)
	}
	if lookup.patBatches != 1 {
		t.Fatalf("expected 1 PAT batch (owner) across 3 PAT terminals, got %d", lookup.patBatches)
	}
	if lookup.claimsReads != 3 {
		t.Fatalf("expected 3 total claim batch reads (2 OAuth + 1 PAT) with 0 fallbacks, got %d", lookup.claimsReads)
	}

	// 2. teamAgentsByPersonWithDefault logs the batched read counts.
	_ = teamAgentsByPersonWithDefault(ctx, team, "owner", "default-key")
	wantLog := fmt.Sprintf("[CREW_TEAM] project=%s event=agents_build people=2 terminals=11 snapshot_agents=212 store_reads=1 claims_reads=3 oauth_batches=2 pat_batches=1", project)
	if !strings.Contains(logs.String(), wantLog) {
		t.Fatalf("expected agents_build log containing %q, got:\n%s", wantLog, logs.String())
	}

	// 3. Instant revocation (zero auth cache): revoke ownerOAuth1 and ownerPAT1;
	// the very next request with a fresh lookup must refuse both immediately.
	if err := oauth.RevokeFamily(ctx, ownerFam1, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := tokStore.Revoke(ctx, ownerPAT1, "owner", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	nextLookup := &crewTeamTerminalLookup{}
	nextLookup.preloadForTerminals(ctx, regs)
	pairFor := func(owner string) func() (string, bool) {
		return func() (string, bool) { return crewMacPairForTeam(owner, team) }
	}
	if _, err := currentCrewTeamTerminalWithLookup(ctx, team, regs[0], pairFor("owner"), nextLookup); err == nil {
		t.Fatalf("expected revoked OAuth terminal na-o1 to fail immediately on next request")
	}
	if _, err := currentCrewTeamTerminalWithLookup(ctx, team, regs[5], pairFor("owner"), nextLookup); err == nil {
		t.Fatalf("expected revoked PAT terminal na-p1 to fail immediately on next request")
	}
	if _, err := currentCrewTeamTerminalWithLookup(ctx, team, regs[1], pairFor("owner"), nextLookup); err != nil {
		t.Fatalf("expected still-live OAuth terminal na-o2 to succeed, got %v", err)
	}
	if _, err := currentCrewTeamTerminalWithLookup(ctx, team, regs[6], pairFor("owner"), nextLookup); err != nil {
		t.Fatalf("expected still-live PAT terminal na-p2 to succeed, got %v", err)
	}

	// 4. Instant account disable: disabling member must fail member's live OAuth
	// terminal immediately on the next request.
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"member","username":"member","can_create":true,"disabled":true,"products":["work"]},
		{"id":"other","username":"other","can_create":true,"products":["work"]}
	]}`)
	afterDisable := &crewTeamTerminalLookup{}
	afterDisable.preloadForTerminals(ctx, regs)
	if _, err := currentCrewTeamTerminalWithLookup(ctx, team, regs[10], pairFor("member"), afterDisable); err == nil {
		t.Fatalf("expected disabled member terminal na-mem to fail immediately on next request")
	}
}
