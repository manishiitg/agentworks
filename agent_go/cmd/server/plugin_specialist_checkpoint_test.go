package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPluginSpecialistResume(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", root)
	ctx := context.Background()
	a := specialistApproval{"owner", "project", "host", "install", "grant", "run", time.Now().Add(time.Minute), 10, 2, 100}
	tasks := []specialistTask{
		{"review", "private question", "first-cli", "model", "private-account", 6, 1, 50},
		{"challenge", "second question", "second-cli", "other", "second-account", 4, 1, 50},
	}
	actual := a
	inspect := func(context.Context, specialistTask) (specialistApproval, error) { return actual, nil }
	start := func() *specialistRun {
		actual = a
		r, err := newSpecialistRun(a, tasks, inspect)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	var calls []string
	host := specialistFixture(func(_ context.Context, task specialistTask) (string, error) {
		calls = append(calls, task.Role)
		return "private answer", nil
	})
	s := start()
	if _, err := s.runNext(ctx, host); err != nil {
		t.Fatal(err)
	}
	if _, err := newSpecialistRun(a, tasks, inspect); err == nil {
		t.Fatal("duplicate run accepted")
	}
	for _, mutate := range []func(*specialistApproval){
		func(p *specialistApproval) { p.Host = "remote" },
		func(p *specialistApproval) { p.Owner = "someone" },
		func(p *specialistApproval) { p.Project = "other" },
		func(p *specialistApproval) { p.Revision = "revoked" },
		func(p *specialistApproval) { p.Activation = "rollback" },
		func(p *specialistApproval) { p.Tokens++ },
		func(p *specialistApproval) { p.Deadline = p.Deadline.Add(time.Minute) },
	} {
		actual = a
		mutate(&actual)
		if _, err := resumeSpecialistRun(ctx, a, tasks, inspect); err == nil {
			t.Fatal("resume with stale approval")
		}
		if _, err := resumeSpecialistRun(ctx, actual, tasks, inspect); err == nil {
			t.Fatal("rebound to another approval")
		}
	}
	actual = a
	altered := append([]specialistTask(nil), tasks...)
	altered[1].Connection = "different"
	if _, err := resumeSpecialistRun(ctx, a, altered, inspect); err == nil {
		t.Fatal("account substitution")
	}
	altered[1] = tasks[1]
	altered[1].Question = "extra context"
	if _, err := resumeSpecialistRun(ctx, a, altered, inspect); err == nil {
		t.Fatal("question substitution")
	}
	next, err := resumeSpecialistRun(ctx, a, tasks, inspect)
	if err != nil {
		t.Fatal(err)
	}
	if next.next != 1 || next.remaining.Tokens != 4 || next.remaining.ToolCalls != 1 || next.remaining.CostMicros != 50 {
		t.Fatal("limits reset")
	}
	if _, err = s.runNext(ctx, host); err == nil {
		t.Fatal("old session still owns the next step")
	}
	if _, err = next.runNext(ctx, host); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "review,challenge" {
		t.Fatal("duplicate or skipped")
	}
	if _, err = resumeSpecialistRun(ctx, a, tasks, inspect); err == nil {
		t.Fatal("completed run resumed")
	}
	if err = filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
		if e != nil || d.IsDir() {
			return e
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		for _, private := range []string{"private", "question", "answer", "account", "model", "owner", "grant"} {
			if strings.Contains(string(data), private) {
				t.Fatal("private content persisted")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.Run = "stopped"
	s = start()
	s.stop()
	if _, err = resumeSpecialistRun(ctx, a, tasks, inspect); err == nil {
		t.Fatal("stopped run resumed")
	}
	a.Run = "uncertain"
	s = start()
	_, err = s.runNext(ctx, specialistFixture(func(context.Context, specialistTask) (string, error) { return "", errors.New("offline") }))
	if err == nil {
		t.Fatal("unknown execution succeeded")
	}
	if _, err = s.runNext(ctx, host); err == nil {
		t.Fatal("skipped uncertain step")
	}
	if _, err = resumeSpecialistRun(ctx, a, tasks, inspect); err == nil {
		t.Fatal("replayed an ambiguous reservation")
	}
	a.Run = "torn"
	s = start()
	if err = os.WriteFile(s.journal.file(1), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = resumeSpecialistRun(ctx, a, tasks, inspect); err == nil {
		t.Fatal("ignored torn write")
	}
	a.Run = "exhausted"
	a.Tokens = 9
	s = start()
	if _, err = s.runNext(ctx, host); err != nil {
		t.Fatal(err)
	}
	next, err = resumeSpecialistRun(ctx, a, tasks, inspect)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = next.runNext(ctx, host); err == nil {
		t.Fatal("spent limits refreshed on resume")
	}
}
