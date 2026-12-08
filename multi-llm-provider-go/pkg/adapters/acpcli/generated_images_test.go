package acpcli

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

var acpTinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==")

func TestGeneratedImagePromoterRewritesAndAppendsInlineMarkdown(t *testing.T) {
	brainRoot := filepath.Join(t.TempDir(), "brain")
	sessionDir := filepath.Join(brainRoot, "sess-1")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-existing image from an earlier turn must NOT be re-promoted.
	oldImg := filepath.Join(sessionDir, "old_turn.png")
	if err := os.WriteFile(oldImg, acpTinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}

	dstDir := filepath.Join(t.TempDir(), "outputs", "generated-images")
	ctx := llmtypes.WithCodingAgentGeneratedImagesTarget(context.Background(), llmtypes.CodingAgentGeneratedImagesTarget{
		Dir:             dstDir,
		WorkspacePrefix: "Crew/proj/_files/outputs/generated-images",
	})

	p := newGeneratedImagePromoter(ctx, "agy-cli", "chat-1", "sess-1", brainRoot, true)

	// Simulate agy's image-generator saving a new image during this turn.
	newImg := filepath.Join(sessionDir, "paper_airplane.png")
	if err := os.WriteFile(newImg, acpTinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}

	// Agent mentions the temp path in prose without an inline Markdown image tag.
	var streamed strings.Builder
	chunk1 := "Saved at " + newImg[:len(brainRoot)+4]
	chunk2 := newImg[len(brainRoot)+4:] + " for you."
	streamed.WriteString(p.filterStreamChunk(chunk1))
	streamed.WriteString(p.filterStreamChunk(chunk2))

	final := p.finalize(streamed.String(), func(extra string) {
		streamed.WriteString(extra)
	})

	wantWS := "Crew/proj/_files/outputs/generated-images/paper_airplane.png"
	if strings.Contains(final, brainRoot) {
		t.Fatalf("final reply still contains temp brain path: %s", final)
	}
	if !strings.Contains(final, wantWS) {
		t.Fatalf("final reply missing workspace path %q: %s", wantWS, final)
	}
	if !strings.Contains(final, "![Generated image]("+wantWS+")") {
		t.Fatalf("final reply missing appended inline markdown image: %s", final)
	}
	if streamed.String() != final {
		t.Fatalf("streamed reply %q != final %q", streamed.String(), final)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "paper_airplane.png")); err != nil {
		t.Fatalf("persisted image missing in dstDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "old_turn.png")); !os.IsNotExist(err) {
		t.Fatal("baseline image from earlier turn should not have been copied")
	}
}

func TestGeneratedImagePromoterDoesNotDuplicateInlineMarkdownAndRespectsReadOnly(t *testing.T) {
	brainRoot := filepath.Join(t.TempDir(), "brain")
	sessionDir := filepath.Join(brainRoot, "sess-2")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(t.TempDir(), "outputs", "generated-images")
	ctx := llmtypes.WithCodingAgentGeneratedImagesTarget(context.Background(), llmtypes.CodingAgentGeneratedImagesTarget{
		Dir:             dstDir,
		WorkspacePrefix: "Crew/proj/_files/outputs/generated-images",
	})

	// Read-only (fullTools=false) must be a no-op.
	ro := newGeneratedImagePromoter(ctx, "agy-cli", "chat-ro", "sess-2", brainRoot, false)
	imgPath := filepath.Join(sessionDir, "logo.png")
	if err := os.WriteFile(imgPath, acpTinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ro.finalize("plain", nil); got != "plain" {
		t.Fatalf("read-only promoter modified reply: %q", got)
	}
	if _, err := os.Stat(dstDir); !os.IsNotExist(err) {
		t.Fatal("read-only promoter should not create destination dir")
	}

	// Full tools: agent already wrote a Markdown image pointing at the temp path (split across chunks).
	// Remove imgPath before baseline snapshot, then recreate it during the turn.
	_ = os.Remove(imgPath)
	p := newGeneratedImagePromoter(ctx, "agy-cli", "chat-2", "sess-2", brainRoot, true)
	if err := os.WriteFile(imgPath, acpTinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	fullLine := "Here is your logo:\n\n![Logo](file://" + imgPath + ")"
	mid := len(fullLine) / 2
	var streamed strings.Builder
	streamed.WriteString(p.filterStreamChunk(fullLine[:mid]))
	streamed.WriteString(p.filterStreamChunk(fullLine[mid:]))

	var appended string
	final := p.finalize(streamed.String(), func(extra string) { appended += extra })
	wantWS := "Crew/proj/_files/outputs/generated-images/logo.png"
	if !strings.Contains(final, "![Logo]("+wantWS+")") {
		t.Fatalf("markdown file:// image was not rewritten to workspace path: %s", final)
	}
	if strings.Contains(appended, "![Generated image]") {
		t.Fatalf("should not append duplicate markdown image when already inline: %q", appended)
	}
}
