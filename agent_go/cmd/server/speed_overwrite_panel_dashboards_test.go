package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	llmtypes "github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestConversationOverwriteGuardFromBytesCountsRolesWithLowAllocs(t *testing.T) {
	bigBlob := strings.Repeat("x", 16*1024)
	history := []map[string]any{
		{"role": "human", "parts": []map[string]any{{"text": bigBlob}}},
		{"role": "ai", "parts": []map[string]any{{"text": bigBlob}, {"tool_call": map[string]any{"args": bigBlob}}}},
		{"role": "user", "parts": []map[string]any{{"text": bigBlob}}},
		{"role": "tool", "parts": []map[string]any{{"result": bigBlob}}},
		{"role": "HUMAN", "parts": []map[string]any{{"text": bigBlob}}},
	}
	raw, err := json.Marshal(map[string]any{"conversation_history": history})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	lossy, existing, next := conversationOverwriteWouldLoseTurnsFromBytes(raw, []llmtypes.MessageContent{
		{Role: llmtypes.ChatMessageTypeHuman},
		{Role: llmtypes.ChatMessageTypeHuman},
	})
	if !lossy || existing != 3 || next != 2 {
		t.Fatalf("got lossy=%v existing=%d next=%d, want true, 3, 2", lossy, existing, next)
	}

	lossy, existing, next = conversationOverwriteWouldLoseTurnsFromBytes(raw, []llmtypes.MessageContent{
		{Role: llmtypes.ChatMessageTypeHuman},
		{Role: llmtypes.ChatMessageTypeAI},
		{Role: llmtypes.ChatMessageTypeHuman},
		{Role: llmtypes.ChatMessageTypeHuman},
	})
	if lossy || existing != 3 || next != 3 {
		t.Fatalf("got lossy=%v existing=%d next=%d, want false, 3, 3", lossy, existing, next)
	}

	allocs := testing.AllocsPerRun(20, func() {
		_, _, _ = conversationOverwriteWouldLoseTurnsFromBytes(raw, []llmtypes.MessageContent{
			{Role: llmtypes.ChatMessageTypeHuman},
			{Role: llmtypes.ChatMessageTypeHuman},
			{Role: llmtypes.ChatMessageTypeHuman},
		})
	})
	if allocs > 60 {
		t.Fatalf("expected low allocs when decoding roles only, got %.1f", allocs)
	}
}

func TestCrewPanelDirtyChangesFastWaitBoundsLatencyAndRefreshes(t *testing.T) {
	origFastWait := crewPanelDirtyFastWait
	crewPanelDirtyFastWait = 40 * time.Millisecond
	t.Cleanup(func() { crewPanelDirtyFastWait = origFastWait })

	project := "crew-dirty-fastwait-" + t.Name()
	defer crewPanelChangesDirty.Delete(project)

	cache := &crewPanelCache{}
	key := crewPanelCacheKey{caller: "owner", project: project, authority: "v1"}

	var calls atomic.Int32
	startedRefresh := make(chan struct{}, 1)
	releaseRefresh := make(chan struct{})
	source := crewPanelSource{
		id:         "changes",
		title:      "Uncommitted",
		allowed:    true,
		refreshFor: 30 * time.Second,
		background: true,
		timeout:    2 * time.Second,
		read: func(ctx context.Context) (crewPanelSection, error) {
			if calls.Add(1) == 1 {
				return crewPanelSection{Rows: []crewPanelRow{{ID: "r1", Label: "old"}}}, nil
			}
			select {
			case startedRefresh <- struct{}{}:
			default:
			}
			<-releaseRefresh
			return crewPanelSection{Rows: []crewPanelRow{{ID: "r1", Label: "fresh"}}}, nil
		},
	}

	// 1. Cold read populates cache.
	first := cache.collect(t.Context(), key, []crewPanelSource{source}, time.Second)
	if len(first) != 1 || len(first[0].Rows) != 1 || first[0].Rows[0].Label != "old" {
		t.Fatalf("cold read = %+v", first)
	}

	// 2. Mark dirty; slow refresh must return old snapshot after fast-wait budget instead of blocking.
	crewPanelChangesDirty.Store(project, time.Now())
	time.Sleep(2 * time.Millisecond)
	start := time.Now()
	got := cache.collect(t.Context(), key, []crewPanelSource{source}, time.Second)
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("dirty slow read blocked for %v", elapsed)
	}
	if len(got) != 1 || len(got[0].Rows) != 1 || got[0].Rows[0].Label != "old" {
		t.Fatalf("expected prior snapshot during slow dirty refresh, got %+v", got)
	}

	// 3. Release background refresh and verify subsequent collect returns fresh data.
	<-startedRefresh
	close(releaseRefresh)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		next := cache.collect(t.Context(), key, []crewPanelSource{source}, time.Second)
		if len(next) == 1 && len(next[0].Rows) == 1 && next[0].Rows[0].Label == "fresh" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background dirty refresh did not populate cache with fresh snapshot")
}

func TestDashboardListSingleflightCoalescesConcurrentRequests(t *testing.T) {
	var listCalls atomic.Int32
	var published atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/dashboards" {
			http.NotFound(w, r)
			return
		}
		var req dashboards.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		switch req.Action {
		case "list":
			listCalls.Add(1)
			time.Sleep(30 * time.Millisecond)
			pub := ""
			if published.Load() {
				pub = "v1"
			}
			_ = json.NewEncoder(w).Encode(dashboards.Result{
				Dashboards: []dashboards.Dashboard{{ID: "main", Managed: true, Published: pub}},
			})
		case "publish":
			published.Store(true)
			_ = json.NewEncoder(w).Encode(dashboards.Result{})
		default:
			http.Error(w, "unexpected action", 400)
		}
	}))
	defer srv.Close()
	t.Setenv("WORKSPACE_API_URL", srv.URL)

	// Concurrent list calls coalesce into a single upstream request.
	const callers = 5
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = dashboardWorkspaceRequest(context.Background(), dashboards.Request{Root: "Crew/flight-test", Action: "list"})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d error: %v", i, err)
		}
	}
	if n := listCalls.Load(); n != 1 {
		t.Fatalf("expected 1 upstream list call via singleflight, got %d", n)
	}

	// Publish mutation is immediately visible to the next list call without staleness.
	if _, err := dashboardWorkspaceRequest(context.Background(), dashboards.Request{Root: "Crew/flight-test", Action: "publish", ID: "main"}); err != nil {
		t.Fatalf("publish error: %v", err)
	}
	after, err := dashboardWorkspaceRequest(context.Background(), dashboards.Request{Root: "Crew/flight-test", Action: "list"})
	if err != nil {
		t.Fatalf("post-publish list error: %v", err)
	}
	if len(after.Dashboards) != 1 || after.Dashboards[0].Published != "v1" {
		t.Fatalf("expected post-publish list to see published=v1, got %+v", after.Dashboards)
	}
	if n := listCalls.Load(); n != 2 {
		t.Fatalf("expected 2 upstream list calls after publish, got %d", n)
	}
}
