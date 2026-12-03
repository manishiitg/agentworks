// Package livefeed is an in-process "something changed" bus for the header
// and right-pane live stream (GET /api/live). Writers call Publish after a
// change commits; each open stream receives coalesced notices and refetches
// the affected data through the normal read endpoints.
//
// Notices carry no data, only a kind and an optional workflow path, so the
// feed never bypasses the read endpoints' own access rules. Chat
// conversations are out of scope: they keep their per-session streams.
//
// See docs/design/live_update_feed.md.
package livefeed

import (
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

// Kind names what changed (canonical wire enum in pkg/apicontract).
type Kind = apicontract.LiveFeedKind

// AlertEvent names the alert type for sound_alert notices.
type AlertEvent = apicontract.LiveFeedAlertEvent

const (
	// Sessions: the set or status of running sessions/executions changed
	// (header activity monitor). Never published per event, only on status
	// transitions.
	// MenuFilter is an owner-only change of the Projects page filter.
	AccountLimits Kind = apicontract.LiveFeedAccountLimits
	MenuFilter    Kind = apicontract.LiveFeedMenuFilter
	Appearance    Kind = apicontract.LiveFeedAppearance
	// VaultConnections: owner-only notice after account setup or discovery changes.
	VaultConnections Kind = apicontract.LiveFeedVaultConnections
	Sessions         Kind = apicontract.LiveFeedSessions
	CrewPanel        Kind = apicontract.LiveFeedCrewPanel
	// Schedules: the workflow schedule summary changed (header).
	Schedules Kind = apicontract.LiveFeedSchedules
	// NeedsYou: solo Needs-you cards or project-task Needs-you state changed.
	NeedsYou Kind = apicontract.LiveFeedNeedsYou
	// Notifications: org-dashboard notifications for a workflow changed.
	Notifications Kind = apicontract.LiveFeedNotifications
	// HumanInputs: report human inputs ("needs your input") for a workflow changed.
	HumanInputs Kind = apicontract.LiveFeedHumanInputs
	// Report: a workflow's Report dashboard data may have changed.
	Report Kind = apicontract.LiveFeedReport
	// Plan: the graph or its step configuration may have changed.
	Plan Kind = apicontract.LiveFeedPlan
	// UIControl: an agent queued a right-panel view action for a chat
	// session. It only wakes that session's tabs to sync with the ui-control
	// broker; the action itself is claimed there. Owner-only (PublishToUser).
	UIControl Kind = apicontract.LiveFeedUIControl
	// Browser: the connection of a user's browser extension changed (connected,
	// disconnected, selected, tab count). Owner-only (PublishToUser); the client
	// refetches /api/browser/extension instead of polling it.
	Browser Kind = apicontract.LiveFeedBrowser
	// AgentGroups: a person's own left-menu groups of a project's agents changed (a chat or tool put a new fork in
	// a group, say). Owner-only (PublishProjectToUser); the menu re-reads its groups.
	AgentGroups Kind = apicontract.LiveFeedAgentGroups
	// SoundAlert: lightweight owner-only audio alert notice (finished | failed | needs_you) so in-app chimes work
	// reliably on desktop and browser even without OS/Web Push permission.
	SoundAlert Kind = apicontract.LiveFeedSoundAlert
)

// Notice is one change (canonical wire DTO in pkg/apicontract). Workflow is the
// workspace path ("Workflow/<folder>") for workflow-scoped kinds and empty for global ones.
type Notice = apicontract.LiveFeedNotice

// Subscriber receives coalesced notices. Wake is signalled (non-blocking)
// whenever something is pending; the stream loop then calls Drain.
type Subscriber struct {
	Wake chan struct{}

	mu      sync.Mutex
	pending map[Notice]struct{}
	order   []Notice
	resync  bool
}

// maxPending bounds per-subscriber memory. Past it the subscriber is told to
// resync (refetch everything) instead of accumulating notices.
const maxPending = 256

func (s *Subscriber) add(n Notice) {
	s.mu.Lock()
	if !s.resync {
		if _, dup := s.pending[n]; !dup {
			if len(s.order) >= maxPending {
				s.resync = true
				s.pending = map[Notice]struct{}{}
				s.order = nil
			} else {
				s.pending[n] = struct{}{}
				s.order = append(s.order, n)
			}
		}
	}
	s.mu.Unlock()
	select {
	case s.Wake <- struct{}{}:
	default:
	}
}

// Drain returns the pending notices in publish order (duplicates collapsed)
// and whether the subscriber overflowed and must resync instead.
func (s *Subscriber) Drain() (notices []Notice, resync bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	notices, resync = s.order, s.resync
	s.order = nil
	s.pending = map[Notice]struct{}{}
	s.resync = false
	return notices, resync
}

// Bus fans notices out to subscribers.
type Bus struct {
	mu   sync.RWMutex
	subs map[*Subscriber]struct{}
}

func NewBus() *Bus {
	return &Bus{subs: map[*Subscriber]struct{}{}}
}

func (b *Bus) Subscribe() *Subscriber {
	s := &Subscriber{Wake: make(chan struct{}, 1), pending: map[Notice]struct{}{}}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	return s
}

func (b *Bus) Unsubscribe(s *Subscriber) {
	b.mu.Lock()
	delete(b.subs, s)
	b.mu.Unlock()
}

// Subscribers returns the number of open streams.
func (b *Bus) Subscribers() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

// Publish is non-blocking and safe from any goroutine; with no open streams
// it is a map read.
func (b *Bus) Publish(kind Kind, workflow string) {
	b.publish(Notice{Kind: kind, Workflow: workflow})
}

// PublishToUser publishes a session-scoped notice that only the given user's
// streams receive (the stream drops notices addressed to another user).
func (b *Bus) PublishToUser(kind Kind, user, session string) {
	if user == "" {
		return
	}
	b.publish(Notice{Kind: kind, Session: session, User: user})
}

func (b *Bus) PublishProject(kind Kind, project string) {
	b.publish(Notice{Kind: kind, Project: project})
}

// PublishProjectToUser is a project notice only that user's streams receive.
func (b *Bus) PublishProjectToUser(kind Kind, project, user string) {
	if user == "" {
		return
	}
	b.publish(Notice{Kind: kind, Project: project, User: user})
}

// PublishSoundAlert publishes a lightweight sound-alert notice only to streams for user.
func (b *Bus) PublishSoundAlert(user, session, project, event string) {
	if user == "" || event == "" {
		return
	}
	b.publish(Notice{Kind: SoundAlert, Session: session, Project: project, Event: AlertEvent(event), User: user})
}

func (b *Bus) publish(n Notice) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for s := range b.subs {
		s.add(n)
	}
}

// Default is the process-wide bus. Each deployment runs one agent server, so
// an in-process bus reaches every open stream.
var Default = NewBus()

// Publish publishes on the Default bus.
func Publish(kind Kind, workflow string) { Default.Publish(kind, workflow) }

// WorkflowRoot reduces any path inside a workflow ("Workflow/<folder>") or a
// shared crew ("Crew/<id>") to that root, the key clients subscribe with.
// Empty for other paths.
func WorkflowRoot(p string) string {
	parts := strings.Split(strings.Trim(strings.TrimSpace(p), "/"), "/")
	if len(parts) < 2 || (parts[0] != "Workflow" && parts[0] != "Crew") || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// IsPlanPath reports files that change the shared Graph/Plan view. Keep this
// classification in one place for workspace tools and server-side writes.
func IsPlanPath(p string) bool {
	// The owner prefix is irrelevant to the shape of the path.
	ref, ok := workspaceref.Parse(p)
	if !ok || ref.Logical() == "" {
		return false
	}
	parts := strings.Split(ref.Logical(), "/")
	start := 0
	rootEnd := 0
	switch {
	case len(parts) >= start+2 && (parts[start] == "Workflow" || parts[start] == "Crew") && parts[start+1] != "":
		rootEnd = start + 2
	case len(parts) >= start+4 && parts[start] == "Chats" && parts[start+1] == "Work" && parts[start+2] == "projects" && parts[start+3] != "":
		rootEnd = start + 4
	default:
		return false
	}
	rest := parts[rootEnd:]
	if len(rest) == 1 {
		return rest[0] == "workflow.json" || (parts[0] == "Workflow" && rest[0] == "relay.py")
	}
	return len(rest) == 2 && rest[0] == "planning" &&
		(rest[1] == "plan.json" || rest[1] == "step_config.json")
}

// PublishPlanPath keeps Workflow/Crew notices scoped. Legacy Crew
// project paths use a path-free notice; their read endpoints still authorize
// the refetch, and the feed reveals no private project path to other users.
func PublishPlanPath(p string) {
	if !IsPlanPath(p) {
		return
	}
	Default.Publish(Plan, WorkflowRoot(p))
}

// PublishWorkflow publishes a scoped notice for Workflow/ and Crew/ roots.
func PublishWorkflow(kind Kind, path string) {
	if wf := WorkflowRoot(path); wf != "" {
		Default.Publish(kind, wf)
	}
}

// IsDashboardDeclarationPath identifies the product declarations used by the
// automatic dashboard. Nested files with the same name are ordinary assets.
func IsDashboardDeclarationPath(p string) bool {
	ref, ok := workspaceref.Parse(p)
	if !ok {
		return false
	}
	relative := ""
	if root, project, ok := ref.Project(); ok {
		relative = strings.TrimPrefix(ref.Logical(), root+"/"+project+"/")
	} else {
		parts := strings.Split(ref.Logical(), "/")
		if len(parts) != 3 || (parts[0] != "Workflow" && parts[0] != "Crew") {
			return false
		}
		relative = parts[2]
	}
	return relative == "functions.json" || relative == "workflow.json"
}

// PublishDashboardDeclaration keeps private project paths out of the feed,
// just like Plan notices. The normal read endpoint still decides access.
func PublishDashboardDeclaration(p string) {
	if IsDashboardDeclarationPath(p) {
		Default.Publish(Report, WorkflowRoot(p))
	}
}
