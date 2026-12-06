//go:build !windows

package store

import (
	"fmt"
	"log"
	"os"
)

// ProtectPrivateDir enforces owner-only directory permissions (0700).
func ProtectPrivateDir(path string) error {
	if err := os.Chmod(path, 0o700); err != nil {
		log.Printf("[VAULT] event=acl_refused op=dir reason=chmod_failed")
		return err
	}
	return nil
}

// ProtectPrivateFile enforces owner-only file permissions (0600).
func ProtectPrivateFile(path string) error {
	if err := os.Chmod(path, 0o600); err != nil {
		log.Printf("[VAULT] event=acl_refused op=file reason=chmod_failed")
		return err
	}
	return nil
}

// CheckPrivateAccess verifies that no group or world permission bits are set.
func CheckPrivateAccess(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		log.Printf("[VAULT] event=acl_refused op=check reason=stat_failed")
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		log.Printf("[VAULT] event=acl_refused op=check reason=permissive_mode")
		return fmt.Errorf("vault path has permissive mode %04o", info.Mode().Perm())
	}
	return nil
}
