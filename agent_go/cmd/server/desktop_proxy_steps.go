package server

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http/httptrace"
	"regexp"
	"sync"
	"time"
)

// desktopProxySlowAfter is when a proxied read to a paired server or SSH machine counts as slow enough to log where its
// time went. Team health 19 Dec: 177 of 373 slow Team-tab reads through the server connection hit the 6 s header
// limit while the server answered that route in under 135 ms, and the log could not say which step waited.
var desktopProxySlowAfter = time.Second

// desktopProxySteps records the connection steps of one proxied request (httptrace). Only durations, the connection
// ID, the path (IDs only) and booleans are logged; never headers, tokens or bodies.
type desktopProxySteps struct {
	mu                                              sync.Mutex
	began                                           time.Time
	gotConn, dnsStart, dnsDone, connStart, connDone time.Time
	tlsStart, tlsDone, wrote, firstByte             time.Time
	reused, wasIdle                                 bool
}

func traceDesktopProxy(ctx context.Context) (context.Context, *desktopProxySteps) {
	s := &desktopProxySteps{began: time.Now()}
	set := func(t *time.Time) {
		s.mu.Lock()
		if t.IsZero() {
			*t = time.Now()
		}
		s.mu.Unlock()
	}
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			s.mu.Lock()
			s.gotConn, s.reused, s.wasIdle = time.Now(), info.Reused, info.WasIdle
			s.mu.Unlock()
		},
		DNSStart:             func(httptrace.DNSStartInfo) { set(&s.dnsStart) },
		DNSDone:              func(httptrace.DNSDoneInfo) { set(&s.dnsDone) },
		ConnectStart:         func(string, string) { set(&s.connStart) },
		ConnectDone:          func(string, string, error) { set(&s.connDone) },
		TLSHandshakeStart:    func() { set(&s.tlsStart) },
		TLSHandshakeDone:     func(tls.ConnectionState, error) { set(&s.tlsDone) },
		WroteRequest:         func(httptrace.WroteRequestInfo) { set(&s.wrote) },
		GotFirstResponseByte: func() { set(&s.firstByte) },
	}
	return httptrace.WithClientTrace(ctx, trace), s
}

var desktopProxyPathIDs = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[0-9a-fA-F]{24,}`)

// logIfSlow writes one [CREW_CONNECTION] event=proxy_steps line when the request took desktopProxySlowAfter or more,
// or failed on a timeout, at most once a minute per connection and route. A step that did not happen is -1.
func (s *desktopProxySteps) logIfSlow(connID, path string, status int, err error) {
	if s == nil {
		return
	}
	total := time.Since(s.began)
	timedOut := err != nil && (errors.Is(err, context.DeadlineExceeded) || isNetTimeout(err))
	if total < desktopProxySlowAfter && !timedOut {
		return
	}
	if err != nil && errors.Is(err, context.Canceled) {
		return
	}
	reason := "slow"
	switch {
	case timedOut:
		reason = "timeout"
	case err != nil:
		reason = "error"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	span := func(from, to time.Time) int64 {
		if from.IsZero() || to.IsZero() {
			return -1
		}
		return to.Sub(from).Milliseconds()
	}
	// The wait for the first byte runs from the request being written until the first byte, or until now if none came.
	firstByteEnd := s.firstByte
	if firstByteEnd.IsZero() && !s.wrote.IsZero() {
		firstByteEnd = time.Now()
	}
	logAtMostEvery("proxy_steps|"+connID+"|"+desktopProxyPathIDs.ReplaceAllString(path, "{id}"), time.Minute,
		"[CREW_CONNECTION] event=proxy_steps connection=%s path=%q status=%d ms=%d wait_conn_ms=%d reused=%t was_idle=%t dns_ms=%d connect_ms=%d tls_ms=%d write_ms=%d first_byte_ms=%d got_first_byte=%t reason=%s",
		connID, path, status, total.Milliseconds(), span(s.began, s.gotConn), s.reused, s.wasIdle,
		span(s.dnsStart, s.dnsDone), span(s.connStart, s.connDone), span(s.tlsStart, s.tlsDone),
		span(s.gotConn, s.wrote), span(s.wrote, firstByteEnd), !s.firstByte.IsZero(), reason)
}

// isNetTimeout reports a network timeout, such as the transport's response-header limit.
func isNetTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
