package server

import (
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

// Link health (#6567): the server rates each person's Mac connection to it from the last 10 minutes (drops, how long
// each request to the Mac takes, how fast its replies arrive, and the error the Mac reports when it reconnects). It is
// logged when the rating changes and makes history reads from a weak Mac smaller. Nothing is shown to people (owner,
// 9 Dec: the weak-connection notes were removed).

const (
	crewLinkWindow        = 10 * time.Minute
	crewLinkDropsDropping = 3               // 3+ drops in the window: Keeps dropping
	crewLinkSlowReply     = 3 * time.Second // typical reply this slow or slower: Slow connection
	crewLinkSlowBytesPerS = 50 << 10        // big replies arriving slower than 50 KB/s: Slow connection
	crewLinkSpeedMinBytes = 20 << 10        // only replies this large measure speed
	crewLinkMaxSamples    = 64              // per Mac, newest kept
	crewLinkStateSlow     = "slow"          // amber
	crewLinkStateDropping = "dropping"      // red
)

type crewLinkSample struct {
	at    time.Time
	ms    int64
	bytes int
}

type crewLinkTrack struct {
	owner, device string
	drops         []time.Time
	replies       []crewLinkSample
	macErr        string
	macErrAt      time.Time
}

var crewLinks = struct {
	sync.Mutex
	byDevice map[string]*crewLinkTrack
}{byDevice: map[string]*crewLinkTrack{}}

func crewLinkTrackFor(owner, device string) *crewLinkTrack {
	key := owner + "/" + device
	tr := crewLinks.byDevice[key]
	if tr == nil {
		tr = &crewLinkTrack{owner: owner, device: device}
		crewLinks.byDevice[key] = tr
	}
	return tr
}

// crewLinkRecordDrop notes that a Mac's connection to this server closed.
func crewLinkRecordDrop(owner, device string) {
	if owner == "" || device == "" {
		return
	}
	crewLinks.Lock()
	tr := crewLinkTrackFor(owner, device)
	tr.drops = append(tr.drops, time.Now())
	if len(tr.drops) > crewLinkMaxSamples {
		tr.drops = tr.drops[len(tr.drops)-crewLinkMaxSamples:]
	}
	crewLinks.Unlock()
	crewLinkLogChange(owner, device)
}

// crewLinkRecordReply notes how long one request to the Mac took and how large its reply was (0 when it never came).
func crewLinkRecordReply(owner, device string, elapsed time.Duration, bytes int) {
	if owner == "" || device == "" {
		return
	}
	crewLinks.Lock()
	tr := crewLinkTrackFor(owner, device)
	tr.replies = append(tr.replies, crewLinkSample{at: time.Now(), ms: elapsed.Milliseconds(), bytes: bytes})
	if len(tr.replies) > crewLinkMaxSamples {
		tr.replies = tr.replies[len(tr.replies)-crewLinkMaxSamples:]
	}
	crewLinks.Unlock()
	crewLinkLogChange(owner, device)
}

// crewLinkRecordMacError keeps the error the Mac said ended its last connection (sent in its hello).
func crewLinkRecordMacError(owner, device, reason string) {
	reason = strings.TrimSpace(reason)
	if owner == "" || device == "" || reason == "" {
		return
	}
	if len(reason) > 200 {
		reason = reason[:200]
	}
	crewLinks.Lock()
	tr := crewLinkTrackFor(owner, device)
	tr.macErr, tr.macErrAt = reason, time.Now()
	crewLinks.Unlock()
	crewLinkLogChange(owner, device)
}

// crewLinkCantReach reports whether a Mac's own error means it could not find or reach the server at all.
func crewLinkCantReach(reason string) bool {
	r := strings.ToLower(reason)
	for _, s := range []string{"no such host", "network is unreachable", "connection refused", "no route to host", "dial tcp"} {
		if strings.Contains(r, s) {
			return true
		}
	}
	return false
}

type crewLinkRating struct {
	state     string // "", crewLinkStateSlow or crewLinkStateDropping
	drops     int
	replyMs   int64 // median reply time in the window
	kbps      int   // KB/s of large replies in the window (0 when none)
	cantReach bool
}

func (tr *crewLinkTrack) rate(now time.Time) crewLinkRating {
	var out crewLinkRating
	since := now.Add(-crewLinkWindow)
	for _, at := range tr.drops {
		if at.After(since) {
			out.drops++
		}
	}
	var times []int64
	var bigBytes int
	var bigMs int64
	for _, s := range tr.replies {
		if !s.at.After(since) {
			continue
		}
		times = append(times, s.ms)
		if s.bytes >= crewLinkSpeedMinBytes && s.ms > 0 {
			bigBytes += s.bytes
			bigMs += s.ms
		}
	}
	if len(times) > 0 {
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		out.replyMs = times[len(times)/2]
	}
	if bigMs > 0 {
		out.kbps = int(int64(bigBytes) * 1000 / bigMs / 1024)
	}
	out.cantReach = tr.macErrAt.After(since) && crewLinkCantReach(tr.macErr)
	switch {
	case out.drops >= crewLinkDropsDropping || out.cantReach:
		out.state = crewLinkStateDropping
	case out.replyMs >= crewLinkSlowReply.Milliseconds() || (bigMs > 0 && int64(bigBytes)*1000/bigMs < crewLinkSlowBytesPerS):
		out.state = crewLinkStateSlow
	}
	return out
}

func crewLinkLogChange(owner, device string) {
	crewLinks.Lock()
	tr := crewLinks.byDevice[owner+"/"+device]
	var r crewLinkRating
	if tr != nil {
		r = tr.rate(time.Now())
	}
	crewLinks.Unlock()
	state := r.state
	if state == "" {
		state = "good"
	}
	// Written only when the rating changes (not when only the numbers move); the numbers are the ones that decided it.
	if prev, ok := crewLinkLoggedState.Load(owner + "/" + device); ok && prev.(string) == state {
		return
	}
	crewLinkLoggedState.Store(owner+"/"+device, state)
	log.Printf("[CREW_RELAY] event=link_health owner=%s device=%s state=%s drops_10m=%d reply_ms_p50=%d kbps=%d cant_reach=%t",
		sanitizeUserIDForPath(owner), device, state, r.drops, r.replyMs, r.kbps, r.cantReach)
}

// crewLinkLoggedState is the last logged rating per owner/device, so event=link_health is written once per change.
var crewLinkLoggedState sync.Map

// crewPersonLinkState is the worst current rating across a person's Macs ("" when every link is good). It only sizes
// history reads from a weak Mac; nothing about it is shown to people (owner, 9 Dec: the weak-connection notes went).
func crewPersonLinkState(owner string) string {
	if owner == "" {
		return ""
	}
	now := time.Now()
	worst := ""
	crewLinks.Lock()
	for _, tr := range crewLinks.byDevice {
		if tr.owner != owner {
			continue
		}
		if r := tr.rate(now); crewLinkRank(r.state) > crewLinkRank(worst) {
			worst = r.state
		}
	}
	crewLinks.Unlock()
	return worst
}

func crewLinkRank(state string) int {
	switch state {
	case crewLinkStateDropping:
		return 2
	case crewLinkStateSlow:
		return 1
	}
	return 0
}

func init() {
	// Forget Macs not heard from in a day so the map stays small.
	go func() {
		for range time.Tick(time.Hour) {
			cutoff := time.Now().Add(-24 * time.Hour)
			crewLinks.Lock()
			for key, tr := range crewLinks.byDevice {
				last := tr.macErrAt
				if n := len(tr.drops); n > 0 && tr.drops[n-1].After(last) {
					last = tr.drops[n-1]
				}
				if n := len(tr.replies); n > 0 && tr.replies[n-1].at.After(last) {
					last = tr.replies[n-1].at
				}
				if last.Before(cutoff) {
					delete(crewLinks.byDevice, key)
				}
			}
			crewLinks.Unlock()
		}
	}()
}
