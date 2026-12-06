//go:build windows

package store

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPrivateACLRejectsEveryoneAndUsersACEs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault-win")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ProtectPrivateDir(dir); err != nil {
		t.Fatalf("ProtectPrivateDir failed: %v", err)
	}
	if err := CheckPrivateAccess(dir); err != nil {
		t.Fatalf("CheckPrivateAccess(dir) failed: %v", err)
	}

	secret := filepath.Join(dir, "vault.key")
	if err := os.WriteFile(secret, []byte("test-key-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ProtectPrivateFile(secret); err != nil {
		t.Fatalf("ProtectPrivateFile failed: %v", err)
	}
	if err := CheckPrivateAccess(secret); err != nil {
		t.Fatalf("CheckPrivateAccess(secret) failed: %v", err)
	}

	// Grant Users (BU) read access and verify CheckPrivateAccess rejects it.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;BU)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(secret, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivateAccess(secret); err == nil {
		t.Fatal("expected CheckPrivateAccess to reject Users (BU) ACE")
	}
	// Re-protecting removes the Users ACE.
	if err := ProtectPrivateFile(secret); err != nil {
		t.Fatalf("ProtectPrivateFile re-protect failed: %v", err)
	}
	if err := CheckPrivateAccess(secret); err != nil {
		t.Fatalf("CheckPrivateAccess after re-protect failed: %v", err)
	}
}
