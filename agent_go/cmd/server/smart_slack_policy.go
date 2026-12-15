package server

import (
	"context"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// smartSlackPolicy applies Team auto-reply policy (questions_only, when_others_ask, when_asks)
// to filtered Slack messages before slackWaitPoll (#8433).
// Passthrough stub so the filter + preview slice merges standalone while the Team policy slice lands separately.
func (api *StreamingAPI) smartSlackPolicy(ctx context.Context, job productScheduleJob, w *conditiontrigger.ReplyWait, reader slackWaitReader, msgs []slackMsg) ([]slackMsg, error) {
	return msgs, nil
}
