package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupFunctionApprovalEnv(t *testing.T) (crewFunctionEnv, triggerTarget, crewFunction) {
	t.Helper()
	docsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("DOCS_DIR", docsDir)
	env := newCrewFunctionEnv(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"],"can_create":true},
		{"id":"coowner","username":"coowner","role":"member","products":["work"],"can_create":true},
		{"id":"asker","username":"asker","role":"member","products":["work"],"can_create":true},
		{"id":"stranger","username":"stranger","role":"member","products":["work"]}
	]}`)
	if _, err := defaultProjectOwners().AddCoOwner("work", "beta", "coowner"); err != nil {
		t.Fatal(err)
	}
	prevTTL := functionApprovalTTL
	functionApprovalTTL = 24 * time.Hour
	t.Cleanup(func() {
		functionApprovalTTL = prevTTL
		functionApprovalResumeHook = nil
	})
	ownerCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	target := triggerTarget{Kind: triggerCallerCrew, Path: linkBetaPath, Label: "Beta", CrewID: "beta", CrewProfile: crewProfileID, CrewOwner: "owner"}
	fn := savedFunctionForTest(t, ownerCtx, target, crewFunction{
		Name:            "restart_staging",
		Description:     "Restart staging environment",
		Instructions:    "Restart the requested environment.",
		RequireApproval: true,
		InputSchema: map[string]interface{}{
			"type":     "object",
			"required": []interface{}{"env"},
			"properties": map[string]interface{}{
				"env": map[string]interface{}{"type": "string"},
			},
		},
	})
	return env, target, fn
}

func countDeliveredFunctionPayloads(mock *mockWorkspaceAPI, fnName string) (int, []map[string]any) {
	mock.mu.Lock()
	defer mock.mu.Unlock()
	count := 0
	var payloads []map[string]any
	for path, content := range mock.files {
		if !strings.Contains(path, "/triggers/deliveries/") {
			continue
		}
		var doc map[string]any
		if json.Unmarshal([]byte(content), &doc) != nil {
			continue
		}
		if p, ok := doc["payload"].(map[string]any); ok && p["function"] == fnName {
			count++
			payloads = append(payloads, p)
		}
	}
	return count, payloads
}

func TestGatedFunctionApprovalPauseClaimRunOnceAndResume(t *testing.T) {
	env, target, fn := setupFunctionApprovalEnv(t)

	var (
		resumedMu sync.Mutex
		resumed   []struct{ session, outcome, summary string }
	)
	functionApprovalResumeHook = func(_ *StreamingAPI, call *crewFunctionCall, outcome, summary string) bool {
		resumedMu.Lock()
		resumed = append(resumed, struct{ session, outcome, summary string }{call.CallerSessionID, outcome, summary})
		resumedMu.Unlock()
		return true
	}

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	askerCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "asker"})
	askerCtx = context.WithValue(askerCtx, structuredFunctionCallerSessionKey{}, "ask-thread-session-1")
	askerCaller := externalCrewCaller(&UserClaims{UserID: "asker", Username: "asker"})

	// 1. Gated call from non-maintainer pauses before anything runs.
	call, err := env.api.startCrewFunctionCall(askerCtx, "asker", askerCaller, target, fn, map[string]interface{}{"env": "staging-secret-input"}, time.Minute, "sub-approve-1")
	if err != nil {
		t.Fatalf("startCrewFunctionCall: %v", err)
	}
	if call.Status != crewFunctionStatusAwaitingApproval || call.ApprovalState != functionApprovalPending || call.ApprovalCardID == "" {
		t.Fatalf("call = %+v, want awaiting_approval with card ID", call)
	}
	if n, _ := countDeliveredFunctionPayloads(env.mock, fn.Name); n != 0 {
		t.Fatalf("gated function dispatched before approval: deliveries=%d", n)
	}
	// Card must appear for BOTH owner and co-owner, and NOT for asker or stranger.
	ownerNeeds := soloNeedsForUser(context.Background(), "owner")
	coOwnerNeeds := soloNeedsForUser(context.Background(), "coowner")
	askerNeeds := soloNeedsForUser(context.Background(), "asker")
	if len(ownerNeeds) != 1 || len(coOwnerNeeds) != 1 || ownerNeeds[0].ID != call.ApprovalCardID || coOwnerNeeds[0].ID != call.ApprovalCardID {
		t.Fatalf("needs visibility mismatch: owner=%+v coowner=%+v", ownerNeeds, coOwnerNeeds)
	}
	if len(askerNeeds) != 0 {
		t.Fatalf("asker must not see maintainer approval card: %+v", askerNeeds)
	}
	if strings.Contains(ownerNeeds[0].Message, "staging-secret-input") || strings.Contains(logs.String(), "staging-secret-input") {
		t.Fatalf("raw function input leaked into Needs-you card or logs")
	}

	// 2. Unauthorized user cannot click Approve.
	if _, err := env.api.answerAgentSoloRequest(context.Background(), "stranger", call.ApprovalCardID, "Approve", ""); err == nil {
		t.Fatal("stranger was allowed to approve")
	} else {
		var refusal crewWorkRefusal
		if !errors.As(err, &refusal) || refusal.code != "not_for_you" {
			t.Fatalf("unexpected stranger error: %v", err)
		}
	}

	// 3. Atomic first-click claim: concurrent Approve (coowner) + Deny (owner).
	// Exactly one succeeds; the other fails with not_waiting; card clears for both.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errs[0] = env.api.answerAgentSoloRequest(context.Background(), "coowner", call.ApprovalCardID, "Approve", "")
	}()
	go func() {
		defer wg.Done()
		_, errs[1] = env.api.answerAgentSoloRequest(context.Background(), "owner", call.ApprovalCardID, "Approve", "")
	}()
	wg.Wait()
	succeeded := 0
	alreadyHandled := 0
	for _, e := range errs {
		if e == nil {
			succeeded++
		} else {
			var refusal crewWorkRefusal
			if errors.As(e, &refusal) && refusal.code == "not_waiting" {
				alreadyHandled++
			} else {
				t.Fatalf("unexpected concurrent answer error: %v", e)
			}
		}
	}
	if succeeded != 1 || alreadyHandled != 1 {
		t.Fatalf("atomic claim failed: succeeded=%d alreadyHandled=%d errs=%v", succeeded, alreadyHandled, errs)
	}
	if len(soloNeedsForUser(context.Background(), "owner")) != 0 || len(soloNeedsForUser(context.Background(), "coowner")) != 0 {
		t.Fatal("approval card did not clear for all maintainers after claim")
	}

	// Wait for the async approved dispatch to write its delivery payload once.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if n, _ := countDeliveredFunctionPayloads(env.mock, fn.Name); n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	n, payloads := countDeliveredFunctionPayloads(env.mock, fn.Name)
	if n != 1 {
		t.Fatalf("expected exactly 1 dispatched run, got %d", n)
	}
	if gotArgs, _ := payloads[0]["args"].(map[string]any); gotArgs["env"] != "staging-secret-input" {
		t.Fatalf("dispatched args = %+v, want exact saved input", gotArgs)
	}

	// Second resolve call (e.g. replay) must be a no-op and never dispatch again.
	if _, err := env.api.resolveFunctionApprovalDecision(context.Background(), call.ID, "owner", true, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if n2, _ := countDeliveredFunctionPayloads(env.mock, fn.Name); n2 != 1 {
		t.Fatalf("duplicate resolve ran the function twice: deliveries=%d", n2)
	}

	// Simulate the dispatched run completing -> asker's Ask thread resumes.
	call.finish("completed", map[string]any{"ok": true}, "")
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		resumedMu.Lock()
		got := len(resumed)
		resumedMu.Unlock()
		if got > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	resumedMu.Lock()
	defer resumedMu.Unlock()
	if len(resumed) != 1 || resumed[0].session != "ask-thread-session-1" || resumed[0].outcome != "completed" {
		t.Fatalf("unexpected resume calls: %+v", resumed)
	}

	logged := logs.String()
	for _, want := range []string{
		"[ONLINE_AGENT] event=function_approval outcome=requested reason=maintainer_approval_required",
		"[ONLINE_AGENT] event=function_approval outcome=approved reason=maintainer_approved",
		"requested_by=asker",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("missing log %q:\n%s", want, logged)
		}
	}
}

func TestGatedFunctionApprovalSurvivesRestartAndNeverDoubleRuns(t *testing.T) {
	env, target, fn := setupFunctionApprovalEnv(t)

	askerCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "asker"})
	askerCtx = context.WithValue(askerCtx, structuredFunctionCallerSessionKey{}, "ask-restart-session")
	askerCaller := externalCrewCaller(&UserClaims{UserID: "asker", Username: "asker"})

	call, err := env.api.startCrewFunctionCall(askerCtx, "asker", askerCaller, target, fn, map[string]interface{}{"env": "staging"}, time.Minute)
	if err != nil {
		t.Fatalf("startCrewFunctionCall: %v", err)
	}
	callID := call.ID
	cardID := call.ApprovalCardID

	// Simulate server restart while awaiting_approval: wipe in-memory call table.
	crewFunctionCalls.Lock()
	crewFunctionCalls.m = map[string]*crewFunctionCall{}
	crewFunctionCalls.Unlock()

	reloaded := lookupCrewFunctionCall(callID)
	if reloaded == nil || reloaded.Status != crewFunctionStatusAwaitingApproval || reloaded.ApprovalState != functionApprovalPending {
		t.Fatalf("reloaded call = %+v, want pending awaiting_approval after restart", reloaded)
	}

	// Maintainer approves AFTER restart -> runs exact saved call once.
	if _, err := env.api.answerAgentSoloRequest(context.Background(), "owner", cardID, "Approve", ""); err != nil {
		t.Fatalf("approve after restart failed: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if n, _ := countDeliveredFunctionPayloads(env.mock, fn.Name); n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n, payloads := countDeliveredFunctionPayloads(env.mock, fn.Name); n != 1 || payloads[0]["args"].(map[string]any)["env"] != "staging" {
		t.Fatalf("post-restart dispatch mismatch: count=%d payloads=%+v", n, payloads)
	}
	reloaded.finish("completed", nil, "")

	// Simulate a SECOND restart after ApprovalDispatched=true: must never run again.
	crewFunctionCalls.Lock()
	crewFunctionCalls.m = map[string]*crewFunctionCall{}
	crewFunctionCalls.Unlock()
	reloadedAfterApprove := lookupCrewFunctionCall(callID)
	if reloadedAfterApprove == nil || !reloadedAfterApprove.ApprovalDispatched {
		t.Fatalf("expected ApprovalDispatched persisted: %+v", reloadedAfterApprove)
	}
	if _, err := env.api.resolveFunctionApprovalDecision(context.Background(), callID, "coowner", true, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if n, _ := countDeliveredFunctionPayloads(env.mock, fn.Name); n != 1 {
		t.Fatalf("re-ran after second restart: deliveries=%d", n)
	}
}

func TestGatedFunctionDenyExpiryAndMaintainerBypass(t *testing.T) {
	t.Run("deny_tells_asker_plainly_without_running", func(t *testing.T) {
		env, target, fn := setupFunctionApprovalEnv(t)
		var resumedOutcome, resumedSummary string
		functionApprovalResumeHook = func(_ *StreamingAPI, call *crewFunctionCall, outcome, summary string) bool {
			resumedOutcome, resumedSummary = outcome, summary
			return true
		}
		var logs bytes.Buffer
		log.SetOutput(&logs)
		defer log.SetOutput(os.Stderr)

		askerCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "asker"})
		askerCtx = context.WithValue(askerCtx, structuredFunctionCallerSessionKey{}, "ask-deny-session")
		call, err := env.api.startCrewFunctionCall(askerCtx, "asker", externalCrewCaller(&UserClaims{UserID: "asker"}), target, fn, map[string]interface{}{"env": "staging"}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.api.answerAgentSoloRequest(context.Background(), "coowner", call.ApprovalCardID, "Deny", "Not during release freeze"); err != nil {
			t.Fatal(err)
		}
		if n, _ := countDeliveredFunctionPayloads(env.mock, fn.Name); n != 0 {
			t.Fatalf("denied call ran: deliveries=%d", n)
		}
		if call.Status != "failed" || !strings.Contains(call.Error, "denied") || !strings.Contains(call.Error, "Not during release freeze") {
			t.Fatalf("unexpected denied call state: status=%s err=%q", call.Status, call.Error)
		}
		if resumedOutcome != "denied" || !strings.Contains(resumedSummary, "denied") {
			t.Fatalf("asker was not resumed with plain denial: outcome=%q summary=%q", resumedOutcome, resumedSummary)
		}
		if !strings.Contains(logs.String(), "[ONLINE_AGENT] event=function_approval outcome=denied reason=maintainer_denied") {
			t.Fatalf("missing denied log:\n%s", logs.String())
		}
	})

	t.Run("expiry_tells_asker_plainly_and_blocks_late_approve", func(t *testing.T) {
		env, target, fn := setupFunctionApprovalEnv(t)
		functionApprovalTTL = 40 * time.Millisecond
		var (
			mu             sync.Mutex
			resumedOutcome string
			resumedSummary string
		)
		functionApprovalResumeHook = func(_ *StreamingAPI, call *crewFunctionCall, outcome, summary string) bool {
			mu.Lock()
			resumedOutcome, resumedSummary = outcome, summary
			mu.Unlock()
			return true
		}
		var logs bytes.Buffer
		log.SetOutput(&logs)
		defer log.SetOutput(os.Stderr)

		askerCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "asker"})
		askerCtx = context.WithValue(askerCtx, structuredFunctionCallerSessionKey{}, "ask-expiry-session")
		call, err := env.api.startCrewFunctionCall(askerCtx, "asker", externalCrewCaller(&UserClaims{UserID: "asker"}), target, fn, map[string]interface{}{"env": "staging"}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-call.done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for approval card expiry")
		}
		if n, _ := countDeliveredFunctionPayloads(env.mock, fn.Name); n != 0 {
			t.Fatalf("expired call ran: deliveries=%d", n)
		}
		if call.ApprovalState != functionApprovalExpired || !strings.Contains(call.Error, "expired") {
			t.Fatalf("unexpected expired state: state=%s err=%q", call.ApprovalState, call.Error)
		}
		if _, err := env.api.answerAgentSoloRequest(context.Background(), "owner", call.ApprovalCardID, "Approve", ""); err == nil {
			t.Fatal("late Approve succeeded on expired card")
		}
		mu.Lock()
		gotOutcome, gotSummary := resumedOutcome, resumedSummary
		mu.Unlock()
		if gotOutcome != "expired" || !strings.Contains(gotSummary, "expired") {
			t.Fatalf("asker was not told plainly on expiry: outcome=%q summary=%q", gotOutcome, gotSummary)
		}
		if !strings.Contains(logs.String(), "[ONLINE_AGENT] event=function_approval outcome=expired reason=card_expired") {
			t.Fatalf("missing expired log:\n%s", logs.String())
		}
	})

	t.Run("maintainer_self_call_and_non_gated_function_run_immediately", func(t *testing.T) {
		env, target, fn := setupFunctionApprovalEnv(t)
		// Owner & co-owner calling gated function bypass Needs you completely.
		for _, maintainer := range []string{"owner", "coowner"} {
			mCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: maintainer})
			call, err := env.api.startCrewFunctionCall(mCtx, maintainer, externalCrewCaller(&UserClaims{UserID: maintainer}), target, fn, map[string]interface{}{"env": "staging"}, time.Minute)
			if err != nil {
				t.Fatalf("maintainer %s call failed: %v", maintainer, err)
			}
			if call.Status == crewFunctionStatusAwaitingApproval || call.ApprovalCardID != "" {
				t.Fatalf("maintainer %s was asked for approval: %+v", maintainer, call)
			}
			call.finish("completed", nil, "")
		}
		if len(soloNeedsForUser(context.Background(), "owner")) != 0 || len(soloNeedsForUser(context.Background(), "coowner")) != 0 {
			t.Fatal("maintainer self-call created a Needs-you card")
		}

		// Non-gated function runs immediately for non-maintainer with zero Needs-you card.
		ownerCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
		safeFn := savedFunctionForTest(t, ownerCtx, target, crewFunction{
			Name: "check_status", Description: "Read status", Instructions: "Check status.", RequireApproval: false,
		})
		askerCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "asker"})
		safeCall, err := env.api.startCrewFunctionCall(askerCtx, "asker", externalCrewCaller(&UserClaims{UserID: "asker"}), target, safeFn, map[string]interface{}{}, time.Minute)
		if err != nil {
			t.Fatalf("non-gated call failed: %v", err)
		}
		if safeCall.Status == crewFunctionStatusAwaitingApproval || safeCall.ApprovalCardID != "" {
			t.Fatalf("non-gated function asked for approval: %+v", safeCall)
		}
		safeCall.finish("completed", nil, "")
	})
}

func TestGatedFunctionApprovalResumePreservesAskReadOnlyAndTrustedInbox(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	env, _, _ := setupFunctionApprovalEnv(t)
	activateTestAccounts(t, "owner")
	shareCrewUsersForTest(t, linkBetaPath, "asker")

	// Create a real published main conversation for beta and admit "asker" via
	// Team Ask so live admission recheck passes before revocation.
	ownerCtx := internalBotRequestContext(context.Background(), "owner")
	profile, err := env.api.projectActions.registry.Resolve(crewProfileID, 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	mainBinding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, "beta:chat:agent")
	if err != nil {
		t.Fatal(err)
	}
	mainChat, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, mainBinding, "")
	if err != nil {
		t.Fatal(err)
	}
	agentName, agentPurpose := "Beta Agent", "Staging operations"
	if _, err = defaultProductConversationRegistryStore().setAgentIdentity(ownerCtx, "owner", crewProfileID, mainChat.ConversationKey, &agentName, &agentPurpose, "owner"); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{ProjectID: "beta", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "asker"}}}
	team.Agents = crewTeamAgentFixtures("beta", map[string]map[string]bool{"owner": {mainChat.ConversationKey: true}})
	for id, row := range team.Agents {
		if row.ChatKey == mainChat.ConversationKey {
			row.Shared = true
			row.Name = "Beta Agent"
			row.Place = "server"
			team.Agents[id] = row
		}
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	team = mustReadCrewTeam(t, "beta")
	shared, ok := team.registeredAgent("owner", mainChat.ConversationKey)
	if !ok {
		t.Fatal("expected registered Team agent for beta")
	}

	// Seed a bound #9153 isolated Ask thread in the mailbox with a distinct
	// receiving execution session (not Main).
	inboxID := "inbox-ask-isolated-1"
	dest := agentMessageEndpoint{
		Kind:           triggerCallerCrew,
		Profile:        crewProfileID,
		ID:             "beta",
		Path:           linkBetaPath,
		UserID:         "owner",
		TeamAgentID:    shared.ID,
		PublishedAgent: mainChat.ConversationKey,
		PublishedAsker: "asker",
		ReplyInbox:     inboxID,
		Session:        "ask-exec-sess-1",
		AskMainSession: mainChat.SessionID,
	}
	dest.ChatKey = askThreadKey(dest)
	saveInbox := func(ep agentMessageEndpoint) {
		t.Helper()
		agentMessageMu.Lock()
		s, err := readAgentMessageStore(context.Background())
		if err != nil {
			agentMessageMu.Unlock()
			t.Fatal(err)
		}
		conv := agentConversation{
			ID:        inboxID,
			Endpoints: [2]agentMessageEndpoint{{Kind: triggerCallerUser, UserID: "asker", ID: "asker", Label: "Asker"}, ep},
			Messages:  []agentMessage{{ID: "msg-ask-1", Sequence: 1, From: 0, MessageType: "request", Text: "restart staging"}},
			Next:      1,
		}
		replaced := false
		for i := range s.Conversations {
			if s.Conversations[i].ID == inboxID {
				s.Conversations[i] = conv
				replaced = true
				break
			}
		}
		if !replaced {
			s.Conversations = append(s.Conversations, conv)
		}
		err = saveAgentMessageStore(context.Background(), s)
		agentMessageMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	saveInbox(dest)

	call := &crewFunctionCall{
		ID:                  "fn-ask-resume-1",
		Function:            "restart_staging",
		UserID:              "asker",
		RequestedBy:         "asker",
		CallerSessionID:     "ask-exec-sess-1",
		CallerWorkspacePath: linkBetaPath,
		CallerInboxID:       inboxID,
		CallerAskReadOnly:   true,
	}

	// 1. Admitted bound Ask thread resumes the receiving execution session (not Main)
	// in strict read-only Ask mode with the trusted inbox attached.
	sess, owner, req, failReason := env.api.buildFunctionApprovalResumeRequest(context.Background(), call, "Approved and done.")
	if failReason != "" || sess != "ask-exec-sess-1" || owner != "owner" {
		t.Fatalf("buildFunctionApprovalResumeRequest = (%q, %q, %q), want (ask-exec-sess-1, owner, '')", sess, owner, failReason)
	}
	if !req.CrewAskReadOnly || !req.PinRunMode || req.CrewGuestCaller != "asker" || req.AskedBy != "asker" || req.AgentMessageInbox != inboxID || !req.AgentMessageFromOtherPerson || !req.IsAutoNotification || !req.DisableLiveInputDelivery {
		t.Fatalf("resumed Ask turn lost read-only or inbox guards: %+v", req)
	}

	// 2. If CallerSessionID does not match the inbox's bound execution session (e.g. points to Main),
	// resume must fail closed and never wake Main.
	badSessionCall := &crewFunctionCall{
		ID:                  "fn-ask-resume-bad-session",
		Function:            "restart_staging",
		UserID:              "asker",
		RequestedBy:         "asker",
		CallerSessionID:     mainChat.SessionID,
		CallerWorkspacePath: linkBetaPath,
		CallerInboxID:       inboxID,
		CallerAskReadOnly:   true,
	}
	if _, _, _, reason := env.api.buildFunctionApprovalResumeRequest(context.Background(), badSessionCall, "should fail"); reason != "inbox_session_mismatch" {
		t.Fatalf("expected inbox_session_mismatch when pointing at Main, got %q", reason)
	}

	// 3. Mismatched caller must fail closed.
	badCallerCall := &crewFunctionCall{
		ID:                  "fn-ask-resume-bad-caller",
		Function:            "restart_staging",
		UserID:              "stranger",
		RequestedBy:         "stranger",
		CallerSessionID:     "ask-exec-sess-1",
		CallerWorkspacePath: linkBetaPath,
		CallerInboxID:       inboxID,
		CallerAskReadOnly:   true,
	}
	if _, _, _, reason := env.api.buildFunctionApprovalResumeRequest(context.Background(), badCallerCall, "should fail"); reason != "inbox_caller_mismatch" {
		t.Fatalf("expected inbox_caller_mismatch for different caller, got %q", reason)
	}

	// 4. AskRollback must fail closed and never fall back to Main.
	rollbackDest := dest
	rollbackDest.AskRollback = true
	saveInbox(rollbackDest)
	if _, _, _, reason := env.api.buildFunctionApprovalResumeRequest(context.Background(), call, "should fail"); reason != "ask_rollback_refused" {
		t.Fatalf("expected ask_rollback_refused on rollback endpoint, got %q", reason)
	}
	saveInbox(dest)

	// 5. Revoking the asker's Ask access while waiting for approval must refuse resume.
	stopCrewUsersForTest(t, linkBetaPath)
	team.People = nil
	for id, row := range team.Agents {
		row.Shared = false
		team.Agents[id] = row
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if _, _, _, reason := env.api.buildFunctionApprovalResumeRequest(context.Background(), call, "should fail"); reason != "admission_refused" {
		t.Fatalf("expected admission_refused after Ask access revoked, got %q", reason)
	}
}

