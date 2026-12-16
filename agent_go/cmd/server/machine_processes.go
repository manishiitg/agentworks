package server

import (
	"context"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

// This Mac view (#8617): the Mac's load plus what is using it, with AgentWorks chats named by their chat.
// Only labels, CPU and memory leave the server, never command lines (they can carry paths and arguments).

const (
	macResourceRowFlag     = "mac_resource_row"
	machineTopGroupsMax    = 6
	machineProcessMaxDepth = 64
)

type machineProcess struct {
	PID     int
	PPID    int
	CPU     float64 // ps %cpu: share of one core, can pass 100
	RSSKB   uint64
	Command string
}

type machineProcessGroup struct {
	Label      string  `json:"label"`
	Kind       string  `json:"kind"` // chat, agentworks, tool, app
	SessionID  string  `json:"session_id,omitempty"`
	CPUPercent float64 `json:"cpu_percent"` // share of the whole machine, like the CPU line
	MemBytes   uint64  `json:"mem_bytes"`
	Processes  int     `json:"processes"`
}

type machineChatLabel struct {
	SessionID string
	Title     string
}

type machineChatCatalog struct {
	bySession map[string]machineChatLabel // lower(AgentWorks sessionID) -> chat
	byNative  map[string]machineChatLabel // lower(native CLI sessionID) -> chat
}

var (
	psLine               = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+([0-9.,]+)\s+(\d+)\s+(.*)$`)
	mcpSessionEnvPattern = regexp.MustCompile(`^\s*(\d+)\s+.*?\bMCP_SESSION_ID=(\S+)`)
)

func readMachineProcesses() ([]machineProcess, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,%cpu=,rss=,command=")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	procs := parsePSProcesses(string(out))
	self := 0
	if cmd.Process != nil {
		self = cmd.Process.Pid
	}
	kept := procs[:0]
	for _, p := range procs {
		if p.PID != self {
			kept = append(kept, p)
		}
	}
	return kept, nil
}

func parsePSProcesses(raw string) []machineProcess {
	var procs []machineProcess
	for _, line := range strings.Split(raw, "\n") {
		m := psLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		pid, _ := strconv.Atoi(m[1])
		ppid, _ := strconv.Atoi(m[2])
		cpu, _ := strconv.ParseFloat(strings.ReplaceAll(m[3], ",", "."), 64)
		rss, _ := strconv.ParseUint(m[4], 10, 64)
		procs = append(procs, machineProcess{PID: pid, PPID: ppid, CPU: cpu, RSSKB: rss, Command: strings.TrimSpace(m[5])})
	}
	return procs
}

func machineCPUTotal(procs []machineProcess, cores int) float64 {
	if cores < 1 {
		cores = 1
	}
	var sum float64
	for _, p := range procs {
		sum += p.CPU
	}
	return math.Min(100, sum/float64(cores))
}

var (
	sessionIDPattern = regexp.MustCompile(`(?i)\b(?:product-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[a-z][a-z0-9_-]*:project:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\b`)
	nativeIDPattern  = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

func isMCPBridgeCommand(command string) bool {
	first := strings.Fields(command + " ?")[0]
	return strings.EqualFold(filepath.Base(first), "mcpbridge")
}

func parsePSEnvSessionIDs(raw string) map[int]string {
	out := map[int]string{}
	for _, line := range strings.Split(raw, "\n") {
		m := mcpSessionEnvPattern.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		pid, err := strconv.Atoi(m[1])
		if err != nil || pid <= 0 {
			continue
		}
		if sid := strings.TrimSpace(m[2]); sid != "" {
			out[pid] = sid
		}
	}
	return out
}

func parseProcEnvironSessionID(raw []byte) string {
	for _, entry := range strings.Split(string(raw), "\x00") {
		if sid, ok := strings.CutPrefix(entry, "MCP_SESSION_ID="); ok {
			return strings.TrimSpace(sid)
		}
	}
	return ""
}

// readMCPSessionIDs reads ONLY MCP_SESSION_ID from our own mcpbridge child processes so ACP/idle CLIs
// (like agy acp) that carry no session ID on their command line still map to their chat (#8629).
// All other environment variables are discarded immediately and never stored, logged or returned.
func readMCPSessionIDs(pids []int) map[int]string {
	if len(pids) == 0 {
		return nil
	}
	switch runtime.GOOS {
	case "linux":
		out := map[int]string{}
		for _, pid := range pids {
			raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
			if err != nil {
				continue
			}
			if sid := parseProcEnvironSessionID(raw); sid != "" {
				out[pid] = sid
			}
		}
		return out
	case "darwin":
		parts := make([]string, 0, len(pids))
		for _, pid := range pids {
			if pid > 0 {
				parts = append(parts, strconv.Itoa(pid))
			}
		}
		if len(parts) == 0 {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ps", "eww", "-o", "pid=,command=", "-p", strings.Join(parts, ","))
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, err := cmd.Output()
		if len(out) == 0 && err != nil {
			return nil
		}
		return parsePSEnvSessionIDs(string(out))
	default:
		return nil
	}
}

func serverChildLookup(procs []machineProcess, serverPID int) (map[int]machineProcess, func(int) int) {
	byPID := make(map[int]machineProcess, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	memo := map[int]int{}
	var serverChild func(pid int) int
	serverChild = func(pid int) int {
		if v, ok := memo[pid]; ok {
			return v
		}
		child, cur := 0, pid
		for depth := 0; depth < machineProcessMaxDepth; depth++ {
			p, ok := byPID[cur]
			if !ok || p.PPID <= 1 {
				break
			}
			if p.PPID == serverPID {
				child = cur
				break
			}
			cur = p.PPID
		}
		memo[pid] = child
		return child
	}
	return byPID, serverChild
}

func serverMCPBridgePIDs(procs []machineProcess, serverPID int) []int {
	_, serverChild := serverChildLookup(procs, serverPID)
	var pids []int
	for _, p := range procs {
		if isMCPBridgeCommand(p.Command) && serverChild(p.PID) != 0 {
			pids = append(pids, p.PID)
		}
	}
	return pids
}

func matchChatSubtree(members []machineProcess, fallbackLabel string, chats machineChatCatalog, envSessions map[int]string) (machineProcessGroup, string, bool) {
	// 1. Exact MCP_SESSION_ID from an mcpbridge child in this subtree (covers agy, claude, codex, cursor, pi).
	for _, p := range members {
		if sid := strings.TrimSpace(envSessions[p.PID]); sid != "" {
			if chat, ok := chats.bySession[strings.ToLower(sid)]; ok {
				return machineProcessGroup{Kind: "chat", Label: chat.Title, SessionID: chat.SessionID}, "chat:" + chat.SessionID, true
			}
			return machineProcessGroup{Kind: "chat", Label: fallbackLabel, SessionID: sid}, "chat:" + sid, true
		}
	}
	// 2. AgentWorks session ID in a command line (e.g. claude-ai-link standby debug file path).
	for _, p := range members {
		for _, id := range sessionIDPattern.FindAllString(p.Command, -1) {
			if chat, ok := chats.bySession[strings.ToLower(id)]; ok {
				return machineProcessGroup{Kind: "chat", Label: chat.Title, SessionID: chat.SessionID}, "chat:" + chat.SessionID, true
			}
		}
	}
	// 3. Native CLI session UUID in a command line (e.g. claude --resume=<uuid> without mcpbridge).
	for _, p := range members {
		for _, id := range nativeIDPattern.FindAllString(p.Command, -1) {
			if chat, ok := chats.byNative[strings.ToLower(id)]; ok {
				return machineProcessGroup{Kind: "chat", Label: chat.Title, SessionID: chat.SessionID}, "chat:" + chat.SessionID, true
			}
		}
	}
	return machineProcessGroup{}, "", false
}

// groupMachineProcesses groups the AgentWorks server's work by its direct children (one per chat CLI,
// terminal or helper), names a child's group after its chat, and groups everything else by app.
func groupMachineProcesses(procs []machineProcess, serverPID, cores int, chats machineChatCatalog, envSessions map[int]string) []machineProcessGroup {
	if cores < 1 {
		cores = 1
	}
	byPID, serverChild := serverChildLookup(procs, serverPID)

	type acc struct {
		group machineProcessGroup
		cpu   float64
		rss   uint64
	}
	groups := map[string]*acc{}
	subtree := map[int][]machineProcess{}
	add := func(key string, g machineProcessGroup, p machineProcess) {
		a := groups[key]
		if a == nil {
			a = &acc{group: g}
			groups[key] = a
		}
		a.cpu += p.CPU
		a.rss += p.RSSKB
		a.group.Processes++
	}
	for _, p := range procs {
		if p.PID == serverPID {
			add("agentworks", machineProcessGroup{Label: "AgentWorks", Kind: "agentworks"}, p)
			continue
		}
		if child := serverChild(p.PID); child != 0 {
			subtree[child] = append(subtree[child], p)
			continue
		}
		label := machineAppLabel(p.Command)
		add("app:"+label, machineProcessGroup{Label: label, Kind: "app"}, p)
	}
	for child, members := range subtree {
		fallback := machineToolLabel(byPID[child].Command)
		g := machineProcessGroup{Kind: "tool", Label: fallback}
		key := "tool:" + fallback
		if matched, matchKey, ok := matchChatSubtree(members, fallback, chats, envSessions); ok {
			g, key = matched, matchKey
		}
		for _, p := range members {
			add(key, g, p)
		}
	}
	out := make([]machineProcessGroup, 0, len(groups))
	for _, a := range groups {
		g := a.group
		g.CPUPercent = math.Round(a.cpu/float64(cores)*10) / 10
		g.MemBytes = a.rss * 1024
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CPUPercent != out[j].CPUPercent {
			return out[i].CPUPercent > out[j].CPUPercent
		}
		if out[i].MemBytes != out[j].MemBytes {
			return out[i].MemBytes > out[j].MemBytes
		}
		return out[i].Label < out[j].Label
	})
	if len(out) > machineTopGroupsMax {
		out = out[:machineTopGroupsMax]
	}
	return out
}

// machineToolLabel names a server child that is not a known chat by what it runs.
func machineToolLabel(command string) string {
	lower := strings.ToLower(command)
	base := strings.ToLower(filepath.Base(strings.Fields(command + " x")[0]))
	switch {
	case strings.Contains(lower, "claude"):
		return "Claude Code"
	case strings.Contains(lower, "codex"):
		return "Codex"
	case base == "agy" || strings.Contains(lower, "/agy"):
		return "Agy"
	case strings.Contains(lower, "cursor-agent"):
		return "Cursor"
	case base == "ssh":
		return "SSH connection"
	case strings.Contains(lower, "voice-helper"):
		return "Voice"
	case base == "zsh" || base == "bash" || base == "sh" || base == "fish" || base == "tmux" || base == "-zsh" || base == "-bash":
		return "Terminal"
	}
	return machineAppLabel(command)
}

// machineAppLabel names any other process by its app bundle ("Microsoft Edge") or program name.
func machineAppLabel(command string) string {
	if i := strings.Index(command, ".app/"); i > 0 {
		return filepath.Base(command[:i])
	}
	first := strings.Fields(command + " ?")[0]
	name := strings.TrimPrefix(filepath.Base(first), "-")
	if strings.EqualFold(name, "agy") {
		return "Agy"
	}
	return name
}

func machineRegistryChatName(agentName, recordTitle, entryKey string) string {
	name := firstNonEmptyTrimmed(agentName, recordTitle)
	if name == "" && !strings.Contains(entryKey, ":") {
		name = "Default agent"
	}
	if name == "" {
		return ""
	}
	clean := strings.Join(strings.Fields(name), " ")
	if runes := []rune(clean); len(runes) > 80 {
		return string(runes[:80])
	}
	return clean
}

// machineChatCatalog builds the lookup from both AgentWorks session IDs (from the person's tab registry,
// so tab names like "Developer features" win over project names and idle CLIs still match) and live
// native CLI session IDs (#8629).
func (api *StreamingAPI) machineChatCatalog(ctx context.Context, userID string) machineChatCatalog {
	out := machineChatCatalog{
		bySession: map[string]machineChatLabel{},
		byNative:  map[string]machineChatLabel{},
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		userID = "default"
	}
	readCtx, finish := startDirectoryRegistryReads(ctx)
	defer finish()
	if doc, err := defaultProductConversationRegistryStore().directoryReadDocument(readCtx, productConversationRegistryPath(userID)); err == nil {
		for entryKey, record := range doc.Entries {
			sid := strings.TrimSpace(record.SessionID)
			name := machineRegistryChatName(doc.Agents[entryKey].Name, record.Title, entryKey)
			if sid != "" && name != "" {
				out.bySession[strings.ToLower(sid)] = machineChatLabel{SessionID: sid, Title: name}
			}
		}
		for entryKey, records := range doc.Previous {
			for _, record := range records {
				sid := strings.TrimSpace(record.SessionID)
				key := strings.ToLower(sid)
				if sid == "" || out.bySession[key].Title != "" {
					continue
				}
				if name := machineRegistryChatName(doc.Agents[entryKey].Name, record.Title, entryKey); name != "" {
					out.bySession[key] = machineChatLabel{SessionID: sid, Title: name}
				}
			}
		}
	}

	type entry struct{ id, title string }
	var live []entry
	api.activeSessionsMux.RLock()
	for id, info := range api.activeSessions {
		title := ""
		if info != nil {
			title = strings.TrimSpace(info.Title)
		}
		live = append(live, entry{id: id, title: title})
	}
	api.activeSessionsMux.RUnlock()
	for _, e := range live {
		key := strings.ToLower(strings.TrimSpace(e.id))
		label, ok := out.bySession[key]
		if !ok {
			title := e.title
			if title == "" {
				title = "Chat"
			}
			label = machineChatLabel{SessionID: e.id, Title: title}
			if key != "" {
				out.bySession[key] = label
			}
		}
		session, exists := mcpagent.LookupSession(e.id)
		if !exists {
			continue
		}
		handle := session.Snapshot()
		if handle == nil || strings.TrimSpace(handle.Provider.NativeSessionID) == "" {
			continue
		}
		out.byNative[strings.ToLower(strings.TrimSpace(handle.Provider.NativeSessionID))] = label
	}
	return out
}

type thisMacResources struct {
	On     bool                  `json:"on"`
	Health *sshMachineHealth     `json:"health,omitempty"`
	Top    []machineProcessGroup `json:"top,omitempty"`
}

// GET /api/machine/this-mac — the This Mac row in a chat's right panel (#8617). Off unless the flag is on and
// this is a personal machine; the app shows it only in Expert mode.
func (api *StreamingAPI) handleThisMacResources(w http.ResponseWriter, r *http.Request) {
	if !featureflags.On(macResourceRowFlag) {
		logOnChange("machine:this_mac", "[MACHINE] event=this_mac shown=false reason=flag_off")
		desktopJSON(w, thisMacResources{})
		return
	}
	if !IsLocalMode() || IsMultiUserMode() {
		logOnChange("machine:this_mac", "[MACHINE] event=this_mac shown=false reason=not_personal_machine")
		desktopJSON(w, thisMacResources{})
		return
	}
	procs, err := readMachineProcesses()
	health := api.collectMachineHealthWith(procs)
	if err != nil {
		logOnChange("machine:this_mac", "[MACHINE] event=this_mac shown=true processes=0 reason=ps_failed")
		desktopJSON(w, thisMacResources{On: true, Health: &health})
		return
	}
	userID := "default"
	if claims := GetUserFromContext(r.Context()); claims != nil && strings.TrimSpace(claims.UserID) != "" {
		userID = claims.UserID
	}
	chats := api.machineChatCatalog(r.Context(), userID)
	serverPID := os.Getpid()
	envSessions := readMCPSessionIDs(serverMCPBridgePIDs(procs, serverPID))
	top := groupMachineProcesses(procs, serverPID, runtime.NumCPU(), chats, envSessions)
	named := 0
	for _, g := range top {
		if g.Kind == "chat" {
			named++
		}
	}
	logOnChange("machine:this_mac", "[MACHINE] event=this_mac shown=true os=%s known_chats=%d bridge_pids=%d top_chats=%d", runtime.GOOS, len(chats.bySession), len(envSessions), named)
	desktopJSON(w, thisMacResources{On: true, Health: &health, Top: top})
}
