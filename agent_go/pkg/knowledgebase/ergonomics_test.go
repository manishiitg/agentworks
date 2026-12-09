package knowledgebase

import (
	"context"
	"strings"
	"testing"
)

func TestBrainErgonomicsEditAndSchemas(t *testing.T) {
	s, admin, _ := fixture(t, true)

	// 1. Create using path shorthand, omitted type, omitted title, omitted request_id.
	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "", "name": "Engineering"})
	created := mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":  "create",
		"path":    "Engineering/deploy-guide.md",
		"content": "# Deploy Guide\n\nStep one: build.\nStep two: deploy.\nStep one: build.\n",
	})
	if created["path"] != "Engineering/deploy-guide.md" {
		t.Fatalf("unexpected path: %v", created["path"])
	}
	if created["type"] != "note" {
		t.Fatalf("expected default type=note, got %v", created["type"])
	}
	if created["title"] != "deploy guide" {
		t.Fatalf("expected default title='deploy guide', got %v", created["title"])
	}

	// 2. Read with single-bound start_line, single-bound end_line, and string section.
	fromLine := mcpCall(t, s, admin, "brain_read", map[string]any{
		"action":     "read",
		"path":       "Engineering/deploy-guide.md",
		"start_line": 3,
	})
	if !strings.HasPrefix(fromLine["content"].(string), "Step one: build.") {
		t.Fatalf("unexpected start_line content: %q", fromLine["content"])
	}
	toLine := mcpCall(t, s, admin, "brain_read", map[string]any{
		"action":   "read",
		"path":     "Engineering/deploy-guide.md",
		"end_line": 1,
	})
	if strings.TrimSpace(toLine["content"].(string)) != "# Deploy Guide" {
		t.Fatalf("unexpected end_line content: %q", toLine["content"])
	}
	byHeading := mcpCall(t, s, admin, "brain_read", map[string]any{
		"action":  "read",
		"path":    "Engineering/deploy-guide.md",
		"section": "Deploy Guide",
	})
	if !strings.Contains(byHeading["content"].(string), "Step two: deploy.") {
		t.Fatalf("unexpected string section content: %q", byHeading["content"])
	}

	// 3. old_string + new_string: ambiguous match rejected without replace_all.
	mcpError(t, s, admin, "brain_update", map[string]any{
		"action":           "update",
		"path":             "Engineering/deploy-guide.md",
		"expected_version": created["version"],
		"old_string":       "Step one: build.",
		"new_string":       "Step one: verify.",
	}, "PATCH_FAILED")

	// 4. old_string + new_string with replace_all=true succeeds (omitted request_id).
	replaced := mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":           "update",
		"path":             "Engineering/deploy-guide.md",
		"expected_version": created["version"],
		"old_string":       "Step one: build.",
		"new_string":       "Step one: verify.",
		"replace_all":      true,
	})
	afterReplace := mcpCall(t, s, admin, "brain_read", map[string]any{
		"action": "read",
		"path":   "Engineering/deploy-guide.md",
	})
	if strings.Count(afterReplace["content"].(string), "Step one: verify.") != 2 {
		t.Fatalf("expected 2 replacements, got %q", afterReplace["content"])
	}

	// 5. old_string not found returns PATCH_FAILED.
	mcpError(t, s, admin, "brain_update", map[string]any{
		"action":           "update",
		"path":             "Engineering/deploy-guide.md",
		"expected_version": replaced["version"],
		"old_string":       "does not exist",
		"new_string":       "nope",
	}, "PATCH_FAILED")

	// 6. Unified diff with deliberately wrong hunk line counts is auto-recounted and applied.
	mismatchedDiff := "--- a/Engineering/deploy-guide.md\n+++ b/Engineering/deploy-guide.md\n@@ -3,99 +3,99 @@\n Step one: verify.\n-Step two: deploy.\n+Step two: ship.\n"
	diffed := mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":           "update",
		"path":             "Engineering/deploy-guide.md",
		"expected_version": replaced["version"],
		"diff":             mismatchedDiff,
	})
	afterDiff := mcpCall(t, s, admin, "brain_read", map[string]any{
		"action": "read",
		"path":   "Engineering/deploy-guide.md",
	})
	if !strings.Contains(afterDiff["content"].(string), "Step two: ship.") {
		t.Fatalf("expected recounted diff to apply, got %q", afterDiff["content"])
	}
	_ = diffed
}

func TestBrainWriteTimeSecretGate(t *testing.T) {
	s, admin, _ := fixture(t, true)
	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "", "name": "Shared"})

	// Build synthetic secret-like strings dynamically so static scanners don't flag test fixtures.
	fakeAWS := "AKIA" + "IOSFODNN7REALKEY"
	fakeGH := "ghp_" + strings.Repeat("aB12", 9)
	fakeSlack := "xoxb-" + "1234567890-abcdef123456"
	fakePEM := "-----BEGIN RSA " + "PRIVATE KEY-----\nMIIE...\n-----END RSA PRIVATE KEY-----\n"

	for _, payload := range []string{fakeAWS, fakeGH, fakeSlack, fakePEM} {
		_, err := s.CallTool(context.Background(), admin, "brain_update", map[string]any{
			"action":  "create",
			"path":    "Shared/leak.md",
			"content": "Here is a token: " + payload + "\n",
		})
		if err == nil {
			t.Fatalf("expected SECRET_DETECTED for payload")
		}
		kbErrVal, ok := err.(*Error)
		if !ok || kbErrVal.Code != "SECRET_DETECTED" {
			t.Fatalf("expected SECRET_DETECTED, got %v", err)
		}
		if strings.Contains(kbErrVal.Message, payload) {
			t.Fatalf("error message must not echo the secret value: %s", kbErrVal.Message)
		}
	}

	// Placeholders and clean docs are allowed.
	note := mcpCall(t, s, admin, "brain_update", map[string]any{
		"action":  "create",
		"path":    "Shared/vault-guide.md",
		"content": "Use Vault secret AWS_ACCESS_KEY_ID (example format: AKIAEXAMPLE000000000).\n",
	})

	// Update with a real-looking secret is also refused.
	mcpError(t, s, admin, "brain_update", map[string]any{
		"action":           "update",
		"path":             "Shared/vault-guide.md",
		"expected_version": note["version"],
		"old_string":       "AKIAEXAMPLE000000000",
		"new_string":       fakeAWS,
	}, "SECRET_DETECTED")
}

func TestBrainPromptFolderSummary(t *testing.T) {
	s, admin, reader := fixture(t, true)
	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "", "name": "RTS"})
	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "RTS", "name": "Engineering"})
	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "RTS", "name": "Operations"})
	call(t, s, admin, "create_knowledgebase_folder", map[string]any{"folder_path": "", "name": "Finance"})

	// Admin sees depth-2 children collapsed (RTS omitted in favor of RTS/Engineering, RTS/Operations) + leaf Finance.
	folders, total, canRead, canWrite := s.PromptFolderSummary(admin, 2, 12)
	if !canRead || !canWrite {
		t.Fatalf("expected admin canRead=true canWrite=true, got %v %v", canRead, canWrite)
	}
	want := "Finance,RTS/Engineering,RTS/Operations"
	if got := strings.Join(folders, ","); got != want || total != 3 {
		t.Fatalf("unexpected admin folders: got=%q total=%d want=%q", got, total, want)
	}

	// Cap at 2 folders preserves total count and deterministic alphabetical order.
	capped, cappedTotal, _, _ := s.PromptFolderSummary(admin, 2, 2)
	if got := strings.Join(capped, ","); got != "Finance,RTS/Engineering" || cappedTotal != 3 {
		t.Fatalf("unexpected capped folders: got=%q total=%d", got, cappedTotal)
	}

	// Reader with no grants sees nothing.
	outsider := Principal{IdentityID: "outsider"}
	if f, _, cr, cw := s.PromptFolderSummary(outsider, 2, 12); cr || cw || len(f) != 0 {
		t.Fatalf("expected outsider no access, got folders=%v canRead=%v canWrite=%v", f, cr, cw)
	}

	// Grant reader Reader on RTS/Engineering only -> sees only RTS/Engineering, read-only.
	inspect := call(t, s, admin, "get_knowledgebase_access", map[string]any{"folder_path": "RTS/Engineering"})
	call(t, s, admin, "manage_knowledgebase_access", map[string]any{
		"action":               "grant",
		"folder_path":          "RTS/Engineering",
		"identity_id":          reader.IdentityID,
		"role":                 "Reader",
		"expected_acl_version": inspect["acl_version"],
		"request_id":           "grant-reader-eng",
	})
	rf, rtotal, rRead, rWrite := s.PromptFolderSummary(reader, 2, 12)
	if !rRead || rWrite || rtotal != 1 || strings.Join(rf, ",") != "RTS/Engineering" {
		t.Fatalf("unexpected reader summary: folders=%v total=%d canRead=%v canWrite=%v", rf, rtotal, rRead, rWrite)
	}
}
