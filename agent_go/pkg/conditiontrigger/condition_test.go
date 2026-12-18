package conditiontrigger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type diskStore struct {
	path        string
	failReceipt bool
}

func (s *diskStore) Load(_ context.Context, _ string) (Ledger, error) {
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return Ledger{}, nil
	}
	if err != nil {
		return Ledger{}, err
	}
	var l Ledger
	err = json.Unmarshal(b, &l)
	return l, err
}
func (s *diskStore) Save(_ context.Context, _ string, l Ledger) error {
	if s.failReceipt {
		for _, r := range l.Rows {
			if r.Status == "dispatched" {
				s.failReceipt = false
				return errors.New("process stopped after target accepted")
			}
		}
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.path+".tmp", b, 0600); err != nil {
		return err
	}
	return os.Rename(s.path+".tmp", s.path)
}

// A real Python detector, persisted checkpoint, HTTP target and restarted engine
// prove duplicate polls and the ambiguous accepted-send boundary together.
func TestConditionPythonPollAndCrashRecovery(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	dir := t.TempDir()
	source := `import json,sys
state=json.load(sys.stdin)
print(json.dumps({"events":[{"id":"ticket-123","payload":{"ticket_id":"123"}}],"state":{"last_id":"123"}}))`
	script := filepath.Join(dir, "check.py")
	if err := os.WriteFile(script, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Script: "watchers/check.py", SHA256: Hash(source), Target: Target{Kind: "agent", Message: "Process this ticket"}}
	store := &diskStore{path: filepath.Join(dir, "ledger.json")}
	accepted := map[string]string{}
	effects := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			t.Error("missing stable dispatch key")
		}
		if _, ok := accepted[key]; !ok {
			accepted[key] = "receipt-123"
			effects++
		}
		_, _ = w.Write([]byte(accepted[key]))
	}))
	defer target.Close()
	run := func(ctx context.Context, _ Config, state json.RawMessage) ([]byte, error) {
		if len(state) == 0 {
			state = json.RawMessage(`{}`)
		}
		cmd := exec.CommandContext(ctx, "python3", script)
		cmd.Stdin = strings.NewReader(string(state))
		return cmd.Output()
	}
	dispatch := func(ctx context.Context, _ Config, ev Event, key string) (string, error) {
		if ev.Payload["ticket_id"] != "123" {
			t.Fatal(ev)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, nil)
		req.Header.Set("Idempotency-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		return "receipt-123", nil
	}
	e := &Engine{Store: store, Run: run, Dispatch: dispatch}
	if n, err := e.Poll(ctx, "owner/condition", cfg, now); err != nil || n != 1 {
		t.Fatalf("poll: %d %v", n, err)
	}
	store.failReceipt = true
	if err := e.Drain(ctx, "owner/condition", cfg, now); err == nil {
		t.Fatal("missing crash simulation")
	}
	e = &Engine{Store: store, Run: run, Dispatch: dispatch}
	if n, err := e.Poll(ctx, "owner/condition", cfg, now.Add(time.Minute)); err != nil || n != 0 {
		t.Fatalf("duplicate poll: %d %v", n, err)
	}
	if err := e.Drain(ctx, "owner/condition", cfg, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	l, err := e.Read(ctx, "owner/condition")
	if err != nil || effects != 1 || len(l.Rows) != 1 || l.Rows[0].Status != "dispatched" || l.Rows[0].Receipt != "receipt-123" || !strings.Contains(string(l.State), `"123"`) {
		t.Fatalf("ledger=%+v effects=%d err=%v", l, effects, err)
	}
	// A new unmatched check changes the cursor without contacting a model/target.
	e.Run = func(context.Context, Config, json.RawMessage) ([]byte, error) {
		return []byte(`{"events":[],"state":{"last_id":"124"}}`), nil
	}
	if n, err := e.Poll(ctx, "owner/condition", cfg, now.Add(2*time.Minute)); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err := e.Drain(ctx, "owner/condition", cfg, now); err != nil || effects != 1 {
		t.Fatal(effects, err)
	}
}

func TestConditionCheckpointAndRecoveryBoundaries(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s := &diskStore{path: filepath.Join(t.TempDir(), "state")}
	c := Config{Script: "watchers/check.py", SHA256: Hash("check"), Target: Target{Kind: "agent", Message: "Check"}}
	called := 0
	e := &Engine{Store: s, Run: func(context.Context, Config, json.RawMessage) ([]byte, error) {
		return []byte(`{"events":[{"id":"a","payload":{}}],"state":{}}`), nil
	}, Dispatch: func(context.Context, Config, Event, string) (string, error) { called++; return "receipt", nil }}
	if _, err := e.Poll(ctx, "key", c, now); err != nil {
		t.Fatal(err)
	}
	l, _ := e.Read(ctx, "key")
	l.Rows[0].Status = "dispatching"
	l.Rows[0].AttemptAt = now.Add(-RecoveryWindow)
	if err := s.Save(ctx, "key", l); err != nil {
		t.Fatal(err)
	}
	if err := e.Drain(ctx, "key", c, now); err != nil {
		t.Fatal(err)
	}
	l, _ = e.Read(ctx, "key")
	if called != 0 || l.Rows[0].Status != "needs_reconciliation" {
		t.Fatal(l, called)
	}
	for _, raw := range []string{`{"events":null,"state":{}}`, `{"events":[],"target":"other","state":{}}`, `{"events":[{"id":"a","payload":{}},{"id":"a","payload":{}}],"state":{}}`, `{"events":[],"state":[]}`, `{"events":[],"state":{}} {}`} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	// Invalid output cannot advance a cursor or enqueue an event.
	e.Run = func(context.Context, Config, json.RawMessage) ([]byte, error) {
		return []byte(`{"events":[],"state":"bad"}`), nil
	}
	before, _ := json.Marshal(l)
	if _, err := e.Poll(ctx, "key", c, now); err == nil {
		t.Fatal("bad checkpoint accepted")
	}
	after, _ := e.Read(ctx, "key")
	b, _ := json.Marshal(after)
	if string(b) != string(before) {
		t.Fatal("checkpoint changed on invalid output")
	}
}

func TestConditionFullBacklogStillDrainsAndRetentionStaysBounded(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s := &diskStore{path: filepath.Join(t.TempDir(), "ledger")}
	c := Config{Script: "watchers/check.py", SHA256: Hash("check"), Target: Target{Kind: "agent", Message: "Check"}}
	l := Ledger{State: json.RawMessage(`{}`)}
	for i := 0; i < MaxPending; i++ {
		l.Rows = append(l.Rows, Row{Event: Event{ID: fmt.Sprint(i), Payload: map[string]interface{}{}}, Revision: c.Revision(), Status: "seen", SeenAt: now})
	}
	if err := s.Save(ctx, "key", l); err != nil {
		t.Fatal(err)
	}
	calls := 0
	e := &Engine{Store: s, Run: func(context.Context, Config, json.RawMessage) ([]byte, error) {
		t.Fatal("backlog must defer Python")
		return nil, nil
	}, Dispatch: func(context.Context, Config, Event, string) (string, error) { calls++; return "receipt", nil }}
	if _, err := e.Poll(ctx, "key", c, now); !errors.Is(err, ErrBacklog) {
		t.Fatal(err)
	}
	if err := e.Drain(ctx, "key", c, now); err != nil {
		t.Fatal(err)
	}
	l, _ = e.Read(ctx, "key")
	if calls != MaxEvents || Pending(l) != MaxPending-MaxEvents {
		t.Fatal(calls, Pending(l))
	}
	// A busy detector doesn't stop accepting new work at the old 4096-row cap.
	l.Rows = nil
	for i := 0; i < MaxRows+20; i++ {
		l.Rows = append(l.Rows, Row{Event: Event{ID: fmt.Sprint(i), Payload: map[string]interface{}{}}, Status: "dispatched", SeenAt: now})
	}
	if err := s.Save(ctx, "key", l); err != nil {
		t.Fatal(err)
	}
	e.Run = func(context.Context, Config, json.RawMessage) ([]byte, error) {
		return []byte(`{"events":[],"state":{}}`), nil
	}
	if _, err := e.Poll(ctx, "key", c, now); err != nil {
		t.Fatal(err)
	}
	l, _ = e.Read(ctx, "key")
	if len(l.Rows) > 200 || len(l.Tombstones) > 8192 {
		t.Fatal(len(l.Rows), len(l.Tombstones))
	}
}

// One real detector, receipt-write interruption and restarted engine pin the
// once boundary: no match waits, a batch selects one, and recovery never polls
// again or starts a different action.
func TestConditionOncePythonAndRestart(t *testing.T) {
	ctx, now := context.Background(), time.Now().UTC()
	dir := t.TempDir()
	script := filepath.Join(dir, "check.py")
	write := func(events string) {
		t.Helper()
		source := "import json,sys\njson.load(sys.stdin)\nprint('" + `{"events":` + events + `,"state":{}}` + "')\n"
		if err := os.WriteFile(script, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`[]`)
	checks, effects := 0, 0
	run := func(ctx context.Context, _ Config, state json.RawMessage) ([]byte, error) {
		checks++
		if len(state) == 0 {
			state = json.RawMessage(`{}`)
		}
		cmd := exec.CommandContext(ctx, "python3", script)
		cmd.Stdin = strings.NewReader(string(state))
		return cmd.Output()
	}
	accepted := map[string]bool{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if !accepted[key] {
			accepted[key] = true
			effects++
		}
		_, _ = w.Write([]byte("accepted"))
	}))
	defer target.Close()
	dispatch := func(ctx context.Context, _ Config, ev Event, key string) (string, error) {
		if ev.ID != "first" {
			t.Fatalf("dispatched %s", ev.ID)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, nil)
		req.Header.Set("Idempotency-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		resp.Body.Close()
		return "accepted", nil
	}
	cfg := Config{Once: true, Script: "watchers/check.py", SHA256: Hash("source"), Target: Target{Kind: "agent", Message: "go"}}
	store := &diskStore{path: filepath.Join(dir, "ledger.json")}
	engine := &Engine{Store: store, Run: run, Dispatch: dispatch}
	if n, err := engine.Poll(ctx, "once", cfg, now); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	write(`[{"id":"first","payload":{}},{"id":"second","payload":{}}]`)
	if n, err := engine.Poll(ctx, "once", cfg, now); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	store.failReceipt = true
	if err := engine.Drain(ctx, "once", cfg, now); err == nil {
		t.Fatal("expected interrupted receipt write")
	}
	engine = &Engine{Store: store, Run: run, Dispatch: dispatch}
	if n, err := engine.Poll(ctx, "once", cfg, now); err != nil || n != 0 || checks != 2 {
		t.Fatal(n, err, checks)
	}
	if err := engine.Drain(ctx, "once", cfg, now); err != nil {
		t.Fatal(err)
	}
	engine = &Engine{Store: store, Run: run, Dispatch: dispatch}
	if _, err := engine.Poll(ctx, "once", cfg, now); err != nil {
		t.Fatal(err)
	}
	if err := engine.Drain(ctx, "once", cfg, now); err != nil {
		t.Fatal(err)
	}
	l, err := engine.Read(ctx, "once")
	if err != nil || checks != 2 || effects != 1 || l.OnceEventID != "first" || l.OnceCompletedAt.IsZero() || len(l.Rows) != 2 || l.Rows[1].Status != "skipped" {
		t.Fatalf("%+v checks=%d effects=%d err=%v", l, checks, effects, err)
	}
}

// A finite check survives a restart after its final event was queued. It must
// retry delivery, rather than checking again or dropping the notification.
func TestConditionDoneWaitsForDurableDelivery(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	store := &diskStore{path: filepath.Join(t.TempDir(), "ledger.json")}
	calls, deliveries := 0, 0
	cfg := Config{Script: "watchers/check.py", SHA256: Hash("test"), Target: Target{Kind: "agent", Message: "report"}}
	runner := func(context.Context, Config, json.RawMessage) ([]byte, error) {
		calls++
		return []byte(`{"events":[{"id":"finished","payload":{}}],"state":{},"done":true}`), nil
	}
	dispatcher := func(context.Context, Config, Event, string) (string, error) {
		deliveries++
		if deliveries == 1 {
			return "", errors.New("temporarily unavailable")
		}
		return "accepted", nil
	}
	e := &Engine{Store: store, Run: runner, Dispatch: dispatcher}
	if _, err := e.Poll(ctx, "wait", cfg, now); err != nil {
		t.Fatal(err)
	}
	if err := e.Drain(ctx, "wait", cfg, now); err == nil {
		t.Fatal("expected failed delivery")
	}
	e = &Engine{Store: store, Run: runner, Dispatch: dispatcher}
	if _, err := e.Poll(ctx, "wait", cfg, now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := e.Drain(ctx, "wait", cfg, now.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	ledger, err := e.Read(ctx, "wait")
	if err != nil || calls != 1 || deliveries != 2 || ledger.CompletedAt.IsZero() {
		t.Fatalf("calls=%d deliveries=%d ledger=%+v err=%v", calls, deliveries, ledger, err)
	}
	if _, err := e.Poll(ctx, "wait", cfg, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("completed watcher ran again")
	}
}

// Feed rows link out from the person's menu (#3476): only https links may be saved.
func TestFeedTargetLinkMustBeHTTPS(t *testing.T) {
	base := Config{Script: "watchers/check.py", SHA256: Hash("check"), Target: Target{Kind: "feed", App: "slack"}}
	for link, ok := range map[string]bool{"": true, "https://example.com/c/1": true, "javascript:alert(1)": false, "http://example.com": false} {
		c := base
		c.Target.Link = link
		if err := c.Validate(); (err == nil) != ok {
			t.Errorf("link %q: err=%v", link, err)
		}
	}
	c := base
	c.Target.App = "calendar"
	if c.Validate() == nil {
		t.Error("unknown feed app was accepted")
	}
}

// Engine.Poll must not hold the ledger lock across external Run calls: Read and
// Drain must proceed immediately, overlapping Poll still gets ErrChecking, and
// concurrent Drain updates must survive when Poll saves its new rows.
func TestConditionReadDoesNotBlockDuringPollAndPreservesConcurrentDrain(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	store := &diskStore{path: filepath.Join(t.TempDir(), "ledger.json")}
	cfg := Config{Script: "watchers/check.py", SHA256: Hash("test"), Target: Target{Kind: "agent", Message: "report"}}

	inRun := make(chan struct{})
	releaseRun := make(chan struct{})
	pollCall := 0
	runner := func(_ context.Context, _ Config, _ json.RawMessage) ([]byte, error) {
		pollCall++
		if pollCall == 1 {
			return []byte(`{"events":[{"id":"ev-1","payload":{}}],"state":{"cursor":1}}`), nil
		}
		close(inRun)
		<-releaseRun
		return []byte(`{"events":[{"id":"ev-2","payload":{}}],"state":{"cursor":2}}`), nil
	}
	dispatcher := func(_ context.Context, _ Config, ev Event, _ string) (string, error) {
		return "rcpt-" + ev.ID, nil
	}
	e := &Engine{Store: store, Run: runner, Dispatch: dispatcher}

	// Seed one pending event so Drain has real work to update while Poll #2 runs.
	if n, err := e.Poll(ctx, "pr-watch", cfg, now); err != nil || n != 1 {
		t.Fatalf("seed poll: n=%d err=%v", n, err)
	}

	pollDone := make(chan error, 1)
	go func() {
		_, err := e.Poll(ctx, "pr-watch", cfg, now.Add(time.Minute))
		pollDone <- err
	}()
	<-inRun

	// 1) Read must not block behind the running Poll.
	readDone := make(chan error, 1)
	go func() {
		l, err := e.Read(ctx, "pr-watch")
		if err == nil && len(l.Rows) != 1 {
			err = fmt.Errorf("expected 1 seeded row during poll, got %d", len(l.Rows))
		}
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatalf("Read during Poll: %v", err)
		}
	case <-time.After(time.Second):
		close(releaseRun)
		t.Fatal("Engine.Read blocked while Engine.Poll was inside e.Run")
	}

	// 2) An overlapping Poll for the same key still returns ErrChecking.
	if _, err := e.Poll(ctx, "pr-watch", cfg, now.Add(time.Minute)); !errors.Is(err, ErrChecking) {
		close(releaseRun)
		t.Fatalf("overlapping Poll err=%v, want ErrChecking", err)
	}

	// 3) Drain can dispatch ev-1 while Poll #2 is still running, and Poll #2's
	// save must preserve ev-1's dispatched status when it finishes.
	if err := e.Drain(ctx, "pr-watch", cfg, now.Add(time.Minute)); err != nil {
		close(releaseRun)
		t.Fatalf("Drain during Poll: %v", err)
	}

	close(releaseRun)
	if err := <-pollDone; err != nil {
		t.Fatalf("Poll #2 failed: %v", err)
	}

	final, err := e.Read(ctx, "pr-watch")
	if err != nil {
		t.Fatalf("final Read: %v", err)
	}
	if len(final.Rows) != 2 {
		t.Fatalf("expected 2 rows after Poll+Drain, got %d: %+v", len(final.Rows), final.Rows)
	}
	if final.Rows[0].Event.ID != "ev-1" || final.Rows[0].Status != "dispatched" || final.Rows[0].Receipt != "rcpt-ev-1" {
		t.Fatalf("concurrent Drain state was lost: %+v", final.Rows[0])
	}
	if final.Rows[1].Event.ID != "ev-2" || final.Rows[1].Status != "seen" {
		t.Fatalf("new Poll row unexpected: %+v", final.Rows[1])
	}
}

// An edit while an event was being dispatched used to mark that event failed (#8890). It stays pending, the next drain
// under the new settings takes the changed-settings path, and later events with the new settings are delivered.
func TestConditionSupersededDispatchKeepsEventAndRecovers(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	store := &diskStore{path: filepath.Join(t.TempDir(), "ledger.json")}
	event := "first"
	runner := func(context.Context, Config, json.RawMessage) ([]byte, error) {
		return []byte(fmt.Sprintf(`{"events":[{"id":%q,"payload":{}}],"state":{}}`, event)), nil
	}
	superseded := true
	dispatcher := func(context.Context, Config, Event, string) (string, error) {
		if superseded {
			return "", ErrSuperseded
		}
		return "accepted", nil
	}
	old := Config{Script: "watchers/check.py", SHA256: Hash("old"), Target: Target{Kind: "agent", Message: "report"}}
	e := &Engine{Store: store, Run: runner, Dispatch: dispatcher}
	if _, err := e.Poll(ctx, "w", old, now); err != nil {
		t.Fatal(err)
	}
	if err := e.Drain(ctx, "w", old, now); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("drain err = %v, want ErrSuperseded", err)
	}
	ledger, _ := e.Read(ctx, "w")
	if len(ledger.Rows) != 1 || ledger.Rows[0].Status == "failed" || ledger.Rows[0].Status == "dispatching" {
		t.Fatalf("superseded event must stay pending, got %+v", ledger.Rows)
	}
	// Recovery: the edited watcher keeps working.
	superseded, event = false, "second"
	edited := Config{Script: "watchers/check.py", SHA256: Hash("new"), Target: Target{Kind: "agent", Message: "report"}}
	if _, err := e.Poll(ctx, "w", edited, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := e.Drain(ctx, "w", edited, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	ledger, _ = e.Read(ctx, "w")
	statuses := map[string]string{}
	for _, r := range ledger.Rows {
		statuses[r.Event.ID] = r.Status
	}
	if statuses["first"] != "needs_reconciliation" || statuses["second"] != "dispatched" {
		t.Fatalf("statuses = %v", statuses)
	}
}
