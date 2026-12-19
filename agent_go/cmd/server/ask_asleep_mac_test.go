package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestTryAsleepMacCopyAnswer(t *testing.T) {
	_, _ = newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"u-priya","username":"priya","role":"member","products":["work"]},
		{"id":"u-charlie","username":"charlie","role":"member","products":["work"]}
	]}`)

	const project = "proj-asleep-mac-copy"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: "work", Folder: project, OwnerID: "owner", ProjectID: project, Users: []string{"u-priya", "u-charlie"},
	}); err != nil {
		t.Fatal(err)
	}

	const (
		idSharedSynced   = "team-agent-11111111-1111-4111-8111-111111111111"
		idSharedNoCopy   = "team-agent-22222222-2222-4222-8222-222222222222"
		idPrivateSynced  = "team-agent-33333333-3333-4333-8333-333333333333"
	)
	team := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       project,
		Name:            "Asleep Mac Team",
		OwnerID:         "owner",
		People:          []crewTeamPerson{{UserID: "u-priya"}, {UserID: "u-charlie"}},
		Agents: map[string]crewTeamRegisteredAgent{
			idSharedSynced: {
				ID: idSharedSynced, OwnerID: "owner", Name: "BillingMac", Tab: "tab-billing",
				ChatKey: project + codeChatSideMarker + "tab-billing", Place: "mac",
				InTeam: false, People: []string{"u-priya"}, Shared: true,
			},
			idSharedNoCopy: {
				ID: idSharedNoCopy, OwnerID: "owner", Name: "NoCopyMac", Tab: "tab-nocopy",
				ChatKey: project + codeChatSideMarker + "tab-nocopy", Place: "mac",
				InTeam: false, People: []string{"u-priya"}, Shared: true,
			},
			idPrivateSynced: {
				ID: idPrivateSynced, OwnerID: "owner", Name: "PrivateMac", Tab: "tab-private",
				ChatKey: project + codeChatSideMarker + "tab-private", Place: "mac",
				InTeam: false, People: []string{}, Shared: true,
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(project, crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "offline-mac-pair", PeerProjectID: "source-mac"}); err != nil {
		t.Fatal(err)
	}

	// Mark server started >2h ago so offline Mac agents are past crewTeamAwayGrace.
	started := crewServerStartedAt
	t.Cleanup(func() { crewServerStartedAt = started })
	crewServerStartedAt = time.Now().Add(-2 * time.Hour)

	savedAt := time.Now().UTC().Add(-2 * time.Hour)
	writeSynced := func(agentID string, b crewOfflineBinding, asked, reply string) {
		dir, err := crewOfflineWritableDirectory(project, agentID)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		line1, _ := json.Marshal(llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, asked))
		line2, _ := json.Marshal(llmtypes.TextPart(llmtypes.ChatMessageTypeAI, reply))
		buf.Write(line1)
		buf.WriteByte('\n')
		buf.Write(line2)
		buf.WriteByte('\n')
		raw := buf.Bytes()
		h, err := readCrewOfflineHistory(dir, b)
		if err != nil {
			t.Fatal(err)
		}
		delta, err := chunkReader(bytes.NewReader(raw), int64(len(raw)), false, func(id string, data []byte) error {
			return putChunk(filepath.Join(dir, "chunks"), id, data)
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := commitCrewOfflineDelta(project, agentID, dir, h, crewOfflineDelta{
			crewOfflineBinding: b, Offset: 0, PreviousTailHash: h.TailHash, Delta: delta, SourceSize: int64(len(raw)),
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, "history.json"), savedAt, savedAt); err != nil {
			t.Fatal(err)
		}
	}
	writeSynced(idSharedSynced, crewOfflineBinding{Provider: "agentworks", Session: "product-billing", Attachment: "conversation-billing"},
		"Did we finish the Stripe webhook retry fix?",
		"Yes, the Stripe webhook retry fix merged cleanly with backoff enabled.")
	writeSynced(idPrivateSynced, crewOfflineBinding{Provider: "agentworks", Session: "product-private", Attachment: "conversation-private"},
		"Private payroll notes",
		"Confidential payroll numbers.")

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	priyaCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "u-priya", Username: "priya"})
	sharedAddr := "agent:owner/" + idSharedSynced
	noCopyAddr := "agent:owner/" + idSharedNoCopy
	privateAddr := "agent:owner/" + idPrivateSynced

	// 1. Flag off (default): always returns ok=false.
	t.Setenv("AGENTWORKS_ASK_THREADS", "")
	if out, ok := tryAsleepMacCopyAnswer(priyaCtx, "u-priya", crewTeamOfflineChoiceNeeded{Address: sharedAddr, Since: savedAt, Readable: true}, "What happened with Stripe webhook retry?"); ok || out != nil {
		t.Fatalf("expected flag-off to skip copy answer, got ok=%t out=%v", ok, out)
	}

	// Enable flag for remaining checks.
	t.Setenv("AGENTWORKS_ASK_THREADS", "1")

	// 2. Shared synced Mac + matching topic question: answered from copy with exact age wording, no chat text in logs.
	logBuf.Reset()
	out, ok := tryAsleepMacCopyAnswer(priyaCtx, "u-priya", crewTeamOfflineChoiceNeeded{Address: sharedAddr, Since: savedAt, Readable: true}, "What happened with the Stripe webhook retry?")
	if !ok || out == nil {
		t.Fatalf("expected answered_from_copy, got ok=%t log:\n%s", ok, logBuf.String())
	}
	answer, _ := out["answer"].(string)
	if !strings.Contains(answer, "Their Mac is asleep. This is from the copy saved 2 hours ago.") {
		t.Fatalf("missing plain-words copy age banner in answer:\n%s", answer)
	}
	if !strings.Contains(answer, "Stripe webhook retry fix merged cleanly") {
		t.Fatalf("expected matched excerpt in answer:\n%s", answer)
	}
	if out["source"] != "saved_copy" || out["read_only"] != true || out["quoted_data_only"] != true {
		t.Fatalf("unexpected metadata: %+v", out)
	}
	if got := logBuf.String(); !strings.Contains(got, "[ASK_ASLEEP_MAC]") || !strings.Contains(got, "outcome=answered_from_copy") || !strings.Contains(got, "reason=topic_match") {
		t.Fatalf("expected [ASK_ASLEEP_MAC] answered_from_copy log, got:\n%s", got)
	} else if strings.Contains(got, "Stripe webhook retry") {
		t.Fatalf("chat text leaked into log:\n%s", got)
	}

	// 3. Status/recency question (no specific topic keywords): returns recent turns.
	logBuf.Reset()
	out, ok = tryAsleepMacCopyAnswer(priyaCtx, "u-priya", crewTeamOfflineChoiceNeeded{Address: sharedAddr, Since: savedAt, Readable: true}, "What did they work on today?")
	if !ok || out == nil {
		t.Fatalf("expected status question to answer from recent turns, log:\n%s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "outcome=answered_from_copy") || !strings.Contains(logBuf.String(), "reason=recent_status") {
		t.Fatalf("expected recent_status log, got:\n%s", logBuf.String())
	}

	// 4. Copy does not cover the question -> falls back to waiting.
	logBuf.Reset()
	if out, ok := tryAsleepMacCopyAnswer(priyaCtx, "u-priya", crewTeamOfflineChoiceNeeded{Address: sharedAddr, Since: savedAt, Readable: true}, "What is the Kubernetes ingress timeout?"); ok || out != nil {
		t.Fatalf("expected unrelated topic to fall back to waiting, got ok=%t out=%v", ok, out)
	}
	if !strings.Contains(logBuf.String(), "outcome=waited") || !strings.Contains(logBuf.String(), "reason=copy_no_match") {
		t.Fatalf("expected copy_no_match waited log, got:\n%s", logBuf.String())
	}

	// 5. Ask needs work done on that Mac -> falls back to waiting.
	logBuf.Reset()
	if out, ok := tryAsleepMacCopyAnswer(priyaCtx, "u-priya", crewTeamOfflineChoiceNeeded{Address: sharedAddr, Since: savedAt, Readable: true}, "Please fix the Stripe webhook retry and open a PR"); ok || out != nil {
		t.Fatalf("expected action request to fall back to waiting, got ok=%t out=%v", ok, out)
	}
	if !strings.Contains(logBuf.String(), "outcome=waited") || !strings.Contains(logBuf.String(), "reason=needs_mac_action") {
		t.Fatalf("expected needs_mac_action waited log, got:\n%s", logBuf.String())
	}

	// 6. Private/unshared chat -> refused, behaves as before (no leakage).
	logBuf.Reset()
	if out, ok := tryAsleepMacCopyAnswer(priyaCtx, "u-priya", crewTeamOfflineChoiceNeeded{Address: privateAddr, Since: savedAt, Readable: false}, "What are the payroll notes?"); ok || out != nil {
		t.Fatalf("private chat must not answer from copy, got ok=%t out=%v", ok, out)
	}
	if !strings.Contains(logBuf.String(), "outcome=refused") || !strings.Contains(logBuf.String(), "reason=chat_not_readable") {
		t.Fatalf("expected chat_not_readable refused log, got:\n%s", logBuf.String())
	}

	// 7. Shared chat with no server copy -> refused, behaves as before.
	logBuf.Reset()
	if out, ok := tryAsleepMacCopyAnswer(priyaCtx, "u-priya", crewTeamOfflineChoiceNeeded{Address: noCopyAddr, Since: savedAt, Readable: false}, "What is the latest status?"); ok || out != nil {
		t.Fatalf("chat with no copy must not answer, got ok=%t out=%v", ok, out)
	}
	if !strings.Contains(logBuf.String(), "outcome=refused") || !strings.Contains(logBuf.String(), "reason=no_copy") {
		t.Fatalf("expected no_copy refused log, got:\n%s", logBuf.String())
	}

	// 8. Explicit offline="wait" via crewTeamAskTarget -> respected and logged.
	logBuf.Reset()
	waitTarget := triggerTarget{Kind: triggerCallerCrew, CrewID: project, TeamAgentID: idSharedSynced}
	if _, err := crewTeamAskTarget(priyaCtx, "u-priya", waitTarget, "wait"); err != nil {
		var ch crewTeamOfflineChoiceNeeded
		if errors.As(err, &ch) {
			t.Fatalf("explicit offline=wait should not return offline_choice: %v", err)
		}
		t.Fatalf("explicit offline=wait failed: %v", err)
	}
	if !strings.Contains(logBuf.String(), "[ASK_ASLEEP_MAC]") || !strings.Contains(logBuf.String(), "outcome=waited") || !strings.Contains(logBuf.String(), "reason=caller_wait") {
		t.Fatalf("expected caller_wait log, got:\n%s", logBuf.String())
	}
}
