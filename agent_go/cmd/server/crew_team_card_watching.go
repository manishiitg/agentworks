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
// Slack sign-in or messages is. The Team tab is polled, so it only reads what is cached here: the maker's watches are
// read again at most once a minute and a channel's name and privacy once an hour, in the background.

const (
	crewTeamWatchTTL        = time.Minute
	crewTeamWatchChannelTTL = time.Hour
	crewTeamWatchRetryTTL   = 10 * time.Minute
)

type crewTeamCardWatch struct {
	watcher, chatKey, channel, conn, mode string
}

type crewTeamCardWatchSet struct {
	at      time.Time
	watches []crewTeamCardWatch
}

type crewTeamWatchChannel struct {
	at     time.Time
	name   string
	public bool
	reason string
}

var (
	crewTeamCardWatchSets     sync.Map // project|maker -> crewTeamCardWatchSet
	crewTeamCardWatchLoading  sync.Map // project|maker -> struct{}
	crewTeamWatchChannels     sync.Map // conn|channel -> crewTeamWatchChannel
	crewTeamWatchChannelsBusy sync.Map // conn|channel -> struct{}
	// crewTeamWatchLoad and crewTeamWatchChannelInfo are the two reads behind the cache; tests replace them.
	crewTeamWatchLoad        = crewTeamLoadCardWatches
	crewTeamWatchChannelInfo = crewTeamLoadWatchChannel
)

// crewTeamCardWatching is the agent's coverage lines from the cache. A missing or stale cache starts a background
// read and shows what is known, so a poll never waits on Slack or the watcher store.
func crewTeamCardWatching(project, maker, chatKey string) []string {
	project, maker, chatKey = strings.TrimSpace(project), strings.TrimSpace(maker), strings.TrimSpace(chatKey)
	if project == "" || maker == "" || chatKey == "" || !featureflags.On("smart_watchers") {
		return nil
	}
	key := project + "|" + maker
	cached, ok := crewTeamCardWatchSets.Load(key)
	set, _ := cached.(crewTeamCardWatchSet)
	if !ok || time.Since(set.at) > crewTeamWatchTTL {
		crewTeamRefreshInBackground(&crewTeamCardWatchLoading, key, func() {
			watches := crewTeamWatchLoad(project, maker)
			crewTeamCardWatchSets.Store(key, crewTeamCardWatchSet{at: time.Now(), watches: watches})
		})
	}
	var lines []string
	hidden, pending := 0, 0
	for _, w := range set.watches {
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
func crewTeamLoadCardWatches(project, maker string) []crewTeamCardWatch {
	api := runningServerAPI
	if api == nil || api.projectActions == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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

// crewTeamRowWatching is a Team tab row's coverage lines: only a shared agent (in the Team, or the Team may ask it)
// shows them, and an agent on a Mac keeps its watches there.
func crewTeamRowWatching(t crewTeam, row crewTeamTabAgent) []string {
	registered, ok := t.Agents[row.ID]
	if !ok || !(row.InTeam || row.Shared) || row.Place == "mac" {
		return nil
	}
	return crewTeamCardWatching(crewTeamRowProject(t, registered.OwnerID), crewTeamRowRunsAs(registered.OwnerID), registered.ChatKey)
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
		crewTeamRefreshInBackground(&crewTeamWatchChannelsBusy, key, func() {
			next := crewTeamWatchChannelInfo(maker, conn, channel)
			next.at = time.Now()
			if !next.public {
				logOnChange("smart_watcher_channel|"+key, "[SMART_WATCHER] event=card_channel channel=%s maker=%s outcome=hidden reason=%s", channel, maker, next.reason)
			}
			crewTeamWatchChannels.Store(key, next)
		})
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

// crewTeamRefreshInBackground runs read once per key at a time.
func crewTeamRefreshInBackground(busy *sync.Map, key string, read func()) {
	if _, running := busy.LoadOrStore(key, struct{}{}); running {
		return
	}
	go func() {
		defer busy.Delete(key)
		read()
	}()
}
