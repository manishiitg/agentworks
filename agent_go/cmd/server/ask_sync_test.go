package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskSyncCheckpointRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "owner", "sync.json")
	st, err := readAskSync(path)
	if err != nil || st.Trigger != "manual" {
		t.Fatal("not manual by default")
	}
	a := askThreadItem{Row: askThreadRow{ThreadID: "a", Status: "finished"}, Revision: 3, Exchanges: []askExcerpt{{Question: "question"}}}
	b := a
	b.Row.ThreadID = "b"
	c := a
	c.Row.Status = "running"
	c.Row.ThreadID = "c"
	batch := selectAskBatch([]askThreadItem{a, b, c}, "b")
	if len(batch) != 1 || batch[0].Row.ThreadID != "b" {
		t.Fatal("wrong pull scope")
	}
	if err = commitAskBatch(path, st, batch, func() error { return errors.New("incomplete") }); err == nil {
		t.Fatal("incomplete accepted")
	}
	st, err = readAskSync(path)
	if err != nil || len(st.Checkpoint) != 0 {
		t.Fatal("failure advanced checkpoint")
	}
	if err = commitAskBatch(path, st, batch, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	st, err = readAskSync(path)
	if err != nil || len(st.Checkpoint) != 1 || st.Checkpoint["b"] != 3 {
		t.Fatal("wrong checkpoint")
	}
	b.Row.Status = "synced"
	if got := selectAskBatch([]askThreadItem{a, b, c}, ""); len(got) != 1 || got[0].Row.ThreadID != "a" {
		t.Fatal("sync repeated or running")
	}
}
func TestAskDigestBinding(t *testing.T) {
	setAskThreadsForTest(t, true)
	d := &askDigest{owner: "maker", key: "main", session: "session", data: "reference only"}
	ctx := context.WithValue(context.Background(), askDigestKey{}, d)
	if askDigestPrompt(ctx, "other", "main", "session") != "" || askDigestPrompt(ctx, "maker", "main", "changed") != "" || d.attached.Load() {
		t.Fatal("cross conversation")
	}
	if !strings.Contains(askDigestPrompt(ctx, "maker", "main", "session"), "reference only") || !d.attached.Load() {
		t.Fatal("not attached")
	}
}

func TestAskPullReferenceDoesNotAdvanceSync(t *testing.T) {
	for _, status := range []string{"waiting", "queued", "running", "failed", "synced"} {
		item := askThreadItem{Row: askThreadRow{ThreadID: "one", Status: status}, Details: []askDetailExchange{{Question: "Reference"}}, Revision: 9}
		if len(selectAskBatch([]askThreadItem{item}, "")) != 0 || len(selectAskBatch([]askThreadItem{item}, "other")) != 0 {
			t.Fatal("unrequested pull")
		}
		batch := selectAskBatch([]askThreadItem{item}, "one")
		if len(batch) != 1 || len(batch[0].Exchanges) != 1 || batch[0].Exchanges[0].Question != "Reference" {
			t.Fatal("missing explicit reference")
		}
		calls := 0
		path := filepath.Join(t.TempDir(), "sync.json")
		if err := commitAskBatch(path, askSyncState{}, batch, func() error { calls++; return nil }); err != nil || calls != 1 {
			t.Fatal("reference turn failed")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("reference wrote checkpoint")
		}
	}
}

func TestAskSyncMaintainerBinding(t *testing.T) {
	agent := orgSharedBotRow{ID: "agent", MakerID: "maker", ProjectID: "project", ChatKey: "project:chat:one", CanMaintain: true}
	live := agent
	live.Mine = false
	if !sameAskScheduleAgent(agent, live) {
		t.Fatal("non-maker maintainer refused")
	}
	live.CanMaintain = false
	if sameAskScheduleAgent(agent, live) {
		t.Fatal("revoked maintainer")
	}
	live = agent
	live.ChatKey = "project:chat:another"
	if sameAskScheduleAgent(agent, live) {
		t.Fatal("other chat")
	}
	var job productScheduleJob
	job.Profile.ID = crewProfileID
	job.ProjectID = agent.ProjectID
	job.UserID = agent.MakerID
	job.Schedule.ID = askJobPrefix + "fixture"
	job.Schedule.ChatKey = agent.ChatKey
	if !matchesAskSchedule(agent, job, job.ID()) {
		t.Fatal("exact job refused")
	}
	job.UserID = "editor"
	if matchesAskSchedule(agent, job, job.ID()) {
		t.Fatal("run identity changed")
	}
	job.UserID = agent.MakerID
	job.Schedule.ID = "unrelated"
	if matchesAskSchedule(agent, job, job.ID()) {
		t.Fatal("unrelated job admitted")
	}
}
