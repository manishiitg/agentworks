package agycli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/interfaces"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// AgyCLIImageAdapter implements llmtypes.ImageGenerationModel by driving
// Antigravity CLI's built-in image-generator subagent (Nano Banana 3), then
// reading the generated image bytes back into the standard
// ImageGenerationResponse shape.
type AgyCLIImageAdapter struct {
	apiKey         string
	modelID        string
	logger         interfaces.Logger
	binaryPath     string
	execCommand    func(ctx context.Context, name string, args ...string) *exec.Cmd
	isolatedHomeFn func(workDir string) (string, func(), error)
}

// NewAgyCLIImageAdapter creates a new Antigravity CLI image generation adapter.
func NewAgyCLIImageAdapter(apiKey, modelID string, logger interfaces.Logger) *AgyCLIImageAdapter {
	if strings.TrimSpace(modelID) == "" {
		modelID = "agy-cli"
	}
	return &AgyCLIImageAdapter{
		apiKey:  strings.TrimSpace(apiKey),
		modelID: strings.TrimSpace(modelID),
		logger:  logger,
	}
}

func (a *AgyCLIImageAdapter) resolveBinary() (string, error) {
	if strings.TrimSpace(a.binaryPath) != "" {
		return a.binaryPath, nil
	}
	path, err := exec.LookPath("agy")
	if err != nil {
		return "", fmt.Errorf("agy cli not found in PATH: %w", err)
	}
	return path, nil
}

func (a *AgyCLIImageAdapter) newCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	if a.execCommand != nil {
		return a.execCommand(ctx, name, args...)
	}
	return exec.CommandContext(ctx, name, args...)
}

func (a *AgyCLIImageAdapter) prepareIsolatedHome(workDir string) (string, func(), error) {
	if a.isolatedHomeFn != nil {
		return a.isolatedHomeFn(workDir)
	}
	return agyIsolatedHomeForCall(nil, workDir, nil)
}

// GenerateImages implements llmtypes.ImageGenerationModel.
func (a *AgyCLIImageAdapter) GenerateImages(ctx context.Context, prompt string, options ...llmtypes.ImageGenerationOption) (*llmtypes.ImageGenerationResponse, error) {
	started := time.Now()
	bin, err := a.resolveBinary()
	if err != nil {
		return nil, err
	}

	opts := &llmtypes.ImageGenerationOptions{
		NumberOfImages: 1,
		AspectRatio:    "1:1",
		Resolution:     "1K",
	}
	for _, opt := range options {
		opt(opts)
	}

	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	if opts.NumberOfImages <= 0 {
		opts.NumberOfImages = 1
	}
	if strings.TrimSpace(opts.InputImageURL) != "" {
		return nil, fmt.Errorf("agy cli image generation does not support input_image_url; pass image bytes with WithInputImage instead")
	}

	workDir, err := os.MkdirTemp("", "agy-image-work-*")
	if err != nil {
		return nil, fmt.Errorf("create agy image temp dir: %w", err)
	}
	defer os.RemoveAll(workDir)

	var inputImagePath string
	if len(opts.InputImage) > 0 {
		inputImagePath = filepath.Join(workDir, "input"+agyExtensionForImageMIMEType(opts.InputImageMIMEType))
		if err := os.WriteFile(inputImagePath, opts.InputImage, 0o600); err != nil {
			return nil, fmt.Errorf("write agy input image: %w", err)
		}
	}

	privateHome, releaseHome, err := a.prepareIsolatedHome(workDir)
	if err != nil {
		return nil, fmt.Errorf("prepare agy image private home: %w", err)
	}
	defer releaseHome()

	if err := agyInstallImageOnlyHook(privateHome, workDir); err != nil {
		return nil, fmt.Errorf("install agy image-only tool hook: %w", err)
	}

	result := &llmtypes.ImageGenerationResponse{
		Images: make([]llmtypes.GeneratedImage, 0, opts.NumberOfImages),
	}
	consumed := map[string]bool{}
	if inputImagePath != "" {
		consumed[agyCanonicalPath(inputImagePath)] = true
	}

	for i := 0; i < opts.NumberOfImages; i++ {
		parsed, err := a.runSingleImageCommand(ctx, bin, workDir, privateHome, prompt, inputImagePath, opts, i)
		if err != nil {
			log.Printf("[AGY IMAGE] event=failed provider=agy-cli model=%s edit=%t index=%d duration_ms=%d reason=%q",
				a.modelID, inputImagePath != "", i+1, time.Since(started).Milliseconds(), err.Error())
			return nil, err
		}

		resolvedPath, err := agyResolveGeneratedImagePath(parsed.response, privateHome, parsed.conversationID, workDir, consumed)
		if err != nil {
			log.Printf("[AGY IMAGE] event=failed provider=agy-cli model=%s edit=%t index=%d conversation=%s duration_ms=%d reason=%q",
				a.modelID, inputImagePath != "", i+1, parsed.conversationID, time.Since(started).Milliseconds(), err.Error())
			return nil, err
		}
		consumed[agyCanonicalPath(resolvedPath)] = true

		data, err := os.ReadFile(resolvedPath)
		if err != nil {
			return nil, fmt.Errorf("read generated agy image %q: %w", resolvedPath, err)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("generated agy image %q is empty", resolvedPath)
		}

		result.Images = append(result.Images, llmtypes.GeneratedImage{
			Data:     data,
			MimeType: agyMIMETypeForImageFile(resolvedPath, data),
		})
	}

	log.Printf("[AGY IMAGE] event=generated provider=agy-cli model=%s edit=%t count=%d duration_ms=%d",
		a.modelID, inputImagePath != "", len(result.Images), time.Since(started).Milliseconds())
	return result, nil
}

func (a *AgyCLIImageAdapter) runSingleImageCommand(
	ctx context.Context,
	bin, workDir, privateHome, prompt, inputImagePath string,
	opts *llmtypes.ImageGenerationOptions,
	index int,
) (*agyParsedExec, error) {
	modelArg := ""
	if m := strings.TrimSpace(a.modelID); m != "" && !strings.EqualFold(m, "agy-cli") {
		modelArg = m
	}

	args := agyBuildExecArgv(modelArg, "", "")
	args = append(args, "--disable-slash-commands", "--dangerously-skip-permissions")

	imagePrompt := buildAgyImagePrompt(prompt, inputImagePath, opts, index)
	stdinPayload, err := agyStreamInput(imagePrompt)
	if err != nil {
		return nil, err
	}

	cmd := a.newCommand(ctx, bin, args...)
	cmd.Dir = workDir
	cmd.Stdin = bytes.NewReader(stdinPayload)

	env := agyPinHome(agyNoAutoUpdate(append(os.Environ(), "HOME="+privateHome, "NO_OPEN_BROWSER=1")), privateHome)
	if a.apiKey != "" {
		filtered := make([]string, 0, len(env)+1)
		for _, entry := range env {
			if strings.HasPrefix(entry, "GEMINI_API_KEY=") || strings.HasPrefix(entry, "GOOGLE_API_KEY=") {
				continue
			}
			filtered = append(filtered, entry)
		}
		env = append(filtered, "GEMINI_API_KEY="+a.apiKey)
	}
	cmd.Env = env

	var stdoutBuf bytes.Buffer
	var stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	if a.logger != nil {
		a.logger.Infof("[AGY IMAGE] Running agy image generation model=%s edit=%t variant=%d/%d", a.modelID, inputImagePath != "", index+1, opts.NumberOfImages)
	}

	runErr := cmd.Run()
	parsed, parseErr := agyParseStreamExec(stdoutBuf.Bytes())
	if parseErr == nil && parsed != nil {
		if runErr == nil {
			return parsed, nil
		}
		return parsed, nil
	}
	if runErr != nil {
		if quotaErr := agyQuotaFailureError(a.modelID, stdoutBuf.String(), stderrBuf.String()); quotaErr != nil {
			return nil, quotaErr
		}
		stderrOutput := strings.TrimSpace(stderrBuf.String())
		if stderrOutput != "" {
			return nil, fmt.Errorf("agy cli image generation failed: %s", agyOutputTail(stderrOutput))
		}
		if parseErr != nil {
			return nil, fmt.Errorf("agy cli image generation failed: %v (%w)", runErr, parseErr)
		}
		return nil, fmt.Errorf("agy cli image generation failed: %w", runErr)
	}
	return nil, parseErr
}

func buildAgyImagePrompt(prompt, inputImagePath string, opts *llmtypes.ImageGenerationOptions, index int) string {
	var sb strings.Builder
	if inputImagePath != "" {
		sb.WriteString("Use the built-in image-generator subagent to edit the existing image at ")
		sb.WriteString(inputImagePath)
		sb.WriteString(" and create exactly one edited image.\n")
		sb.WriteString("Pass ")
		sb.WriteString(inputImagePath)
		sb.WriteString(" to image-generator as the reference image to edit.\n")
	} else {
		sb.WriteString("Use the built-in image-generator subagent to generate exactly one image.\n")
	}
	sb.WriteString("Do not write code, edit project files, or run shell commands.\n")
	sb.WriteString("After the image-generator subagent finishes, reply with ONLY the exact saved image file path and nothing else.\n")
	sb.WriteString("\nPrompt:\n")
	sb.WriteString(strings.TrimSpace(prompt))
	sb.WriteString("\n")
	if strings.TrimSpace(opts.AspectRatio) != "" {
		sb.WriteString(fmt.Sprintf("Aspect ratio: %s\n", strings.TrimSpace(opts.AspectRatio)))
	}
	if strings.TrimSpace(opts.Resolution) != "" {
		sb.WriteString(fmt.Sprintf("Resolution target: %s\n", strings.TrimSpace(opts.Resolution)))
	}
	if strings.TrimSpace(opts.NegativePrompt) != "" {
		sb.WriteString(fmt.Sprintf("Avoid: %s\n", strings.TrimSpace(opts.NegativePrompt)))
	}
	if opts.NumberOfImages > 1 {
		sb.WriteString(fmt.Sprintf("Variant number: %d of %d. Make it distinct while staying faithful to the same brief.\n", index+1, opts.NumberOfImages))
	}
	return sb.String()
}

const agyImageOnlyHookName = "agentworks-image-gen-gate"

// agyImageOnlyHookCommand restricts headless image-generation runs to image
// subagent and read tools only, explicitly denying shell commands, file writes,
// and web calls with exit 0 + {"decision":"deny"} (safe under agy 1.5.25+'s
// fail-open hook error handling).
func agyImageOnlyHookCommand(python string) string {
	program := `import json,sys,signal
def timeout(_s,_f):
    raise TimeoutError("AGY image hook timed out")
if hasattr(signal,"SIGALRM"):
    signal.signal(signal.SIGALRM,timeout)
    signal.alarm(3)
name=""
try:
    name=json.load(sys.stdin).get("toolCall",{}).get("name","")
except Exception:
    name=""
if hasattr(signal,"SIGALRM"):
    signal.alarm(0)
allowed=name in ("invoke_subagent","manage_subagents","send_message","generate_image","read_file","view_file")
print(json.dumps({"decision":"allow" if allowed else "deny","reason":"" if allowed else "Only image generation tools are allowed in this run"}))`
	return agyShellQuote(python) + " -c " + agyShellQuote(program) +
		" || printf '%s\\n' '{\"decision\":\"deny\",\"reason\":\"AGY image gate failed\"}'"
}

func agyInstallImageOnlyHook(privateHome, workDir string) error {
	python, err := exec.LookPath("python3")
	if err != nil {
		return fmt.Errorf("python3 is required for the agy image tool gate: %w", err)
	}
	payload := map[string]interface{}{
		agyImageOnlyHookName: map[string]interface{}{
			"PreToolUse": []interface{}{map[string]interface{}{
				"matcher": "*",
				"hooks": []interface{}{map[string]interface{}{
					"type": "command", "command": agyImageOnlyHookCommand(python), "timeout": 10,
				}},
			}},
		},
	}
	if err := agyWritePrivateJSON(filepath.Join(privateHome, ".gemini", "config", "hooks.json"), payload); err != nil {
		return err
	}
	if err := agyWritePrivateJSON(filepath.Join(workDir, ".agents", "hooks.json"), payload); err != nil {
		return err
	}
	return nil
}

var agyAbsImagePathPattern = regexp.MustCompile(`(?i)(?:file://)?(/[^\s"'` + "`" + `<>()\[\]]+\.(?:png|jpe?g|webp))`)

func extractAgyImagePath(response string) string {
	raw := strings.TrimSpace(response)
	if raw == "" {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err == nil {
		for _, key := range []string{"saved_path", "path", "output_path", "file_path"} {
			if value, ok := obj[key].(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimPrefix(strings.TrimSpace(value), "file://")
			}
		}
	}
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if matches := agyAbsImagePathPattern.FindAllStringSubmatch(line, -1); len(matches) > 0 {
			return matches[len(matches)-1][1]
		}
		trimmed := strings.Trim(line, "\"'` ")
		trimmed = strings.TrimPrefix(trimmed, "file://")
		if agyHasImageExt(trimmed) {
			return trimmed
		}
	}
	return ""
}

func agyCanonicalPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func agyResolveGeneratedImagePath(response, privateHome, conversationID, workDir string, consumed map[string]bool) (string, error) {
	if candidate := extractAgyImagePath(response); candidate != "" {
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(workDir, candidate)
		}
		clean := agyCanonicalPath(candidate)
		if !consumed[clean] {
			if info, err := os.Stat(clean); err == nil && !info.IsDir() && info.Size() > 0 {
				return clean, nil
			}
		}
	}

	var searchDirs []string
	if strings.TrimSpace(conversationID) != "" {
		searchDirs = append(searchDirs, filepath.Join(privateHome, ".gemini", "antigravity-cli", "brain", strings.TrimSpace(conversationID)))
	}
	searchDirs = append(searchDirs, workDir)

	for _, dir := range searchDirs {
		if found := agyNewestImageInDir(dir, consumed); found != "" {
			return found, nil
		}
	}

	return "", fmt.Errorf("agy cli reported no existing generated image file (conversation %s, response: %s)", conversationID, agyOutputTail(response))
}

func agyNewestImageInDir(dir string, skip map[string]bool) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var newestPath string
	var newestModTime int64
	for _, entry := range entries {
		if entry.IsDir() || !agyHasImageExt(entry.Name()) {
			continue
		}
		fullPath := agyCanonicalPath(filepath.Join(dir, entry.Name()))
		if skip[fullPath] {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		if info.ModTime().UnixNano() >= newestModTime {
			newestModTime = info.ModTime().UnixNano()
			newestPath = fullPath
		}
	}
	return newestPath
}

func agyHasImageExt(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".webp":
		return true
	default:
		return false
	}
}

func agyExtensionForImageMIMEType(mimeType string) string {
	switch strings.TrimSpace(strings.ToLower(mimeType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

func agyMIMETypeForImageFile(path string, data []byte) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".png":
		return "image/png"
	}
	detected := http.DetectContentType(data)
	if strings.HasPrefix(detected, "image/") {
		return detected
	}
	return "image/png"
}
