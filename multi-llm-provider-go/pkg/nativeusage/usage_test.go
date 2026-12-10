package nativeusage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// PLAT-872: mirrors, growing message usage and inclusive snapshots must not
// create a second charge. Fixtures retain the actual CLI accounting shapes.
func TestNativeUsageConservation(t *testing.T) {
	cases := []struct {
		provider, rows, child string
		count                 int
		input, output, cache  int64
	}{
		{"claude-code", `{"type":"user","uuid":"turn1","sessionId":"native"}
{"type":"assistant","sessionId":"native","timestamp":"2026-10-25T12:00:00Z","message":{"id":"msg1","model":"model-a","content":[{"type":"text","text":"partial"}],"usage":{"input_tokens":10,"output_tokens":2,"cache_read_input_tokens":4}}}
{"type":"assistant","sessionId":"native","timestamp":"2026-10-25T12:01:00Z","message":{"id":"msg1","model":"model-a","content":[{"type":"tool_use","id":"tool1","name":"Agent"}],"usage":{"input_tokens":10,"output_tokens":8,"cache_read_input_tokens":4}}}
{"type":"assistant","sessionId":"native","message":{"id":"child1","model":"model-b","usage":{"input_tokens":3,"output_tokens":2}}}
{"type":"cost-state","sessionId":"native","modelUsage":{"model-a":{"inputTokens":10,"outputTokens":8},"model-b":{"inputTokens":3,"outputTokens":2}}}
`, `{"type":"assistant","sessionId":"native","message":{"id":"child1","model":"model-b","usage":{"input_tokens":3,"output_tokens":2}}}
`, 2, 13, 10, 4},
		{"codex-cli", `{"type":"session_meta","payload":{"id":"native"}}
{"type":"turn_context","payload":{"turn_id":"turn1","model":"model-a"}}
{"type":"token_usage_record","payload":{"turn_id":"turn1","response_id":"response1","usage":{"input_tokens":13,"cached_input_tokens":4,"output_tokens":8}}}
{"type":"token_usage_record","payload":{"turn_id":"turn1","response_id":"response1","usage":{"input_tokens":13,"cached_input_tokens":4,"output_tokens":8}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":13,"cached_input_tokens":4,"output_tokens":8}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":13,"cached_input_tokens":4,"output_tokens":8}}}}
`, "", 1, 13, 8, 4},
		{"muse-cli", `{"sequence":1,"payload":{"kind":"run","run_id":"run1","event":{"kind":"goal_usage_attribution","record":{"usage_family":"provider","usage_id":"usage1","owner":{"owner_type":"main_root","run_id":"run1"},"quantity":{"reported":true,"unit":"tokens","input_tokens":13,"cached_tokens":4,"output_tokens":8}}}}}
{"sequence":2,"payload":{"kind":"run","run_id":"run1","event":{"kind":"model_completed","model":"model-a","usage":{"input_tokens":13,"cached_tokens":4,"output_tokens":8}}}}
{"sequence":3,"payload":{"kind":"run","event":{"kind":"goal_usage_attribution","record":{"usage_family":"tool","usage_id":"tool1","quantity":{"reported":true,"unit":"tokens","input_tokens":99}}}}}
`, `{"sequence":1,"payload":{"kind":"run","run_id":"child1","event":{"kind":"goal_usage_attribution","record":{"usage_family":"provider","usage_id":"usage2","owner":{"owner_type":"reminder_child","run_id":"child1"},"quantity":{"reported":true,"unit":"tokens","input_tokens":3,"output_tokens":2}}}}}
{"sequence":2,"payload":{"kind":"run","run_id":"child1","event":{"kind":"model_completed","model":"model-b","usage":{"input_tokens":3,"output_tokens":2}}}}
`, 2, 16, 10, 4},
		{"pi-cli", `{"type":"session","id":"native"}
{"type":"message","id":"msg1","message":{"role":"assistant","model":"model-a","usage":{"input":13,"output":8,"cacheRead":4,"cost":{"total":0.0125}}}}
`, "", 1, 13, 8, 4},
		{"cursor-cli", ``, "", 0, 0, 0, 0},
		{"agy-cli", ``, "", 0, 0, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "native.jsonl")
			if err := os.WriteFile(path, []byte(tc.rows), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.child != "" {
				child := filepath.Join(filepath.Dir(path), "subagent", "child1", "session.jsonl")
				if tc.provider == "claude-code" {
					child = filepath.Join(path[:len(path)-len(".jsonl")], "subagents", "agent-child1.jsonl")
				}
				if err := os.MkdirAll(filepath.Dir(child), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(child, []byte(tc.child), 0600); err != nil {
					t.Fatal(err)
				}
			}
			s, err := Read(context.Background(), tc.provider, "native", path)
			if err != nil {
				t.Fatal(err)
			}
			if !s.CaughtUp || s.Gaps != 0 || len(s.Records) != tc.count {
				t.Fatalf("coverage %+v", s)
			}
			var input, output, cache int64
			keys := map[string]bool{}
			for _, r := range s.Records {
				if tc.provider == "claude-code" && r.ID == "msg1" && r.Timestamp.Minute() != 0 {
					t.Fatal("growing usage moved to a later generation")
				}
				if tc.provider == "claude-code" && r.ID == "child1" && r.OwnerType != "helper" {
					t.Fatal("helper identity must come from its own file")
				}
				input += r.Input
				output += r.Output
				cache += r.CacheRead
				key := r.Key(tc.provider, "account")
				if keys[key] {
					t.Fatal("source charged twice")
				}
				keys[key] = true
			}
			if input != tc.input || output != tc.output || cache != tc.cache {
				t.Fatalf("usage=%d/%d/%d want=%d/%d/%d", input, output, cache, tc.input, tc.output, tc.cache)
			}
			switch tc.provider {
			case "muse-cli":
				if s.Private.ContextUsed != 13 {
					t.Fatalf("muse ContextUsed = %d, want 13 (main root, not helper)", s.Private.ContextUsed)
				}
			case "pi-cli":
				if s.Private.ContextUsed != 17 {
					t.Fatalf("pi ContextUsed = %d, want 17 (input + cacheRead)", s.Private.ContextUsed)
				}
				if s.Records[0].EstimatedUSD == nil || *s.Records[0].EstimatedUSD != 0.0125 {
					t.Fatalf("pi EstimatedUSD = %v, want 0.0125", s.Records[0].EstimatedUSD)
				}
			}
			// A second reader (foreground vs runtime) must produce the same keys.
			again, err := Read(context.Background(), tc.provider, "native", path)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range again.Records {
				if !keys[r.Key(tc.provider, "account")] {
					t.Fatal("reader changed source identity")
				}
			}
		})
	}
}

func TestNativeUsageReaderIncrementalSkipAppendTruncateRotateAndPartialLine(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "native.jsonl")
	subDir := filepath.Join(dir, "native", "subagents")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	childPath := filepath.Join(subDir, "agent-sub1.jsonl")

	line1 := `{"type":"user","uuid":"turn1","sessionId":"native"}` + "\n" +
		`{"type":"assistant","sessionId":"native","timestamp":"2026-12-06T12:00:00Z","message":{"id":"msg1","model":"model-a","usage":{"input_tokens":10,"output_tokens":5}}}` + "\n"
	childLine := `{"type":"assistant","sessionId":"native","timestamp":"2026-12-06T12:00:05Z","message":{"id":"child1","model":"model-b","usage":{"input_tokens":4,"output_tokens":2}}}` + "\n"
	if err := os.WriteFile(mainPath, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childPath, []byte(childLine), 0o600); err != nil {
		t.Fatal(err)
	}

	reader := NewReader()
	ctx := context.Background()

	// 1. Cold read parses both files.
	s1, st1, err := reader.Read(ctx, "claude-code", "native", mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if st1.Files != 2 || st1.SkippedUnchanged != 0 || st1.BytesRead != int64(len(line1)+len(childLine)) || len(s1.Records) != 2 {
		t.Fatalf("cold read mismatch: stats=%+v records=%d", st1, len(s1.Records))
	}

	// 2. Unchanged poll skips both files with 0 bytes read.
	s2, st2, err := reader.Read(ctx, "claude-code", "native", mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if st2.SkippedUnchanged != 2 || st2.BytesRead != 0 || len(s2.Records) != 2 {
		t.Fatalf("unchanged poll must skip both files: stats=%+v records=%d", st2, len(s2.Records))
	}

	// 3. Append to main file only: skips unchanged child file, reads only appended tail bytes, preserves turn carry-over.
	line2 := `{"type":"assistant","sessionId":"native","timestamp":"2026-12-06T12:01:00Z","message":{"id":"msg2","model":"model-a","usage":{"input_tokens":20,"output_tokens":7}}}` + "\n"
	f, err := os.OpenFile(mainPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line2); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	s3, st3, err := reader.Read(ctx, "claude-code", "native", mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if st3.SkippedUnchanged != 1 || st3.BytesRead != int64(len(line2)) || len(s3.Records) != 3 {
		t.Fatalf("append poll must read only tail bytes: stats=%+v want_bytes=%d records=%d", st3, len(line2), len(s3.Records))
	}
	var msg2Turn string
	for _, rec := range s3.Records {
		if rec.ID == "msg2" {
			msg2Turn = rec.TurnID
		}
	}
	if msg2Turn != "turn1" {
		t.Fatalf("turn carry-over lost on incremental append: got %q, want turn1", msg2Turn)
	}

	// 4. Partial trailing line without newline sets CaughtUp=false without advancing offset past it; completing the line finishes cleanly.
	partialPrefix := `{"type":"assistant","sessionId":"native","timestamp":"2026-12-06T12:02:00Z","message":{"id":"msg3"`
	partialSuffix := `,"model":"model-a","usage":{"input_tokens":30,"output_tokens":9}}}` + "\n"
	f, err = os.OpenFile(mainPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(partialPrefix)
	_ = f.Close()
	s4, st4, err := reader.Read(ctx, "claude-code", "native", mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if s4.CaughtUp || len(s4.Records) != 3 || st4.BytesRead != int64(len(partialPrefix)) {
		t.Fatalf("partial line handling failed: caughtUp=%v records=%d stats=%+v", s4.CaughtUp, len(s4.Records), st4)
	}
	f, err = os.OpenFile(mainPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(partialSuffix)
	_ = f.Close()
	s5, st5, err := reader.Read(ctx, "claude-code", "native", mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if !s5.CaughtUp || len(s5.Records) != 4 || st5.BytesRead != int64(len(partialPrefix)+len(partialSuffix)) {
		t.Fatalf("completed partial line failed: caughtUp=%v records=%d stats=%+v", s5.CaughtUp, len(s5.Records), st5)
	}

	// 5. Truncate resets that file to offset 0 cleanly.
	truncated := `{"type":"assistant","sessionId":"native","timestamp":"2026-12-06T12:03:00Z","message":{"id":"msg-trunc","model":"model-a","usage":{"input_tokens":5,"output_tokens":1}}}` + "\n"
	if err := os.WriteFile(mainPath, []byte(truncated), 0o600); err != nil {
		t.Fatal(err)
	}
	s6, st6, err := reader.Read(ctx, "claude-code", "native", mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if st6.Resets != 1 || st6.BytesRead != int64(len(truncated)) || len(s6.Records) != 2 {
		t.Fatalf("truncate reset failed: stats=%+v records=%d", st6, len(s6.Records))
	}

	// 6. Atomic replace (new inode, even with same or larger size) resets cleanly.
	rotated := `{"type":"assistant","sessionId":"native","timestamp":"2026-12-06T12:04:00Z","message":{"id":"msg-rot-1","model":"model-a","usage":{"input_tokens":11,"output_tokens":2}}}` + "\n" +
		`{"type":"assistant","sessionId":"native","timestamp":"2026-12-06T12:04:01Z","message":{"id":"msg-rot-2","model":"model-a","usage":{"input_tokens":12,"output_tokens":3}}}` + "\n"
	tmpPath := mainPath + ".rotated"
	if err := os.WriteFile(tmpPath, []byte(rotated), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpPath, mainPath); err != nil {
		t.Fatal(err)
	}
	s7, st7, err := reader.Read(ctx, "claude-code", "native", mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if st7.Resets != 1 || st7.BytesRead != int64(len(rotated)) || len(s7.Records) != 3 {
		t.Fatalf("rotate reset failed: stats=%+v records=%d", st7, len(s7.Records))
	}
}

func TestPiNativeUsagePreservesMessageProviderPrefix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pi.jsonl")
	rows := `{"type":"session","id":"native"}
{"type":"message","id":"msg1","message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-neon","usage":{"input":100,"output":25,"cacheRead":50,"cost":{"total":0}}}}
`
	if err := os.WriteFile(path, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Read(context.Background(), "pi-cli", "native", path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(s.Records))
	}
	if got := s.Records[0].Model; got != "google-ai-ultra/gemini-4-neon" {
		t.Fatalf("Model = %q, want %q", got, "google-ai-ultra/gemini-4-neon")
	}
}
