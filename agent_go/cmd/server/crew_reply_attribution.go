package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// replyAttributionRule versions saved decisions; a new rule decides them again
// ("overlap-restart": a turn cut off by a restart shares its window, #5466).
const replyAttributionRule = "overlap-restart"

// replyAttributionUnknown marks a reply that could not be decided on read.
const replyAttributionUnknown = "unknown"

var errSnapshotMissing = errors.New("saved reply is unavailable")

// Edit tools of the coding apps whose arguments name the exact file written.
var replyEditTools = map[string]bool{
	"edit": true, "write": true, "multiedit": true, "notebookedit": true,
	"apply_patch": true, "write_file": true, "edit_file": true, "create_file": true,
	"write_to_file": true, "replace_file_content": true, "multi_replace_file_content": true,
	"search_replace": true, "str_replace_editor": true, "str_replace_based_edit_tool": true,
}

// Argument keys that identify a write/edit payload when an ACP adapter reports
// a title like "File <path>" for both read and write tool calls (#5821).
var replyEditArgKeys = map[string]bool{
	"content": true, "replacement": true, "edits": true, "target": true,
	"new_string": true, "new_str": true, "old_string": true, "old_str": true,
	"patch": true, "diff": true, "overwrite": true, "append": true,
	"replacement_content": true, "replacement_chunks": true, "code_content": true,
}

var replyPatchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update|Delete) File: (.+)$|^\*\*\* Move to: (.+)$`)

func hasReplyEditArg(lowerFields map[string]any) bool {
	for k := range lowerFields {
		if replyEditArgKeys[k] {
			return true
		}
	}
	return false
}

// acpTitledFilePath returns the trailing path from an ACP tool title such as
// "File app/main.go", "Edit app/main.go", or "Write app/main.go".
func acpTitledFilePath(tool string) (string, bool) {
	trimmed := strings.TrimSpace(tool)
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"file ", "edit ", "write "} {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(trimmed[len(prefix):]), true
		}
	}
	if lower == "file" {
		return "", true
	}
	return "", false
}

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
	var fields map[string]any
	var lowerFields map[string]any
	if json.Unmarshal([]byte(args), &fields) == nil && len(fields) > 0 {
		lowerFields = make(map[string]any, len(fields))
		for k, v := range fields {
			lowerFields[strings.ToLower(k)] = v
		}
	}
	titlePath, isACPTitled := acpTitledFilePath(tool)
	if !replyEditTools[strings.ToLower(strings.TrimSpace(tool))] {
		if !isACPTitled || !hasReplyEditArg(lowerFields) {
			return nil
		}
	}
	var out []string
	seen := map[string]bool{}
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
		clean := filepath.ToSlash(filepath.Clean(rel))
		if clean == "." || strings.HasPrefix(clean, "..") || seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}
	text := args
	sawArgPath := false
	if len(lowerFields) > 0 {
		for _, key := range []string{"file_path", "filepath", "path", "target_file", "targetfile", "notebook_path"} {
			if value, ok := lowerFields[key].(string); ok && strings.TrimSpace(value) != "" {
				sawArgPath = true
				add(value)
			}
		}
		for _, key := range []string{"patch", "input"} {
			if value, ok := lowerFields[key].(string); ok {
				text += "\n" + value
			}
		}
	}
	for _, m := range replyPatchFile.FindAllStringSubmatch(text, -1) {
		add(m[1] + m[2])
	}
	if !sawArgPath && len(out) == 0 && titlePath != "" {
		add(titlePath)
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
	if diskPaths, ok := loadPersistedChangedPaths(store, id); ok {
		replyChangedPaths.Store(key, diskPaths)
		return diskPaths, false, nil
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
		recordPersistedChangedPaths(store, id, out)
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
			// Cut off by a restart: it ran until the restart at most, and
			// what it wrote is unknown, so a reply it overlapped claims none
			// of the shared window (a reply decided again after a restart
			// took another chat's worktree files, 3 Dec). It is not pending:
			// it never finishes, and later replies do not overlap it.
			out.stale++
			if o.StartedAt.Before(end) && r.StartedAt.Before(replyServerStarted) {
				out.Overlaps++
				allShared = true
			}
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

const replyAttributionDiskCacheFile = "reply_attribution_cache.json"

// replyAttributionDiskMaxItems caps persisted decisions and changed-path sets
// per project. Overridable in tests; inserts at cap evict the oldest key so
// recent replies stay persisted instead of being silently dropped (#7604).
var replyAttributionDiskMaxItems = 1000

type replyAttributionDiskFile struct {
	Rule              string                      `json:"rule"`
	Decisions         map[string]replyAttribution `json:"decisions,omitempty"`
	DecisionOrder     []string                    `json:"decision_order,omitempty"`
	ChangedPaths      map[string][]string         `json:"changed_paths,omitempty"`
	ChangedPathsOrder []string                    `json:"changed_paths_order,omitempty"`
}

type replyAttributionStoreCache struct {
	mu      sync.Mutex
	loaded  bool
	dirty   bool
	evicted int
	data    replyAttributionDiskFile
}

var replyAttributionDiskStores sync.Map // filepath -> *replyAttributionStoreCache

func replyAttributionCacheFor(store filesnapshots.Store) (string, *replyAttributionStoreCache) {
	priv := strings.TrimSpace(store.Private)
	if priv == "" {
		return "", nil
	}
	cachePath := filepath.Join(priv, replyAttributionDiskCacheFile)
	val, _ := replyAttributionDiskStores.LoadOrStore(cachePath, &replyAttributionStoreCache{})
	cache := val.(*replyAttributionStoreCache)
	cache.mu.Lock()
	if !cache.loaded {
		cache.loaded = true
		cache.data = replyAttributionDiskFile{
			Rule:         replyAttributionRule,
			Decisions:    map[string]replyAttribution{},
			ChangedPaths: map[string][]string{},
		}
		if raw, err := os.ReadFile(cachePath); err == nil {
			var parsed replyAttributionDiskFile
			if json.Unmarshal(raw, &parsed) == nil && parsed.Rule == replyAttributionRule {
				if parsed.Decisions == nil {
					parsed.Decisions = map[string]replyAttribution{}
				}
				if parsed.ChangedPaths == nil {
					parsed.ChangedPaths = map[string][]string{}
				}
				parsed.DecisionOrder = reconcileDiskOrder(parsed.DecisionOrder, parsed.Decisions)
				parsed.ChangedPathsOrder = reconcileDiskOrder(parsed.ChangedPathsOrder, parsed.ChangedPaths)
				cache.data = parsed
			}
		}
	}
	cache.mu.Unlock()
	return cachePath, cache
}

func reconcileDiskOrder[V any](order []string, m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(m))
	out := make([]string, 0, len(m))
	for _, k := range order {
		if _, ok := m[k]; ok && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	if len(out) < len(m) {
		missing := make([]string, 0, len(m)-len(out))
		for k := range m {
			if !seen[k] {
				missing = append(missing, k)
			}
		}
		sort.Strings(missing)
		out = append(out, missing...)
	}
	return out
}

func touchDiskOrder(order *[]string, id string) {
	s := *order
	for i, existing := range s {
		if existing == id {
			if i == len(s)-1 {
				return
			}
			copy(s[i:], s[i+1:])
			s[len(s)-1] = id
			*order = s
			return
		}
	}
	*order = append(s, id)
}

func evictOldestDiskEntries[V any](m map[string]V, order *[]string, maxItems int) int {
	if maxItems <= 0 {
		return 0
	}
	evicted := 0
	s := *order
	for len(m) >= maxItems && len(s) > 0 {
		oldest := s[0]
		s = s[1:]
		if _, ok := m[oldest]; ok {
			delete(m, oldest)
			evicted++
		}
	}
	*order = s
	return evicted
}

func sameSortedPaths(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	sa := append([]string(nil), a...)
	sb := append([]string(nil), b...)
	sort.Strings(sa)
	sort.Strings(sb)
	return slices.Equal(sa, sb)
}

func loadPersistedChangedPaths(store filesnapshots.Store, id string) (map[string]bool, bool) {
	_, cache := replyAttributionCacheFor(store)
	if cache == nil {
		return nil, false
	}
	cache.mu.Lock()
	paths, ok := cache.data.ChangedPaths[id]
	cache.mu.Unlock()
	if !ok {
		return nil, false
	}
	out := make(map[string]bool, len(paths))
	for _, p := range paths {
		out[p] = true
	}
	return out, true
}

func recordPersistedChangedPaths(store filesnapshots.Store, id string, paths map[string]bool) {
	_, cache := replyAttributionCacheFor(store)
	if cache == nil {
		return
	}
	list := make([]string, 0, len(paths))
	for p := range paths {
		list = append(list, p)
	}
	sort.Strings(list)
	cache.mu.Lock()
	if _, exists := cache.data.ChangedPaths[id]; !exists && len(cache.data.ChangedPaths) >= replyAttributionDiskMaxItems {
		cache.evicted += evictOldestDiskEntries(cache.data.ChangedPaths, &cache.data.ChangedPathsOrder, replyAttributionDiskMaxItems)
	}
	cache.data.ChangedPaths[id] = list
	touchDiskOrder(&cache.data.ChangedPathsOrder, id)
	cache.dirty = true
	cache.mu.Unlock()
}

func loadPersistedReplyDecision(store filesnapshots.Store, id string, edited []string) (replyAttribution, bool) {
	_, cache := replyAttributionCacheFor(store)
	if cache == nil {
		return replyAttribution{}, false
	}
	cache.mu.Lock()
	a, ok := cache.data.Decisions[id]
	cache.mu.Unlock()
	if !ok || a.Pending || a.Rule != replyAttributionRule || !sameSortedPaths(a.Edited, edited) {
		return replyAttribution{}, false
	}
	return a, true
}

func recordPersistedReplyDecision(store filesnapshots.Store, id string, a replyAttribution) {
	if a.Pending || a.Rule != replyAttributionRule {
		return
	}
	_, cache := replyAttributionCacheFor(store)
	if cache == nil {
		return
	}
	stored := replyAttribution{
		Mine:        append([]string(nil), a.Mine...),
		Others:      append([]string(nil), a.Others...),
		OthersCount: a.OthersCount,
		Rule:        a.Rule,
		Overlaps:    a.Overlaps,
		Edited:      append([]string(nil), a.Edited...),
	}
	cache.mu.Lock()
	if _, exists := cache.data.Decisions[id]; !exists && len(cache.data.Decisions) >= replyAttributionDiskMaxItems {
		cache.evicted += evictOldestDiskEntries(cache.data.Decisions, &cache.data.DecisionOrder, replyAttributionDiskMaxItems)
	}
	cache.data.Decisions[id] = stored
	touchDiskOrder(&cache.data.DecisionOrder, id)
	cache.dirty = true
	cache.mu.Unlock()
}

func flushPersistedReplyAttributionCache(store filesnapshots.Store) int {
	cachePath, cache := replyAttributionCacheFor(store)
	if cache == nil {
		return 0
	}
	cache.mu.Lock()
	evicted := cache.evicted
	cache.evicted = 0
	if !cache.dirty {
		cache.mu.Unlock()
		return evicted
	}
	raw, err := json.Marshal(cache.data)
	cache.dirty = false
	cache.mu.Unlock()
	if err != nil {
		return evicted
	}
	dir := filepath.Dir(cachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return evicted
	}
	tmp, err := os.CreateTemp(dir, ".reply-attribution-*.tmp")
	if err != nil {
		return evicted
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return evicted
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return evicted
	}
	if err := os.Rename(tmpName, cachePath); err != nil {
		_ = os.Remove(tmpName)
	}
	return evicted
}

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

var (
	replyDecisionFlight singleflight.Group
	turnTimesFlight     singleflight.Group
)

// decideReplies decides each reply not settled yet, caching the settled ones.
func decideReplies(ctx context.Context, store filesnapshots.Store, ids []string, own map[string]bool, saved map[string]replyAttribution) map[string]replyAttribution {
	started := time.Now()
	out := map[string]replyAttribution{}
	cached, decided, failed, pending, compares, stale, shared := 0, 0, 0, 0, 0, 0, 0
	failedReason := ""
	var toCompute []string
	for _, id := range ids {
		key := store.Root + "\x00" + id
		if a, ok := replyDecisions.Load(key); ok {
			out[id] = a.(replyAttribution)
			cached++
			continue
		}
		if a, ok := loadPersistedReplyDecision(store, id, saved[id].Edited); ok {
			replyDecisions.Store(key, a)
			out[id] = a
			cached++
			continue
		}
		toCompute = append(toCompute, id)
	}
	evicted := 0
	if len(toCompute) > 0 {
		timesVal, listErr, _ := turnTimesFlight.Do(store.Root, func() (any, error) {
			return store.TurnTimes()
		})
		var times []filesnapshots.TurnTime
		if listErr == nil && timesVal != nil {
			times = timesVal.([]filesnapshots.TurnTime)
		}
		type computedResult struct {
			id     string
			a      replyAttribution
			err    error
			shared bool
		}
		runOne := func(replyID string) computedResult {
			if listErr != nil {
				return computedResult{id: replyID, err: listErr}
			}
			sfKey := store.Root + "\x00" + replyID
			val, err, wasShared := replyDecisionFlight.Do(sfKey, func() (any, error) {
				// Use WithoutCancel so a single caller aborting does not poison
				// concurrent waiters sharing this in-flight attribution read (#6317).
				return decideReplyFilesIn(context.WithoutCancel(ctx), store, times, replyID, own, saved[replyID].Edited)
			})
			if err != nil {
				return computedResult{id: replyID, err: err, shared: wasShared}
			}
			return computedResult{id: replyID, a: val.(replyAttribution), shared: wasShared}
		}
		results := make([]computedResult, len(toCompute))
		if listErr != nil || len(toCompute) == 1 {
			for i, id := range toCompute {
				results[i] = runOne(id)
			}
		} else {
			workers := cap(replyCompares.slots)
			if workers < 2 {
				workers = 2
			}
			sem := make(chan struct{}, workers)
			var wg sync.WaitGroup
			for i, id := range toCompute {
				wg.Add(1)
				go func(idx int, replyID string) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					results[idx] = runOne(replyID)
				}(i, id)
			}
			wg.Wait()
		}
		for _, res := range results {
			if res.shared {
				shared++
			}
			if res.err != nil {
				// Undecided: Revert leaves this reply's files alone (see replyWriteGuard).
				out[res.id] = replyAttribution{Rule: replyAttributionUnknown}
				failed++
				if failedReason == "" {
					failedReason = res.err.Error()
				}
				continue
			}
			decided++
			compares += res.a.compares
			stale = max(stale, res.a.stale)
			out[res.id] = res.a
			if res.a.Pending {
				pending++
			} else {
				replyDecisions.Store(store.Root+"\x00"+res.id, res.a)
				recordPersistedReplyDecision(store, res.id, res.a)
			}
		}
		evicted = flushPersistedReplyAttributionCache(store)
	}
	log.Printf("[FILE_SNAPSHOT] phase=attribution_read replies=%d cached=%d decided=%d shared=%d pending=%d failed=%d failed_reason=%q git_compares=%d stale_capturing=%d evicted=%d elapsed_ms=%d", len(ids), cached, decided, shared, pending, failed, failedReason, compares, stale, evicted, time.Since(started).Milliseconds())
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
