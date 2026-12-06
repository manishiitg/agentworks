package crewroot

import (
	"context"
	"log"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type resolverContextKey struct{}

type readResolverScope struct {
	docs     string
	once     sync.Once
	resolver *Resolver
	err      error
}

// WithReadResolver attaches a fresh, lazily-initialized, read-only Resolver
// scoped strictly to one request or single background pass. Callers must NEVER
// attach this to a long-lived SSE/WebSocket stream context.
func WithReadResolver(ctx context.Context, docs string) context.Context {
	if ctx == nil || docs == "" {
		return ctx
	}
	return context.WithValue(ctx, resolverContextKey{}, &readResolverScope{docs: filepath.Clean(docs)})
}

// EnsureReadResolver reuses an existing read-only Resolver scope in ctx when it
// matches docs, or attaches a new per-pass scope otherwise.
func EnsureReadResolver(ctx context.Context, docs string) context.Context {
	if ctx == nil || docs == "" {
		return ctx
	}
	cleanDocs := filepath.Clean(docs)
	if scope, ok := ctx.Value(resolverContextKey{}).(*readResolverScope); ok && scope != nil && scope.docs == cleanDocs {
		return ctx
	}
	return WithReadResolver(ctx, cleanDocs)
}

// WithoutReadResolver detaches any inherited request-scoped Resolver so a
// long-lived stream or detached goroutine never retains a request's Resolver.
func WithoutReadResolver(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	return context.WithValue(ctx, resolverContextKey{}, (*readResolverScope)(nil))
}

// ReadResolverForContext returns the request-scoped read-only Resolver if ctx
// carries one for docs, or constructs a fresh single-call NewReadResolver(docs).
// The boolean reports whether a request-scoped Resolver was reused.
func ReadResolverForContext(ctx context.Context, docs string) (*Resolver, bool, error) {
	if ctx != nil && docs != "" {
		cleanDocs := filepath.Clean(docs)
		if scope, ok := ctx.Value(resolverContextKey{}).(*readResolverScope); ok && scope != nil && scope.docs == cleanDocs {
			scope.once.Do(func() {
				scope.resolver, scope.err = NewReadResolver(scope.docs)
			})
			if scope.err != nil {
				return nil, true, scope.err
			}
			crewrootMetrics.hoistedCalls.Add(1)
			return scope.resolver, true, nil
		}
	}
	q, err := NewReadResolver(docs)
	return q, false, err
}

// MetricsSnapshot holds cumulative counters for testing and batch logging.
type MetricsSnapshot struct {
	Resolves         int64
	HoistedCalls     int64
	RootsLoaded      int64
	RootsReused      int64
	UnchangedChecked int64
	UnchangedReused  int64
	ReadOnlyResolves int64
}

var crewrootMetrics struct {
	resolves         atomic.Int64
	hoistedCalls     atomic.Int64
	rootsLoaded      atomic.Int64
	rootsReused      atomic.Int64
	unchangedChecked atomic.Int64
	unchangedReused  atomic.Int64
	readOnlyResolves atomic.Int64

	logMu       sync.Mutex
	lastLog     time.Time
	lastSnap    MetricsSnapshot
}

// SnapshotMetrics returns current cumulative crewroot resolution counters.
func SnapshotMetrics() MetricsSnapshot {
	return MetricsSnapshot{
		Resolves:         crewrootMetrics.resolves.Load(),
		HoistedCalls:     crewrootMetrics.hoistedCalls.Load(),
		RootsLoaded:      crewrootMetrics.rootsLoaded.Load(),
		RootsReused:      crewrootMetrics.rootsReused.Load(),
		UnchangedChecked: crewrootMetrics.unchangedChecked.Load(),
		UnchangedReused:  crewrootMetrics.unchangedReused.Load(),
		ReadOnlyResolves: crewrootMetrics.readOnlyResolves.Load(),
	}
}

func maybeLogCrewrootBatch() {
	now := time.Now()
	crewrootMetrics.logMu.Lock()
	if crewrootMetrics.lastLog.IsZero() {
		crewrootMetrics.lastLog = now
		crewrootMetrics.lastSnap = SnapshotMetrics()
		crewrootMetrics.logMu.Unlock()
		return
	}
	if now.Sub(crewrootMetrics.lastLog) < time.Minute {
		crewrootMetrics.logMu.Unlock()
		return
	}
	cur := SnapshotMetrics()
	prev := crewrootMetrics.lastSnap
	crewrootMetrics.lastLog = now
	crewrootMetrics.lastSnap = cur
	crewrootMetrics.logMu.Unlock()

	resolves := cur.Resolves - prev.Resolves
	if resolves <= 0 {
		return
	}
	log.Printf("[CREWROOT] event=resolve_batch resolves=%d hoisted_calls=%d roots_loaded=%d roots_reused=%d unchanged_checked=%d unchanged_reused=%d read_only=%d",
		resolves,
		cur.HoistedCalls-prev.HoistedCalls,
		cur.RootsLoaded-prev.RootsLoaded,
		cur.RootsReused-prev.RootsReused,
		cur.UnchangedChecked-prev.UnchangedChecked,
		cur.UnchangedReused-prev.UnchangedReused,
		cur.ReadOnlyResolves-prev.ReadOnlyResolves,
	)
}
