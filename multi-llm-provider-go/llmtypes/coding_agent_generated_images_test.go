package llmtypes

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

var (
	genImgTinyPNG, _     = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==")
	genImgTinyBluePNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPj/HwADBwIAMCbHYQAAAABJRU5ErkJggg==")
)

func TestCodingAgentGeneratedImagesTargetContext(t *testing.T) {
	if _, ok := CodingAgentGeneratedImagesTargetFromContext(context.Background()); ok {
		t.Fatal("unset context returned ok")
	}
	ctx := WithCodingAgentGeneratedImagesTarget(context.Background(), CodingAgentGeneratedImagesTarget{
		Dir:             "/tmp/proj/outputs/generated-images",
		WorkspacePrefix: "/Crew/p1/_files/outputs/generated-images/",
	})
	got, ok := CodingAgentGeneratedImagesTargetFromContext(ctx)
	if !ok {
		t.Fatal("expected target from context")
	}
	if got.Dir != "/tmp/proj/outputs/generated-images" || got.WorkspacePrefix != "Crew/p1/_files/outputs/generated-images" {
		t.Fatalf("got %+v", got)
	}
}

func TestPersistCodingAgentGeneratedImageAndDeduplication(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := filepath.Join(t.TempDir(), "outputs", "generated-images")
	target := CodingAgentGeneratedImagesTarget{
		Dir:             dstDir,
		WorkspacePrefix: "Crew/proj/_files/outputs/generated-images",
	}

	src1 := filepath.Join(srcDir, "paper airplane!.png")
	if err := os.WriteFile(src1, genImgTinyPNG, 0o600); err != nil {
		t.Fatal(err)
	}

	saved1, ws1, err := PersistCodingAgentGeneratedImage(target, src1)
	if err != nil {
		t.Fatalf("PersistCodingAgentGeneratedImage error = %v", err)
	}
	if ws1 != "Crew/proj/_files/outputs/generated-images/paper-airplane.png" {
		t.Fatalf("ws1 = %q", ws1)
	}
	data, err := os.ReadFile(saved1)
	if err != nil || !bytes.Equal(data, genImgTinyPNG) {
		t.Fatalf("saved bytes mismatch: err=%v len=%d", err, len(data))
	}

	// Identical content reuses the same file without adding a suffix.
	savedDup, wsDup, err := PersistCodingAgentGeneratedImage(target, src1)
	if err != nil {
		t.Fatal(err)
	}
	if savedDup != saved1 || wsDup != ws1 {
		t.Fatalf("duplicate content created new file: %q vs %q", savedDup, saved1)
	}

	// Different content with the same basename gets a -2 suffix.
	saved2, ws2, err := PersistCodingAgentGeneratedImageBytes(target, "paper airplane!.png", genImgTinyBluePNG, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if ws2 != "Crew/proj/_files/outputs/generated-images/paper-airplane-2.png" {
		t.Fatalf("ws2 = %q", ws2)
	}
	data2, err := os.ReadFile(saved2)
	if err != nil || !bytes.Equal(data2, genImgTinyBluePNG) {
		t.Fatalf("saved2 bytes mismatch: err=%v", err)
	}
}
