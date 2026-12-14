package cursorcli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// SDK 1.6 onToolApproval: only a turn marked for approvals (Auto-review with someone watching) gets the handler;
// the bridge sends the request to Go and returns Go's answer to Cursor. Other turns keep Auto-review's refusal.
func TestCursorSDKBridgeToolApprovalRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	sdk := `
exports.Cursor={auth:{status:async()=>({status:'logged-in'})},models:{list:async()=>[{id:'composer-2.5',variants:[{isDefault:true,params:[]}]}]}};
exports.Agent={create:async()=>({agentId:'agent-new',send:async(_m,o)=>{
  const ask=o.local&&o.local.onToolApproval;
  const decision=ask?await ask({kind:'shell',command:'rm -rf build',workingDirectory:'/w'},{signal:new AbortController().signal}):{kind:'no-handler'};
  return {async *stream(){},wait:async()=>({status:'finished',result:'decision='+decision.kind+(decision.reason?':'+decision.reason:'')})};}})};`
	for _, tc := range []struct {
		name      string
		approvals bool
		answer    string
		want      string
	}{
		{"attended allow", true, `{"approved":true}`, "decision=approved"},
		{"attended deny", true, `{"approved":false,"reason":"you chose Deny"}`, "decision=rejected:you chose Deny"},
		{"unattended", false, "", "decision=no-handler"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bridge, entry := filepath.Join(dir, "bridge.cjs"), filepath.Join(dir, "sdk.cjs")
			for name, data := range map[string][]byte{bridge: cursorSDKBridge, entry: []byte(sdk)} {
				if err := os.WriteFile(name, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "node", bridge, entry)
			stdin, _ := cmd.StdinPipe()
			stdout, _ := cmd.StdoutPipe()
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
			fmt.Fprintln(stdin, `{"type":"start","model":{"id":"composer-2.5"},"auto_review":true}`)
			fmt.Fprintf(stdin, `{"type":"prompt","text":"hi","approvals":%t}`+"\n", tc.approvals)
			scanner := bufio.NewScanner(stdout)
			scanner.Buffer(make([]byte, 1<<20), 1<<20)
			for scanner.Scan() {
				line, ok := strings.CutPrefix(scanner.Text(), cursorSDKMarker)
				if !ok {
					continue
				}
				var event cursorSDKEvent
				if json.Unmarshal([]byte(line), &event) != nil {
					continue
				}
				switch event.Type {
				case "tool_approval":
					var r cursorToolApprovalRequest
					if !tc.approvals || json.Unmarshal(event.Approval, &r) != nil || r.Command != "rm -rf build" {
						t.Fatalf("unexpected approval request %s", line)
					}
					var answer map[string]any
					_ = json.Unmarshal([]byte(tc.answer), &answer)
					answer["type"], answer["request_id"] = "tool_approval_answer", event.RequestID
					b, _ := json.Marshal(answer)
					fmt.Fprintln(stdin, string(b))
				case "result":
					if !strings.Contains(line, tc.want) {
						t.Fatalf("result %s, want %s", line, tc.want)
					}
					return
				case "error":
					t.Fatalf("bridge error: %s", line)
				}
			}
			t.Fatalf("bridge ended without a result")
		})
	}
}

// Each request kind becomes a card naming what Cursor will do; a kind the SDK adds later is refused, not shown blank.
func TestCursorToolApprovalDescriptions(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{`{"kind":"shell","command":"npm test","workingDirectory":"/w"}`, "npm test", true},
		{`{"kind":"write","path":"a.go","isNewFile":true,"diff":"+x"}`, "create a.go", true},
		{`{"kind":"delete","path":"old.txt"}`, "delete old.txt", true},
		{`{"kind":"read","path":"/etc/hosts"}`, "/etc/hosts", true},
		{`{"kind":"mcp","serverName":"github","toolName":"merge_pr","args":{"n":1}}`, "merge_pr from github", true},
		{`{"kind":"browse","url":"https://example.com"}`, "", false},
		{`{"kind":"shell","command":"  "}`, "", false},
	} {
		var r cursorToolApprovalRequest
		_ = json.Unmarshal([]byte(tc.raw), &r)
		got, ok := cursorToolApprovalDescription(r)
		if ok != tc.ok || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got (%q, %v)", tc.raw, got, ok)
		}
	}
}
