package server

import (
	"log"
	"path"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
)

// replyNewCheckout is a checkout (worktree or clone) a reply made, as its card
// names it: "New worktree in review-loop-check maker-label-test from main"
// (#5428). It is saved on the reply's card event, so the card needs no read.
type replyNewCheckout struct {
	Root       string `json:"root"`
	Name       string `json:"name"`
	Repository string `json:"repository,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Worktree   bool   `json:"worktree,omitempty"`
	Base       string `json:"base,omitempty"`
}

// replyNewCheckouts keeps the checkouts this reply made that the chat may see.
// A checkout another chat made while this reply ran is in this reply's record
// too, so when another chat's turn overlapped, only checkouts whose folder name
// this turn's tool_call_start arguments mention are kept ("git worktree add .../maker-label-test");
// tool_call_end stdout is excluded so "git worktree list" never claims other chats' worktrees (#5785).
func (api *StreamingAPI) replyNewCheckouts(snapshot *crewTurnSnapshot, record filesnapshots.Record, end int64, allow func(string) bool) []replyNewCheckout {
	if len(record.MadeRepos) == 0 {
		return nil
	}
	overlaps := -1 // unknown: decide by name
	if times, err := snapshot.store.TurnTimes(); err == nil {
		overlaps = replyTurnOverlaps(times, record.ID)
	}
	var texts []string
	if overlaps != 0 && api.eventStore != nil {
		texts = api.replyTurnToolStartTexts(snapshot.sessionID, snapshot.startSequence, end)
	}
	out := []replyNewCheckout{}
	hidden, unnamed := 0, 0
	for _, made := range record.MadeRepos {
		if made.Root == "" || !allow(made.Root) {
			hidden++
			continue
		}
		if overlaps != 0 && !toolTextsName(texts, path.Base(made.Root)) {
			unnamed++
			continue
		}
		out = append(out, replyNewCheckout{Root: made.Root, Name: made.Name, Repository: made.Repository, Branch: made.Branch, Worktree: made.Worktree, Base: made.Base})
	}
	log.Printf("[FILE_SNAPSHOT] phase=new_checkouts session=%s execution=%s snapshot=%s made=%d mine=%d overlaps=%d hidden=%d not_named=%d tool_calls=%d",
		snapshot.sessionID, snapshot.executionID, record.ID, len(record.MadeRepos), len(out), overlaps, hidden, unnamed, len(texts))
	return out
}

// replyTurnOverlaps counts the other saved turns that ran while this one did,
// by the same rule as the card's file attribution (decideReplyFilesIn).
func replyTurnOverlaps(times []filesnapshots.TurnTime, id string) int {
	var r *filesnapshots.TurnTime
	for i := range times {
		if times[i].ID == id {
			r = &times[i]
		}
	}
	if r == nil {
		return -1
	}
	end := replyTurnEnd(*r)
	n := 0
	for _, o := range times {
		if o.ID == id || (o.Status != "complete" && o.Status != "partial" && o.Status != "capturing") {
			continue
		}
		if o.Status == "capturing" && o.StartedAt.Before(replyServerStarted) {
			continue
		}
		if o.StartedAt.Before(end) && r.StartedAt.Before(replyTurnEnd(o)) {
			n++
		}
	}
	return n
}

// toolTextsName reports whether a tool call's text names the folder.
func toolTextsName(texts []string, name string) bool {
	name = strings.ToLower(name)
	if name == "" || name == "." || name == "/" {
		return false
	}
	for _, text := range texts {
		if strings.Contains(text, name) {
			return true
		}
	}
	return false
}

// replyTurnEnd is when a turn finished, or now while it runs.
func replyTurnEnd(t filesnapshots.TurnTime) time.Time {
	if t.CompletedAt != nil {
		return *t.CompletedAt
	}
	return time.Now()
}
