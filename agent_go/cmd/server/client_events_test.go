package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientEventAcceptsNotifyOpenTiming(t *testing.T) {
	if !clientEventKinds["notify_open"] {
		t.Fatalf("expected notify_open to be in clientEventKinds")
	}
	for _, detail := range []string{
		"mode=spa_chat_hit,ms=14,tab=1,ev=42",
		"mode=spa_route,ms=85,tab=0,ev=0",
		"mode=spa_needs,ms=7",
	} {
		if !clientEventDetail.MatchString(detail) {
			t.Fatalf("expected clientEventDetail to allow %q", detail)
		}
	}
}

// PLAT-746-2041: repeating third-party browser extension unhandled rejections flooded CLIENT_EVENT with raw client
// messages and stacks. screen_error must classify into a safe reason/signature, avoid raw client text, and log first
// occurrences and changes via logOnChange while suppressing unchanged repeats.
func TestClientEventScreenErrorClassifiesAndDeduplicatesViaLogOnChange(t *testing.T) {
	const user = "u-screen-err-log"
	const ua = "Mozilla/5.0 Chrome/130.0.0.0"
	device := clientDeviceClass(ua)

	extSummary := summarizeScreenError(
		"unhandledrejection",
		"/projects/5b758c07-3853-413f-b972-181e0883c7b9",
		"Cannot read properties of undefined (reading 'EXT_PROP')",
		"at b (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:761)\nat XMLHttpRequest.onreadystatechange (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:2598)",
	)
	extSummaryAlt := summarizeScreenError(
		"unhandledrejection",
		"/projects/99999999-1111-2222-3333-444444444444",
		"Cannot read properties of undefined (reading 'EXT_PROP')",
		"at b (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:761)\nat T (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:1442)",
	)
	if extSummary.Reason != "browser_extension" || extSummary.Origin != "extension" || extSummary.Frame != "extension" || extSummary.Route != "/projects/:id" {
		t.Fatalf("unexpected extension summary: %+v", extSummary)
	}
	if extSummary.Signature != extSummaryAlt.Signature {
		t.Fatalf("expected stable signature across extension frame variants: %q vs %q", extSummary.Signature, extSummaryAlt.Signature)
	}

	appSummary := summarizeScreenError(
		"react",
		"/projects/27f337a7-2cdc-409c-b54e-62446fdda462",
		"Cannot read properties of undefined (reading 'length')",
		"components: SidebarNavigation < ProjectMenu < DesktopConnections < AppSidebar\nat SidebarNavigation (http://127.0.0.1:51733/src/components/workspace/SidebarNavigation.tsx?t=1797409653646:119:39)",
	)
	if appSummary.Reason != "type_error" || appSummary.Origin != "app" || appSummary.Component != "SidebarNavigation<ProjectMenu<DesktopConnections" || appSummary.Frame != "SidebarNavigation.tsx:119" {
		t.Fatalf("unexpected app summary: %+v", appSummary)
	}

	keys := []string{
		"client_screen_error|" + user + "|" + device + "|" + extSummary.Detail + "|" + extSummary.Signature,
		"client_screen_error|" + user + "|" + device + "|" + appSummary.Detail + "|" + appSummary.Signature,
	}
	for _, k := range keys {
		logOnChangeLast.Delete(k)
	}
	t.Cleanup(func() {
		for _, k := range keys {
			logOnChangeLast.Delete(k)
		}
		clientEventBudget.Lock()
		delete(clientEventBudget.window, user)
		delete(clientEventBudget.count, user)
		clientEventBudget.Unlock()
	})

	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	post := func(payload map[string]string) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/client-events", bytes.NewReader(raw))
		req.Header.Set("User-Agent", ua)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: user, Username: "person@example.com"}))
		rec := httptest.NewRecorder()
		handleClientEvent(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	extPayload := map[string]string{
		"kind":    "screen_error",
		"detail":  "unhandledrejection",
		"route":   "/projects/5b758c07-3853-413f-b972-181e0883c7b9",
		"message": "Cannot read properties of undefined (reading 'EXT_PROP')",
		"stack":   "at b (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:761)\nat XMLHttpRequest.onreadystatechange (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:2598)",
	}
	// First occurrence logs; immediate repeat and variant stack with same signature stay quiet.
	post(extPayload)
	post(extPayload)
	post(map[string]string{
		"kind":    "screen_error",
		"detail":  "unhandledrejection",
		"route":   "/projects/99999999-1111-2222-3333-444444444444",
		"message": "Cannot read properties of undefined (reading 'EXT_PROP')",
		"stack":   "at b (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:761)\nat T (chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/executors/200.js:1:1442)",
	})
	if got := strings.Count(buf.String(), "kind=screen_error"); got != 1 {
		t.Fatalf("expected 1 line after repeated extension error, got %d:\n%s", got, buf.String())
	}

	// Route change for the same signature logs the change.
	extPayload["route"] = "/settings"
	post(extPayload)
	if got := strings.Count(buf.String(), "kind=screen_error"); got != 2 {
		t.Fatalf("expected route change to log, got %d:\n%s", got, buf.String())
	}

	// Distinct app error logs immediately without raw message/stack text.
	post(map[string]string{
		"kind":    "screen_error",
		"detail":  "react",
		"route":   "/projects/27f337a7-2cdc-409c-b54e-62446fdda462",
		"message": "Cannot read properties of undefined (reading 'length')",
		"stack":   "components: SidebarNavigation < ProjectMenu < DesktopConnections\nat SidebarNavigation (http://127.0.0.1:51733/src/components/workspace/SidebarNavigation.tsx?t=1797409653646:119:39)",
	})
	logged := buf.String()
	if got := strings.Count(logged, "kind=screen_error"); got != 3 {
		t.Fatalf("expected 3 total lines, got %d:\n%s", got, logged)
	}
	for _, forbidden := range []string{"EXT_PROP", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "message=", "stack=", "5b758c07", "27f337a7", "127.0.0.1"} {
		if strings.Contains(logged, forbidden) {
			t.Fatalf("raw client text %q leaked into screen_error log:\n%s", forbidden, logged)
		}
	}
	for _, required := range []string{"reason=browser_extension", "reason=type_error", "frame=SidebarNavigation.tsx:119", "sig="} {
		if !strings.Contains(logged, required) {
			t.Fatalf("expected %q in log:\n%s", required, logged)
		}
	}
}

// PLAT-746-2041: forwarded Mac screen_error lines (including legacy lines with raw message=/stack=) must never write
// raw client text into [MAC_LOG] and must deduplicate unchanged repeats through logOnChange.
func TestCrewRelayMacLogSanitizesAndDeduplicatesForwardedScreenErrors(t *testing.T) {
	sock := &crewMacSocket{
		owner:  "u-mac-screen-err",
		device: "dev-mac-screen-err",
		name:   "Laptop",
		twins:  map[string]string{},
	}
	legacyA := `mac_at=09:58:52 [CLIENT_EVENT] username=user device=desktop/chrome project=- kind=screen_error detail=react route="/d/abc1234567" message="Failed to execute 'removeChild' on 'Node': The node to be removed is not a child of this node." stack="components: ReportPage < DashboardShortLink < Suspense < AuthWrapper | at removeChildFromContainer (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=56215aab:15921:128)"`
	legacyARepeat := `mac_at=09:59:10 [CLIENT_EVENT] username=user device=desktop/chrome project=- kind=screen_error detail=react route="/d/zzz9999999" message="Failed to execute 'removeChild' on 'Node': The node to be removed is not a child of this node." stack="components: ReportPage < DashboardShortLink < Suspense < AuthWrapper | at removeChildFromContainer (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=deadbeef:15921:128)"`
	legacyB := `mac_at=09:58:55 [CLIENT_EVENT] username=user device=desktop/app project=- kind=screen_error detail=react route="/projects/27f337a7-2cdc-409c-b54e-62446fdda462" message="Failed to execute 'removeChild' on 'Node': The node to be removed is not a child of this node." stack="components: WorkspaceProjectsProvider < ScopedTeamInvites < TeamInviteProvider | at removeChildFromContainer (http://127.0.0.1:51733/node_modules/.vite/deps/react-dom_client.js?v=56215aab:15921:128)"`

	_, sumA, okA := parseForwardedScreenError(legacyA)
	_, sumB, okB := parseForwardedScreenError(legacyB)
	if !okA || !okB {
		t.Fatalf("expected legacy screen_error lines to parse: okA=%v okB=%v", okA, okB)
	}
	keys := []string{
		"mac_screen_error|" + sock.device + "|" + sumA.Detail + "|" + sumA.Signature,
		"mac_screen_error|" + sock.device + "|" + sumB.Detail + "|" + sumB.Signature,
	}
	for _, k := range keys {
		logOnChangeLast.Delete(k)
	}
	t.Cleanup(func() {
		for _, k := range keys {
			logOnChangeLast.Delete(k)
		}
	})

	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	crewRelayMacLog(sock, []string{legacyA, legacyARepeat, legacyB})

	// An already-sanitized Mac screen_error line with the same signature must also deduplicate cleanly.
	alreadySafeA := `mac_at=10:00:01 [CLIENT_EVENT] username=user device=desktop/chrome project=- kind=screen_error detail=react reason=` + sumA.Reason + ` origin=` + sumA.Origin + ` route=` + sumA.Route + ` component=` + sumA.Component + ` frame=` + sumA.Frame + ` sig=` + sumA.Signature
	crewRelayMacLog(sock, []string{alreadySafeA})

	logged := buf.String()
	if got := strings.Count(logged, "[MAC_LOG]"); got != 2 {
		t.Fatalf("expected 2 deduplicated [MAC_LOG] screen_error lines, got %d:\n%s", got, logged)
	}
	for _, forbidden := range []string{"Failed to execute", "removeChild' on 'Node", "message=", "stack=", "abc1234567", "127.0.0.1", "mac_at="} {
		if strings.Contains(logged, forbidden) {
			t.Fatalf("raw or volatile text %q leaked into forwarded [MAC_LOG]:\n%s", forbidden, logged)
		}
	}
	for _, required := range []string{
		"reason=dom_mutation",
		"origin=vendor",
		"route=/d/:id",
		"route=/projects/:id",
		"component=ReportPage<DashboardShortLink<Suspense",
		"component=WorkspaceProjectsProvider<ScopedTeamInvites<TeamInviteProvider",
		"frame=removeChildFromContainer",
	} {
		if !strings.Contains(logged, required) {
			t.Fatalf("expected %q in forwarded [MAC_LOG]:\n%s", required, logged)
		}
	}
}
