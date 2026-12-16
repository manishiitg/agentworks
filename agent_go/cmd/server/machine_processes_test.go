package server

import "testing"

// The This Mac view names a chat's CLI after its chat and never mixes it with other apps (#8617).
// ps lines carry spaces in app paths and locale decimal commas; both must parse.
func TestMachineProcessesGroupChatsAndApps(t *testing.T) {
	raw := "  100     1  20.0  50000 /opt/agent-server\n" +
		"  200   100  10.0  10000 /usr/local/bin/node /tmp/claude-sdk-1/bridge.cjs\n" +
		"  201   200  70,0  90000 /Users/me/.local/bin/claude --resume=4A69327F-5172-4B4D-9B54-94710ADB0EF7 --verbose\n" +
		"  300   100   2.0   4000 /usr/bin/ssh -N host\n" +
		"  400     1  40.0  20000 /Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge\n" +
		"  401   400  40.0  20000 /Applications/Microsoft Edge.app/Contents/Frameworks/Helper (Renderer).app/Contents/MacOS/Helper (Renderer)\n" +
		"garbage line\n"
	procs := parsePSProcesses(raw)
	if len(procs) != 6 {
		t.Fatalf("parsed %d processes, want 6", len(procs))
	}
	if total := machineCPUTotal(procs, 2); total != 91 {
		t.Fatalf("total CPU %.1f, want 91 (182%% over 2 cores)", total)
	}
	chats := map[string]machineChatLabel{"4a69327f-5172-4b4d-9b54-94710adb0ef7": {SessionID: "s1", Title: "Developer features"}}
	top := groupMachineProcesses(procs, 100, 2, chats)
	want := []machineProcessGroup{
		{Label: "Developer features", Kind: "chat", SessionID: "s1", CPUPercent: 40, MemBytes: 100000 * 1024, Processes: 2},
		{Label: "Microsoft Edge", Kind: "app", CPUPercent: 40, MemBytes: 40000 * 1024, Processes: 2},
		{Label: "AgentWorks", Kind: "agentworks", CPUPercent: 10, MemBytes: 50000 * 1024, Processes: 1},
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
