package server

import (
	"context"
	"encoding/json"
	"log"
	"path"
	"strings"
)

// A reply's file card compares the whole project before and after the turn, so
// edits other chats make in that window land on it too (owner, 2 Dec). A changed
// file is this chat's when one of this turn's tool calls names it: its file name
// together with its folder's name (commands often cd first, so the full path is
// rarely there). Everything else changed in the window is kept aside as
// "others": the card, its file views and Revert leave those out.

const replyAttributionMaxPaths = 500

type replyAttribution struct {
	Mine        []string `json:"mine"`
	Others      []string `json:"others"`
	OthersCount int      `json:"others_count"`
}

// replyTurnToolCoverage returns this turn's tool-call texts and whether they
// cover the whole turn. The read is bounded, so a very long turn may have lost
// its first calls; then nothing can be attributed honestly.
func (api *StreamingAPI) replyTurnToolCoverage(sessionID string, start, end int64) ([]string, bool) {
	events := api.eventStore.LastEventsRaw(sessionID, replyPRTurnEvents)
	covered := start <= 0 && len(events) < replyPRTurnEvents
	for _, event := range events {
		if event.Sequence > 0 && event.Sequence <= start {
			covered = true
			break
		}
	}
	return api.replyTurnToolTexts(sessionID, start, end), covered
}

// namedByTurn reports whether one tool call names this store-relative path.
func namedByTurn(texts []string, file string) bool {
	lower := strings.ToLower(file)
	name := path.Base(lower)
	dir := path.Base(path.Dir(lower))
	for _, text := range texts {
		if strings.Contains(text, lower) {
			return true
		}
		if strings.Contains(text, name) && (dir == "." || dir == "/" || strings.Contains(text, dir)) {
			return true
		}
	}
	return false
}

// attributeReplyFiles splits the reply's changed files into this chat's and
// the others. ok is false when the turn's tool calls cannot decide (none were
// recorded, or the turn outgrew the read), and the card then shows every file.
func (api *StreamingAPI) attributeReplyFiles(ctx context.Context, snapshot *crewTurnSnapshot, allow func(string) bool, id string, end int64) (replyAttribution, bool, string) {
	texts, covered := api.replyTurnToolCoverage(snapshot.sessionID, snapshot.startSequence, end)
	if !covered {
		return replyAttribution{}, false, "tool_history_truncated"
	}
	if len(texts) == 0 {
		return replyAttribution{}, false, "no_tool_calls"
	}
	comparison, err := snapshot.store.Compare(ctx, id, "", allow)
	if err != nil {
		return replyAttribution{}, false, "compare_failed"
	}
	out := replyAttribution{Mine: []string{}, Others: []string{}}
	for _, change := range comparison.Changes {
		if namedByTurn(texts, change.Path) {
			if len(out.Mine) < replyAttributionMaxPaths {
				out.Mine = append(out.Mine, change.Path)
			}
			continue
		}
		out.OthersCount++
		if len(out.Others) < replyAttributionMaxPaths {
			out.Others = append(out.Others, change.Path)
		}
	}
	return out, true, ""
}

// otherChatPaths is what the given saved replies changed without naming it:
// in some reply's others and in no reply's mine, so a file this chat worked
// on in another reply of the range still shows.
func (h chatFileReview) otherChatPaths(ids []string) map[string]bool {
	mine, others := map[string]bool{}, map[string]bool{}
	for _, id := range ids {
		var data struct {
			Attribution *replyAttribution `json:"attribution"`
		}
		raw, ok := h.replyData[id]
		if !ok || json.Unmarshal(raw, &data) != nil || data.Attribution == nil {
			continue
		}
		for _, p := range data.Attribution.Mine {
			mine[p] = true
		}
		for _, p := range data.Attribution.Others {
			others[p] = true
		}
	}
	for p := range mine {
		delete(others, p)
	}
	return others
}

// withoutOtherChats narrows a path filter to this chat's files.
func withoutOtherChats(allow func(string) bool, others map[string]bool) func(string) bool {
	if len(others) == 0 {
		return allow
	}
	return func(p string) bool { return !others[p] && allow(p) }
}

func logReplyAttribution(snapshot *crewTurnSnapshot, id string, attribution replyAttribution, ok bool, reason string) {
	if !ok {
		log.Printf("[FILE_SNAPSHOT] phase=attribution session=%s execution=%s snapshot=%s applied=false reason=%s", snapshot.sessionID, snapshot.executionID, id, reason)
		return
	}
	log.Printf("[FILE_SNAPSHOT] phase=attribution session=%s execution=%s snapshot=%s applied=true mine=%d others=%d", snapshot.sessionID, snapshot.executionID, id, len(attribution.Mine), attribution.OthersCount)
}
