package server

import (
	"log"
	"sync"
	"time"
)

// crewPairTimingEvery is how often a polled Pair read (pair-queue, pair-tasks) writes its step timing summary.
// Team health 16 Dec: both reads ran ~1.3/min at p50 211 ms with no step timing, so the cost could not be placed
// (admission, the owner's Mac round trip, or the server-side registry and session read). One summary line per
// agent and read every 5 minutes keeps the log quiet while showing where the time goes.
const crewPairTimingEvery = 5 * time.Minute

type crewPairTimingStats struct {
	since              time.Time
	n                  int
	admitSum, admitMax int64
	readSum, readMax   int64
	totalSum, totalMax int64
	place              string
	sources            map[string]int
}

var crewPairTiming = struct {
	sync.Mutex
	stats map[string]*crewPairTimingStats
}{stats: map[string]*crewPairTimingStats{}}

// recordCrewPairTiming adds one polled Pair read and logs the summary when crewPairTimingEvery has passed.
// read is the step after admission: the Mac round trip for a Mac chat, the registry and session read on the server.
func recordCrewPairTiming(op, project, agentID, place, source string, admit, read, total time.Duration) {
	key := op + "|" + project + "|" + agentID
	now := time.Now()
	crewPairTiming.Lock()
	st := crewPairTiming.stats[key]
	first := st == nil
	if first {
		st = &crewPairTimingStats{since: now, sources: map[string]int{}}
		crewPairTiming.stats[key] = st
	}
	a, rd, t := admit.Milliseconds(), read.Milliseconds(), total.Milliseconds()
	st.n++
	st.admitSum += a
	st.readSum += rd
	st.totalSum += t
	st.admitMax = max(st.admitMax, a)
	st.readMax = max(st.readMax, rd)
	st.totalMax = max(st.totalMax, t)
	st.place = place
	st.sources[source]++
	if !first && now.Sub(st.since) < crewPairTimingEvery {
		crewPairTiming.Unlock()
		return
	}
	line := *st
	// Start the next window; the entry stays so only the very first read logs at once.
	*st = crewPairTimingStats{since: now, sources: map[string]int{}}
	crewPairTiming.Unlock()
	n := int64(line.n)
	log.Printf("[CREW_PAIR] event=%s_timing project=%s agent=%s place=%s reads=%d window_s=%d admit_avg_ms=%d admit_max_ms=%d read_avg_ms=%d read_max_ms=%d total_avg_ms=%d total_max_ms=%d sources=%v",
		op, project, agentID, line.place, line.n, int(now.Sub(line.since).Seconds()), line.admitSum/n, line.admitMax, line.readSum/n, line.readMax, line.totalSum/n, line.totalMax, line.sources)
}
