package server

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// A Slack watch whose name could not be read when it was made showed its raw channel ID ("C08…") in the chat (#8894).
// The watch list now shows the channel or person name, read once in the background and kept in memory. The saved
// watch is not changed (its label is part of the watcher's revision).
var (
	slackWatchDisplayNames sync.Map // owner|connection|target -> "#channel" or person name
	slackWatchNameTried    sync.Map // same key -> time of the last background read
)

const slackWatchNameRetry = 10 * time.Minute

// slackWatchDisplayLabel is the name the chat shows for a Slack watch: its saved label when that is a real name, else
// a name read from Slack, else a plain "a Slack channel" / "a direct message". Never a raw ID.
func (api *StreamingAPI) slackWatchDisplayLabel(owner string, w *conditiontrigger.ReplyWait) string {
	if w == nil || w.Source != conditiontrigger.ReplySourceSlack {
		return ""
	}
	if label := strings.TrimSpace(w.Label); label != "" && !isRawSlackID(label) && !isGenericSlackLabel(label) {
		return label
	}
	target, conn, session := strings.TrimSpace(w.TargetID), strings.TrimSpace(w.ConnectionID), w.SessionID
	key := owner + "|" + conn + "|" + target
	if name, ok := slackWatchDisplayNames.Load(key); ok {
		return name.(string)
	}
	if api != nil && conn != "" && target != "" {
		last, tried := slackWatchNameTried.Load(key)
		if !tried || time.Since(last.(time.Time)) > slackWatchNameRetry {
			slackWatchNameTried.Store(key, time.Now())
			goRecover("slack watch name", func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if name := api.slackChannelLabelName(ctx, owner, session, conn, target); name != "" {
					slackWatchDisplayNames.Store(key, slackWaitLabel(target, name))
					log.Printf("[SLACK_WAIT] event=display_name_resolved session=%s", session)
				}
			})
		}
	}
	return slackWaitLabel(target, "")
}
