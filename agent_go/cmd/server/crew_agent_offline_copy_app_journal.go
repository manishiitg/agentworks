package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// The app's portable journal covers every app AI program without copying
// credentials, root instructions or provider configuration. Each line has the
// existing llmtypes.MessageContent JSON shape. Transport still sends only its
// appended tail, not this local snapshot or the whole native conversation.
func crewOfflineAppLines(history []llmtypes.MessageContent) ([]byte, error) {
	raw, _, _, err := crewOfflineAppLinesWithRawDigest(history)
	return raw, err
}

func crewOfflineAppLinesWithRawDigest(history []llmtypes.MessageContent) ([]byte, int, string, error) {
	var out bytes.Buffer
	h := sha256.New()
	count := 0
	for _, message := range history {
		if message.Role == llmtypes.ChatMessageTypeSystem {
			continue
		}
		raw, err := json.Marshal(message)
		if err != nil {
			return nil, 0, "", err
		}
		h.Write(raw)
		h.Write([]byte{'\n'})
		count++
		line, err := crewOfflineRedactedMessageLine(raw, message)
		if err != nil {
			return nil, 0, "", err
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Bytes(), count, hex.EncodeToString(h.Sum(nil)), nil
}

// Every completed turn passes the whole saved history here, and redacting
// every string of every earlier message again was a sixth of a busy server's
// CPU (#3156 profile, 20 Nov). Redaction depends only on the message bytes,
// so each message's redacted line is remembered by its digest.
var crewOfflineRedacted = struct {
	sync.Mutex
	lines map[[sha256.Size]byte][]byte
	order [][sha256.Size]byte
	bytes int
}{lines: map[[sha256.Size]byte][]byte{}}

const (
	crewOfflineRedactedBudget      = 64 << 20
	crewOfflineRedactedMaxItemSize = crewOfflineRedactedBudget / 4
)

func crewOfflineRedactedMessageLine(raw []byte, msg llmtypes.MessageContent) ([]byte, error) {
	key := sha256.Sum256(raw)
	crewOfflineRedacted.Lock()
	line, ok := crewOfflineRedacted.lines[key]
	crewOfflineRedacted.Unlock()
	if ok {
		return line, nil
	}
	redacted, ok := redactCrewOfflineMessage(msg)
	if !ok {
		return crewOfflineRedactedLine(raw)
	}
	line, err := json.Marshal(redacted)
	if err != nil {
		return nil, err
	}
	storeCrewOfflineRedactedLine(key, line)
	return line, nil
}

func storeCrewOfflineRedactedLine(key [sha256.Size]byte, line []byte) {
	if len(line) > crewOfflineRedactedMaxItemSize {
		return
	}
	crewOfflineRedacted.Lock()
	if _, dup := crewOfflineRedacted.lines[key]; !dup {
		for len(crewOfflineRedacted.order) > 0 && crewOfflineRedacted.bytes+len(line) > crewOfflineRedactedBudget {
			oldest := crewOfflineRedacted.order[0]
			crewOfflineRedacted.order = crewOfflineRedacted.order[1:]
			if evicted, exists := crewOfflineRedacted.lines[oldest]; exists {
				delete(crewOfflineRedacted.lines, oldest)
				crewOfflineRedacted.bytes -= len(evicted)
			}
		}
		if crewOfflineRedacted.bytes < 0 {
			crewOfflineRedacted.bytes = 0
		}
		crewOfflineRedacted.lines[key] = line
		crewOfflineRedacted.order = append(crewOfflineRedacted.order, key)
		crewOfflineRedacted.bytes += len(line)
	}
	crewOfflineRedacted.Unlock()
}

func redactCrewOfflineImage(img llmtypes.ImageContent) llmtypes.ImageContent {
	img.SourceType = redaction.Text(img.SourceType)
	img.MediaType = redaction.Text(img.MediaType)
	img.Data = redaction.Text(img.Data)
	return img
}

func redactCrewOfflineMessage(msg llmtypes.MessageContent) (llmtypes.MessageContent, bool) {
	out := llmtypes.MessageContent{
		Role: llmtypes.ChatMessageType(redaction.Text(string(msg.Role))),
	}
	if len(msg.Parts) == 0 {
		out.Parts = msg.Parts
		return out, true
	}
	parts := make([]llmtypes.ContentPart, len(msg.Parts))
	for i, part := range msg.Parts {
		switch p := part.(type) {
		case llmtypes.TextContent:
			parts[i] = llmtypes.TextContent{Text: redaction.Text(p.Text)}
		case *llmtypes.TextContent:
			if p != nil {
				parts[i] = &llmtypes.TextContent{Text: redaction.Text(p.Text)}
			}
		case llmtypes.ThinkingContent:
			parts[i] = llmtypes.ThinkingContent{Thinking: redaction.Text(p.Thinking)}
		case *llmtypes.ThinkingContent:
			if p != nil {
				parts[i] = &llmtypes.ThinkingContent{Thinking: redaction.Text(p.Thinking)}
			}
		case llmtypes.ImageContent:
			parts[i] = redactCrewOfflineImage(p)
		case *llmtypes.ImageContent:
			if p != nil {
				cp := redactCrewOfflineImage(*p)
				parts[i] = &cp
			}
		case llmtypes.DocumentContent:
			p.SourceType = redaction.Text(p.SourceType)
			p.MediaType = redaction.Text(p.MediaType)
			p.Data = redaction.Text(p.Data)
			p.Title = redaction.Text(p.Title)
			p.Context = redaction.Text(p.Context)
			parts[i] = p
		case *llmtypes.DocumentContent:
			if p != nil {
				cp := *p
				cp.SourceType = redaction.Text(cp.SourceType)
				cp.MediaType = redaction.Text(cp.MediaType)
				cp.Data = redaction.Text(cp.Data)
				cp.Title = redaction.Text(cp.Title)
				cp.Context = redaction.Text(cp.Context)
				parts[i] = &cp
			}
		case llmtypes.ToolCall:
			p.ID = redaction.Text(p.ID)
			p.Type = redaction.Text(p.Type)
			p.ThoughtSignature = redaction.Text(p.ThoughtSignature)
			if p.FunctionCall != nil {
				fn := *p.FunctionCall
				fn.Name = redaction.Text(fn.Name)
				fn.Arguments = redaction.Text(fn.Arguments)
				p.FunctionCall = &fn
			}
			parts[i] = p
		case *llmtypes.ToolCall:
			if p != nil {
				cp := *p
				cp.ID = redaction.Text(cp.ID)
				cp.Type = redaction.Text(cp.Type)
				cp.ThoughtSignature = redaction.Text(cp.ThoughtSignature)
				if cp.FunctionCall != nil {
					fn := *cp.FunctionCall
					fn.Name = redaction.Text(fn.Name)
					fn.Arguments = redaction.Text(fn.Arguments)
					cp.FunctionCall = &fn
				}
				parts[i] = &cp
			}
		case llmtypes.ToolCallResponse:
			p.ToolCallID = redaction.Text(p.ToolCallID)
			p.Name = redaction.Text(p.Name)
			p.Content = redaction.Text(p.Content)
			if len(p.Images) > 0 {
				imgs := make([]llmtypes.ImageContent, len(p.Images))
				for j, img := range p.Images {
					imgs[j] = redactCrewOfflineImage(img)
				}
				p.Images = imgs
			}
			parts[i] = p
		case *llmtypes.ToolCallResponse:
			if p != nil {
				cp := *p
				cp.ToolCallID = redaction.Text(cp.ToolCallID)
				cp.Name = redaction.Text(cp.Name)
				cp.Content = redaction.Text(cp.Content)
				if len(cp.Images) > 0 {
					imgs := make([]llmtypes.ImageContent, len(cp.Images))
					for j, img := range cp.Images {
						imgs[j] = redactCrewOfflineImage(img)
					}
					cp.Images = imgs
				}
				parts[i] = &cp
			}
		case string:
			parts[i] = redaction.Text(p)
		case map[string]any, []any:
			parts[i] = cloneAndRedactCrewOfflineValue(p)
		case nil:
			parts[i] = nil
		default:
			// Unknown ContentPart concrete type: fall back to generic JSON-tree redaction so
			// newly introduced llmtypes parts can never bypass redaction.
			return llmtypes.MessageContent{}, false
		}
	}
	out.Parts = parts
	return out, true
}

func cloneAndRedactCrewOfflineValue(v any) any {
	switch value := v.(type) {
	case string:
		return redaction.Text(value)
	case map[string]any:
		cp := make(map[string]any, len(value))
		for k, x := range value {
			cp[k] = cloneAndRedactCrewOfflineValue(x)
		}
		return cp
	case []any:
		cp := make([]any, len(value))
		for i, x := range value {
			cp[i] = cloneAndRedactCrewOfflineValue(x)
		}
		return cp
	default:
		return v
	}
}

func crewOfflineRedactedLine(raw []byte) ([]byte, error) {
	key := sha256.Sum256(raw)
	crewOfflineRedacted.Lock()
	line, ok := crewOfflineRedacted.lines[key]
	crewOfflineRedacted.Unlock()
	if ok {
		return line, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	redactCrewOfflineValue(value)
	line, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	storeCrewOfflineRedactedLine(key, line)
	return line, nil
}

func redactCrewOfflineValue(v any) {
	switch value := v.(type) {
	case map[string]any:
		for k, x := range value {
			if text, ok := x.(string); ok {
				value[k] = redaction.Text(text)
			} else {
				redactCrewOfflineValue(x)
			}
		}
	case []any:
		for i, x := range value {
			if text, ok := x.(string); ok {
				value[i] = redaction.Text(text)
			} else {
				redactCrewOfflineValue(x)
			}
		}
	}
}

func crewOfflineAppJournalDir(roots crewroot.Roots, record ProductConversationRecord) (string, string, error) {
	if !strings.HasPrefix(record.ConversationID, "conversation-") || !productConversationKeyPattern.MatchString(record.ConversationID) || record.SessionID == "" || record.ProfileID != crewProfileID || record.WorkspacePath != roots.Virtual {
		return "", "", fmt.Errorf("source app conversation unavailable")
	}
	dir := roots.Private
	for _, part := range []string{"offline-source-journals", record.ConversationID, crewTransferDigest(record.SessionID)[:16]} {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return "", "", err
		}
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("private source journal unavailable")
		}
	}
	return dir, filepath.Join(dir, "messages.jsonl"), nil
}

// crewOfflineAppJournalIfUnchanged returns the existing portable journal path
// without reading or decoding source conversation history when sourceStamp
// matches the last persisted source.json stamp and messages.jsonl is intact.
func crewOfflineAppJournalIfUnchanged(roots crewroot.Roots, record ProductConversationRecord, sourceStamp string) (string, bool, error) {
	if sourceStamp == "" {
		return "", false, nil
	}
	dir, path, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		return "", false, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("private source journal changed")
	}
	statePath := filepath.Join(dir, "source.json")
	b, err := os.ReadFile(statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	var seen crewOfflineAppSource
	if json.Unmarshal(b, &seen) != nil || seen.Size < 0 {
		return "", false, fmt.Errorf("private source journal changed")
	}
	if seen.SourceStamp == "" || seen.SourceStamp != sourceStamp {
		return "", false, nil
	}
	return path, true, nil
}

// Called only for a record resolved from the source person's own registry,
// after the completed turn was saved. Never accepts a request-supplied path.
// Rewritten (compacted) history is appended after the acknowledged bytes, never replacing them.
func crewOfflineAppJournal(roots crewroot.Roots, record ProductConversationRecord, history []llmtypes.MessageContent) (string, error) {
	return crewOfflineAppJournalWithStamp(roots, record, history, "")
}

func crewOfflineAppJournalWithStamp(roots crewroot.Roots, record ProductConversationRecord, history []llmtypes.MessageContent, sourceStamp string) (string, error) {
	return crewOfflineAppJournalWithStampAndRawSliceDigest(roots, record, history, sourceStamp, "")
}

func rawHistoryMessageIsSystem(raw json.RawMessage) bool {
	var header struct {
		Role llmtypes.ChatMessageType `json:"Role"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return false
	}
	return header.Role == llmtypes.ChatMessageTypeSystem
}

// crewOfflineAppJournalFromRawHistory hashes covered raw JSON message slices
// in place and unmarshals/redacts only newly appended tail messages, avoiding
// full-history decode and re-marshal on every completed turn.
func crewOfflineAppJournalFromRawHistory(roots crewroot.Roots, record ProductConversationRecord, rawHistory []json.RawMessage, sourceStamp string) (string, error) {
	started := time.Now()
	dir, path, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		return "", err
	}
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("private source journal changed")
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}

	nonSysRaw := make([]json.RawMessage, 0, len(rawHistory))
	for _, item := range rawHistory {
		if rawHistoryMessageIsSystem(item) {
			continue
		}
		nonSysRaw = append(nonSysRaw, item)
	}

	statePath := filepath.Join(dir, "source.json")
	var seen crewOfflineAppSource
	hasStateFile := false
	if b, e := os.ReadFile(statePath); e == nil {
		hasStateFile = true
		if json.Unmarshal(b, &seen) != nil || seen.Size < 0 {
			return "", fmt.Errorf("private source journal changed")
		}
	} else if !os.IsNotExist(e) {
		return "", e
	}

	fallbackReason := "cold"
	if hasStateFile && seen.SourceRawSliceDigest == "" {
		fallbackReason = "upgrade_digest"
	} else if hasStateFile && len(nonSysRaw) < seen.SourceMsgCount {
		fallbackReason = "shrunk"
	}

	if hasStateFile && seen.SourceRawSliceDigest != "" && seen.SourceMsgCount >= 0 && len(nonSysRaw) >= seen.SourceMsgCount {
		h := sha256.New()
		for i := 0; i < seen.SourceMsgCount; i++ {
			h.Write(nonSysRaw[i])
			h.Write([]byte{'\n'})
		}
		if hex.EncodeToString(h.Sum(nil)) == seen.SourceRawSliceDigest {
			if len(nonSysRaw) == seen.SourceMsgCount {
				if sourceStamp != "" && seen.SourceStamp != sourceStamp {
					seen.SourceStamp = sourceStamp
					if state, mErr := json.Marshal(seen); mErr == nil {
						_ = crewOfflineAppWrite(dir, statePath, state)
					}
				}
				return path, nil
			}
			var tailBuf bytes.Buffer
			newLines := make([]string, 0, len(nonSysRaw)-seen.SourceMsgCount)
			for i := seen.SourceMsgCount; i < len(nonSysRaw); i++ {
				var msg llmtypes.MessageContent
				if uErr := json.Unmarshal(nonSysRaw[i], &msg); uErr != nil {
					return "", uErr
				}
				h.Write(nonSysRaw[i])
				h.Write([]byte{'\n'})
				line, rErr := crewOfflineRedactedMessageLine(nonSysRaw[i], msg)
				if rErr != nil {
					return "", rErr
				}
				start := tailBuf.Len()
				tailBuf.Write(line)
				tailBuf.WriteByte('\n')
				newLines = append(newLines, crewOfflineAppDigest(tailBuf.Bytes()[start:])[:16])
			}
			tail := tailBuf.Bytes()
			if err := crewOfflineAppAppendTail(path, record.ConversationKey, tail); err != nil {
				return "", err
			}
			updated := crewOfflineAppSource{
				Size:                 seen.Size + len(tail),
				Lines:                append(seen.Lines, newLines...),
				SourceStamp:          sourceStamp,
				SourceMsgCount:       len(nonSysRaw),
				SourceRawSliceDigest: hex.EncodeToString(h.Sum(nil)),
			}
			state, mErr := json.Marshal(updated)
			if mErr != nil {
				return "", mErr
			}
			if err = crewOfflineAppWrite(dir, statePath, state); err != nil {
				return "", err
			}
			log.Printf("[AGENT_OFFLINE_COPY] key=%s event=journal_sync mode=incremental total=%d reused=%d appended=%d elapsed_ms=%d",
				record.ConversationKey, len(nonSysRaw), seen.SourceMsgCount, len(nonSysRaw)-seen.SourceMsgCount, time.Since(started).Milliseconds())
			return path, nil
		}
		fallbackReason = "prefix_changed"
	}

	h := sha256.New()
	history := make([]llmtypes.MessageContent, 0, len(nonSysRaw))
	for _, item := range nonSysRaw {
		var msg llmtypes.MessageContent
		if uErr := json.Unmarshal(item, &msg); uErr != nil {
			return "", uErr
		}
		h.Write(item)
		h.Write([]byte{'\n'})
		history = append(history, msg)
	}
	rawSliceDigest := hex.EncodeToString(h.Sum(nil))
	outPath, err := crewOfflineAppJournalWithStampAndRawSliceDigest(roots, record, history, sourceStamp, rawSliceDigest)
	if err == nil {
		log.Printf("[AGENT_OFFLINE_COPY] key=%s event=journal_sync mode=full reason=%s total=%d reused=0 elapsed_ms=%d",
			record.ConversationKey, fallbackReason, len(nonSysRaw), time.Since(started).Milliseconds())
	}
	return outPath, err
}

func crewOfflineAppJournalWithStampAndRawSliceDigest(roots crewroot.Roots, record ProductConversationRecord, history []llmtypes.MessageContent, sourceStamp, rawSliceDigest string) (string, error) {
	dir, path, err := crewOfflineAppJournalDir(roots, record)
	if err != nil {
		return "", err
	}
	var journalBytes int64
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("private source journal changed")
		}
		journalBytes = st.Size()
	} else if !os.IsNotExist(err) {
		return "", err
	}
	// The journal only grows. source.json remembers the last history it covered (size, digest, raw prefix digest
	// and short per-line hashes, no content). An extended history appends only its new tail messages. A rewritten
	// one (a trimmed window, a compaction or an edited earlier message) appends from its first line the journal
	// has not covered, never the whole history again: re-appending everything each turn grew one Mac Main chat's
	// journal past 1.6 GB in a day.
	statePath := filepath.Join(dir, "source.json")
	seen := crewOfflineAppSource{Size: int(journalBytes)}
	if seen.Size < 0 || int64(seen.Size) != journalBytes {
		return "", fmt.Errorf("private source journal too large")
	}
	hasStateFile := false
	if b, e := os.ReadFile(statePath); e == nil {
		hasStateFile = true
		if json.Unmarshal(b, &seen) != nil || seen.Size < 0 {
			return "", fmt.Errorf("private source journal changed")
		}
	} else if !os.IsNotExist(e) {
		return "", e
	}

	// Fast incremental path: when source.json recorded the streaming raw digest of previously
	// covered non-system messages and the prefix matches, avoid re-redacting or buffering prior
	// messages — only marshal/redact newly appended messages.
	if hasStateFile && seen.SourceRawDigest != "" && seen.SourceMsgCount >= 0 {
		nonSys := make([]llmtypes.MessageContent, 0, len(history))
		for _, message := range history {
			if message.Role != llmtypes.ChatMessageTypeSystem {
				nonSys = append(nonSys, message)
			}
		}
		if len(nonSys) >= seen.SourceMsgCount {
			h := sha256.New()
			prefixOK := true
			for i := 0; i < seen.SourceMsgCount; i++ {
				rawMsg, mErr := json.Marshal(nonSys[i])
				if mErr != nil {
					return "", mErr
				}
				h.Write(rawMsg)
				h.Write([]byte{'\n'})
			}
			if hex.EncodeToString(h.Sum(nil)) != seen.SourceRawDigest {
				prefixOK = false
			}
			if prefixOK {
				if len(nonSys) == seen.SourceMsgCount {
					if sourceStamp != "" && seen.SourceStamp != sourceStamp {
						seen.SourceStamp = sourceStamp
						if state, mErr := json.Marshal(seen); mErr == nil {
							_ = crewOfflineAppWrite(dir, statePath, state)
						}
					}
					return path, nil
				}
				var tailBuf bytes.Buffer
				newLines := make([]string, 0, len(nonSys)-seen.SourceMsgCount)
				for i := seen.SourceMsgCount; i < len(nonSys); i++ {
					rawMsg, mErr := json.Marshal(nonSys[i])
					if mErr != nil {
						return "", mErr
					}
					h.Write(rawMsg)
					h.Write([]byte{'\n'})
					line, rErr := crewOfflineRedactedMessageLine(rawMsg, nonSys[i])
					if rErr != nil {
						return "", rErr
					}
					start := tailBuf.Len()
					tailBuf.Write(line)
					tailBuf.WriteByte('\n')
					newLines = append(newLines, crewOfflineAppDigest(tailBuf.Bytes()[start:])[:16])
				}
				tail := tailBuf.Bytes()
				if err := crewOfflineAppAppendTail(path, record.ConversationKey, tail); err != nil {
					return "", err
				}
				updated := crewOfflineAppSource{
					Size:                 seen.Size + len(tail),
					Lines:                append(seen.Lines, newLines...),
					SourceStamp:          sourceStamp,
					SourceMsgCount:       len(nonSys),
					SourceRawDigest:      hex.EncodeToString(h.Sum(nil)),
					SourceRawSliceDigest: rawSliceDigest,
				}
				state, mErr := json.Marshal(updated)
				if mErr != nil {
					return "", mErr
				}
				if err = crewOfflineAppWrite(dir, statePath, state); err != nil {
					return "", err
				}
				return path, nil
			}
		}
	}

	raw, msgCount, rawDigest, err := crewOfflineAppLinesWithRawDigest(history)
	if err != nil {
		return "", err
	}
	// With no coverage metadata, count the journal's rows (rows carry a time stamp, so its length is not the
	// history's), never parse accumulated history.
	if !hasStateFile {
		rows := 0
		if journalBytes > 0 {
			if rows, err = crewOfflineAppRowCount(path); err != nil {
				return "", err
			}
		}
		seen.Size = crewOfflineAppRowsEnd(raw, rows)
		seen.Digest = crewOfflineAppDigest(raw[:seen.Size])
	}
	lines := crewOfflineAppLineHashes(raw)
	tail := raw
	if seen.Digest != "" && seen.Size <= len(raw) && crewOfflineAppDigest(raw[:seen.Size]) == seen.Digest {
		tail = raw[seen.Size:]
	} else {
		tail = raw[crewOfflineAppKnownPrefix(raw, lines, seen.Lines):]
		log.Printf("[AGENT_OFFLINE_COPY] key=%s event=source_rewritten kept_bytes=%d history_bytes=%d appended_bytes=%d", record.ConversationKey, journalBytes, len(raw), len(tail))
	}
	if len(tail) == 0 {
		// Persist source stamp and incremental metadata when upgrading legacy source.json
		// so subsequent unchanged syncs hit the stat gate.
		if (sourceStamp != "" && seen.SourceStamp != sourceStamp) || seen.SourceRawDigest == "" || (rawSliceDigest != "" && seen.SourceRawSliceDigest != rawSliceDigest) {
			updated := crewOfflineAppSource{
				Size:                 len(raw),
				Digest:               crewOfflineAppDigest(raw),
				Lines:                lines,
				SourceStamp:          sourceStamp,
				SourceMsgCount:       msgCount,
				SourceRawDigest:      rawDigest,
				SourceRawSliceDigest: rawSliceDigest,
			}
			if state, mErr := json.Marshal(updated); mErr == nil {
				_ = crewOfflineAppWrite(dir, statePath, state)
			}
		}
		return path, nil
	}
	if err := crewOfflineAppAppendTail(path, record.ConversationKey, tail); err != nil {
		return "", err
	}
	state, err := json.Marshal(crewOfflineAppSource{
		Size:                 len(raw),
		Digest:               crewOfflineAppDigest(raw),
		Lines:                lines,
		SourceStamp:          sourceStamp,
		SourceMsgCount:       msgCount,
		SourceRawDigest:      rawDigest,
		SourceRawSliceDigest: rawSliceDigest,
	})
	if err != nil {
		return "", err
	}
	if err = crewOfflineAppWrite(dir, statePath, state); err != nil {
		return "", err
	}
	return path, nil
}

func crewOfflineAppAppendTail(path, conversationKey string, tail []byte) error {
	lock := crewOfflineJournalLock(filepath.Dir(path)) // a trim must not drop bytes appended meanwhile (#7895)
	lock.Lock()
	defer lock.Unlock()
	f, err := openCrewOfflineAppAppend(path)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = fmt.Errorf("private source journal changed")
	}
	if err == nil {
		_, err = f.Write(crewOfflineAppStamp(tail, time.Now().UTC()))
	}
	if err == nil {
		st, err = f.Stat()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	log.Printf("[AGENT_OFFLINE_COPY] key=%s event=append bytes=%d kept_bytes=%d", conversationKey, len(tail), st.Size())
	return nil
}

// crewOfflineAppRowCount counts a journal's rows without decoding them.
func crewOfflineAppRowCount(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	rows, buf := 0, make([]byte, 64<<10)
	for {
		n, err := f.Read(buf)
		rows += bytes.Count(buf[:n], []byte{'\n'})
		if err == io.EOF {
			return rows, nil
		}
		if err != nil {
			return 0, err
		}
	}
}

// crewOfflineAppRowsEnd is the byte offset in raw after its first rows lines (all of raw when it has fewer).
func crewOfflineAppRowsEnd(raw []byte, rows int) int {
	at := 0
	for ; rows > 0 && at < len(raw); rows-- {
		end := bytes.IndexByte(raw[at:], '\n')
		if end < 0 {
			return len(raw)
		}
		at += end + 1
	}
	return at
}

// crewOfflineAppStamp puts the time a turn's new messages were saved on each appended row ("At"), so a teammate
// reading the chat can tell when things happened (owner, 30 Nov). Coverage in source.json stays on the unstamped
// history; readers of MessageContent ignore the field.
func crewOfflineAppStamp(tail []byte, at time.Time) []byte {
	stamp := []byte(`{"At":"` + at.Format(time.RFC3339) + `",`)
	var out bytes.Buffer
	for len(tail) > 0 {
		end := bytes.IndexByte(tail, '\n') + 1
		if end == 0 {
			end = len(tail)
		}
		line := tail[:end]
		if len(line) > 2 && line[0] == '{' && line[1] != '}' {
			out.Write(stamp)
			out.Write(line[1:])
		} else {
			out.Write(line)
		}
		tail = tail[end:]
	}
	return out.Bytes()
}

type crewOfflineAppSource struct {
	Size                 int      `json:"size"`
	Digest               string   `json:"digest"`
	Lines                []string `json:"lines,omitempty"`
	SourceStamp          string   `json:"source_stamp,omitempty"`
	SourceMsgCount       int      `json:"source_msg_count,omitempty"`
	SourceRawDigest      string   `json:"source_raw_digest,omitempty"`
	SourceRawSliceDigest string   `json:"source_raw_slice_digest,omitempty"`
}

// crewOfflineAppLineHashes returns a short hash per journal line (each line ends in '\n').
func crewOfflineAppLineHashes(raw []byte) []string {
	var out []string
	for len(raw) > 0 {
		end := bytes.IndexByte(raw, '\n') + 1
		if end == 0 {
			end = len(raw)
		}
		out = append(out, crewOfflineAppDigest(raw[:end])[:16])
		raw = raw[end:]
	}
	return out
}

// crewOfflineAppKnownPrefix is the byte length of the leading lines of raw that the journal already covered. A
// trimmed window starts with covered lines; a compaction summary or edited message ends the run.
func crewOfflineAppKnownPrefix(raw []byte, lines, covered []string) int {
	known := make(map[string]struct{}, len(covered))
	for _, h := range covered {
		known[h] = struct{}{}
	}
	n := 0
	for _, h := range lines {
		if _, ok := known[h]; !ok {
			break
		}
		n += bytes.IndexByte(raw[n:], '\n') + 1
	}
	return n
}

func crewOfflineAppWrite(dir, path string, data []byte) error {
	temp, err := os.CreateTemp(dir, ".journal-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if e := temp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func crewOfflineAppDigest(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}
