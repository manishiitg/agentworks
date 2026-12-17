package server

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// The Mac app's own decision lines and screen errors go to the server it is signed into, so a report can be debugged
// from the server log (owner, 30 Nov: "send both to the server"). The Mac keeps its own log as before; this sends a
// copy of the lines that explain a decision ([CREW_*], [TEAM_*] with event=/refused/reason=/error, and every
// [CLIENT_EVENT], which carries screen errors) over the Mac's relay connection. A line naming a project goes only to
// the server that project is paired with, under that server's project ID; lines naming another project stay on the Mac.

const (
	desktopClientLogKeep  = 500  // lines kept while no relay is connected
	desktopClientLogBatch = 100  // lines per relay message
	desktopClientLogMax   = 1000 // characters per line
)

var (
	desktopClientLogTag     = regexp.MustCompile(`\[(CLIENT_EVENT|CREW_[A-Z_]+|TEAM_[A-Z_]+)\]`)
	desktopClientLogSDKTag  = regexp.MustCompile(`\[(CLAUDE_SDK|SDK_BACKGROUND)\]`)
	desktopClientLogStamp   = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}(\.\d+)? `)
	desktopClientLogProject = regexp.MustCompile(`\bproject=([A-Za-z0-9._:-]+)`)
)

type desktopClientLogEntry struct {
	seq  uint64
	line string
}

var desktopClientLogs = struct {
	sync.Mutex
	seq     uint64
	entries []desktopClientLogEntry
	recent  map[string]time.Time
	sentSeq map[string]uint64
}{recent: map[string]time.Time{}, sentSeq: map[string]uint64{}}

// desktopClientLogSeq returns the last sequence acknowledged as sent to connection, so reconnecting after a server
// restart does not replay the entire 500-line ring buffer into [MAC_LOG].
func desktopClientLogSeq(connection string) uint64 {
	l := &desktopClientLogs
	l.Lock()
	defer l.Unlock()
	return l.sentSeq[connection]
}

// desktopClientLogMarkSent records that connection accepted all log entries up through seq.
func desktopClientLogMarkSent(connection string, seq uint64) {
	if connection == "" || seq == 0 {
		return
	}
	l := &desktopClientLogs
	l.Lock()
	defer l.Unlock()
	if seq > l.sentSeq[connection] {
		l.sentSeq[connection] = seq
	}
}

// desktopClientLogWanted keeps decision lines only: refusals, events and errors, never request lines.
func desktopClientLogWanted(line string) bool {
	if strings.Contains(line, "[API]") {
		return false
	}
	if strings.Contains(line, "[NATIVE_FORM]") {
		for _, mark := range []string{"action=cancel", "action=decline", "reason="} {
			if strings.Contains(line, mark) {
				return true
			}
		}
		return false
	}
	if desktopClientLogSDKTag.MatchString(line) {
		for _, mark := range []string{"failed", "error", "refused", "resume_fallback", "dropped"} {
			if strings.Contains(line, mark) {
				return true
			}
		}
		return false
	}
	if !desktopClientLogTag.MatchString(line) {
		return false
	}
	if strings.Contains(line, "[CLIENT_EVENT]") {
		return true
	}
	for _, mark := range []string{"event=", "refused", "reason=", "error", "failed"} {
		if strings.Contains(line, mark) {
			return true
		}
	}
	return false
}

// offerDesktopClientLog keeps one log line for the relay. It runs inside log's Write, so it must never log itself.
func offerDesktopClientLog(line string) {
	if !IsLocalMode() || !desktopClientLogWanted(line) {
		return
	}
	body := desktopClientLogStamp.ReplaceAllString(strings.TrimSpace(line), "")
	if len(body) > desktopClientLogMax {
		body = body[:desktopClientLogMax]
	}
	now := time.Now()
	l := &desktopClientLogs
	l.Lock()
	defer l.Unlock()
	// The same line again within a minute (a poll repeating a refusal) is sent once.
	if at, ok := l.recent[body]; ok && now.Sub(at) < time.Minute {
		return
	}
	l.recent[body] = now
	if len(l.recent) > 2*desktopClientLogKeep {
		for line, at := range l.recent {
			if now.Sub(at) >= time.Minute {
				delete(l.recent, line)
			}
		}
	}
	l.seq++
	l.entries = append(l.entries, desktopClientLogEntry{seq: l.seq, line: "mac_at=" + now.Format("15:04:05") + " " + body})
	if len(l.entries) > desktopClientLogKeep {
		l.entries = slices.Clone(l.entries[len(l.entries)-desktopClientLogKeep:])
	}
}

// desktopClientLogRoute gives the line as this server should see it: a project named on the Mac becomes this server's
// project ID, and a line about a project not paired with this server is not sent (false). A line that names this
// connection (connection=) is about this server's own project, such as a Team invite not joined yet, so it is sent as
// it is: Joining a Team logged its steps before the join under the Team's server ID, and those were dropped.
func desktopClientLogRoute(line string, projects map[string]string, connection string) (string, bool) {
	m := desktopClientLogProject.FindStringSubmatchIndex(line)
	if m == nil || line[m[2]:m[3]] == missingServerLogContextValue {
		return line, true
	}
	peer, ok := projects[line[m[2]:m[3]]]
	if !ok {
		if connection != "" && slices.Contains(strings.Fields(line), "connection="+connection) {
			return line, true
		}
		return "", false
	}
	return line[:m[2]] + peer + line[m[3]:], true
}

// desktopClientLogProjects maps each project this connection carries, by its Mac ID and by the server's, to the server's.
func desktopClientLogProjects(connection string) map[string]string {
	out := map[string]string{}
	state, err := workflowCLIStateRoot()
	if err != nil {
		return out
	}
	entries, _ := os.ReadDir(filepath.Join(state, "crew-sync"))
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !ok || strings.Contains(id, "-files") {
			continue
		}
		if b, e := crewroot.ReadSync(id); e == nil && b != nil && b.ConnectionID == connection && b.PeerProjectID != "" {
			out[id], out[b.PeerProjectID] = b.PeerProjectID, b.PeerProjectID
		}
	}
	return out
}

// desktopClientLogsFor are the lines after seq for this connection, at most one batch, and the seq to read from next.
func desktopClientLogsFor(connection string, after uint64) ([]string, uint64) {
	l := &desktopClientLogs
	l.Lock()
	pending := []desktopClientLogEntry{}
	for _, entry := range l.entries {
		if entry.seq > after {
			pending = append(pending, entry)
		}
	}
	l.Unlock()
	if len(pending) == 0 {
		return nil, after
	}
	if len(pending) > desktopClientLogBatch {
		pending = pending[:desktopClientLogBatch]
	}
	projects := desktopClientLogProjects(connection)
	out := []string{}
	for _, entry := range pending {
		if line, ok := desktopClientLogRoute(entry.line, projects, connection); ok {
			out = append(out, line)
		}
	}
	return out, pending[len(pending)-1].seq
}

// desktopClientLogTap passes every write through and keeps the Mac's decision lines for the relay.
type desktopClientLogTap struct{ destination io.Writer }

func (t desktopClientLogTap) Write(p []byte) (int, error) {
	n, err := t.destination.Write(p)
	for _, line := range strings.Split(string(p), "\n") {
		if line != "" {
			offerDesktopClientLog(line)
		}
	}
	return n, err
}
