package acpcli

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type promotedGeneratedImage struct {
	sourcePath      string
	sourceCanonical string
	savedAbsPath    string
	workspacePath   string
	sizeBytes       int64
}

// generatedImagePromoter watches an ACP agent's ephemeral brain/artifact folder
// for images created natively during a turn (e.g. agy's image-generator
// subagent), copies them into the turn's durable workspace folder, rewrites
// temp paths in the reply, and appends inline Markdown when the reply doesn't
// already embed the image.
type generatedImagePromoter struct {
	active        bool
	provider      string
	owner         string
	sessionID     string
	root          string
	canonicalRoot string
	sessionDir    string
	target        llmtypes.CodingAgentGeneratedImagesTarget
	baseline      map[string]bool
	seen          map[string]bool
	promoted      []promotedGeneratedImage
	pending       string
}

func newGeneratedImagePromoter(ctx context.Context, provider, owner, sessionID, root string, fullTools bool) *generatedImagePromoter {
	root = strings.TrimSpace(root)
	if !fullTools || root == "" || strings.TrimSpace(sessionID) == "" {
		return &generatedImagePromoter{}
	}
	target, ok := llmtypes.CodingAgentGeneratedImagesTargetFromContext(ctx)
	if !ok {
		return &generatedImagePromoter{}
	}
	cleanRoot := filepath.Clean(root)
	canonRoot := canonicalImagePath(cleanRoot)
	sessionDir := filepath.Join(cleanRoot, sessionID)

	p := &generatedImagePromoter{
		active:        true,
		provider:      provider,
		owner:         owner,
		sessionID:     sessionID,
		root:          cleanRoot,
		canonicalRoot: canonRoot,
		sessionDir:    sessionDir,
		target:        target,
		baseline:      map[string]bool{},
		seen:          map[string]bool{},
	}
	// Snapshot images already present from earlier turns so they are never re-promoted.
	for _, src := range listDirectImageFiles(sessionDir) {
		p.baseline[canonicalImagePath(src)] = true
	}
	return p
}

func (p *generatedImagePromoter) sync(extraText string) {
	if !p.active {
		return
	}
	var candidates []string
	candidates = append(candidates, listDirectImageFiles(p.sessionDir)...)
	if extraText != "" {
		candidates = append(candidates, p.findRootImagePathsInText(extraText)...)
	}
	for _, src := range candidates {
		canon := canonicalImagePath(src)
		if p.baseline[canon] || p.seen[canon] {
			continue
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() || info.Size() == 0 {
			continue
		}
		savedAbs, workspacePath, err := llmtypes.PersistCodingAgentGeneratedImage(p.target, src)
		if err != nil {
			log.Printf("[NATIVE_IMAGE_GEN] provider=%s session=%s native_session=%s source=%q action=persist_failed reason=%q",
				p.provider, p.owner, p.sessionID, src, err.Error())
			continue
		}
		p.seen[canon] = true
		p.promoted = append(p.promoted, promotedGeneratedImage{
			sourcePath:      filepath.Clean(src),
			sourceCanonical: canon,
			savedAbsPath:    savedAbs,
			workspacePath:   workspacePath,
			sizeBytes:       info.Size(),
		})
	}
}

func (p *generatedImagePromoter) filterStreamChunk(chunk string) string {
	if !p.active || chunk == "" {
		return chunk
	}
	combined := p.pending + chunk
	p.pending = ""

	if idx := p.findHoldStart(combined); idx >= 0 {
		head := combined[:idx]
		tail := combined[idx:]
		if len(tail) < 512 {
			p.pending = tail
			if head == "" {
				return ""
			}
			p.sync(head)
			return p.rewriteText(head)
		}
	}
	p.sync(combined)
	return p.rewriteText(combined)
}

func (p *generatedImagePromoter) flushStream() string {
	if !p.active || p.pending == "" {
		return ""
	}
	out := p.pending
	p.pending = ""
	p.sync(out)
	return p.rewriteText(out)
}

func (p *generatedImagePromoter) finalize(answer string, emit func(string)) string {
	if !p.active {
		return answer
	}
	if leftover := p.flushStream(); leftover != "" {
		answer += leftover
		if emit != nil {
			emit(leftover)
		}
	}
	p.sync(answer)
	if len(p.promoted) == 0 {
		return answer
	}
	answer = p.rewriteText(answer)
	var appended strings.Builder
	for _, img := range p.promoted {
		alreadyInline := hasMarkdownImageReference(answer, img.workspacePath, filepath.Base(img.savedAbsPath))
		if !alreadyInline {
			appended.WriteString("\n\n![Generated image](")
			appended.WriteString(img.workspacePath)
			appended.WriteString(")")
		}
		log.Printf("[NATIVE_IMAGE_GEN] provider=%s session=%s native_session=%s source=%q saved=%q workspace_path=%q bytes=%d appended_markdown=%t",
			p.provider, p.owner, p.sessionID, img.sourcePath, img.savedAbsPath, img.workspacePath, img.sizeBytes, !alreadyInline)
	}
	if extra := appended.String(); extra != "" {
		answer += extra
		if emit != nil {
			emit(extra)
		}
	}
	return answer
}

func (p *generatedImagePromoter) rewriteText(s string) string {
	if len(p.promoted) == 0 || s == "" {
		return s
	}
	for _, img := range p.promoted {
		variants := []string{img.sourcePath}
		if img.sourceCanonical != "" && img.sourceCanonical != img.sourcePath {
			variants = append(variants, img.sourceCanonical)
		}
		for _, src := range variants {
			if src == "" {
				continue
			}
			// Markdown image with file:// URI -> workspace path so MarkdownRenderer displays it inline.
			imgFileRe := regexp.MustCompile(`(!\[[^\]]*\]\()file://` + regexp.QuoteMeta(src) + `(\))`)
			s = imgFileRe.ReplaceAllString(s, "${1}"+img.workspacePath+"${2}")
			// Regular link with file:// URI -> durable local file path.
			s = strings.ReplaceAll(s, "file://"+src, "file://"+img.savedAbsPath)
			// Bare temp path (including inside ![...](src)) -> workspace path.
			s = strings.ReplaceAll(s, src, img.workspacePath)
		}
	}
	return s
}

// findHoldStart returns the byte index in s where a potentially incomplete
// reference to p.root (or file:// + p.root) starts near the end of s, or -1 if
// the whole string can be flushed immediately.
func (p *generatedImagePromoter) findHoldStart(s string) int {
	prefixes := p.watchPrefixes()
	// Case 1: a complete root prefix appears in s and runs to the end without a terminator.
	for _, pref := range prefixes {
		if idx := strings.LastIndex(s, pref); idx >= 0 {
			rest := s[idx+len(pref):]
			if !strings.ContainsAny(rest, " \t\r\n)]\"'<>`") {
				return expandMarkdownImageStart(s, idx)
			}
		}
	}
	// Case 2: the tail of s is a partial prefix of one of our watch prefixes.
	best := -1
	for _, pref := range prefixes {
		maxLen := len(pref) - 1
		if maxLen > len(s) {
			maxLen = len(s)
		}
		for n := maxLen; n >= 1; n-- {
			if strings.HasSuffix(s, pref[:n]) {
				idx := len(s) - n
				if best == -1 || idx < best {
					best = idx
				}
				break
			}
		}
	}
	if best >= 0 {
		return expandMarkdownImageStart(s, best)
	}
	return best
}

// expandMarkdownImageStart pulls holdStart back to include a preceding
// `![alt](` when a temp path begins inside a Markdown image tag, so live
// streaming sees the full `![alt](file://...)` token when rewriting it.
func expandMarkdownImageStart(s string, idx int) int {
	if idx <= 0 || s[idx-1] != '(' {
		return idx
	}
	open := strings.LastIndex(s[:idx], "![")
	if open < 0 || strings.ContainsAny(s[open:idx], "\r\n)") {
		return idx
	}
	if idx-open < 160 {
		return open
	}
	return idx
}

func (p *generatedImagePromoter) watchPrefixes() []string {
	out := []string{p.root, "file://" + p.root}
	if p.canonicalRoot != "" && p.canonicalRoot != p.root {
		out = append(out, p.canonicalRoot, "file://"+p.canonicalRoot)
	}
	return out
}

var acpImagePathRe = regexp.MustCompile(`(?i)(?:file://)?(/[^\s"'` + "`" + `<>()\[\]]+\.(?:png|jpe?g|webp|gif))`)

func (p *generatedImagePromoter) findRootImagePathsInText(text string) []string {
	matches := acpImagePathRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	var out []string
	for _, m := range matches {
		candidate := filepath.Clean(m[1])
		canon := canonicalImagePath(candidate)
		if !isPathWithinDir(candidate, p.root) && !isPathWithinDir(canon, p.canonicalRoot) {
			continue
		}
		// Never treat user-uploaded images as generated outputs.
		if strings.Contains(filepath.ToSlash(candidate), "/.user_uploaded/") {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

func isPathWithinDir(filePath, dir string) bool {
	if filePath == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, filePath)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func listDirectImageFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type item struct {
		path    string
		modTime int64
	}
	var items []item
	for _, entry := range entries {
		if entry.IsDir() || !hasGeneratedImageExt(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		items = append(items, item{
			path:    filepath.Join(dir, entry.Name()),
			modTime: info.ModTime().UnixNano(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].modTime != items[j].modTime {
			return items[i].modTime < items[j].modTime
		}
		return items[i].path < items[j].path
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.path
	}
	return out
}

func hasGeneratedImageExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func canonicalImagePath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

var markdownImageRefRe = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)

func hasMarkdownImageReference(text, workspacePath, baseName string) bool {
	for _, m := range markdownImageRefRe.FindAllStringSubmatch(text, -1) {
		target := strings.Trim(strings.TrimSpace(m[1]), "<>\"'")
		if target == "" {
			continue
		}
		if target == workspacePath || strings.HasSuffix(target, "/"+baseName) || target == baseName {
			return true
		}
	}
	return false
}
