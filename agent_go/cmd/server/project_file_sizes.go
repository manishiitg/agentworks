package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Long project files (#8483). Rules files load into every chat, and some coding
// apps silently stop reading past a size, so the chat's notice slot suggests a
// tidy-up when a file passes the stricter of the Anthropic and OpenAI guidance:
// rules files 200 lines each or 32 KiB together (Codex project_doc_max_bytes),
// MEMORY.md 200 lines or 25 KiB (Claude Code memory index), SKILL.md 500 lines.
const (
	longFileNudgeFlag     = "long_file_nudge"
	rulesFileMaxLines     = 200
	rulesFilesMaxBytes    = 32 * 1024
	memoryFileMaxLines    = 200
	memoryFileMaxBytes    = 25 * 1024
	skillFileMaxLines     = 500
	longFileReadLimit     = 4 << 20
	longFileSnoozeGrowth  = 1.2 // "Not now" holds until the file grows another 20%
	longFileNoticesBody   = 4096
	longFileDismissedName = "long-file-notices.json"
)

var rulesFileNames = []string{"AGENTS.md", "CLAUDE.md", "PROJECT_INSTRUCTIONS.md"}

type longFileNotice struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // rules | rules_total | memory | skill
	Path     string `json:"path"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Request  string `json:"request"`
	Lines    int    `json:"lines"`
	Bytes    int64  `json:"bytes"`
	MaxLines int    `json:"max_lines,omitempty"`
	MaxBytes int64  `json:"max_bytes,omitempty"`
}

type measuredFile struct {
	rel   string
	lines int
	bytes int64
}

func measureProjectFile(abs, rel string) (measuredFile, bool) {
	info, err := os.Stat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return measuredFile{}, false
	}
	f, err := os.Open(abs)
	if err != nil {
		return measuredFile{}, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, longFileReadLimit))
	if err != nil {
		return measuredFile{}, false
	}
	lines := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		lines++
	}
	return measuredFile{rel: rel, lines: lines, bytes: info.Size()}, true
}

func kb(n int64) string {
	if n < 10*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%d KB", (n+512)/1024)
}

// projectLongFileNotices measures one project's files. files is the project's
// own folder (rules files, MEMORY.md, skills/); resources is its .agentworks
// folder (skills/) when that is separate.
func projectLongFileNotices(files, resources string) []longFileNotice {
	out := []longFileNotice{}
	rules := []measuredFile{}
	var seen []os.FileInfo
	var rulesBytes int64
	for _, name := range rulesFileNames {
		abs := filepath.Join(files, name)
		info, err := os.Stat(abs)
		if err != nil {
			continue
		}
		dup := false
		for _, other := range seen {
			if os.SameFile(info, other) {
				dup = true // CLAUDE.md is often a link to AGENTS.md; count it once
			}
		}
		if dup {
			continue
		}
		seen = append(seen, info)
		m, ok := measureProjectFile(abs, name)
		if !ok || m.bytes == 0 {
			continue
		}
		rules = append(rules, m)
		rulesBytes += m.bytes
	}
	for _, m := range rules {
		if m.lines <= rulesFileMaxLines {
			continue
		}
		out = append(out, longFileNotice{
			ID: "rules:" + m.rel, Kind: "rules", Path: m.rel, Lines: m.lines, Bytes: m.bytes, MaxLines: rulesFileMaxLines,
			Title:  fmt.Sprintf("%s is %d lines long", m.rel, m.lines),
			Detail: fmt.Sprintf("It loads into every chat. Under %d lines keeps agents faster and more accurate.", rulesFileMaxLines),
			Request: fmt.Sprintf("%s in this project is %d lines; the recommended size is under %d lines, because it loads into every chat. "+
				"Tidy it: move step-by-step procedures and detail that only some tasks need into project skills, and leave a one-line pointer to each skill. "+
				"Keep the rules that apply to every task, merge duplicates and drop rules that are out of date. Then tell me what moved where.", m.rel, m.lines, rulesFileMaxLines),
		})
	}
	if rulesBytes > rulesFilesMaxBytes {
		names := make([]string, 0, len(rules))
		for _, m := range rules {
			names = append(names, m.rel)
		}
		joined := strings.Join(names, ", ")
		out = append(out, longFileNotice{
			ID: "rules_total", Kind: "rules_total", Path: joined, Bytes: rulesBytes, MaxBytes: rulesFilesMaxBytes,
			Title:  fmt.Sprintf("Project rules files add up to %s", kb(rulesBytes)),
			Detail: "Some coding apps stop reading rules after 32 KB, so the rest is ignored.",
			Request: fmt.Sprintf("This project's rules files (%s) add up to %s; some coding apps (Codex) stop reading after 32 KB. "+
				"Tidy them: move procedures and detail that only some tasks need into project skills with a one-line pointer each, "+
				"merge duplicates across the files and drop rules that are out of date. Then tell me what moved where.", joined, kb(rulesBytes)),
		})
	}
	if m, ok := measureProjectFile(filepath.Join(files, "MEMORY.md"), "MEMORY.md"); ok && (m.bytes > memoryFileMaxBytes || m.lines > memoryFileMaxLines) {
		size := kb(m.bytes)
		limit := "25 KB"
		if m.bytes <= memoryFileMaxBytes {
			size, limit = fmt.Sprintf("%d lines", m.lines), fmt.Sprintf("%d lines", memoryFileMaxLines)
		}
		out = append(out, longFileNotice{
			ID: "memory", Kind: "memory", Path: "MEMORY.md", Lines: m.lines, Bytes: m.bytes, MaxLines: memoryFileMaxLines, MaxBytes: memoryFileMaxBytes,
			Title:  fmt.Sprintf("Project memory is %s (limit %s)", size, limit),
			Detail: "Some coding apps read only the first 25 KB or 200 lines of it.",
			Request: fmt.Sprintf("MEMORY.md in this project is %s and %d lines; some coding apps read only the first 25 KB or 200 lines. "+
				"Tidy it to under that: merge duplicate entries, remove facts that are stale or no longer true, and shorten long entries. "+
				"Keep facts in MEMORY.md (don't move them into skills). Then tell me what you removed or merged.", kb(m.bytes), m.lines),
		})
	}
	roots := []string{files}
	if resources != "" && filepath.Clean(resources) != filepath.Clean(files) {
		roots = append(roots, resources)
	}
	for _, root := range roots {
		matches, _ := filepath.Glob(filepath.Join(root, "skills", "*", "SKILL.md"))
		sort.Strings(matches)
		for _, abs := range matches {
			dir := filepath.Dir(abs)
			if _, err := os.Stat(filepath.Join(dir, ".agentworks-managed")); err == nil {
				continue // AgentWorks' own skills are ours to fix, not the person's
			}
			rel, err := filepath.Rel(files, abs)
			if err != nil || strings.HasPrefix(rel, "..") {
				rel = filepath.Join(filepath.Base(root), "skills", filepath.Base(dir), "SKILL.md")
			}
			rel = filepath.ToSlash(rel)
			m, ok := measureProjectFile(abs, rel)
			if !ok || m.lines <= skillFileMaxLines {
				continue
			}
			name := filepath.Base(dir)
			out = append(out, longFileNotice{
				ID: "skill:" + rel, Kind: "skill", Path: rel, Lines: m.lines, Bytes: m.bytes, MaxLines: skillFileMaxLines,
				Title:  fmt.Sprintf("The %s skill is %d lines long", name, m.lines),
				Detail: fmt.Sprintf("Under %d lines, with detail in reference files, keeps it quick to use.", skillFileMaxLines),
				Request: fmt.Sprintf("The %s skill (%s) is %d lines; the recommended size is under %d. "+
					"Keep SKILL.md a short overview and move detailed sections into reference files in the skill's folder, each linked from SKILL.md. "+
					"Then tell me what moved where.", name, rel, m.lines, skillFileMaxLines),
			})
		}
	}
	return out
}

var longFileHoldMu sync.Mutex

// longFileHold hides one notice in every chat of the project: "Not now" until
// the file grows another 20%, a Tidy up while that chat works on it (#8526).
type longFileHold struct {
	Bytes int64     `json:"bytes"`
	Asked time.Time `json:"asked,omitempty"`
}

const longFileTidyWait = 30 * time.Minute

func readLongFileHolds(private string) map[string]longFileHold {
	out := map[string]longFileHold{}
	if data, err := os.ReadFile(filepath.Join(private, longFileDismissedName)); err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

// filterLongFileHeld records a "Not now" (dismiss) or a Tidy up (asked) and
// drops the notices on hold. A Tidy up holds until the file changes (shown
// again if still over) or longFileTidyWait passes with no change.
func filterLongFileHeld(private, dismiss, asked string, now time.Time, notices []longFileNotice) []longFileNotice {
	if private == "" {
		return notices
	}
	longFileHoldMu.Lock()
	defer longFileHoldMu.Unlock()
	holds := readLongFileHolds(private)
	changed := false
	for _, n := range notices {
		switch n.ID {
		case dismiss:
			holds[n.ID] = longFileHold{Bytes: n.Bytes}
			changed = true
		case asked:
			holds[n.ID] = longFileHold{Bytes: n.Bytes, Asked: now}
			changed = true
		}
	}
	kept := []longFileNotice{}
	live := map[string]bool{}
	for _, n := range notices {
		live[n.ID] = true
		hold, ok := holds[n.ID]
		if ok && hold.Asked.IsZero() && float64(n.Bytes) < float64(hold.Bytes)*longFileSnoozeGrowth {
			continue
		}
		if ok && !hold.Asked.IsZero() && n.Bytes == hold.Bytes && now.Sub(hold.Asked) < longFileTidyWait {
			continue
		}
		if ok && !hold.Asked.IsZero() {
			delete(holds, n.ID) // the tidy-up saved and it is still over, or it stalled: offer it again
			changed = true
		}
		kept = append(kept, n)
	}
	for id := range holds {
		if !live[id] { // back under the limit: a later growth past it shows again
			delete(holds, id)
			changed = true
		}
	}
	if changed {
		if data, err := json.Marshal(holds); err == nil {
			_ = os.MkdirAll(private, 0o700)
			_ = os.WriteFile(filepath.Join(private, longFileDismissedName), data, 0o600)
		}
	}
	return kept
}

func (api *StreamingAPI) handleLongFileNotices(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Workspace string `json:"workspace_path"`
		Dismiss   string `json:"dismiss,omitempty"`
		Asked     string `json:"asked,omitempty"` // Tidy up was pressed in one chat; hide it in all of them
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, longFileNoticesBody)).Decode(&in) != nil {
		externalError(w, http.StatusBadRequest, "invalid_request", "Choose a project")
		return
	}
	empty := map[string]any{"notices": []longFileNotice{}}
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		externalError(w, http.StatusUnauthorized, "login_required", "Sign in to see project notices")
		return
	}
	workspace := strings.TrimSuffix(strings.TrimSpace(in.Workspace), "/")
	if !featureflags.On(longFileNudgeFlag) {
		logOnChange("long_file|"+claims.UserID+"|"+workspace, "[FILE_SIZE] event=notices person=%q workspace=%q count=0 reason=flag_off", claims.UserID, workspace)
		externalJSON(w, empty)
		return
	}
	crew, ok := resolveCrewPath(r.Context(), claims.UserID, workspace)
	if !ok || crew.Rest != "" || crewAccessFor(claims, crew) != crewAccessOwner {
		// Only someone who can change the project's files is asked to tidy them.
		logOnChange("long_file|"+claims.UserID+"|"+workspace, "[FILE_SIZE] event=notices person=%q workspace=%q count=0 reason=not_project_owner", claims.UserID, workspace)
		externalJSON(w, empty)
		return
	}
	roots, found, err := crewStorageRoots(crew.Root)
	if err != nil || !found || roots.Files == "" {
		logOnChange("long_file|"+claims.UserID+"|"+crew.Root, "[FILE_SIZE] event=notices person=%q project=%q count=0 reason=no_project_folder", claims.UserID, crew.Root)
		externalJSON(w, empty)
		return
	}
	all := projectLongFileNotices(roots.Files, roots.Resources)
	shown := filterLongFileHeld(roots.Private, in.Dismiss, in.Asked, time.Now(), all)
	if in.Dismiss != "" {
		log.Printf("[FILE_SIZE] event=dismissed person=%q project=%q notice=%q", claims.UserID, crew.Root, in.Dismiss)
	}
	if in.Asked != "" {
		log.Printf("[FILE_SIZE] event=tidy_asked person=%q project=%q notice=%q hold=%s", claims.UserID, crew.Root, in.Asked, longFileTidyWait)
	}
	parts := make([]string, 0, len(all))
	for _, n := range all {
		parts = append(parts, fmt.Sprintf("%s:%dL/%dB", n.ID, n.Lines, n.Bytes))
	}
	logOnChange("long_file|"+claims.UserID+"|"+crew.Root, "[FILE_SIZE] event=notices person=%q project=%q over=%d shown=%d files=%q",
		claims.UserID, crew.Root, len(all), len(shown), strings.Join(parts, ","))
	externalJSON(w, map[string]any{"notices": shown})
}
