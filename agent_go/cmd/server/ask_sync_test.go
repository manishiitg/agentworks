package server

import (
	"context"
	"errors"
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
	t.Setenv("AGENTWORKS_ASK_THREADS", "1")
	d := &askDigest{owner: "maker", key: "main", session: "session", data: "reference only"}
	ctx := context.WithValue(context.Background(), askDigestKey{}, d)
	if askDigestPrompt(ctx, "other", "main", "session") != "" || askDigestPrompt(ctx, "maker", "main", "changed") != "" || d.attached.Load() {
		t.Fatal("cross conversation")
	}
	if !strings.Contains(askDigestPrompt(ctx, "maker", "main", "session"), "reference only") || !d.attached.Load() {
		t.Fatal("not attached")
	}
}
