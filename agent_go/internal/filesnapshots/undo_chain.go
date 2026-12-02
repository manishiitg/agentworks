package filesnapshots

import (
	"context"
	"errors"
	"sort"
	"strings"
)

// A whole chat's Revert (#5364) undoes its replies newest first. Each step is
// the usual safe undo: a file goes back only while it is exactly as that reply
// left it, so once the newest reply's step has put a file back, an older
// reply's step can take it further back to how the chat found it. A file
// changed since (by a person or another chat) stays as it is.

// PlanUndoChain previews undoing the replies (ids newest first) without
// writing. Each file is decided by the newest reply that can act on it.
// readFor and writeFor give each reply its own path guards (a reply leaves out
// files another chat also changed while it ran).
func (s Store) PlanUndoChain(ctx context.Context, ids []string, readFor, writeFor func(string) func(string) bool, checkoutID ...string) (UndoPlan, error) {
	return s.undoChain(ctx, ids, func(id string) (UndoPlan, error) {
		return s.PlanUndo(ctx, id, readFor(id), writeFor(id), checkoutID...)
	})
}

// ApplyUndoChain undoes the replies (ids newest first), one safe step each.
func (s Store) ApplyUndoChain(ctx context.Context, ids []string, readFor, writeFor func(string) func(string) bool, checkoutID ...string) (UndoPlan, error) {
	return s.undoChain(ctx, ids, func(id string) (UndoPlan, error) {
		return s.ApplyUndo(ctx, id, readFor(id), writeFor(id), checkoutID...)
	})
}

func (s Store) undoChain(ctx context.Context, ids []string, step func(string) (UndoPlan, error)) (UndoPlan, error) {
	plans := []UndoPlan{}
	unavailable := 0
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return UndoPlan{}, err
		}
		plan, err := step(id)
		if err != nil {
			unavailable++
			continue
		}
		plans = append(plans, plan)
	}
	if len(plans) == 0 && len(ids) > 0 {
		return UndoPlan{}, errors.New("no saved reply is available")
	}
	out := mergeUndoChain(plans)
	if unavailable > 0 {
		out.Note = strings.TrimSpace(out.Note + " Some earlier replies' saved files are unavailable, so their changes stay.")
	}
	return out, nil
}

// mergeUndoChain folds per-reply plans (newest first) into one: a file is
// restored when any step restores it (with the oldest such step's action),
// else skipped for the newest step's reason.
// "already_restored" lets an older step decide.
func mergeUndoChain(plans []UndoPlan) UndoPlan {
	out := UndoPlan{SnapshotID: "chat", Restore: []UndoItem{}, Skipped: []UndoItem{}}
	restored := map[string]UndoItem{}
	skipped := map[string]UndoItem{}
	already := map[string]UndoItem{}
	notes := []string{}
	for _, plan := range plans {
		if plan.UncapturedChanges > out.UncapturedChanges {
			out.UncapturedChanges = plan.UncapturedChanges
		}
		if plan.Note != "" && !containsString(notes, plan.Note) {
			notes = append(notes, plan.Note)
		}
		for _, item := range plan.Restore {
			// Any step that puts a file back wins: that is what happened on disk.
			delete(skipped, item.Path)
			restored[item.Path] = item
		}
		for _, item := range plan.Skipped {
			if _, done := restored[item.Path]; done {
				continue
			}
			if _, done := skipped[item.Path]; done {
				continue
			}
			if item.Reason == "already_restored" {
				if _, seen := already[item.Path]; !seen {
					already[item.Path] = item
				}
				continue
			}
			skipped[item.Path] = item
		}
	}
	for p, item := range already {
		if _, done := restored[p]; done {
			continue
		}
		if _, done := skipped[p]; !done {
			skipped[p] = item
		}
	}
	for _, item := range restored {
		out.Restore = append(out.Restore, item)
	}
	for _, item := range skipped {
		out.Skipped = append(out.Skipped, item)
	}
	sort.Slice(out.Restore, func(i, j int) bool { return out.Restore[i].Path < out.Restore[j].Path })
	sort.Slice(out.Skipped, func(i, j int) bool { return out.Skipped[i].Path < out.Skipped[j].Path })
	out.Note = strings.Join(notes, " ")
	return out
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
