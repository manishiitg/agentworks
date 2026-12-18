package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestPersonalMCPMarkSeenBoundedAndStrictReadOnlyRefusal(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	f := newExternalToolsFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]},{"id":"other","username":"other","products":["work"]}]}`)

	for _, proj := range []string{"proj-p1", "proj-p2"} {
		if err := defaultProjectOwners().Register(projectOwnerRecord{
			Product:   "work",
			Folder:    proj + "-folder",
			OwnerID:   "owner",
			Shared:    true,
			ProjectID: proj,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := defaultProjectOwners().AddUser("work", proj+"-folder", "member"); err != nil {
			t.Fatal(err)
		}
		if err := writeCrewTeamAgentFixture(crewTeam{
			ProjectID: proj,
			Name:      proj,
			OwnerID:   "owner",
			On:        true,
			Folder:    crewTeamFolder{ID: "shared-" + proj, Folders: []string{"team"}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	capturedMS := time.Now().UTC().Add(-2 * time.Minute).UnixMilli()
	returnedMS := time.Now().UTC().Add(-5 * time.Minute).UnixMilli()
	// Server-issued receipt contains ONLY proj-p1 (simulating proj-p2 being on a skipped page).
	token := personalMCPStoreSeenReceipt("member", capturedMS, map[string]map[string]int64{
		"proj-p1": {"owner": returnedMS},
	})
	if token == "" {
		t.Fatal("expected non-empty seen_token")
	}

	// 1. Strict Read-only token: catch_up_mark_seen must NOT be listed in MCP tools/list,
	//    and direct call returns 403 read_only_connection with zero disk writes.
	readOnlyClaims := &UserClaims{
		UserID:   "member",
		Username: "member",
		AccessToken: &accesstokens.Token{
			ID:       "tok-ro",
			UserID:   "member",
			Scopes:   []string{"crews:read"},
			AllCrews: true,
		},
	}
	roSrv := serveExternalMCP(t, f.api, readOnlyClaims)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	roCli := dialExternalMCP(t, ctx, roSrv.URL+externalMCPPath)
	initializeExternalMCP(t, ctx, roCli)
	roTools := listExternalMCPTools(t, ctx, roCli)
	if _, listed := roTools[personalMCPMarkSeenTool]; listed {
		t.Fatalf("Strict Read-only token must not list %q", personalMCPMarkSeenTool)
	}
	if _, refusal := f.api.personalMCPMarkSeen(ctx, readOnlyClaims, token, nil); refusal == nil || refusal.status != http.StatusForbidden || refusal.code != "read_only_connection" {
		t.Fatalf("Strict Read-only mark_seen got %+v, want 403 read_only_connection", refusal)
	}
	p1Dir, _ := crewTeamDir("proj-p1")
	if _, err := os.Stat(teamCatchUpUserFilePath(p1Dir, "member")); !os.IsNotExist(err) {
		t.Fatalf("Strict Read-only refusal must not write seen file; stat err=%v", err)
	}

	// 2. Cross-viewer replay of seen_token is refused.
	otherClaims := &UserClaims{UserID: "other", Username: "other"}
	if _, refusal := f.api.personalMCPMarkSeen(ctx, otherClaims, token, nil); refusal == nil || refusal.code != "invalid_or_expired_seen_token" {
		t.Fatalf("cross-viewer replay got %+v, want invalid_or_expired_seen_token", refusal)
	}

	// 3. Write-capable (Read & Act) token marks ONLY returned proj-p1 (clamped <= capturedMS),
	//    leaving skipped proj-p2 completely untouched.
	writeClaims := &UserClaims{
		UserID:   "member",
		Username: "member",
		AccessToken: &accesstokens.Token{
			ID:       "tok-rw",
			UserID:   "member",
			Scopes:   []string{"crews:read", "crews:write"},
			AllCrews: true,
		},
	}
	reply, refusal := f.api.personalMCPMarkSeen(ctx, writeClaims, token, nil)
	if refusal != nil {
		t.Fatalf("Read & Act mark_seen failed: %+v", refusal)
	}
	if reply.UpdatedProjects != 1 || reply.UpdatedPeople != 1 || reply.CapturedUntilMS != capturedMS {
		t.Fatalf("unexpected mark_seen reply: %+v", reply)
	}
	p1State, err := readTeamCatchUpUserState(p1Dir, "member")
	if err != nil || p1State.Seen["owner"] != returnedMS {
		t.Fatalf("proj-p1 seen = %+v (err=%v), want owner=%d", p1State.Seen, err, returnedMS)
	}
	p2Dir, _ := crewTeamDir("proj-p2")
	if _, err := os.Stat(teamCatchUpUserFilePath(p2Dir, "member")); !os.IsNotExist(err) {
		t.Fatalf("skipped proj-p2 must stay untouched; stat err=%v", err)
	}
}

func TestPersonalMCPReadChatBoundedScrubbedAndLiveCursorRecheck(t *testing.T) {
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	f := newExternalToolsFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","username":"member","products":["work"]}]}`)

	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   "work",
		Folder:    "proj-rc-folder",
		OwnerID:   "owner",
		Shared:    true,
		ProjectID: "proj-rc",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", "proj-rc-folder", "member"); err != nil {
		t.Fatal(err)
	}

	readableID := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111111"
	privateID := crewTeamAgentIDPrefix + "22222222-2222-4222-8222-222222222222"
	seedTeam := func(readableInTeam bool) {
		t.Helper()
		if err := writeCrewTeamAgentFixture(crewTeam{
			ProjectID: "proj-rc",
			Name:      "Billing Platform",
			OwnerID:   "owner",
			On:        true,
			Folder:    crewTeamFolder{ID: "shared-rc", Folders: []string{"team"}},
			Agents: map[string]crewTeamRegisteredAgent{
				readableID: {
					ID:      readableID,
					OwnerID: "owner",
					Tab:     "tab-readable",
					Name:    "Invoice API",
					ChatKey: "chat-readable",
					InTeam:  readableInTeam,
				},
				privateID: {
					ID:      privateID,
					OwnerID: "owner",
					Tab:     "tab-private",
					Name:    "Private Notes",
					ChatKey: "chat-private",
					InTeam:  false,
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedTeam(true)

	// Seed 45 turns on readableID, with a secret token embedded in turn 45 to prove secret scrubbing.
	dir, err := crewOfflineWritableDirectory("proj-rc", readableID)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	base := time.Now().UTC().Add(-2 * time.Hour)
	secretToken := "ghp" + "_" + strings.Repeat("a1b2c3", 6)
	for i := 1; i <= 45; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		askText := fmt.Sprintf("Turn %d question", i)
		replyText := fmt.Sprintf("Turn %d answer", i)
		if i == 45 {
			askText = "Check token " + secretToken
		}
		buf.Write(formatOfflineAppTurnRow(t, at, llmtypes.ChatMessageTypeHuman, askText))
		buf.Write(formatOfflineAppTurnRow(t, at.Add(10*time.Second), llmtypes.ChatMessageTypeAI, replyText))
	}
	writeOfflineAppJournalChunks(t, dir, crewOfflineBinding{Provider: "agentworks", Session: "sess-rc", Attachment: "conversation-att-rc"}, [][]byte{buf.Bytes()})

	member := &UserClaims{
		UserID:   "member",
		Username: "member",
		AccessToken: &accesstokens.Token{
			ID:       "tok-member-ro",
			UserID:   "member",
			Scopes:   []string{"crews:read"},
			AllCrews: true,
		},
	}
	ctx := context.Background()

	// 1. Bulk requests refused.
	for _, bad := range []string{"all", "proj-rc:" + readableID + ",proj-rc:" + privateID} {
		if _, ref := f.api.personalMCPReadChat(ctx, member, bad, "", "", 30); ref == nil || ref.code != "single_chat_only" {
			t.Fatalf("read_chat(%q) got %+v, want single_chat_only", bad, ref)
		}
	}

	// 2. Private chat strictly refused (403 private_or_revoked).
	if _, ref := f.api.personalMCPReadChat(ctx, member, "proj-rc:"+privateID, "", "", 30); ref == nil || ref.status != http.StatusForbidden || ref.code != "private_or_revoked" {
		t.Fatalf("read_chat on private chat got %+v, want 403 private_or_revoked", ref)
	}

	// 3. Readable chat with limit=100 is clamped strictly to 30 turns, scrubbed, and framed as untrusted evidence.
	page1, ref := f.api.personalMCPReadChat(ctx, member, "proj-rc:"+readableID, "", "", 100)
	if ref != nil {
		t.Fatalf("read_chat page 1 failed: %+v", ref)
	}
	if page1.TotalTurns != 45 || page1.ReturnedTurns != 30 || len(page1.Turns) != 30 || page1.NextCursor == "" {
		t.Fatalf("unexpected page 1 paging: total=%d returned=%d cursor=%q", page1.TotalTurns, page1.ReturnedTurns, page1.NextCursor)
	}
	if page1.UntrustedDataNotice == "" || !strings.Contains(strings.ToLower(page1.UntrustedDataNotice), "untrusted") {
		t.Fatalf("missing untrusted data framing: %q", page1.UntrustedDataNotice)
	}
	lastTurn := page1.Turns[len(page1.Turns)-1]
	if strings.Contains(lastTurn.Asked, secretToken) {
		t.Fatalf("secret token was NOT scrubbed in read_chat output: %q", lastTurn.Asked)
	}

	// 4. Cursor page 2 succeeds while still readable (returns remaining 15 turns, next_cursor empty).
	page2, ref := f.api.personalMCPReadChat(ctx, member, "proj-rc:"+readableID, "", page1.NextCursor, 30)
	if ref != nil {
		t.Fatalf("read_chat page 2 failed: %+v", ref)
	}
	if page2.ReturnedTurns != 15 || len(page2.Turns) != 15 || page2.NextCursor != "" {
		t.Fatalf("unexpected page 2 paging: returned=%d cursor=%q", page2.ReturnedTurns, page2.NextCursor)
	}

	// 5. Live admission recheck on cursor page: owner flips chat to Private -> cursor replay IMMEDIATELY returns 403 private_or_revoked!
	seedTeam(false)
	if _, ref := f.api.personalMCPReadChat(ctx, member, "proj-rc:"+readableID, "", page1.NextCursor, 30); ref == nil || ref.status != http.StatusForbidden || ref.code != "private_or_revoked" {
		t.Fatalf("cursor replay after chat switched to Private got %+v, want 403 private_or_revoked", ref)
	}
}
