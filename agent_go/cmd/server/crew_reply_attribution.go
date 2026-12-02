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
// changes, and deciding a whole chat reads each overlapping turn once.
var replyChangedPaths sync.Map // store root + "\x00" + id -> map[string]bool

func changedPaths(ctx context.Context, store filesnapshots.Store, r filesnapshots.Record, allow func(string) bool) (map[string]bool, error) {
	key := store.Root + "\x00" + r.ID
	if cached, ok := replyChangedPaths.Load(key); ok {
		return cached.(map[string]bool), nil
	}
	comparison, err := store.Compare(ctx, r.ID, "", allow)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, change := range comparison.Changes {
		out[change.Path] = true
	}
	replyChangedPaths.Store(key, out)
	return out, nil
}

// decideReplyFiles splits a saved reply's files into this chat's and the
// shared ones. own are this chat's saved replies (never counted as overlap);
// edited are the files this turn's edit tools wrote.
func decideReplyFiles(ctx context.Context, store filesnapshots.Store, id string, own map[string]bool, allow func(string) bool, edited []string) (replyAttribution, error) {
	records, err := store.List()
	if err != nil {
		return replyAttribution{}, err
	}
	return decideReplyFilesIn(ctx, store, records, id, own, allow, edited)
}

func decideReplyFilesIn(ctx context.Context, store filesnapshots.Store, records []filesnapshots.Record, id string, own map[string]bool, allow func(string) bool, edited []string) (replyAttribution, error) {
	var r *filesnapshots.Record
	for i := range records {
		if records[i].ID == id {
			r = &records[i]
		}
	}
	if r == nil {
		return replyAttribution{}, errSnapshotMissing
	}
	mine, err := changedPaths(ctx, store, *r, allow)
	if err != nil {
		return replyAttribution{}, err
	}
	out := replyAttribution{Mine: []string{}, Others: []string{}, Rule: replyAttributionRule, Edited: edited}
	end := time.Now()
	if r.CompletedAt != nil {
		end = *r.CompletedAt
	}
	shared := map[string]bool{}
	allShared := false
	for _, o := range records {
		if o.ID == id || own[o.ID] || (o.Status != "complete" && o.Status != "partial" && o.Status != "capturing") {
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
		theirs, err := changedPaths(ctx, store, o, allow)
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
			out.OthersCount++
			if len(out.Others) < replyAttributionMaxPaths {
				out.Others = append(out.Others, p)
			}
			continue
		}
		if len(out.Mine) < replyAttributionMaxPaths {
			out.Mine = append(out.Mine, p)
		}
	}
	return out, nil
}

// replyDecisions caches settled read-time decisions (no running overlap).
var replyDecisions sync.Map // store root + "\x00" + id -> replyAttribution

// replyFileDecisions returns each given reply's files, deciding again any
// reply saved without the overlap rule or while an overlapping turn ran.
func (h chatFileReview) replyFileDecisions(ctx context.Context, store filesnapshots.Store, ids []string, allow func(string) bool) map[string]replyAttribution {
	own := map[string]bool{}
	for _, ref := range h.Replies {
		own[ref.ID] = true
	}
	out := map[string]replyAttribution{}
	decided, saved, failed := 0, 0, 0
	var records []filesnapshots.Record
	listed := false
	for _, id := range ids {
		var data struct {
			Attribution *replyAttribution `json:"attribution"`
		}
		if raw, ok := h.replyData[id]; ok {
			_ = json.Unmarshal(raw, &data)
		}
		if a := data.Attribution; a != nil && a.Rule == replyAttributionRule && !a.Pending {
			out[id] = *a
			saved++
			continue
		}
		key := store.Root + "\x00" + id
		if cached, ok := replyDecisions.Load(key); ok {
			out[id] = cached.(replyAttribution)
			continue
		}
		var edited []string
		if data.Attribution != nil {
			edited = data.Attribution.Edited
		}
		if !listed {
			listed = true
			records, _ = store.List()
		}
		a, err := decideReplyFilesIn(ctx, store, records, id, own, allow, edited)
		if err != nil {
			// Undecided: Revert leaves this reply's files alone (see replyWriteGuard).
			out[id] = replyAttribution{Rule: replyAttributionUnknown}
			failed++
			continue
		}
		decided++
		out[id] = a
		if !a.Pending {
			replyDecisions.Store(key, a)
		}
	}
	if decided > 0 || failed > 0 {
		log.Printf("[FILE_SNAPSHOT] phase=attribution_read replies=%d saved=%d decided=%d failed=%d", len(ids), saved, decided, failed)
	}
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
