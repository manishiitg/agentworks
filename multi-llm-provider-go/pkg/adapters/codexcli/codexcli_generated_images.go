package codexcli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type codexImageGenerationPayload struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	RevisedPrompt string `json:"revisedPrompt"`
	SavedPath     string `json:"savedPath"`
	Result        string `json:"result"`
	GenerationID  string `json:"generationId"`
	FileID        string `json:"fileId"`
}

type codexPromotedImage struct {
	itemID          string
	sourcePath      string
	sourceCanonical string
	savedAbsPath    string
	workspacePath   string
	sizeBytes       int64
	finalized       bool
}

// codexGeneratedImagePromoter persists images produced by Codex's native
// imageGeneration items into the turn's CodingAgentGeneratedImagesTarget,
// rewrites temporary $CODEX_HOME/generated_images paths in streamed and final
// replies, and appends inline Markdown when the reply does not already embed
// the image.
type codexGeneratedImagePromoter struct {
	hasTarget  bool
	owner      string
	threadID   string
	turnID     string
	target     llmtypes.CodingAgentGeneratedImagesTarget
	seenItems  map[string]bool
	promoted   []*codexPromotedImage
	pendingBy  map[string]string
}

func newCodexGeneratedImagePromoter(ctx context.Context, owner, threadID, turnID string) *codexGeneratedImagePromoter {
	target, ok := llmtypes.CodingAgentGeneratedImagesTargetFromContext(ctx)
	return &codexGeneratedImagePromoter{
		hasTarget: ok,
		owner:     owner,
		threadID:  threadID,
		turnID:    turnID,
		target:    target,
		seenItems: map[string]bool{},
		pendingBy: map[string]string{},
	}
}

func (p *codexGeneratedImagePromoter) resetForNextTurn(nextTurnID string) {
	if p == nil {
		return
	}
	p.turnID = nextTurnID
	p.pendingBy = map[string]string{}
}

func (p *codexGeneratedImagePromoter) handleCompletedItem(raw json.RawMessage) (*codexPromotedImage, bool) {
	if p == nil {
		return nil, false
	}
	var item codexImageGenerationPayload
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, false
	}
	if item.ID != "" && p.seenItems[item.ID] {
		for _, existing := range p.promoted {
			if existing.itemID == item.ID {
				return existing, true
			}
		}
		return nil, false
	}
	if !p.hasTarget {
		log.Printf("[NATIVE_IMAGE_GEN] provider=codex-cli session=%s native_session=%s turn=%s item=%s status=%q action=skipped reason=no_target",
			p.owner, p.threadID, p.turnID, item.ID, item.Status)
		return nil, false
	}

	savedPath := strings.TrimSpace(item.SavedPath)
	resultB64 := strings.TrimSpace(item.Result)
	if savedPath == "" && resultB64 == "" {
		log.Printf("[NATIVE_IMAGE_GEN] provider=codex-cli session=%s native_session=%s turn=%s item=%s status=%q action=skipped reason=empty_output",
			p.owner, p.threadID, p.turnID, item.ID, item.Status)
		return nil, false
	}

	var (
		savedAbs      string
		workspacePath string
		sizeBytes     int64
		persistErr    error
	)

	if savedPath != "" {
		savedAbs, workspacePath, persistErr = llmtypes.PersistCodingAgentGeneratedImage(p.target, savedPath)
		if persistErr == nil {
			if info, err := os.Stat(savedAbs); err == nil {
				sizeBytes = info.Size()
			}
		}
	}

	if (savedPath == "" || persistErr != nil) && resultB64 != "" {
		data, mimeType, decErr := decodeCodexImageBase64(resultB64)
		if decErr != nil {
			if persistErr == nil {
				persistErr = decErr
			}
		} else {
			suggested := strings.TrimSpace(filepath.Base(savedPath))
			if suggested == "" || suggested == "." || suggested == "/" {
				suggested = strings.TrimSpace(item.GenerationID)
			}
			if suggested == "" {
				suggested = strings.TrimSpace(item.ID)
			}
			if suggested == "" {
				suggested = "generated-image"
			}
			savedAbs, workspacePath, persistErr = llmtypes.PersistCodingAgentGeneratedImageBytes(p.target, suggested, data, mimeType)
			if persistErr == nil {
				sizeBytes = int64(len(data))
			}
		}
	}

	if persistErr != nil {
		log.Printf("[NATIVE_IMAGE_GEN] provider=codex-cli session=%s native_session=%s turn=%s item=%s source=%q action=persist_failed reason=%q",
			p.owner, p.threadID, p.turnID, item.ID, savedPath, persistErr.Error())
		return nil, false
	}

	cleanSrc := ""
	canonSrc := ""
	if savedPath != "" {
		cleanSrc = filepath.Clean(savedPath)
		canonSrc = codexCanonicalImagePath(cleanSrc)
	}
	img := &codexPromotedImage{
		itemID:          item.ID,
		sourcePath:      cleanSrc,
		sourceCanonical: canonSrc,
		savedAbsPath:    savedAbs,
		workspacePath:   workspacePath,
		sizeBytes:       sizeBytes,
	}
	if item.ID != "" {
		p.seenItems[item.ID] = true
	}
	p.promoted = append(p.promoted, img)
	return img, true
}

func (p *codexGeneratedImagePromoter) filterStreamChunk(itemID, chunk string) string {
	if p == nil || chunk == "" || len(p.promoted) == 0 {
		return chunk
	}
	prefixes := p.watchPrefixes()
	if len(prefixes) == 0 {
		return chunk
	}
	combined := p.pendingBy[itemID] + chunk
	delete(p.pendingBy, itemID)

	if idx := codexFindHoldStart(combined, prefixes); idx >= 0 {
		head := combined[:idx]
		tail := combined[idx:]
		if len(tail) < 512 {
			p.pendingBy[itemID] = tail
			if head == "" {
				return ""
			}
			return p.rewriteText(head)
		}
	}
	return p.rewriteText(combined)
}

func (p *codexGeneratedImagePromoter) flushStream(itemID string) string {
	if p == nil {
		return ""
	}
	pending := p.pendingBy[itemID]
	if pending == "" {
		return ""
	}
	delete(p.pendingBy, itemID)
	return p.rewriteText(pending)
}

func (p *codexGeneratedImagePromoter) rewriteText(s string) string {
	if p == nil || len(p.promoted) == 0 || s == "" {
		return s
	}
	for _, img := range p.promoted {
		variants := codexSourcePathVariants(img)
		for _, src := range variants {
			imgFileRe := regexp.MustCompile(`(!\[[^\]]*\]\()file://` + regexp.QuoteMeta(src) + `(\))`)
			s = imgFileRe.ReplaceAllString(s, "${1}"+img.workspacePath+"${2}")
			s = strings.ReplaceAll(s, "file://"+src, "file://"+img.savedAbsPath)
			s = strings.ReplaceAll(s, src, img.workspacePath)
		}
	}
	return s
}

func (p *codexGeneratedImagePromoter) finalizeTurn(answer, carried string, emit func(string)) string {
	if p == nil || len(p.promoted) == 0 {
		return answer
	}
	answer = p.rewriteText(answer)
	combinedForCheck := answer
	if carried != "" {
		combinedForCheck = carried + "\n\n" + answer
	}
	var appended strings.Builder
	for _, img := range p.promoted {
		if img.finalized {
			continue
		}
		img.finalized = true
		alreadyInline := codexHasMarkdownImageReference(combinedForCheck, img.workspacePath, filepath.Base(img.savedAbsPath))
		if !alreadyInline {
			if answer != "" || appended.Len() > 0 {
				appended.WriteString("\n\n")
			}
			appended.WriteString("![Generated image](")
			appended.WriteString(img.workspacePath)
			appended.WriteString(")")
		}
		log.Printf("[NATIVE_IMAGE_GEN] provider=codex-cli session=%s native_session=%s turn=%s item=%s source=%q saved=%q workspace_path=%q bytes=%d appended_markdown=%t",
			p.owner, p.threadID, p.turnID, img.itemID, img.sourcePath, img.savedAbsPath, img.workspacePath, img.sizeBytes, !alreadyInline)
	}
	if extra := appended.String(); extra != "" {
		answer += extra
		if emit != nil {
			emit(extra)
		}
	}
	return answer
}

func (p *codexGeneratedImagePromoter) watchPrefixes() []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, img := range p.promoted {
		for _, src := range codexSourcePathVariants(img) {
			add(src)
			add("file://" + src)
			if dir := filepath.Dir(src); dir != "" && dir != "." && dir != "/" {
				add(dir)
				add("file://" + dir)
			}
		}
	}
	return out
}

func codexSourcePathVariants(img *codexPromotedImage) []string {
	if img == nil || img.sourcePath == "" {
		return nil
	}
	out := []string{img.sourcePath}
	if img.sourceCanonical != "" && img.sourceCanonical != img.sourcePath {
		out = append(out, img.sourceCanonical)
	}
	return out
}

func codexFindHoldStart(s string, prefixes []string) int {
	for _, pref := range prefixes {
		if idx := strings.LastIndex(s, pref); idx >= 0 {
			rest := s[idx+len(pref):]
			if !strings.ContainsAny(rest, " \t\r\n)]\"'<>`") {
				return codexExpandMarkdownImageStart(s, idx)
			}
		}
	}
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
		return codexExpandMarkdownImageStart(s, best)
	}
	return best
}

func codexExpandMarkdownImageStart(s string, idx int) int {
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

func codexCanonicalImagePath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

var codexMarkdownImageRefRe = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)

func codexHasMarkdownImageReference(text, workspacePath, baseName string) bool {
	for _, m := range codexMarkdownImageRefRe.FindAllStringSubmatch(text, -1) {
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

func decodeCodexImageBase64(raw string) ([]byte, string, error) {
	s := strings.TrimSpace(raw)
	mimeType := ""
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		comma := strings.IndexByte(s, ',')
		if comma < 0 {
			return nil, "", fmt.Errorf("malformed data URI")
		}
		header := s[5:comma]
		if semi := strings.IndexByte(header, ';'); semi >= 0 {
			mimeType = strings.TrimSpace(header[:semi])
		} else {
			mimeType = strings.TrimSpace(header)
		}
		s = strings.TrimSpace(s[comma+1:])
	}
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	if data, err := base64.StdEncoding.DecodeString(s); err == nil && len(data) > 0 {
		return data, mimeType, nil
	}
	if data, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(data) > 0 {
		return data, mimeType, nil
	}
	return nil, "", fmt.Errorf("decode base64 image result failed")
}
