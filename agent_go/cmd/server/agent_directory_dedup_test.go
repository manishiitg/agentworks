package server

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestCrewTeamReachAndOwnProjectRowsReadsEachTeamOnce(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)

	teamFolders := filepath.Join(stateRoot, "team-folders")
	for _, id := range []string{"team-alpha", "team-beta"} {
		if err := os.MkdirAll(filepath.Join(teamFolders, id), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var calls atomic.Int32
	loaded := map[string]int{}
	loadTeam := func(id string) (crewTeam, error) {
		calls.Add(1)
		loaded[id]++
		return crewTeam{ProjectID: id, On: false}, nil
	}

	reaches, own := crewTeamReachAndOwnProjectRows(context.Background(), "viewer-1", loadTeam)
	if len(reaches) != 0 || len(own) != 0 {
		t.Fatalf("expected empty reaches/own for off teams, got reaches=%d own=%d", len(reaches), len(own))
	}
	// The scan reads each folder's team.json header first (#7004, #7141): a folder
	// without a readable record is skipped before any full load. The full-decode
	// counts for real records are covered by the crew_team_record_reads perf tests.
	if got := calls.Load(); got != 0 {
		t.Fatalf("expected no full loads for folders without a team record, got %d (%v)", got, loaded)
	}
}

func TestNamedMessageAgentDirectoryWithExtrasSkipsDuplicateBridgeAndMacScans(t *testing.T) {
	now := time.Now().UTC()
	store := agentMessageStore{
		Agents: []namedMessageAgent{
			{
				ID:           "agent-1",
				UserID:       "user-1",
				Name:         "alpha",
				Label:        "Alpha",
				Purpose:      "Handles perf",
				CreatedAt:    now,
				LastOnlineAt: now,
				Attachment:   &namedAgentAttachment{ID: "att-1", Provider: "claude-code", ActivityAt: now},
			},
		},
	}

	// Non-nil empty slices explicitly skip macSharedAgentDirectoryItems and crewTeamBridgeDirectoryItems.
	out := namedMessageAgentDirectoryWithExtras(
		context.Background(),
		"user-1",
		store,
		false,
		[]map[string]interface{}{},
		[]map[string]interface{}{},
	)
	rows, _ := out["agents"].([]map[string]interface{})
	if len(rows) != 1 {
		t.Fatalf("expected 1 named agent row, got %d (%+v)", len(rows), rows)
	}
	if rows[0]["agent_id"] != "agent-1" || rows[0]["purpose"] != "Handles perf" {
		t.Fatalf("unexpected row: %+v", rows[0])
	}
}

func TestAnnotateAgentRuntimeInfoWithSourceReusesPreloadedSourceAndLoadTeam(t *testing.T) {
	api := &StreamingAPI{}
	preloaded := &agentInfoDirectorySource{
		Document: productConversationRegistryDocument{
			Entries: map[string]ProductConversationRecord{},
			Agents:  map[string]ProductAgentIdentity{},
		},
	}
	var teamCalls atomic.Int32
	rows := []map[string]interface{}{
		{
			"id":              "agent:teammate/helper",
			"agent_id":        "team-agent-1",
			"team_project_id": "team-1",
			"kind":            "team_agent",
			"yours":           false,
		},
		{
			"id":              "agent:teammate/helper-2",
			"agent_id":        "team-agent-2",
			"team_project_id": "team-1",
			"kind":            "team_agent",
			"yours":           false,
		},
	}

	api.annotateAgentRuntimeInfoWithSource(
		context.Background(),
		"viewer-1",
		rows,
		preloaded,
		func() map[string]reachableAgentRuntime { return map[string]reachableAgentRuntime{} },
		func(project string) (crewTeam, error) {
			teamCalls.Add(1)
			return crewTeam{ProjectID: project}, nil
		},
	)

	if got := teamCalls.Load(); got > 1 {
		t.Fatalf("expected team-1 loaded at most once across 2 rows, got %d", got)
	}
}
