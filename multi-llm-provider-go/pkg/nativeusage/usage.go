// Package nativeusage reads accounting observations from an explicitly owned
// native runtime. It never starts a model or decides who may spend tokens.
package nativeusage

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Record identifies one provider measurement, independently of the foreground
// or runtime reader. Cached input remains separate and its inclusion explicit.
type Record struct {
	ID                 string    `json:"id"`
	NativeSessionID    string    `json:"native_session_id"`
	TurnID             string    `json:"native_turn_id,omitempty"`
	ParentTurnID       string    `json:"parent_native_turn_id,omitempty"`
	TaskID             string    `json:"task_id,omitempty"`
	OwnerType          string    `json:"owner_type,omitempty"`
	Model              string    `json:"model,omitempty"`
	ParentModel        string    `json:"parent_model,omitempty"`
	Timestamp          time.Time `json:"timestamp"`
	Input              int64     `json:"input_tokens"`
	Output             int64     `json:"output_tokens"`
	CacheRead          int64     `json:"cache_read_tokens"`
	CacheWrite         int64     `json:"cache_write_tokens"`
	Reasoning          int64     `json:"reasoning_tokens"`
	InputIncludesCache bool      `json:"input_includes_cache"`
	EstimatedUSD       *float64  `json:"estimated_usd,omitempty"`
	Path               string    `json:"source_path"`
	Offset             int64     `json:"source_offset"`
}

// Key is shared by every accounting path. A notification is not another model
// call: a helper message keeps its message id when mirrored in the parent.
func (r Record) Key(provider, account string) string {
	return strings.Join([]string{"native", provider, account, r.NativeSessionID, r.ID}, "\x1f")
}

type Totals struct{ Input, Output, CacheRead, CacheWrite int64 }
type Limit struct {
	Name                    string
	UsedPercent             float64
	WindowMinutes, ResetsAt int64
}

// PrivateUsage must not be put in a shared chat event or project response.
type PrivateUsage struct {
	ContextUsed, ContextWindow int64
	Limits                     []Limit
}
type Snapshot struct {
	Records     []Record
	Positions   map[string]int64
	Cumulative  map[string]Totals
	Private     PrivateUsage `json:"-"`
	Supported   bool
	CaughtUp    bool
	Gaps        int
	SourceStamp string
}

func Supported(provider string) bool {
	return provider == "claude-code" || provider == "codex-cli" || provider == "muse-cli" || provider == "pi-cli"
}

func sourcePaths(provider, path string) ([]string, error) {
	paths := []string{path}
	if provider == "claude-code" {
		children, _ := filepath.Glob(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents", "agent-*.jsonl"))
		paths = append(paths, children...)
	}
	if provider == "muse-cli" {
		root := filepath.Join(filepath.Dir(path), "subagent")
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if !d.IsDir() && d.Name() == "session.jsonl" {
				paths = append(paths, p)
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return paths, nil
}

func stampPaths(paths []string) (string, error) {
	var stamp strings.Builder
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&stamp, "%s\x00%d\x00%d\n", path, info.Size(), info.ModTime().UnixNano())
	}
	return stamp.String(), nil
}

// SourceStamp checks only file metadata, including new owned helper files.
func SourceStamp(provider, path string) (string, error) {
	paths, err := sourcePaths(provider, path)
	if err != nil {
		return "", err
	}
	return stampPaths(paths)
}

// ReadStats reports the incremental I/O work performed by one Reader.Read call.
type ReadStats struct {
	Files            int
	BytesRead        int64
	SkippedUnchanged int
	Resets           int
}

type fileState struct {
	info       os.FileInfo
	size       int64
	modNano    int64
	offset     int64
	caughtUp   bool
	gaps       int
	turn       string
	model      string
	models     map[string]string
	ambiguous  map[string]bool
	byID       map[string]Record
	cumulative map[string]Totals
	private    PrivateUsage
	hasPrivate bool
}

func newFileState() *fileState {
	return &fileState{
		caughtUp:   true,
		models:     map[string]string{},
		ambiguous:  map[string]bool{},
		byID:       map[string]Record{},
		cumulative: map[string]Totals{},
	}
}

// Reader incrementally reads native usage files, skipping unchanged files and
// seeking to the last complete line offset on appends. Truncation or rotation
// (changed inode/file identity or smaller file size) resets that file to offset 0.
type Reader struct {
	provider string
	session  string
	rootPath string
	files    map[string]*fileState
}

// NewReader creates an incremental native usage reader for one runtime session.
func NewReader() *Reader {
	return &Reader{files: map[string]*fileState{}}
}

// Reset discards all cached per-file offsets and parser state.
func (r *Reader) Reset() {
	r.provider = ""
	r.session = ""
	r.rootPath = ""
	r.files = map[string]*fileState{}
}

// Read includes owned helper files under this runtime only. It returns no
// historical billing decision: the host applies its durable coverage boundary.
func Read(ctx context.Context, provider, session, path string) (Snapshot, error) {
	s, _, err := NewReader().Read(ctx, provider, session, path)
	return s, err
}

// Read refreshes the usage snapshot incrementally for provider/session/path.
func (r *Reader) Read(ctx context.Context, provider, session, path string) (Snapshot, ReadStats, error) {
	s := Snapshot{Supported: Supported(provider), CaughtUp: true, Positions: map[string]int64{}, Cumulative: map[string]Totals{}}
	var stats ReadStats
	if !s.Supported {
		return s, stats, nil
	}
	if session == "" || path == "" {
		return s, stats, fmt.Errorf("exact native session and source required")
	}
	if r.files == nil || r.provider != provider || r.session != session || r.rootPath != path {
		r.provider = provider
		r.session = session
		r.rootPath = path
		r.files = map[string]*fileState{}
	}
	paths, err := sourcePaths(provider, path)
	if err != nil {
		return s, stats, err
	}
	stats.Files = len(paths)
	active := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		active[p] = struct{}{}
	}
	for existing := range r.files {
		if _, ok := active[existing]; !ok {
			delete(r.files, existing)
		}
	}

	var stamp strings.Builder
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return s, stats, err
		}
		info, err := os.Stat(p)
		if err != nil {
			delete(r.files, p)
			return s, stats, err
		}
		fmt.Fprintf(&stamp, "%s\x00%d\x00%d\n", p, info.Size(), info.ModTime().UnixNano())

		fs := r.files[p]
		if fs != nil && fs.info != nil && os.SameFile(fs.info, info) && fs.size == info.Size() && fs.modNano == info.ModTime().UnixNano() {
			stats.SkippedUnchanged++
			continue
		}
		if err := r.readFileIncremental(ctx, provider, session, path, p, &stats); err != nil {
			return s, stats, err
		}
	}
	s.SourceStamp = stamp.String()

	byID := map[string]Record{}
	models := map[string]string{}
	ambiguousModels := map[string]bool{}
	setMergedModel := func(turn, model string) {
		if model == "" {
			return
		}
		if old := models[turn]; old != "" && old != model {
			ambiguousModels[turn] = true
		}
		models[turn] = model
	}

	for _, p := range paths {
		fs := r.files[p]
		if fs == nil {
			continue
		}
		s.Positions[p] = fs.offset
		if !fs.caughtUp {
			s.CaughtUp = false
		}
		s.Gaps += fs.gaps
		for name, totals := range fs.cumulative {
			s.Cumulative[name] = totals
		}
		if fs.hasPrivate {
			s.Private = fs.private
		}
		for turn, model := range fs.models {
			if fs.ambiguous[turn] {
				ambiguousModels[turn] = true
			}
			setMergedModel(turn, model)
		}
		for id, rec := range fs.byID {
			if old, ok := byID[id]; ok {
				byID[id] = mergeUsageRecord(old, rec)
			} else {
				byID[id] = rec
			}
		}
	}

	for _, rec := range byID {
		if provider == "muse-cli" {
			if !ambiguousModels[rec.TurnID] {
				rec.Model = models[rec.TurnID]
			}
			if rec.Model == "" && !ambiguousModels[rec.ParentTurnID] {
				rec.ParentModel = models[rec.ParentTurnID]
			}
		}
		s.Records = append(s.Records, rec)
	}
	sort.Slice(s.Records, func(i, j int) bool {
		a, b := s.Records[i], s.Records[j]
		if a.Timestamp.Equal(b.Timestamp) {
			return a.ID < b.ID
		}
		return a.Timestamp.Before(b.Timestamp)
	})
	return s, stats, nil
}

func (r *Reader) readFileIncremental(ctx context.Context, provider, session, rootPath, p string, stats *ReadStats) error {
	f, err := os.Open(p)
	if err != nil {
		delete(r.files, p)
		return err
	}
	defer f.Close()

	openInfo, err := f.Stat()
	if err != nil {
		delete(r.files, p)
		return err
	}

	fs := r.files[p]
	if fs == nil || fs.info == nil || !os.SameFile(fs.info, openInfo) || openInfo.Size() < fs.offset {
		if fs != nil {
			stats.Resets++
		}
		fs = newFileState()
		r.files[p] = fs
	}
	if fs.offset > 0 {
		if _, err := f.Seek(fs.offset, io.SeekStart); err != nil {
			fs = newFileState()
			r.files[p] = fs
			if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
				return seekErr
			}
		}
	}

	setModel := func(turn, model string) {
		if model == "" {
			return
		}
		if old := fs.models[turn]; old != "" && old != model {
			fs.ambiguous[turn] = true
		}
		fs.models[turn] = model
	}

	reader := bufio.NewReader(f)
	fs.caughtUp = true
	for {
		if err := ctx.Err(); err != nil {
			// Preserve offset progress without stamping openInfo.Size(), so the
			// next poll resumes from fs.offset instead of restarting at byte 0.
			fs.info = openInfo
			fs.size = fs.offset
			fs.modNano = 0
			fs.caughtUp = false
			return err
		}
		line, e := reader.ReadBytes('\n')
		if len(line) > 0 {
			stats.BytesRead += int64(len(line))
		}
		if e == io.EOF {
			if len(line) > 0 {
				fs.caughtUp = false
			}
			break
		}
		if e != nil {
			fs.info = openInfo
			fs.size = fs.offset
			fs.modNano = 0
			fs.caughtUp = false
			return e
		}
		fs.offset += int64(len(line))
		if len(line) > 8<<20 {
			fs.gaps++
			continue
		}
		var row map[string]any
		if json.Unmarshal(line, &row) != nil {
			fs.gaps++
			continue
		}
		rec := Record{NativeSessionID: session, Path: p, Offset: fs.offset, Timestamp: timestamp(row)}
		switch provider {
		case "claude-code":
			if p == rootPath && str(row, "sessionId") != "" && str(row, "sessionId") != session {
				delete(r.files, p)
				return fmt.Errorf("native session mismatch")
			}
			if str(row, "type") == "user" {
				fs.turn = str(row, "uuid")
			}
			if str(row, "type") == "cost-state" {
				for name, v := range obj(row["modelUsage"]) {
					u := obj(v)
					fs.cumulative[name] = Totals{num(u, "inputTokens"), num(u, "outputTokens"), num(u, "cacheReadInputTokens"), num(u, "cacheCreationInputTokens")}
				}
				continue
			}
			if str(row, "type") != "assistant" {
				continue
			}
			m := obj(row["message"])
			u := obj(m["usage"])
			rec.ID = str(m, "id")
			rec.Model = str(m, "model")
			rec.TurnID = fs.turn
			sidechain, _ := row["isSidechain"].(bool)
			if p != rootPath || sidechain {
				rec.TaskID = strings.TrimSuffix(filepath.Base(p), ".jsonl")
				rec.OwnerType = "helper"
			}
			rec.Input = num(u, "input_tokens")
			rec.Output = num(u, "output_tokens")
			rec.CacheRead = num(u, "cache_read_input_tokens")
			rec.CacheWrite = num(u, "cache_creation_input_tokens")
			// The main thread's latest prompt is what fills the window; Claude
			// does not write the window size, so callers use the model's.
			if rec.OwnerType == "" {
				if used := rec.Input + rec.CacheRead + rec.CacheWrite; used > 0 {
					fs.private.ContextUsed = used
					fs.hasPrivate = true
				}
			}
		case "codex-cli":
			payload := obj(row["payload"])
			if str(row, "type") == "session_meta" && str(payload, "id") != "" && str(payload, "id") != session {
				delete(r.files, p)
				return fmt.Errorf("native session mismatch")
			}
			if str(row, "type") == "turn_context" {
				fs.turn = str(payload, "turn_id")
				fs.model = str(payload, "model")
				fs.models[fs.turn] = fs.model
			}
			if str(row, "type") == "event_msg" && str(payload, "type") == "token_count" {
				infoObj := obj(payload["info"])
				u := obj(infoObj["total_token_usage"])
				fs.cumulative[session] = Totals{num(u, "input_tokens"), num(u, "output_tokens"), num(u, "cached_input_tokens"), num(u, "cache_write_input_tokens")}
				last := obj(infoObj["last_token_usage"])
				fs.private.ContextUsed = num(last, "total_tokens")
				fs.private.ContextWindow = num(infoObj, "model_context_window")
				limits := obj(payload["rate_limits"])
				fs.private.Limits = nil
				for _, name := range []string{"primary", "secondary"} {
					if w := obj(limits[name]); w != nil {
						percent, ok := w["used_percent"].(float64)
						if ok {
							fs.private.Limits = append(fs.private.Limits, Limit{name, percent, num(w, "window_minutes"), num(w, "resets_at")})
						}
					}
				}
				fs.hasPrivate = true
				continue
			}
			if str(row, "type") != "token_usage_record" {
				continue
			}
			u := obj(payload["usage"])
			rec.ID = str(payload, "response_id")
			rec.TurnID = str(payload, "turn_id")
			rec.Model = fs.models[rec.TurnID]
			if rec.Model == "" {
				rec.Model = fs.model
			}
			rec.InputIncludesCache = true
			rec.Input = num(u, "input_tokens")
			rec.Output = num(u, "output_tokens")
			rec.CacheRead = num(u, "cached_input_tokens")
			rec.CacheWrite = num(u, "cache_write_input_tokens")
			rec.Reasoning = num(u, "reasoning_output_tokens")
		case "muse-cli":
			w := obj(row["payload"])
			ev := obj(w["event"])
			if ev == nil {
				continue
			}
			rec.TurnID = str(w, "run_id")
			if str(ev, "kind") == "model_completed" {
				if name := str(ev, "model"); name != "" {
					setModel(rec.TurnID, name)
				}
				continue
			}
			if str(ev, "kind") == "run_model" {
				recObj := obj(ev["record"])
				setModel(str(obj(recObj["run_stream"]), "id"), str(recObj, "model_id"))
				continue
			}
			if str(ev, "kind") != "goal_usage_attribution" {
				continue
			}
			recObj := obj(ev["record"])
			u := obj(recObj["quantity"])
			reported, _ := u["reported"].(bool)
			if str(recObj, "usage_family") != "provider" || str(u, "unit") != "tokens" || !reported {
				continue
			}
			o := obj(recObj["owner"])
			rec.ID = str(recObj, "usage_id")
			rec.OwnerType = str(o, "owner_type")
			rec.TaskID = str(o, "owner_id")
			rec.InputIncludesCache = true
			if ownerRun := str(o, "run_id"); ownerRun != "" && ownerRun != rec.TurnID {
				rec.ParentTurnID = rec.TurnID
				rec.TurnID = ownerRun
			}
			rec.Input = num(u, "input_tokens")
			rec.Output = num(u, "output_tokens")
			rec.CacheRead = num(u, "cached_tokens")
			rec.CacheWrite = num(u, "cache_write_tokens")
			rec.Reasoning = num(u, "reasoning_tokens")
			if p == rootPath && (rec.OwnerType == "" || rec.OwnerType == "main_root") && rec.Input > 0 {
				fs.private.ContextUsed = rec.Input
				fs.hasPrivate = true
			}
		case "pi-cli":
			if str(row, "type") == "session" && str(row, "id") != session {
				delete(r.files, p)
				return fmt.Errorf("native session mismatch")
			}
			m := obj(row["message"])
			if str(row, "type") != "message" || str(m, "role") != "assistant" {
				continue
			}
			u := obj(m["usage"])
			rec.ID = str(row, "id")
			rec.Model = str(m, "model")
			if prov := strings.TrimSpace(str(m, "provider")); prov != "" && rec.Model != "" && !strings.Contains(rec.Model, "/") {
				rec.Model = prov + "/" + rec.Model
			}
			rec.Input = num(u, "input")
			rec.Output = num(u, "output")
			rec.CacheRead = num(u, "cacheRead")
			rec.CacheWrite = num(u, "cacheWrite")
			if costObj := obj(u["cost"]); costObj != nil {
				if total, ok := costObj["total"].(float64); ok && total > 0 && !math.IsNaN(total) && !math.IsInf(total, 0) {
					v := total
					rec.EstimatedUSD = &v
				}
			}
			if used := rec.Input + rec.CacheRead + rec.CacheWrite; used > 0 {
				fs.private.ContextUsed = used
				fs.hasPrivate = true
			}
		}
		if rec.Input+rec.Output+rec.CacheRead+rec.CacheWrite == 0 {
			continue
		}
		if rec.ID == "" {
			fs.gaps++
			continue
		}
		if old, ok := fs.byID[rec.ID]; ok {
			rec = mergeUsageRecord(old, rec)
		}
		fs.byID[rec.ID] = rec
	}

	fs.info = openInfo
	fs.size = openInfo.Size()
	fs.modNano = openInfo.ModTime().UnixNano()
	return nil
}

func mergeUsageRecord(old, r Record) Record {
	if r.OwnerType == "" && old.OwnerType != "" {
		r.OwnerType, r.TaskID = old.OwnerType, old.TaskID
	}
	r.Input = max(r.Input, old.Input)
	r.Output = max(r.Output, old.Output)
	r.CacheRead = max(r.CacheRead, old.CacheRead)
	r.CacheWrite = max(r.CacheWrite, old.CacheWrite)
	r.Reasoning = max(r.Reasoning, old.Reasoning)
	if r.Model == "" {
		r.Model = old.Model
	}
	if old.EstimatedUSD != nil && (r.EstimatedUSD == nil || *old.EstimatedUSD > *r.EstimatedUSD) {
		v := *old.EstimatedUSD
		r.EstimatedUSD = &v
	}
	// Growing observations keep the call's first timestamp. Moving
	// it into a later generation could charge the same call twice.
	if !old.Timestamp.IsZero() && (r.Timestamp.IsZero() || old.Timestamp.Before(r.Timestamp)) {
		r.Timestamp = old.Timestamp
	}
	return r
}

func obj(v any) map[string]any              { m, _ := v.(map[string]any); return m }
func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func num(m map[string]any, k string) int64  { n, _ := m[k].(float64); return int64(n) }
func timestamp(m map[string]any) time.Time {
	if n := num(m, "recorded_at"); n > 0 {
		return time.UnixMicro(n)
	}
	t, _ := time.Parse(time.RFC3339Nano, str(m, "timestamp"))
	return t
}
