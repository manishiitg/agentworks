package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestApplyClaudeSyncManifestLifecycle(t *testing.T) {
	home := t.TempDir()
	scope := "https://agents.example.com|test-mac"
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)

	contentV1 := "<!-- agentworks-managed: command:deploy-check -->\nRun deploy check v1.\n"
	manifestV1 := claudeSyncManifest{
		SetupAllowed: true,
		Revision:     "rev1",
		AutoItems: []claudeSyncManifestItem{
			{
				ID:          "command:deploy-check",
				Kind:        "command",
				Name:        "Deploy check",
				Version:     "1.0",
				Digest:      claudeSyncSHA256([]byte(contentV1)),
				Provenance:  "team",
				CommandSlug: "deploy-check",
				Content:     contentV1,
			},
		},
		ScriptedPending: []claudeSyncScriptedItem{
			{
				ID:         "plugin:ops-hooks",
				Kind:       "plugin",
				Name:       "Ops Hooks",
				Version:    "1.0",
				Digest:     "abc123",
				Provenance: "org",
				Reason:     "scripted_requires_review",
			},
		},
		VaultMCPCount: 2,
	}

	// 1. Initial sync installs text command and surfaces scripted plugin once without writing it.
	sum, err := applyClaudeSyncManifest(home, scope, manifestV1, claudeSyncOptions{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Applied != 1 || sum.Updated != 0 || sum.Conflicts != 0 || len(sum.NewScripted) != 1 {
		t.Fatalf("unexpected initial summary: %+v", sum)
	}
	got, err := os.ReadFile(claudeSyncManagedFile(home, "deploy-check"))
	if err != nil || string(got) != contentV1 {
		t.Fatalf("managed file = %q, err=%v", string(got), err)
	}
	if _, err := os.Stat(claudeSyncManagedFile(home, "ops-hooks")); !os.IsNotExist(err) {
		t.Fatal("scripted plugin must never be auto-installed")
	}

	// 2. Second pass with same manifest is a no-op and does not re-notify scripted plugin.
	sum2, err := applyClaudeSyncManifest(home, scope, manifestV1, claudeSyncOptions{Force: true}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if sum2.Applied != 0 || sum2.Updated != 0 || len(sum2.NewScripted) != 0 {
		t.Fatalf("expected no-op second pass, got %+v", sum2)
	}

	// 3. Local edit is protected when Team publishes v2 unless --take-team is set.
	localEdit := contentV1 + "\nMy personal note.\n"
	if err := os.WriteFile(claudeSyncManagedFile(home, "deploy-check"), []byte(localEdit), 0o600); err != nil {
		t.Fatal(err)
	}
	contentV2 := "<!-- agentworks-managed: command:deploy-check -->\nRun deploy check v2.\n"
	manifestV2 := manifestV1
	manifestV2.Revision = "rev2"
	manifestV2.AutoItems = []claudeSyncManifestItem{
		{
			ID:          "command:deploy-check",
			Kind:        "command",
			Name:        "Deploy check",
			Version:     "2.0",
			Digest:      claudeSyncSHA256([]byte(contentV2)),
			Provenance:  "team",
			CommandSlug: "deploy-check",
			Content:     contentV2,
		},
	}
	sumConflict, err := applyClaudeSyncManifest(home, scope, manifestV2, claudeSyncOptions{Force: true}, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if sumConflict.Conflicts != 1 || sumConflict.Updated != 0 {
		t.Fatalf("expected conflict protection, got %+v", sumConflict)
	}
	got, _ = os.ReadFile(claudeSyncManagedFile(home, "deploy-check"))
	if string(got) != localEdit {
		t.Fatal("local edit was overwritten")
	}

	// 4. --take-team overwrites with Team v2.
	sumTake, err := applyClaudeSyncManifest(home, scope, manifestV2, claudeSyncOptions{Force: true, TakeTeam: true}, now.Add(3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if sumTake.Updated != 1 || sumTake.Conflicts != 0 {
		t.Fatalf("expected take-team update, got %+v", sumTake)
	}
	got, _ = os.ReadFile(claudeSyncManagedFile(home, "deploy-check"))
	if string(got) != contentV2 {
		t.Fatal("expected v2 content after --take-team")
	}

	// 5. Revocation / removal deletes unedited managed file automatically.
	manifestEmpty := claudeSyncManifest{SetupAllowed: true, Revision: "rev3"}
	sumRemoved, err := applyClaudeSyncManifest(home, scope, manifestEmpty, claudeSyncOptions{Force: true}, now.Add(4*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if sumRemoved.Removed != 1 {
		t.Fatalf("expected 1 removed, got %+v", sumRemoved)
	}
	if _, err := os.Stat(claudeSyncManagedFile(home, "deploy-check")); !os.IsNotExist(err) {
		t.Fatal("revoked unedited managed file should have been deleted")
	}
	if !strings.Contains(formatClaudeSyncStatus(sum, false), "Vault: 2 MCP(s)") {
		t.Fatalf("status line missing Vault count: %s", formatClaudeSyncStatus(sum, false))
	}
}
