package server

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	sshProxyOpProjectList   = "project_list"
	sshProxyOpChatTurnStart = "chat_turn_start"
	sshProxyOpFileRead      = "file_read"
	sshProxyOpEventsRead    = "events_read"
	sshProxyOpOther         = "other"
)

type sshProxyLatencyKey struct {
	connection string
	op         string
}

type sshProxyLatencyBucket struct {
	count     int
	timeouts  int
	errors5xx int
	cacheHits int
	durations []time.Duration
	next      int
	max       time.Duration
}

type sshProxyLatencySummary struct {
	Connection string
	Op         string
	Count      int
	Timeouts   int
	Errors5xx  int
	CacheHits  int
	P50        time.Duration
	P95        time.Duration
	Max        time.Duration
}

// sshProxyLatencyStats keeps a bounded latency sample per (SSH connection, op)
// so logs report real tunnel p50/p95/max and timeout counts on the periodic
// summary cadence without per-poll log lines or hostnames/IPs.
type sshProxyLatencyStats struct {
	mu      sync.Mutex
	buckets map[sshProxyLatencyKey]*sshProxyLatencyBucket
}

var sshProxyLatency = newSSHProxyLatencyStats()

func newSSHProxyLatencyStats() *sshProxyLatencyStats {
	return &sshProxyLatencyStats{buckets: map[sshProxyLatencyKey]*sshProxyLatencyBucket{}}
}

func classifySSHProxyOp(method, path string) string {
	m := strings.ToUpper(strings.TrimSpace(method))
	p := strings.TrimSpace(path)
	if (m == http.MethodPost && p == "/api/workspaces") || (m == http.MethodGet && p == "/api/workflows/manifests") {
		return sshProxyOpProjectList
	}
	if m == http.MethodPost && (p == "/api/query" || (strings.HasPrefix(p, "/api/agent-profiles/") && strings.HasSuffix(p, "/query"))) {
		return sshProxyOpChatTurnStart
	}
	if m == http.MethodGet || m == http.MethodHead {
		switch {
		case p == "/api/documents" || strings.HasPrefix(p, "/api/documents/") ||
			p == "/api/workspace-snapshots" ||
			p == "/api/crew-code-files" || p == "/api/crew-run-files" || p == "/api/crew-script-file" ||
			p == "/api/external/v1/files/content" ||
			(strings.HasPrefix(p, "/api/sessions/") && (strings.HasSuffix(p, "/file") || strings.HasSuffix(p, "/changes"))) ||
			(strings.HasPrefix(p, "/api/crew-teams/") && strings.HasSuffix(p, "/files")) ||
			(strings.HasPrefix(p, "/api/agent-profiles/") && (strings.HasSuffix(p, "/files") || strings.HasSuffix(p, "/file"))):
			return sshProxyOpFileRead
		case p == "/api/poll-events" || p == "/api/external/v1/agents/events" ||
			strings.HasPrefix(p, "/api/chat-history/sessions/") ||
			(strings.HasPrefix(p, "/api/sessions/") && (strings.HasSuffix(p, "/events") || strings.HasSuffix(p, "/helper-events"))) ||
			(strings.HasPrefix(p, "/api/terminals/") && strings.HasSuffix(p, "/events")) ||
			(strings.HasPrefix(p, "/api/crew-teams/") && strings.HasSuffix(p, "/events")):
			return sshProxyOpEventsRead
		}
	}
	return sshProxyOpOther
}

func isSSHProxyLongLivedStream(r *http.Request, path string, streamUpgrade bool) bool {
	if streamUpgrade {
		return true
	}
	if r != nil && strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
		return true
	}
	return path == "/api/live" || strings.HasSuffix(path, "/stream") || path == "/api/external/v1/agents/events"
}

func isSSHProxyTimeout(err error, status int) bool {
	if status == http.StatusGatewayTimeout {
		return true
	}
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded")
}

func (s *sshProxyLatencyStats) record(connID, op string, status int, d time.Duration, timedOut bool) {
	connID = strings.TrimSpace(connID)
	if connID == "" {
		return
	}
	if op == "" {
		op = sshProxyOpOther
	}
	if d < 0 {
		d = 0
	}
	key := sshProxyLatencyKey{connection: connID, op: op}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.buckets[key]
	if b == nil {
		b = &sshProxyLatencyBucket{}
		s.buckets[key] = b
	}
	b.count++
	if timedOut {
		b.timeouts++
	}
	if status >= http.StatusInternalServerError || (status == 0 && timedOut) {
		b.errors5xx++
	}
	if d > b.max {
		b.max = d
	}
	if len(b.durations) < apiLatencySampleCap {
		b.durations = append(b.durations, d)
	} else {
		b.durations[b.next] = d
		b.next = (b.next + 1) % apiLatencySampleCap
	}
}

func (s *sshProxyLatencyStats) recordCacheHit(connID, op string) {
	connID = strings.TrimSpace(connID)
	if connID == "" {
		return
	}
	if op == "" {
		op = sshProxyOpOther
	}
	key := sshProxyLatencyKey{connection: connID, op: op}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.buckets[key]
	if b == nil {
		b = &sshProxyLatencyBucket{}
		s.buckets[key] = b
	}
	b.cacheHits++
}

func (s *sshProxyLatencyStats) drain() []sshProxyLatencySummary {
	s.mu.Lock()
	buckets := s.buckets
	s.buckets = map[sshProxyLatencyKey]*sshProxyLatencyBucket{}
	s.mu.Unlock()
	if len(buckets) == 0 {
		return nil
	}
	out := make([]sshProxyLatencySummary, 0, len(buckets))
	for key, b := range buckets {
		sorted := append([]time.Duration(nil), b.durations...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		out = append(out, sshProxyLatencySummary{
			Connection: key.connection,
			Op:         key.op,
			Count:      b.count,
			Timeouts:   b.timeouts,
			Errors5xx:  b.errors5xx,
			CacheHits:  b.cacheHits,
			P50:        percentile(sorted, 0.50),
			P95:        percentile(sorted, 0.95),
			Max:        b.max,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Connection != out[j].Connection {
			return out[i].Connection < out[j].Connection
		}
		return out[i].Op < out[j].Op
	})
	return out
}

func logSSHProxyLatencySummary(window time.Duration, items []sshProxyLatencySummary) {
	for _, item := range items {
		log.Printf("[SSH_PROXY_LATENCY] connection=%s op=%s window=%s n=%d p50=%dms p95=%dms max=%dms timeouts=%d err5xx=%d cache_hit=%d",
			item.Connection, item.Op, window, item.Count,
			item.P50.Milliseconds(), item.P95.Milliseconds(), item.Max.Milliseconds(),
			item.Timeouts, item.Errors5xx, item.CacheHits)
	}
}
