package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	stepworkflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	"github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// maxRunRecordBytes bounds one run_metadata.json read; a larger record is reported and left alone.
const maxRunRecordBytes = 16 << 20

const (
	interruptedRunsScanRetries = 12
	interruptedRunsScanDelay   = 5 * time.Second
)

type interruptedRunsSummary struct {
	Workflows, Runs, Running, Settled, Live, Newer, Failed int
}

// settleInterruptedRuns closes the runs an earlier server left saved as "running" (owner, 17 Dec). Nothing else ever
// corrects them: the run's own process wrote that status, and it ended with the server. A run with a live execution,
// or one started since this server came up, is left alone.
func (api *StreamingAPI) settleInterruptedRuns(ctx context.Context, serverStarted time.Time) interruptedRunsSummary {
	began := time.Now()
	var sum interruptedRunsSummary
	workflows, err := DiscoverWorkflowManifests(ctx)
	// The workspace service starts beside this server and may answer a little later.
	for attempt := 1; err != nil; attempt++ {
		if attempt > interruptedRunsScanRetries {
			log.Printf("[RUN_SETTLE] event=scan_failed attempts=%d reason=%q", attempt, err.Error())
			return sum
		}
		select {
		case <-ctx.Done():
			return sum
		case <-time.After(interruptedRunsScanDelay):
		}
		workflows, err = DiscoverWorkflowManifests(ctx)
	}
	for _, workflow := range workflows {
		if ctx.Err() != nil {
			return sum
		}
		sum.Workflows++
		folders, read, err := runFoldersSavedRunning(workflow.WorkspacePath)
		sum.Runs += read
		if err != nil {
			sum.Failed++
			log.Printf("[RUN_SETTLE] event=skipped workflow=%s reason=%q", workflow.Manifest.ID, err.Error())
		}
		for _, folder := range folders {
			sum.Running++
			if execution := api.liveRunExecution(workflow.WorkspacePath, folder); execution != "" {
				sum.Live++
				log.Printf("[RUN_SETTLE] event=kept workflow=%s run=%s live_execution=true execution=%s reason=live_execution", workflow.Manifest.ID, folder, execution)
				continue
			}
			result, err := stepworkflow.SettleInterruptedRun(ctx, workflow.WorkspacePath, folder, serverStarted, readFileFromWorkspace, writeFileToWorkspace)
			switch {
			case err != nil:
				sum.Failed++
				log.Printf("[RUN_SETTLE] event=failed workflow=%s run=%s reason=%q", workflow.Manifest.ID, folder, err.Error())
			case !result.Settled:
				sum.Newer++
				log.Printf("[RUN_SETTLE] event=kept workflow=%s run=%s live_execution=false reason=%s", workflow.Manifest.ID, folder, result.Reason)
			default:
				sum.Settled++
				log.Printf("[RUN_SETTLE] event=settled workflow=%s run=%s live_execution=false from=running to=stopped reason=interrupted started_at=%s last_activity=%s had_step=%t",
					workflow.Manifest.ID, folder, result.StartedAt.UTC().Format(time.RFC3339), result.LastActivity.UTC().Format(time.RFC3339), result.FailedStep != "")
			}
		}
	}
	log.Printf("[RUN_SETTLE] event=done workflows=%d runs=%d saved_running=%d settled=%d live=%d kept=%d failed=%d ms=%d",
		sum.Workflows, sum.Runs, sum.Running, sum.Settled, sum.Live, sum.Newer, sum.Failed, time.Since(began).Milliseconds())
	return sum
}

// liveRunExecution is the execution running this run folder now, or "". One that has not named its folder yet could be
// this run, so it counts.
func (api *StreamingAPI) liveRunExecution(workspacePath, folder string) string {
	for _, execution := range api.listRunningExternalExecutionsForWorkspace(workspacePath) {
		if execution.RunFolder == "" || execution.RunFolder == folder {
			return firstNonEmptyTrimmed(execution.QueryID, "unnamed")
		}
	}
	return ""
}

// runFoldersSavedRunning reads a workflow's run records straight from its storage and names those saved as running,
// with how many records it read. Older runs may sit one level down, in a group folder.
func runFoldersSavedRunning(workspacePath string) ([]string, int, error) {
	base, runs, err := workflowfiles.OpenWorkflowDirectory(fsutil.PromptDocsRoot(), workspacePath, "runs")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	defer base.Close()
	var running []string
	read := 0
	var firstErr error
	check := func(folder string) (found bool) {
		file, err := base.Open(path.Join(runs, folder, "run_metadata.json"))
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			return !errors.Is(err, fs.ErrNotExist)
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, maxRunRecordBytes+1))
		if err == nil && len(raw) > maxRunRecordBytes {
			err = errWorkspaceReadLimit
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return true
		}
		read++
		// Most records are finished: decode only one that can say "running".
		if !bytes.Contains(raw, []byte(`"running"`)) {
			return true
		}
		if metadata, err := decodeRunMetadata(string(raw)); err == nil && metadata != nil && metadata.Status == "running" {
			running = append(running, folder)
		}
		return true
	}
	for _, name := range runDirectoryNames(base, runs) {
		if workflowRunName(name) == "" || check(name) {
			continue
		}
		for _, group := range runDirectoryNames(base, path.Join(runs, name)) {
			check(name + "/" + group)
		}
	}
	return running, read, firstErr
}

func runDirectoryNames(base *os.Root, dir string) []string {
	file, err := base.Open(dir)
	if err != nil {
		return nil
	}
	defer file.Close()
	entries, _ := file.ReadDir(-1)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	return names
}
