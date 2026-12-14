package server

import (
	"bytes"
	"context"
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
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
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

const (
	crewOfflineTailLimit       = 4096
	crewOfflineTailFile        = "tail.bin"
	crewOfflinePendingBinFile  = "pending.bin"
	crewOfflinePendingMetaFile = "pending.json"
)

// crewOfflineTailNow is overridden only in tests to verify byte-identical retries
// across clock ticks without sleeping.
var crewOfflineTailNow = time.Now

func crewOfflineEnsureNoSymlinkSubdir(parent string, parts ...string) (string, error) {
	dir := parent
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("private source journal unavailable")
		}
	}
	return dir, nil
}

func crewOfflineAppJournalDir(roots crewroot.Roots, record ProductConversationRecord) (string, string, error) {
	if !strings.HasPrefix(record.ConversationID, "conversation-") || !productConversationKeyPattern.MatchString(record.ConversationID) || record.SessionID == "" || record.ProfileID != crewProfileID || record.WorkspacePath != roots.Virtual {
		return "", "", fmt.Errorf("source app conversation unavailable")
	}
	dir, err := crewOfflineEnsureNoSymlinkSubdir(roots.Private, "offline-source-journals", record.ConversationID, crewTransferDigest(record.SessionID)[:16])
	if err != nil {
		return "", "", err
	}
	return dir, filepath.Join(dir, "messages.jsonl"), nil
}

func crewOfflineReadRegularFile(path string) ([]byte, bool, error) {
	st, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return nil, false, fmt.Errorf("private source journal changed")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func crewOfflineTailBytes(prev, added []byte) []byte {
	if len(added) >= crewOfflineTailLimit {
		return bytes.Clone(added[len(added)-crewOfflineTailLimit:])
	}
	needPrev := crewOfflineTailLimit - len(added)
	if len(prev) > needPrev {
		prev = prev[len(prev)-needPrev:]
	}
	out := make([]byte, 0, len(prev)+len(added))
	out = append(out, prev...)
	out = append(out, added...)
	return out
}

func crewOfflineTailHash(tail []byte) string {
	if len(tail) == 0 {
		return crewOfflineEmptyHash()
	}
	sum := sha256.Sum256(tail)
	return hex.EncodeToString(sum[:])
}

type crewOfflinePendingBatch struct {
	BaseOffset   int64                `json:"base_offset"`
	BaseTailHash string               `json:"base_tail_hash"`
	EndOffset    int64                `json:"end_offset"`
	EndTailHash  string               `json:"end_tail_hash"`
	EndTail      []byte               `json:"end_tail,omitempty"`
	BatchHash    string               `json:"batch_hash"`
	BatchSize    int64                `json:"batch_size"`
	NextSource   crewOfflineAppSource `json:"next_source"`
}

func crewOfflineTailReadState(stateDir string) (crewOfflineAppSource, bool, []byte, error) {
	var seen crewOfflineAppSource
	rawState, hasState, err := crewOfflineReadRegularFile(filepath.Join(stateDir, "source.json"))
	if err != nil {
		return seen, false, nil, err
	}
	if hasState {
		if json.Unmarshal(rawState, &seen) != nil || seen.Size < 0 || seen.TailOffset < 0 {
			return seen, false, nil, fmt.Errorf("private source journal changed")
		}
	}
	tailBytes, hasTail, err := crewOfflineReadRegularFile(filepath.Join(stateDir, crewOfflineTailFile))
	if err != nil {
		return seen, hasState, nil, err
	}
	if hasTail && len(tailBytes) > crewOfflineTailLimit {
		return seen, hasState, nil, fmt.Errorf("private source journal changed")
	}
	if !hasState {
		seen.TailHash = crewOfflineEmptyHash()
		return seen, false, tailBytes, nil
	}
	if seen.TailMode {
		if seen.TailOffset == 0 {
			if seen.TailHash == "" {
				seen.TailHash = crewOfflineEmptyHash()
			}
			if len(tailBytes) > 0 && crewOfflineTailHash(tailBytes) != seen.TailHash {
				return seen, true, nil, fmt.Errorf("source journal prefix changed")
			}
		} else {
			if !hasTail || crewOfflineTailHash(tailBytes) != seen.TailHash {
				return seen, true, nil, fmt.Errorf("source journal prefix changed")
			}
		}
	}
	return seen, true, tailBytes, nil
}

func crewOfflineReadPending(stateDir string) (*crewOfflinePendingBatch, []byte, error) {
	metaPath := filepath.Join(stateDir, crewOfflinePendingMetaFile)
	binPath := filepath.Join(stateDir, crewOfflinePendingBinFile)
	rawMeta, hasMeta, err := crewOfflineReadRegularFile(metaPath)
	if err != nil {
		return nil, nil, err
	}
	if !hasMeta {
		// Still verify pending.bin isn't a symlink if an orphan exists from a crash.
		if st, sErr := os.Lstat(binPath); sErr == nil && (!st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0) {
			return nil, nil, fmt.Errorf("private source journal changed")
		}
		return nil, nil, nil
	}
	var meta crewOfflinePendingBatch
	if json.Unmarshal(rawMeta, &meta) != nil || meta.BaseOffset < 0 || meta.BatchSize <= 0 || meta.EndOffset != meta.BaseOffset+meta.BatchSize || len(meta.EndTail) > crewOfflineTailLimit || crewOfflineTailHash(meta.EndTail) != meta.EndTailHash {
		crewOfflineClearPending(stateDir)
		return nil, nil, nil
	}
	rawBin, hasBin, err := crewOfflineReadRegularFile(binPath)
	if err != nil {
		return nil, nil, err
	}
	if !hasBin || int64(len(rawBin)) != meta.BatchSize || crewOfflineAppDigest(rawBin) != meta.BatchHash {
		crewOfflineClearPending(stateDir)
		return nil, nil, nil
	}
	return &meta, rawBin, nil
}

func crewOfflineWritePending(stateDir string, meta crewOfflinePendingBatch, data []byte) error {
	binPath := filepath.Join(stateDir, crewOfflinePendingBinFile)
	metaPath := filepath.Join(stateDir, crewOfflinePendingMetaFile)
	if err := crewOfflineAppWrite(stateDir, binPath, data); err != nil {
		return err
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return crewOfflineAppWrite(stateDir, metaPath, rawMeta)
}

func crewOfflineClearPending(stateDir string) {
	_ = os.Remove(filepath.Join(stateDir, crewOfflinePendingMetaFile))
	_ = os.Remove(filepath.Join(stateDir, crewOfflinePendingBinFile))
}

func crewOfflineClearTailState(stateDir string) error {
	for _, name := range []string{crewOfflineTailFile, "source.json", crewOfflinePendingMetaFile, crewOfflinePendingBinFile, "ack.json"} {
		if err := os.Remove(filepath.Join(stateDir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func crewOfflineCommitTailLocal(stateDir string, tail []byte, nextSource crewOfflineAppSource, ack *crewOfflineCursor) error {
	if len(tail) > crewOfflineTailLimit {
		tail = tail[len(tail)-crewOfflineTailLimit:]
	}
	if err := crewOfflineAppWrite(stateDir, filepath.Join(stateDir, crewOfflineTailFile), tail); err != nil {
		return err
	}
	stateRaw, err := json.Marshal(nextSource)
	if err != nil {
		return err
	}
	if err := crewOfflineAppWrite(stateDir, filepath.Join(stateDir, "source.json"), stateRaw); err != nil {
		return err
	}
	crewOfflineClearPending(stateDir)
	if ack != nil {
		ackPath := filepath.Join(stateDir, "ack.json")
		if st, sErr := os.Lstat(ackPath); sErr == nil && (!st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("private source journal changed")
		}
		if err := fsutil.WriteJSONAtomic(ackPath, *ack, 0600); err != nil {
			return err
		}
	}
	return nil
}

// crewOfflineTailIfUnchanged reports whether the tail-only journal already covers
// sourceStamp with no pending batch in flight, avoiding reading or decoding history.
func crewOfflineTailIfUnchanged(stateDir, sourceStamp string) (crewOfflineAppSource, []byte, bool, error) {
	if sourceStamp == "" {
		return crewOfflineAppSource{}, nil, false, nil
	}
	if st, err := os.Lstat(filepath.Join(stateDir, "messages.jsonl")); err == nil {
		if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
			return crewOfflineAppSource{}, nil, false, fmt.Errorf("private source journal changed")
		}
		return crewOfflineAppSource{}, nil, false, nil
	} else if !os.IsNotExist(err) {
		return crewOfflineAppSource{}, nil, false, err
	}
	pending, _, err := crewOfflineReadPending(stateDir)
	if err != nil || pending != nil {
		return crewOfflineAppSource{}, nil, false, err
	}
	seen, hasState, tailBytes, err := crewOfflineTailReadState(stateDir)
	if err != nil || !hasState || !seen.TailMode {
		return seen, tailBytes, false, err
	}
	if seen.SourceStamp == "" || seen.SourceStamp != sourceStamp {
		return seen, tailBytes, false, nil
	}
	return seen, tailBytes, true, nil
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

type crewOfflineDeltaPlan struct {
	Mode            string // "unchanged", "incremental", "full"
	Reason          string // "unchanged", "incremental", "cold", "upgrade_digest", "shrunk", "prefix_changed"
	TotalMsgs       int
	ReusedMsgs      int
	Uncovered       [][]byte // unstamped redacted JSON lines, each ending in '\n'
	BuildNextSource func(count int, newTailOffset int64, newTailHash string) crewOfflineAppSource
	UpgradedSource  *crewOfflineAppSource
}

// planCrewOfflineUncovered computes only the uncovered unstamped redacted lines from
// rawHistory (preferred, avoiding full-history decode) or typed history, without
// writing a full messages.jsonl copy (#7895).
func planCrewOfflineUncovered(conversationKey string, seen crewOfflineAppSource, hasState bool, rawHistory []json.RawMessage, history []llmtypes.MessageContent, sourceStamp string) (crewOfflineDeltaPlan, error) {
	started := time.Now()
	if rawHistory != nil {
		nonSysRaw := make([]json.RawMessage, 0, len(rawHistory))
		for _, item := range rawHistory {
			if rawHistoryMessageIsSystem(item) {
				continue
			}
			nonSysRaw = append(nonSysRaw, item)
		}
		fallbackReason := "cold"
		if hasState && seen.SourceRawSliceDigest == "" {
			fallbackReason = "upgrade_digest"
		} else if hasState && len(nonSysRaw) < seen.SourceMsgCount {
			fallbackReason = "shrunk"
		}
		if hasState && seen.SourceRawSliceDigest != "" && seen.SourceMsgCount >= 0 && len(nonSysRaw) >= seen.SourceMsgCount {
			h := sha256.New()
			for i := 0; i < seen.SourceMsgCount; i++ {
				h.Write(nonSysRaw[i])
				h.Write([]byte{'\n'})
			}
			if hex.EncodeToString(h.Sum(nil)) == seen.SourceRawSliceDigest {
				if len(nonSysRaw) == seen.SourceMsgCount {
					var upgraded *crewOfflineAppSource
					if sourceStamp != "" && seen.SourceStamp != sourceStamp {
						cp := seen
						cp.SourceStamp = sourceStamp
						upgraded = &cp
					}
					return crewOfflineDeltaPlan{
						Mode:           "unchanged",
						Reason:         "unchanged",
						TotalMsgs:      len(nonSysRaw),
						ReusedMsgs:     seen.SourceMsgCount,
						UpgradedSource: upgraded,
					}, nil
				}
				addedCount := len(nonSysRaw) - seen.SourceMsgCount
				uncovered := make([][]byte, 0, addedCount)
				newLineHashes := make([]string, 0, addedCount)
				cumSizes := make([]int, 0, addedCount)
				sliceDigests := make([]string, 0, addedCount)
				runningSize := seen.Size
				for i := seen.SourceMsgCount; i < len(nonSysRaw); i++ {
					var msg llmtypes.MessageContent
					if uErr := json.Unmarshal(nonSysRaw[i], &msg); uErr != nil {
						return crewOfflineDeltaPlan{}, uErr
					}
					h.Write(nonSysRaw[i])
					h.Write([]byte{'\n'})
					line, rErr := crewOfflineRedactedMessageLine(nonSysRaw[i], msg)
					if rErr != nil {
						return crewOfflineDeltaPlan{}, rErr
					}
					lineWithNL := make([]byte, len(line)+1)
					copy(lineWithNL, line)
					lineWithNL[len(line)] = '\n'
					uncovered = append(uncovered, lineWithNL)
					newLineHashes = append(newLineHashes, crewOfflineAppDigest(lineWithNL)[:16])
					runningSize += len(lineWithNL)
					cumSizes = append(cumSizes, runningSize)
					sliceDigests = append(sliceDigests, hex.EncodeToString(h.Sum(nil)))
				}
				baseLines := append([]string(nil), seen.Lines...)
				baseMsgCount := seen.SourceMsgCount
				log.Printf("[AGENT_OFFLINE_COPY] key=%s event=journal_sync mode=incremental total=%d reused=%d appended=%d elapsed_ms=%d",
					conversationKey, len(nonSysRaw), seen.SourceMsgCount, addedCount, time.Since(started).Milliseconds())
				return crewOfflineDeltaPlan{
					Mode:       "incremental",
					Reason:     "incremental",
					TotalMsgs:  len(nonSysRaw),
					ReusedMsgs: seen.SourceMsgCount,
					Uncovered:  uncovered,
					BuildNextSource: func(count int, newTailOffset int64, newTailHash string) crewOfflineAppSource {
						stamp := ""
						if count == addedCount {
							stamp = sourceStamp
						}
						lines := make([]string, 0, len(baseLines)+count)
						lines = append(lines, baseLines...)
						lines = append(lines, newLineHashes[:count]...)
						return crewOfflineAppSource{
							Size:                 cumSizes[count-1],
							Lines:                lines,
							SourceStamp:          stamp,
							SourceMsgCount:       baseMsgCount + count,
							SourceRawSliceDigest: sliceDigests[count-1],
							TailMode:             true,
							TailOffset:           newTailOffset,
							TailHash:             newTailHash,
						}
					},
				}, nil
			}
			fallbackReason = "prefix_changed"
		}

		// Decode non-system raw messages and record per-prefix raw slice digests for full/rewritten fallback.
		hSlice := sha256.New()
		decoded := make([]llmtypes.MessageContent, 0, len(nonSysRaw))
		sliceDigests := make([]string, 0, len(nonSysRaw))
		for _, item := range nonSysRaw {
			var msg llmtypes.MessageContent
			if uErr := json.Unmarshal(item, &msg); uErr != nil {
				return crewOfflineDeltaPlan{}, uErr
			}
			hSlice.Write(item)
			hSlice.Write([]byte{'\n'})
			decoded = append(decoded, msg)
			sliceDigests = append(sliceDigests, hex.EncodeToString(hSlice.Sum(nil)))
		}
		plan, err := planCrewOfflineUncoveredTyped(conversationKey, seen, hasState, decoded, sourceStamp, sliceDigests, fallbackReason)
		if err == nil {
			log.Printf("[AGENT_OFFLINE_COPY] key=%s event=journal_sync mode=full reason=%s total=%d reused=0 elapsed_ms=%d",
				conversationKey, fallbackReason, len(nonSysRaw), time.Since(started).Milliseconds())
		}
		return plan, err
	}

	return planCrewOfflineUncoveredTyped(conversationKey, seen, hasState, history, sourceStamp, nil, "full")
}

func planCrewOfflineUncoveredTyped(conversationKey string, seen crewOfflineAppSource, hasState bool, history []llmtypes.MessageContent, sourceStamp string, rawSliceDigests []string, reason string) (crewOfflineDeltaPlan, error) {
	nonSys := make([]llmtypes.MessageContent, 0, len(history))
	for _, message := range history {
		if message.Role != llmtypes.ChatMessageTypeSystem {
			nonSys = append(nonSys, message)
		}
	}

	// Fast incremental path for typed history callers when SourceRawDigest matches the prefix.
	if rawSliceDigests == nil && hasState && seen.SourceRawDigest != "" && seen.SourceMsgCount >= 0 && len(nonSys) >= seen.SourceMsgCount {
		h := sha256.New()
		for i := 0; i < seen.SourceMsgCount; i++ {
			rawMsg, mErr := json.Marshal(nonSys[i])
			if mErr != nil {
				return crewOfflineDeltaPlan{}, mErr
			}
			h.Write(rawMsg)
			h.Write([]byte{'\n'})
		}
		if hex.EncodeToString(h.Sum(nil)) == seen.SourceRawDigest {
			if len(nonSys) == seen.SourceMsgCount {
				var upgraded *crewOfflineAppSource
				if sourceStamp != "" && seen.SourceStamp != sourceStamp {
					cp := seen
					cp.SourceStamp = sourceStamp
					upgraded = &cp
				}
				return crewOfflineDeltaPlan{
					Mode:           "unchanged",
					Reason:         "unchanged",
					TotalMsgs:      len(nonSys),
					ReusedMsgs:     seen.SourceMsgCount,
					UpgradedSource: upgraded,
				}, nil
			}
			addedCount := len(nonSys) - seen.SourceMsgCount
			uncovered := make([][]byte, 0, addedCount)
			newLineHashes := make([]string, 0, addedCount)
			cumSizes := make([]int, 0, addedCount)
			rawDigests := make([]string, 0, addedCount)
			runningSize := seen.Size
			for i := seen.SourceMsgCount; i < len(nonSys); i++ {
				rawMsg, mErr := json.Marshal(nonSys[i])
				if mErr != nil {
					return crewOfflineDeltaPlan{}, mErr
				}
				h.Write(rawMsg)
				h.Write([]byte{'\n'})
				line, rErr := crewOfflineRedactedMessageLine(rawMsg, nonSys[i])
				if rErr != nil {
					return crewOfflineDeltaPlan{}, rErr
				}
				lineWithNL := make([]byte, len(line)+1)
				copy(lineWithNL, line)
				lineWithNL[len(line)] = '\n'
				uncovered = append(uncovered, lineWithNL)
				newLineHashes = append(newLineHashes, crewOfflineAppDigest(lineWithNL)[:16])
				runningSize += len(lineWithNL)
				cumSizes = append(cumSizes, runningSize)
				rawDigests = append(rawDigests, hex.EncodeToString(h.Sum(nil)))
			}
			baseLines := append([]string(nil), seen.Lines...)
			baseMsgCount := seen.SourceMsgCount
			return crewOfflineDeltaPlan{
				Mode:       "incremental",
				Reason:     "incremental",
				TotalMsgs:  len(nonSys),
				ReusedMsgs: seen.SourceMsgCount,
				Uncovered:  uncovered,
				BuildNextSource: func(count int, newTailOffset int64, newTailHash string) crewOfflineAppSource {
					stamp := ""
					if count == addedCount {
						stamp = sourceStamp
					}
					lines := make([]string, 0, len(baseLines)+count)
					lines = append(lines, baseLines...)
					lines = append(lines, newLineHashes[:count]...)
					return crewOfflineAppSource{
						Size:            cumSizes[count-1],
						Lines:           lines,
						SourceStamp:     stamp,
						SourceMsgCount:  baseMsgCount + count,
						SourceRawDigest: rawDigests[count-1],
						TailMode:        true,
						TailOffset:      newTailOffset,
						TailHash:        newTailHash,
					}
				},
			}, nil
		}
	}

	// Full / rewritten fallback: compute per-line redacted bytes, hashes, and cumulative prefix digests.
	var rawBuf bytes.Buffer
	hRaw := sha256.New()
	allLines := make([][]byte, 0, len(nonSys))
	allLineHashes := make([]string, 0, len(nonSys))
	cumRawSizes := make([]int, 0, len(nonSys))
	rawDigests := make([]string, 0, len(nonSys))
	for _, msg := range nonSys {
		rawMsg, mErr := json.Marshal(msg)
		if mErr != nil {
			return crewOfflineDeltaPlan{}, mErr
		}
		hRaw.Write(rawMsg)
		hRaw.Write([]byte{'\n'})
		line, rErr := crewOfflineRedactedMessageLine(rawMsg, msg)
		if rErr != nil {
			return crewOfflineDeltaPlan{}, rErr
		}
		lineWithNL := make([]byte, len(line)+1)
		copy(lineWithNL, line)
		lineWithNL[len(line)] = '\n'
		rawBuf.Write(lineWithNL)
		allLines = append(allLines, lineWithNL)
		allLineHashes = append(allLineHashes, crewOfflineAppDigest(lineWithNL)[:16])
		cumRawSizes = append(cumRawSizes, rawBuf.Len())
		rawDigests = append(rawDigests, hex.EncodeToString(hRaw.Sum(nil)))
	}
	raw := rawBuf.Bytes()
	finalRawSliceDigest := ""
	if len(rawSliceDigests) > 0 {
		finalRawSliceDigest = rawSliceDigests[len(rawSliceDigests)-1]
	}
	finalRawDigest := ""
	if len(rawDigests) > 0 {
		finalRawDigest = rawDigests[len(rawDigests)-1]
	}

	startIdx := 0
	if hasState && seen.Digest != "" && seen.Size <= len(raw) && crewOfflineAppDigest(raw[:seen.Size]) == seen.Digest {
		for startIdx < len(cumRawSizes) && cumRawSizes[startIdx] <= seen.Size {
			startIdx++
		}
	} else if hasState && len(seen.Lines) > 0 {
		knownBytes := crewOfflineAppKnownPrefix(raw, allLineHashes, seen.Lines)
		for startIdx < len(cumRawSizes) && cumRawSizes[startIdx] <= knownBytes {
			startIdx++
		}
		appendedBytes := len(raw) - knownBytes
		log.Printf("[AGENT_OFFLINE_COPY] key=%s event=source_rewritten kept_bytes=%d history_bytes=%d appended_bytes=%d", conversationKey, seen.TailOffset, len(raw), appendedBytes)
	}

	uncovered := allLines[startIdx:]
	if len(uncovered) == 0 {
		var upgraded *crewOfflineAppSource
		if !hasState || !seen.TailMode || (sourceStamp != "" && seen.SourceStamp != sourceStamp) || seen.SourceRawDigest == "" || (finalRawSliceDigest != "" && seen.SourceRawSliceDigest != finalRawSliceDigest) {
			cp := crewOfflineAppSource{
				Size:                 len(raw),
				Digest:               crewOfflineAppDigest(raw),
				Lines:                allLineHashes,
				SourceStamp:          sourceStamp,
				SourceMsgCount:       len(nonSys),
				SourceRawDigest:      finalRawDigest,
				SourceRawSliceDigest: finalRawSliceDigest,
				TailMode:             true,
				TailOffset:           seen.TailOffset,
				TailHash:             seen.TailHash,
			}
			upgraded = &cp
		}
		return crewOfflineDeltaPlan{
			Mode:           "unchanged",
			Reason:         reason,
			TotalMsgs:      len(nonSys),
			ReusedMsgs:     startIdx,
			UpgradedSource: upgraded,
		}, nil
	}

	return crewOfflineDeltaPlan{
		Mode:       "full",
		Reason:     reason,
		TotalMsgs:  len(nonSys),
		ReusedMsgs: startIdx,
		Uncovered:  uncovered,
		BuildNextSource: func(count int, newTailOffset int64, newTailHash string) crewOfflineAppSource {
			endIdx := startIdx + count
			stamp := ""
			if count == len(uncovered) {
				stamp = sourceStamp
			}
			coveredBytes := cumRawSizes[endIdx-1]
			sliceDigest := ""
			if len(rawSliceDigests) >= endIdx {
				sliceDigest = rawSliceDigests[endIdx-1]
			}
			linesCopy := append([]string(nil), allLineHashes[:endIdx]...)
			return crewOfflineAppSource{
				Size:                 coveredBytes,
				Digest:               crewOfflineAppDigest(raw[:coveredBytes]),
				Lines:                linesCopy,
				SourceStamp:          stamp,
				SourceMsgCount:       endIdx,
				SourceRawDigest:      rawDigests[endIdx-1],
				SourceRawSliceDigest: sliceDigest,
				TailMode:             true,
				TailOffset:           newTailOffset,
				TailHash:             newTailHash,
			}
		},
	}, nil
}

// crewOfflineMigrateLegacyJournal replaces a fully confirmed legacy messages.jsonl
// with a 4 KB tail.bin plus tail-mode source.json, then deletes messages.jsonl (#7895).
func crewOfflineMigrateLegacyJournal(stateDir, legacyPath, conversationKey, session string, confirmedOffset int64, confirmedTailHash string, loadHistory func() ([]llmtypes.MessageContent, error), extraTargetDirs []string, reason string) (int64, int, error) {
	st, err := os.Lstat(legacyPath)
	if err != nil {
		return 0, 0, err
	}
	if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return 0, 0, fmt.Errorf("private source journal changed")
	}
	journalSize := st.Size()
	if journalSize != confirmedOffset {
		return 0, 0, fmt.Errorf("legacy journal not fully confirmed")
	}
	f, err := os.Open(legacyPath)
	if err != nil {
		return 0, 0, err
	}
	start := max(int64(0), journalSize-crewOfflineTailLimit)
	tailBytes := make([]byte, journalSize-start)
	if len(tailBytes) > 0 {
		_, err = f.ReadAt(tailBytes, start)
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, 0, err
	}
	gotHash := crewOfflineTailHash(tailBytes)
	if gotHash != confirmedTailHash {
		return 0, 0, fmt.Errorf("source journal prefix changed")
	}

	var seen crewOfflineAppSource
	rawState, hasState, err := crewOfflineReadRegularFile(filepath.Join(stateDir, "source.json"))
	if err != nil {
		return 0, 0, err
	}
	if hasState {
		if json.Unmarshal(rawState, &seen) != nil || seen.Size < 0 {
			return 0, 0, fmt.Errorf("private source journal changed")
		}
	} else {
		rows := 0
		if journalSize > 0 {
			if rows, err = crewOfflineAppRowCount(legacyPath); err != nil {
				return 0, 0, err
			}
		}
		if loadHistory != nil {
			history, hErr := loadHistory()
			if hErr != nil {
				return 0, 0, hErr
			}
			raw, _, _, lErr := crewOfflineAppLinesWithRawDigest(history)
			if lErr != nil {
				return 0, 0, lErr
			}
			end := crewOfflineAppRowsEnd(raw, rows)
			seen = crewOfflineAppSource{
				Size:   end,
				Digest: crewOfflineAppDigest(raw[:end]),
				Lines:  crewOfflineAppLineHashes(raw[:end]),
			}
		}
	}
	seen.TailMode = true
	seen.TailOffset = journalSize
	seen.TailHash = gotHash

	if err := crewOfflineCommitTailLocal(stateDir, tailBytes, seen, nil); err != nil {
		return 0, 0, err
	}
	for _, extraDir := range extraTargetDirs {
		if extraDir == "" || extraDir == stateDir {
			continue
		}
		if err := crewOfflineCommitTailLocal(extraDir, tailBytes, seen, nil); err != nil {
			return 0, 0, err
		}
	}
	if err := os.Remove(legacyPath); err != nil && !os.IsNotExist(err) {
		return 0, 0, err
	}
	log.Printf("[AGENT_OFFLINE_COPY] key=%s session=%s event=journal_migrated journal_bytes=%d tail_bytes=%d pending_bytes=0 reason=%s",
		conversationKey, session, journalSize, len(tailBytes), reason)
	return journalSize, len(tailBytes), nil
}

// crewOfflineMigrateUnsharedLegacyIfConfirmed shrinks a previously shared chat's
// legacy messages.jsonl to tail.bin when ack.json already proves every byte was
// confirmed on the server and source.json is intact. Unsynced journals stay untouched.
func crewOfflineMigrateUnsharedLegacyIfConfirmed(dir, legacyPath, conversationKey, session string) bool {
	st, err := os.Lstat(legacyPath)
	if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if _, hasState, err := crewOfflineReadRegularFile(filepath.Join(dir, "source.json")); err != nil || !hasState {
		return false
	}
	ackRaw, hasAck, err := crewOfflineReadRegularFile(filepath.Join(dir, "ack.json"))
	if err != nil || !hasAck {
		return false
	}
	var ack crewOfflineCursor
	if json.Unmarshal(ackRaw, &ack) != nil || ack.Offset != st.Size() || ack.TailHash == "" {
		return false
	}
	_, _, err = crewOfflineMigrateLegacyJournal(dir, legacyPath, conversationKey, session, ack.Offset, ack.TailHash, nil, nil, "fully_synced_unshared")
	return err == nil
}

type crewOfflineTailTarget struct {
	project         string
	agent           string
	session         string
	conversationKey string
	stateDir        string
	writeAckFile    bool
	sourceStamp     string
	justReset       bool
	loadRawHistory  func() ([]json.RawMessage, error)
	commitBatch     func(ctx context.Context, cursor crewOfflineCursor, sourceSize int64, data []byte) (crewOfflineCursor, error)
	resetServer     func(ctx context.Context, reason string) (crewOfflineCursor, error)
}

// syncCrewOfflineTailTarget runs the shared tail-only sync state machine for both
// Mac and server-hosted chats (#7895):
//  1. Recovers lost commit replies using the persisted pending batch.
//  2. Resets & re-uploads from current history when the server is behind local base (reason=server_behind_local_tail).
//  3. Fails closed when the server is ahead or its tail hash disagrees.
//  4. Retries uncommitted pending batches verbatim (byte-identical At timestamps).
//  5. Sends newly uncovered history lines in <= 4 MiB pending-backed batches and keeps only the last 4 KB tail.
func syncCrewOfflineTailTarget(ctx context.Context, cursor crewOfflineCursor, target crewOfflineTailTarget) (crewOfflineCursor, bool, error) {
	state, hasState, tailBytes, err := crewOfflineTailReadState(target.stateDir)
	if err != nil {
		return cursor, false, err
	}
	pending, pendingBytes, err := crewOfflineReadPending(target.stateDir)
	if err != nil {
		return cursor, false, err
	}

	didUpload := false
	saveAck := func(c crewOfflineCursor) *crewOfflineCursor {
		if !target.writeAckFile {
			return nil
		}
		cp := c
		return &cp
	}

	// 1. Lost commit reply recovery: server already committed our pending batch.
	if pending != nil && cursor.Offset == pending.EndOffset && cursor.TailHash == pending.EndTailHash {
		if err := crewOfflineCommitTailLocal(target.stateDir, pending.EndTail, pending.NextSource, saveAck(cursor)); err != nil {
			return cursor, false, err
		}
		log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=pending_confirmed journal_bytes=0 tail_bytes=%d pending_bytes=0 offset=%d reason=lost_reply_recovered",
			target.project, target.agent, target.session, len(pending.EndTail), cursor.Offset)
		state, hasState, tailBytes = pending.NextSource, true, pending.EndTail
		pending, pendingBytes = nil, nil
		didUpload = true
	}

	// 2. Server behind local tail (e.g. server restored from backup): reset server copy and re-upload from history.
	if hasState && state.TailMode && cursor.Offset < state.TailOffset {
		if target.resetServer == nil {
			return cursor, false, fmt.Errorf("source server behind local tail")
		}
		log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=reset reason=server_behind_local_tail server_offset=%d local_offset=%d journal_bytes=0 tail_bytes=%d pending_bytes=%d",
			target.project, target.agent, target.session, cursor.Offset, state.TailOffset, len(tailBytes), len(pendingBytes))
		freshCursor, rErr := target.resetServer(ctx, "server_behind_local_tail")
		if rErr != nil {
			return cursor, false, rErr
		}
		if cErr := crewOfflineClearTailState(target.stateDir); cErr != nil {
			return cursor, false, cErr
		}
		cursor = freshCursor
		state = crewOfflineAppSource{TailMode: true, TailOffset: 0, TailHash: crewOfflineEmptyHash()}
		hasState, tailBytes, pending, pendingBytes = false, nil, nil, nil
		target.justReset = true
		didUpload = true
	}

	// 3. Fail closed if server is ahead of local tail or tail hash disagrees.
	localBase := int64(0)
	if hasState && state.TailMode {
		localBase = state.TailOffset
	}
	if cursor.Offset < 0 || cursor.Offset != localBase {
		return cursor, false, fmt.Errorf("source cursor exceeds its journal")
	}
	if cursor.TailHash != crewOfflineTailHash(tailBytes) {
		return cursor, false, fmt.Errorf("source journal prefix changed")
	}
	// Legacy source.json without messages.jsonl while server is at offset 0: treat as cold start.
	if hasState && !state.TailMode {
		state = crewOfflineAppSource{TailMode: true, TailOffset: 0, TailHash: crewOfflineEmptyHash()}
		hasState = false
	}

	// 4. Retry an uncommitted pending batch byte-identically before generating any new batch.
	if pending != nil {
		if pending.BaseOffset == cursor.Offset && pending.BaseTailHash == cursor.TailHash {
			log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=pending_retry journal_bytes=0 tail_bytes=%d pending_bytes=%d offset=%d reason=pending_retry",
				target.project, target.agent, target.session, len(tailBytes), len(pendingBytes), cursor.Offset)
			ack, cErr := target.commitBatch(ctx, cursor, pending.EndOffset, pendingBytes)
			if cErr != nil {
				return cursor, false, cErr
			}
			if ack.Offset != pending.EndOffset || ack.Revision != cursor.Revision+1 || ack.TailHash != pending.EndTailHash {
				return cursor, false, fmt.Errorf("source acknowledgement changed")
			}
			if err := crewOfflineCommitTailLocal(target.stateDir, pending.EndTail, pending.NextSource, saveAck(ack)); err != nil {
				return cursor, false, err
			}
			cursor = ack
			state, hasState, tailBytes = pending.NextSource, true, pending.EndTail
			pending, pendingBytes = nil, nil
			didUpload = true
		} else {
			crewOfflineClearPending(target.stateDir)
			pending, pendingBytes = nil, nil
		}
	}

	// 5. Stat gate when history file stamp has not changed.
	if !target.justReset && !didUpload && target.sourceStamp != "" && hasState && state.TailMode && state.SourceStamp == target.sourceStamp {
		log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=synced revision=%d offset=%d unchanged=true journal_bytes=0 tail_bytes=%d pending_bytes=0 reason=unchanged",
			target.project, target.agent, target.session, cursor.Revision, cursor.Offset, len(tailBytes))
		return cursor, true, nil
	}

	// 6. Load history and plan only uncovered lines.
	rawHistory, err := target.loadRawHistory()
	if err != nil {
		return cursor, false, err
	}
	plan, err := planCrewOfflineUncovered(target.conversationKey, state, hasState, rawHistory, nil, target.sourceStamp)
	if err != nil {
		return cursor, false, err
	}
	if len(plan.Uncovered) == 0 {
		if plan.UpgradedSource != nil || !hasState || !state.TailMode {
			next := state
			if plan.UpgradedSource != nil {
				next = *plan.UpgradedSource
			}
			next.TailMode = true
			next.TailOffset = cursor.Offset
			next.TailHash = crewOfflineTailHash(tailBytes)
			if err := crewOfflineCommitTailLocal(target.stateDir, tailBytes, next, nil); err != nil {
				return cursor, false, err
			}
		}
		log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=synced revision=%d offset=%d unchanged=%t journal_bytes=0 tail_bytes=%d pending_bytes=0 reason=%s",
			target.project, target.agent, target.session, cursor.Revision, cursor.Offset, !didUpload, len(tailBytes), plan.Reason)
		return cursor, !didUpload, nil
	}

	// 7. Send uncovered lines in <= crewOfflineDeltaLimit pending-backed batches.
	for sent := 0; sent < len(plan.Uncovered); {
		if err := ctx.Err(); err != nil {
			return cursor, false, err
		}
		stampAt := crewOfflineTailNow().UTC()
		var batchBuf bytes.Buffer
		batchCount := 0
		for i := sent; i < len(plan.Uncovered); i++ {
			stamped := crewOfflineAppStamp(plan.Uncovered[i], stampAt)
			if batchBuf.Len()+len(stamped) > crewOfflineDeltaLimit {
				break
			}
			batchBuf.Write(stamped)
			batchCount++
		}
		if batchCount == 0 {
			return cursor, false, fmt.Errorf("one source message exceeds delta capacity")
		}
		batchBytes := batchBuf.Bytes()
		endOffset := cursor.Offset + int64(len(batchBytes))
		endTail := crewOfflineTailBytes(tailBytes, batchBytes)
		endTailHash := crewOfflineTailHash(endTail)
		nextSource := plan.BuildNextSource(sent+batchCount, endOffset, endTailHash)
		pMeta := crewOfflinePendingBatch{
			BaseOffset:   cursor.Offset,
			BaseTailHash: cursor.TailHash,
			EndOffset:    endOffset,
			EndTailHash:  endTailHash,
			EndTail:      endTail,
			BatchHash:    crewOfflineAppDigest(batchBytes),
			BatchSize:    int64(len(batchBytes)),
			NextSource:   nextSource,
		}
		if err := crewOfflineWritePending(target.stateDir, pMeta, batchBytes); err != nil {
			return cursor, false, err
		}
		log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=pending_written journal_bytes=0 tail_bytes=%d pending_bytes=%d offset=%d reason=%s",
			target.project, target.agent, target.session, len(tailBytes), len(batchBytes), cursor.Offset, plan.Reason)
		ack, cErr := target.commitBatch(ctx, cursor, endOffset, batchBytes)
		if cErr != nil {
			return cursor, false, cErr
		}
		if ack.Offset != endOffset || ack.Revision != cursor.Revision+1 || ack.TailHash != endTailHash {
			return cursor, false, fmt.Errorf("source acknowledgement changed")
		}
		if err := crewOfflineCommitTailLocal(target.stateDir, endTail, nextSource, saveAck(ack)); err != nil {
			return cursor, false, err
		}
		cursor = ack
		state, hasState, tailBytes = nextSource, true, endTail
		sent += batchCount
		didUpload = true
	}

	log.Printf("[AGENT_OFFLINE_COPY] project=%s agent=%s session=%s event=synced revision=%d offset=%d unchanged=false journal_bytes=0 tail_bytes=%d pending_bytes=0 reason=%s",
		target.project, target.agent, target.session, cursor.Revision, cursor.Offset, len(tailBytes), plan.Reason)
	return cursor, false, nil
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
	TailMode             bool     `json:"tail_mode,omitempty"`
	TailOffset           int64    `json:"tail_offset,omitempty"`
	TailHash             string   `json:"tail_hash,omitempty"`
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
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("private source journal changed")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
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
