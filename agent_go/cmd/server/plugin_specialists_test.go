package server

import (
	"context"
	"testing"
	"time"
)

type specialistFixture func(context.Context, specialistTask) (string, error)

func (f specialistFixture) EnforcesLimits(specialistTask) bool { return f != nil }
func (f specialistFixture) Execute(c context.Context, t specialistTask) (string, error) {
	return f(c, t)
}
func TestPluginSpecialistRun(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	a := specialistApproval{"owner", "project", "host", "install", "permission", "run", time.Now().Add(time.Minute), 10, 1, 100}
	task := specialistTask{"review", "review the sample", "cli", "exact", "chosen", 6, 1, 50}
	other := specialistTask{"critic", "critique the sample", "second", "another", "different", 5, 0, 50}
	current := a
	inspect := func(context.Context, specialistTask) (specialistApproval, error) { return current, nil }
	type marker struct{}
	parent := context.WithValue(context.Background(), marker{}, "parent only")
	tasks := []specialistTask{task, other}
	s, err := newSpecialistRun(a, tasks, inspect)
	if err != nil {
		t.Fatal(err)
	}
	tasks[0].Connection = "changed"
	calls := 0
	host := specialistFixture(func(ctx context.Context, got specialistTask) (string, error) {
		calls++
		if got != task || ctx.Value(marker{}) != nil {
			t.Error("task or context escaped approval")
		}
		return "answer", nil
	})
	if _, err = s.runNext(parent, nil); err == nil {
		t.Fatal("unbounded host")
	}
	current.Host = "elsewhere"
	if _, err = s.runNext(parent, host); err == nil {
		t.Fatal("silent host switch")
	}
	current = a
	if got, err := s.runNext(parent, host); err != nil || got != "answer" {
		t.Fatal("approved role", err)
	}
	if _, err = s.runNext(parent, host); err == nil || calls != 1 {
		t.Fatal("shared token budget bypassed")
	}
	if _, err = newSpecialistRun(a, []specialistTask{task, task}, inspect); err == nil {
		t.Fatal("duplicate role")
	}
	a.Run += "x"
	current = a
	s, err = newSpecialistRun(a, []specialistTask{task}, inspect)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.runNext(parent, specialistFixture(func(context.Context, specialistTask) (string, error) {
		current.Revision = "revoked"
		return "withhold", nil
	})); got != "" || err == nil {
		t.Fatal("stale result")
	}
	a.Run += "x"
	current = a
	s, err = newSpecialistRun(a, []specialistTask{task}, inspect)
	if err != nil {
		t.Fatal(err)
	}
	// Dispatch waits for a durable reservation. Do not time the build
	// host's filesystem against the cancellation deadline.
	parent, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	started := make(chan struct{})
	cancelled := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := s.runNext(parent, specialistFixture(func(ctx context.Context, _ specialistTask) (string, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return "", ctx.Err()
		}))
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("dispatch refused", err)
	case <-parent.Done():
		t.Fatal("dispatch not started before deadline")
	}
	stopped := make(chan struct{})
	go func() { s.stop(); close(stopped) }()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel child promptly")
	}
	<-stopped
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("stop lost")
		}
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel child")
	}
	if _, err = s.runNext(parent, host); err == nil {
		t.Fatal("replayed finished task")
	}
}
