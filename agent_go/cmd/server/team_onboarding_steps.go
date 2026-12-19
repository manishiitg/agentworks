package server

import (
	"time"
)

// teamOnboardingSlowAfter is when a Team onboarding state answer counts as slow enough to log its steps.
var teamOnboardingSlowAfter = 300 * time.Millisecond

// teamOnboardingSteps times the steps of one Team onboarding state answer: the Team bundle, the person's ledger,
// installed plugins, project schedules, the per-item checks (with how many skill and command files they read) and
// the Organization apps. Only IDs, counts and durations are logged.
type teamOnboardingSteps struct {
	began, last                                         time.Time
	bundle, ledger, plugins, schedules, itemsTime, apps time.Duration
	items, skillChecks, skillScans, commandReads        int
}

func (s *teamOnboardingSteps) start(now time.Time) { s.began, s.last = now, now }

// mark records the time since the previous mark into d.
func (s *teamOnboardingSteps) mark(d *time.Duration) {
	now := time.Now()
	*d = now.Sub(s.last)
	s.last = now
}

func (s *teamOnboardingSteps) logIfSlow(project, person string) {
	total := time.Since(s.began)
	if total < teamOnboardingSlowAfter {
		return
	}
	logAtMostEvery("team_onboarding_slow|"+project+"|"+person, time.Minute,
		"[TEAM_ONBOARDING] event=slow project=%s person=%s total_ms=%d bundle_ms=%d ledger_ms=%d plugins_ms=%d schedules_ms=%d items_ms=%d items=%d skill_checks=%d skill_scans=%d command_reads=%d apps_ms=%d",
		project, person, total.Milliseconds(), s.bundle.Milliseconds(), s.ledger.Milliseconds(), s.plugins.Milliseconds(), s.schedules.Milliseconds(),
		s.itemsTime.Milliseconds(), s.items, s.skillChecks, s.skillScans, s.commandReads, s.apps.Milliseconds())
}
