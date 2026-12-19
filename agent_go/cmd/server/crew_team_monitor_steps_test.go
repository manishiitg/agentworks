package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspacereads"
)

// The Team monitor's time and workspace reads were not attributed to any step (p50 27 -> 91 ms, 40 reads a call):
// each step must carry its own time and read count, and a fast request is not marked slow.
func TestCrewTeamMonitorStepsAttributeReadsPerStep(t *testing.T) {
	ctx, _ := workspacereads.WithRequest(context.Background())
	steps := newCrewTeamMonitorSteps(ctx)
	for range 3 {
		workspacereads.Record(ctx, "team-folders/example/team.json", time.Millisecond)
	}
	steps.mark("teams")
	workspacereads.Record(ctx, "shares/example.json", time.Millisecond)
	steps.mark("shares")
	steps.mark("encode")
	line, slow := steps.line("viewer-1", "req-1", "board")
	for _, want := range []string{"event=steps", "teams_reads=3", "shares_reads=1", "encode_reads=0", "outcome=board", "handler_ms="} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q is missing %q", line, want)
		}
	}
	if slow {
		t.Fatalf("a fast request was marked slow: %q", line)
	}
	// A request without the middleware's counter still logs (zero reads), never panics.
	bare := newCrewTeamMonitorSteps(context.Background())
	bare.mark("teams")
	if line, _ := bare.line("viewer-1", "", "refused"); !strings.Contains(line, "teams_reads=0") {
		t.Fatalf("bare line %q", line)
	}
}
