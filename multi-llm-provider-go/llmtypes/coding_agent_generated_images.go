package llmtypes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// CodingAgentGeneratedImagesTarget tells a coding-agent adapter where to
// persist images created natively by the CLI (e.g. Antigravity's
// image-generator subagent or Codex's native image_gen tool) so they survive
// temp/private-home cleanup and render inline in AgentWorks chat.
type CodingAgentGeneratedImagesTarget struct {
	// Dir is the absolute filesystem directory where generated images are saved
	// (e.g. "<projectFiles>/outputs/generated-images").
	Dir string
	// WorkspacePrefix is the workspace-relative prefix that resolves Dir in
	// AgentWorks Markdown and asset serving (e.g.
	// "Crew/<id>/_files/outputs/generated-images" or "Chats/generated-images").
	// When empty, callers fall back to "outputs/generated-images".
	WorkspacePrefix string
}

type codingAgentGeneratedImagesTargetKey struct{}

// WithCodingAgentGeneratedImagesTarget attaches the durable destination for
// images generated natively during this turn.
func WithCodingAgentGeneratedImagesTarget(ctx context.Context, target CodingAgentGeneratedImagesTarget) context.Context {
	target.Dir = strings.TrimSpace(target.Dir)
	target.WorkspacePrefix = strings.Trim(strings.TrimSpace(target.WorkspacePrefix), "/")
	if target.Dir == "" {
		return ctx
	}
	return context.WithValue(ctx, codingAgentGeneratedImagesTargetKey{}, target)
}

// CodingAgentGeneratedImagesTargetFromContext returns the turn's durable
// generated-images target, if set.
func CodingAgentGeneratedImagesTargetFromContext(ctx context.Context) (CodingAgentGeneratedImagesTarget, bool) {
	if ctx == nil {
		return CodingAgentGeneratedImagesTarget{}, false
	}
	target, ok := ctx.Value(codingAgentGeneratedImagesTargetKey{}).(CodingAgentGeneratedImagesTarget)
	if !ok || strings.TrimSpace(target.Dir) == "" {
		return CodingAgentGeneratedImagesTarget{}, false
	}
	return target, true
}

// PersistCodingAgentGeneratedImage copies a CLI-generated image file from
// sourcePath into target.Dir and returns the saved absolute path and its
// workspace-relative path for inline Markdown rendering.
func PersistCodingAgentGeneratedImage(target CodingAgentGeneratedImagesTarget, sourcePath string) (savedAbsPath, workspacePath string, err error) {
	sourcePath = strings.TrimSpace(sourcePath)
	if sourcePath == "" {
		return "", "", fmt.Errorf("source image path is empty")
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		return "", "", fmt.Errorf("stat generated image %q: %w", sourcePath, err)
	}
	if info.IsDir() || info.Size() == 0 {
		return "", "", fmt.Errorf("generated image %q is not a non-empty file", sourcePath)
	}
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return "", "", fmt.Errorf("read generated image %q: %w", sourcePath, err)
	}
	return PersistCodingAgentGeneratedImageBytes(target, filepath.Base(sourcePath), data, "")
}

// PersistCodingAgentGeneratedImageBytes writes generated image bytes atomically
// into target.Dir and returns the saved absolute path and workspace-relative
// path. Identical existing files are reused; colliding names with different
// content get a numeric suffix (-2, -3, ...).
func PersistCodingAgentGeneratedImageBytes(target CodingAgentGeneratedImagesTarget, suggestedName string, data []byte, mimeType string) (savedAbsPath, workspacePath string, err error) {
	dir := strings.TrimSpace(target.Dir)
	if dir == "" {
		return "", "", fmt.Errorf("generated images target directory is empty")
	}
	if len(data) == 0 {
		return "", "", fmt.Errorf("generated image data is empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("create generated images directory %q: %w", dir, err)
	}

	name := sanitizeGeneratedImageFilename(suggestedName, data, mimeType)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	sum := sha256.Sum256(data)

	finalName := name
	finalPath := filepath.Join(dir, finalName)
	for attempt := 1; attempt <= 999; attempt++ {
		if attempt > 1 {
			finalName = fmt.Sprintf("%s-%d%s", stem, attempt, ext)
			finalPath = filepath.Join(dir, finalName)
		}
		existing, statErr := os.Stat(finalPath)
		if os.IsNotExist(statErr) {
			break
		}
		if statErr != nil || existing.IsDir() {
			continue
		}
		if existing.Size() == int64(len(data)) {
			if existingSum, ok := fileSHA256(finalPath); ok && bytes.Equal(existingSum[:], sum[:]) {
				return finalPath, generatedImageWorkspacePath(target.WorkspacePrefix, finalName), nil
			}
		}
	}

	tmp, err := os.CreateTemp(dir, ".gen-img-*")
	if err != nil {
		return "", "", fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", "", fmt.Errorf("write generated image: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return "", "", fmt.Errorf("chmod generated image: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", "", fmt.Errorf("close generated image: %w", err)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", "", fmt.Errorf("rename generated image into %q: %w", finalPath, err)
	}
	cleanupTmp = false
	return finalPath, generatedImageWorkspacePath(target.WorkspacePrefix, finalName), nil
}

func generatedImageWorkspacePath(prefix, filename string) string {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		prefix = "outputs/generated-images"
	}
	return path.Join(prefix, filename)
}

func fileSHA256(filePath string) ([sha256.Size]byte, bool) {
	var zero [sha256.Size]byte
	f, err := os.Open(filePath)
	if err != nil {
		return zero, false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return zero, false
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum, true
}

func sanitizeGeneratedImageFilename(suggested string, data []byte, mimeType string) string {
	base := filepath.Base(strings.TrimSpace(suggested))
	if base == "" || base == "." || base == "/" || base == string(filepath.Separator) {
		base = "generated-image"
	}
	ext := strings.ToLower(filepath.Ext(base))
	stem := strings.TrimSuffix(base, filepath.Ext(base))

	var b strings.Builder
	for _, r := range stem {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('-')
		}
	}
	cleanStem := strings.Trim(b.String(), ".-_")
	if cleanStem == "" {
		cleanStem = "generated-image"
	}
	if len(cleanStem) > 80 {
		cleanStem = cleanStem[:80]
	}
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
	default:
		ext = generatedImageExtForMIME(mimeType, data)
	}
	return cleanStem + ext
}

func generatedImageExtForMIME(mimeType string, data []byte) string {
	m := strings.ToLower(strings.TrimSpace(mimeType))
	if m == "" && len(data) > 0 {
		m = strings.ToLower(http.DetectContentType(data))
	}
	switch {
	case strings.HasPrefix(m, "image/jpeg"):
		return ".jpg"
	case strings.HasPrefix(m, "image/webp"):
		return ".webp"
	case strings.HasPrefix(m, "image/gif"):
		return ".gif"
	default:
		return ".png"
	}
}
