package events

import (
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

// JournalMaintenanceConfig bounds the chat journal without deleting history:
// rows older than CompactAfter and larger than MinBytes move to artifacts, and
// above MaxBytes the age threshold steps down, oldest rows first.
type JournalMaintenanceConfig struct {
	CompactAfter time.Duration
	MinBytes     int
	MaxBytes     int64
	InitialDelay time.Duration
	Interval     time.Duration
}

func LoadJournalMaintenanceConfig() JournalMaintenanceConfig {
	cfg := JournalMaintenanceConfig{
		CompactAfter: 30 * 24 * time.Hour,
		MinBytes:     8 * 1024,
		MaxBytes:     2 << 30,
		InitialDelay: 2 * time.Minute,
		Interval:     24 * time.Hour,
	}
	if days, ok := positiveEnvInt("CHAT_JOURNAL_COMPACT_AFTER_DAYS"); ok {
		cfg.CompactAfter = time.Duration(days) * 24 * time.Hour
	}
	if minBytes, ok := positiveEnvInt("CHAT_JOURNAL_COMPACT_MIN_BYTES"); ok {
		cfg.MinBytes = int(minBytes)
	}
	if maxBytes, ok := positiveEnvInt("CHAT_JOURNAL_MAX_BYTES"); ok {
		cfg.MaxBytes = maxBytes
	}
	return cfg
}

func positiveEnvInt(name string) (int64, bool) {
	value, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(name)), 10, 64)
	return value, err == nil && value > 0
}

type JournalMaintenanceReport struct {
	Compacted       int
	UsedBytes       int64
	OverCap         bool
	NeedsFullVacuum bool
	CandidatesMS    int64
	CompactMS       int64
	UsedMS          int64
	ReclaimMS       int64
	TotalMS         int64
}

// sizeGuardAges are the progressively younger thresholds used once the
// journal is over its cap, always compacting the oldest rows first.
var sizeGuardAges = []time.Duration{14 * 24 * time.Hour, 7 * 24 * time.Hour, 24 * time.Hour, 0}

// RunDurableJournalMaintenance compacts old bulk and enforces the size cap.
// Each session is compacted under its append lock, so appends, deletes and
// compaction of one chat never interleave.
func (es *EventStore) RunDurableJournalMaintenance(cfg JournalMaintenanceConfig, now time.Time) (JournalMaintenanceReport, error) {
	var report JournalMaintenanceReport
	es.mu.RLock()
	journal, ok := es.durableJournal.(DurableEventJournalCompactor)
	es.mu.RUnlock()
	if !ok || journal == nil {
		return report, nil
	}
	started := time.Now()
	compact := func(age time.Duration) error {
		cutoff := now.Add(-age)
		cStart := time.Now()
		sessions, err := journal.CompactionCandidates(cutoff, cfg.MinBytes)
		report.CandidatesMS += time.Since(cStart).Milliseconds()
		if err != nil {
			return err
		}
		for _, sessionID := range sessions {
			sStart := time.Now()
			unlock := es.lockSessionAppend(sessionID)
			count, err := journal.CompactSession(sessionID, cutoff, cfg.MinBytes)
			unlock()
			report.CompactMS += time.Since(sStart).Milliseconds()
			report.Compacted += count
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := compact(cfg.CompactAfter); err != nil {
		return report, err
	}
	usedStart := time.Now()
	used, err := journal.UsedBytes()
	report.UsedMS += time.Since(usedStart).Milliseconds()
	if err != nil {
		return report, err
	}
	if cfg.MaxBytes > 0 && used > cfg.MaxBytes {
		report.OverCap = true
		log.Printf("[EVENT_STORE] ALERT structured journal over size cap used_bytes=%d cap_bytes=%d; compacting oldest rows first", used, cfg.MaxBytes)
		for _, age := range sizeGuardAges {
			if age >= cfg.CompactAfter {
				continue
			}
			if err := compact(age); err != nil {
				return report, err
			}
			uStart := time.Now()
			if used, err = journal.UsedBytes(); err != nil {
				return report, err
			}
			report.UsedMS += time.Since(uStart).Milliseconds()
			if used <= cfg.MaxBytes {
				break
			}
		}
		if used > cfg.MaxBytes {
			log.Printf("[EVENT_STORE] ALERT structured journal still over size cap after compaction used_bytes=%d cap_bytes=%d", used, cfg.MaxBytes)
		}
	}
	reclaimStart := time.Now()
	needsVacuum, err := journal.Reclaim()
	report.ReclaimMS = time.Since(reclaimStart).Milliseconds()
	if err != nil {
		return report, err
	}
	report.UsedBytes = used
	report.NeedsFullVacuum = needsVacuum
	report.TotalMS = time.Since(started).Milliseconds()
	return report, nil
}

func (es *EventStore) runJournalMaintenanceLoop(cfg JournalMaintenanceConfig) {
	timer := time.NewTimer(cfg.InitialDelay)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			report, err := es.RunDurableJournalMaintenance(cfg, time.Now())
			if err != nil {
				log.Printf("[EVENT_STORE] structured journal maintenance failed: %v", err)
			} else {
				log.Printf("[EVENT_STORE] structured journal maintenance compacted=%d used_bytes=%d over_cap=%t needs_one_time_vacuum=%t candidates_ms=%d compact_ms=%d used_ms=%d reclaim_ms=%d total_ms=%d",
					report.Compacted, report.UsedBytes, report.OverCap, report.NeedsFullVacuum, report.CandidatesMS, report.CompactMS, report.UsedMS, report.ReclaimMS, report.TotalMS)
			}
			timer.Reset(cfg.Interval)
		case <-es.stopCh:
			return
		}
	}
}

// ReadDurableChatArtifact returns the complete event behind a summarized row.
// Authorization is the caller's job and must match durable reads.
func (es *EventStore) ReadDurableChatArtifact(sessionID, artifactID string) ([]byte, error) {
	if es == nil || strings.TrimSpace(sessionID) == "" {
		return nil, ErrChatArtifactNotFound
	}
	es.mu.RLock()
	journal, ok := es.durableJournal.(interface {
		ReadChatArtifact(sessionID, artifactID string) ([]byte, error)
	})
	es.mu.RUnlock()
	if !ok || journal == nil {
		return nil, ErrChatArtifactNotFound
	}
	return journal.ReadChatArtifact(sessionID, artifactID)
}
