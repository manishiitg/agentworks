package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

func setupSmartNotifyEnv(t *testing.T, user string, prefs notifyPrefs, devices []notifyDevice) (*StreamingAPI, func() []notifyMessage) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AGENTWORKS_DATA_DIR", dir)
	t.Setenv("AGENTWORKS_STATE_ROOT", dir)
	t.Setenv("AGENTWORKS_LOCAL_MODE", "0")
	resetNotifySmartStateForTest()
	t.Cleanup(resetNotifySmartStateForTest)
	clearFocusForUser := func() {
		notifyFocus.Range(func(k, value any) bool {
			if entry, ok := value.(notifyFocusEntry); ok && entry.user == user {
				notifyFocus.Delete(k)
			}
			return true
		})
	}
	clearFocusForUser()
	t.Cleanup(clearFocusForUser)

	var mu sync.Mutex
	var sent []notifyMessage
	origPush := notifyWebPushFn
	notifyWebPushFn = func(_ context.Context, _ notifyDevice, msg notifyMessage) (int, error) {
		mu.Lock()
		sent = append(sent, msg)
		mu.Unlock()
		return http.StatusCreated, nil
	}
	t.Cleanup(func() { notifyWebPushFn = origPush })

	if err := writeNotifyRecord(notifyRecord{UserID: user, Prefs: prefs, Devices: devices}); err != nil {
		t.Fatalf("writeNotifyRecord: %v", err)
	}
	return &StreamingAPI{}, func() []notifyMessage {
		mu.Lock()
		defer mu.Unlock()
		out := make([]notifyMessage, len(sent))
		copy(out, sent)
		return out
	}
}

func waitForNotifyCount(t *testing.T, getSent func() []notifyMessage, want int, timeout time.Duration) []notifyMessage {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		sent := getSent()
		if len(sent) >= want || time.Now().After(deadline) {
			return sent
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNotifyQuietHoursWindow(t *testing.T) {
	// Overnight window 23:00-08:00 UTC
	overnight := notifyPrefs{QuietStart: "23:00", QuietEnd: "08:00", Timezone: "UTC"}
	if !notifyInQuietHours(overnight, time.Date(2026, 12, 10, 23, 30, 0, 0, time.UTC)) {
		t.Fatal("expected 23:30 UTC to be inside 23:00-08:00")
	}
	if !notifyInQuietHours(overnight, time.Date(2026, 12, 10, 7, 59, 0, 0, time.UTC)) {
		t.Fatal("expected 07:59 UTC to be inside 23:00-08:00")
	}
	if notifyInQuietHours(overnight, time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 08:00 UTC to be outside 23:00-08:00")
	}
	if notifyInQuietHours(overnight, time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 14:00 UTC to be outside 23:00-08:00")
	}

	// Daytime window 13:00-14:00 in Asia/Kolkata (+05:30 => 07:30-08:30 UTC)
	daytime := notifyPrefs{QuietStart: "13:00", QuietEnd: "14:00", Timezone: "Asia/Kolkata"}
	if !notifyInQuietHours(daytime, time.Date(2026, 12, 10, 7, 45, 0, 0, time.UTC)) {
		t.Fatal("expected 07:45 UTC (13:15 IST) to be inside 13:00-14:00 IST")
	}
	if notifyInQuietHours(daytime, time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 09:00 UTC (14:30 IST) to be outside 13:00-14:00 IST")
	}
}

func TestNotifySmartMacActiveDelayedFallbackAndCancel(t *testing.T) {
	origDelay := notifyPhoneFallbackDelay
	notifyPhoneFallbackDelay = 250 * time.Millisecond
	t.Cleanup(func() { notifyPhoneFallbackDelay = origDelay })

	webDev := notifyDevice{ID: "phone-1", Kind: notifyKindWeb, Label: "iPhone · Safari", Sound: true}
	api, getSent := setupSmartNotifyEnv(t, "u-smart", notifyPrefs{}, []notifyDevice{webDev})

	macTrue := true
	// 1. Unanswered needs_you while active on Mac defers, then escalates after delay.
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventNeedsYou,
		session:   "sess-escalate",
		owner:     "u-smart",
		macActive: &macTrue,
		direct: []notifyDirect{{
			user:    "u-smart",
			webOnly: true,
			msg:     notifyMessage{Title: "Backend API needs you", Body: "Approve deploy?", Route: "/projects/p1", Session: "sess-escalate"},
		}},
	})
	if len(getSent()) != 0 {
		t.Fatalf("expected 0 immediate pushes while active on Mac, got %d", len(getSent()))
	}
	sent := waitForNotifyCount(t, getSent, 1, 2*time.Second)
	if len(sent) != 1 || sent[0].Title != "Backend API needs you" {
		t.Fatalf("expected 1 escalated fallback push, got %+v", sent)
	}

	// 2. If user handles/focuses the session before delay, fallback cancels cleanly.
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventNeedsYou,
		session:   "sess-cancel",
		owner:     "u-smart",
		macActive: &macTrue,
		direct: []notifyDirect{{
			user:    "u-smart",
			webOnly: true,
			msg:     notifyMessage{Title: "Design needs you", Body: "Pick color?", Route: "/projects/p1", Session: "sess-cancel"},
		}},
	})
	if !notifyCancelPhoneFallback("u-smart", "sess-cancel", "focused") {
		t.Fatal("expected pending fallback to be cancelled")
	}
	time.Sleep(350 * time.Millisecond)
	if len(getSent()) != 1 {
		t.Fatalf("expected cancelled fallback not to fire, got %d total pushes", len(getSent()))
	}

	// 3. phone_mode=always pushes immediately even when active on Mac.
	if _, err := updateNotifyRecord("u-smart", func(rec *notifyRecord) error {
		rec.Prefs.PhoneMode = string(apicontract.NotifyPhoneModeAlways)
		return nil
	}); err != nil {
		t.Fatalf("updateNotifyRecord: %v", err)
	}
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventNeedsYou,
		session:   "sess-always",
		owner:     "u-smart",
		macActive: &macTrue,
		direct: []notifyDirect{{
			user:    "u-smart",
			webOnly: true,
			msg:     notifyMessage{Title: "Always push", Body: "Immediate", Route: "/projects/p1", Session: "sess-always"},
		}},
	})
	if len(getSent()) != 2 {
		t.Fatalf("expected immediate push under phone_mode=always, got %d total pushes", len(getSent()))
	}

	// 4. phone_mode=approvals_only skips finished turns on phone.
	if _, err := updateNotifyRecord("u-smart", func(rec *notifyRecord) error {
		rec.Prefs.PhoneMode = string(apicontract.NotifyPhoneModeApprovalsOnly)
		return nil
	}); err != nil {
		t.Fatalf("updateNotifyRecord: %v", err)
	}
	macFalse := false
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventFinished,
		session:   "sess-finished-skip",
		owner:     "u-smart",
		macActive: &macFalse,
		direct: []notifyDirect{{
			user:    "u-smart",
			webOnly: true,
			msg:     notifyMessage{Title: "Agent finished", Body: "Done", Route: "/projects/p1", Session: "sess-finished-skip"},
		}},
	})
	if len(getSent()) != 2 {
		t.Fatalf("expected finished push skipped under approvals_only, got %d total pushes", len(getSent()))
	}
}

func TestNotifySmartPhoneActiveMutesMac(t *testing.T) {
	macDev := notifyDevice{ID: "mac-dev-1", Kind: notifyKindMac, Label: "This Mac app", Sound: true}
	api, _ := setupSmartNotifyEnv(t, "u-phone-active", notifyPrefs{}, []notifyDevice{macDev})

	ch, unlisten := notifyStreamListen("mac-dev-1")
	defer unlisten()

	// Mobile phone device is actively focused on a chat -> Mac native banner is muted.
	notifyFocus.Store("phone-focus-1", notifyFocusEntry{user: "u-phone-active", session: "chat-a", at: time.Now(), isMac: false, isMobile: true})
	t.Cleanup(func() { notifyFocus.Delete("phone-focus-1") })

	api.notifyDeliver(context.Background(), "u-phone-active", macDev, notifyJob{event: notifyEventFinished, session: "chat-b"}, notifyMessage{
		Title:   "Agent finished",
		Body:    "Done",
		Route:   "/projects/p1",
		Session: "chat-b",
		Event:   notifyEventFinished,
	})
	select {
	case msg := <-ch:
		t.Fatalf("expected Mac banner to be muted while phone is active, got %+v", msg)
	default:
	}

	// Desktop browser tab focus (isMobile=false) must NOT mute Mac native banners.
	notifyFocus.Store("phone-focus-1", notifyFocusEntry{user: "u-phone-active", session: "chat-a", at: time.Now(), isMac: false, isMobile: false})
	api.notifyDeliver(context.Background(), "u-phone-active", macDev, notifyJob{event: notifyEventFinished, session: "chat-b"}, notifyMessage{
		Title:   "Desktop tab open",
		Body:    "Still reaches Mac",
		Route:   "/projects/p1",
		Session: "chat-b",
		Event:   notifyEventFinished,
	})
	select {
	case msg := <-ch:
		if msg.Title != "Desktop tab open" {
			t.Fatalf("unexpected desktop-tab message: %+v", msg)
		}
	default:
		t.Fatal("expected desktop browser focus not to mute Mac native banner")
	}

	// Restore mobile focus for urgent bypass check.
	notifyFocus.Store("phone-focus-1", notifyFocusEntry{user: "u-phone-active", session: "chat-a", at: time.Now(), isMac: false, isMobile: true})

	// Urgent messages still reach Mac even when phone is active.
	api.notifyDeliver(context.Background(), "u-phone-active", macDev, notifyJob{event: notifyEventNeedsYou, session: "chat-b"}, notifyMessage{
		Title:   "Urgent task",
		Body:    "Action needed",
		Route:   "/projects/p1",
		Session: "chat-b",
		Event:   notifyEventNeedsYou,
		Urgent:  true,
	})
	select {
	case msg := <-ch:
		if msg.Title != "Urgent task" {
			t.Fatalf("unexpected urgent message: %+v", msg)
		}
	default:
		t.Fatal("expected urgent message to bypass phone_active mute on Mac")
	}
}

func TestNotifySmartFinishedBurstCoalescing(t *testing.T) {
	origGap := notifyFinishedCoalesceGap
	origWin := notifyFinishedCoalesceWindow
	notifyFinishedCoalesceGap = 5 * time.Second
	notifyFinishedCoalesceWindow = 40 * time.Millisecond
	t.Cleanup(func() {
		notifyFinishedCoalesceGap = origGap
		notifyFinishedCoalesceWindow = origWin
	})

	webDev := notifyDevice{ID: "phone-batch", Kind: notifyKindWeb, Label: "iPhone · Safari", Sound: true}
	api, getSent := setupSmartNotifyEnv(t, "u-batch", notifyPrefs{}, []notifyDevice{webDev})

	macFalse := false
	sendFinished := func(session, title string) {
		api.notifySend(context.Background(), notifyJob{
			event:     notifyEventFinished,
			session:   session,
			owner:     "u-batch",
			macActive: &macFalse,
			direct: []notifyDirect{{
				user:    "u-batch",
				webOnly: true,
				msg:     notifyMessage{Title: title, Body: "Done.", Route: "/projects/p1", Session: session},
			}},
		})
	}

	// First finished turn sends immediately.
	sendFinished("s-1", "Alpha finished · Work")
	if len(getSent()) != 1 {
		t.Fatalf("expected first finished turn to send immediately, got %d", len(getSent()))
	}

	// Two more within the gap coalesce into ONE summary push.
	sendFinished("s-2", "Beta finished · Work")
	sendFinished("s-3", "Gamma finished · Work")
	if len(getSent()) != 1 {
		t.Fatalf("expected subsequent finished turns to buffer, got %d", len(getSent()))
	}
	sent := waitForNotifyCount(t, getSent, 2, 2*time.Second)
	if len(sent) != 2 {
		t.Fatalf("expected 1 coalesced summary push after window (2 total), got %d: %+v", len(sent), sent)
	}
	if sent[1].Title != "2 agents finished" || !strings.Contains(sent[1].Body, "Beta") || !strings.Contains(sent[1].Body, "Gamma") {
		t.Fatalf("unexpected coalesced summary payload: %+v", sent[1])
	}
}

func TestNotifySmartSingleRoutingDecisionNoMutualSuppression(t *testing.T) {
	macDev := notifyDevice{ID: "mac-route-1", Kind: notifyKindMac, Label: "This Mac app", Sound: true}
	webDev := notifyDevice{ID: "phone-route-1", Kind: notifyKindWeb, Label: "iPhone · Safari", Sound: true}
	api, getSent := setupSmartNotifyEnv(t, "u-route", notifyPrefs{}, []notifyDevice{macDev, webDev})

	macCh, unlisten := notifyStreamListen("mac-route-1")
	defer unlisten()

	// 1. Both Mac active AND real mobile phone active on another chat -> Mac muted, phone STILL receives alert immediately.
	notifyFocus.Store("phone-route-1", notifyFocusEntry{user: "u-route", session: "chat-a", at: time.Now(), isMac: false, isMobile: true})
	t.Cleanup(func() { notifyFocus.Delete("phone-route-1") })

	macTrue := true
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventFinished,
		session:   "chat-b",
		owner:     "u-route",
		macActive: &macTrue,
		direct: []notifyDirect{{
			user: "u-route",
			msg:  notifyMessage{Title: "Builder finished", Body: "Done", Route: "/projects/p1", Session: "chat-b"},
		}},
	})
	select {
	case msg := <-macCh:
		t.Fatalf("expected Mac to be muted while mobile phone is active, got %+v", msg)
	default:
	}
	if sent := getSent(); len(sent) != 1 || sent[0].Title != "Builder finished" {
		t.Fatalf("expected phone to receive alert instead of mutual suppression, got %+v", sent)
	}

	// 2. Mobile phone active, but phone is ineligible (approvals_only on finished event) -> Mac MUST receive alert.
	if _, err := updateNotifyRecord("u-route", func(rec *notifyRecord) error {
		rec.Prefs.PhoneMode = string(apicontract.NotifyPhoneModeApprovalsOnly)
		return nil
	}); err != nil {
		t.Fatalf("updateNotifyRecord: %v", err)
	}
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventFinished,
		session:   "chat-c",
		owner:     "u-route",
		macActive: &macTrue,
		direct: []notifyDirect{{
			user: "u-route",
			msg:  notifyMessage{Title: "QA finished", Body: "All green", Route: "/projects/p1", Session: "chat-c"},
		}},
	})
	select {
	case msg := <-macCh:
		if msg.Title != "QA finished" {
			t.Fatalf("unexpected Mac message: %+v", msg)
		}
	default:
		t.Fatal("expected Mac to deliver when phone is ineligible under approvals_only")
	}
	if len(getSent()) != 1 {
		t.Fatalf("expected phone not to receive finished under approvals_only, got %d", len(getSent()))
	}

	// 3. Mac active, no phone active, but Mac stream is OFFLINE -> phone receives alert instead of dropping both.
	notifyFocus.Delete("phone-route-1")
	unlisten() // Mac stream now offline
	if _, err := updateNotifyRecord("u-route", func(rec *notifyRecord) error {
		rec.Prefs.PhoneMode = string(apicontract.NotifyPhoneModeAwayOnly)
		return nil
	}); err != nil {
		t.Fatalf("updateNotifyRecord: %v", err)
	}
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventNeedsYou,
		session:   "chat-d",
		owner:     "u-route",
		macActive: &macTrue,
		direct: []notifyDirect{{
			user: "u-route",
			msg:  notifyMessage{Title: "Needs approval", Body: "Run deploy?", Route: "/projects/p1", Session: "chat-d"},
		}},
	})
	if sent := getSent(); len(sent) != 2 || sent[1].Title != "Needs approval" {
		t.Fatalf("expected offline Mac to fall through to phone immediately, got %+v", sent)
	}
}

func TestNotifyFocusDistinguishesMobileFromDesktopBrowser(t *testing.T) {
	webDev := notifyDevice{ID: "desk-browser-1", Kind: notifyKindWeb, Label: "Chrome on macOS", Sound: true}
	api, _ := setupSmartNotifyEnv(t, "u-focus-kind", notifyPrefs{}, []notifyDevice{webDev})
	t.Cleanup(func() {
		notifyFocus.Delete("desk-browser-1")
		notifyFocus.Delete("mobile-browser-1")
	})

	postFocus := func(device, session, clientHeader, ua string) {
		t.Helper()
		body, _ := json.Marshal(apicontract.NotifyFocusRequest{Device: device, Session: session})
		req := httptest.NewRequest(http.MethodPost, "/api/notifications/focus", strings.NewReader(string(body)))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "u-focus-kind", Username: "u-focus-kind"}))
		if clientHeader != "" {
			req.Header.Set("X-AgentWorks-Client", clientHeader)
		}
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		rec := httptest.NewRecorder()
		api.handleNotifyFocus(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("handleNotifyFocus(%s) status=%d", device, rec.Code)
		}
	}

	postFocus("desk-browser-1", "sess-1", "desktop", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/130.0")
	if notifyUserActiveOnPhone("u-focus-kind") {
		t.Fatal("desktop browser focus must not mark user active on phone")
	}

	postFocus("mobile-browser-1", "sess-1", "mobile", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile/15E148")
	if !notifyUserActiveOnPhone("u-focus-kind") {
		t.Fatal("mobile client focus must mark user active on phone")
	}
}

func TestNotifySmartDelayedNotificationsRecheckAccess(t *testing.T) {
	origDelay := notifyPhoneFallbackDelay
	origGap := notifyFinishedCoalesceGap
	origWin := notifyFinishedCoalesceWindow
	notifyPhoneFallbackDelay = 40 * time.Millisecond
	notifyFinishedCoalesceGap = 5 * time.Second
	notifyFinishedCoalesceWindow = 40 * time.Millisecond
	t.Cleanup(func() {
		notifyPhoneFallbackDelay = origDelay
		notifyFinishedCoalesceGap = origGap
		notifyFinishedCoalesceWindow = origWin
	})

	webDev := notifyDevice{ID: "phone-revoked", Kind: notifyKindWeb, Label: "iPhone · Safari", Sound: true}
	api, getSent := setupSmartNotifyEnv(t, "teammate-1", notifyPrefs{Chats: "all"}, []notifyDevice{webDev})

	// 1. Delayed fallback for another user's chat whose access is revoked (notifyCanSee=false) must NOT deliver.
	notifySchedulePhoneFallback(
		api,
		"teammate-1",
		"sess-revoked-fallback",
		notifyEventNeedsYou,
		notifyMessage{Title: "Secret Agent needs you", Body: "Private prompt", Route: "/projects/p-secret", Session: "sess-revoked-fallback"},
		notifyChatScope{chatScoped: true, chatOwner: "owner-1"},
	)
	time.Sleep(100 * time.Millisecond)
	if sent := getSent(); len(sent) != 0 {
		t.Fatalf("expected revoked delayed fallback to be skipped, got %+v", sent)
	}

	// 2. Coalesced finished batch containing one revoked chat and one own chat must omit the revoked chat.
	// Prime lastSentAt with an initial finished item so subsequent items enter the coalesce batch.
	macFalse := false
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventFinished,
		session:   "sess-prime",
		owner:     "teammate-1",
		macActive: &macFalse,
		direct: []notifyDirect{{
			user:    "teammate-1",
			webOnly: true,
			msg:     notifyMessage{Title: "Prime finished", Body: "Done", Route: "/projects/p1", Session: "sess-prime"},
		}},
	})
	if len(getSent()) != 1 {
		t.Fatalf("expected priming finished push, got %d", len(getSent()))
	}

	if !notifyTryCoalesceWebFinished(
		api,
		"teammate-1",
		notifyJob{event: notifyEventFinished, session: "sess-revoked-batch", owner: "owner-1"},
		notifyMessage{Title: "Revoked Secret Agent finished", Body: "Confidential", Route: "/projects/p-secret", Session: "sess-revoked-batch"},
		notifyChatScope{chatScoped: true, chatOwner: "owner-1"},
	) {
		t.Fatal("expected revoked item to enter coalesce batch")
	}
	if !notifyTryCoalesceWebFinished(
		api,
		"teammate-1",
		notifyJob{event: notifyEventFinished, session: "sess-own-batch", owner: "teammate-1"},
		notifyMessage{Title: "My Own Agent finished", Body: "All done", Route: "/projects/p-own", Session: "sess-own-batch"},
		notifyChatScope{chatScoped: true, chatOwner: "teammate-1"},
	) {
		t.Fatal("expected own item to enter coalesce batch")
	}

	sent := waitForNotifyCount(t, getSent, 2, 2*time.Second)
	if len(sent) != 2 {
		t.Fatalf("expected 1 filtered batch push (2 total), got %d: %+v", len(sent), sent)
	}
	if strings.Contains(sent[1].Title, "Revoked") || strings.Contains(sent[1].Body, "Revoked") || strings.Contains(sent[1].Title, "2 agents") {
		t.Fatalf("revoked chat leaked into delayed summary: %+v", sent[1])
	}
	if sent[1].Title != "My Own Agent finished" {
		t.Fatalf("expected only still-accessible own chat to be sent, got %+v", sent[1])
	}
}

func TestNotifySmartTeamNeedPerRequestCancelAndPendingCheck(t *testing.T) {
	origDelay := notifyPhoneFallbackDelay
	notifyPhoneFallbackDelay = 60 * time.Millisecond
	t.Cleanup(func() { notifyPhoneFallbackDelay = origDelay })

	webDev := notifyDevice{ID: "phone-need", Kind: notifyKindWeb, Label: "iPhone · Safari", Sound: true}
	macDev := notifyDevice{ID: "mac-need", Kind: notifyKindMac, Label: "This Mac app", Sound: true}
	api, getSent := setupSmartNotifyEnv(t, "u-need", notifyPrefs{}, []notifyDevice{macDev, webDev})

	// Keep Mac stream online so macActive defers phone fallback.
	_, unlisten := notifyStreamListen("mac-need")
	defer unlisten()

	// Seed two open solo Needs-you requests in the same project in the message store.
	now := time.Now().UTC()
	makeConv := func(inboxID, reqID, title string, answered bool) agentConversation {
		msgs := []agentMessage{{
			ID:          reqID,
			Sequence:    1,
			From:        0,
			SentAt:      now,
			DeliveredAt: now,
			MessageType: "request",
			Delivery:    "delivered",
			TeamRequest: true,
			Title:       title,
			Text:        "Please approve",
			Buttons:     []string{"Approve", "Decline"},
			ExpiresAt:   now.Add(time.Hour),
		}}
		if answered {
			msgs = append(msgs, agentMessage{
				ID:          "reply-" + reqID,
				Sequence:    2,
				From:        1,
				SentAt:      now,
				DeliveredAt: now,
				MessageType: "notification",
				Delivery:    "delivered",
				ReplyStatus: "done",
				TaskReplyTo: reqID,
				Text:        "Approved",
			})
		}
		return agentConversation{
			ID: inboxID,
			Endpoints: [2]agentMessageEndpoint{
				{Kind: triggerCallerCrew, ID: "proj-1", UserID: "u-need", Label: "Builder"},
				{Kind: agentSoloPersonKind, ID: "proj-1", UserID: "u-need", Label: "Owner"},
			},
			Messages: msgs,
			Next:     len(msgs),
		}
	}
	store := agentMessageStore{
		Conversations: []agentConversation{
			makeConv("inbox-1", "req-open", "Deploy prod?", false),
			makeConv("inbox-2", "req-answered", "Run migration?", true),
		},
	}
	if err := saveAgentMessageStore(context.Background(), store); err != nil {
		t.Fatalf("saveAgentMessageStore: %v", err)
	}

	macTrue := true
	// Schedule fallbacks for BOTH requests in the same project — distinct per-request keys!
	api.notifySend(context.Background(), notifyJob{
		event:      notifyEventNeedsYou,
		session:    notifyTeamNeedSession("proj-1", "req-open"),
		owner:      "u-need",
		macActive:  &macTrue,
		teamNeedID: "req-open",
		direct: []notifyDirect{{
			user: "u-need",
			msg:  notifyMessage{Title: "Open request", Body: "Tap", Route: "/projects/proj-1?mobile_tab=needs", Session: notifyTeamNeedSession("proj-1", "req-open")},
		}},
	})
	api.notifySend(context.Background(), notifyJob{
		event:      notifyEventNeedsYou,
		session:    notifyTeamNeedSession("proj-1", "req-answered"),
		owner:      "u-need",
		macActive:  &macTrue,
		teamNeedID: "req-answered",
		direct: []notifyDirect{{
			user: "u-need",
			msg:  notifyMessage{Title: "Already answered request", Body: "Tap", Route: "/projects/proj-1?mobile_tab=needs", Session: notifyTeamNeedSession("proj-1", "req-answered")},
		}},
	})

	// Even without cancelling req-answered's timer, delivery-time pending check must skip it while req-open still fires.
	sent := waitForNotifyCount(t, getSent, 1, 2*time.Second)
	if len(sent) != 1 || sent[0].Title != "Open request" {
		t.Fatalf("expected only still-open request to fire delayed alert, got %+v", sent)
	}

	// Answering via answerAgentSoloRequest cancels the timer immediately so 0 delayed alerts fire.
	api.notifySend(context.Background(), notifyJob{
		event:      notifyEventNeedsYou,
		session:    notifyTeamNeedSession("proj-1", "req-open"),
		owner:      "u-need",
		macActive:  &macTrue,
		teamNeedID: "req-open",
		direct: []notifyDirect{{
			user: "u-need",
			msg:  notifyMessage{Title: "Will be answered", Body: "Tap", Route: "/projects/proj-1?mobile_tab=needs", Session: notifyTeamNeedSession("proj-1", "req-open")},
		}},
	})
	if _, err := api.answerAgentSoloRequest(context.Background(), "u-need", "req-open", "Approve", ""); err != nil {
		t.Fatalf("answerAgentSoloRequest: %v", err)
	}
	time.Sleep(120 * time.Millisecond)
	if len(getSent()) != 1 {
		t.Fatalf("expected answered solo request not to trigger delayed phone alert, got %+v", getSent())
	}
}

func TestNotifySettingsUpdatePhoneModeAndQuietHours(t *testing.T) {
	api, _ := setupSmartNotifyEnv(t, "u-prefs", notifyPrefs{}, nil)
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "u-prefs"})

	// Save valid phone_mode + quiet hours + timezone.
	req := httptest.NewRequest(http.MethodPut, "/api/notifications", strings.NewReader(`{"phone_mode":"approvals_only","quiet_start":"23:00","quiet_end":"07:30","timezone":"Asia/Kolkata"}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	api.handleNotifications(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/notifications returned %d: %s", rec.Code, rec.Body.String())
	}
	var got apicontract.NotifySettings
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if got.PhoneMode != apicontract.NotifyPhoneModeApprovalsOnly || got.QuietStart != "23:00" || got.QuietEnd != "07:30" || got.Timezone != "Asia/Kolkata" {
		t.Fatalf("unexpected saved settings: %+v", got)
	}

	// Invalid quiet_start rejected with 400.
	badReq := httptest.NewRequest(http.MethodPut, "/api/notifications", strings.NewReader(`{"quiet_start":"25:99"}`)).WithContext(ctx)
	badRec := httptest.NewRecorder()
	api.handleNotifications(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid quiet_start, got %d", badRec.Code)
	}
}

type blockingUserDirectoryStub struct {
	delay time.Duration
	mu    sync.Mutex
	calls int
}

func (s *blockingUserDirectoryStub) record() {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
}

func (s *blockingUserDirectoryStub) Version(context.Context) (string, error) {
	s.record()
	return "1", nil
}

func (s *blockingUserDirectoryStub) Load(context.Context) (*userDirectory, string, error) {
	s.record()
	return &userDirectory{}, "1", nil
}

func (s *blockingUserDirectoryStub) Save(context.Context, *userDirectory) error {
	s.record()
	return nil
}

func TestNotifySmartScheduleDoesNotBlockOnUserDirectoryStore(t *testing.T) {
	origDelay := notifyPhoneFallbackDelay
	origGap := notifyFinishedCoalesceGap
	origWin := notifyFinishedCoalesceWindow
	notifyPhoneFallbackDelay = 120 * time.Millisecond
	notifyFinishedCoalesceGap = 5 * time.Second
	notifyFinishedCoalesceWindow = 120 * time.Millisecond
	t.Cleanup(func() {
		notifyPhoneFallbackDelay = origDelay
		notifyFinishedCoalesceGap = origGap
		notifyFinishedCoalesceWindow = origWin
	})

	stub := &blockingUserDirectoryStub{delay: 300 * time.Millisecond}
	prevStore := userDirectoryStore
	userDirectoryStore = stub
	t.Cleanup(func() { userDirectoryStore = prevStore })

	webDev := notifyDevice{ID: "phone-noblock", Kind: notifyKindWeb, Label: "iPhone · Safari", Sound: true}
	api, getSent := setupSmartNotifyEnv(t, "u-noblock", notifyPrefs{}, []notifyDevice{webDev})

	macTrue := true
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventNeedsYou,
		session:   "sess-noblock",
		owner:     "u-noblock",
		macActive: &macTrue,
		direct: []notifyDirect{{
			user:    "u-noblock",
			webOnly: true,
			msg:     notifyMessage{Title: "Builder needs you", Body: "Approve?", Route: "/projects/p1", Session: "sess-noblock"},
		}},
	})
	if len(getSent()) != 0 {
		t.Fatalf("expected 0 immediate pushes while deferred, got %d", len(getSent()))
	}
	if !notifyCancelPhoneFallback("u-noblock", "sess-noblock", "focused") {
		t.Fatal("expected deferred fallback to be cancelled before firing")
	}

	// Finished burst coalescing must also avoid blocking userDirectoryStore lookups after arming its timer.
	// Prime the burst window first (immediate send), then reset stub counter before testing the coalesced timer path.
	macFalse := false
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventFinished,
		session:   "sess-nb-1",
		owner:     "u-noblock",
		macActive: &macFalse,
		direct: []notifyDirect{{
			user:    "u-noblock",
			webOnly: true,
			msg:     notifyMessage{Title: "First finished", Body: "Done", Route: "/projects/p1", Session: "sess-nb-1"},
		}},
	})
	stub.mu.Lock()
	stub.calls = 0
	stub.mu.Unlock()
	api.notifySend(context.Background(), notifyJob{
		event:     notifyEventFinished,
		session:   "sess-nb-2",
		owner:     "u-noblock",
		macActive: &macFalse,
		direct: []notifyDirect{{
			user:    "u-noblock",
			webOnly: true,
			msg:     notifyMessage{Title: "Second finished", Body: "Done", Route: "/projects/p1", Session: "sess-nb-2"},
		}},
	})
	if len(getSent()) != 1 {
		t.Fatalf("expected second finished turn to buffer without firing immediately, got %d", len(getSent()))
	}

	stub.mu.Lock()
	calls := stub.calls
	stub.mu.Unlock()
	if calls != 0 {
		t.Fatalf("expected 0 userDirectoryStore calls on notification timer schedule/cancel paths, got %d", calls)
	}
}

// An open chat re-sends its focus every minute. Those repeats filled the server log (PLAT-746-2041): they must stay
// quiet but still keep the focus fresh, and every focus or chat change must still be logged, by user ID.
func TestNotifyFocusLogsChangesNotHeartbeats(t *testing.T) {
	const user, device = "u-focus-log", "focus-log-device"
	api, _ := setupSmartNotifyEnv(t, user, notifyPrefs{}, nil)
	logOnChangeLast.Delete("notify_focus|" + user + "|" + device)
	t.Cleanup(func() { logOnChangeLast.Delete("notify_focus|" + user + "|" + device) })
	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	post := func(session string) {
		t.Helper()
		body, _ := json.Marshal(apicontract.NotifyFocusRequest{Device: device, Session: session})
		req := httptest.NewRequest(http.MethodPost, "/api/notifications/focus", bytes.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user, Username: "person@example.com"}))
		rec := httptest.NewRecorder()
		api.handleNotifyFocus(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("focus status=%d", rec.Code)
		}
	}
	lines := func() int { return strings.Count(buf.String(), "[NOTIFY_FOCUS] user="+user+" ") }

	post("chat-a")
	notifyFocus.Store(device, notifyFocusEntry{user: user, session: "chat-a", at: time.Now().Add(-notifyFocusTTL)})
	post("chat-a")
	if got := lines(); got != 1 {
		t.Fatalf("an unchanged focus logged again: %d lines", got)
	}
	if !notifyFocused(device, user, "chat-a", false) {
		t.Fatal("a quiet repeat must still keep the focus fresh")
	}
	post("chat-b")
	post("")
	post("chat-b")
	if got := lines(); got != 4 {
		t.Fatalf("want a line for each chat and focus change, got %d: %s", got, buf.String())
	}
}
