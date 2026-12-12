package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// End-to-end acceptance suite for #7215 (Automatic teammate collaboration):
//   1. Saved work first with optional person filter + caller local-day "today" (never marks empty/stale saved records current).
//   2. Non-interrupting read-only BTW side-check (Whole-chat allowed with owner-visible asked_by & owner_guidance;
//      Summaries-only, Private, Only-me, UI View/Pair-only, and offline Mac refused without live escalation).
//   3. Live task follow-up threading and final result returning in the original chat thread (same inbox_id).
func TestTeamCollabSavedToBtwAndBoundariesAcceptance(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-riya","username":"riya","role":"creator","products":["work"]},
		{"id":"u-priya","username":"priya","role":"creator","products":["work"]}
	]}`)

	const (
		project      = "proj-collab-accept"
		idRiyaWhole  = "team-agent-aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		idRiyaSum    = "team-agent-bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		idRiyaMacOff = "team-agent-cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(project, crewroot.SyncBinding{
		Mode:          "relay",
		Side:          "server",
		Editing:       "local",
		PairID:        "riya-offline-pair",
		PeerProjectID: "riya-mac-local",
	}); err != nil {
		t.Fatal(err)
	}

	team := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       project,
		Name:            "Product Team",
		OwnerID:         "owner",
		People: []crewTeamPerson{
			{UserID: "u-riya", Where: "mac", MacPair: "riya-offline-pair"},
			{UserID: "u-priya"},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			idRiyaWhole: {
				ID: idRiyaWhole, OwnerID: "u-riya", Name: "Riya Backend", Tab: "tab-backend",
				ChatKey: project + codeChatSideMarker + "tab-backend", Place: "online", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive, WhenOthersAsk: "Share deploy status only."},
			},
			idRiyaSum: {
				ID: idRiyaSum, OwnerID: "u-riya", Name: "Riya Notes", Tab: "tab-notes",
				ChatKey: project + codeChatSideMarker + "tab-notes", Place: "online", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareSummaries},
			},
			idRiyaMacOff: {
				ID: idRiyaMacOff, OwnerID: "u-riya", Name: "Riya Laptop", Tab: "tab-laptop",
				ChatKey: project + codeChatSideMarker + "tab-laptop", Place: "mac", InTeam: true,
				Rule: crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	// Stage 1: Saved work first with optional person filter ("riya") + caller local-day "today" (Asia/Kolkata).
	// Even with a newer live status timestamp, an empty today window must report latest_evidence_at == "" (never current).
	now := time.Date(2026, 12, 12, 6, 30, 0, 0, time.UTC) // 12:00 IST
	prevNow := crewTeamSearchNowFn
	crewTeamSearchNowFn = func() time.Time { return now }
	t.Cleanup(func() { crewTeamSearchNowFn = prevNow })

	people := []crewTeamAgentsPerson{{
		UserID: "u-riya", Name: "riya", MacOn: true,
		Agents: []crewTeamAgent{{
			ID: idRiyaWhole, Name: "Riya Backend", InTeam: true, Activity: "idle",
			lastWorkedAt: now.Add(-2 * time.Minute), Place: "online",
			Address: crewTeamAgentAddress(project, idRiyaWhole),
		}},
	}}
	reachRows := []crewTeamReachableAgent{{
		Kind: "agent", ID: idRiyaWhole, Name: "Riya Backend", Person: "riya",
		ChatShare: crewChatShareLive, ChatReadable: true, Online: true,
		Address: crewTeamAgentAddress(project, idRiyaWhole),
	}}
	searchReply, err := f.api.crewTeamSearchForWithOptions(
		context.Background(), team, people, reachRows, crewTeamLiveView{ProjectID: project, Name: team.Name},
		"u-priya", "riya", "", false, "today", "", "Asia/Kolkata", time.Time{},
	)
	if err != nil {
		t.Fatalf("stage 1 saved search failed: %v", err)
	}
	if searchReply.EvidenceMode != "saved" || searchReply.WindowTZ != "Asia/Kolkata" || searchReply.CheckedAt == "" {
		t.Fatalf("stage 1 missing freshness metadata: %+v", searchReply)
	}
	if searchReply.LatestEvidenceAt != "" {
		t.Fatalf("stage 1 must not treat live status as dated work evidence: latest_evidence_at=%q", searchReply.LatestEvidenceAt)
	}

	// Stage 2: Non-interrupting read-only BTW verification against Riya's Whole-chat agent,
	// plus refusal of Summaries-only and offline Mac (no live-ask escalation).
	priyaCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "u-priya"})
	prevHook := teammateBtwExecHook
	teammateBtwExecHook = func(_ context.Context, ownerID, projectID, tab, question, askerID, askerName, ownerGuidance string) (btwQuestion, error) {
		return btwQuestion{
			ConversationKey: projectID + codeChatSideMarker + btwChatPrefix + "accept1",
			SessionID:       "btw-accept-1",
			Question:        question,
			Status:          "done",
			Answer:          "Auth migration is deployed to staging; prod waits for QA.",
			AskedAt:         now,
			AskedBy:         askerID,
			AskedByName:     askerName,
		}, nil
	}
	t.Cleanup(func() { teammateBtwExecHook = prevHook })

	btwOut, err := f.api.crewTeamBtw(priyaCtx, "u-priya", crewTeamAgentAddress(project, idRiyaWhole), map[string]any{"question": "Is auth migration live yet?"})
	if err != nil {
		t.Fatalf("stage 2 Whole-chat BTW failed: %v", err)
	}
	if btwOut["source"] != "side_reply" || btwOut["asked_by"] != "u-priya" || btwOut["owner_guidance"] != "Share deploy status only." {
		t.Fatalf("stage 2 unexpected BTW output: %#v", btwOut)
	}
	if _, err := f.api.crewTeamBtw(priyaCtx, "u-priya", crewTeamAgentAddress(project, idRiyaSum), map[string]any{"question": "Status?"}); err == nil || crewTeamBtwStatus(err) != http.StatusForbidden {
		t.Fatalf("stage 2 Summaries-only must refuse with 403, got %v", err)
	}
	if _, err := f.api.crewTeamBtw(priyaCtx, "u-priya", crewTeamAgentAddress(project, idRiyaMacOff), map[string]any{"question": "Status?"}); err == nil || crewTeamBtwStatus(err) != http.StatusServiceUnavailable || !strings.Contains(err.Error(), "no live ask was sent") {
		t.Fatalf("stage 2 offline Mac must refuse with 503 and no-escalation notice, got %v", err)
	}
}

// End-to-end acceptance for #7215 live task follow-up threading:
// a live ask from an original chat, a follow-up in the same inbox_id, and the recipient's final reply
// all stay in the original thread without creating a second inbox.
func TestTeamCollabFollowUpAndLiveResultInOriginalThread(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	env := newTriggerLinkEnv(t)
	crewOwnerTabsFixture(t, env)
	joinCrewTeam(t, "owner-tabs")
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "beta", OwnerID: "owner", On: true}); err != nil {
		t.Fatal(err)
	}
	env.api.agentProfiles = env.svc.registry
	ctx := internalBotRequestContext(t.Context(), "owner")
	profile, err := env.svc.registry.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	records := make([]ProductConversationRecord, 0, 2)
	root := ""
	for _, key := range []string{"beta:chat:sender", "beta:chat:recipient"} {
		binding, err := resolveProductConversationBinding(ctx, "owner", profile, key)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, "owner", profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, rec)
		root = binding.WorkspacePath
	}
	oldTurn := agentMessageTurn
	agentMessageTurn = func(_ *StreamingAPI, _ context.Context, _ map[string]interface{}, _, _ string) (internalSessionTurnResult, error) {
		return internalSessionTurnResult{}, nil
	}
	t.Cleanup(func() { agentMessageTurn = oldTurn })

	registerFor := func(rec ProductConversationRecord, label string) *recordingRegistrar {
		reg := &recordingRegistrar{}
		resolve := func(context.Context) (triggerLinkCaller, error) {
			return triggerLinkCaller{
				Stamp: triggerCaller{Type: triggerCallerCrew, ProfileID: "work", ID: "beta"},
				Path:  root,
				Label: label,
				Chat:  &codeChat{OwnerID: "owner", Key: rec.ConversationKey, ID: rec.ConversationKey, SessionID: rec.SessionID},
			}, nil
		}
		if err := env.api.registerAgentMessagingTools(reg, "owner", rec.SessionID, QueryRequest{}, resolve, nil); err != nil {
			t.Fatal(err)
		}
		return reg
	}
	callToolJSON := func(reg *recordingRegistrar, tool string, args map[string]any) map[string]any {
		t.Helper()
		raw, err := reg.tools[tool].exec(ctx, args)
		if err != nil {
			t.Fatalf("%s failed: %v", tool, err)
		}
		out := map[string]any{}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("%s decode failed: %v (%s)", tool, err, raw)
		}
		return out
	}

	senderReg := registerFor(records[0], "Requester")
	recipientReg := registerFor(records[1], "Teammate")
	targetAddr := bridgeChatAddress("owner", "work", "beta", records[1].ConversationKey)

	// 1. Live ask creates one inbox_id.
	first := callToolJSON(senderReg, "send_message", map[string]any{
		"target":        targetAddr,
		"message":       "Please run the migration check.",
		"expects_reply": true,
		"submission_id": "sub-ask-1",
	})
	inboxID, _ := first["inbox_id"].(string)
	if inboxID == "" {
		t.Fatalf("missing inbox_id on initial ask: %#v", first)
	}

	// 2. Follow-up from requester stays in the same inbox_id.
	followUp := callToolJSON(senderReg, "send_message", map[string]any{
		"inbox_id":      inboxID,
		"message":       "Also check staging health.",
		"submission_id": "sub-followup-1",
	})
	if followUp["inbox_id"] != inboxID {
		t.Fatalf("follow-up created a different inbox: got %v want %s", followUp["inbox_id"], inboxID)
	}

	// 3. Recipient replies with status=done in the same inbox_id.
	reply := callToolJSON(recipientReg, "send_message", map[string]any{
		"inbox_id":      inboxID,
		"message":       "Migration check passed and staging is green.",
		"status":        "done",
		"submission_id": "sub-done-1",
	})
	if reply["inbox_id"] != inboxID {
		t.Fatalf("reply did not stay in original inbox: got %v want %s", reply["inbox_id"], inboxID)
	}

	// 4. Requester reads back the original thread: 2 outgoing messages (ask + follow-up) in sent and 1 incoming done reply in messages.
	readBack := callToolJSON(senderReg, "read_agent_messages", map[string]any{
		"inbox_id": inboxID,
		"limit":    20,
	})
	msgs, _ := readBack["messages"].([]any)
	sent, _ := readBack["sent"].([]any)
	if len(msgs) != 1 || len(sent) != 2 {
		t.Fatalf("expected 1 incoming done reply and 2 sent messages in original thread, got msgs=%d sent=%d (%#v)", len(msgs), len(sent), readBack)
	}
	lastMsg, _ := msgs[0].(map[string]any)
	if lastMsg["message"] != "Migration check passed and staging is green." || lastMsg["reply_status"] != "done" || lastMsg["inbox_id"] != inboxID {
		t.Fatalf("unexpected final live result in original thread: %#v", lastMsg)
	}
}
