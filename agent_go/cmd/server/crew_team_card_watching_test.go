package server

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
)

// #8433: a shared agent's Team card names only the public Slack channels its active ongoing watches cover. A paused,
// removed, thread-only or ended watch, a private channel or a DM never shows, nor does an agent that is not shared.
func TestCrewTeamCardWatchingShowsOnlyActivePublicChannels(t *testing.T) {
	t.Setenv("AGENTWORKS_INSTALL_RING", "test")
	ctx := context.Background()
	crewTeamWatchChannels.Clear()
	t.Cleanup(crewTeamWatchChannels.Clear)
	watch := func(id, project, channel, thread string, on, ongoing bool) productScheduleJob {
		wait := &conditiontrigger.ReplyWait{Source: conditiontrigger.ReplySourceSlack, ChatKey: project + ":chat:t1", ConnectionID: "slack-me",
			TargetID: channel, ThreadID: thread, Ongoing: ongoing, ReplyMode: conditiontrigger.ReplyModeDraft}
		return productScheduleJob{ProjectID: project, Schedule: productschedule.Schedule{ID: id, Enabled: on, Condition: &conditiontrigger.Config{ReplyWait: wait}}}
	}
	jobs := []productScheduleJob{
		watch("public", "p", "C1", "", true, true),
		watch("private", "p", "C2", "", true, true),
		watch("dm", "p", "D3", "", true, true),
		watch("paused", "p", "C4", "", false, true),
		watch("thread", "p", "C5", "1700000000.000100", true, true),
		watch("ended", "p", "C6", "", true, false),
		watch("elsewhere", "other", "C7", "", true, true),
	}
	var kept []string
	for _, w := range crewTeamCardWatchesIn("p", jobs) {
		kept = append(kept, w.watcher)
	}
	if !slices.Equal(kept, []string{"public", "private", "dm"}) {
		t.Fatalf("active channel watches kept = %v", kept)
	}

	reads := 0
	watches := crewTeamCardWatchesIn("p", jobs)
	var lookedUp sync.Map
	prevLoad, prevInfo := crewTeamWatchLoad, crewTeamWatchChannelInfo
	t.Cleanup(func() { crewTeamWatchLoad, crewTeamWatchChannelInfo = prevLoad, prevInfo })
	crewTeamWatchLoad = func(context.Context, string, string) []crewTeamCardWatch { reads++; return watches }
	crewTeamWatchChannelInfo = func(maker, conn, channel string) crewTeamWatchChannel {
		lookedUp.Store(channel, true)
		if channel == "C1" {
			return crewTeamWatchChannel{name: "releases", public: true}
		}
		return crewTeamWatchChannel{reason: "private_channel"}
	}
	team := crewTeam{ProjectID: "p", Agents: map[string]crewTeamRegisteredAgent{"a": {ID: "a", OwnerID: "maker", ChatKey: "p:chat:t1"}}}
	shared := crewTeamTabAgent{ID: "a", InTeam: true, Place: "server"}
	want := []string{"Watching #releases · Draft & ask"}
	eventually := func(what string, want []string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			got := crewTeamCardWatches{}.forRow(ctx, team, shared)
			if slices.Equal(got, want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: card lines = %q, want %q", what, got, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	eventually("a shared agent's public channel watch", want)
	if _, asked := lookedUp.Load("D3"); asked {
		t.Fatal("a DM was looked up in Slack")
	}
	notShared := shared
	notShared.InTeam = false
	if got := (crewTeamCardWatches{}).forRow(ctx, team, notShared); got != nil {
		t.Fatalf("an agent that is not shared showed %q", got)
	}
	onMac := shared
	onMac.Place = "mac"
	if got := (crewTeamCardWatches{}).forRow(ctx, team, onMac); got != nil {
		t.Fatalf("an agent on a Mac showed %q", got)
	}
	// Paused or removed: the next read of the maker's watches no longer has it, and the line goes.
	reads = 0
	response := make(crewTeamCardWatches)
	response.forRow(ctx, team, shared)
	response.forRow(ctx, team, shared)
	if reads != 1 {
		t.Fatalf("same maker/project loaded %d times in one response", reads)
	}
	watches = nil
	if got := (crewTeamCardWatches{}).forRow(ctx, team, shared); len(got) != 0 {
		t.Fatalf("next Team response still showed paused watch: %q", got)
	}
}
