package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
)

func TestSoloNeedsYouLifecycleAndAuth(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	f, _ := newExternalCrewCommandFixture(t)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	// #8206: an app chat asks its own person in the chat, so a Needs-you card for them is refused.
	chat := triggerLinkCaller{
		Stamp: triggerCaller{Type: triggerCallerCrew, ID: "solo-project"},
		Label: "Receipt sync",
		Chat:  &codeChat{Key: "tab-receipt", SessionID: "session-receipt", Name: "Receipt sync"},
	}
	if _, handled, err := f.api.agentTeamToolSend(ctx, "owner", chat, map[string]any{"target": "person:owner", "message": "Archive?", "buttons": []any{"Approve"}}); !handled || err == nil || !strings.Contains(err.Error(), "Ask them in this chat") {
		t.Fatalf("an app chat must be told to ask in the chat, got handled=%v err=%v", handled, err)
	}
	// A Watcher has no chat, so it still pins a card for its person.
	caller := triggerLinkCaller{
		Stamp:        triggerCaller{Type: triggerCallerCrew, ID: "solo-project"},
		Label:        "Watcher: Receipt sync",
		ConditionJob: "watch-receipt",
	}

	// Refuses non-owner targets when not in a Team.
	if _, _, err := f.api.agentTeamToolSend(ctx, "owner", caller, map[string]any{
		"target":  "person:someone_else",
		"message": "Please approve",
		"buttons": []any{"Approve", "Not now"},
	}); err == nil {
		t.Fatal("expected refusal for non-owner target in solo project")
	}

	// Creates a solo Needs-you card addressed to person:owner without any Team.
	out, handled, err := f.api.agentTeamToolSend(ctx, "owner", caller, map[string]any{
		"target":        "person:owner",
		"message":       "Archive 38 receipts from last year?",
		"buttons":       []any{"Approve", "Not now"},
		"submission_id": "solo-sub-1",
	})
	if err != nil || !handled {
		t.Fatalf("send solo request failed: handled=%v err=%v", handled, err)
	}
	msgID, _ := out["message_id"].(string)
	if msgID == "" {
		t.Fatalf("expected message_id in receipt, got %#v", out)
	}

	// Visible to owner, not to another user.
	ownerNeeds := soloNeedsForUser(ctx, "owner")
	if len(ownerNeeds) != 1 || ownerNeeds[0].ID != msgID || !ownerNeeds[0].Solo {
		t.Fatalf("unexpected owner solo needs: %#v", ownerNeeds)
	}
	if otherNeeds := soloNeedsForUser(ctx, "other"); len(otherNeeds) != 0 {
		t.Fatalf("other user should not see owner's solo needs: %#v", otherNeeds)
	}

	// HTTP list + answer endpoints enforce ownership and close the card once answered.
	router := mux.NewRouter()
	f.api.registerCrewTeamRoutes(router)

	listRec := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/needs-you", nil)
	listReq = listReq.WithContext(context.WithValue(listReq.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /needs-you status=%d body=%s", listRec.Code, listRec.Body.String())
	}
	var listed struct {
		Needs []soloWorkNeed `json:"needs"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil || len(listed.Needs) != 1 {
		t.Fatalf("unexpected GET /needs-you body=%s err=%v", listRec.Body.String(), err)
	}

	// Another user cannot answer owner's card.
	forbidRec := httptest.NewRecorder()
	forbidReq := httptest.NewRequest(http.MethodPost, "/needs-you/"+msgID+"/answer", bytes.NewBufferString(`{"button":"Approve"}`))
	forbidReq = forbidReq.WithContext(context.WithValue(forbidReq.Context(), UserContextKey, &UserClaims{UserID: "other", Username: "other"}))
	router.ServeHTTP(forbidRec, forbidReq)
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for other user answering, got %d body=%s", forbidRec.Code, forbidRec.Body.String())
	}

	// Owner answers with button + note.
	ansRec := httptest.NewRecorder()
	ansReq := httptest.NewRequest(http.MethodPost, "/needs-you/"+msgID+"/answer", bytes.NewBufferString(`{"button":"Approve","note":"Go ahead"}`))
	ansReq = ansReq.WithContext(context.WithValue(ansReq.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	router.ServeHTTP(ansRec, ansReq)
	if ansRec.Code != http.StatusOK {
		t.Fatalf("POST /needs-you/%s/answer status=%d body=%s", msgID, ansRec.Code, ansRec.Body.String())
	}

	// Card is now closed and no longer listed.
	if remaining := soloNeedsForUser(ctx, "owner"); len(remaining) != 0 {
		t.Fatalf("expected 0 remaining solo needs after answer, got %#v", remaining)
	}

	// Double-answering returns 409 Conflict.
	dupRec := httptest.NewRecorder()
	dupReq := httptest.NewRequest(http.MethodPost, "/needs-you/"+msgID+"/answer", bytes.NewBufferString(`{"button":"Approve"}`))
	dupReq = dupReq.WithContext(context.WithValue(dupReq.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"}))
	router.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate answer, got %d body=%s", dupRec.Code, dupRec.Body.String())
	}
}

func TestAgentWithdrawsOwnNeedsYouCard(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	f, _ := newExternalCrewCommandFixture(t)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	asker := triggerLinkCaller{
		Stamp:        triggerCaller{Type: triggerCallerCrew, ID: "solo-project"},
		Label:        "Watcher: Planner",
		ConditionJob: "watch-planner",
	}
	otherAgent := triggerLinkCaller{
		Stamp:        triggerCaller{Type: triggerCallerCrew, ID: "other-project"},
		Label:        "Watcher: Other",
		ConditionJob: "watch-other",
	}

	out, handled, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{
		"target":  "person:owner",
		"message": "Ship this now?",
		"buttons": []any{"Approve", "Not now"},
	})
	if err != nil || !handled {
		t.Fatalf("send solo request failed: handled=%v err=%v", handled, err)
	}
	inboxID, _ := out["inbox_id"].(string)
	if inboxID == "" {
		t.Fatalf("missing inbox_id: %#v", out)
	}
	if got := soloNeedsForUser(ctx, "owner"); len(got) != 1 {
		t.Fatalf("expected 1 open solo need, got %#v", got)
	}

	// Non-done follow-up message in the thread is still refused.
	if _, handled, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{
		"inbox_id": inboxID,
		"message":  "Any update?",
	}); !handled || err == nil {
		t.Fatalf("expected refusal for non-done message in needs-you thread, got handled=%v err=%v", handled, err)
	}

	// A different agent cannot withdraw the asker's card.
	if _, handled, err := f.api.agentTeamToolSend(ctx, "owner", otherAgent, map[string]any{
		"inbox_id": inboxID,
		"message":  "Never mind",
		"status":   "done",
	}); !handled || err == nil {
		t.Fatalf("expected refusal when another agent tries to withdraw, got handled=%v err=%v", handled, err)
	}

	// The asking agent withdraws its own card with status=done.
	withdrawn, handled, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{
		"inbox_id": inboxID,
		"message":  "Resolved automatically; no longer needed.",
		"status":   "done",
	})
	if err != nil || !handled || withdrawn["withdrawn"] != true {
		t.Fatalf("expected asker withdraw to succeed, got handled=%v out=%#v err=%v", handled, withdrawn, err)
	}
	if got := soloNeedsForUser(ctx, "owner"); len(got) != 0 {
		t.Fatalf("expected 0 open solo needs after withdraw, got %#v", got)
	}

	// Second withdrawal fails cleanly because the card is already closed.
	if _, handled, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{
		"inbox_id": inboxID,
		"message":  "Withdraw again",
		"status":   "done",
	}); !handled || err == nil {
		t.Fatalf("expected error on duplicate withdraw, got handled=%v err=%v", handled, err)
	}
}

func TestSoloNeedsPublishesNeedsYouLiveFeedOnCreateAnswerAndWithdraw(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	f, _ := newExternalCrewCommandFixture(t)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	asker := triggerLinkCaller{
		Stamp:        triggerCaller{Type: triggerCallerCrew, ID: "solo-livefeed-project"},
		Label:        "Watcher: Planner",
		ConditionJob: "watch-planner",
	}

	sub := livefeed.Default.Subscribe()
	defer livefeed.Default.Unsubscribe(sub)
	hasNeedsYouFor := func(user string) bool {
		notices, _ := sub.Drain()
		for _, n := range notices {
			if n.Kind == livefeed.NeedsYou && n.User == user {
				return true
			}
		}
		return false
	}

	// 1. Create publishes livefeed.NeedsYou for the target owner.
	created, handled, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{
		"target":  "person:owner",
		"title":   "Confirm rollout",
		"message": "Ready to roll out?",
		"buttons": []any{"Approve", "Not now"},
	})
	if err != nil || !handled {
		t.Fatalf("create failed: handled=%v err=%v", handled, err)
	}
	if !hasNeedsYouFor("owner") {
		t.Fatalf("expected livefeed.NeedsYou notice on solo need create")
	}

	// 2. Answer publishes livefeed.NeedsYou for the answering owner.
	msgID, _ := created["message_id"].(string)
	if _, err := f.api.answerAgentSoloRequest(ctx, "owner", msgID, "Approve", ""); err != nil {
		t.Fatalf("answer failed: %v", err)
	}
	if !hasNeedsYouFor("owner") {
		t.Fatalf("expected livefeed.NeedsYou notice on solo need answer")
	}

	// Any card can be dismissed without one of its buttons (owner, 5 Dec); the asker is told.
	fyi, _, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{"target": "person:owner", "title": "FYI", "message": "Patched locally.", "buttons": []any{"Got it"}})
	if err != nil {
		t.Fatalf("fyi create: %v", err)
	}
	if out, err := f.api.answerAgentSoloRequest(ctx, "owner", fyi["message_id"].(string), "Dismiss", ""); err != nil || out.Answer != "Dismiss" {
		t.Fatalf("dismiss: %+v %v", out, err)
	}

	// 3. Create + withdraw publishes livefeed.NeedsYou for the target owner.
	created2, handled, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{
		"target":  "person:owner",
		"title":   "Second ask",
		"message": "Need quick check.",
		"buttons": []any{"Approve"},
	})
	if err != nil || !handled {
		t.Fatalf("second create failed: handled=%v err=%v", handled, err)
	}
	sub.Drain()
	inboxID, _ := created2["inbox_id"].(string)
	if _, handled, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{
		"inbox_id": inboxID,
		"message":  "No longer needed",
		"status":   "done",
	}); err != nil || !handled {
		t.Fatalf("withdraw failed: handled=%v err=%v", handled, err)
	}
	if !hasNeedsYouFor("owner") {
		t.Fatalf("expected livefeed.NeedsYou notice on solo need withdraw")
	}
}

func TestPersonNeedTTLAndAutoDismiss(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	for raw, want := range map[string]time.Duration{
		"":    24 * time.Hour,
		"30m": 30 * time.Minute,
		"2h":  2 * time.Hour,
		"3d":  72 * time.Hour,
		"7d":  7 * 24 * time.Hour,
	} {
		got, err := parsePersonNeedTTL(raw)
		if err != nil || got != want {
			t.Fatalf("parsePersonNeedTTL(%q) = %v, %v; want %v", raw, got, err, want)
		}
	}
	for _, bad := range []string{"5m", "10d", "0d", "-2h", "later"} {
		if _, err := parsePersonNeedTTL(bad); err == nil {
			t.Fatalf("parsePersonNeedTTL(%q) succeeded, want error", bad)
		}
	}

	f, _ := newExternalCrewCommandFixture(t)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	asker := triggerLinkCaller{
		Stamp:        triggerCaller{Type: triggerCallerCrew, ID: "solo-expiry"},
		Label:        "Watcher: Planner",
		ConditionJob: "watch-expiry",
	}

	created, handled, err := f.api.agentTeamToolSend(ctx, "owner", asker, map[string]any{
		"target":     "person:owner",
		"title":      "Deploy fix now?",
		"message":    "Production error spike; deploy hotfix?",
		"buttons":    []any{"Deploy", "Hold"},
		"expires_in": "2h",
	})
	if err != nil || !handled {
		t.Fatalf("create with expires_in failed: handled=%v err=%v", handled, err)
	}
	next, _ := created["next"].(string)
	if !strings.Contains(next, "auto-dismisses after 2h") || !strings.Contains(next, "status=done") {
		t.Fatalf("unexpected receipt next=%q", next)
	}
	expiresStr, _ := created["expires_at"].(string)
	exp, err := time.Parse(time.RFC3339, expiresStr)
	if err != nil {
		t.Fatalf("invalid expires_at=%q: %v", expiresStr, err)
	}
	if delta := time.Until(exp); delta < 115*time.Minute || delta > 125*time.Minute {
		t.Fatalf("expected ~2h expiry, got %v", delta)
	}

	// Expire the stored card and verify it drops out of Needs you and refuses answers as expired.
	msgID, _ := created["message_id"].(string)
	agentMessageMu.Lock()
	s, err := readAgentMessageStore(ctx)
	if err != nil {
		agentMessageMu.Unlock()
		t.Fatalf("read store: %v", err)
	}
	for i := range s.Conversations {
		if len(s.Conversations[i].Messages) > 0 && s.Conversations[i].Messages[0].ID == msgID {
			s.Conversations[i].Messages[0].ExpiresAt = time.Now().UTC().Add(-time.Minute)
		}
	}
	if err := saveAgentMessageStore(ctx, s); err != nil {
		agentMessageMu.Unlock()
		t.Fatalf("save store: %v", err)
	}
	agentMessageMu.Unlock()

	if got := soloNeedsForUser(ctx, "owner"); len(got) != 0 {
		t.Fatalf("expected expired card hidden from soloNeedsForUser, got %#v", got)
	}
	if _, err := f.api.answerAgentSoloRequest(ctx, "owner", msgID, "Deploy", ""); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expired refusal, got %v", err)
	}

	// Pre-upgrade cards without ExpiresAt auto-dismiss after the 24h default.
	now := time.Now().UTC()
	legacy := agentMessageStore{
		Conversations: []agentConversation{{
			ID: "inbox-legacy",
			Endpoints: [2]agentMessageEndpoint{
				{UserID: "owner", Kind: triggerCallerCrew, ID: "proj-1", Session: "sess-1", ChatKey: "proj-1:chat:a"},
				{UserID: "owner", Kind: agentSoloPersonKind, ID: "proj-1", Label: "Owner"},
			},
			Messages: []agentMessage{{
				ID:          "msg-legacy",
				Sequence:    1,
				From:        0,
				SentAt:      now.Add(-25 * time.Hour),
				MessageType: "request",
				Delivery:    "delivered",
				TeamRequest: true,
				Title:       "Old check",
				Buttons:     []string{"Approve"},
			}},
			Next: 1,
		}},
	}
	if got := soloNeedsFromSnapshot("owner", legacy); len(got) != 0 {
		t.Fatalf("expected 25h-old legacy card auto-dismissed, got %#v", got)
	}
}

func TestOpenNeedsYouReminderForChat(t *testing.T) {
	now := time.Now().UTC()
	mkCard := func(inbox string, asker agentMessageEndpoint, destUser, project, title string, sentAt, expiresAt time.Time, replies ...agentMessage) agentConversation {
		msgs := []agentMessage{{
			ID:          "msg-" + inbox,
			Sequence:    1,
			From:        0,
			SentAt:      sentAt,
			ExpiresAt:   expiresAt,
			MessageType: "request",
			Delivery:    "delivered",
			TeamRequest: true,
			Title:       title,
			Buttons:     []string{"Approve", "Hold"},
		}}
		msgs = append(msgs, replies...)
		return agentConversation{
			ID: inbox,
			Endpoints: [2]agentMessageEndpoint{
				asker,
				{UserID: destUser, Kind: agentSoloPersonKind, ID: project, Label: "Owner"},
			},
			Messages: msgs,
			Next:     len(msgs),
		}
	}

	hostedAsker := agentMessageEndpoint{
		UserID:       "owner",
		Kind:         triggerCallerUser,
		ID:           "owner",
		External:     true,
		NamedAgentID: "named-1",
		Session:      "old-session",
		ChatKey:      "proj-1:chat:tab-a",
		Hosted:       &hostedBridgeBinding{Profile: crewProfileID, Project: "proj-1", Chat: "proj-1:chat:tab-a"},
	}
	otherChatAsker := agentMessageEndpoint{
		UserID:  "owner",
		Kind:    triggerCallerCrew,
		ID:      "proj-1",
		Session: "session-other",
		ChatKey: "proj-1:chat:tab-b",
	}
	otherProjHosted := agentMessageEndpoint{
		UserID:       "owner",
		Kind:         triggerCallerUser,
		ID:           "owner",
		External:     true,
		NamedAgentID: "named-2",
		Session:      "other-proj-sess",
		ChatKey:      "proj-2:chat:tab-a",
		Hosted:       &hostedBridgeBinding{Profile: crewProfileID, Project: "proj-2", Chat: "proj-2:chat:tab-a"},
	}
	directAsker := agentMessageEndpoint{
		UserID:  "owner",
		Kind:    triggerCallerCrew,
		ID:      "proj-1",
		Session: "session-direct",
		ChatKey: "proj-1:chat:direct",
	}

	store := agentMessageStore{
		Conversations: []agentConversation{
			mkCard("inbox-open-hosted", hostedAsker, "owner", "proj-1", "Approve deploy?", now.Add(-time.Hour), now.Add(23*time.Hour)),
			mkCard("inbox-expired", hostedAsker, "owner", "proj-1", "Stale question", now.Add(-26*time.Hour), now.Add(-2*time.Hour)),
			mkCard("inbox-closed", hostedAsker, "owner", "proj-1", "Already withdrawn", now.Add(-2*time.Hour), now.Add(22*time.Hour), agentMessage{
				ID: "reply-1", Sequence: 2, From: 0, SentAt: now.Add(-time.Minute), MessageType: "notification", ReplyStatus: "done", TaskReplyTo: "msg-inbox-closed", Delivery: "delivered",
			}),
			mkCard("inbox-other-user", hostedAsker, "teammate", "proj-1", "For teammate", now.Add(-30*time.Minute), now.Add(23*time.Hour)),
			mkCard("inbox-other-chat", otherChatAsker, "owner", "proj-1", "Other chat card", now.Add(-30*time.Minute), now.Add(23*time.Hour)),
			mkCard("inbox-other-proj", otherProjHosted, "owner", "proj-2", "Other project card", now.Add(-30*time.Minute), now.Add(23*time.Hour)),
			mkCard("inbox-direct", directAsker, "owner", "proj-1", "Direct chat ask", now.Add(-20*time.Minute), now.Add(23*time.Hour)),
		},
	}

	// Hosted chat matches across session rotation by (projectID, chatKey), ignoring expired/closed/other-user/other-chat/other-project cards.
	note, inboxes := openNeedsYouReminderFromSnapshot("owner", "proj-1", "proj-1:chat:tab-a", "rotated-session", store, now)
	if len(inboxes) != 1 || inboxes[0] != "inbox-open-hosted" {
		t.Fatalf("expected only inbox-open-hosted, got %v (note=%q)", inboxes, note)
	}
	if !strings.Contains(note, `inbox_id="inbox-open-hosted"`) || !strings.Contains(note, `status="done"`) || !strings.Contains(note, "Approve deploy?") {
		t.Fatalf("unexpected reminder note: %q", note)
	}

	// Non-external / non-team direct chat matches exact session, not a rotated session.
	if _, got := openNeedsYouReminderFromSnapshot("owner", "proj-1", "proj-1:chat:direct", "session-direct", store, now); len(got) != 1 || got[0] != "inbox-direct" {
		t.Fatalf("expected exact session match for direct chat, got %v", got)
	}
	if note, got := openNeedsYouReminderFromSnapshot("owner", "proj-1", "proj-1:chat:direct", "different-session", store, now); note != "" || len(got) != 0 {
		t.Fatalf("expected no match for direct chat on different session, got %v %q", got, note)
	}

	// Multiple open cards sort newest-first and cap displayed items at 3 with (+1 more).
	multi := agentMessageStore{}
	for i := 1; i <= 4; i++ {
		multi.Conversations = append(multi.Conversations, mkCard(
			"inbox-"+string(rune('0'+i)),
			directAsker,
			"owner",
			"proj-1",
			"Card "+string(rune('0'+i)),
			now.Add(-time.Duration(5-i)*time.Minute),
			now.Add(23*time.Hour),
		))
	}
	multiNote, multiInboxes := openNeedsYouReminderFromSnapshot("owner", "proj-1", "proj-1:chat:direct", "session-direct", multi, now)
	if len(multiInboxes) != 4 || multiInboxes[0] != "inbox-4" {
		t.Fatalf("expected 4 cards newest-first, got %v", multiInboxes)
	}
	if !strings.Contains(multiNote, "(+1 more)") || !strings.Contains(multiNote, "inbox-4") || strings.Contains(multiNote, "inbox-1") {
		t.Fatalf("expected capped reminder note with (+1 more), got %q", multiNote)
	}
}
