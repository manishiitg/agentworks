package companyskills

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishGetListDeleteAndScriptPermissions(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "company-skills"))
	if err != nil {
		t.Fatal(err)
	}

	skillMD := "---\nname: release-notes\ndescription: Write release notes from merged PRs\n---\n# Steps\n"
	logo := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	textFiles := []SkillFileInput{
		{Path: "SKILL.md", Content: skillMD},
		{Path: "references/style.md", Content: "Be brief.\n"},
		{Path: "assets/logo.png", ContentBase64: base64.StdEncoding.EncodeToString(logo)},
	}

	// Non-admin can publish text-only skill.
	sum, err := store.Publish("priya", false, "", textFiles)
	if err != nil {
		t.Fatalf("non-admin text publish failed: %v", err)
	}
	if sum.Slug != "release-notes" || sum.HasScripts || sum.FileCount != 3 || sum.Version == "" {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	// Non-admin cannot publish a skill with scripts.
	withScript := append(append([]SkillFileInput{}, textFiles...), SkillFileInput{Path: "scripts/run.py", Content: "print('hi')\n"})
	if _, err := store.Publish("priya", false, "release-notes", withScript); err == nil {
		t.Fatal("expected non-admin script publish to be refused")
	}

	// Admin can publish a skill with scripts.
	sum2, err := store.Publish("admin", true, "release-notes", withScript)
	if err != nil {
		t.Fatalf("admin script publish failed: %v", err)
	}
	if !sum2.HasScripts || sum2.FileCount != 4 || sum2.Version == sum.Version {
		t.Fatalf("unexpected updated summary: %+v", sum2)
	}

	// Non-admin cannot overwrite an existing script skill with text-only files.
	if _, err := store.Publish("priya", false, "release-notes", textFiles); err == nil {
		t.Fatal("expected non-admin overwrite of script skill to be refused")
	}

	// Executables are rejected even for admin.
	elf := append(append([]SkillFileInput{}, textFiles...), SkillFileInput{Path: "assets/prog", ContentBase64: base64.StdEncoding.EncodeToString([]byte{0x7f, 'E', 'L', 'F', 1, 2, 3, 4})})
	if _, err := store.Publish("admin", true, "bad-exec", elf); err == nil {
		t.Fatal("expected ELF executable to be rejected")
	}

	// List & Get work.
	list, err := store.List("merged PRs")
	if err != nil || len(list) != 1 || list[0].Slug != "release-notes" {
		t.Fatalf("unexpected list: %+v err=%v", list, err)
	}
	pkg, err := store.Get("release-notes")
	if err != nil || len(pkg.Files) != 4 {
		t.Fatalf("unexpected get: %+v err=%v", pkg, err)
	}

	// Non-admin cannot delete a script skill; admin can.
	if err := store.Delete("priya", false, "release-notes"); err == nil {
		t.Fatal("expected non-admin delete of script skill to fail")
	}
	if err := store.Delete("admin", true, "release-notes"); err != nil {
		t.Fatalf("admin delete failed: %v", err)
	}
	listAfter, _ := store.List("")
	if len(listAfter) != 0 {
		t.Fatalf("expected 0 skills after delete, got %d", len(listAfter))
	}
}

func TestImportFromBrainSkillsDir(t *testing.T) {
	brainLive := filepath.Join(t.TempDir(), "Brain")
	src := filepath.Join(brainLive, "Skills", "incident-triage")
	if err := os.MkdirAll(filepath.Join(src, "references"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: incident-triage\ndescription: Triage production alerts\n---\nCheck logs.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "references", "checklist.md"), []byte("1. Check p95\n"), 0600); err != nil {
		t.Fatal(err)
	}

	store, err := New(filepath.Join(t.TempDir(), "company-skills"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.ImportFromBrainSkillsDir(brainLive)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 imported skill, got %d err=%v", n, err)
	}
	// Idempotent second call imports 0.
	n2, err := store.ImportFromBrainSkillsDir(brainLive)
	if err != nil || n2 != 0 {
		t.Fatalf("expected 0 on repeat import, got %d err=%v", n2, err)
	}
	pkg, err := store.Get("incident-triage")
	if err != nil || pkg.Description != "Triage production alerts" || len(pkg.Files) != 2 {
		t.Fatalf("unexpected imported package: %+v err=%v", pkg, err)
	}
	// Original Brain file stays untouched.
	if _, err := os.Stat(filepath.Join(src, "SKILL.md")); err != nil {
		t.Fatal("expected Brain/Skills source to remain untouched")
	}
}
