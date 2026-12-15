package server

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/slack-go/slack"
)

// The Team card's coverage line (#8433, Smart Watchers): a shared agent's card says which public Slack channels its
// ongoing watches cover ("Watching #releases · Draft & ask"), so teammates don't set up the same watch twice. Only a
// public channel's name is shown; private channels, group DMs and DMs are left out, and nothing about the maker's
// Slack sign-in or messages is. Each Team response reads the saved watches once per project and maker.
// Only channel metadata needs a background refresh: the Team tab never waits on Slack.

const (
	crewTeamWatchChannelTTL = time.Hour
	crewTeamWatchRetryTTL   = 10 * time.Minute
)

type crewTeamCardWatch struct {
	watcher, chatKey, channel, conn, mode string
}

// Scoped to a single Team response. Schedule writes already invalidate the
// workspace hot document; a second TTL here would keep paused watches visible.
type crewTeamCardWatches map[struct{ project, maker string }][]crewTeamCardWatch

type crewTeamWatchChannel struct {
	at     time.Time
	name   string
	public bool
	reason string
}

var (
	crewTeamWatchChannels     sync.Map // conn|channel -> crewTeamWatchChannel
	crewTeamWatchChannelsBusy sync.Map // conn|channel -> struct{}
	// crewTeamWatchLoad and crewTeamWatchChannelInfo are replaced in tests.
	crewTeamWatchLoad        = crewTeamLoadCardWatches
	crewTeamWatchChannelInfo = crewTeamLoadWatchChannel
)

func (watches crewTeamCardWatches) forRow(ctx context.Context, t crewTeam, row crewTeamTabAgent) []string {
	registered, ok := t.Agents[row.ID]
	if !ok || !(row.InTeam || row.Shared) || row.Place == "mac" || !featureflags.On("smart_watchers") {
		return nil
	}
	project := strings.TrimSpace(crewTeamRowProject(t, registered.OwnerID))
	maker := strings.TrimSpace(crewTeamRowRunsAs(registered.OwnerID))
	chatKey := strings.TrimSpace(registered.ChatKey)
	if project == "" || maker == "" || chatKey == "" {
		return nil
	}
	key := struct{ project, maker string }{project, maker}
	list, loaded := watches[key]
	if !loaded {
		list = crewTeamWatchLoad(ctx, project, maker)
		watches[key] = list
	}
	var lines []string
	hidden, pending := 0, 0
	for _, w := range list {
		if strings.TrimPrefix(w.chatKey, crewProfileID+"/") != strings.TrimPrefix(chatKey, crewProfileID+"/") {
			continue
		}
		channel, known := crewTeamWatchChannelFor(maker, w.conn, w.channel)
		switch {
		case !known:
			pending++
		case !channel.public:
			hidden++
		default:
			lines = append(lines, fmt.Sprintf("Watching #%s · %s", channel.name, crewTeamWatchModeWord(w.mode)))
		}
	}
	if len(lines) > 0 || hidden > 0 || pending > 0 {
		logOnChange("smart_watcher_card|"+project+"|"+chatKey, "[SMART_WATCHER] event=card_line project=%s chat=%q maker=%s shown=%d hidden=%d pending=%d", project, chatKey, maker, len(lines), hidden, pending)
	}
	return lines
}

// crewTeamWatchModeWord is the reply mode as the watch screens name it.
func crewTeamWatchModeWord(mode string) string {
	switch mode {
	case conditiontrigger.ReplyModeObserve:
		return "Observe"
	case conditiontrigger.ReplyModeSafe:
		return "Auto (safe)"
	case conditiontrigger.ReplyModeFull:
		return "Auto (full)"
	}
	return "Draft & ask"
}

// crewTeamLoadCardWatches reads the maker's active ongoing Slack channel watches in the project: on, ongoing, a whole
// channel (not one thread). A paused or removed watch is not listed.
func crewTeamLoadCardWatches(ctx context.Context, project, maker string) []crewTeamCardWatch {
	api := runningServerAPI
	if api == nil || api.projectActions == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	states, err := api.projectActions.loadState(ctx, maker)
	if err != nil {
		logOnChange("smart_watcher_load|"+project+"|"+maker, "[SMART_WATCHER] event=card_watches project=%s maker=%s outcome=failed reason=%q", project, maker, err.Error())
		return nil
	}
	out := crewTeamCardWatchesIn(project, conditionCallerJobs(maker, states))
	logOnChange("smart_watcher_load|"+project+"|"+maker, "[SMART_WATCHER] event=card_watches project=%s maker=%s outcome=read watches=%d", project, maker, len(out))
	return out
}

// crewTeamCardWatchesIn keeps the jobs that are a whole-channel ongoing Slack watch in the project and on now.
func crewTeamCardWatchesIn(project string, jobs []productScheduleJob) []crewTeamCardWatch {
	var out []crewTeamCardWatch
	for _, job := range jobs {
		if job.ProjectID != project || !job.Schedule.Enabled || job.Schedule.Condition == nil {
			continue
		}
		wait := job.Schedule.Condition.EffectiveReplyWait()
		if wait == nil || wait.Source != conditiontrigger.ReplySourceSlack || !wait.Ongoing || wait.ThreadID != "" || wait.TargetID == "" {
			continue
		}
		out = append(out, crewTeamCardWatch{watcher: job.Schedule.ID, chatKey: firstNonEmptyTrimmed(wait.ChatKey, scheduleChatKey(job)),
			channel: wait.TargetID, conn: wait.ConnectionID, mode: wait.EffectiveReplyMode()})
	}
	return out
}

// crewTeamWatchChannelFor is a watched channel's name and whether it is public, from the cache; known is false until
// the first read finishes. A DM or a person is never public and needs no read.
func crewTeamWatchChannelFor(maker, conn, channel string) (crewTeamWatchChannel, bool) {
	if !strings.HasPrefix(channel, "C") && !strings.HasPrefix(channel, "G") {
		return crewTeamWatchChannel{reason: "not_a_channel"}, true
	}
	key := conn + "|" + channel
	cached, ok := crewTeamWatchChannels.Load(key)
	info, _ := cached.(crewTeamWatchChannel)
	ttl := crewTeamWatchChannelTTL
	if info.reason != "" {
		ttl = crewTeamWatchRetryTTL
	}
	if !ok || time.Since(info.at) > ttl {
		if _, busy := crewTeamWatchChannelsBusy.LoadOrStore(key, struct{}{}); busy {
			return info, ok
		}
		lookup := crewTeamWatchChannelInfo
		go func() {
			defer crewTeamWatchChannelsBusy.Delete(key)
			next := lookup(maker, conn, channel)
			next.at = time.Now()
			if !next.public {
				logOnChange("smart_watcher_channel|"+key, "[SMART_WATCHER] event=card_channel channel=%s maker=%s outcome=hidden reason=%s", channel, maker, next.reason)
			}
			crewTeamWatchChannels.Store(key, next)
		}()
	}
	return info, ok
}

// crewTeamLoadWatchChannel asks Slack, as the watch's maker, for the channel's name and type. Shown only when it is a
// public channel of the workspace (not private, not a group DM, not shared with another company).
func crewTeamLoadWatchChannel(maker, conn, channel string) crewTeamWatchChannel {
	api := runningServerAPI
	if api == nil {
		return crewTeamWatchChannel{reason: "unavailable"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	token, _, err := api.slackWaitToken(ctx, maker, conn)
	if err != nil || token == "" {
		return crewTeamWatchChannel{reason: "no_slack_sign_in"}
	}
	ch, err := slackWaitClient(token).GetConversationInfoContext(ctx, &slack.GetConversationInfoInput{ChannelID: channel})
	if err != nil || ch == nil {
		return crewTeamWatchChannel{reason: "slack_unavailable"}
	}
	switch {
	case ch.IsIM || ch.IsMpIM:
		return crewTeamWatchChannel{reason: "direct_message"}
	case ch.IsPrivate || ch.IsGroup:
		return crewTeamWatchChannel{reason: "private_channel"}
	case ch.IsExtShared:
		return crewTeamWatchChannel{reason: "shared_with_another_company"}
	case strings.TrimSpace(ch.Name) == "":
		return crewTeamWatchChannel{reason: "no_name"}
	}
	return crewTeamWatchChannel{name: ch.Name, public: true}
}
