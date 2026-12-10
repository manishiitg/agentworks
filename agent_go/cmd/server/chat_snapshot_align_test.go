package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

func TestChatTypedMessageKeyMatchesSnapshotKey(t *testing.T) {
	textPtr := &llmtypes.TextContent{Text: "ptr <hello> & \"world\"\u2028"}
	thinkPtr := &llmtypes.ThinkingContent{Thinking: "step 1 -> step 2"}
	imgPtr := &llmtypes.ImageContent{SourceType: "base64", MediaType: "image/png", Data: "AAAA"}
	docPtr := &llmtypes.DocumentContent{
		SourceType:      "url",
		MediaType:       "application/pdf",
		Data:            "https://example.com/a.pdf",
		Title:           "Spec",
		Context:         "ref",
		EnableCitations: true,
	}
	tcPtr := &llmtypes.ToolCall{
		ID:   "call_1",
		Type: "function",
		FunctionCall: &llmtypes.FunctionCall{
			Name:      "read_file",
			Arguments: `{"path":"/a/b","flag":true}`,
		},
		ThoughtSignature: "sig-123",
	}
	tcrPtr := &llmtypes.ToolCallResponse{
		ToolCallID: "call_1",
		Name:       "read_file",
		Content:    "file <content> & ok",
		IsError:    true,
		Images:     []llmtypes.ImageContent{{SourceType: "base64", MediaType: "image/jpeg", Data: "BBBB"}},
	}

	cases := []struct {
		name string
		msg  llmtypes.MessageContent
	}{
		{name: "nil_parts", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: nil}},
		{name: "empty_parts", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{}}},
		{name: "text_val_and_ptr", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "hi <x>&y"}, textPtr, (*llmtypes.TextContent)(nil), nil}}},
		{name: "thinking", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.ThinkingContent{Thinking: "hmm"}, thinkPtr}}},
		{name: "image", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.ImageContent{SourceType: "url", MediaType: "image/webp", Data: "https://example.com/i.webp"}, imgPtr}}},
		{name: "document", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.DocumentContent{SourceType: "base64", MediaType: "application/pdf", Data: "JVBERi0="}, docPtr}}},
		{name: "tool_call_with_and_without_fn", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeAI, Parts: []llmtypes.ContentPart{llmtypes.ToolCall{ID: "c0", Type: "function"}, tcPtr}}},
		{name: "tool_call_response_images_variants", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeTool, Parts: []llmtypes.ContentPart{
			llmtypes.ToolCallResponse{ToolCallID: "c0", Name: "run", Content: "ok", IsError: false, Images: nil},
			llmtypes.ToolCallResponse{ToolCallID: "c1", Name: "run", Content: "ok2", IsError: false, Images: []llmtypes.ImageContent{}},
			tcrPtr,
		}}},
		{name: "generic_map_fallback", msg: llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeGeneric, Parts: []llmtypes.ContentPart{map[string]any{"z": 1, "a": []any{"x", true}}}}},
	}

	var typedBuf, rawBuf bytes.Buffer
	enc := json.NewEncoder(&typedBuf)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.msg)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			want, err := chatSnapshotMessageKey(raw, &rawBuf)
			if err != nil {
				t.Fatalf("chatSnapshotMessageKey: %v", err)
			}
			got, err := chatTypedMessageKey(tc.msg, &typedBuf, enc)
			if err != nil {
				t.Fatalf("chatTypedMessageKey: %v", err)
			}
			if got != want {
				t.Fatalf("key mismatch for %s:\n typed canonical: %s\n   raw canonical: %s", tc.name, typedBuf.String(), rawBuf.String())
			}
		})
	}
}

func TestAlignTypedChatHistoriesPreservesPointersAndOrder(t *testing.T) {
	msg := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}
	existing := []llmtypes.MessageContent{
		msg(llmtypes.ChatMessageTypeHuman, "q1"),
		msg(llmtypes.ChatMessageTypeAI, "a1-only-on-disk"),
		msg(llmtypes.ChatMessageTypeHuman, "q2"),
		msg(llmtypes.ChatMessageTypeAI, "a2"),
	}
	incoming := []llmtypes.MessageContent{
		msg(llmtypes.ChatMessageTypeHuman, "q1"),
		msg(llmtypes.ChatMessageTypeHuman, "q2"),
		msg(llmtypes.ChatMessageTypeAI, "a2"),
		msg(llmtypes.ChatMessageTypeHuman, "q3"),
		msg(llmtypes.ChatMessageTypeAI, "a3"),
	}

	merged := mergeRestoredChatHistoryBody(existing, incoming)
	wantTexts := []string{"q1", "a1-only-on-disk", "q2", "a2", "q3", "a3"}
	if len(merged) != len(wantTexts) {
		t.Fatalf("len(merged) = %d, want %d", len(merged), len(wantTexts))
	}
	for i, want := range wantTexts {
		got := merged[i].Parts[0].(llmtypes.TextContent).Text
		if got != want {
			t.Fatalf("merged[%d] = %q, want %q", i, got, want)
		}
	}
	// Existing rows must keep their original Parts slice backing pointer (zero re-decode).
	for i := range existing {
		if &merged[i].Parts[0] != &existing[i].Parts[0] {
			t.Fatalf("merged[%d] re-allocated Parts slice; expected pointer reuse from existing[%d]", i, i)
		}
	}
	// Newly added incoming rows must keep their original Parts slice backing pointer.
	if &merged[4].Parts[0] != &incoming[3].Parts[0] || &merged[5].Parts[0] != &incoming[4].Parts[0] {
		t.Fatalf("newly appended rows did not reuse incoming Parts slice pointers")
	}
}

// #6803: a reply with the same words as an earlier one replaced it, so the earlier turn had no reply.
func TestAlignChatHistoriesKeepsRepeatedReplies(t *testing.T) {
	msg := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}
	human, ai := llmtypes.ChatMessageTypeHuman, llmtypes.ChatMessageTypeAI
	saved := []llmtypes.MessageContent{msg(human, "q1"), msg(ai, "Done.")}
	turn := []llmtypes.MessageContent{msg(human, "q2"), msg(ai, "Done.")}
	want := "q1 Done. q2 Done. "
	texts := func(rows []llmtypes.MessageContent) (out string) {
		for _, row := range rows {
			out += row.Parts[0].(llmtypes.TextContent).Text + " "
		}
		return out
	}
	typed := mergeRestoredChatHistoryBody(saved, turn)
	if got := texts(typed); got != want {
		t.Fatalf("the new turn's rows: got %q, want %q", got, want)
	}
	// Saving the same turn again, alone or with the whole chat, adds nothing.
	for _, again := range [][]llmtypes.MessageContent{turn, typed} {
		if got := texts(mergeRestoredChatHistoryBody(typed, again)); got != want {
			t.Fatalf("saved again: got %q, want %q", got, want)
		}
	}
	savedRaw, err := chatHistoryToRaw(saved)
	if err != nil {
		t.Fatal(err)
	}
	turnRaw, err := chatHistoryToRaw(turn)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := alignChatHistories(savedRaw, turnRaw); err != nil || len(raw) != 4 {
		t.Fatalf("raw rows: %d, %v", len(raw), err)
	}
	if raw, _, _, err := alignRawAndTypedChatHistories(savedRaw, turn); err != nil || len(raw) != 4 {
		t.Fatalf("saved rows: %d, %v", len(raw), err)
	}
}

func TestAlignRawAndTypedChatHistoriesOnlyRedecodesGapRows(t *testing.T) {
	msg := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}

	var oldRaw []json.RawMessage
	oldRaw = append(oldRaw, json.RawMessage(`{"Role":"system","Parts":[{"Text":"old-sys"}]}`))
	var incoming []llmtypes.MessageContent
	incoming = append(incoming, msg(llmtypes.ChatMessageTypeSystem, "new-sys"))

	for i := 0; i < 40; i++ {
		text := fmt.Sprintf("shared-%d", i)
		m := msg(llmtypes.ChatMessageTypeHuman, text)
		// Add trace enrichment on disk row 5 to verify disk JSON is preserved.
		if i == 5 {
			oldRaw = append(oldRaw, json.RawMessage(fmt.Sprintf(`{"Role":"human","Parts":[{"Text":%q}],"trace_id":"keep-me"}`, text)))
		} else {
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			oldRaw = append(oldRaw, b)
		}
		incoming = append(incoming, m)
		if i == 10 || i == 25 {
			gap, err := json.Marshal(msg(llmtypes.ChatMessageTypeAI, fmt.Sprintf("disk-only-gap-%d", i)))
			if err != nil {
				t.Fatal(err)
			}
			oldRaw = append(oldRaw, gap)
		}
	}
	// Add 3 new incoming tail messages.
	for i := 0; i < 3; i++ {
		incoming = append(incoming, msg(llmtypes.ChatMessageTypeAI, fmt.Sprintf("new-tail-%d", i)))
	}

	mergedRaw, mergedTyped, redecoded, err := alignRawAndTypedChatHistories(oldRaw, incoming)
	if err != nil {
		t.Fatalf("alignRawAndTypedChatHistories: %v", err)
	}
	wantLen := 1 + 40 + 2 + 3
	if len(mergedRaw) != wantLen || len(mergedTyped) != wantLen {
		t.Fatalf("merged lengths = (%d, %d), want %d", len(mergedRaw), len(mergedTyped), wantLen)
	}
	if redecoded != 2 {
		t.Fatalf("redecoded = %d, want 2 (only the 2 old-only gap rows)", redecoded)
	}
	// Updated system prompt must replace old system prompt.
	if mergedTyped[0].Parts[0].(llmtypes.TextContent).Text != "new-sys" {
		t.Fatalf("mergedTyped[0] = %+v, want new-sys", mergedTyped[0])
	}
	// Disk trace enrichment on shared-5 (index 1+5 = 6) must be preserved in mergedRaw.
	if !bytes.Contains(mergedRaw[6], []byte(`"trace_id":"keep-me"`)) {
		t.Fatalf("expected trace_id enrichment preserved in mergedRaw[6], got %s", string(mergedRaw[6]))
	}
	// Matched typed rows must reuse incoming Parts slice pointers without re-decoding.
	if &mergedTyped[6].Parts[0] != &incoming[6].Parts[0] {
		t.Fatalf("expected matched row 6 to reuse incoming Parts slice pointer")
	}
}

func TestReplaceConversationHistoryRecordsMismatchIndex(t *testing.T) {
	msg := func(role llmtypes.ChatMessageType, text string) llmtypes.MessageContent {
		return llmtypes.MessageContent{Role: role, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: text}}}
	}
	api := &StreamingAPI{
		conversationHistory: map[string][]llmtypes.MessageContent{
			"sess-1": {
				msg(llmtypes.ChatMessageTypeSystem, "sys"),
				msg(llmtypes.ChatMessageTypeHuman, "m0"),
				msg(llmtypes.ChatMessageTypeAI, "m1"),
				msg(llmtypes.ChatMessageTypeHuman, "m2"),
			},
		},
		resumeHistorySources: map[string]*resumeHistorySource{
			"sess-1": {
				persistedBody:   3,
				persistedSystem: true,
				prefixStable:    true,
			},
		},
	}

	next := []llmtypes.MessageContent{
		msg(llmtypes.ChatMessageTypeSystem, "sys"),
		msg(llmtypes.ChatMessageTypeHuman, "m0"),
		msg(llmtypes.ChatMessageTypeAI, "m1"),
		msg(llmtypes.ChatMessageTypeHuman, "m2-changed"),
	}
	api.replaceConversationHistoryLocked("sess-1", next)
	src := api.resumeHistorySources["sess-1"]
	if src.prefixStable {
		t.Fatal("expected prefixStable=false after prefix mutation")
	}
	if src.unstableReason != "prefix_mismatch" || src.unstableMismatchIdx != 2 {
		t.Fatalf("got unstableReason=%q unstableMismatchIdx=%d, want prefix_mismatch / 2", src.unstableReason, src.unstableMismatchIdx)
	}
}
