package filesnapshots

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// CheckoutMakers finds which saved reply made a checkout (a worktree or
// clone), so another chat's worktree can say whose it is (#5378).
type CheckoutMakers struct {
	// fromNew maps a folder to the oldest reply whose after-capture found it
	// new (Record.NewRepos; snapshot mode only, never pruned).
	fromNew map[string]string
	// made maps a folder to the Git-mode replies that saw it appear
	// (Record.MadeRepos): one is the maker; several overlapping ones fall
	// back to the creation time.
	made  map[string][]string
	turns []makerTurn
}

type makerTurn struct {
	id      string
	started time.Time
	ended   time.Time
	before  map[string]bool
}

// Maker returns the reply that made root and how it was found: "new_repos";
// "made_repos" when exactly one Git-mode reply saw it appear;
// "time" when exactly one reply was running when the checkout was made
// (made: when its .git appeared) and did not have it when it started (Git
// mode saves the checkouts present at each start, not new ones); "ambiguous"
// when several were; "unknown" when none was (made by hand, outside a saved
// reply, or that reply was pruned).
func (m CheckoutMakers) Maker(root string, made time.Time) (string, string) {
	if id := m.fromNew[root]; id != "" {
		return id, "new_repos"
	}
	if ids := m.made[root]; len(ids) == 1 {
		return ids[0], "made_repos"
	}
	if made.IsZero() {
		return "", "unknown"
	}
	found := ""
	for _, turn := range m.turns {
		if turn.before[root] || made.Before(turn.started) || made.After(turn.ended) {
			continue
		}
		if found != "" {
			return "", "ambiguous"
		}
		found = turn.id
	}
	if found == "" {
		return "", "unknown"
	}
	return found, "time"
}

type checkoutMakerDiskRecord struct {
	ID          string            `json:"id"`
	StartedAt   time.Time         `json:"started_at"`
	CompletedAt *time.Time        `json:"completed_at,omitempty"`
	BeforeRepos []string          `json:"before_repos"`
	NewRepos    map[string]string `json:"new_repos,omitempty"`
	MadeRepos   []MadeCheckout    `json:"made_repos,omitempty"`
}

type cachedMakerFile struct {
	modNano int64
	size    int64
	rec     checkoutMakerDiskRecord
}

type checkoutMakersEntry struct {
	byFile map[string]cachedMakerFile
	makers CheckoutMakers
}

var makersCache = struct {
	sync.Mutex
	byDir map[string]checkoutMakersEntry
}{byDir: map[string]checkoutMakersEntry{}}

func readCheckoutMakerFile(path string) (checkoutMakerDiskRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return checkoutMakerDiskRecord{}, err
	}
	var rec checkoutMakerDiskRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return checkoutMakerDiskRecord{}, err
	}
	return rec, nil
}

func buildCheckoutMakers(byFile map[string]cachedMakerFile) CheckoutMakers {
	records := make([]checkoutMakerDiskRecord, 0, len(byFile))
	for _, entry := range byFile {
		records = append(records, entry.rec)
	}
	// Match Store.List order (newest first) so the oldest reply that found a
	// folder in NewRepos overwrites later ones and wins.
	sort.SliceStable(records, func(i, j int) bool {
		if !records[i].StartedAt.Equal(records[j].StartedAt) {
			return records[i].StartedAt.After(records[j].StartedAt)
		}
		return records[i].ID > records[j].ID
	})
	out := CheckoutMakers{fromNew: map[string]string{}, made: map[string][]string{}}
	for _, record := range records {
		for root := range record.NewRepos {
			out.fromNew[root] = record.ID
		}
		for _, made := range record.MadeRepos {
			out.made[made.Root] = append(out.made[made.Root], record.ID)
		}
		// Older records have no before_repos: they cannot say what was new.
		if record.BeforeRepos == nil || record.CompletedAt == nil {
			continue
		}
		turn := makerTurn{id: record.ID, started: record.StartedAt, ended: *record.CompletedAt, before: map[string]bool{}}
		for _, root := range record.BeforeRepos {
			turn.before[root] = true
		}
		out.turns = append(out.turns, turn)
	}
	return out
}

var makersFlight singleflight.Group

// CheckoutMakers maintains a per-turn-file index of saved replies so saving or
// pruning one turn reads only the changed file instead of rescanning the whole
// turns directory. Concurrent callers for the same store share one in-flight
// refresh via singleflight (#6317).
func (s Store) CheckoutMakers() (CheckoutMakers, error) {
	dir := filepath.Join(s.dir(), "turns")
	val, err, shared := makersFlight.Do(dir, func() (any, error) {
		return s.computeCheckoutMakers(dir)
	})
	if err != nil {
		return CheckoutMakers{}, err
	}
	if shared {
		log.Printf("[FILE_SNAPSHOT] event=checkout_makers shared=true dir=%q", filepath.Base(s.dir()))
	}
	return val.(CheckoutMakers), nil
}

func (s Store) computeCheckoutMakers(dir string) (CheckoutMakers, error) {
	started := time.Now()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		makersCache.Lock()
		delete(makersCache.byDir, dir)
		makersCache.Unlock()
		return CheckoutMakers{}, nil
	}
	if err != nil {
		return CheckoutMakers{}, err
	}

	makersCache.Lock()
	prev, hasPrev := makersCache.byDir[dir]
	var prevFiles map[string]cachedMakerFile
	if hasPrev {
		prevFiles = prev.byFile
	}
	makersCache.Unlock()

	type fileStat struct {
		name    string
		modNano int64
		size    int64
	}
	current := make([]fileStat, 0, len(entries))
	present := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !validID(id) {
			continue
		}
		info, statErr := entry.Info()
		if os.IsNotExist(statErr) {
			continue
		}
		if statErr != nil {
			return CheckoutMakers{}, statErr
		}
		present[name] = struct{}{}
		current = append(current, fileStat{
			name:    name,
			modNano: info.ModTime().UnixNano(),
			size:    info.Size(),
		})
	}

	reused := 0
	toRead := make([]fileStat, 0)
	nextFiles := make(map[string]cachedMakerFile, len(current))
	for _, f := range current {
		if prevEntry, ok := prevFiles[f.name]; ok && prevEntry.modNano == f.modNano && prevEntry.size == f.size {
			nextFiles[f.name] = prevEntry
			reused++
		} else {
			toRead = append(toRead, f)
		}
	}
	removed := 0
	for name := range prevFiles {
		if _, ok := present[name]; !ok {
			removed++
		}
	}

	if hasPrev && len(toRead) == 0 && removed == 0 {
		return prev.makers, nil
	}

	readCount := 0
	for _, f := range toRead {
		rec, readErr := readCheckoutMakerFile(filepath.Join(dir, f.name))
		if os.IsNotExist(readErr) {
			continue
		}
		if readErr != nil {
			return CheckoutMakers{}, readErr
		}
		nextFiles[f.name] = cachedMakerFile{modNano: f.modNano, size: f.size, rec: rec}
		readCount++
	}

	out := buildCheckoutMakers(nextFiles)
	makersCache.Lock()
	makersCache.byDir[dir] = checkoutMakersEntry{byFile: nextFiles, makers: out}
	makersCache.Unlock()
	if readCount > 0 || removed > 0 {
		log.Printf("[FILE_SNAPSHOT] event=checkout_makers total=%d reused=%d read=%d removed=%d elapsed_ms=%d",
			len(nextFiles), reused, readCount, removed, time.Since(started).Milliseconds())
	}
	return out, nil
}

// CheckoutMadeAt is when a linked worktree was made: when its .git file was
// written. Zero for anything else.
func (s Store) CheckoutMadeAt(root string) time.Time {
	info, err := os.Lstat(filepath.Join(s.Root, filepath.FromSlash(root), ".git"))
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}
	}
	return info.ModTime()
}
