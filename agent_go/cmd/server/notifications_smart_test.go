package server

import (
	"context"
	"encoding/json"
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
	t.Setenv("AGENTWORKS_DATA_DIR", t.TempDir())
	t.Setenv("AGENTWORKS_LOCAL_MODE", "0")
	resetNotifySmartStateForTest()
	t.Cleanup(resetNotifySmartStateForTest)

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
	time.Sleep(400 * time.Millisecond)
	sent := getSent()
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

	// Phone device is actively focused on a chat -> Mac native banner is muted.
	notifyFocus.Store("phone-focus-1", notifyFocusEntry{user: "u-phone-active", session: "chat-a", at: time.Now(), isMac: false})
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
	time.Sleep(90 * time.Millisecond)
	sent := getSent()
	if len(sent) != 2 {
		t.Fatalf("expected 1 coalesced summary push after window (2 total), got %d: %+v", len(sent), sent)
	}
	if sent[1].Title != "2 agents finished" || !strings.Contains(sent[1].Body, "Beta") || !strings.Contains(sent[1].Body, "Gamma") {
		t.Fatalf("unexpected coalesced summary payload: %+v", sent[1])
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
