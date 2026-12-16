package server

import "testing"

// The This Mac view names a chat's CLI after its chat (via mcpbridge MCP_SESSION_ID, session ID in args,
// or native session UUID) and never mixes it with other apps (#8617, #8629).
// ps lines carry spaces in app paths and locale decimal commas; both must parse.
func TestMachineProcessesGroupChatsAndApps(t *testing.T) {
	raw := "  100     1  20.0  50000 /opt/agent-server\n" +
		"  200   100  10.0  10000 /usr/local/bin/node /tmp/claude-sdk-1/bridge.cjs\n" +
		"  201   200  70,0  90000 /Users/me/.local/bin/claude --resume=4A69327F-5172-4B4D-9B54-94710ADB0EF7 --verbose\n" +
		"  250   100  30.0  80000 agy acp --disable-telemetry\n" +
		"  251   250   2.0  10000 /opt/agent_go/.bin/mcpbridge\n" +
		"  260   100   4.0  20000 /opt/bun /tmp/claude_ai_link.mjs --debug-file=/tmp/claude-ai-link/product-11111111-2222-3333-4444-555555555555/log\n" +
		"  300   100   2.0   4000 /usr/bin/ssh -N host\n" +
		"  400     1  40.0  20000 /Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge\n" +
		"  401   400  40.0  20000 /Applications/Microsoft Edge.app/Contents/Frameworks/Helper (Renderer).app/Contents/MacOS/Helper (Renderer)\n" +
		"garbage line\n"
	procs := parsePSProcesses(raw)
	if len(procs) != 9 {
		t.Fatalf("parsed %d processes, want 9", len(procs))
	}
	if total := machineCPUTotal(procs, 2); total != 100 {
		t.Fatalf("total CPU %.1f, want 100 (218%% over 2 cores clamped)", total)
	}
	bridgePIDs := serverMCPBridgePIDs(procs, 100)
	if len(bridgePIDs) != 1 || bridgePIDs[0] != 251 {
		t.Fatalf("bridge PIDs = %v, want [251]", bridgePIDs)
	}
	envSessions := parsePSEnvSessionIDs("  251 /opt/agent_go/.bin/mcpbridge PATH=/usr/bin MCP_SESSION_ID=work:project:75db2aa1-a719-4365-a871-824d74b6930a OTHER=1\n")
	if got := envSessions[251]; got != "work:project:75db2aa1-a719-4365-a871-824d74b6930a" {
		t.Fatalf("parsed MCP_SESSION_ID = %q", got)
	}
	if got := parseProcEnvironSessionID([]byte("PATH=/bin\x00MCP_SESSION_ID=product-abc\x00HOME=/tmp\x00")); got != "product-abc" {
		t.Fatalf("parsed proc environ MCP_SESSION_ID = %q", got)
	}
	chats := machineChatCatalog{
		bySession: map[string]machineChatLabel{
			"work:project:75db2aa1-a719-4365-a871-824d74b6930a": {SessionID: "work:project:75db2aa1-a719-4365-a871-824d74b6930a", Title: "CFO"},
			"product-11111111-2222-3333-4444-555555555555":      {SessionID: "product-11111111-2222-3333-4444-555555555555", Title: "Team Module Manager"},
		},
		byNative: map[string]machineChatLabel{
			"4a69327f-5172-4b4d-9b54-94710adb0ef7": {SessionID: "s1", Title: "Developer features"},
		},
	}
	top := groupMachineProcesses(procs, 100, 2, chats, envSessions)
	want := []machineProcessGroup{
		{Label: "Developer features", Kind: "chat", SessionID: "s1", CPUPercent: 40, MemBytes: 100000 * 1024, Processes: 2},
		{Label: "Microsoft Edge", Kind: "app", CPUPercent: 40, MemBytes: 40000 * 1024, Processes: 2},
		{Label: "CFO", Kind: "chat", SessionID: "work:project:75db2aa1-a719-4365-a871-824d74b6930a", CPUPercent: 16, MemBytes: 90000 * 1024, Processes: 2},
		{Label: "AgentWorks", Kind: "agentworks", CPUPercent: 10, MemBytes: 50000 * 1024, Processes: 1},
		{Label: "Team Module Manager", Kind: "chat", SessionID: "product-11111111-2222-3333-4444-555555555555", CPUPercent: 2, MemBytes: 20000 * 1024, Processes: 1},
		{Label: "SSH connection", Kind: "tool", CPUPercent: 1, MemBytes: 4000 * 1024, Processes: 1},
	}
	if len(top) != len(want) {
		t.Fatalf("groups %+v, want %+v", top, want)
	}
	for i := range want {
		if top[i] != want[i] {
			t.Fatalf("group %d = %+v, want %+v", i, top[i], want[i])
		}
	}
}
