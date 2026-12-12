package agycli

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	agyCrashMaxCopyBytes   = 4 << 20 // 4 MiB per crash dump
	agyCrashSummaryReadMax = 64 << 10
)

var (
	agyCrashBase64Re     = regexp.MustCompile(`[A-Za-z0-9+/=]{64,}`)
	agyCrashAssignmentRe = regexp.MustCompile(`(?i)(?:authorization|api[_-]?key|token|secret|password)\s*[:=]\s*[^,;\s]+`)
	agyCrashGoFrameRe    = regexp.MustCompile(`([^\s/\\]+\.go:\d+)`)
)

func agyCrashLogDir(home string) string {
	return filepath.Join(home, ".gemini", "antigravity-cli", "crashes")
}

type agyCrashFile struct {
	name    string
	path    string
	size    int64
	modTime time.Time
}

func agyListNonEmptyCrashLogs(privateHome string) []agyCrashFile {
	if strings.TrimSpace(privateHome) == "" {
		return nil
	}
	dir := agyCrashLogDir(privateHome)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []agyCrashFile
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		out = append(out, agyCrashFile{
			name:    entry.Name(),
			path:    path,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].modTime.Equal(out[j].modTime) {
			return out[i].modTime.After(out[j].modTime)
		}
		return out[i].name > out[j].name
	})
	return out
}

// agyFormatCrashSummary extracts a single sanitized line (headline + top Go
// frame when present, capped to 200 runes) from a Go runtime crash log so
// server logs can diagnose exit status 2 without dumping stack traces or secrets.
func agyFormatCrashSummary(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	headline := ""
	fallback := ""
	frame := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if fallback == "" {
			fallback = trimmed
		}
		if headline == "" && (strings.HasPrefix(trimmed, "panic:") ||
			strings.HasPrefix(trimmed, "fatal error:") ||
			strings.HasPrefix(trimmed, "runtime:") ||
			strings.HasPrefix(trimmed, "SIG")) {
			headline = trimmed
			continue
		}
		if frame == "" && (strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ")) {
			if m := agyCrashGoFrameRe.FindStringSubmatch(trimmed); len(m) == 2 {
				frame = m[1]
			}
		}
		if headline != "" && frame != "" {
			break
		}
	}
	if headline == "" {
		headline = fallback
	}
	if headline == "" {
		return ""
	}
	if frame != "" && !strings.Contains(headline, frame) {
		headline += " (" + frame + ")"
	}
	headline = agyCrashAssignmentRe.ReplaceAllString(headline, "[omitted]")
	headline = agyCrashBase64Re.ReplaceAllString(headline, "[omitted]")
	runes := []rune(strings.ToValidUTF8(headline, ""))
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}

func agyReadCrashSummaryFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, agyCrashSummaryReadMax))
	if err != nil {
		return ""
	}
	return agyFormatCrashSummary(string(buf))
}

// agyCrashSummary returns the sanitized headline from the newest non-empty
// crash log in privateHome, or "" when no crash occurred.
func agyCrashSummary(privateHome string) string {
	files := agyListNonEmptyCrashLogs(privateHome)
	if len(files) == 0 {
		return ""
	}
	return agyReadCrashSummaryFile(files[0].path)
}

// agyPreserveCrashLogs copies any non-empty crash logs out of an ephemeral
// private agy home into destHome/.gemini/antigravity-cli/crashes before the
// temp home is deleted, and logs one sanitized [AGY_CRASH] line per dump.
// Normal runs leave a 0-byte crash_*.log and return 0 with no disk writes or logs.
func agyPreserveCrashLogs(privateHome, destHome string) int {
	files := agyListNonEmptyCrashLogs(privateHome)
	if len(files) == 0 {
		return 0
	}
	canCopy := strings.TrimSpace(destHome) != "" && filepath.Clean(destHome) != filepath.Clean(privateHome)
	destDir := ""
	if canCopy {
		destDir = agyCrashLogDir(destHome)
		if err := os.MkdirAll(destDir, 0o700); err != nil {
			for _, f := range files {
				log.Printf("[AGY_CRASH] event=preserve_failed source=%s bytes=%d summary=%q err=%v", f.path, f.size, agyReadCrashSummaryFile(f.path), err)
			}
			return 0
		}
	}
	preserved := 0
	for _, f := range files {
		summary := agyReadCrashSummaryFile(f.path)
		if !canCopy {
			log.Printf("[AGY_CRASH] event=detected source=%s bytes=%d summary=%q reason=no_dest_home", f.path, f.size, summary)
			continue
		}
		dst := filepath.Join(destDir, f.name)
		written, truncated, err := agyCopyCrashFile(f.path, dst)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			log.Printf("[AGY_CRASH] event=preserve_failed source=%s bytes=%d summary=%q err=%v", f.path, f.size, summary, err)
			continue
		}
		preserved++
		log.Printf("[AGY_CRASH] event=preserved file=%s bytes=%d truncated=%t summary=%q", dst, written, truncated, summary)
	}
	return preserved
}

func agyCopyCrashFile(src, dst string) (int64, bool, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, false, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, false, err
	}
	written, copyErr := io.Copy(out, io.LimitReader(in, agyCrashMaxCopyBytes+1))
	truncated := false
	if written > agyCrashMaxCopyBytes {
		truncated = true
		if err := out.Truncate(agyCrashMaxCopyBytes); err == nil {
			written = agyCrashMaxCopyBytes
		}
	}
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return 0, false, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return 0, false, closeErr
	}
	return written, truncated, nil
}
