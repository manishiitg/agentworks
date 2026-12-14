package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// First broker gate: the connector only has a named read, not a generic
// tool/URL/command operation. No third-party process, public approval route
// or account adapter is enabled by this gate.
type pluginReadTarget struct {
	Project, Package, Run, Repository string
	Pull                              int
}
type pluginReadAuthority struct {
	declared                                                       bool
	Actor, Project, Package, Scope, Activation, Release, Component string
	Host, Account, Repository, PolicyRevision, AccessRevision      string
}
type pluginReadDecision struct {
	Target    pluginReadTarget
	Authority pluginReadAuthority
}
type pluginReadConnector interface {
	// Inspect must check the current account, host, audience, declared capability,
	// policy, parent/run limits and object access. IDs are stable, not labels.
	Inspect(context.Context, pluginReadTarget) (pluginReadAuthority, error)
	// ReadPull must use the exact inspected account and revision or fail closed.
	ReadPull(context.Context, pluginReadDecision) (string, error)
}

type pluginReadTicket struct {
	Generation uint64
	Decision   pluginReadDecision
	Deadline   time.Time
}
type pluginReadBroker struct {
	inventory  func(context.Context, string) (map[string]any, error)
	generation uint64
	connector  pluginReadConnector
	now        func() time.Time
	mu         sync.Mutex
	pending    map[string]pluginReadTicket
	grants     map[pluginReadAuthority]time.Time
	active     map[string]struct {
		decision pluginReadDecision
		cancel   context.CancelFunc
	}
}

// No persistence or background authority. Restart, disconnect or a lost
// activation requires fresh authorization. Only wire a trusted connector.
func newPluginReadBroker(c pluginReadConnector) *pluginReadBroker {
	return &pluginReadBroker{connector: c, now: time.Now, inventory: func(ctx context.Context, root string) (map[string]any, error) {
		if personalPluginActor(ctx, root) == "" {
			return nil, pluginReadDenied("owner_required")
		}
		return projectPluginRequest(ctx, root, pluginbundle.Request{Action: "list"})
	}, pending: map[string]pluginReadTicket{}, grants: map[pluginReadAuthority]time.Time{}, active: map[string]struct {
		decision pluginReadDecision
		cancel   context.CancelFunc
	}{}}
}

func pluginReadDenied(reason string) error {
	log.Printf("[PLUGIN_READ] event=refused reason=%s", reason)
	return errors.New("plugin read refused: " + reason)
}

// Decode the owner-scoped inventory from the ordinary resolver. A broken
// project pin is a refusal, never an invitation to try a personal version.
func bindPluginRead(a pluginReadAuthority, result map[string]any, selected ...string) (pluginReadAuthority, error) {
	type record struct {
		PolicyBlocked bool                 `json:"policy_blocked"`
		Current       pluginbundle.Release `json:"current"`
		Activation    string               `json:"activation"`
		Hidden        bool                 `json:"hidden"`
	}
	for _, key := range []string{"installed", "personal"} {
		var entries []record
		raw, err := json.Marshal(result[key])
		if err != nil || json.Unmarshal(raw, &entries) != nil {
			return a, pluginReadDenied("inventory_invalid")
		}
		for _, item := range entries {
			release := item.Current
			if release.ID != a.Package {
				continue
			}
			if item.PolicyBlocked {
				return a, pluginReadDenied("required_project_pin")
			}
			if len(selected) > 0 && !slices.ContainsFunc(release.Skills, func(s pluginbundle.Skill) bool { return s.Alias == selected[0] }) {
				return a, pluginReadDenied("unknown_alias")
			}
			if item.Hidden || item.Activation == "" || release.Digest == "" || release.ComponentDigest == "" || !slices.Contains(release.Unavailable, "mcpServers") {
				return a, pluginReadDenied("component_not_staged")
			}
			a.Scope = "project"
			if key == "personal" {
				a.Scope = "personal"
			}
			a.Activation = item.Activation
			a.Release = release.Digest
			a.Component = release.ComponentDigest
			a.declared = release.PullRead
			return a, nil
		}
	}
	return a, pluginReadDenied("not_installed")
}

func (b *pluginReadBroker) resolve(ctx context.Context, t pluginReadTarget) (pluginReadDecision, error) {
	var empty pluginReadDecision
	if ctx.Err() != nil || t.Project == "" || t.Package == "" || t.Run == "" || t.Repository == "" || t.Pull < 1 || b.connector == nil {
		return empty, pluginReadDenied("invalid_target")
	}
	user := GetUserFromContext(ctx)
	if user == nil || user.AccessToken != nil || user.ExecutionPrincipal != nil || user.Scope != "" || user.BotRouteGrant != "" || user.Provider == "bot_owner" || user.Provider == "bot_route" || user.Provider == slackDMProvider || crewAskInputFromContext(ctx) != nil || ctx.Value(crewMacSharedAskKey{}) != nil || ctx.Value(directWebhookExecutionKey{}) != nil {
		return empty, pluginReadDenied("interactive_owner_required")
	}
	a, err := b.connector.Inspect(ctx, t)
	if err != nil || a.Actor == "" || a.Actor != user.UserID || a.Project != t.Project || a.Package != t.Package || a.Repository != t.Repository || a.Host == "" || a.Account == "" || a.AccessRevision == "" || a.PolicyRevision == "" || a.Activation == "" || a.Component == "" || a.Release == "" || (a.Scope != "project" && a.Scope != "personal") {
		return empty, pluginReadDenied("authority_unavailable")
	}
	// Connector inspection is not proof of an installation. Resolve the
	// active owner-scoped package independently at every authorization point.
	inventory, err := b.inventory(ctx, t.Project)
	if err != nil {
		return empty, pluginReadDenied("inventory_unavailable")
	}
	bound, err := bindPluginRead(a, inventory)
	if err != nil || bound != a {
		b.revokeScope(a.Actor, a.Package, a.Project, a.Scope)
		return empty, pluginReadDenied("release_changed")
	}
	return pluginReadDecision{t, a}, nil
}

func (b *pluginReadBroker) expireLocked(now time.Time) {
	for id, p := range b.pending {
		if !now.Before(p.Deadline) {
			delete(b.pending, id)
		}
	}
	for a, d := range b.grants {
		if !now.Before(d) {
			delete(b.grants, a)
		}
	}
}

// proposal returns a private handle for the trusted confirmation surface.
// A handle is never an approval and cannot select a different read.
func (b *pluginReadBroker) propose(ctx context.Context, t pluginReadTarget) (string, error) {
	b.mu.Lock()
	epoch := b.generation
	b.mu.Unlock()
	d, err := b.resolve(ctx, t)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if epoch != b.generation {
		return "", pluginReadDenied("access_changed")
	}
	now := b.now()
	b.expireLocked(now)
	if len(b.pending) >= 512 {
		return "", pluginReadDenied("pending_limit")
	}
	id := rand.Text()
	b.pending[id] = pluginReadTicket{epoch, d, now.Add(5 * time.Minute)}
	log.Printf("[PLUGIN_READ] event=proposed scope=%s", d.Authority.Scope)
	return id, nil
}

// confirm is for the authenticated human surface only. Never register it
// with a tool, connector or plugin manifest. A false remember is one read.
func (b *pluginReadBroker) confirm(ctx context.Context, id string, remember bool) (string, error) {
	b.mu.Lock()
	p, ok := b.pending[id]
	delete(b.pending, id)
	b.mu.Unlock()
	if !ok || !b.now().Before(p.Deadline) {
		return "", pluginReadDenied("expired_or_used")
	}
	return b.dispatch(ctx, p, remember, false)
}
func (b *pluginReadBroker) readGranted(ctx context.Context, t pluginReadTarget) (string, error) {
	d, err := b.resolve(ctx, t)
	if err != nil {
		return "", err
	}
	return b.dispatch(ctx, pluginReadTicket{Decision: d}, false, true)
}

func (b *pluginReadBroker) dispatch(ctx context.Context, p pluginReadTicket, remember, existing bool) (string, error) {
	d := p.Decision
	a := d.Authority
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	id := rand.Text()
	b.mu.Lock()
	if !existing && p.Generation != b.generation || existing && !b.now().Before(b.grants[a]) {
		b.mu.Unlock()
		return "", pluginReadDenied("no_grant")
	}
	b.active[id] = struct {
		decision pluginReadDecision
		cancel   context.CancelFunc
	}{d, cancel}
	b.mu.Unlock()
	defer func() { b.mu.Lock(); delete(b.active, id); b.mu.Unlock() }()
	current, err := b.resolve(run, d.Target)
	if err != nil || current != d || run.Err() != nil {
		return "", pluginReadDenied("authority_changed")
	}
	b.mu.Lock()
	now := b.now()
	if run.Err() != nil || existing && !now.Before(b.grants[a]) || !existing && !now.Before(p.Deadline) {
		b.mu.Unlock()
		return "", pluginReadDenied("expired_or_revoked")
	}
	if remember {
		b.expireLocked(now)
		b.grants[a] = now.Add(30 * 24 * time.Hour)
	}
	b.mu.Unlock()
	if run.Err() != nil {
		return "", pluginReadDenied("cancelled")
	}
	body, err := b.connector.ReadPull(run, d)
	if err != nil {
		return "", pluginReadDenied("connector_failed")
	}
	current, err = b.resolve(run, d.Target)
	if err != nil || current != d || run.Err() != nil {
		return "", pluginReadDenied("access_lost")
	}
	log.Printf("[PLUGIN_READ] event=completed remembered=%t scope=%s", remember || existing, a.Scope)
	return body, nil
}

// Invalidate only this actor's package, including work in flight. The
// connector must also advance its access revision on any revocation.
func (b *pluginReadBroker) revoke(actor, pkg string) {
	b.revokeScope(actor, pkg, "", "")
}
func (b *pluginReadBroker) revokeScope(actor, pkg, root, scope string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// A manual revoke also invalidates in-progress proposals. Scoped
	// package changes are already bound to the installation activation;
	// do not bump the global generation or interrupt unrelated approvals.
	if root == "" && scope == "" {
		b.generation++
		for id, t := range b.pending {
			t.Generation = b.generation
			b.pending[id] = t
		}
	}
	affected := 0
	if scope == "installed" || (scope == "" && root != "") {
		scope = "project"
	}
	matches := func(a pluginReadAuthority) bool {
		return a.Actor == actor && a.Package == pkg && (root == "" || a.Project == root) && (scope == "" || a.Scope == scope)
	}
	for id, t := range b.pending {
		if matches(t.Decision.Authority) {
			delete(b.pending, id)
			affected++
		}
	}
	for a := range b.grants {
		if matches(a) {
			delete(b.grants, a)
			affected++
		}
	}
	for _, r := range b.active {
		if matches(r.decision.Authority) {
			r.cancel()
			affected++
		}
	}
	if affected > 0 || root == "" {
		log.Printf("[PLUGIN_READ] event=revoked scope=%s affected=%d", scope, affected)
	}
}
