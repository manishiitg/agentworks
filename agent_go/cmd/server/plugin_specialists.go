package server

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

// The standard discussion flow seeds copies with parent history and may
// substitute a synthesis account. A specialist lease deliberately has no
// parent chat, credentials, history, inherited grants or provider defaults.
type specialistTask struct {
	Role, Question                string
	Engine, Model, Connection     string
	Tokens, ToolCalls, CostMicros int64
}
type specialistApproval struct {
	Owner, Project, Host, Activation, Revision, Run string
	Deadline                                        time.Time
	Tokens, ToolCalls, CostMicros                   int64
}
type specialistRun struct {
	mu        sync.Mutex
	journal   specialistJournal
	approved  specialistApproval
	tasks     []specialistTask
	remaining specialistApproval
	next      int
	active    map[int]context.CancelFunc
	stopped   bool
	// Inspect must check the live installation and owner approval, not model args.
	inspect func(context.Context, specialistTask) (specialistApproval, error)
}

func specialistDenied(reason string) error {
	log.Printf("[PLUGIN_ROLE] event=refused reason=%s", reason)
	return errors.New("specialist unavailable: " + reason)
}

// Only approved tasks enter the run, including any synthesis. Reconnects
// retain the same ledger. A worker cannot add roles, change a model, or
// create a second budget. Render in ordinary chat when no safe host exists.
func newSpecialistRun(a specialistApproval, tasks []specialistTask, inspect func(context.Context, specialistTask) (specialistApproval, error)) (*specialistRun, error) {
	s, err := validateSpecialistPlan(a, tasks, inspect)
	if err != nil {
		return nil, err
	}
	if err := s.beginJournal(); err != nil {
		return nil, err
	}
	return s, nil
}

func validateSpecialistPlan(a specialistApproval, tasks []specialistTask, inspect func(context.Context, specialistTask) (specialistApproval, error)) (*specialistRun, error) {
	if inspect == nil || a.Owner == "" || a.Project == "" || a.Host == "" || a.Activation == "" || a.Revision == "" || a.Run == "" || !time.Now().Before(a.Deadline) || a.Tokens <= 0 || a.CostMicros <= 0 || a.ToolCalls < 0 || len(tasks) == 0 || len(tasks) > discussMaxModels {
		return nil, specialistDenied("invalid_approval")
	}
	roles := map[string]bool{}
	for _, task := range tasks {
		if task.Role == "" || roles[task.Role] || task.Question == "" || len([]rune(task.Question)) > discussQuestionMaxRunes || task.Engine == "" || task.Model == "" || task.Connection == "" || task.Tokens <= 0 || task.CostMicros <= 0 || task.ToolCalls < 0 {
			return nil, specialistDenied("invalid_task")
		}
		roles[task.Role] = true
	}
	return &specialistRun{approved: a, remaining: a, tasks: append([]specialistTask(nil), tasks...), inspect: inspect, active: map[int]context.CancelFunc{}}, nil
}

// Reserve the whole upper bound before dispatch. Never refund on timeout,
// disconnect or uncertain completion. Only a host enforcing all three caps
// can implement the executor; an estimate after completion is insufficient.
type specialistExecutor interface {
	EnforcesLimits(specialistTask) bool
	Execute(context.Context, specialistTask) (string, error)
}

func (s *specialistRun) runNext(ctx context.Context, host specialistExecutor) (string, error) {
	s.mu.Lock()
	i := s.next
	if s.stopped || len(s.active) > 0 || i >= len(s.tasks) || ctx.Err() != nil || !time.Now().Before(s.approved.Deadline) {
		s.mu.Unlock()
		return "", specialistDenied("not_runnable")
	}
	t := s.tasks[i]
	s.mu.Unlock()
	if host == nil || !host.EnforcesLimits(t) {
		return "", specialistDenied("host_limits_unavailable")
	}
	// A clean context prevents authority inherited through tool context keys.
	run, cancel := context.WithDeadline(context.Background(), s.approved.Deadline)
	defer cancel()
	detach := context.AfterFunc(ctx, cancel)
	defer detach()
	current, err := s.inspect(ctx, t)
	if err != nil || current != s.approved {
		return "", specialistDenied("recheck_failed")
	}
	s.mu.Lock()
	if s.next != i || s.stopped || run.Err() != nil || ctx.Err() != nil {
		s.mu.Unlock()
		return "", specialistDenied("stale_dispatch")
	}
	if !s.charge(t) {
		s.mu.Unlock()
		return "", specialistDenied("shared_limit")
	}
	if err := s.journal.append("reserve", i); err != nil {
		s.stopped = true
		s.mu.Unlock()
		return "", err
	}
	s.active[i] = cancel
	s.next++
	s.mu.Unlock()
	completed := false
	defer func() {
		s.mu.Lock()
		delete(s.active, i)
		if !completed {
			s.stopped = true
		}
		s.mu.Unlock()
	}()
	// The durable reservation can block. Recheck the same account and grant
	// after that write and before handing the task to a provider.
	current, err = s.inspect(ctx, t)
	if err != nil || current != s.approved || ctx.Err() != nil || run.Err() != nil || !host.EnforcesLimits(t) {
		return "", specialistDenied("cancelled_before_dispatch")
	}
	log.Printf("[PLUGIN_ROLE] event=reserved run=%s role_index=%d tokens=%d calls=%d cost_micros=%d", current.Run, i, t.Tokens, t.ToolCalls, t.CostMicros)
	result, err := host.Execute(run, t)
	if err != nil || run.Err() != nil || ctx.Err() != nil {
		return "", specialistDenied("interrupted")
	}
	current, err = s.inspect(ctx, t)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil || current != s.approved || s.stopped || ctx.Err() != nil || run.Err() != nil {
		return "", specialistDenied("stale_result")
	}
	if err := s.journal.append("complete", i); err != nil {
		return "", err
	}
	completed = true
	if ctx.Err() != nil || run.Err() != nil {
		return "", specialistDenied("cancelled_after_completion")
	}
	return result, nil
}

func (s *specialistRun) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	s.stopped = true
	for _, cancel := range s.active {
		cancel()
	}
	if err := s.journal.append("stop", s.next); err != nil {
		log.Printf("[PLUGIN_ROLE] event=stop_unconfirmed run=%s reason=stale_or_unavailable", s.approved.Run)
		return
	}
	log.Printf("[PLUGIN_ROLE] event=stop run=%s active=%d", s.approved.Run, len(s.active))
}
