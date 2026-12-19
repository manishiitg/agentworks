package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Team health 19 Dec: Team-tab reads through the server connection waited up to the 6 s header limit while the
// server answered in under 135 ms, and the log could not say which step waited. A slow or timed-out proxied read
// logs its connection steps once; a fast read stays quiet.
func TestDesktopProxyStepsLogSlowAndTimedOutReadsOnly(t *testing.T) {
	logs := captureLogs(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			time.Sleep(150 * time.Millisecond)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	previous := desktopProxySlowAfter
	t.Cleanup(func() { desktopProxySlowAfter = previous })

	get := func(client *http.Client, path string) (*http.Response, error, *desktopProxySteps) {
		ctx, steps := traceDesktopProxy(t.Context())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
		resp, err := client.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		return resp, err, steps
	}

	desktopProxySlowAfter = time.Second
	resp, err, steps := get(server.Client(), "/fast")
	if err != nil {
		t.Fatal(err)
	}
	steps.logIfSlow("conn-test", "/api/crew-teams/11111111-2222-3333-4444-555555555555/tab", resp.StatusCode, nil)
	if strings.Contains(logs.String(), "event=proxy_steps") {
		t.Fatalf("a fast read must stay quiet: %s", logs.String())
	}

	desktopProxySlowAfter = 50 * time.Millisecond
	resp, err, steps = get(server.Client(), "/slow")
	if err != nil {
		t.Fatal(err)
	}
	steps.logIfSlow("conn-test", "/api/crew-teams/11111111-2222-3333-4444-555555555555/tab", resp.StatusCode, nil)
	line := logs.String()
	for _, want := range []string{"event=proxy_steps", "connection=conn-test", "status=200", "got_first_byte=true", "reason=slow"} {
		if !strings.Contains(line, want) {
			t.Fatalf("slow read line missing %q: %s", want, line)
		}
	}

	timeoutClient := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Millisecond}}
	_, err, steps = get(timeoutClient, "/slow")
	if err == nil {
		t.Fatal("expected a header timeout")
	}
	steps.logIfSlow("conn-test", "/api/crew-teams/x/terminal-agents", 0, err)
	if !strings.Contains(logs.String(), "got_first_byte=false reason=timeout") {
		t.Fatalf("timed-out read must log reason=timeout: %s", logs.String())
	}
}

// Team health 19 Dec: Team onboarding state took p50 461 / p95 927 ms with no step timing.
func TestTeamOnboardingStepsLogOnlySlowAnswers(t *testing.T) {
	logs := captureLogs(t)
	previous := teamOnboardingSlowAfter
	t.Cleanup(func() { teamOnboardingSlowAfter = previous })

	var fast teamOnboardingSteps
	fast.start(time.Now())
	fast.mark(&fast.bundle)
	fast.logIfSlow("project-fast", "person-a")
	if strings.Contains(logs.String(), "[TEAM_ONBOARDING] event=slow") {
		t.Fatalf("a fast answer must stay quiet: %s", logs.String())
	}

	teamOnboardingSlowAfter = 10 * time.Millisecond
	var slow teamOnboardingSteps
	slow.start(time.Now())
	time.Sleep(20 * time.Millisecond)
	slow.mark(&slow.bundle)
	slow.items, slow.skillChecks = 3, 2
	slow.logIfSlow("project-slow", "person-a")
	line := logs.String()
	for _, want := range []string{"[TEAM_ONBOARDING] event=slow project=project-slow person=person-a", "items=3 skill_checks=2"} {
		if !strings.Contains(line, want) {
			t.Fatalf("slow answer line missing %q: %s", want, line)
		}
	}
	if strings.Contains(line, "bundle_ms=0 ") {
		t.Fatalf("the slow step must carry its time: %s", line)
	}
}
