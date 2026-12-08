package agycli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// 1x1 red PNG
var testTinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==")

// 1x1 blue PNG
var testTinyBluePNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPj/HwADBwIAMCbHYQAAAABJRU5ErkJggg==")

func writeFakeAgyImageScript(t *testing.T, script string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fake-agy")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\n"+script), 0o755); err != nil {
		t.Fatalf("write fake agy script: %v", err)
	}
	return bin
}

func fakeIsolatedHome(t *testing.T) func(string) (string, func(), error) {
	t.Helper()
	return func(string) (string, func(), error) {
		dir, err := os.MkdirTemp("", "agy-img-test-home-*")
		if err != nil {
			return "", nil, err
		}
		return dir, func() { _ = os.RemoveAll(dir) }, nil
	}
}

func TestAgyCLIImageAdapterGenerateAndEdit(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 required for image hook test")
	}

	outPNG := filepath.Join(t.TempDir(), "fixture.png")
	if err := os.WriteFile(outPNG, testTinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	captureDir := t.TempDir()

	bin := writeFakeAgyImageScript(t, `
printf '%s\n' "$@" > "`+captureDir+`/argv.txt"
cat > "`+captureDir+`/stdin.json"
printf 'HOME=%s\nNO_OPEN_BROWSER=%s\nAGY_CLI_DISABLE_AUTO_UPDATE=%s\nGEMINI_API_KEY=%s\n' \
  "$HOME" "${NO_OPEN_BROWSER:-}" "${AGY_CLI_DISABLE_AUTO_UPDATE:-}" "${GEMINI_API_KEY:-}" > "`+captureDir+`/env.txt"
test -f "$HOME/.gemini/config/hooks.json"
test -f "$PWD/.agents/hooks.json"
mkdir -p "$HOME/.gemini/antigravity-cli/brain/conv-gen-1"
cp "`+outPNG+`" "$HOME/.gemini/antigravity-cli/brain/conv-gen-1/result.png"
printf '{"event":"result","result":{"conversation_id":"conv-gen-1","status":"SUCCESS","response":"%s/result.png"}}\n' "$HOME/.gemini/antigravity-cli/brain/conv-gen-1"
`)

	adapter := NewAgyCLIImageAdapter("test-key-123", "agy-cli", nil)
	adapter.binaryPath = bin
	adapter.isolatedHomeFn = fakeIsolatedHome(t)

	resp, err := adapter.GenerateImages(
		context.Background(),
		"A crisp red square icon",
		llmtypes.WithAspectRatio("16:9"),
		llmtypes.WithResolution("2K"),
		llmtypes.WithNegativePrompt("blurry text"),
	)
	if err != nil {
		t.Fatalf("GenerateImages() error = %v", err)
	}
	if len(resp.Images) != 1 {
		t.Fatalf("got %d images, want 1", len(resp.Images))
	}
	if resp.Images[0].MimeType != "image/png" {
		t.Fatalf("mime = %q, want image/png", resp.Images[0].MimeType)
	}
	if !bytes.Equal(resp.Images[0].Data, testTinyPNG) {
		t.Fatal("generated image bytes did not match fixture")
	}

	argvBytes, _ := os.ReadFile(filepath.Join(captureDir, "argv.txt"))
	argvText := string(argvBytes)
	for _, flag := range []string{"--input-format", "stream-json", "--output-format", "--disable-slash-commands", "--dangerously-skip-permissions"} {
		if !strings.Contains(argvText, flag) {
			t.Fatalf("argv missing %q: %s", flag, argvText)
		}
	}
	if strings.Contains(argvText, "--model") {
		t.Fatalf("default modelID agy-cli should omit --model: %s", argvText)
	}

	envBytes, _ := os.ReadFile(filepath.Join(captureDir, "env.txt"))
	envText := string(envBytes)
	for _, want := range []string{"NO_OPEN_BROWSER=1", "AGY_CLI_DISABLE_AUTO_UPDATE=true", "GEMINI_API_KEY=test-key-123"} {
		if !strings.Contains(envText, want) {
			t.Fatalf("env missing %q:\n%s", want, envText)
		}
	}

	stdinBytes, _ := os.ReadFile(filepath.Join(captureDir, "stdin.json"))
	stdinText := string(stdinBytes)
	for _, want := range []string{"image-generator", "A crisp red square icon", "Aspect ratio: 16:9", "Resolution target: 2K", "Avoid: blurry text"} {
		if !strings.Contains(stdinText, want) {
			t.Fatalf("stdin prompt missing %q: %s", want, stdinText)
		}
	}

	// Edit mode passes input image file path to image-generator and honors an explicit orchestrator model.
	editAdapter := NewAgyCLIImageAdapter("", "gemini-4-neon-low", nil)
	editAdapter.binaryPath = bin
	editAdapter.isolatedHomeFn = fakeIsolatedHome(t)
	editResp, err := editAdapter.GenerateImages(
		context.Background(),
		"Turn the red square blue",
		llmtypes.WithInputImage(testTinyBluePNG, "image/png"),
	)
	if err != nil {
		t.Fatalf("GenerateImages(edit) error = %v", err)
	}
	if len(editResp.Images) != 1 || !bytes.Equal(editResp.Images[0].Data, testTinyPNG) {
		t.Fatalf("unexpected edit response: %+v", editResp)
	}
	editArgv, _ := os.ReadFile(filepath.Join(captureDir, "argv.txt"))
	if !strings.Contains(string(editArgv), "--model\ngemini-4-neon-low") {
		t.Fatalf("explicit modelID should pass --model: %s", string(editArgv))
	}
	editStdin, _ := os.ReadFile(filepath.Join(captureDir, "stdin.json"))
	if !strings.Contains(string(editStdin), "input.png") || !strings.Contains(string(editStdin), "reference image to edit") {
		t.Fatalf("edit prompt missing input image reference: %s", string(editStdin))
	}
}

func TestAgyCLIImageAdapterBrainDirFallbackAndSkipsInputImage(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 required for image hook test")
	}

	outPNG := filepath.Join(t.TempDir(), "edited.png")
	if err := os.WriteFile(outPNG, testTinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}

	// Fake agy mistakenly replies with the input image path instead of the newly generated file.
	// The adapter must skip the consumed input image and pick the generated image from brain/<conv-id>/.
	bin := writeFakeAgyImageScript(t, `
mkdir -p "$HOME/.gemini/antigravity-cli/brain/conv-fallback-1"
cp "`+outPNG+`" "$HOME/.gemini/antigravity-cli/brain/conv-fallback-1/generated_1.png"
printf '{"event":"result","result":{"conversation_id":"conv-fallback-1","status":"SUCCESS","response":"Done editing %s/input.png"}}\n' "$PWD"
`)

	adapter := NewAgyCLIImageAdapter("", "agy-cli", nil)
	adapter.binaryPath = bin
	adapter.isolatedHomeFn = fakeIsolatedHome(t)

	resp, err := adapter.GenerateImages(
		context.Background(),
		"Recolor",
		llmtypes.WithInputImage(testTinyBluePNG, "image/png"),
	)
	if err != nil {
		t.Fatalf("GenerateImages() error = %v", err)
	}
	if len(resp.Images) != 1 || !bytes.Equal(resp.Images[0].Data, testTinyPNG) {
		t.Fatalf("adapter returned wrong bytes (may have echoed input image instead of brain fallback)")
	}
}

func TestAgyCLIImageAdapterHookDeniesNonImageTools(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	cmdStr := agyImageOnlyHookCommand(python)

	runHook := func(toolName string) string {
		t.Helper()
		cmd := exec.Command("sh", "-c", cmdStr)
		cmd.Stdin = strings.NewReader(`{"toolCall":{"name":"` + toolName + `","args":{}}}`)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hook for %q exited non-zero: %v (out=%s)", toolName, err, string(out))
		}
		var parsed struct {
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out), &parsed); err != nil {
			t.Fatalf("hook output for %q not JSON: %v (out=%s)", toolName, err, string(out))
		}
		return parsed.Decision
	}

	for _, allowed := range []string{"invoke_subagent", "manage_subagents", "send_message", "generate_image", "read_file", "view_file"} {
		if got := runHook(allowed); got != "allow" {
			t.Fatalf("tool %q decision = %q, want allow", allowed, got)
		}
	}
	for _, denied := range []string{"run_command", "write_file", "edit_file", "search_web", "call_mcp_tool"} {
		if got := runHook(denied); got != "deny" {
			t.Fatalf("tool %q decision = %q, want deny", denied, got)
		}
	}
}

func TestAgyCLIImageAdapterValidation(t *testing.T) {
	adapter := NewAgyCLIImageAdapter("", "agy-cli", nil)
	adapter.binaryPath = "/bin/true"

	if _, err := adapter.GenerateImages(context.Background(), "   "); err == nil || !strings.Contains(err.Error(), "prompt is required") {
		t.Fatalf("empty prompt err = %v, want prompt is required", err)
	}
	if _, err := adapter.GenerateImages(context.Background(), "draw a cat", llmtypes.WithInputImageURL("https://example.com/a.png")); err == nil || !strings.Contains(err.Error(), "input_image_url") {
		t.Fatalf("input_image_url err = %v, want unsupported error", err)
	}
}

func TestExtractAgyImagePath(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"bare", "\n/tmp/a/b/out.jpg\n", "/tmp/a/b/out.jpg"},
		{"backticked", "Saved to `/tmp/a/out.png`.", "/tmp/a/out.png"},
		{"file_uri", "file:///tmp/a/out.webp", "/tmp/a/out.webp"},
		{"markdown", "![preview](/tmp/a/out.jpeg)", "/tmp/a/out.jpeg"},
		{"json", `{"saved_path":"/tmp/a/out.png"}`, "/tmp/a/out.png"},
		{"none", "no file path here", ""},
	}
	for _, tc := range cases {
		if got := extractAgyImagePath(tc.in); got != tc.want {
			t.Errorf("%s: extractAgyImagePath(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestAgyCLIRealImageGeneration(t *testing.T) {
	if os.Getenv("AGY_LIVE_IMAGE_TEST") != "1" {
		t.Skip("set AGY_LIVE_IMAGE_TEST=1 to run live agy image generation")
	}
	adapter := NewAgyCLIImageAdapter("", "agy-cli", nil)
	resp, err := adapter.GenerateImages(
		context.Background(),
		"A simple green triangle centered on a plain white background",
		llmtypes.WithAspectRatio("1:1"),
	)
	if err != nil {
		t.Fatalf("live GenerateImages() error = %v", err)
	}
	if len(resp.Images) != 1 || len(resp.Images[0].Data) == 0 {
		t.Fatalf("live GenerateImages() returned %d images", len(resp.Images))
	}
	t.Logf("generated %d bytes (%s)", len(resp.Images[0].Data), resp.Images[0].MimeType)
}
