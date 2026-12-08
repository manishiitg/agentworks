package server

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"log"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/gmailinbound"
	"golang.org/x/sync/singleflight"
)

// crewPanelGitRow holds Git checkout metadata for "changes" rows.
type crewPanelGitRow = apicontract.CrewPanelGitRow

// crewPanelGitHubRow holds display-only account metadata for the "github" row.
type crewPanelGitHubRow = apicontract.CrewPanelGitHubRow

// crewPanelDashboardRow holds display flags for "dashboards" rows.
type crewPanelDashboardRow = apicontract.CrewPanelDashboardRow

// crewPanelActivityRow holds Project activity feed metadata (#3476, #3625).
type crewPanelActivityRow = apicontract.CrewPanelActivityRow

// crewPanelProjectTasksRow holds shared Tasks list metadata.
type crewPanelProjectTasksRow = apicontract.CrewPanelProjectTasksRow

// PLAT-856-542: one read for the Crew menu. Detail/edit APIs keep their own
// contracts. These readers call those same guarded handlers/services, never a new
// account/Team policy. Only display fields are retained in the response/cache.
// Section-specific structs are embedded so the flat JSON wire format is unchanged.
type crewPanelRow struct {
	nextRun     time.Time // Server-only ordering for the automation summary.
	ID          string    `json:"id"`
	Label       string    `json:"label"`
	Detail      string    `json:"detail,omitempty"`
	Destination string    `json:"destination,omitempty"`
	Connected   bool      `json:"connected,omitempty"`
	Attention   bool      `json:"attention,omitempty"`
	Path        string    `json:"path,omitempty"`
	// Shared grouping and compact badge text (Git checkouts, Project activity, Tasks).
	Group string `json:"group,omitempty"`
	Count string `json:"count,omitempty"`

	crewPanelGitRow
	crewPanelGitHubRow
	crewPanelDashboardRow
	crewPanelActivityRow
	crewPanelProjectTasksRow
}
type crewPanelSection struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	// Changed: files not committed yet across the section's repositories (Git only).
	Changed int              `json:"changed,omitempty"`
	Rows    []crewPanelRow   `json:"rows"`
	Busy    bool             `json:"busy,omitempty"`
	Stale   bool             `json:"stale,omitempty"`
	Error   string           `json:"error,omitempty"`
	Access  *crewPanelAccess `json:"access,omitempty"`
	// FileLimit: the project folder has too many files to track every reply's changes (Git only, #3878).
	FileLimit *crewPanelFileLimit `json:"file_limit,omitempty"`
	// VersionHistory: simple Git-backed save points & private online backup state for non-git or simple-mode projects (#4941).
	VersionHistory *versionHistoryStatus `json:"version_history,omitempty"`
	// shared is the dashboard's audience in the Share tree's words (the sharing section only).
	shared    string
	refreshAt time.Time // Server-only: a cached/in-flight snapshot needs one later read.
}
type crewPanelFileLimit = apicontract.CrewFileLimit
type crewPanelAccess = apicontract.CrewPanelAccess
type crewPanelAsk = apicontract.CrewPanelAsk
type crewPanelReply struct {
	Details        map[string]string `json:"details"`
	RefreshAfterMS int64             `json:"refresh_after_ms,omitempty"`
	RefreshAttempt int               `json:"refresh_attempt,omitempty"`
	RefreshNote    string            `json:"refresh_note,omitempty"`

	Project      string             `json:"project"`
	Workspace    string             `json:"workspace"`
	Busy         bool               `json:"busy"`
	MacElsewhere bool               `json:"mac_elsewhere"`
	Sections     []crewPanelSection `json:"sections"`
}
type crewPanelSource struct {
	id, title string
	allowed   bool
	noCache   bool // Cross-service permissions cannot be rechecked from the Crew record alone.
	// timeout, when set, is this section's own time limit instead of the panel's (a Git status over several repos).
	timeout    time.Duration
	refreshFor time.Duration // Successful display snapshots; current authority is still checked before and after.
	// background serves the last good snapshot at once while it is older than refreshFor and re-reads it off the
	// request, one read at a time. When coldFastWait is set, even a cold first read waits at most coldFastWait before
	// returning Busy=true while the background read populates the cache and publishes a panel update.
	background   bool
	coldFastWait time.Duration
	// stamp, when set, names the current version of everything the section shows (#3206). A snapshot taken at the
	// same stamp is reused, so the many re-reads a busy Crew's notices cause recompute only what changed; ok=false
	// (no reliable stamp) reads as before. crewPanelCacheTTL still bounds drift from a change nothing stamps.
	stamp func(context.Context) (string, bool)
	read  func(context.Context) (crewPanelSection, error)
}
type crewPanelReadError struct {
	status int
	reason string
}

type crewPanelRefreshing struct{}

func (crewPanelRefreshing) Error() string { return "workflow summary refresh already in progress" }

func (e crewPanelReadError) Error() string {
	if r := strings.TrimSpace(e.reason); r != "" {
		return r
	}
	if text := http.StatusText(e.status); text != "" {
		return text
	}
	return "Panel section unavailable"
}

func crewPanelReadErrorReason(raw []byte) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}
	var payload struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	reason := ""
	if json.Unmarshal([]byte(trimmed), &payload) == nil {
		reason = strings.TrimSpace(payload.Error)
		if reason == "" {
			reason = strings.TrimSpace(payload.Message)
		}
	} else if !strings.HasPrefix(trimmed, "<") && !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		if line, _, ok := strings.Cut(trimmed, "\n"); ok {
			reason = strings.TrimSpace(line)
		} else {
			reason = trimmed
		}
	}
	const maxLen = 160
	if len(reason) > maxLen {
		reason = strings.TrimSpace(reason[:maxLen]) + "..."
	}
	return reason
}

const crewPanelTimeout = 2 * time.Second
const crewPanelCacheTTL = 30 * time.Second

// A background section keeps its last snapshot this long, so an old one can be shown while a new one is read.
const crewPanelBackgroundKeep = 10 * time.Minute
const crewPanelCacheMaxEntries = 2000

type crewPanelCacheKey struct{ caller, project, section, authority string }
type crewPanelCached struct {
	at      time.Time
	section crewPanelSection
	stamp   string
}
type crewPanelCache struct {
	mu           sync.Mutex
	workflowRead sync.Mutex         // At most one cold workflow summary scan; never queue UI reads behind it.
	inflight     singleflight.Group // Coalesce concurrent foreground reads of the same cacheable section.
	entries      map[crewPanelCacheKey]crewPanelCached
	refreshing   map[crewPanelCacheKey]bool // Background reads in flight: at most one per section.
	denied       map[crewPanelCacheKey]time.Time
	lastSweep    time.Time
	maxEntries   int // 0 uses crewPanelCacheMaxEntries.
}

// firstDenial reports whether key's denial has not been logged in the last hour.
func (c *crewPanelCache) firstDenial(key crewPanelCacheKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.denied == nil {
		c.denied = map[crewPanelCacheKey]time.Time{}
	}
	if at, ok := c.denied[key]; ok && time.Since(at) < time.Hour {
		return false
	}
	if len(c.denied) > 10000 {
		c.denied = map[crewPanelCacheKey]time.Time{}
	}
	c.denied[key] = time.Now()
	return true
}

func (c *crewPanelCache) put(key crewPanelCacheKey, section crewPanelSection, stamp ...string) {
	c.putAt(key, section, time.Now(), stamp...)
}

func (c *crewPanelCache) putAt(key crewPanelCacheKey, section crewPanelSection, at time.Time, stamp ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[crewPanelCacheKey]crewPanelCached{}
	}
	limit := c.maxEntries
	if limit <= 0 {
		limit = crewPanelCacheMaxEntries
	}
	now := time.Now()
	if len(c.entries) >= limit || now.Sub(c.lastSweep) >= time.Minute {
		for k, v := range c.entries {
			if now.Sub(v.at) >= crewPanelBackgroundKeep {
				delete(c.entries, k)
			}
		}
		c.lastSweep = now
	}
	if _, exists := c.entries[key]; !exists {
		for len(c.entries) >= limit {
			var oldestKey crewPanelCacheKey
			var oldestAt time.Time
			first := true
			for k, v := range c.entries {
				if first || v.at.Before(oldestAt) {
					oldestKey, oldestAt, first = k, v.at, false
				}
			}
			if first {
				break
			}
			delete(c.entries, oldestKey)
		}
	}
	section.refreshAt = time.Time{}
	section.Rows = append([]crewPanelRow{}, section.Rows...)
	c.entries[key] = crewPanelCached{at, section, strings.Join(stamp, "")}
}

// stamped is the snapshot taken at stamp, while it is younger than crewPanelCacheTTL.
func (c *crewPanelCache) stamped(key crewPanelCacheKey, stamp string) (crewPanelSection, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	if !ok || stamp == "" || v.stamp != stamp || time.Since(v.at) >= crewPanelCacheTTL {
		return crewPanelSection{}, false
	}
	v.section.Rows = append([]crewPanelRow{}, v.section.Rows...)
	return v.section, true
}
func (c *crewPanelCache) previous(key crewPanelCacheKey, maximum ...time.Duration) (crewPanelSection, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	v.section.Rows = append([]crewPanelRow{}, v.section.Rows...)
	age := crewPanelCacheTTL
	if len(maximum) > 0 {
		age = maximum[0]
		v.section.refreshAt = v.at.Add(age)
	}
	return v.section, ok && time.Since(v.at) < age
}

// aged is the last snapshot and how old it is, whatever its age.
func (c *crewPanelCache) aged(key crewPanelCacheKey) (crewPanelSection, time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	if !ok {
		return crewPanelSection{}, 0, false
	}
	v.section.Rows = append([]crewPanelRow{}, v.section.Rows...)
	return v.section, time.Since(v.at), true
}

// crewPanelDirtyFastWait bounds how long a dirty background section (such as
// changes after a file edit) waits synchronously for a fresh read before
// returning the prior snapshot while the refresh completes in the background.
var crewPanelDirtyFastWait = 40 * time.Millisecond

// crewPanelColdBackgroundFastWait bounds how long a cold slow background
// section (such as multi-repo Git status right after restart) blocks the first
// panel response before returning Busy=true and completing in the background.
var crewPanelColdBackgroundFastWait = 250 * time.Millisecond

// refreshInBackground re-reads one section off the request and stores a good answer. A read already in flight for the
// section is not repeated. base carries the caller's identity but not the request's cancellation.
func (c *crewPanelCache) refreshInBackground(base context.Context, key crewPanelCacheKey, source crewPanelSource, limit time.Duration) {
	c.refreshInBackgroundNotify(base, key, source, limit)
}

// crewPanelSlowLog is the duration from which a polled panel read or background refresh is logged.
const crewPanelSlowLog = 250 * time.Millisecond

func (c *crewPanelCache) refreshInBackgroundNotify(base context.Context, key crewPanelCacheKey, source crewPanelSource, limit time.Duration) <-chan struct{} {
	c.mu.Lock()
	if c.refreshing == nil {
		c.refreshing = map[crewPanelCacheKey]bool{}
	}
	if c.refreshing[key] {
		c.mu.Unlock()
		return nil
	}
	c.refreshing[key] = true
	c.mu.Unlock()
	done := make(chan struct{})
	go func() {
		started := time.Now()
		var err error
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("background refresh panicked")
				log.Printf("[CREW_PANEL] project=%s section=%s background_refresh panic=%v", key.project, source.id, recovered)
			}
			c.mu.Lock()
			delete(c.refreshing, key)
			c.mu.Unlock()
			close(done)
			// Background refreshes repeat every few seconds: log only a failed or slow one.
			if took := time.Since(started); err != nil || took >= crewPanelSlowLog {
				reason := ""
				if err != nil {
					reason = err.Error()
				}
				log.Printf("[CREW_PANEL] project=%s section=%s background_refresh ok=%t ms=%d reason=%q", key.project, source.id, err == nil, took.Milliseconds(), reason)
			}
		}()
		ctx, cancel := context.WithTimeout(base, limit)
		defer cancel()
		var section crewPanelSection
		section, err = source.read(ctx)
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil && section.Error == "" {
			if source.id == "changes" {
				if marked, ok := crewPanelChangesDirty.Load(key.project); ok && marked.(time.Time).After(started) {
					return
				}
			}
			if source.id == "access" {
				if marked, ok := crewPanelAccessDirtyTime(); ok && marked.After(started) {
					return
				}
			}
			section.ID, section.Title = source.id, source.title
			c.mu.Lock()
			_, hadEntry := c.entries[key]
			c.mu.Unlock()
			c.putAt(key, section, started)
			if !hadEntry && key.project != "" {
				publishCrewPanelChanged(key.project)
			}
		}
	}()
	return done
}

// dropBefore forgets a snapshot taken before at, so the next read waits for a current one.
func (c *crewPanelCache) dropBefore(key crewPanelCacheKey, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.entries[key]; ok && v.at.Before(at) {
		delete(c.entries, key)
	}
}
func (c *crewPanelCache) remove(key crewPanelCacheKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

// Deadline bounds the whole fan-out, not one timeout multiplied by the number
// of sections. A timed-out reader cannot write back late or replace newer data.
func firstPositive(values ...time.Duration) time.Duration {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}
func (c *crewPanelCache) collect(ctx context.Context, key crewPanelCacheKey, sources []crewPanelSource, timeout time.Duration) []crewPanelSection {
	// The panel waits for its slowest section; each section stops at its own limit.
	longest := timeout
	for _, source := range sources {
		if source.allowed && source.timeout > longest {
			longest = source.timeout
		}
	}
	base := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(ctx, longest)
	defer cancel()
	started := time.Now()
	slowest, slowestFor := "", time.Duration(0)
	defer func() {
		// The panel is polled: log a read only when slow, with the section that made it slow (no user data).
		if took := time.Since(started); took >= crewPanelSlowLog {
			log.Printf("[CREW_PANEL] project=%s total_ms=%d slowest=%s slowest_ms=%d", key.project, took.Milliseconds(), slowest, slowestFor.Milliseconds())
		}
	}()
	type result struct {
		index   int
		section crewPanelSection
		err     error
		took    time.Duration
	}
	results := make(chan result, len(sources))
	out := make([]crewPanelSection, len(sources))
	stamps := make([]string, len(sources))
	pending := map[int]bool{}
	for i, source := range sources {
		out[i] = crewPanelSection{ID: source.id, Title: source.title, Rows: []crewPanelRow{}}
		k := key
		k.section = source.id
		if !source.allowed {
			c.remove(k)
			continue
		}
		if !source.noCache && source.stamp != nil {
			if stamp, ok := source.stamp(ctx); ok {
				if same, found := c.stamped(k, stamp); found {
					out[i] = same
					continue
				}
				stamps[i] = stamp
			}
		}
		var dirtyFallback *crewPanelSection
		if !source.noCache && source.refreshFor > 0 {
			if source.id == "changes" {
				if marked, ok := crewPanelChangesDirty.Load(key.project); ok && source.background {
					if old, age, held := c.aged(k); held && age < crewPanelBackgroundKeep {
						old.refreshAt = time.Time{}
						dirtyFallback = &old
					}
					c.dropBefore(k, marked.(time.Time))
				}
			}
			if source.id == "access" {
				if marked, ok := crewPanelAccessDirtyTime(); ok {
					c.dropBefore(k, marked)
				}
			}
			if previous, found := c.previous(k, source.refreshFor); found {
				if source.background {
					// Background sections (such as Git status) refresh off-request when stale
					// and must not ask browsers to schedule trailing refresh_after_ms timers.
					previous.refreshAt = time.Time{}
				}
				out[i] = previous
				continue
			}
			if source.background && dirtyFallback == nil {
				// Older than refreshFor but still held: show it now and read the new one in the background.
				if old, age, held := c.aged(k); held && age < crewPanelBackgroundKeep {
					old.refreshAt = time.Time{}
					out[i] = old
					c.refreshInBackground(base, k, source, firstPositive(source.timeout, timeout))
					continue
				}
			}
		}
		if dirtyFallback != nil {
			fallback := *dirtyFallback
			pending[i] = true
			go func(i int, source crewPanelSource, secKey crewPanelCacheKey, fallback crewPanelSection) {
				began := time.Now()
				done := c.refreshInBackgroundNotify(base, secKey, source, firstPositive(source.timeout, timeout))
				if done != nil && crewPanelDirtyFastWait > 0 {
					timer := time.NewTimer(crewPanelDirtyFastWait)
					select {
					case <-done:
						timer.Stop()
						if fresh, found := c.previous(secKey, source.refreshFor); found {
							fresh.refreshAt = time.Time{}
							results <- result{i, fresh, nil, time.Since(began)}
							return
						}
					case <-timer.C:
					case <-ctx.Done():
						timer.Stop()
					}
				}
				results <- result{i, fallback, nil, time.Since(began)}
			}(i, source, k, fallback)
			continue
		}
		if !source.noCache && source.background && source.coldFastWait > 0 {
			pending[i] = true
			go func(i int, source crewPanelSource, secKey crewPanelCacheKey) {
				began := time.Now()
				done := c.refreshInBackgroundNotify(base, secKey, source, firstPositive(source.timeout, timeout))
				if done != nil {
					timer := time.NewTimer(source.coldFastWait)
					select {
					case <-done:
						timer.Stop()
						if fresh, found := c.previous(secKey, source.refreshFor); found {
							fresh.refreshAt = time.Time{}
							results <- result{i, fresh, nil, time.Since(began)}
							return
						}
					case <-timer.C:
					case <-ctx.Done():
						timer.Stop()
					}
				}
				results <- result{i, crewPanelSection{ID: source.id, Title: source.title, Busy: true, Rows: []crewPanelRow{}}, nil, time.Since(began)}
			}(i, source, k)
			continue
		}
		pending[i] = true
		go func(i int, source crewPanelSource) {
			limit := timeout
			if source.timeout > 0 {
				limit = source.timeout
			}
			sourceCtx, done := context.WithTimeout(ctx, limit)
			defer done()
			began := time.Now()
			var section crewPanelSection
			var err error
			defer func() {
				if recovered := recover(); recovered != nil {
					log.Printf("[CREW_PANEL] project=%s section=%s result=panic reason=%v", key.project, source.id, recovered)
					section = crewPanelSection{}
					err = fmt.Errorf("panel section %s panicked", source.id)
				}
				results <- result{i, section, err, time.Since(began)}
			}()
			if source.id == "workflow" {
				if c.workflowRead.TryLock() {
					defer c.workflowRead.Unlock()
					section, err = source.read(sourceCtx)
				} else {
					err = crewPanelRefreshing{}
				}
			} else if source.noCache {
				section, err = source.read(sourceCtx)
			} else {
				sfKey := key.caller + "\x00" + key.project + "\x00" + source.id + "\x00" + key.authority
				ch := c.inflight.DoChan(sfKey, func() (any, error) {
					readCtx, readDone := context.WithTimeout(base, limit)
					defer readDone()
					var s crewPanelSection
					var readErr error
					func() {
						defer func() {
							if recovered := recover(); recovered != nil {
								log.Printf("[CREW_PANEL] project=%s section=%s result=panic reason=%v", key.project, source.id, recovered)
								s = crewPanelSection{}
								readErr = fmt.Errorf("panel section %s panicked", source.id)
							}
						}()
						s, readErr = source.read(readCtx)
					}()
					if readErr == nil && readCtx.Err() != nil {
						readErr = readCtx.Err()
					}
					return s, readErr
				})
				select {
				case res := <-ch:
					if res.Err != nil {
						err = res.Err
					} else if got, ok := res.Val.(crewPanelSection); ok {
						section = got
						section.Rows = append([]crewPanelRow{}, section.Rows...)
					}
				case <-sourceCtx.Done():
					err = sourceCtx.Err()
				}
			}
			if err == nil && sourceCtx.Err() != nil {
				err = sourceCtx.Err()
			}
		}(i, source)
	}
	finish := func(i int, section crewPanelSection, err error) {
		k := key
		k.section = sources[i].id
		if err == nil {
			section.ID, section.Title = sources[i].id, sources[i].title
			if section.Rows == nil {
				section.Rows = []crewPanelRow{}
			}
			if section.Error == "" && !sources[i].noCache {
				c.put(k, section, stamps[i])
			}
			out[i] = section
		} else {
			denied, ok := err.(crewPanelReadError)
			if ok && denied.status >= 400 && denied.status < 500 {
				// Not this caller's to see (a Run person and the owner's GitHub): a settled answer, not a failure. The
				// section shows nothing and no "Try again"; every panel read re-checks it, so log the denial once per
				// caller and section, not on every read (83 lines in 40 minutes, 18 Nov).
				c.remove(k)
				if c.firstDenial(k) {
					log.Printf("[CREW_PANEL] project=%s section=%s result=denied status=%d reason=%q", key.project, sources[i].id, denied.status, denied.Error())
				}
				out[i] = crewPanelSection{ID: sources[i].id, Title: sources[i].title, Rows: []crewPanelRow{}}
				delete(pending, i)
				return
			}
			// Which section shows "Try again", and why: the panel answer alone could not tell (5 Nov, a server Crew).
			log.Printf("[CREW_PANEL] project=%s section=%s result=failed status=%d reason=%q", key.project, sources[i].id, denied.status, err)
			if sources[i].noCache {
				c.remove(k)
			} else if old, found := c.previous(k); found {
				// A slow refresh keeps the last good answer, marked stale, rather than asking to try again.
				out[i] = old
				out[i].Stale = true
				if sources[i].id == "workflow" {
					out[i].refreshAt = time.Now().Add(2 * time.Second)
				}
				delete(pending, i)
				return
			}
			if _, refreshing := err.(crewPanelRefreshing); refreshing {
				out[i].Rows = []crewPanelRow{{ID: "workflow:loading", Label: "Loading"}}
				out[i].refreshAt = time.Now().Add(100 * time.Millisecond)
			} else {
				out[i].Error = "Could not refresh. Try again."
			}
		}
		delete(pending, i)
	}
	for len(pending) > 0 {
		select {
		case result := <-results:
			if result.took > slowestFor {
				slowest, slowestFor = sources[result.index].id, result.took
			}
			finish(result.index, result.section, result.err)
		case <-ctx.Done():
			for i := range pending {
				finish(i, crewPanelSection{}, ctx.Err())
			}
		}
	}
	// A section this place or person cannot have is left out, so the menu shows no row for it (owner, 19 Nov: no
	// Webhooks row on the Mac, where webhooks cannot be reached).
	shown := out[:0]
	for i, section := range out {
		if sources[i].allowed {
			shown = append(shown, section)
		}
	}
	return shown
}

// PLAT-746-513: a connected live feed does not poll. A notification inside the
// snapshot window therefore needs one server-directed trailing read. Loading
// backs off; stale errors never retry faster than two seconds. Five attempts
// stop without another timer, retaining the snapshot and a plain next step.
func applyCrewPanelRefresh(out *crewPanelReply, rawAttempt string) {
	var next time.Time
	var floor time.Duration
	for _, section := range out.Sections {
		if !section.refreshAt.IsZero() && section.Stale {
			floor = 2 * time.Second
		}
		if !section.refreshAt.IsZero() && (next.IsZero() || section.refreshAt.Before(next)) {
			next = section.refreshAt
		}
	}
	if next.IsZero() {
		return
	}
	attempt, err := strconv.Atoi(rawAttempt)
	if err != nil || attempt < 0 {
		attempt = 0
	}
	if attempt >= 4 {
		out.RefreshAttempt = 4
		out.RefreshNote = "Still updating. Select Retry to check again."
		return
	}
	minimum := [...]time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second}
	delay := time.Until(next)
	if delay < floor {
		delay = floor
	}
	if delay < minimum[attempt] {
		delay = minimum[attempt]
	}
	out.RefreshAfterMS = int64((delay + time.Millisecond - 1) / time.Millisecond)
	out.RefreshAttempt = attempt + 1
}

// Authorization is read both before fan-out and before exposing any result,
// including a cached one. Changes to the caller's role or Crew selections get a
// different cache key. Scoped tool tokens use the ordinary detail APIs.
func (api *StreamingAPI) crewPanelScope(r *http.Request, project string) (crewProjectBinding, productProjectManifest, string, bool) {
	claims := GetUserFromContext(r.Context())
	if !websiteDeviceClaims(claims) || !externalWorkspaceAllowed(claims) {
		return crewProjectBinding{}, productProjectManifest{}, "", false
	}
	binding, doc, ok := api.resolveExternalWorkspace(r.Context(), claims, project)
	if !ok {
		return binding, doc, "", false
	}
	team, _ := readCrewTeam(project)
	authority, _ := json.Marshal([]any{binding.OwnerID, binding.OwnedByCaller, userAccessForClaims(claims), doc, team.On, team.People})
	return binding, doc, crewTransferDigest(string(authority)), true
}
func (api *StreamingAPI) handleCrewPanel(w http.ResponseWriter, r *http.Request) {
	project := mux.Vars(r)["project"]
	binding, _, authority, ok := api.crewPanelScope(r, project)
	if !ok {
		externalError(w, 403, "forbidden", "Open a project you can use.")
		return
	}
	workspace := binding.Binding.WorkspacePath
	sources := api.crewPanelSources(r, project, workspace, binding)
	key := crewPanelCacheKey{caller: GetUserIDFromContext(r.Context()), project: project, authority: authority}
	sections := api.crewPanels.collect(r.Context(), key, sources, crewPanelTimeout)
	_, _, current, allowed := api.crewPanelScope(r, project)
	if !allowed || current != authority {
		externalError(w, 409, "panel_changed", "Project access changed. Refresh this project.")
		return
	}
	out := crewPanelReply{Project: project, Workspace: workspace, Sections: sections, Details: map[string]string{}}
	applyCrewPanelRefresh(&out, r.URL.Query().Get("refresh_attempt"))
	api.activeSessionsMux.RLock()
	for _, session := range api.activeSessions {
		if session.WorkspacePath == workspace && (session.Status == "running" || session.Status == "pending") {
			out.Busy = true
			break
		}
	}
	api.activeSessionsMux.RUnlock()
	if crewTeamSyncActive(project) {
		out.Busy = true
	}
	for _, section := range sections {
		out.Busy = out.Busy || section.Busy
		if section.Access != nil {
			out.MacElsewhere = !IsLocalMode() && (section.Access.Place == "mac" || section.Access.Place == "mac_off")
		}
	}
	// Access wording includes sharing only when the tree has no richer line.
	sharing := ""
	for _, section := range sections {
		if section.ID == "sharing" && section.Error == "" {
			sharing = section.Detail
		}
	}
	for i := range out.Sections {
		section := &out.Sections[i]
		if section.Access != nil && section.Access.Place != "offline" && section.Access.Summary == "" && len(section.Access.Tree) == 0 && sharing != "" {
			section.Detail = strings.Trim(section.Detail+" · "+sharing, " ·")
		}
	}
	crewPanelDashboardLine(out.Sections)
	out.Details = crewPanelDetails(sections)
	w.Header().Set("Cache-Control", "no-store")
	externalJSON(w, out)
}

// crewPanelDashboardLine adds the project's Artifacts line to the Online tree, counted from the panel's own dashboards
// read: Artifacts and motion pages, the ones the Artifacts page lists. Live dashboards are in the left menu.
func crewPanelDashboardLine(sections []crewPanelSection) {
	var access *crewPanelAccess
	accessAt := -1
	listed, artifacts := false, 0
	for i := range sections {
		switch s := &sections[i]; s.ID {
		case "access":
			access, accessAt = s.Access, i
		case "dashboards":
			listed = s.Error == ""
			for _, row := range s.Rows {
				if row.Artifact || row.Motion {
					artifacts++
				}
			}
		}
	}
	if access == nil || !listed {
		return
	}
	// A copy: the cached section shares its Access, and adding the line in place would add it again on every read.
	shown := *access
	shown.Tree = crewAccessWithDashboard(access.Tree, crewAccessDashboardLine(artifacts))
	sections[accessAt].Access = &shown
}

func crewPanelRead(r *http.Request, handler http.HandlerFunc, method, route string, vars map[string]string, query url.Values, body, out any) error {
	status, raw := scheduleHandler(r, handler, method, route, vars, query, body)
	if status < 200 || status >= 300 {
		return crewPanelReadError{status: status, reason: crewPanelReadErrorReason(raw)}
	}
	if err := r.Context().Err(); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func crewPanelCount(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
func crewPanelName(root, workspace string) string {
	if root == "" {
		root = workspace
	}
	return path.Base(root)
}

// crewPanelAutomationLine is one kind's summary line in the menu: how many are on, how many paused, whether one is
// running now, and when the next scheduled run is ("2 on · 1 paused · next 9 Nov 09:00 IST").
func crewPanelAutomationLine(rows []crewPanelRow) string {
	on, paused, running := 0, 0, 0
	var next *crewPanelRow
	now := time.Now()
	for i := range rows {
		row := &rows[i]
		status, _, _ := strings.Cut(row.Detail, " · ")
		if status == "Paused" || status == "Completed" {
			paused++
		} else {
			on++
		}
		if status == "Running now" {
			running++
		}
		if row.nextRun.After(now) && (next == nil || row.nextRun.Before(next.nextRun)) {
			next = row
		}
	}
	parts := []string{}
	if on > 0 {
		parts = append(parts, fmt.Sprintf("%d on", on))
	}
	if paused > 0 {
		parts = append(parts, fmt.Sprintf("%d paused", paused))
	}
	if running > 0 {
		parts = append(parts, "running now")
	}
	if next != nil {
		parts = append(parts, "next "+strings.TrimPrefix(next.Detail, "Next · "))
	}
	return strings.Join(parts, " · ")
}

// crewPanelAgo says how long ago in plain words ("just now", "5 min ago", "2h ago", "3d ago").
func crewPanelAgo(since time.Duration) string {
	switch {
	case since < time.Minute:
		return "just now"
	case since < time.Hour:
		return fmt.Sprintf("%d min ago", int(since.Minutes()))
	case since < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(since.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(since.Hours()/24))
}

// crewPanelWorkflowLine is the workflow's line: where it runs, then its newest run ("Local · last run finished 2h
// ago"). No counts. A workflow that never ran says only where it runs (owner, 19 Nov: "not run yet" made no sense;
// show local / online instead). folders arrive newest first.
func crewPanelWorkflowLine(folders []RunFolderInfo, now time.Time) string {
	parts := []string{"Online"}
	if IsLocalMode() {
		parts[0] = "Local"
	}
	if len(folders) == 0 || folders[0].Metadata == nil {
		return parts[0]
	}
	meta := folders[0].Metadata
	at, _ := runFolderTime(folders[0])
	if meta.CompletedAt != nil {
		at = *meta.CompletedAt
	}
	when := ""
	if !at.IsZero() {
		when = " " + crewPanelAgo(now.Sub(at))
	}
	switch meta.Status {
	case "running":
		parts = append(parts, "running now")
	case "completed":
		parts = append(parts, "last run finished"+when)
	case "failed":
		parts = append(parts, "last run failed"+when)
	case "canceled":
		parts = append(parts, "last run canceled"+when)
	}
	return strings.Join(parts, " · ")
}

// crewPanelInboxRow is the Crew's incoming-email row: "On · N messages this week" or "Off".
// The access checks are agentEmailCrew's and agentEmailInboxResult's, not repeated here.
func (api *StreamingAPI) crewPanelInboxRow(ctx context.Context, workspace string) (crewPanelRow, error) {
	row := crewPanelRow{ID: "inbox", Label: "Inbox", Destination: "schedules:email", Detail: "Off"}
	_, enabled, err := api.agentEmailCrew(ctx, workspace)
	if err != nil {
		return row, err
	}
	if !enabled {
		return row, nil
	}
	row.Connected = true
	out, err := api.agentEmailInboxResult(ctx, map[string]interface{}{"workspace_path": workspace, "recent": true})
	if err != nil {
		// On, but the owner's Gmail is not ready: say so instead of failing the whole menu.
		row.Detail, row.Attention = "On · needs a Gmail account", true
		return row, nil
	}
	result, _ := out.(map[string]any)
	if inbox, _ := result["inbox"].(gmailinbound.Inbox); inbox.ID == "" {
		// The inbox could not be provisioned (no Gmail for the owner yet): the page still answers, so say so here too.
		row.Detail, row.Attention = "On · inbox setup failed", true
		if missing, _ := result["gmail_missing"].(bool); missing {
			row.Detail = "On · needs a Gmail account"
		}
		return row, nil
	}
	page, _ := result["mail"].(gmailinbound.Page)
	week := 0
	for _, item := range page.Messages {
		if item.ReceivedAt > time.Now().Add(-7*24*time.Hour).UnixMilli() {
			week++
		}
	}
	count := crewPanelCount(week, "message")
	if page.HasMore && week == len(page.Messages) {
		count = fmt.Sprintf("%d+ messages", week)
	}
	// The address is on the Inbox page; the menu line stays short (approved mock, 8 Nov).
	row.Detail = "On · " + count + " this week"
	return row, nil
}

func crewPanelDetails(sections []crewPanelSection) map[string]string {
	details := map[string]string{}
	groups := map[string][]crewPanelRow{}
	automations := []crewPanelRow{}
	workflows := []crewPanelRow{}
	for _, section := range sections {
		for _, row := range section.Rows {
			if section.ID == "workflow" && row.Destination == "workflow" {
				workflows = append(workflows, row)
				continue
			}
			// Incoming email is listed under Automations always, but counts as one only while it is on.
			if row.Destination == "schedules:email" {
				details[row.Destination] = row.Detail
				if row.Connected {
					automations = append(automations, row)
				}
				continue
			}
			// Classification comes from the server section. A workflow timer
			// still opens its Workflow page, but is counted as a timer.
			destination := row.Destination
			switch section.ID {
			case "schedules":
				destination = "schedules:schedules"
			case "webhooks":
				destination = "schedules:triggers"
			case "watchers":
				// A Watcher is a kind of schedule (owner, 19 Nov): it is counted and summed up in the Schedules line.
				destination = "schedules:schedules"
			}
			groups[destination] = append(groups[destination], row)
			if strings.HasPrefix(destination, "schedules:") {
				automations = append(automations, row)
			}
		}
	}
	for destination, rows := range groups {
		// The left menu's Automations group lists one row per kind (Schedules, Watchers, Webhooks) with a plain summary.
		if strings.HasPrefix(destination, "schedules:") {
			details[destination] = crewPanelAutomationLine(rows)
			continue
		}
		if !strings.HasPrefix(destination, "mcp:") {
			continue
		}
		connected, attention := 0, 0
		for _, row := range rows {
			if row.Connected {
				connected++
			}
			if row.Attention {
				attention++
			}
		}
		label := "Not connected"
		if connected > 0 {
			label = "Connected"
		} else if attention > 0 {
			label = "Needs attention"
		}
		if len(rows) > 1 || destination == "mcp:connected" {
			label = fmt.Sprintf("%d connected", connected)
			if attention > 0 {
				label += fmt.Sprintf(" · %d need attention", attention)
			}
		}
		details[destination] = label
	}
	// A kind whose lists loaded and are empty says so, instead of showing nothing; Watchers belong to Schedules.
	for _, kind := range []struct {
		destination string
		sections    []string
	}{{"schedules:schedules", []string{"schedules", "watchers"}}, {"schedules:triggers", []string{"webhooks"}}} {
		if _, has := details[kind.destination]; has {
			continue
		}
		for _, section := range sections {
			if !slices.Contains(kind.sections, section.ID) {
				continue
			}
			if section.Error != "" {
				details[kind.destination] = "Could not load"
				break
			}
			details[kind.destination] = "None yet"
		}
	}
	// The Connections row's one line: how many are on, from the rows above.
	connectedCount, attentionCount := 0, 0
	for _, section := range sections {
		for _, row := range section.Rows {
			if !strings.HasPrefix(row.Destination, "mcp:") {
				continue
			}
			if row.Connected {
				connectedCount++
			}
			if row.Attention {
				attentionCount++
			}
		}
	}
	// No total (owner, 9 Nov): the icons already show what is connected; the line only says what needs a person.
	details["connections"] = "None yet"
	switch {
	case attentionCount > 0:
		details["connections"] = fmt.Sprintf("%d need%s attention", attentionCount, map[bool]string{true: "s", false: ""}[attentionCount == 1])
	case connectedCount > 0:
		details["connections"] = "All connected"
	}
	if _, ok := details["mcp:connected"]; !ok {
		for _, section := range sections {
			if section.ID == "connections" {
				if section.Error != "" {
					details["mcp:connected"] = "Unavailable"
				} else {
					details["mcp:connected"] = "0 connected"
				}
			}
		}
	}
	// The Workflow row says what it holds like its siblings (owner, 11 Nov: a blank row looked broken).
	switch {
	case len(workflows) == 0:
		details["workflow"] = "None yet"
	case workflows[0].Detail != "":
		details["workflow"] = workflows[0].Detail
	default:
		details["workflow"] = "Ready"
	}
	// A webhook always starts a workflow (owner, 19 Nov: "webhooks to be combined with workflows"): the Workflow line
	// says how many there are, and they are kept on the workflow's Starts tab, not as a row of their own.
	for _, section := range sections {
		if section.ID == "webhooks" && len(workflows) > 0 && len(section.Rows) > 0 {
			details["workflow"] += fmt.Sprintf(" · %d webhook%s", len(section.Rows), map[bool]string{true: "", false: "s"}[len(section.Rows) == 1])
		}
	}
	if len(automations) == 1 {
		details["automations"] = automations[0].Detail
	} else if len(automations) > 1 {
		details["automations"] = fmt.Sprint(len(automations))
		var next *crewPanelRow
		now := time.Now()
		for i := range automations {
			row := &automations[i]
			if row.nextRun.After(now) && (next == nil || row.nextRun.Before(next.nextRun)) {
				next = row
			}
		}
		if next != nil {
			details["automations"] += " · " + next.Detail
		}
	}
	return details
}
