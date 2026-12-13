package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// The ledger records limits already committed, not a credential. The original
// plan must be resupplied by the trusted run owner and authorized afresh.
// No task text, model answers, tokens or account identifiers are persisted.
type specialistCheckpoint struct {
	Plan  string
	Step  int
	State string
}
type specialistJournal struct {
	directory  string
	checkpoint specialistCheckpoint
	sequence   int
}

func specialistDirectory(a specialistApproval) (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", specialistDenied("state_unavailable")
	}
	return filepath.Join(root, "plugin-specialists", fmt.Sprintf("%x", sha256.Sum256([]byte(a.Run)))), nil
}

func (s *specialistRun) planID() string {
	raw, err := json.Marshal(struct {
		Approval specialistApproval
		Tasks    []specialistTask
	}{s.approved, s.tasks})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (j *specialistJournal) file(n int) string {
	return filepath.Join(j.directory, fmt.Sprintf("%04d.json", n))
}

// Exclusive creation, not a read followed by a replace. Two chats or two
// processes can never acquire the same next slot. A torn write blocks resume.
func (j *specialistJournal) append(state string, step int) error {
	if j.sequence >= 512 {
		return specialistDenied("checkpoint_limit")
	}
	next := specialistCheckpoint{Plan: j.checkpoint.Plan, State: state, Step: step}
	f, err := os.OpenFile(j.file(j.sequence), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return specialistDenied("checkpoint_busy_or_changed")
	}
	err = json.NewEncoder(f).Encode(next)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		dir, e := os.Open(j.directory)
		if e != nil {
			err = e
		} else {
			err = dir.Sync()
			dir.Close()
		}
	}
	if err != nil {
		return specialistDenied("checkpoint_unconfirmed")
	}
	j.sequence++
	j.checkpoint = next
	return nil
}

func (s *specialistRun) beginJournal() error {
	dir, err := specialistDirectory(s.approved)
	if err != nil {
		return err
	}
	id := s.planID()
	if id == "" || os.MkdirAll(filepath.Dir(dir), 0700) != nil || os.Mkdir(dir, 0700) != nil {
		return specialistDenied("run_exists_or_unavailable")
	}
	s.journal = specialistJournal{directory: dir, checkpoint: specialistCheckpoint{Plan: id}}
	return s.journal.append("ready", 0)
}

// Reconstruct reservations from the authenticated plan, never numeric
// balances supplied by a caller. A reservation without acknowledged completion
// may already have consumed its entire budget. Never repeat or skip that role.
func resumeSpecialistRun(ctx context.Context, a specialistApproval, tasks []specialistTask, inspect func(context.Context, specialistTask) (specialistApproval, error)) (*specialistRun, error) {
	s, err := validateSpecialistPlan(a, tasks, inspect)
	if err != nil {
		return nil, err
	}
	for _, task := range s.tasks {
		current, e := inspect(ctx, task)
		if e != nil || current != a || ctx.Err() != nil {
			return nil, specialistDenied("resume_not_authorized")
		}
	}
	dir, err := specialistDirectory(a)
	if err != nil {
		return nil, err
	}
	id := s.planID()
	entries, err := os.ReadDir(dir)
	if id == "" || err != nil || len(entries) == 0 || len(entries) >= 512 {
		return nil, specialistDenied("missing_or_invalid_checkpoint")
	}
	j := specialistJournal{directory: dir}
	pending := false
	for i := range entries {
		raw, e := os.ReadFile(j.file(i))
		var entry specialistCheckpoint
		if e != nil || json.Unmarshal(raw, &entry) != nil || entry.Plan != id || entry.Step != s.next {
			return nil, specialistDenied("checkpoint_mismatch")
		}
		switch entry.State {
		case "ready":
			if i != 0 {
				return nil, specialistDenied("duplicate_start")
			}
		case "resume":
			if i == 0 || pending {
				return nil, specialistDenied("invalid_resume")
			}
		case "reserve":
			if i == 0 || pending || s.next >= len(s.tasks) || !s.charge(s.tasks[s.next]) {
				return nil, specialistDenied("invalid_reservation")
			}
			pending = true
		case "complete":
			if !pending {
				return nil, specialistDenied("unexpected_completion")
			}
			pending = false
			s.next++
		default:
			return nil, specialistDenied("stopped_or_invalid")
		}
		j.sequence++
		j.checkpoint = entry
	}
	if pending || s.next >= len(s.tasks) || ctx.Err() != nil || !time.Now().Before(a.Deadline) {
		return nil, specialistDenied("unfinished_or_expired")
	}
	if err := j.append("resume", s.next); err != nil {
		return nil, err
	}
	s.journal = j
	log.Printf("[PLUGIN_ROLE] event=resumed run=%s next=%d", a.Run, s.next)
	return s, nil
}

func (s *specialistRun) charge(t specialistTask) bool {
	if s.remaining.Tokens < t.Tokens || s.remaining.ToolCalls < t.ToolCalls || s.remaining.CostMicros < t.CostMicros {
		return false
	}
	s.remaining.Tokens -= t.Tokens
	s.remaining.ToolCalls -= t.ToolCalls
	s.remaining.CostMicros -= t.CostMicros
	return true
}
