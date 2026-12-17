package server

import (
	"fmt"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
	"github.com/manishiitg/coding-agent-loop/workspace/cpuprofile"
)

func parseLinuxStatmRSSMB(content string, pageSize uint64) (uint64, bool) {
	if pageSize == 0 {
		return 0, false
	}
	fields := strings.Fields(content)
	if len(fields) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return (pages * pageSize) / (1 << 20), true
}

func processRSSMB() (uint64, bool) {
	if runtime.GOOS != "linux" {
		return 0, false
	}
	raw, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	return parseLinuxStatmRSSMB(string(raw), uint64(os.Getpagesize()))
}

// memoryLogInterval is how often the server logs its memory use. There was
// no record of what grew before the 2026-09-25 OOM kill on server A.
const memoryLogInterval = time.Minute

// startMemoryLog logs heap, goroutines and the event store's in-memory size
// every minute, so a memory spike leaves evidence in agent.log.
func startMemoryLog(store *events.EventStore, api *StreamingAPI) {
	cpuprofile.Start("agent")
	profiler := newAutoProfiler()
	goroutines := newGoroutineLogger()
	go func() {
		ticker := time.NewTicker(memoryLogInterval)
		defer ticker.Stop()
		for now := range ticker.C {
			log.Print(memoryLogLine(store, api))
			goroutines.log(runtime.NumGoroutine(), now)
			if profiler != nil {
				var mem runtime.MemStats
				runtime.ReadMemStats(&mem)
				profiler.check(mem.HeapInuse>>20, now)
			}
		}
	}()
}

func memoryLogLine(store *events.EventStore, api *StreamingAPI) string {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	mb := func(bytes uint64) uint64 { return bytes / (1 << 20) }
	rssPart := ""
	if rssMB, ok := processRSSMB(); ok {
		rssPart = fmt.Sprintf(" rss=%dMB", rssMB)
	}
	line := fmt.Sprintf("[MEM] heap_inuse=%dMB heap_alloc=%dMB sys=%dMB%s goroutines=%d gc=%d tool_schema_entries=%d",
		mb(mem.HeapInuse), mb(mem.HeapAlloc), mb(mem.Sys), rssPart, runtime.NumGoroutine(), mem.NumGC, platformtools.CompiledSchemaCacheEntries())
	if api != nil {
		api.conversationMux.RLock()
		historySessions := len(api.conversationHistory)
		historyMsgs := 0
		for _, msgs := range api.conversationHistory {
			historyMsgs += len(msgs)
		}
		api.conversationMux.RUnlock()
		api.sessionAgentsMux.RLock()
		sessionAgents := len(api.sessionAgents)
		api.sessionAgentsMux.RUnlock()
		line = fmt.Sprintf("%s history_sessions=%d history_msgs=%d session_agents=%d", line, historySessions, historyMsgs, sessionAgents)
	}
	if store == nil {
		return fmt.Sprintf("%s top_routes=[%s]", line, strings.Join(apiRecent.topAndReset(3), " "))
	}
	stats := store.Stats(5)
	largest := make([]string, 0, len(stats.Largest))
	for _, session := range stats.Largest {
		largest = append(largest, fmt.Sprintf("%s:%d+%dt/%dKB", session.SessionID, session.Events, session.TerminalEvents, session.Bytes>>10))
	}
	return fmt.Sprintf("%s event_sessions=%d events=%d terminal_events=%d event_bytes=%dMB largest=[%s] top_routes=[%s]",
		line, stats.Sessions, stats.Events, stats.TerminalEvents, stats.Bytes>>20, strings.Join(largest, " "), strings.Join(apiRecent.topAndReset(3), " "))
}
