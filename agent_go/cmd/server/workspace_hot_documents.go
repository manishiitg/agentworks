package server

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	workspaceutils "github.com/manishiitg/coding-agent-loop/workspace/utils"
)

const hotDocumentLimit = 4 << 20
const hotDocumentsBudget = 32 << 20
const hotDocumentsMaxEntries = 4096

type hotDocumentStamp struct {
	file  os.FileInfo
	ctime [2]int64
	ok    bool
}

type hotDocumentEntry struct {
	stamp    hotDocumentStamp
	content  string
	lastUsed int64
	// missing: the file was absent; stamp is then its parent folder, whose
	// change time moves whenever an entry is created, renamed or removed.
	missing bool
}

type hotDocumentState int

const (
	hotIneligible hotDocumentState = iota
	hotPresent
	hotMissing
)

var hotDocuments = struct {
	sync.Mutex
	entries                     map[string]hotDocumentEntry
	pathEpoch                   map[string]uint64
	folderEpoch                 uint64
	bytes                       int
	clock                       int64
	hits, misses, invalidations int
	lastLog                     time.Time
}{
	entries:   map[string]hotDocumentEntry{},
	pathEpoch: map[string]uint64{},
}

var hotDocumentVerifyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32*1024)
		return &buf
	},
}

var hotDocumentsFlight singleflight.Group

var colocatedWorkspaceCache = struct {
	sync.RWMutex
	endpoint  string
	colocated bool
	valid     bool
}{}

func hotDocumentPath(file string) bool {
	switch path.Base(file) {
	case "product.json", "workflow.json", "script.json", "product-conversations.json",
		// #3156 profile: the scheduler and schedule lists read each person's
		// schedule state, and Team previews each chat index, many times a
		// minute while they rarely change.
		"product-schedules.json", "chat-index.json", "project-tasks.json", "workspace-state.json":
		return true
	// users.json only until this server's one-off import into the state
	// database (#3156); remove with legacyUserDirectoryPath.
	case "user-product-access.json", "users.json":
		return file == "config/"+path.Base(file)
	}
	return false
}

// Match a colocated workspace service's own path resolver in both deployment modes. No remote filesystem
// assumptions, query/tail views, or file byte reads on a hit. An absent file
// is remembered only against its existing parent folder. All application
// admission remains outside this byte cache.
func localHotDocument(ctx context.Context, file string) (string, hotDocumentStamp, hotDocumentState) {
	if !hotDocumentPath(file) {
		return "", hotDocumentStamp{}, hotIneligible
	}
	if !colocatedWorkspace() {
		return "", hotDocumentStamp{}, hotIneligible
	}
	docs := fsutil.WorkspaceDocsRoot()
	resolver, _, err := crewroot.ReadResolverForContext(ctx, docs)
	if err != nil {
		return "", hotDocumentStamp{}, hotIneligible
	}
	physical, err := workspaceutils.ResolveUserPathWithResolver(docs, file, "", resolver)
	if err != nil {
		return "", hotDocumentStamp{}, hotIneligible
	}
	stamp, state := statHotDocument(physical)
	return physical, stamp, state
}

// colocatedWorkspace: the workspace service runs on this host, so its files
// may be resolved and statted here.
func colocatedWorkspace() bool {
	rawURL := getWorkspaceAPIURL()
	colocatedWorkspaceCache.RLock()
	if colocatedWorkspaceCache.valid && colocatedWorkspaceCache.endpoint == rawURL {
		res := colocatedWorkspaceCache.colocated
		colocatedWorkspaceCache.RUnlock()
		return res
	}
	colocatedWorkspaceCache.RUnlock()

	colocated := false
	if endpoint, err := url.Parse(rawURL); err == nil {
		host := endpoint.Hostname()
		ip := net.ParseIP(host)
		colocated = host == "localhost" || (ip != nil && ip.IsLoopback())
	}
	colocatedWorkspaceCache.Lock()
	colocatedWorkspaceCache.endpoint = rawURL
	colocatedWorkspaceCache.colocated = colocated
	colocatedWorkspaceCache.valid = true
	colocatedWorkspaceCache.Unlock()
	return colocated
}

// statHotDocument stamps a present regular file, or the parent folder of an
// absent one. Anything else (no change time, other errors) stays uncached.
func statHotDocument(physical string) (hotDocumentStamp, hotDocumentState) {
	info, err := os.Stat(physical)
	if err == nil {
		if ctime, ok := hotChangeTime(info); ok && info.Mode().IsRegular() && info.Size() <= hotDocumentLimit {
			return hotDocumentStamp{file: info, ctime: ctime, ok: true}, hotPresent
		}
		return hotDocumentStamp{}, hotIneligible
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return hotDocumentStamp{}, hotIneligible
	}
	parent, err := os.Stat(filepath.Dir(physical))
	if err != nil || !parent.IsDir() {
		return hotDocumentStamp{}, hotIneligible
	}
	ctime, ok := hotChangeTime(parent)
	if !ok {
		return hotDocumentStamp{}, hotIneligible
	}
	return hotDocumentStamp{file: parent, ctime: ctime, ok: true}, hotMissing
}

func sameHotStamp(a, b hotDocumentStamp) bool {
	return a.ok && b.ok && a.ctime == b.ctime && os.SameFile(a.file, b.file) &&
		a.file.Size() == b.file.Size() && a.file.ModTime().Equal(b.file.ModTime()) && a.file.Mode() == b.file.Mode()
}

// localFileMatchesContent verifies that the on-disk file has the exact same
// bytes as content using a pooled 32 KiB buffer (zero whole-file allocation).
func localFileMatchesContent(physical, content string) bool {
	handle, err := os.Open(physical)
	if err != nil {
		return false
	}
	defer func() { _ = handle.Close() }()
	bufPtr := hotDocumentVerifyBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer hotDocumentVerifyBufPool.Put(bufPtr)

	offset := 0
	for {
		n, readErr := handle.Read(buf)
		if n > 0 {
			if offset+n > len(content) {
				return false
			}
			chunk := content[offset : offset+n]
			for i := 0; i < n; i++ {
				if buf[i] != chunk[i] {
					return false
				}
			}
			offset += n
		}
		if readErr == io.EOF {
			return offset == len(content)
		}
		if readErr != nil {
			return false
		}
	}
}

func hotDocumentLogLocked() {
	if time.Since(hotDocuments.lastLog) < time.Minute {
		return
	}
	log.Printf("[WORKSPACE_DOC_CACHE] action=batch hits=%d misses=%d invalidations=%d entries=%d bytes=%d", hotDocuments.hits, hotDocuments.misses, hotDocuments.invalidations, len(hotDocuments.entries), hotDocuments.bytes)
	hotDocuments.lastLog = time.Now()
	hotDocuments.hits, hotDocuments.misses, hotDocuments.invalidations = 0, 0, 0
}

func evictHotDocumentsForSpaceLocked(needBytes int) {
	for len(hotDocuments.entries) > 0 && (len(hotDocuments.entries) >= hotDocumentsMaxEntries || hotDocuments.bytes+needBytes > hotDocumentsBudget) {
		var oldestKey string
		var oldestUsed int64
		first := true
		for k, v := range hotDocuments.entries {
			if first || v.lastUsed < oldestUsed {
				oldestKey = k
				oldestUsed = v.lastUsed
				first = false
			}
		}
		if first {
			break
		}
		hotDocuments.bytes -= len(hotDocuments.entries[oldestKey].content)
		delete(hotDocuments.entries, oldestKey)
	}
}

type hotDocumentLoadResult struct {
	content string
	exists  bool
}

func readFileFromWorkspaceHotDocument(ctx context.Context, file string, load func() (string, bool, error)) (string, bool, error) {
	physical, before, state := localHotDocument(ctx, file)
	if state == hotIneligible {
		return load()
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	// Endpoint participates too: a fixture/service replacement never inherits
	// bytes fetched from another service. Stat changes evict without a TTL.
	key := getWorkspaceAPIURL() + "\x00" + physical
	hotDocuments.Lock()
	folderEpoch := hotDocuments.folderEpoch
	pathEpoch := hotDocuments.pathEpoch[physical]
	if cached, ok := hotDocuments.entries[key]; ok && cached.missing == (state == hotMissing) && sameHotStamp(cached.stamp, before) {
		hotDocuments.hits++
		hotDocuments.clock++
		cached.lastUsed = hotDocuments.clock
		hotDocuments.entries[key] = cached
		hotDocumentLogLocked()
		hotDocuments.Unlock()
		if cached.missing {
			return "", false, nil
		}
		return cached.content, true, nil
	}
	hotDocuments.misses++
	hotDocumentLogLocked()
	hotDocuments.Unlock()

	flightKey := key + "\x00" + strconv.FormatUint(folderEpoch, 10) + "\x00" + strconv.FormatUint(pathEpoch, 10)
	ch := hotDocumentsFlight.DoChan(flightKey, func() (any, error) {
		content, exists, err := load()
		if err != nil {
			return nil, err
		}
		if len(content) > hotDocumentLimit || exists != (state == hotPresent) {
			return hotDocumentLoadResult{content: content, exists: exists}, nil
		}
		// A successful HTTP read must agree with the local file before we associate
		// its bytes with that stat. This also refuses a mismatched docs-root setup.
		if exists {
			if before.file.Size() != int64(len(content)) || !localFileMatchesContent(physical, content) {
				return hotDocumentLoadResult{content: content, exists: exists}, nil
			}
		}
		after, afterState := statHotDocument(physical)
		if afterState != state || !sameHotStamp(before, after) {
			return hotDocumentLoadResult{content: content, exists: exists}, nil
		}
		hotDocuments.Lock()
		defer hotDocuments.Unlock()
		if folderEpoch != hotDocuments.folderEpoch || pathEpoch != hotDocuments.pathEpoch[physical] {
			return hotDocumentLoadResult{content: content, exists: exists}, nil
		}
		if old, ok := hotDocuments.entries[key]; ok {
			hotDocuments.bytes -= len(old.content)
			delete(hotDocuments.entries, key)
		}
		if len(hotDocuments.entries) >= hotDocumentsMaxEntries || hotDocuments.bytes+len(content) > hotDocumentsBudget {
			evictHotDocumentsForSpaceLocked(len(content))
		}
		hotDocuments.clock++
		hotDocuments.entries[key] = hotDocumentEntry{
			stamp:    after,
			content:  content,
			lastUsed: hotDocuments.clock,
			missing:  !exists,
		}
		hotDocuments.bytes += len(content)
		return hotDocumentLoadResult{content: content, exists: exists}, nil
	})
	select {
	case <-ctx.Done():
		return "", false, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			if ctx.Err() == nil && (errors.Is(res.Err, context.Canceled) || errors.Is(res.Err, context.DeadlineExceeded)) {
				return load()
			}
			return "", false, res.Err
		}
		loaded := res.Val.(hotDocumentLoadResult)
		return loaded.content, loaded.exists, nil
	}
}

// Invalidate before and after store writes. The per-path and folder generations
// refuse a racing miss's fill, including same-size writes with deliberately
// preserved mtimes, without aborting fills for unrelated projects.
func invalidateHotDocuments(file string, folder bool) {
	file = strings.TrimPrefix(file, "/")
	if !folder && !hotDocumentPath(file) {
		return
	}
	hotDocuments.Lock()
	defer hotDocuments.Unlock()
	hotDocuments.invalidations++
	physical, err := workspaceutils.ResolveUserPath(fsutil.WorkspaceDocsRoot(), file, "")
	if err != nil {
		hotDocuments.folderEpoch++
		hotDocuments.entries = map[string]hotDocumentEntry{}
		hotDocuments.bytes = 0
		return
	}
	if folder {
		hotDocuments.folderEpoch++
	} else {
		hotDocuments.pathEpoch[physical]++
		if len(hotDocuments.pathEpoch) > hotDocumentsMaxEntries*2 {
			hotDocuments.folderEpoch++
			hotDocuments.pathEpoch = map[string]uint64{}
		}
	}
	for key, entry := range hotDocuments.entries {
		_, cachedPath, _ := strings.Cut(key, "\x00")
		if cachedPath == physical || folder && strings.HasPrefix(cachedPath, physical+string(os.PathSeparator)) {
			delete(hotDocuments.entries, key)
			hotDocuments.bytes -= len(entry.content)
		}
	}
}
