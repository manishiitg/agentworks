package step_based_workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestExpireFailedPythonAgentSessionsMarkerSkipsRepeatSweepsAndRevalidatesOnNewFailure(t *testing.T) {
	docs := t.TempDir()
	workspace := "Workflow/demo-retention"
	folder := "run-one"
	runRoot := filepath.Join(docs, filepath.FromSlash(workspace), "runs", folder)
	convDir := filepath.Join(runRoot, "helpers", "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeConv := func(id string, expired bool) {
		t.Helper()
		rec := pythonAgentConversation{
			NativeExpired: expired,
			WorkflowContinuationState: WorkflowContinuationState{
				StepID:        id,
				WorkspacePath: workspace,
				RunFolder:     folder,
				OwnerKind:     "python_agent",
			},
			Name: "helper",
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convDir, id+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeMeta := func(status string, completedAt time.Time) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"status":       status,
			"completed_at": completedAt.UTC().Format(time.RFC3339Nano),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runRoot, "run_metadata.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	id1 := "python-agent-" + uuid.NewString()
	id2 := "python-agent-" + uuid.NewString()
	writeConv(id1, false)
	writeConv(id2, false)
	failedAt1 := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
	writeMeta("failed", failedAt1)

	// Before 72h: nothing scanned or marked.
	early, err := ExpireFailedPythonAgentSessionsWithStats(docs, workspace, folder, failedAt1.Add(71*time.Hour))
	if err != nil || early.Expired != 0 || early.Scanned || early.SkippedMarked {
		t.Fatalf("early pass = %+v err=%v, want zero stats", early, err)
	}

	// First pass after 72h: scans both files, expires both, writes marker.
	first, err := ExpireFailedPythonAgentSessionsWithStats(docs, workspace, folder, failedAt1.Add(73*time.Hour))
	if err != nil {
		t.Fatalf("first pass error: %v", err)
	}
	if !first.Scanned || first.SkippedMarked || first.FilesRead != 2 || first.Expired != 2 {
		t.Fatalf("first pass = %+v, want Scanned=true SkippedMarked=false FilesRead=2 Expired=2", first)
	}
	markerBytes, err := os.ReadFile(filepath.Join(convDir, pythonAgentExpiryMarkerFile))
	if err != nil {
		t.Fatalf("expected marker file: %v", err)
	}
	var marker pythonAgentExpiryMarker
	if err := json.Unmarshal(markerBytes, &marker); err != nil || marker.ExpiredForCompletedAt != failedAt1.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("unexpected marker contents: %s err=%v", markerBytes, err)
	}

	// Second pass with identical completed_at: skips immediately without scanning any conversation file.
	second, err := ExpireFailedPythonAgentSessionsWithStats(docs, workspace, folder, failedAt1.Add(74*time.Hour))
	if err != nil {
		t.Fatalf("second pass error: %v", err)
	}
	if !second.SkippedMarked || second.Scanned || second.FilesRead != 0 || second.Expired != 0 {
		t.Fatalf("second pass = %+v, want SkippedMarked=true Scanned=false FilesRead=0 Expired=0", second)
	}

	// Simulate resume + new conversation + second failure with a newer completed_at.
	// The old marker must self-invalidate with no separate clear-on-resume write path.
	id3 := "python-agent-" + uuid.NewString()
	writeConv(id3, false)
	failedAt2 := failedAt1.Add(80 * time.Hour)
	writeMeta("failed", failedAt2)

	third, err := ExpireFailedPythonAgentSessionsWithStats(docs, workspace, folder, failedAt2.Add(73*time.Hour))
	if err != nil {
		t.Fatalf("third pass error: %v", err)
	}
	if third.SkippedMarked || !third.Scanned || third.FilesRead != 3 || third.Expired != 1 {
		t.Fatalf("third pass = %+v, want SkippedMarked=false Scanned=true FilesRead=3 Expired=1", third)
	}

	// Fourth pass with the new completed_at: marker updated and skips again.
	fourth, err := ExpireFailedPythonAgentSessionsWithStats(docs, workspace, folder, failedAt2.Add(74*time.Hour))
	if err != nil {
		t.Fatalf("fourth pass error: %v", err)
	}
	if !fourth.SkippedMarked || fourth.Scanned || fourth.FilesRead != 0 || fourth.Expired != 0 {
		t.Fatalf("fourth pass = %+v, want SkippedMarked=true Scanned=false FilesRead=0 Expired=0", fourth)
	}
}
