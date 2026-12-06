package server

import (
	"log"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	workflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	"github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

var pythonRetentionSweepState struct {
	mu            sync.Mutex
	logged        bool
	skippedMarked int
	scanned       int
	expired       int
}

// Reuse the existing cleanup tick and trusted script registry. The Resume
// claim prevents expiry between admission and recording the new running state.
func (api *StreamingAPI) cleanupExpiredPythonAgentSessions(now time.Time) {
	started := time.Now()
	bindings, err := readCrewExecutables()
	if err != nil {
		return
	}
	var (
		runsChecked       int
		runsSkippedMarked int
		runsScanned       int
		filesRead         int
		expiredSessions   int
	)
	for _, binding := range bindings {
		if binding.Kind != "script" {
			continue
		}
		view := workflowfiles.WorkflowFS{Docs: fsutil.PromptDocsRoot(), Root: binding.Root}
		folders, err := view.ReadDir("runs")
		if err != nil {
			continue
		}
		for _, folder := range folders {
			if !folder.IsDir() {
				continue
			}
			claim := fsutil.PromptDocsRoot() + "\x00" + binding.Root + "\x00" + folder.Name()
			if _, busy := pythonResumeClaims.LoadOrStore(claim, true); busy {
				continue
			}
			runsChecked++
			stats, err := workflow.ExpireFailedPythonAgentSessionsWithStats(fsutil.PromptDocsRoot(), binding.Root, folder.Name(), now)
			pythonResumeClaims.Delete(claim)
			if err != nil {
				log.Printf("[PYTHON_AGENT_RETENTION] workflow=%s run=%s cleanup_error=%q", binding.ID, folder.Name(), err)
				continue
			}
			if stats.SkippedMarked {
				runsSkippedMarked++
			}
			if stats.Scanned {
				runsScanned++
			}
			filesRead += stats.FilesRead
			expiredSessions += stats.Expired
		}
	}
	shouldLog := runsScanned > 0 || expiredSessions > 0
	pythonRetentionSweepState.mu.Lock()
	changed := !pythonRetentionSweepState.logged ||
		pythonRetentionSweepState.skippedMarked != runsSkippedMarked ||
		pythonRetentionSweepState.scanned != runsScanned ||
		pythonRetentionSweepState.expired != expiredSessions
	if shouldLog || (changed && (runsSkippedMarked > 0 || runsScanned > 0 || expiredSessions > 0)) {
		pythonRetentionSweepState.logged = true
		pythonRetentionSweepState.skippedMarked = runsSkippedMarked
		pythonRetentionSweepState.scanned = runsScanned
		pythonRetentionSweepState.expired = expiredSessions
		shouldLog = true
	}
	pythonRetentionSweepState.mu.Unlock()
	if shouldLog {
		log.Printf("[PYTHON_AGENT_RETENTION] event=sweep runs_checked=%d runs_skipped_marked=%d runs_scanned=%d files_read=%d expired_sessions=%d elapsed_ms=%d",
			runsChecked, runsSkippedMarked, runsScanned, filesRead, expiredSessions, time.Since(started).Milliseconds())
	}
}
