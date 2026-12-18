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

// SDK 1.6.1 send({signal}): Stop pressed while send() is still starting has no run to cancel. The bridge aborts
// the send's signal instead, so the SDK rejects send and cancels the run it was starting, and the turn ends at once
// as cancelled (before, the bridge waited for Go to kill it and the run was left active).
func TestCursorSDKBridgeCancelWhileSendStarting(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	sdk := `
exports.Cursor={auth:{status:async()=>({status:'logged-in'})},models:{list:async()=>[{id:'composer-2.5',variants:[{isDefault:true,params:[]}]}]}};
exports.Agent={create:async()=>({agentId:'agent-new',send:(_m,o)=>new Promise((_resolve,reject)=>{
  if(!o.signal){reject(new Error('no signal passed'));return;}
  process.stdout.write('send started\n');
  o.signal.addEventListener('abort',()=>{const e=new Error('The operation was aborted');e.name='AbortError';e.code='ABORT_ERR';reject(e);},{once:true});
})})};`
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
	fmt.Fprintln(stdin, `{"type":"start","model":{"id":"composer-2.5"}}`)
	fmt.Fprintln(stdin, `{"type":"prompt","text":"hi"}`)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	aborted := false
	for scanner.Scan() {
		if scanner.Text() == "send started" {
			fmt.Fprintln(stdin, `{"type":"cancel"}`)
			continue
		}
		line, ok := strings.CutPrefix(scanner.Text(), cursorSDKMarker)
		if !ok {
			continue
		}
		var event cursorSDKEvent
		if json.Unmarshal([]byte(line), &event) != nil {
			continue
		}
		switch event.Type {
		case "send_aborted":
			if event.Action != "cancel_while_starting" {
				t.Fatalf("send_aborted action %q", event.Action)
			}
			aborted = true
		case "result":
			if event.Status != "cancelled" || !aborted {
				t.Fatalf("result %s (send_aborted seen=%v), want cancelled after send_aborted", line, aborted)
			}
			return
		case "error", "fatal":
			t.Fatalf("bridge error: %s", line)
		}
	}
	t.Fatalf("bridge ended without a result")
}
