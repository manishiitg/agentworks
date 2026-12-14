package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

type mockPluginConnector struct {
	authority pluginReadAuthority
	offline   bool
	calls     atomic.Int32
	started   chan struct{}
}

func (m *mockPluginConnector) Inspect(ctx context.Context, t pluginReadTarget) (pluginReadAuthority, error) {
	if m.offline || t.Run == "child" || ctx.Err() != nil {
		return pluginReadAuthority{}, errors.New("not authorized")
	}
	return m.authority, nil
}
func (m *mockPluginConnector) ReadPull(ctx context.Context, d pluginReadDecision) (string, error) {
	m.calls.Add(1)
	if m.started != nil {
		close(m.started)
		<-ctx.Done()
	}
	return "fixture", nil
}
func TestPluginReadBroker(t *testing.T) {
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	target := pluginReadTarget{"project", "package", "run", "example/repo", 42}
	a := pluginReadAuthority{Actor: "owner", Project: "project", Package: "package", Host: "host-a", Account: "account-a", Repository: "example/repo", PolicyRevision: "1", AccessRevision: "a"}
	release := pluginbundle.Release{ID: "package", Digest: "release", ComponentDigest: "tree", Unavailable: []string{"mcpServers"}}
	inventory := map[string]any{"personal": []any{map[string]any{"current": release, "activation": "personal"}}}
	a, err := bindPluginRead(a, inventory)
	if err != nil || a.Scope != "personal" {
		t.Fatal(err)
	}
	broker := newPluginReadBroker(nil)
	other := a
	other.Project = "other"
	broker.grants[a], broker.grants[other] = time.Now(), time.Now()
	broker.revokeScope(a.Actor, a.Package, a.Project, a.Scope)
	if len(broker.grants) != 1 || broker.grants[other].IsZero() {
		t.Fatal("personal hide affected another project's read")
	}
	inventory["installed"] = []any{map[string]any{"current": release, "activation": "blocked", "policy_blocked": true}}
	if _, err := bindPluginRead(a, inventory); err == nil {
		t.Fatal("blocked project fell through to personal account")
	}
	inventory["installed"] = []any{map[string]any{"current": release}}
	if _, err := bindPluginRead(a, inventory); err == nil {
		t.Fatal("broken pin fell through")
	}
	inventory["installed"] = []any{map[string]any{"current": release, "activation": "project"}}
	a, err = bindPluginRead(a, inventory)
	if err != nil || a.Scope != "project" {
		t.Fatal(err)
	}
	mock := &mockPluginConnector{authority: a}
	b := newPluginReadBroker(mock)
	b.inventory = func(context.Context, string) (map[string]any, error) { return inventory, nil }
	now := time.Now()
	b.now = func() time.Time { return now }
	proposal := func() string {
		t.Helper()
		key, err := b.propose(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	refuse := func(key string) {
		t.Helper()
		if body, err := b.confirm(ctx, key, false); err == nil || body != "" {
			t.Fatal("unexpected authority")
		}
	}
	refuse("not-a-ticket")
	key := proposal()
	now = now.Add(5 * time.Minute)
	refuse(key)
	for _, claims := range []*UserClaims{{UserID: "other"}, crewWriter("owner"), {UserID: "owner", Provider: "bot_owner"}} {
		if _, err := b.confirm(context.WithValue(ctx, UserContextKey, claims), proposal(), false); err == nil {
			t.Fatal("untrusted confirmation")
		}
	}
	for _, change := range []func(*pluginReadAuthority){
		func(a *pluginReadAuthority) { a.Host = "host-b" },
		func(a *pluginReadAuthority) { a.Account = "account-b" },
		func(a *pluginReadAuthority) { a.PolicyRevision = "2" },
		func(a *pluginReadAuthority) { a.Release = "new" },
		func(a *pluginReadAuthority) { a.Component = "changed-dependency" },
		func(a *pluginReadAuthority) { a.Activation = "rollback" },
		func(a *pluginReadAuthority) { a.AccessRevision = "reconnected" },
	} {
		key = proposal()
		change(&mock.authority)
		refuse(key)
		mock.authority = a
	}
	key = proposal()
	mock.offline = true
	refuse(key)
	mock.offline = false
	key = proposal()
	b.revoke("owner", "package")
	refuse(key)
	if mock.calls.Load() != 0 {
		t.Fatal("denied request reached connector")
	}
	key = proposal()
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := b.confirm(ctx, key, false); results <- err }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) || mock.calls.Load() != 1 {
		t.Fatal("confirmation not single-use")
	}
	if _, err := b.readGranted(ctx, target); err == nil {
		t.Fatal("one read persisted")
	}
	if _, err := b.confirm(ctx, proposal(), true); err != nil {
		t.Fatal(err)
	}
	b.revokeScope("owner", "package", "other", "project")
	b.revokeScope("owner", "package", "project", "personal")
	next := target
	next.Pull++
	if _, err := b.readGranted(ctx, next); err != nil {
		t.Fatal(err)
	}
	next.Run = "child"
	if _, err := b.readGranted(ctx, next); err == nil {
		t.Fatal("child escalated")
	}
	next = target
	next.Repository = "other/repo"
	if _, err := b.readGranted(ctx, next); err == nil {
		t.Fatal("repository changed")
	}
	now = now.Add(30 * 24 * time.Hour)
	if _, err := b.readGranted(ctx, target); err == nil {
		t.Fatal("expired grant")
	}
	mock.started = make(chan struct{})
	key = proposal()
	go func() { _, err := b.confirm(ctx, key, true); results <- err }()
	select {
	case <-mock.started:
	case <-time.After(3 * time.Second):
		t.Fatal("read never started")
	}
	b.revoke("owner", "package")
	select {
	case err := <-results:
		if err == nil {
			t.Fatal("returned revoked response")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("read not cancelled")
	}
	if _, err := b.readGranted(ctx, target); err == nil {
		t.Fatal("revocation lost")
	}
}
