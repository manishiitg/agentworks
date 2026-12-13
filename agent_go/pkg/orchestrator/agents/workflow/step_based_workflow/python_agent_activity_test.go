package step_based_workflow

import (
	"strings"
	"testing"
)

// #6485: the Runs page shows what an AI step's agent did from its provider
// transcript. Tool start/end share an ID, streamed chunks and process notes stay
// out, and a half-written last line is left for the next live read.
func TestParsePythonAgentActivityReadsCompleteTranscriptLines(t *testing.T) {
	transcript := strings.Join([]string{
		`2026-12-09T10:31:00Z [process] provider_transcript: normalized messages`,
		`2026-12-09T10:31:01Z [user_message] {"timestamp":"2026-12-09T10:31:01Z","type":"user_message","text":"Triage the logs"}`,
		`2026-12-09T10:31:02Z [provider_chunk] {"source":"llm","delta":true,"text":"Look"}`,
		`2026-12-09T10:31:03Z [tool_call] {"timestamp":"2026-12-09T10:31:03Z","type":"tool_call","tool_call":{"tool_call_id":"c1","tool_name":"execute_shell_command","arguments":"{\"command\":\"grep -c ERROR logs.txt\"}","status":"running"}}`,
		`2026-12-09T10:31:04Z [tool_call] {"timestamp":"2026-12-09T10:31:04Z","type":"tool_call","tool_call":{"tool_call_id":"c1","tool_name":"execute_shell_command","arguments":"{\"command\":\"grep -c ERROR logs.txt\"}","result":"12\n","status":"completed"}}`,
		`2026-12-09T10:31:05Z [assistant_message] {"timestamp":"2026-12-09T10:31:05Z","type":"assistant_message","text":"Errors are up."}`,
		`2026-12-09T10:31:06Z [tool_call] {"timestamp":"2026-12-09T10:31:06Z","type":"tool_call","tool_call":{"tool_call_id":"c2","tool_name":"rea`,
	}, "\n")
	items, consumed := parsePythonAgentActivity(strings.NewReader(transcript))
	if want := int64(strings.LastIndex(transcript, "\n") + 1); consumed != want {
		t.Fatalf("consumed %d bytes, want %d (only complete lines)", consumed, want)
	}
	if len(items) != 4 {
		t.Fatalf("got %d items, want asked + tool start + tool end + said: %+v", len(items), items)
	}
	if items[0].Kind != "asked" || items[0].Text != "Triage the logs" {
		t.Fatalf("first item = %+v", items[0])
	}
	if items[1].ID != "c1" || items[1].Status != "running" || items[1].Text != "grep -c ERROR logs.txt" {
		t.Fatalf("tool start = %+v", items[1])
	}
	if items[2].ID != "c1" || items[2].Status != "completed" || items[2].Result != "12" {
		t.Fatalf("tool end = %+v", items[2])
	}
	if items[3].Kind != "said" || items[3].Text != "Errors are up." {
		t.Fatalf("said = %+v", items[3])
	}
}

func TestParsePythonAgentActivityThinkingAndCapitalizedToolKeys(t *testing.T) {
	transcript := strings.Join([]string{
		`2026-12-13T05:30:01Z [thinking] {"timestamp":"2026-12-13T05:30:01Z","text":"Opening ","delta":true}`,
		`2026-12-13T05:30:02Z [thinking] {"timestamp":"2026-12-13T05:30:02Z","text":"the portal.","delta":true}`,
		`2026-12-13T05:30:03Z [tool_call] {"timestamp":"2026-12-13T05:30:03Z","type":"tool_call","tool_call":{"tool_call_id":"agy-step-2","tool_name":"run_command","arguments":"{\"CommandLine\":\"ls -la statements/\"}","status":"running"}}`,
		`2026-12-13T05:30:04Z [tool_call] {"timestamp":"2026-12-13T05:30:04Z","type":"tool_call","tool_call":{"tool_call_id":"agy-step-3","tool_name":"read_file","arguments":"{\"Path\":\"statements/dec.csv\"}","status":"completed","result":"ok"}}`,
		`2026-12-13T05:30:05Z [thinking] {"timestamp":"2026-12-13T05:30:05Z","text":"All statements look valid."}`,
		"",
	}, "\n")
	items, _ := parsePythonAgentActivity(strings.NewReader(transcript))
	if len(items) != 4 {
		t.Fatalf("got %d items, want 4: %+v", len(items), items)
	}
	if items[0].Kind != "thinking" || !items[0].Delta || items[0].Text != "Opening the portal." {
		t.Fatalf("coalesced thinking = %+v", items[0])
	}
	if items[1].Tool != "run_command" || items[1].Text != "ls -la statements/" || !strings.Contains(items[1].Args, `"CommandLine"`) {
		t.Fatalf("run_command summary = %+v", items[1])
	}
	if items[2].Tool != "read_file" || items[2].Text != "statements/dec.csv" || items[2].FullResult != "ok" {
		t.Fatalf("read_file summary = %+v", items[2])
	}
	if items[3].Kind != "thinking" || items[3].Delta || items[3].Text != "All statements look valid." {
		t.Fatalf("whole thinking = %+v", items[3])
	}
}
