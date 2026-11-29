package agycli

import (
	"os"
	"path/filepath"
	"testing"
)

const pendingRoot = "11111111-aaaa-4bbb-8ccc-000000000001"

func pendingWrite(t *testing.T, home string, parts ...string) {
	t.Helper()
	path := filepath.Join(append([]string{home, ".gemini", "antigravity-cli", "brain"}, parts[:len(parts)-1]...)...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(parts[len(parts)-1]), 0o600); err != nil {
		t.Fatal(err)
	}
}

// T3 Code #39989: a high-priority message agy has not read (a finished background task) is a wake it is about to
// answer; a read one, a low-priority one, or a transcript that ends on agy's own reply is not.
func TestAgyPendingWakeFromInboxAndTranscript(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files [][]string
		want  bool
	}{
		{"unread high", [][]string{{pendingRoot, ".system_generated", "messages", "m1.json", `{"id":"m1","sender":"x/task-2","priority":"MESSAGE_PRIORITY_HIGH"}`}}, true},
		{"read high", [][]string{
			{pendingRoot, ".system_generated", "messages", "m1.json", `{"id":"m1","priority":"MESSAGE_PRIORITY_HIGH"}`},
			{pendingRoot, ".system_generated", "messages", "read.json", `{"m1":true}`},
		}, false},
		{"unread low", [][]string{{pendingRoot, ".system_generated", "messages", "m1.json", `{"id":"m1","priority":"MESSAGE_PRIORITY_LOW"}`}}, false},
		{"dequeued wake", [][]string{{pendingRoot, ".system_generated", "logs", "transcript.jsonl", `{"type":"PLANNER_RESPONSE","content":"started"}` + "\n" + `{"type":"SYSTEM_MESSAGE","content":"sender=x/task-2 priority=MESSAGE_PRIORITY_HIGH content=done"}` + "\n"}}, true},
		{"answered wake", [][]string{{pendingRoot, ".system_generated", "logs", "transcript.jsonl", `{"type":"SYSTEM_MESSAGE","content":"priority=MESSAGE_PRIORITY_HIGH"}` + "\n" + `{"type":"PLANNER_RESPONSE","content":"ok"}` + "\n"}}, false},
		{"no record", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			for _, f := range tc.files {
				pendingWrite(t, home, f...)
			}
			wake, _ := agyACPOutcome{home: home}.PendingWork(pendingRoot, nil)
			if wake != tc.want {
				t.Fatalf("wake = %v, want %v", wake, tc.want)
			}
		})
	}
}

// T3 Code #45102, #39519: a subagent launched by this turn holds it until its message, or the runtime's "has gone
// idle" notice naming it, reaches the parent's inbox, or its record says it was killed. A child launched by an
// earlier turn holds nothing.
func TestAgyChildrenAtWork(t *testing.T) {
	const child = "22222222-aaaa-4bbb-8ccc-000000000002"
	launch := `{"id":"l1","sender":"` + pendingRoot + `","priority":"MESSAGE_PRIORITY_HIGH","sourceMetadata":{"tool":{"conversationId":"` + pendingRoot + `","toolCall":{"id":"call_launch","name":"invoke_subagent"}}}}`
	base := [][]string{
		{pendingRoot, ".system_generated", "subagents", child + ".json", `{"state":"SUBAGENT_STATE_RUNNING"}`},
		{child, ".system_generated", "messages", "l1.json", launch},
	}
	for _, tc := range []struct {
		name  string
		extra [][]string
		ids   []string
		want  bool
	}{
		{"at work", nil, []string{"call_launch"}, true},
		{"earlier turn", nil, []string{"call_other"}, false},
		{"reported", [][]string{{pendingRoot, ".system_generated", "messages", "r1.json", `{"id":"r1","sender":"` + child + `","priority":"MESSAGE_PRIORITY_HIGH"}`}}, []string{"call_launch"}, false},
		{"gone idle", [][]string{{pendingRoot, ".system_generated", "messages", "r1.json", `{"id":"r1","sender":"system","priority":"MESSAGE_PRIORITY_HIGH","sourceMetadata":{"conversationId":"` + child + `"}}`}}, []string{"call_launch"}, false},
		{"killed", [][]string{{pendingRoot, ".system_generated", "subagents", child + ".json", `{"state":"SUBAGENT_STATE_KILLED"}`}}, []string{"call_launch"}, false},
		{"swarm parked", [][]string{{pendingRoot, ".system_generated", "swarm", "members.json", `{"members":{"w1":{"conversation_id":"` + child + `","role":"worker","wake_mode":"mentions"}}}`}}, []string{"call_launch"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			for _, f := range append(append([][]string{}, base...), tc.extra...) {
				pendingWrite(t, home, f...)
			}
			_, children := agyACPOutcome{home: home}.PendingWork(pendingRoot, tc.ids)
			if children != tc.want {
				t.Fatalf("children at work = %v, want %v", children, tc.want)
			}
		})
	}
}
