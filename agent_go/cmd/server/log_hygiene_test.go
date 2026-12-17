package server

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestLogOpaqueUserID(t *testing.T) {
	if got := logOpaqueUserID(""); got != "-" {
		t.Fatalf("empty ID = %q, want -", got)
	}
	if got := logOpaqueUserID("user-opaque-123"); got != "user-opaque-123" {
		t.Fatalf("opaque ID = %q, want user-opaque-123", got)
	}
	email := "teammate@example.com"
	hashed := logOpaqueUserID(email)
	if hashed == "" || hashed == "-" || strings.Contains(hashed, "@") || strings.Contains(hashed, "example.com") {
		t.Fatalf("email-shaped ID leaked or invalid: %q", hashed)
	}
	if again := logOpaqueUserID(email); again != hashed {
		t.Fatalf("expected stable hash for email-shaped ID, got %q then %q", hashed, again)
	}
}

func TestLogVaultMeCompanyKeysDeduplicatesByOpaqueUser(t *testing.T) {
	emailUser := "vault-user@example.com"
	opaqueUser := logOpaqueUserID(emailUser)
	key := "vault_me_company_keys|" + opaqueUser
	logOnChangeLast.Delete(key)
	t.Cleanup(func() { logOnChangeLast.Delete(key) })

	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })

	logVaultMeCompanyKeys(emailUser, 2)
	logVaultMeCompanyKeys(emailUser, 2)
	logVaultMeCompanyKeys(emailUser, 2)

	out := buf.String()
	if strings.Contains(out, "example.com") || strings.Contains(out, "@") {
		t.Fatalf("log leaked email address:\n%s", out)
	}
	if got := strings.Count(out, "[VAULT_ME] user="+opaqueUser+" company_keys=2"); got != 1 {
		t.Fatalf("expected 1 deduplicated log line, got %d:\n%s", got, out)
	}

	// Count change logs immediately.
	logVaultMeCompanyKeys(emailUser, 3)
	if got := strings.Count(buf.String(), "[VAULT_ME] user="+opaqueUser+" company_keys=3"); got != 1 {
		t.Fatalf("expected count change to log immediately, got %d:\n%s", got, buf.String())
	}
}

func TestWorkspaceProxyDenyReasonCodes(t *testing.T) {
	cases := []struct {
		detail string
		want   string
	}{
		{"server-only route", "server_only_route"},
		{"url path", "cross_user_url_path"},
		{"url path: This project setup is locked by the owner.", "policy_url_path"},
		{"query param folder", "cross_user_query_param"},
		{"query param path: Folder is read-only", "policy_query_param"},
		{"whole workspace: Only owners can list root", "policy_whole_workspace"},
		{"request body too large to inspect", "body_too_large"},
		{"request body could not be read", "body_unreadable"},
		{"request body is not valid JSON", "invalid_json"},
		{"request body is not valid multipart", "invalid_multipart"},
		{"request body field reserved for the server", "server_only_body_field"},
		{"request body path", "cross_user_body_path"},
		{"request body path: Protected file", "policy_body_path"},
		{"multipart form path", "cross_user_multipart_path"},
		{"multipart form path: Protected upload folder", "policy_multipart_path"},
		{"uploaded file", "cross_user_upload_file"},
		{"uploaded file: Cannot overwrite settings", "policy_upload_file"},
		{"unexpected free text with owner@example.com", "access_denied"},
	}
	for _, tc := range cases {
		got := workspaceProxyDenyReason(tc.detail)
		if got != tc.want {
			t.Errorf("workspaceProxyDenyReason(%q) = %q, want %q", tc.detail, got, tc.want)
		}
		if strings.ContainsAny(got, " @:/\r\n") {
			t.Errorf("reason code %q must be a safe token", got)
		}
	}
}
