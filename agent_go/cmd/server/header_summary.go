package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// HeaderSummaryResponse merges the app header's three independent polls
// (active sessions, workflow schedule counts) into one response. The
// report-human-inputs poll is intentionally not included here — that panel
// only needs to load when a user opens it, not on a background timer.
type HeaderSummaryResponse = apicontract.HeaderSummaryResponse

const headerSummarySlowMS = 50

// handleGetHeaderSummary backs the single poll GlobalActivityMonitor and
// ModePresetBar share, replacing what used to be two separate requests
// (/api/sessions/active and /api/scheduler/jobs?entity_type=workflow) on two
// separate timers.
func (api *StreamingAPI) handleGetHeaderSummary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	ctx, timing := withStepTiming(r.Context())
	activeSessions := activeSessionsToWire(api.collectActiveSessions(ctx))
	timing.mark("to_wire")

	var scheduleSummary WorkflowScheduleSummary
	if api.scheduler != nil {
		summary, err := api.scheduler.LatestWorkflowScheduleSummary(r.Context())
		if err == nil {
			scheduleSummary = summary
		}
	}
	timing.mark("schedules")

	response := HeaderSummaryResponse{
		ActiveSessions:  activeSessions,
		Total:           len(activeSessions),
		ScheduleSummary: scheduleSummary,
	}

	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, fmt.Sprintf("Failed to encode response: %v", err), http.StatusInternalServerError)
		return
	}
	timing.mark("encode")
	// Polled: at most one line a minute per person, and only for a slow answer. Speed check 17 Dec: p50 152 ms with no
	// workspace reads and nothing in the log to say which step took it.
	if timing.totalMS() >= headerSummarySlowMS {
		logAtMostEvery("header_summary_slow|"+GetUserIDFromContext(ctx), time.Minute, "[HEADER_SUMMARY] event=slow sessions=%d total_ms=%d %s", len(activeSessions), timing.totalMS(), timing)
	}
}
