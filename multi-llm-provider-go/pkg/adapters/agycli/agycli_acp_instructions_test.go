package agycli

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func encodeAgyMetadataBlobWithPrompt(prompt string) []byte {
	var entry []byte
	entry = protowire.AppendTag(entry, 1, protowire.BytesType)
	entry = protowire.AppendString(entry, agyACPSystemPromptMetaKey)
	entry = protowire.AppendTag(entry, 2, protowire.BytesType)
	entry = protowire.AppendString(entry, prompt)

	var inner41 []byte
	inner41 = protowire.AppendTag(inner41, 3, protowire.BytesType)
	inner41 = protowire.AppendBytes(inner41, entry)

	var inner1 []byte
	inner1 = protowire.AppendTag(inner1, 41, protowire.BytesType)
	inner1 = protowire.AppendBytes(inner1, inner41)

	var outer []byte
	outer = protowire.AppendTag(outer, 1, protowire.BytesType)
	outer = protowire.AppendString(outer, "file:///workspace")
	outer = protowire.AppendTag(outer, 11, protowire.BytesType)
	outer = protowire.AppendBytes(outer, protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), inner1))
	return outer
}

func createAgyMetadataDB(t *testing.T, home, session string, blob []byte) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, session+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`, blob); err != nil {
		t.Fatal(err)
	}
}

func TestAgyACPLoadedSystemPrompt(t *testing.T) {
	home := t.TempDir()
	want := "# Project\nFollow workspace rules.\nLine two."
	createAgyMetadataDB(t, home, "sess-with-prompt", encodeAgyMetadataBlobWithPrompt(want))

	got, ok := agyACPLoadedSystemPrompt(home, "sess-with-prompt")
	if !ok || got != want {
		t.Fatalf("agyACPLoadedSystemPrompt = (%q, %t), want (%q, true)", got, ok, want)
	}

	// Readable metadata blob without acp_system_prompt -> ("", true).
	var emptyBlob []byte
	emptyBlob = protowire.AppendTag(emptyBlob, 1, protowire.BytesType)
	emptyBlob = protowire.AppendString(emptyBlob, "file:///workspace")
	createAgyMetadataDB(t, home, "sess-without-prompt", emptyBlob)

	got, ok = agyACPLoadedSystemPrompt(home, "sess-without-prompt")
	if !ok || got != "" {
		t.Fatalf("agyACPLoadedSystemPrompt without key = (%q, %t), want (\"\", true)", got, ok)
	}

	// Missing conversation store -> ("", false).
	got, ok = agyACPLoadedSystemPrompt(home, "sess-missing")
	if ok || got != "" {
		t.Fatalf("agyACPLoadedSystemPrompt missing = (%q, %t), want (\"\", false)", got, ok)
	}
}
