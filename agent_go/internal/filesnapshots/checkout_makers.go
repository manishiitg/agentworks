package filesnapshots

import (
	"os"
	"path/filepath"
	"sync"
	"time"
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

// CheckoutMakers reads the saved replies once and caches them until a record
// is written or removed (each save renames into the turns folder, which moves
// its modification time).
func (s Store) CheckoutMakers() (CheckoutMakers, error) {
	dir := filepath.Join(s.dir(), "turns")
	info, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return CheckoutMakers{}, nil
	}
	if err != nil {
		return CheckoutMakers{}, err
	}
	makersCache.Lock()
	cached, ok := makersCache.byDir[dir]
	makersCache.Unlock()
	if ok && cached.mod.Equal(info.ModTime()) {
		return cached.makers, nil
	}
	records, err := s.List()
	if err != nil {
		return CheckoutMakers{}, err
	}
	out := CheckoutMakers{fromNew: map[string]string{}, made: map[string][]string{}}
	// List is newest first; the oldest reply that found a folder new made it.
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
	makersCache.Lock()
	makersCache.byDir[dir] = checkoutMakersEntry{mod: info.ModTime(), makers: out}
	makersCache.Unlock()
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

type checkoutMakersEntry struct {
	mod    time.Time
	makers CheckoutMakers
}

var makersCache = struct {
	sync.Mutex
	byDir map[string]checkoutMakersEntry
}{byDir: map[string]checkoutMakersEntry{}}
