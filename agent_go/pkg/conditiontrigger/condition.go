// Package conditiontrigger implements condition callers independently of products.
// Hosts supply sandbox execution, durable storage and authorized target adapters.
package conditiontrigger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/keyedlock"
)

// ScriptFolder holds Watcher check scripts, in the project's .agentworks/ (#4009).
const ScriptFolder = "watchers"

const (
	MaxOutput      = 64 * 1024
	MaxPayload     = 16 * 1024
	MaxEvents      = 20
	MaxPending     = 100
	MaxRows        = 4096
	RecoveryWindow = 6 * 24 * time.Hour
)

var ErrBacklog = errors.New("watcher dispatch backlog full")
var ErrChecking = errors.New("watcher check already running")
var ErrPaused = errors.New("watcher is paused")

// ErrSuperseded: the watcher's settings changed while a check was running. Not a failure: the check stops and the
// next one uses the new settings; an event it was dispatching stays pending for them (#8890).
var ErrSuperseded = errors.New("watcher settings changed during this check")

// HoldError proves admission stopped before target execution.
type HoldError struct{ Err error }

func (e HoldError) Error() string { return e.Err.Error() }
func (e HoldError) Unwrap() error { return e.Err }

type PermanentError struct{ Err error }

func (e PermanentError) Error() string { return e.Err.Error() }
func (e PermanentError) Unwrap() error { return e.Err }

type Target struct {
	InputPreset string                 `json:"input_preset,omitempty"`
	Inputs      map[string]string      `json:"inputs,omitempty"`
	Kind        string                 `json:"kind"` // agent, function, trigger
	Name        string                 `json:"name,omitempty"`
	Function    string                 `json:"function,omitempty"`
	TriggerID   string                 `json:"trigger_id,omitempty"`
	ChatID      string                 `json:"chat_id,omitempty"`
	Message     string                 `json:"message,omitempty"`
	Arguments   map[string]interface{} `json:"arguments,omitempty"`
	Routes      map[string]string      `json:"route_selections,omitempty"`
	Groups      []string               `json:"group_names,omitempty"`
	// Feed targets (#3476): App picks the row's icon in the person's Project
	// activity; Link is where opening the row goes (the channel, folder or board).
	App  string `json:"app,omitempty"`
	Link string `json:"link,omitempty"`
	// Steps (#3625): the person's own steps an item of this row goes through,
	// first to last; none means FeedDefaultSteps. Rules says in plain words
	// who moves an item to which step; agents follow it, the server does not.
	Steps []string `json:"steps,omitempty"`
	Rules string   `json:"rules,omitempty"`
}

// FeedApps are the kinds of Project activity row a feed Watcher can show.
var FeedApps = []string{"slack", "mail", "drive", "tasks", "other"}

// FeedDefaultSteps are the steps of a feed row whose person wrote none.
var FeedDefaultSteps = []string{"New", "Working", "Done"}

// FeedSteps are the row's steps, first to last.
func (t Target) FeedSteps() []string {
	if len(t.Steps) == 0 {
		return FeedDefaultSteps
	}
	return t.Steps
}

func validFeedSteps(steps []string, rules string) error {
	if len(steps) == 0 {
		if len(rules) > 2000 {
			return errors.New("feed rules must be at most 2000 characters")
		}
		return nil
	}
	if len(steps) < 2 || len(steps) > 8 {
		return errors.New("a feed row needs 2 to 8 steps, first to last")
	}
	seen := map[string]bool{}
	for _, step := range steps {
		key := strings.ToLower(strings.TrimSpace(step))
		if key == "" || step != strings.TrimSpace(step) || len([]rune(step)) > 24 {
			return errors.New("each feed step is one short name of at most 24 characters")
		}
		if seen[key] {
			return fmt.Errorf("feed step %q is listed twice", step)
		}
		seen[key] = true
	}
	if len(rules) > 2000 {
		return errors.New("feed rules must be at most 2000 characters")
	}
	return nil
}

// Old selectors must refuse even when explicitly null; omission means defaults.
func (t *Target) UnmarshalJSON(data []byte) error {
	type plain Target
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if _, old := fields["group_names"]; old {
		return fmt.Errorf("group selection is retired; use optional input_preset and inputs for one run")
	}
	*t = Target(value)
	return nil
}

// Payload becomes named function arguments, or event data for messages/triggers.
// Target selection and constant arguments are never taken from script output.
type GitHubPR struct {
	ConnectionID string   `json:"connection_id,omitempty"`
	ChatKey      string   `json:"chat_key,omitempty"`
	SessionID    string   `json:"session_id,omitempty"`
	Repository   string   `json:"repository"`
	Number       int      `json:"number"`
	Mode         string   `json:"mode"` // checks, deployment, autofix, ready (autofix until the PR is merge-ready; never merges)
	Worktree     string   `json:"worktree,omitempty"`
	Branch       string   `json:"branch,omitempty"`
	Login        string   `json:"login,omitempty"`       // selected by the server
	HeadSHA      string   `json:"head_sha,omitempty"`    // fixed for a one-time wait
	ReviewBots   []string `json:"review_bots,omitempty"` // explicitly chosen by the owner
}

// SlackThread waits for replies to one Slack message the owner's agent sent as them (personal Slack, #5550).
// The server reads the thread as the owner, with the same Slack connection and chat the send used, calling only
// Slack's two read tools, and wakes only the chat that sent the message. The owner's and bots' replies never wake it.
type SlackThread struct {
	ChatKey   string `json:"chat_key,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Server    string `json:"server"`            // the personal Slack connection's bridge name, as the send used it
	Tool      string `json:"tool,omitempty"`    // the send's tool name; the read tool keeps its prefix
	ChannelID string `json:"channel_id"`        // where the message went (a D… channel for a direct message)
	ThreadTS  string `json:"thread_ts"`         // the thread to read: the sent message, or the thread it replied in
	SentTS    string `json:"sent_ts"`           // the sent message itself; only later messages count
	Link      string `json:"link,omitempty"`    // Slack's link to the sent message
	Label     string `json:"label,omitempty"`   // "#channel" or "a direct message", for the chat
	Preview   string `json:"preview,omitempty"` // short single-line excerpt of the sent message (#5802)
	ExpiresAt int64  `json:"expires_at"`        // Unix seconds; the wait ends and tells the chat
	// AutoReply lets the woken chat answer on Slack itself, as the person, without asking first (owner, 4 Dec,
	// #5660: off by default, the person turns it on per wait).
	AutoReply bool `json:"auto_reply,omitempty"`
}

var slackTS = regexp.MustCompile(`^[0-9]{10}\.[0-9]{6}$`)
var slackChannel = regexp.MustCompile(`^[A-Z0-9]{6,20}$`)

// ToReplyWait promotes a legacy saved slack_thread record into the unified ReplyWait shape (#5809).
func (t *SlackThread) ToReplyWait() *ReplyWait {
	if t == nil {
		return nil
	}
	return &ReplyWait{
		Source:       ReplySourceSlack,
		ChatKey:      t.ChatKey,
		SessionID:    t.SessionID,
		ConnectionID: t.Server,
		TargetID:     t.ChannelID,
		ThreadID:     t.ThreadTS,
		SentID:       t.SentTS,
		Link:         t.Link,
		Label:        t.Label,
		Preview:      t.Preview,
		ExpiresAt:    t.ExpiresAt,
		AutoReply:    t.AutoReply,
	}
}

// ReplyWait source identifiers (#5723, narrowed in #5798 to Slack and GitHub).
const (
	ReplySourceSlack       = "slack"
	ReplySourceGitHubIssue = "github_issue"
)

// ReplyMode controls how a communication reply-wait Watcher handles outbound replies (#6961).
const (
	ReplyModeObserve = "observe"
	ReplyModeDraft   = "draft"
	ReplyModeSafe    = "safe"
	ReplyModeFull    = "full"
)

// ValidReplyMode reports whether mode is empty (legacy default) or one of the 4 reply modes.
func ValidReplyMode(mode string) bool {
	switch mode {
	case "", ReplyModeObserve, ReplyModeDraft, ReplyModeSafe, ReplyModeFull:
		return true
	}
	return false
}

// ValidReplyWaitSource reports whether source is one of the supported reply-wait sources.
func ValidReplyWaitSource(source string) bool {
	switch source {
	case ReplySourceSlack, ReplySourceGitHubIssue:
		return true
	}
	return false
}

// ReplyWait waits for replies on one external item (Slack thread or GitHub issue) that the project
// owner's chat sent or chose (#5723, #5798, #5809). Legacy saved SlackThread records normalize
// into ReplyWait (source="slack") via NormalizeReplyWait / EffectiveReplyWait.
type ReplyWait struct {
	Source           string `json:"source"`
	ChatKey          string `json:"chat_key,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	ConnectionID     string `json:"connection_id,omitempty"`
	TargetID         string `json:"target_id"`
	ThreadID         string `json:"thread_id,omitempty"`
	SentID           string `json:"sent_id,omitempty"`
	SinceTS          string `json:"since_ts,omitempty"`
	Link             string `json:"link,omitempty"`
	Label            string `json:"label,omitempty"`
	Preview          string `json:"preview,omitempty"`
	ExpiresAt        int64  `json:"expires_at,omitempty"`
	Ongoing          bool   `json:"ongoing,omitempty"`
	AutoReply        bool   `json:"auto_reply,omitempty"`
	ReplyMode        string `json:"reply_mode,omitempty"`
	SkipBots         bool   `json:"skip_bots,omitempty"`
	SkipSelf         bool   `json:"skip_self,omitempty"`
	MentionsOnly     bool   `json:"mentions_only,omitempty"`
	ReactionsAllowed *bool  `json:"reactions_allowed,omitempty"`
	CustomRule       string `json:"custom_rule,omitempty"`
	FilterRule       string `json:"filter_rule,omitempty"`
	AgentTag         bool   `json:"agent_tag,omitempty"`
}

// EffectiveReplyMode resolves the active reply policy mode, keeping full backward
// compatibility with legacy AutoReply booleans (false -> draft, true -> full).
func (w *ReplyWait) EffectiveReplyMode() string {
	if w == nil {
		return ReplyModeDraft
	}
	if w.ReplyMode != "" {
		return w.ReplyMode
	}
	if w.AutoReply {
		return ReplyModeFull
	}
	return ReplyModeDraft
}

// EffectiveReactionsAllowed reports whether emoji reactions are allowed to send
// automatically without approval for this watch (defaults to true in safe/full modes).
func (w *ReplyWait) EffectiveReactionsAllowed() bool {
	if w == nil {
		return false
	}
	if w.ReactionsAllowed != nil {
		return *w.ReactionsAllowed
	}
	mode := w.EffectiveReplyMode()
	return mode == ReplyModeSafe || mode == ReplyModeFull
}

// EffectiveReplyWait returns ReplyWait, or converts a legacy SlackThread when present.
func (c Config) EffectiveReplyWait() *ReplyWait {
	if c.ReplyWait != nil {
		return c.ReplyWait
	}
	return c.SlackThread.ToReplyWait()
}

// NormalizeReplyWait promotes a legacy SlackThread into ReplyWait when ReplyWait is unset.
// When both are set, both remain so Validate refuses the conflicting watcher.
func (c *Config) NormalizeReplyWait() {
	if c != nil && c.SlackThread != nil && c.ReplyWait == nil {
		c.ReplyWait = c.SlackThread.ToReplyWait()
		c.SlackThread = nil
	}
}

// Native watches are run by the server (no script) and wake exactly one saved chat.
func (c Config) Native() bool { return c.GitHubPR != nil || c.EffectiveReplyWait() != nil }

// BoundChat is the one chat a native watch belongs to.
func (c Config) BoundChat() (key, session string, ok bool) {
	if c.GitHubPR != nil {
		return c.GitHubPR.ChatKey, c.GitHubPR.SessionID, true
	}
	if w := c.EffectiveReplyWait(); w != nil {
		return w.ChatKey, w.SessionID, true
	}
	return "", "", false
}

// FollowsHead: autofix and ready watches keep going across new pushes until the PR closes.
func (p *GitHubPR) FollowsHead() bool { return p != nil && (p.Mode == "autofix" || p.Mode == "ready") }

type Config struct {
	GitHubPR       *GitHubPR    `json:"github_pr,omitempty"`
	SlackThread    *SlackThread `json:"slack_thread,omitempty"`
	ReplyWait      *ReplyWait   `json:"reply_wait,omitempty"`
	CheckMode      string       `json:"check_mode,omitempty"`
	EmailSource    string       `json:"email_source,omitempty"`
	EmailAccountID string       `json:"email_account_id,omitempty"`
	EmailSince     int64        `json:"email_since,omitempty"`
	EventAuthMode  string       `json:"event_auth_mode,omitempty"`
	EventSecret    string       `json:"event_secret_name,omitempty"`
	Once           bool         `json:"once,omitempty"`
	Script         string       `json:"script"`
	SHA256         string       `json:"sha256"`
	Secrets        []string     `json:"secrets,omitempty"`
	Target         Target       `json:"target"`
}

var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (c Config) PersonalGmail() bool {
	return c.CheckMode == "inbox" && c.EmailSource == "personal_gmail"
}

func (c Config) WakesOnChanges() bool { return c.WakesOnEvents() || c.CheckMode == "inbox" }

func (c Config) WakesOnEvents() bool { return c.CheckMode == "event" || c.CheckMode == "both" }

func (c Config) Validate() error {
	if c.EmailSource != "" && c.EmailSource != "crew_inbox" && c.EmailSource != "personal_gmail" {
		return errors.New("email_source must be crew_inbox or personal_gmail")
	}
	if c.EmailSource != "" && c.CheckMode != "inbox" {
		return errors.New("email_source requires check_mode=inbox")
	}
	if c.PersonalGmail() && c.EmailAccountID == "" {
		return errors.New("choose your Gmail inbox account in your project's Vault panel or in chat before creating this Watcher")
	}

	switch c.CheckMode {
	case "", "schedule", "event", "both", "inbox":
	default:
		return errors.New("check_mode must be schedule, event, both or inbox")
	}
	if c.EventAuthMode != "" && c.EventAuthMode != "bearer" && c.EventAuthMode != "github" {
		return errors.New("event_auth_mode must be bearer or github")
	}
	if c.WakesOnEvents() {
		selected := false
		for _, name := range c.Secrets {
			selected = selected || name == c.EventSecret
		}
		if !secretName.MatchString(c.EventSecret) || !selected {
			return errors.New("select an existing secret for webhook authentication and set event_secret_name to its name")
		}
	}
	nativeCount := 0
	if c.GitHubPR != nil {
		nativeCount++
	}
	if c.SlackThread != nil {
		nativeCount++
	}
	if c.ReplyWait != nil {
		nativeCount++
	}
	if nativeCount > 1 {
		return errors.New("a Watcher watches one source")
	}
	if w := c.EffectiveReplyWait(); w != nil {
		if !ValidReplyWaitSource(w.Source) {
			return errors.New("choose a supported reply wait source")
		}
		if w.Source == ReplySourceSlack {
			if !slackChannel.MatchString(w.TargetID) {
				return errors.New("choose a Slack DM, channel, or thread to watch")
			}
			if (w.ThreadID != "" && !slackTS.MatchString(w.ThreadID)) || (w.SentID != "" && !slackTS.MatchString(w.SentID)) || (w.SinceTS != "" && !slackTS.MatchString(w.SinceTS)) {
				return errors.New("choose a valid Slack message or thread time")
			}
			if strings.TrimSpace(w.ConnectionID) == "" || len(w.ConnectionID) > 200 || strings.ContainsAny(w.ConnectionID, "/\\\x00\r\n ") {
				return errors.New("save the Slack account that sent the message")
			}
			if c.SlackThread != nil && (len(c.SlackThread.Tool) > 200 || strings.ContainsAny(c.SlackThread.Tool, "/\\\x00\r\n ")) {
				return errors.New("save the Slack account that sent the message")
			}
		} else if strings.TrimSpace(w.TargetID) == "" || len(w.TargetID) > 300 || strings.ContainsAny(w.TargetID, "\x00\r\n") {
			return errors.New("choose the thread or issue to wait on")
		}
		if len(w.ConnectionID) > 200 || len(w.ThreadID) > 300 || len(w.SentID) > 300 || len(w.SinceTS) > 300 || strings.ContainsAny(w.ConnectionID+w.ThreadID+w.SentID+w.SinceTS, "/\\\x00\r\n ") {
			return errors.New("invalid reply wait connection or message identifier")
		}
		if (!w.Ongoing && w.ExpiresAt <= 0) || (w.Ongoing && w.ExpiresAt != 0) || len(w.Link) > 2048 || len(w.Label) > 200 || len(w.Preview) > 300 {
			return errors.New("set when to stop waiting for replies")
		}
		if !ValidReplyMode(w.ReplyMode) {
			return errors.New("reply_mode must be observe, draft, safe or full")
		}
		if len([]rune(w.CustomRule)) > 400 || strings.ContainsRune(w.CustomRule, '\x00') {
			return errors.New("custom_rule can be at most 400 characters")
		}
		if len([]rune(w.FilterRule)) > 400 || strings.ContainsRune(w.FilterRule, '\x00') {
			return errors.New("filter_rule can be at most 400 characters")
		}
		if c.CheckMode != "" && c.CheckMode != "schedule" || c.EmailSource != "" || len(c.Secrets) != 0 || c.Script != "" || c.Once || c.Target.Kind != "agent" || c.Target.ChatID == "" || c.Target.ChatID == "new" {
			return errors.New("a reply wait checks on a schedule and sends to one existing project chat")
		}
	} else if c.GitHubPR != nil {
		p := c.GitHubPR
		if !regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(p.Repository) || strings.Contains(p.Repository, "..") || p.Number < 1 {
			return errors.New("choose a GitHub repository and pull request number")
		}
		if p.Mode != "checks" && p.Mode != "deployment" && p.Mode != "autofix" && p.Mode != "ready" {
			return errors.New("GitHub watcher mode must be checks, deployment, autofix or ready")
		}
		if p.Login == "" || p.Branch == "" || p.HeadSHA == "" {
			return errors.New("save the GitHub account and PR head before enabling this watcher")
		}
		if len(p.Worktree) > 1024 {
			return errors.New("worktree path is too long")
		}
		if p.Worktree != "" && (path.IsAbs(p.Worktree) || path.Clean(p.Worktree) != p.Worktree || p.Worktree == ".." || strings.HasPrefix(p.Worktree, "../") || strings.ContainsAny(p.Worktree, "\\\x00\r\n")) {
			return errors.New("worktree must be a project-relative folder")
		}
		if c.CheckMode != "" && c.CheckMode != "schedule" || c.EmailSource != "" || len(c.Secrets) != 0 || c.Script != "" || c.Once || c.Target.Kind != "agent" || c.Target.ChatID == "" || c.Target.ChatID == "new" {
			return errors.New("a GitHub watcher checks on a schedule and sends to one existing project chat")
		}
		if len(p.ReviewBots) > 10 {
			return errors.New("choose at most ten review bots")
		}
		for _, bot := range p.ReviewBots {
			if !regexp.MustCompile(`^[A-Za-z0-9_-]+(?:\[bot\])?$`).MatchString(bot) {
				return errors.New("use the exact GitHub login of each chosen review bot")
			}
		}
	} else {
		if !strings.HasPrefix(c.Script, ScriptFolder+"/") || path.Clean(c.Script) != c.Script || !strings.HasSuffix(c.Script, ".py") || strings.ContainsAny(c.Script, "\\\x00\r\n") {
			return errors.New("script must be a Python file under " + ScriptFolder + "/")
		}
		if b, err := hex.DecodeString(c.SHA256); err != nil || len(b) != sha256.Size {
			return errors.New("save the script's SHA256 before enabling the watcher")
		}
	}
	if len(c.Secrets) > 20 {
		return errors.New("select at most 20 secrets")
	}
	seen := map[string]bool{}
	for _, s := range c.Secrets {
		if !secretName.MatchString(s) || seen[s] {
			return errors.New("secret names must be unique environment variable names")
		}
		seen[s] = true
	}
	switch c.Target.Kind {
	case "agent":
		if strings.TrimSpace(c.Target.Message) == "" || len(c.Target.Message) > 8*1024 {
			return errors.New("agent target needs a saved message of at most 8 KiB")
		}
	case "function":
		if c.Target.Name == "" || c.Target.Function == "" {
			return errors.New("function target needs name and function")
		}
	case "trigger":
		if c.Target.Name == "" || c.Target.TriggerID == "" {
			return errors.New("route target needs name and an existing internal trigger_id")
		}
	case "route":
		if c.Target.Groups != nil {
			return errors.New("group_names is retired; use input_preset and inputs")
		}
		if c.Target.Name == "" {
			return errors.New("route target needs a workflow name")
		}
	case "feed":
		if !slices.Contains(FeedApps, c.Target.App) {
			return errors.New("feed target app must be slack, mail, drive, tasks or other")
		}
		if c.Target.Link != "" {
			u, err := url.Parse(c.Target.Link)
			if err != nil || u.Scheme != "https" || u.Host == "" || len(c.Target.Link) > 2048 {
				return errors.New("feed target link must be an https address")
			}
		}
		if c.Once {
			return errors.New("a feed Watcher keeps watching; once is not available")
		}
		if err := validFeedSteps(c.Target.Steps, c.Target.Rules); err != nil {
			return err
		}
	default:
		return errors.New("target kind must be agent, function, route, trigger or feed")
	}
	return nil
}

func Hash(source string) string           { b := sha256.Sum256([]byte(source)); return hex.EncodeToString(b[:]) }
func (c Config) Revision() string         { b, _ := json.Marshal(c); return Hash(string(b)) }
func Submission(key, event string) string { return "condition-" + Hash(key+"\x00"+event) }

type Event struct {
	ID      string                 `json:"id"`
	Payload map[string]interface{} `json:"payload"`
}
type Output struct {
	Done   bool            `json:"done,omitempty"`
	Events []Event         `json:"events"`
	State  json.RawMessage `json:"state"`
}
type Row struct {
	Event        Event     `json:"event"`
	Revision     string    `json:"revision"`
	Status       string    `json:"status"`
	Receipt      string    `json:"receipt,omitempty"`
	DispatchedAt time.Time `json:"dispatched_at,omitempty"`
	Error        string    `json:"error,omitempty"`
	SeenAt       time.Time `json:"seen_at"`
	AttemptAt    time.Time `json:"attempt_at,omitempty"`
	NextAttempt  time.Time `json:"next_attempt,omitempty"`
}
type Ledger struct {
	Done            bool            `json:"done,omitempty"`
	CompletedAt     time.Time       `json:"completed_at,omitempty"`
	OnceEventID     string          `json:"once_event_id,omitempty"`
	OnceRevision    string          `json:"once_revision,omitempty"`
	OnceCompletedAt time.Time       `json:"once_completed_at,omitempty"`
	State           json.RawMessage `json:"state"`
	Rows            []Row           `json:"events"`
	// Tombstones are compact identities, retained after full history is pruned.
	Tombstones map[string]time.Time `json:"tombstones,omitempty"`
}

type Store interface {
	Load(context.Context, string) (Ledger, error)
	Save(context.Context, string, Ledger) error
}
type Runner func(context.Context, Config, json.RawMessage) ([]byte, error)
type Dispatcher func(context.Context, Config, Event, string) (string, error)

// Engine locks belong to the service, not a model turn. A restarted host resumes
// dispatching rows with the exact persisted event and the same submission key.
type Engine struct {
	Store    Store
	Run      Runner
	Dispatch Dispatcher
	locks    keyedlock.Map
	polls    keyedlock.Map
	workers  sync.Map
}

// lock returns a fresh hold on key's ledger lock (one Lock or TryLock, one Unlock);
// a Watcher's key is forgotten once nothing holds it.
func (e *Engine) lock(key string) *keyedlock.Locker {
	return e.locks.Get(key)
}

// pollLock serializes concurrent Poll calls per key without blocking Read or
// Drain while e.Run executes external checks (e.g. GitHub API or scripts).
func (e *Engine) pollLock(key string) *keyedlock.Locker {
	return e.polls.Get(key)
}
func pending(s string) bool { return s == "seen" || s == "dispatching" }
func Pending(l Ledger) int {
	n := 0
	for _, r := range l.Rows {
		if pending(r.Status) {
			n++
		}
	}
	return n
}

func Parse(raw []byte) (Output, error) {
	var o Output
	if len(raw) > MaxOutput {
		return o, errors.New("watcher output exceeds 64 KiB")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return o, fmt.Errorf("watcher output must be {events: [...], state: {...}}: %w", err)
	}
	// Reject trailing JSON/text as well as multiple documents.
	if json.Valid(raw) == false {
		return o, errors.New("watcher output must be one JSON document")
	}
	if o.Events == nil || len(o.Events) > MaxEvents {
		return o, errors.New("events must be an array of at most 20 items")
	}
	if len(o.State) == 0 {
		o.State = json.RawMessage(`{}`)
	}
	var state map[string]interface{}
	if json.Unmarshal(o.State, &state) != nil || state == nil {
		return o, errors.New("state must be a JSON object")
	}
	seen := map[string]bool{}
	for _, ev := range o.Events {
		if strings.TrimSpace(ev.ID) == "" || len(ev.ID) > 256 || seen[ev.ID] || ev.Payload == nil {
			return o, errors.New("each event needs a unique id (1–256 bytes) and an object payload")
		}
		seen[ev.ID] = true
		b, _ := json.Marshal(ev.Payload)
		if len(b) > MaxPayload {
			return o, errors.New("event payload exceeds 16 KiB")
		}
	}
	return o, nil
}

// Poll atomically records every new event and its cursor in one durable write.
// It never dispatches while holding the poll lock, never holds the ledger lock
// across e.Run (so Read and Drain stay non-blocking during external checks),
// and never advances on failure.
func (e *Engine) Poll(ctx context.Context, key string, c Config, now time.Time) (int, error) {
	poll := e.pollLock(key)
	if !poll.TryLock() {
		return 0, ErrChecking
	}
	defer poll.Unlock()

	m := e.lock(key)
	m.Lock()
	l, err := e.Store.Load(ctx, key)
	m.Unlock()
	if err != nil {
		return 0, err
	}
	// Selection survives failed delivery and restart; a one-time wait never
	// runs the detector again once its event is durably queued.
	if l.Done || c.Once && l.OnceEventID != "" {
		return 0, nil
	}
	if Pending(l) >= MaxPending {
		return 0, ErrBacklog
	}
	state := append(json.RawMessage(nil), l.State...)

	raw, err := e.Run(ctx, c, state)
	if err != nil {
		return 0, err
	}
	o, err := Parse(raw)
	if err != nil {
		return 0, err
	}

	m.Lock()
	defer m.Unlock()
	// Reload under the ledger lock so concurrent Drain updates (dispatched rows,
	// OnceCompletedAt, CompletedAt) made while e.Run executed are preserved.
	l, err = e.Store.Load(ctx, key)
	if err != nil {
		return 0, err
	}
	if l.Done || c.Once && l.OnceEventID != "" {
		return 0, nil
	}
	if Pending(l) >= MaxPending {
		return 0, ErrBacklog
	}
	if l.Tombstones == nil {
		l.Tombstones = map[string]time.Time{}
	}
	rows := l.Rows[:0]
	for index, r := range l.Rows {
		if !pending(r.Status) && r.Status != "needs_reconciliation" && (now.Sub(r.SeenAt) > 30*24*time.Hour || index < len(l.Rows)-200) {
			l.Tombstones[Hash(r.Event.ID)] = r.SeenAt.Add(120 * 24 * time.Hour)
		} else {
			rows = append(rows, r)
		}
	}
	l.Rows = rows
	for id, until := range l.Tombstones {
		if now.After(until) {
			delete(l.Tombstones, id)
		}
	}
	for len(l.Tombstones) > 8192 {
		var oldest string
		var at time.Time
		for id, until := range l.Tombstones {
			if oldest == "" || until.Before(at) {
				oldest, at = id, until
			}
		}
		delete(l.Tombstones, oldest)
	}
	known := map[string]bool{}
	for _, r := range l.Rows {
		known[r.Event.ID] = true
	}
	n := 0
	for _, ev := range o.Events {
		if known[ev.ID] || l.Tombstones[Hash(ev.ID)].After(now) {
			continue
		}
		if c.Once && l.OnceEventID != "" {
			l.Rows = append(l.Rows, Row{Event: ev, Revision: c.Revision(), Status: "skipped", Error: "not sent (one-time watcher)", SeenAt: now})
			continue
		}
		l.Rows = append(l.Rows, Row{Event: ev, Revision: c.Revision(), Status: "seen", SeenAt: now})
		n++
		if c.Once {
			l.OnceEventID, l.OnceRevision = ev.ID, c.Revision()
		}
	}
	if Pending(l) > MaxPending || len(l.Rows) > MaxRows {
		return 0, ErrBacklog
	}
	l.State = o.State
	l.Done = o.Done
	return n, e.Store.Save(ctx, key, l)
}

// Drain is separate from Poll. Dispatchers return durable acceptance receipts,
// not the target's final answer. One worker per caller supplies backpressure.
func (e *Engine) Drain(ctx context.Context, key string, c Config, now time.Time) error {
	if _, loaded := e.workers.LoadOrStore(key, true); loaded {
		return nil
	}
	defer e.workers.Delete(key)
	for i := 0; i < MaxEvents; i++ {
		m := e.lock(key)
		m.Lock()
		l, err := e.Store.Load(ctx, key)
		if err != nil {
			m.Unlock()
			return err
		}
		if c.Once && !l.OnceCompletedAt.IsZero() {
			m.Unlock()
			return nil
		}
		idx := -1
		for j, r := range l.Rows {
			if pending(r.Status) && !r.NextAttempt.After(now) && (!c.Once || l.OnceEventID == "" || r.Event.ID == l.OnceEventID) {
				idx = j
				break
			}
		}
		if idx == -1 {
			if l.Done && Pending(l) == 0 && l.CompletedAt.IsZero() {
				complete := true
				for _, row := range l.Rows {
					if row.Status == "failed" || row.Status == "needs_reconciliation" {
						complete = false
					}
				}
				if complete {
					l.CompletedAt = now
					err = e.Store.Save(ctx, key, l)
				}
			}
			m.Unlock()
			return err
		}
		r := l.Rows[idx]
		previousStatus, previousAttempt := r.Status, r.AttemptAt
		if r.Revision != c.Revision() {
			r.Status, r.Error = "needs_reconciliation", "trigger configuration changed before dispatch"
		} else if r.Status == "dispatching" && now.Sub(r.AttemptAt) >= RecoveryWindow {
			r.Status, r.Error = "needs_reconciliation", "uncertain call exceeded its safe retry window"
		} else {
			if c.Once && l.OnceEventID == "" {
				l.OnceEventID, l.OnceRevision = r.Event.ID, c.Revision()
			}
			r.Status = "dispatching"
			if r.AttemptAt.IsZero() {
				r.AttemptAt = now
			}
		}
		l.Rows[idx] = r
		if err = e.Store.Save(ctx, key, l); err != nil {
			m.Unlock()
			return err
		}
		m.Unlock()
		if r.Status == "needs_reconciliation" {
			continue
		}
		receipt, dispatchErr := e.Dispatch(ctx, c, r.Event, Submission(key, r.Event.ID))
		m.Lock()
		l, err = e.Store.Load(ctx, key)
		if err != nil {
			m.Unlock()
			return err
		}
		for j := range l.Rows {
			if l.Rows[j].Event.ID == r.Event.ID {
				if dispatchErr == nil {
					l.Rows[j].Status = "dispatched"
					l.Rows[j].Receipt = receipt
					l.Rows[j].DispatchedAt = now
					l.Rows[j].Error = ""
					if c.Once {
						l.OnceCompletedAt = now
					}
				} else {
					l.Rows[j].Error = dispatchErr.Error()
					l.Rows[j].NextAttempt = now.Add(5 * time.Minute)
					if errors.Is(dispatchErr, ErrPaused) || errors.Is(dispatchErr, ErrSuperseded) {
						l.Rows[j].Status = previousStatus
						l.Rows[j].AttemptAt = previousAttempt
						l.Rows[j].NextAttempt = time.Time{}
					}
					var permanent PermanentError
					if errors.As(dispatchErr, &permanent) {
						l.Rows[j].Status = "failed"
					}
				}
				break
			}
		}
		if c.Once && !l.OnceCompletedAt.IsZero() {
			for j := range l.Rows {
				if pending(l.Rows[j].Status) && l.Rows[j].Event.ID != l.OnceEventID {
					l.Rows[j].Status, l.Rows[j].Error = "skipped", "not sent (one-time watcher)"
				}
			}
		}
		err = e.Store.Save(ctx, key, l)
		m.Unlock()
		if err != nil {
			return err
		}
		if dispatchErr != nil {
			return dispatchErr
		}
		if c.Once {
			return nil
		}
	}
	return nil
}

// UpdateState serializes a source-side change with Poll's read/run/write cycle.
// Take the locks in Poll order so neither a cursor nor concurrent delivery is lost.
func (e *Engine) UpdateState(ctx context.Context, key string, update func(json.RawMessage) (json.RawMessage, error)) error {
	poll := e.pollLock(key)
	poll.Lock()
	defer poll.Unlock()
	m := e.lock(key)
	m.Lock()
	defer m.Unlock()
	l, err := e.Store.Load(ctx, key)
	if err != nil || l.Done || !l.CompletedAt.IsZero() || !l.OnceCompletedAt.IsZero() {
		return err
	}
	l.State, err = update(l.State)
	if err != nil {
		return err
	}
	return e.Store.Save(ctx, key, l)
}

func (e *Engine) Read(ctx context.Context, key string) (Ledger, error) {
	m := e.lock(key)
	m.Lock()
	defer m.Unlock()
	return e.Store.Load(ctx, key)
}
