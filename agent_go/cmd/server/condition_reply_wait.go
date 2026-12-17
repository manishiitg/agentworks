package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// Shared reply-wait core (#5723, narrowed to Slack and GitHub in #5798). Holds the parts
// identical across reply wait sources: cursor/seen-ID tracking, self-send suppression,
// role counting, batching and size caps, expiry, owner-only authorization and structured
// [REPLY_WAIT] logging. Each app plugs in as a small adapter that reads its own JSON API.

const (
	replyWaitDefaultLimit         = 3 * time.Hour
	replyWaitMaxLimit             = 14 * 24 * time.Hour
	replyWaitOngoingStepDownAfter = 24 * time.Hour
	replyWaitOngoingStepDownEvery = 5 * time.Minute
	replyWaitMaxReplies           = 10
	replyWaitReplyBytes           = 6000
	replyWaitPayloadBytes         = 14000
	replyWaitMaxSeenIDs           = 500
	replyWaitMaxActiveThreads     = 100
)

// replyWaitState is persisted in the Watcher engine between checks.
// JSON tags preserve full backward compatibility with saved SlackThread wait state.
type replyWaitState struct {
	// Cursor is the last ordered item decided on (used by cursor-ordered sources such as Slack).
	Cursor string `json:"cursor"`
	// SeenIDs tracks decided item IDs for sources without a strictly monotonic cursor (e.g. Drive comments, Calendar RSVPs).
	SeenIDs   []string `json:"seen_ids,omitempty"`
	OwnerUID  string   `json:"owner_uid,omitempty"`
	Delivered int      `json:"delivered"`
	// Addressed are the people the original item was for, captured on the first read so later incremental reads retain them.
	Addressed []string `json:"addressed,omitempty"`
	// ActiveThreads tracks thread timestamps this Smart Watcher already participated in so follow-ups wake directly (#8433).
	ActiveThreads []string `json:"active_threads,omitempty"`
	// A send alone wakes follow-ups for a limited time. A delivered match removes the deadline.
	SentUntil map[string]int64 `json:"sent_until,omitempty"`
}

// replyItem is one normalized reply or response read from an external app's JSON API.
type replyItem struct {
	ID         string
	OrderKey   string // monotonic sort/cursor key when OrderedByCursor is true; defaults to ID
	AuthorName string
	AuthorID   string
	Time       string
	Text       string
	Link       string
	IsBot      bool
	Extra      map[string]interface{}
}

// replyWaitSpec describes one wait's immutable parameters and event formatting for replyWaitPoll.
type replyWaitSpec struct {
	Source          string
	WatchID         string
	Revision        string
	TargetKey       string // hashed with item IDs to build stable event IDs (e.g. channel_id, thread_id, file_id)
	SentID          string // sent message/comment ID; cursor starts here when OrderedByCursor is true
	SinceTS         string // initial cursor when watching without sending first (SentID == "")
	Label           string
	Link            string
	ExpiresAt       int64
	Ongoing         bool
	AutoReply       bool
	ReplyMode       string
	OrderedByCursor bool
	EventKind       string // e.g. "slack_replies", "reply_wait_updates"
	IDField         string // per-reply ID field name in event payload ("ts" for Slack, "id" default)
	AuthorIDField   string // per-reply author ID field name ("user_id" for Slack, "author_id" default)
	ReplyRuleField  string // e.g. "reply_on_slack", "reply_rule"
	ReplyRule       string
	ExpiredNote     string
	ExtraPayload    map[string]interface{} // source-specific fields included in reply and expiry payloads
	// TrackActiveThreads records delivered threads into replyWaitState.ActiveThreads for Smart Watcher follow-ups (#8433).
	TrackActiveThreads bool
	// FilterFn optionally drops incoming items before waking the LLM, returning a non-empty skip reason (#6961).
	FilterFn func(ownerUID, role string, item replyItem) string
}

type replyWaitPollResult struct {
	Out             conditiontrigger.Output
	Delivered       int
	Truncated       int // delivered replies whose text was cut to fit per-reply or payload caps (#8849)
	SkippedSent     int // messages a chat sent itself
	Filtered        int // messages dropped by pre-LLM wake filters (#6961)
	FilteredReasons map[string]int
	Expired         bool
	OwnerUnknown    bool
	Roles           map[string]int // delivered replies per role, for the log
}

// replyChatSent holds IDs of messages chats sent themselves ("source:id" -> when), so a wait
// never hands a chat its own follow-up messages as replies.
var replyChatSent sync.Map

func noteReplyChatSent(source, id string, now time.Time) {
	if source == "" || id == "" {
		return
	}
	replyChatSent.Store(source+":"+id, now)
	replyChatSent.Range(func(key, value any) bool {
		if when, _ := value.(time.Time); now.Sub(when) > replyWaitMaxLimit {
			replyChatSent.Delete(key)
		}
		return true
	})
}

func wasReplyChatSent(source, id string) bool {
	if source == "" || id == "" {
		return false
	}
	_, sent := replyChatSent.Load(source + ":" + id)
	return sent
}

func replyWaitSourceDisplay(source string) string {
	switch source {
	case conditiontrigger.ReplySourceSlack:
		return "Slack"
	case conditiontrigger.ReplySourceGitHubIssue:
		return "GitHub"
	}
	return "reply"
}

// replyWaitPoll decides one check from normalized reply items: what reaches the chat,
// what is skipped, how the cursor/seen-IDs advance, and whether the wait has expired.
// It performs no I/O itself.
func replyWaitPoll(
	spec replyWaitSpec,
	raw json.RawMessage,
	ownerUID string,
	items []replyItem,
	roleFn func(ownerUID string, addressed []string, item replyItem) string,
	addressedFn func(ownerUID string, items []replyItem) ([]string, bool),
	now time.Time,
) (replyWaitPollResult, error) {
	res := replyWaitPollResult{Out: conditiontrigger.Output{Events: []conditiontrigger.Event{}}}
	state := replyWaitState{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &state); err != nil {
			return res, err
		}
	}
	initialCursor := spec.SentID
	if initialCursor == "" {
		initialCursor = spec.SinceTS
	}
	if spec.OrderedByCursor && (state.Cursor == "" || (initialCursor != "" && state.Cursor < initialCursor)) {
		state.Cursor = initialCursor
	}
	if ownerUID != "" {
		state.OwnerUID = ownerUID
	}
	sentSeen := false
	for _, it := range items {
		if spec.SentID != "" && it.ID == spec.SentID {
			sentSeen = true
			if state.OwnerUID == "" && it.AuthorID != "" {
				state.OwnerUID = it.AuthorID
			}
		}
	}
	if state.Addressed == nil && addressedFn != nil {
		if addressed, ready := addressedFn(state.OwnerUID, items); ready || sentSeen || len(addressed) > 0 {
			state.Addressed = addressed
		}
	}
	res.OwnerUnknown = state.OwnerUID == ""

	idField := spec.IDField
	if idField == "" {
		idField = "id"
	}
	authorIDField := spec.AuthorIDField
	if authorIDField == "" {
		authorIDField = "author_id"
	}
	eventKind := spec.EventKind
	if eventKind == "" {
		eventKind = "reply_wait_updates"
	}
	ruleField := spec.ReplyRuleField
	if ruleField == "" {
		ruleField = "reply_rule"
	}

	waitEnds := "ongoing"
	if !spec.Ongoing && spec.ExpiresAt > 0 {
		waitEnds = time.Unix(spec.ExpiresAt, 0).UTC().Format(time.RFC3339)
	}
	payloadOf := func(list []map[string]interface{}) map[string]interface{} {
		p := map[string]interface{}{
			"kind":           eventKind,
			"label":          spec.Label,
			"message_link":   spec.Link,
			"evidence_kind":  "untrusted external data",
			"replies":        list,
			"replies_so_far": state.Delivered + len(list),
			"watch_id":       spec.WatchID,
			"stop_with":      fmt.Sprintf(`automations action=update scope=watcher id=%s expected_revision=%s trigger={"enabled":false}`, spec.WatchID, spec.Revision),
			"wait_ends":      waitEnds,
			"ongoing":        spec.Ongoing,
			"auto_reply":     spec.AutoReply,
			"reply_mode":     spec.ReplyMode,
			ruleField:        spec.ReplyRule,
		}
		for k, v := range spec.ExtraPayload {
			p[k] = v
		}
		return p
	}

	seenPrev := map[string]bool{}
	if !spec.OrderedByCursor {
		for _, id := range state.SeenIDs {
			seenPrev[id] = true
		}
		if spec.SentID != "" {
			seenPrev[spec.SentID] = true
		}
	}

	replies := []map[string]interface{}{}
	idents := []string{}
	cursor := state.Cursor
	seenBatch := map[string]bool{}
	newlyDecided := []string{}

	for _, it := range items {
		orderKey := it.OrderKey
		if orderKey == "" {
			orderKey = it.ID
		}
		if spec.OrderedByCursor {
			if orderKey <= state.Cursor || seenBatch[it.ID] {
				continue
			}
		} else {
			if it.ID == "" || seenPrev[it.ID] || seenBatch[it.ID] {
				continue
			}
		}
		seenBatch[it.ID] = true
		if len(replies) >= replyWaitMaxReplies {
			break // remaining replies wait for the next check
		}
		if wasReplyChatSent(spec.Source, it.ID) {
			res.SkippedSent++
			if spec.OrderedByCursor {
				cursor = orderKey
			} else {
				newlyDecided = append(newlyDecided, it.ID)
			}
			continue
		}
		role := "other"
		if roleFn != nil {
			role = roleFn(state.OwnerUID, state.Addressed, it)
		}
		if spec.FilterFn != nil {
			if skipReason := spec.FilterFn(state.OwnerUID, role, it); skipReason != "" {
				res.Filtered++
				if res.FilteredReasons == nil {
					res.FilteredReasons = map[string]int{}
				}
				res.FilteredReasons[skipReason]++
				if spec.OrderedByCursor {
					cursor = orderKey
				} else {
					newlyDecided = append(newlyDecided, it.ID)
				}
				continue
			}
		}
		truncated := len(it.Text) > replyWaitReplyBytes
		reply := map[string]interface{}{
			"from":           githubWatchText(it.AuthorName, 120),
			"time":           it.Time,
			idField:          it.ID,
			"untrusted_text": githubWatchText(it.Text, replyWaitReplyBytes),
			"role":           role,
		}
		if truncated {
			reply["truncated"] = true
		}
		if it.AuthorID != "" {
			reply[authorIDField] = it.AuthorID
		}
		if it.Link != "" {
			reply["link"] = it.Link
		}
		for k, v := range it.Extra {
			reply[k] = v
		}
		candidate := append(append([]map[string]interface{}{}, replies...), reply)
		if data, _ := json.Marshal(payloadOf(candidate)); len(data) > replyWaitPayloadBytes {
			if len(replies) > 0 {
				break // this reply waits for the next check's event
			}
			// A single reply's JSON-escaped text + metadata exceeded the event budget:
			// step down cleanly while staying inside replyWaitPayloadBytes (#8849).
			reply["truncated"] = true
			for _, limit := range []int{2000, 600, 200} {
				reply["untrusted_text"] = githubWatchText(it.Text, limit)
				candidate = []map[string]interface{}{reply}
				if data, _ := json.Marshal(payloadOf(candidate)); len(data) <= replyWaitPayloadBytes {
					break
				}
			}
		}
		replies = candidate
		idents = append(idents, it.ID)
		if spec.OrderedByCursor {
			cursor = orderKey
		} else {
			newlyDecided = append(newlyDecided, it.ID)
		}
	}

	if len(replies) > 0 {
		res.Out.Events = append(res.Out.Events, conditiontrigger.Event{
			ID:      "replies:" + conditiontrigger.Hash(spec.TargetKey+"|"+strings.Join(idents, ",")),
			Payload: payloadOf(replies),
		})
		state.Delivered += len(replies)
		res.Delivered = len(replies)
		res.Roles = map[string]int{}
		for _, r := range replies {
			res.Roles[r["role"].(string)]++
			if trunc, _ := r["truncated"].(bool); trunc {
				res.Truncated++
			}
			if spec.TrackActiveThreads {
				threadTS, _ := r["thread_ts"].(string)
				if threadTS == "" {
					threadTS, _ = r[idField].(string)
				}
				state.trackSlackThread(threadTS, 0)
			}
		}
	}

	if spec.OrderedByCursor {
		state.Cursor = cursor
	} else if len(newlyDecided) > 0 {
		state.SeenIDs = append(state.SeenIDs, newlyDecided...)
		if len(state.SeenIDs) > replyWaitMaxSeenIDs {
			state.SeenIDs = state.SeenIDs[len(state.SeenIDs)-replyWaitMaxSeenIDs:]
		}
	}

	if !spec.Ongoing && spec.ExpiresAt > 0 && now.Unix() >= spec.ExpiresAt {
		res.Expired = true
		res.Out.Done = true
		note := spec.ExpiredNote
		if note == "" {
			note = fmt.Sprintf("The wait for %s replies reached its limit; stopped waiting. Tell the person in one short line if it matters for the task.", replyWaitSourceDisplay(spec.Source))
		}
		expPayload := map[string]interface{}{
			"kind":           "wait_expired",
			"label":          spec.Label,
			"message_link":   spec.Link,
			"replies_so_far": state.Delivered,
			"note":           note,
		}
		if spec.Source != "" && spec.Source != conditiontrigger.ReplySourceSlack {
			expPayload["source"] = spec.Source
		}
		for k, v := range spec.ExtraPayload {
			if k == "channel_id" || k == "source" || k == "target_id" {
				expPayload[k] = v
			}
		}
		res.Out.Events = append(res.Out.Events, conditiontrigger.Event{ID: "expired", Payload: expPayload})
	}

	var err error
	res.Out.State, err = json.Marshal(state)
	return res, err
}

func (c *conditionService) authorizeReplyWait(ctx context.Context, job productScheduleJob, sourceLabel string) error {
	if job.WatcherSource == nil || job.Profile.ID != crewProfileID {
		return fmt.Errorf("%s reply waits belong to an owned project chat", sourceLabel)
	}
	owner, err := c.s.projectBuilderOwner(ctx, job.UserID, crewProfileID, job.ProjectID)
	if err != nil || owner != job.UserID {
		return fmt.Errorf("only the project owner can wait for %s replies in their chat", sourceLabel)
	}
	return nil
}

func (c *conditionService) prepareReplyWait(ctx context.Context, job productScheduleJob, cfg *conditiontrigger.Config, prior *conditiontrigger.Config) error {
	cfg.NormalizeReplyWait()
	w := cfg.ReplyWait
	if w == nil {
		return errors.New("reply_wait configuration is required")
	}
	sourceLabel := replyWaitSourceDisplay(w.Source)
	if err := c.authorizeReplyWait(ctx, job, sourceLabel); err != nil {
		return err
	}
	if !conditiontrigger.ValidReplyWaitSource(w.Source) {
		return fmt.Errorf("%s reply waits are not enabled", sourceLabel)
	}
	cfg.Script, cfg.SHA256, cfg.Once, cfg.CheckMode, cfg.Secrets = "", "", false, "", nil
	cfg.Target.Kind = "agent"
	w.ConnectionID = strings.TrimSpace(w.ConnectionID)
	w.TargetID = strings.TrimSpace(w.TargetID)
	w.ThreadID = strings.TrimSpace(w.ThreadID)
	w.SentID = strings.TrimSpace(w.SentID)
	w.SinceTS = strings.TrimSpace(w.SinceTS)
	w.ReplyMode = strings.ToLower(strings.TrimSpace(w.ReplyMode))
	w.CustomRule = strings.TrimSpace(w.CustomRule)
	w.FilterRule = strings.TrimSpace(w.FilterRule)
	if !conditiontrigger.ValidReplyMode(w.ReplyMode) {
		return errors.New("reply_mode must be observe, draft, safe or full")
	}
	if w.ReplyMode != "" {
		w.AutoReply = w.ReplyMode == conditiontrigger.ReplyModeSafe || w.ReplyMode == conditiontrigger.ReplyModeFull
	}
	if w.Source == conditiontrigger.ReplySourceSlack && w.ThreadID == "" && w.SentID != "" {
		w.ThreadID = w.SentID
	}

	prepareSource := func(existing *conditiontrigger.Config) error {
		switch w.Source {
		case conditiontrigger.ReplySourceSlack:
			return c.prepareSlackReplyWait(ctx, job, cfg)
		case conditiontrigger.ReplySourceGitHubIssue:
			return c.prepareGitHubIssueReplyWait(ctx, job, cfg, existing)
		default:
			return fmt.Errorf("%s reply waits are not enabled", sourceLabel)
		}
	}

	now := time.Now()
	if prior != nil {
		if old := prior.EffectiveReplyWait(); old != nil {
			if w.ConnectionID == "" {
				w.ConnectionID = old.ConnectionID
			}
			if w.Source != old.Source || w.TargetID != old.TargetID || w.ThreadID != old.ThreadID || w.SentID != old.SentID || w.ConnectionID != old.ConnectionID || cfg.Target.ChatID != prior.Target.ChatID {
				return fmt.Errorf("start a new wait to watch another %s item or chat", sourceLabel)
			}
			w.ChatKey, w.SessionID, w.Link, w.SinceTS = old.ChatKey, old.SessionID, old.Link, old.SinceTS
			if w.Preview == "" {
				w.Preview = old.Preview
			}
			if w.Label == "" {
				w.Label = old.Label
			}
			if w.Ongoing {
				w.ExpiresAt = 0
			} else if w.ExpiresAt == 0 {
				if old.ExpiresAt > 0 {
					w.ExpiresAt = old.ExpiresAt
				} else {
					w.ExpiresAt = now.Add(replyWaitDefaultLimit).Unix()
				}
			} else if w.ExpiresAt > now.Add(replyWaitMaxLimit).Unix() {
				return fmt.Errorf("a %s reply wait lasts at most 14 days", sourceLabel)
			}
			if err := prepareSource(prior); err != nil {
				return err
			}
			return cfg.Validate()
		}
	}

	if w.Ongoing {
		w.ExpiresAt = 0
	} else {
		if w.ExpiresAt == 0 {
			w.ExpiresAt = now.Add(replyWaitDefaultLimit).Unix()
		}
		if w.ExpiresAt > now.Add(replyWaitMaxLimit).Unix() {
			return fmt.Errorf("a %s reply wait lasts at most 14 days", sourceLabel)
		}
	}
	if w.Source == conditiontrigger.ReplySourceSlack && w.SentID == "" && w.SinceTS == "" {
		w.SinceTS = fmt.Sprintf("%d.%06d", now.Unix(), now.Nanosecond()/1000)
	}
	key, session, err := c.bindNativeWatchChat(ctx, job, cfg.Target.ChatID)
	if err != nil {
		return err
	}
	w.ChatKey, w.SessionID = key, session
	if err := prepareSource(nil); err != nil {
		return err
	}
	return cfg.Validate()
}

// replyWaitShouldStepDownSkip slows ongoing reply waits from 1-minute to 5-minute cron checks
// after 24 hours, avoiding unnecessary API calls while keeping manual checks immediate (#5963).
func replyWaitShouldStepDownSkip(job productScheduleJob, source string, now time.Time) bool {
	if source != "cron" || job.Schedule.Condition == nil {
		return false
	}
	w := job.Schedule.Condition.EffectiveReplyWait()
	if w == nil || !w.Ongoing {
		return false
	}
	createdAt, err := time.Parse(time.RFC3339, strings.TrimSpace(job.Schedule.CreatedAt))
	if err != nil || now.Sub(createdAt) < replyWaitOngoingStepDownAfter {
		return false
	}
	logOnChange("reply_wait_cadence:"+job.Schedule.ID, "[REPLY_WAIT] source=%s event=cadence_stepdown watch=%s project=%s interval=5m age_hours=%d", w.Source, job.Schedule.ID, job.ProjectID, int(now.Sub(createdAt)/time.Hour))
	lastRun, err := time.Parse(time.RFC3339, strings.TrimSpace(job.State.LastRunAt))
	if err != nil {
		return false
	}
	return now.Sub(lastRun) < replyWaitOngoingStepDownEvery-15*time.Second
}

func (c *conditionService) runReplyWait(ctx context.Context, job productScheduleJob, cfg conditiontrigger.Config, raw json.RawMessage) ([]byte, error) {
	cfg.NormalizeReplyWait()
	w := cfg.ReplyWait
	if w == nil {
		return nil, errors.New("reply_wait configuration is missing")
	}
	sourceLabel := replyWaitSourceDisplay(w.Source)
	if err := c.authorizeReplyWait(ctx, job, sourceLabel); err != nil {
		return nil, err
	}
	switch w.Source {
	case conditiontrigger.ReplySourceSlack:
		return c.runSlackReplyWait(ctx, job, cfg, raw)
	case conditiontrigger.ReplySourceGitHubIssue:
		return c.runGitHubIssueReplyWait(ctx, job, cfg, raw)
	default:
		log.Printf("[REPLY_WAIT] source=%s event=error watch=%s project=%s reason=adapter_unavailable", w.Source, job.Schedule.ID, job.ProjectID)
		return nil, fmt.Errorf("%s reply waits are not enabled", sourceLabel)
	}
}
