package filesnapshots

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

// CheckoutMakers maps each checkout folder (Crew-relative) to the saved reply
// that first found it new (Record.NewRepos): the reply whose turn made the
// worktree or clone. Records with NewRepos are never pruned, so the answer
// holds for the project's whole history. The scan is cached until a record is
// written or removed (each save renames into the turns folder, which moves its
// modification time).
func (s Store) CheckoutMakers() (map[string]string, error) {
	dir := filepath.Join(s.dir(), "turns")
	info, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	makersCache.Lock()
	cached, ok := makersCache.byDir[dir]
	makersCache.Unlock()
	if ok && cached.mod.Equal(info.ModTime()) {
		return cached.makers, nil
	}
	records, err := s.List()
	if err != nil {
		return nil, err
	}
	makers := map[string]string{}
	// List is newest first; the oldest reply that found a folder new made it.
	for _, record := range records {
		for root := range record.NewRepos {
			makers[root] = record.ID
		}
	}
	makersCache.Lock()
	makersCache.byDir[dir] = checkoutMakersEntry{mod: info.ModTime(), makers: makers}
	makersCache.Unlock()
	return makers, nil
}

type checkoutMakersEntry struct {
	mod    time.Time
	makers map[string]string
}

var makersCache = struct {
	sync.Mutex
	byDir map[string]checkoutMakersEntry
}{byDir: map[string]checkoutMakersEntry{}}
