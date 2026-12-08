package filesnapshots

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// TurnTime is when a saved turn ran, without its trees or file lists.
type TurnTime struct {
	ID          string     `json:"id"`
	StartedAt   time.Time  `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Status      string     `json:"status"`
}

type turnTimeEntry struct {
	mod  time.Time
	size int64
	time TurnTime
}

// turnTimes caches each record's times by file, re-reading only records that
// changed. Deciding a chat's files needs every turn's times; List parses every
// full record (35 MB on a large project, two records of 10 MB each), and each
// reply card read did that, which nearly hung a laptop low on memory (2 Dec).
var (
	turnTimes       sync.Map // record path -> turnTimeEntry
	turnTimesFlight singleflight.Group
)

// TurnTimes lists every saved turn's times, newest first. Concurrent callers for
// the same store deduplicate cold/incremental directory scans via singleflight (#6317).
func (s Store) TurnTimes() ([]TurnTime, error) {
	dir := filepath.Join(s.dir(), "turns")
	val, err, _ := turnTimesFlight.Do(dir, func() (any, error) {
		paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			return nil, err
		}
		out := make([]TurnTime, 0, len(paths))
		for _, p := range paths {
			info, err := os.Stat(p)
			if err != nil {
				continue // Retention may remove a record during a list read.
			}
			if cached, ok := turnTimes.Load(p); ok {
				if e := cached.(turnTimeEntry); e.mod.Equal(info.ModTime()) && e.size == info.Size() {
					out = append(out, e.time)
					continue
				}
			}
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			var t TurnTime
			if err := json.Unmarshal(data, &t); err != nil || t.ID != strings.TrimSuffix(filepath.Base(p), ".json") {
				continue
			}
			turnTimes.Store(p, turnTimeEntry{mod: info.ModTime(), size: info.Size(), time: t})
			out = append(out, t)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	res := val.([]TurnTime)
	// Return a fresh slice header so concurrent callers cannot race on mutations.
	return append([]TurnTime(nil), res...), nil
}
