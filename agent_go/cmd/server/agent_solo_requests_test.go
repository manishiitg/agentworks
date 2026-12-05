package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/livefeed"
)

func TestSoloNeedsYouLifecycleAndAuth(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")

	f, _ := newExternalCrewCommandFixture(t)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	caller := triggerLinkCaller{
		Stamp: triggerCaller{Type: triggerCallerCrew, ID: "solo-project"},
		Label: "Receipt sync",
		Chat:  &codeChat{Key: "tab-receipt", SessionID: "session-receipt", Name: "Receipt sync"},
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
		Stamp: triggerCaller{Type: triggerCallerCrew, ID: "solo-project"},
		Label: "Planner",
		Chat:  &codeChat{Key: "tab-planner", SessionID: "session-planner", Name: "Planner"},
	}
	otherAgent := triggerLinkCaller{
		Stamp: triggerCaller{Type: triggerCallerCrew, ID: "solo-project"},
		Label: "Other",
		Chat:  &codeChat{Key: "tab-other", SessionID: "session-other", Name: "Other"},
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
		Stamp: triggerCaller{Type: triggerCallerCrew, ID: "solo-livefeed-project"},
		Label: "Planner",
		Chat:  &codeChat{Key: "tab-planner", SessionID: "session-planner", Name: "Planner"},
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
