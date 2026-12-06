package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrivateACLProtectsVaultStateAndKeyFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault-state")
	dbPath := filepath.Join(dir, "vault.db")
	keyPath := filepath.Join(dir, "vault.db.key")

	st, err := NewSQLiteStoreWithKey(dbPath, keyPath)
	if err != nil {
		t.Fatalf("NewSQLiteStoreWithKey failed: %v", err)
	}
	defer st.Close()

	for _, target := range []string{dir, dbPath, keyPath, dbPath + ".lock"} {
		if err := CheckPrivateAccess(target); err != nil {
			t.Errorf("CheckPrivateAccess(%q) failed: %v", target, err)
		}
	}

	if runtime.GOOS != "windows" {
		loose := filepath.Join(dir, "loose.txt")
		if err := os.WriteFile(loose, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(loose, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := CheckPrivateAccess(loose); err == nil {
			t.Fatal("expected CheckPrivateAccess to reject 0644 file")
		}
		if err := ProtectPrivateFile(loose); err != nil {
			t.Fatalf("ProtectPrivateFile failed: %v", err)
		}
		if err := CheckPrivateAccess(loose); err != nil {
			t.Fatalf("CheckPrivateAccess after ProtectPrivateFile failed: %v", err)
		}
	}
}
