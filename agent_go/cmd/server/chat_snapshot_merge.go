package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// mergeChatConversationSnapshots merges two snapshots, not a provider's text
// transcript. Keep raw message identities: projecting tool rows to role/text
// turns every tool-only row into the same key and corrupts later alignments.
// The result contains both input sequences in order, so replaying either
// snapshot is idempotent. Repeated equal rows keep their occurrence count.
func mergeChatConversationSnapshots(canonical, incoming map[string]interface{}) ([]json.RawMessage, error) {
	old, ok := builderConversationRawHistory(canonical)
	if !ok {
		return nil, fmt.Errorf("invalid canonical conversation history")
	}
	next, ok := builderConversationRawHistory(incoming)
	if !ok {
		return nil, fmt.Errorf("invalid incoming conversation history")
	}
	return alignChatHistories(old, next)
}

// alignChatHistories is the one merge every conversation writer uses. It walks
// next in order, matching each row to the next equal row of old at or after
// the previous match; rows only old has stay where they are, and rows only
// next has are inserted at their place in that walk. So a writer that saves
// its cumulative history, or only a tail window, never duplicates rows old
// already holds.
//
// A system prompt is regenerated every turn (it carries turn-local data such
// as the time), so it never matches: the newest one replaces old's leading
// system prompts instead of being inserted next to them. (server A 2026-09-25: a
// builder chat had 18 system prompts and 37,882 rows, 1,407 of them unique,
// after a concatenating merge re-appended the whole history every turn.)
type chatAlignPick struct {
	fromOld bool
	idx     int
	nextIdx int // >= 0 when fromOld matched next[nextIdx], else -1
}

type chatRowKind int

const (
	chatRowOther   chatRowKind = iota // a tool call or its result: its ID makes it unique
	chatRowMessage                    // a person's message
	chatRowReply                      // text only
)

func chatTypedRowKind(m llmtypes.MessageContent) chatRowKind {
	switch m.Role {
	case llmtypes.ChatMessageTypeHuman:
		return chatRowMessage
	case llmtypes.ChatMessageTypeAI:
		for _, part := range m.Parts {
			switch part.(type) {
			case llmtypes.ToolCall, *llmtypes.ToolCall:
				return chatRowOther
			}
		}
		return chatRowReply
	}
	return chatRowOther
}

func chatRawRowKind(raw json.RawMessage) chatRowKind {
	var row struct {
		Role  llmtypes.ChatMessageType
		Parts []map[string]json.RawMessage
	}
	if json.Unmarshal(raw, &row) != nil {
		return chatRowOther
	}
	m := llmtypes.MessageContent{Role: row.Role}
	for _, part := range row.Parts {
		if _, ok := part["FunctionCall"]; ok {
			m.Parts = append(m.Parts, llmtypes.ToolCall{})
		}
	}
	return chatTypedRowKind(m)
}

// alignChatKeyIndices computes the index-level alignment plan between oldKeys
// and nextKeys with identical semantics to alignChatHistories: next is walked
// in order, matching each row to the next equal old row at or after cursor;
// old-only gap rows stay in place and unmatched next rows are inserted at their
// place in the walk.
//
// A message old does not have starts a new turn, so a reply after it is new too, even when an earlier reply says the
// same ("Done."): matching it would move the earlier reply to the end and leave its turn without one (#6803).
func alignChatKeyIndices(oldKeys, nextKeys [][32]byte, kind func(next int) chatRowKind) []chatAlignPick {
	positions := make(map[[32]byte][]int, len(oldKeys))
	for i, key := range oldKeys {
		positions[key] = append(positions[key], i)
	}
	picks := make([]chatAlignPick, 0, len(oldKeys)+len(nextKeys))
	var pending []int
	cursor := 0
	newTurn := false
	for j, key := range nextKeys {
		candidates := positions[key]
		pos := sort.SearchInts(candidates, cursor)
		if rowKind := kind(j); pos == len(candidates) || newTurn && rowKind == chatRowReply {
			newTurn = newTurn || rowKind == chatRowMessage
			pending = append(pending, j)
			continue
		}
		newTurn = false
		match := candidates[pos]
		for g := cursor; g < match; g++ {
			picks = append(picks, chatAlignPick{fromOld: true, idx: g, nextIdx: -1})
		}
		for _, p := range pending {
			picks = append(picks, chatAlignPick{fromOld: false, idx: p, nextIdx: p})
		}
		pending = pending[:0]
		picks = append(picks, chatAlignPick{fromOld: true, idx: match, nextIdx: j})
		cursor = match + 1
	}
	for g := cursor; g < len(oldKeys); g++ {
		picks = append(picks, chatAlignPick{fromOld: true, idx: g, nextIdx: -1})
	}
	for _, p := range pending {
		picks = append(picks, chatAlignPick{fromOld: false, idx: p, nextIdx: p})
	}
	return picks
}

func alignChatHistories(old, next []json.RawMessage) ([]json.RawMessage, error) {
	var system json.RawMessage
	if len(next) > 0 && chatSnapshotIsSystem(next[0]) {
		system = next[0]
		next = next[1:]
		for len(old) > 0 && chatSnapshotIsSystem(old[0]) {
			old = old[1:]
		}
	}
	var keyBuf bytes.Buffer
	oldKeys := make([][32]byte, len(old))
	for i, raw := range old {
		key, err := chatSnapshotMessageKey(raw, &keyBuf)
		if err != nil {
			return nil, err
		}
		oldKeys[i] = key
	}
	nextKeys := make([][32]byte, len(next))
	for j, raw := range next {
		key, err := chatSnapshotMessageKey(raw, &keyBuf)
		if err != nil {
			return nil, err
		}
		nextKeys[j] = key
	}
	picks := alignChatKeyIndices(oldKeys, nextKeys, func(j int) chatRowKind { return chatRawRowKind(next[j]) })
	extra := 0
	if system != nil {
		extra = 1
	}
	merged := make([]json.RawMessage, 0, len(picks)+extra)
	if system != nil {
		merged = append(merged, system)
	}
	for _, p := range picks {
		if p.fromOld {
			merged = append(merged, old[p.idx])
		} else {
			merged = append(merged, next[p.idx])
		}
	}
	return merged, nil
}

// alignTypedChatHistories aligns two typed message slices by index without
// converting to []json.RawMessage or re-decoding the merged result.
func alignTypedChatHistories(old, next []llmtypes.MessageContent) ([]llmtypes.MessageContent, error) {
	var system *llmtypes.MessageContent
	if len(next) > 0 && next[0].Role == llmtypes.ChatMessageTypeSystem {
		s := next[0]
		system = &s
		next = next[1:]
		for len(old) > 0 && old[0].Role == llmtypes.ChatMessageTypeSystem {
			old = old[1:]
		}
	}
	var keyBuf bytes.Buffer
	enc := json.NewEncoder(&keyBuf)
	oldKeys := make([][32]byte, len(old))
	for i := range old {
		key, err := chatTypedMessageKey(old[i], &keyBuf, enc)
		if err != nil {
			return nil, err
		}
		oldKeys[i] = key
	}
	nextKeys := make([][32]byte, len(next))
	for j := range next {
		key, err := chatTypedMessageKey(next[j], &keyBuf, enc)
		if err != nil {
			return nil, err
		}
		nextKeys[j] = key
	}
	picks := alignChatKeyIndices(oldKeys, nextKeys, func(j int) chatRowKind { return chatTypedRowKind(next[j]) })
	extra := 0
	if system != nil {
		extra = 1
	}
	merged := make([]llmtypes.MessageContent, 0, len(picks)+extra)
	if system != nil {
		merged = append(merged, *system)
	}
	for _, p := range picks {
		if p.fromOld {
			merged = append(merged, old[p.idx])
		} else {
			merged = append(merged, next[p.idx])
		}
	}
	return merged, nil
}

// alignRawAndTypedChatHistories aligns canonical raw JSON rows on disk with an
// incoming typed history. It keeps raw old rows (preserving trace enrichment)
// for disk output, marshals only newly added incoming rows, reuses already-typed
// incoming structs for matched rows, and unmarshals only old-only gap rows.
func alignRawAndTypedChatHistories(oldRaw []json.RawMessage, next []llmtypes.MessageContent) ([]json.RawMessage, []llmtypes.MessageContent, int, error) {
	var (
		systemRaw   json.RawMessage
		systemTyped *llmtypes.MessageContent
	)
	if len(next) > 0 && next[0].Role == llmtypes.ChatMessageTypeSystem {
		raw, err := json.Marshal(next[0])
		if err != nil {
			return nil, nil, 0, err
		}
		s := next[0]
		systemRaw = raw
		systemTyped = &s
		next = next[1:]
		for len(oldRaw) > 0 && chatSnapshotIsSystem(oldRaw[0]) {
			oldRaw = oldRaw[1:]
		}
	}
	var keyBuf bytes.Buffer
	enc := json.NewEncoder(&keyBuf)
	oldKeys := make([][32]byte, len(oldRaw))
	for i, raw := range oldRaw {
		key, err := chatSnapshotMessageKey(raw, &keyBuf)
		if err != nil {
			return nil, nil, 0, err
		}
		oldKeys[i] = key
	}
	nextKeys := make([][32]byte, len(next))
	for j := range next {
		key, err := chatTypedMessageKey(next[j], &keyBuf, enc)
		if err != nil {
			return nil, nil, 0, err
		}
		nextKeys[j] = key
	}
	picks := alignChatKeyIndices(oldKeys, nextKeys, func(j int) chatRowKind { return chatTypedRowKind(next[j]) })
	extra := 0
	if systemTyped != nil {
		extra = 1
	}
	mergedRaw := make([]json.RawMessage, 0, len(picks)+extra)
	mergedTyped := make([]llmtypes.MessageContent, 0, len(picks)+extra)
	if systemTyped != nil {
		mergedRaw = append(mergedRaw, systemRaw)
		mergedTyped = append(mergedTyped, *systemTyped)
	}
	redecoded := 0
	for _, p := range picks {
		if p.fromOld {
			mergedRaw = append(mergedRaw, oldRaw[p.idx])
			if p.nextIdx >= 0 {
				mergedTyped = append(mergedTyped, next[p.nextIdx])
			} else {
				var msg llmtypes.MessageContent
				if err := json.Unmarshal(oldRaw[p.idx], &msg); err != nil {
					return nil, nil, redecoded, err
				}
				mergedTyped = append(mergedTyped, msg)
				redecoded++
			}
		} else {
			raw, err := json.Marshal(next[p.idx])
			if err != nil {
				return nil, nil, redecoded, err
			}
			mergedRaw = append(mergedRaw, raw)
			mergedTyped = append(mergedTyped, next[p.idx])
		}
	}
	return mergedRaw, mergedTyped, redecoded, nil
}

// chatTypedMessageKey hashes a typed MessageContent using the exact same
// canonical byte layout as chatSnapshotMessageKey(json.Marshal(msg)) without
// marshaling + re-unmarshaling every message through map[string]json.RawMessage.
func chatTypedMessageKey(msg llmtypes.MessageContent, buf *bytes.Buffer, enc *json.Encoder) ([32]byte, error) {
	buf.Reset()
	buf.WriteString(`{"Role":`)
	if err := writeCanonicalJSONString(buf, enc, string(msg.Role)); err != nil {
		return [32]byte{}, err
	}
	buf.WriteString(`,"Parts":`)
	if msg.Parts == nil {
		buf.WriteString("null")
	} else {
		buf.WriteByte('[')
		for i, part := range msg.Parts {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalContentPart(buf, enc, part); err != nil {
				return [32]byte{}, err
			}
		}
		buf.WriteByte(']')
	}
	buf.WriteByte('}')
	return sha256.Sum256(buf.Bytes()), nil
}

func writeCanonicalJSONString(buf *bytes.Buffer, enc *json.Encoder, s string) error {
	if err := enc.Encode(s); err != nil {
		return err
	}
	if n := buf.Len(); n > 0 && buf.Bytes()[n-1] == '\n' {
		buf.Truncate(n - 1)
	}
	return nil
}

func writeCanonicalImageContent(buf *bytes.Buffer, enc *json.Encoder, img llmtypes.ImageContent) error {
	buf.WriteString(`{"Data":`)
	if err := writeCanonicalJSONString(buf, enc, img.Data); err != nil {
		return err
	}
	buf.WriteString(`,"MediaType":`)
	if err := writeCanonicalJSONString(buf, enc, img.MediaType); err != nil {
		return err
	}
	buf.WriteString(`,"SourceType":`)
	if err := writeCanonicalJSONString(buf, enc, img.SourceType); err != nil {
		return err
	}
	buf.WriteByte('}')
	return nil
}

func writeCanonicalContentPart(buf *bytes.Buffer, enc *json.Encoder, part llmtypes.ContentPart) error {
	switch p := part.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case llmtypes.TextContent:
		buf.WriteString(`{"Text":`)
		if err := writeCanonicalJSONString(buf, enc, p.Text); err != nil {
			return err
		}
		buf.WriteByte('}')
		return nil
	case *llmtypes.TextContent:
		if p == nil {
			buf.WriteString("null")
			return nil
		}
		return writeCanonicalContentPart(buf, enc, *p)
	case llmtypes.ThinkingContent:
		buf.WriteString(`{"Thinking":`)
		if err := writeCanonicalJSONString(buf, enc, p.Thinking); err != nil {
			return err
		}
		buf.WriteByte('}')
		return nil
	case *llmtypes.ThinkingContent:
		if p == nil {
			buf.WriteString("null")
			return nil
		}
		return writeCanonicalContentPart(buf, enc, *p)
	case llmtypes.ImageContent:
		return writeCanonicalImageContent(buf, enc, p)
	case *llmtypes.ImageContent:
		if p == nil {
			buf.WriteString("null")
			return nil
		}
		return writeCanonicalImageContent(buf, enc, *p)
	case llmtypes.DocumentContent:
		buf.WriteString(`{"Context":`)
		if err := writeCanonicalJSONString(buf, enc, p.Context); err != nil {
			return err
		}
		buf.WriteString(`,"Data":`)
		if err := writeCanonicalJSONString(buf, enc, p.Data); err != nil {
			return err
		}
		if p.EnableCitations {
			buf.WriteString(`,"EnableCitations":true,"MediaType":`)
		} else {
			buf.WriteString(`,"EnableCitations":false,"MediaType":`)
		}
		if err := writeCanonicalJSONString(buf, enc, p.MediaType); err != nil {
			return err
		}
		buf.WriteString(`,"SourceType":`)
		if err := writeCanonicalJSONString(buf, enc, p.SourceType); err != nil {
			return err
		}
		buf.WriteString(`,"Title":`)
		if err := writeCanonicalJSONString(buf, enc, p.Title); err != nil {
			return err
		}
		buf.WriteByte('}')
		return nil
	case *llmtypes.DocumentContent:
		if p == nil {
			buf.WriteString("null")
			return nil
		}
		return writeCanonicalContentPart(buf, enc, *p)
	case llmtypes.ToolCall:
		buf.WriteString(`{"FunctionCall":`)
		if p.FunctionCall == nil {
			buf.WriteString("null")
		} else {
			buf.WriteString(`{"Arguments":`)
			if err := writeCanonicalJSONString(buf, enc, p.FunctionCall.Arguments); err != nil {
				return err
			}
			buf.WriteString(`,"Name":`)
			if err := writeCanonicalJSONString(buf, enc, p.FunctionCall.Name); err != nil {
				return err
			}
			buf.WriteByte('}')
		}
		buf.WriteString(`,"ID":`)
		if err := writeCanonicalJSONString(buf, enc, p.ID); err != nil {
			return err
		}
		buf.WriteString(`,"ThoughtSignature":`)
		if err := writeCanonicalJSONString(buf, enc, p.ThoughtSignature); err != nil {
			return err
		}
		buf.WriteString(`,"Type":`)
		if err := writeCanonicalJSONString(buf, enc, p.Type); err != nil {
			return err
		}
		buf.WriteByte('}')
		return nil
	case *llmtypes.ToolCall:
		if p == nil {
			buf.WriteString("null")
			return nil
		}
		return writeCanonicalContentPart(buf, enc, *p)
	case llmtypes.ToolCallResponse:
		buf.WriteString(`{"Content":`)
		if err := writeCanonicalJSONString(buf, enc, p.Content); err != nil {
			return err
		}
		buf.WriteString(`,"Images":`)
		if p.Images == nil {
			buf.WriteString("null")
		} else {
			buf.WriteByte('[')
			for i, img := range p.Images {
				if i > 0 {
					buf.WriteByte(',')
				}
				if err := writeCanonicalImageContent(buf, enc, img); err != nil {
					return err
				}
			}
			buf.WriteByte(']')
		}
		if p.IsError {
			buf.WriteString(`,"IsError":true,"Name":`)
		} else {
			buf.WriteString(`,"IsError":false,"Name":`)
		}
		if err := writeCanonicalJSONString(buf, enc, p.Name); err != nil {
			return err
		}
		buf.WriteString(`,"ToolCallID":`)
		if err := writeCanonicalJSONString(buf, enc, p.ToolCallID); err != nil {
			return err
		}
		buf.WriteByte('}')
		return nil
	case *llmtypes.ToolCallResponse:
		if p == nil {
			buf.WriteString("null")
			return nil
		}
		return writeCanonicalContentPart(buf, enc, *p)
	default:
		raw, err := json.Marshal(part)
		if err != nil {
			return err
		}
		return writeCanonicalJSON(buf, raw)
	}
}

func chatSnapshotIsSystem(raw json.RawMessage) bool {
	var row struct {
		Role string `json:"Role"`
	}
	return json.Unmarshal(raw, &row) == nil && row.Role == string(llmtypes.ChatMessageTypeSystem)
}

func chatSnapshotMessageKey(raw json.RawMessage, buf *bytes.Buffer) ([32]byte, error) {
	// Match structured message content, keeping full tool IDs/arguments/results.
	// Top-level trace enrichment is not a new message; retain the canonical row
	// including that enrichment when the runtime snapshot omits it.
	// Hash canonical compact bytes into a fixed 32-byte key instead of decoding
	// giant Parts payloads into map[string]interface{} and holding full JSON
	// strings in the alignment map.
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return [32]byte{}, err
	}
	buf.Reset()
	if role, ok := top["Role"]; ok {
		if parts, exists := top["Parts"]; exists {
			buf.WriteString(`{"Role":`)
			if err := writeCanonicalJSON(buf, role); err != nil {
				return [32]byte{}, err
			}
			buf.WriteString(`,"Parts":`)
			if err := writeCanonicalJSON(buf, parts); err != nil {
				return [32]byte{}, err
			}
			buf.WriteByte('}')
			return sha256.Sum256(buf.Bytes()), nil
		}
	}
	if err := writeCanonicalJSON(buf, raw); err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(buf.Bytes()), nil
}

// writeCanonicalJSON writes compact JSON with recursively sorted object keys
// so hashes match regardless of whether a message was marshaled from a struct
// or round-tripped through map[string]interface{}, without decoding leaf strings.
func writeCanonicalJSON(buf *bytes.Buffer, raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return fmt.Errorf("empty json value")
	}
	switch trimmed[0] {
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return err
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalJSON(buf, obj[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return err
		}
		buf.WriteByte('[')
		for i, elem := range arr {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSON(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		return json.Compact(buf, trimmed)
	}
}
