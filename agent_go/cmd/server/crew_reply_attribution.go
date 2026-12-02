package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
)

// A reply's file card compares the project before and after the turn, so edits
// other chats make in that window land on it too (owner, 2 Dec). Which files
// are this chat's is decided from the saved turns themselves (owner, 2 Dec:
// "we have fsevents and we see what files changed"), not by guessing from
// command text:
//
//   - When no other chat's turn ran at the same time, every file the turn
//     changed is this chat's.
//   - When another chat's turn overlapped, a file that turn also changed is
//     shared: it counts as this chat's only when this turn's own edit tool
//     (Edit, Write, apply_patch...) wrote it. Other shared files are kept
//     aside as "others": shown, never counted, committed or reverted as this
//     chat's.
//   - While an overlapping turn is still running its files are unknown, so
//     every file not written by an edit tool is shared for now (pending) and
//     decided again on the next read once that turn has finished.

const replyAttributionMaxPaths = 500

type replyAttribution struct {
	Mine        []string `json:"mine"`
	Others      []string `json:"others"`
	OthersCount int      `json:"others_count"`
	// Rule names how it was decided; older saved cards have none and are
	// decided again on read.
	Rule string `json:"rule,omitempty"`
	// Pending: an overlapping turn was still running.
	Pending bool `json:"pending,omitempty"`
	// Overlaps counts the other chats' turns that ran at the same time.
	Overlaps int `json:"overlaps,omitempty"`
	// Edited is what this turn's edit tools wrote, kept for a later decision.
	Edited []string `json:"edited,omitempty"`

	// Not saved: git comparisons run and cut-off turns skipped, for the log.
	compares, stale int
}

const replyAttributionRule = "overlap"

// replyAttributionUnknown marks a reply that could not be decided on read.
const replyAttributionUnknown = "unknown"

var errSnapshotMissing = errors.New("saved reply is unavailable")

// Edit tools of the coding apps whose arguments name the exact file written.
var replyEditTools = map[string]bool{
	"edit": true, "write": true, "multiedit": true, "notebookedit": true,
	"apply_patch": true, "write_file": true, "edit_file": true, "create_file": true,
	"str_replace_editor": true, "str_replace_based_edit_tool": true,
}

var replyPatchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update|Delete) File: (.+)$|^\*\*\* Move to: (.+)$`)

// turnEditedPaths lists the store-relative files this turn's edit tools wrote.
func (api *StreamingAPI) turnEditedPaths(sessionID string, start, end int64, storeRoot string) []string {
	if api.eventStore == nil {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, event := range api.eventStore.LastEventsRaw(sessionID, replyPRTurnEvents) {
		if event.Sequence <= start || event.Sequence > end || event.Type != "tool_call_start" || event.Data == nil {
			continue
		}
		raw, err := json.Marshal(event.Data)
		if err != nil {
			continue
		}
		var call struct {
			Data struct {
				ToolName   string `json:"tool_name"`
				ToolParams struct {
					Arguments string `json:"arguments"`
				} `json:"tool_params"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &call) != nil {
			continue
		}
		for _, p := range editedPaths(call.Data.ToolName, call.Data.ToolParams.Arguments, storeRoot) {
			if !seen[p] && len(out) < replyAttributionMaxPaths {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// editedPaths is the files one edit-tool call names exactly (its file path
// argument, or the files of an apply_patch), relative to the store root.
func editedPaths(tool, args, storeRoot string) []string {
	if !replyEditTools[strings.ToLower(tool)] {
		return nil
	}
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		rel := raw
		if filepath.IsAbs(raw) {
			r, err := filepath.Rel(storeRoot, raw)
			if err != nil || r == "." || strings.HasPrefix(r, "..") {
				return
			}
			rel = r
		}
		out = append(out, filepath.ToSlash(filepath.Clean(rel)))
	}
	text := args
	var fields map[string]any
	if json.Unmarshal([]byte(args), &fields) == nil {
		for _, key := range []string{"file_path", "path", "notebook_path"} {
			if value, ok := fields[key].(string); ok {
				add(value)
			}
		}
		for _, key := range []string{"patch", "input"} {
			if value, ok := fields[key].(string); ok {
				text += "\n" + value
			}
		}
	}
	for _, m := range replyPatchFile.FindAllStringSubmatch(text, -1) {
		add(m[1] + m[2])
	}
	return out
}

// replyChangedPaths caches what a finished turn changed: a saved turn never
// changes, and deciding a whole chat reads each overlapping turn once. Paths
// are unfiltered; each caller applies its own path rule to the result.
var replyChangedPaths sync.Map // store root + "\x00" + id -> map[string]bool

// replyCompares runs those git comparisons two at a time, and the same one
// asked twice at once shares one run: a chat's first Whole chat open after a
// restart ran about 300 at once and nearly hung a laptop low on memory (2 Dec).
var replyCompares = struct {
	slots chan struct{}
	group singleflight.Group
}{slots: make(chan struct{}, 2)}

func replyAllowAll(string) bool { return true }

// changedPaths is what one saved turn changed; fresh reports a git run.
func changedPaths(ctx context.Context, store filesnapshots.Store, id string) (map[string]bool, bool, error) {
	key := store.Root + "\x00" + id
	if cached, ok := replyChangedPaths.Load(key); ok {
		return cached.(map[string]bool), false, nil
	}
	value, err, _ := replyCompares.group.Do(key, func() (any, error) {
		if cached, ok := replyChangedPaths.Load(key); ok {
			return cached, nil
		}
		select {
		case replyCompares.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		defer func() { <-replyCompares.slots }()
		comparison, err := store.Compare(ctx, id, "", replyAllowAll)
		if err != nil {
			return nil, err
		}
		out := map[string]bool{}
		for _, change := range comparison.Changes {
			out[change.Path] = true
		}
		replyChangedPaths.Store(key, out)
		return out, nil
	})
	if err != nil {
		return nil, false, err
	}
	return value.(map[string]bool), true, nil
}

// replyServerStarted: a turn still saved as capturing that started before
// this server can never finish (the restart cut it off). It does not count as
// running, or every reply it overlaps would stay pending and be decided again
// on each read (5 such turns kept 21 replies of one chat pending, 2 Dec).
var replyServerStarted = time.Now()

// decideReplyFiles splits a saved reply's files into this chat's and the
// shared ones. own are this chat's saved replies (never counted as overlap);
// edited are the files this turn's edit tools wrote; allow is the caller's
// path rule.
func decideReplyFiles(ctx context.Context, store filesnapshots.Store, id string, own map[string]bool, allow func(string) bool, edited []string) (replyAttribution, error) {
	times, err := store.TurnTimes()
	if err != nil {
		return replyAttribution{}, err
	}
	a, err := decideReplyFilesIn(ctx, store, times, id, own, edited)
	return a.within(allow), err
}

func decideReplyFilesIn(ctx context.Context, store filesnapshots.Store, times []filesnapshots.TurnTime, id string, own map[string]bool, edited []string) (replyAttribution, error) {
	var r *filesnapshots.TurnTime
	for i := range times {
		if times[i].ID == id {
			r = &times[i]
		}
	}
	if r == nil {
		return replyAttribution{}, errSnapshotMissing
	}
	mine, fresh, err := changedPaths(ctx, store, id)
	if err != nil {
		return replyAttribution{}, err
	}
	out := replyAttribution{Mine: []string{}, Others: []string{}, Rule: replyAttributionRule, Edited: edited}
	if fresh {
		out.compares++
	}
	end := time.Now()
	if r.CompletedAt != nil {
		end = *r.CompletedAt
	}
	shared := map[string]bool{}
	allShared := false
	for _, o := range times {
		if o.ID == id || own[o.ID] || (o.Status != "complete" && o.Status != "partial" && o.Status != "capturing") {
			continue
		}
		if o.Status == "capturing" && o.StartedAt.Before(replyServerStarted) {
			out.stale++
			continue
		}
		oEnd := time.Now()
		if o.CompletedAt != nil {
			oEnd = *o.CompletedAt
		}
		if !o.StartedAt.Before(end) || !r.StartedAt.Before(oEnd) {
			continue
		}
		out.Overlaps++
		if o.Status == "capturing" {
			out.Pending, allShared = true, true
			continue
		}
		theirs, fresh, err := changedPaths(ctx, store, o.ID)
		if fresh {
			out.compares++
		}
		if err != nil {
			// Unknown is shared: never claim a file another turn may have written.
			out.Pending, allShared = true, true
			continue
		}
		for p := range theirs {
			if mine[p] {
				shared[p] = true
			}
		}
	}
	wrote := map[string]bool{}
	for _, p := range edited {
		wrote[p] = true
	}
	paths := make([]string, 0, len(mine))
	for p := range mine {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if (allShared || shared[p]) && !wrote[p] {
			out.Others = append(out.Others, p)
			continue
		}
		out.Mine = append(out.Mine, p)
	}
	return out, nil
}

// within keeps only the paths the caller may read, capped for saving.
func (a replyAttribution) within(allow func(string) bool) replyAttribution {
	if a.Rule != replyAttributionRule {
		return a
	}
	keep := func(list []string) ([]string, int) {
		out, count := []string{}, 0
		for _, p := range list {
			if allow(p) {
				count++
				if len(out) < replyAttributionMaxPaths {
					out = append(out, p)
				}
			}
		}
		return out, count
	}
	a.Mine, _ = keep(a.Mine)
	a.Others, a.OthersCount = keep(a.Others)
	return a
}

// replyDecisions caches settled read-time decisions (no running overlap),
// unfiltered; each read applies its caller's path rule.
var replyDecisions sync.Map // store root + "\x00" + id -> replyAttribution

// replyFileDecisions returns each given reply's files, deciding again any
// reply saved without the overlap rule or while an overlapping turn ran.
// Requests for the same replies at once share one decision.
func (h chatFileReview) replyFileDecisions(ctx context.Context, store filesnapshots.Store, ids []string, allow func(string) bool) map[string]replyAttribution {
	own := map[string]bool{}
	for _, ref := range h.Replies {
		own[ref.ID] = true
	}
	saved := map[string]replyAttribution{}
	var undecided []string
	for _, id := range ids {
		var data struct {
			Attribution *replyAttribution `json:"attribution"`
		}
		if raw, ok := h.replyData[id]; ok {
			_ = json.Unmarshal(raw, &data)
		}
		if a := data.Attribution; a != nil && a.Rule == replyAttributionRule && !a.Pending {
			saved[id] = *a
			continue
		}
		if data.Attribution != nil {
			saved[id] = replyAttribution{Edited: data.Attribution.Edited}
		}
		undecided = append(undecided, id)
	}
	decided := map[string]replyAttribution{}
	if len(undecided) > 0 {
		key := store.Root + "\x00" + strings.Join(undecided, ",")
		value, _, _ := replyCompares.group.Do("decide\x00"+key, func() (any, error) {
			// Shared by every read waiting on it, so one screen moving on (its
			// request cancelled) must not fail the others or throw the work
			// away: 20 replies failed that way and the next read redid all
			// their Git comparisons (2 Dec).
			work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			defer cancel()
			return decideReplies(work, store, undecided, own, saved), nil
		})
		decided = value.(map[string]replyAttribution)
	}
	out := map[string]replyAttribution{}
	for _, id := range ids {
		if a, ok := decided[id]; ok {
			out[id] = a.within(allow)
		} else {
			out[id] = saved[id].within(allow)
		}
	}
	return out
}

// decideReplies decides each reply not settled yet, caching the settled ones.
func decideReplies(ctx context.Context, store filesnapshots.Store, ids []string, own map[string]bool, saved map[string]replyAttribution) map[string]replyAttribution {
	started := time.Now()
	out := map[string]replyAttribution{}
	cached, decided, failed, pending, compares, stale := 0, 0, 0, 0, 0, 0
	failedReason := ""
	times, listErr := store.TurnTimes()
	for _, id := range ids {
		key := store.Root + "\x00" + id
		if a, ok := replyDecisions.Load(key); ok {
			out[id] = a.(replyAttribution)
			cached++
			continue
		}
		var a replyAttribution
		err := listErr
		if err == nil {
			a, err = decideReplyFilesIn(ctx, store, times, id, own, saved[id].Edited)
		}
		if err != nil {
			// Undecided: Revert leaves this reply's files alone (see replyWriteGuard).
			out[id] = replyAttribution{Rule: replyAttributionUnknown}
			failed++
			if failedReason == "" {
				failedReason = err.Error()
			}
			continue
		}
		decided++
		compares += a.compares
		stale = max(stale, a.stale)
		out[id] = a
		if a.Pending {
			pending++
		} else {
			replyDecisions.Store(key, a)
		}
	}
	log.Printf("[FILE_SNAPSHOT] phase=attribution_read replies=%d cached=%d decided=%d pending=%d failed=%d failed_reason=%q git_compares=%d stale_capturing=%d elapsed_ms=%d", len(ids), cached, decided, pending, failed, failedReason, compares, stale, time.Since(started).Milliseconds())
	return out
}

// otherChatPaths is what the given replies kept aside as shared: in some
// reply's others and in no reply's mine, so a file this chat wrote in another
// reply of the range still shows.
func otherChatPaths(decisions map[string]replyAttribution) map[string]bool {
	mine, others := map[string]bool{}, map[string]bool{}
	for _, a := range decisions {
		for _, p := range a.Mine {
			mine[p] = true
		}
		for _, p := range a.Others {
			others[p] = true
		}
	}
	for p := range mine {
		delete(others, p)
	}
	return others
}

// replyWriteGuard is what Revert may write for one reply: its own files only,
// and nothing when the reply could not be decided.
func replyWriteGuard(allow func(string) bool, a replyAttribution) func(string) bool {
	if a.Rule == replyAttributionUnknown {
		return func(string) bool { return false }
	}
	return withoutOtherChats(allow, otherChatPaths(map[string]replyAttribution{"": a}))
}

// withoutOtherChats narrows a path filter to this chat's files.
func withoutOtherChats(allow func(string) bool, others map[string]bool) func(string) bool {
	if len(others) == 0 {
		return allow
	}
	return func(p string) bool { return !others[p] && allow(p) }
}

func logReplyAttribution(snapshot *crewTurnSnapshot, id string, attribution replyAttribution, err error) {
	if err != nil {
		log.Printf("[FILE_SNAPSHOT] phase=attribution session=%s execution=%s snapshot=%s applied=false reason=%v", snapshot.sessionID, snapshot.executionID, id, err)
		return
	}
	log.Printf("[FILE_SNAPSHOT] phase=attribution session=%s execution=%s snapshot=%s applied=true rule=%s mine=%d others=%d overlaps=%d pending=%t edited=%d", snapshot.sessionID, snapshot.executionID, id, attribution.Rule, len(attribution.Mine), attribution.OthersCount, attribution.Overlaps, attribution.Pending, len(attribution.Edited))
}
