//go:build windows

package store

import (
	"errors"
	"fmt"
	"log"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func privateWindowsUser() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}

func privateWindowsSID(sid, user *windows.SID) bool {
	return sid != nil && (sid.Equals(user) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid))
}

func windowsACLError(op, reason string, err error) error {
	log.Printf("[VAULT] event=acl_refused op=%s reason=%s", op, reason)
	var code syscall.Errno
	if err != nil && errors.As(err, &code) {
		return fmt.Errorf("vault Windows ACL refused (%s, win32=%d): %w", reason, code, err)
	}
	if err != nil {
		return fmt.Errorf("vault Windows ACL refused (%s): %w", reason, err)
	}
	return fmt.Errorf("vault Windows ACL refused (%s)", reason)
}

func verifyOwner(path, op string, user *windows.SID) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return windowsACLError(op, "read_owner_failed", err)
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil {
		return windowsACLError(op, "parse_owner_failed", err)
	}
	if !privateWindowsSID(owner, user) {
		return windowsACLError(op, "unexpected_owner", nil)
	}
	return nil
}

func applyProtectedDACL(path, op, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return windowsACLError(op, "invalid_sddl", err)
	}
	defer runtime.KeepAlive(sd)
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return windowsACLError(op, "extract_dacl_failed", err)
	}
	err = windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		acl,
		nil,
	)
	if err != nil {
		return windowsACLError(op, "set_dacl_failed", err)
	}
	return nil
}

// ProtectPrivateDir sets a protected owner-only DACL (current user, SYSTEM,
// Administrators; no Users or Everyone ACEs) with object/container inheritance
// so Vault SQLite WAL/SHM/lock files inherit the same boundary.
func ProtectPrivateDir(path string) error {
	user, err := privateWindowsUser()
	if err != nil {
		return windowsACLError("dir", "current_user_failed", err)
	}
	if err := verifyOwner(path, "dir", user); err != nil {
		return err
	}
	sddl := "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + user.String() + ")"
	return applyProtectedDACL(path, "dir", sddl)
}

// ProtectPrivateFile sets a protected owner-only DACL (current user, SYSTEM,
// Administrators; no Users or Everyone ACEs) on a Vault data, key, or token file.
func ProtectPrivateFile(path string) error {
	user, err := privateWindowsUser()
	if err != nil {
		return windowsACLError("file", "current_user_failed", err)
	}
	if err := verifyOwner(path, "file", user); err != nil {
		return err
	}
	sddl := "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + user.String() + ")"
	return applyProtectedDACL(path, "file", sddl)
}

// CheckPrivateAccess verifies that path is owned by the current user, SYSTEM, or
// Administrators and has a non-null DACL containing no ACEs for other accounts
// (such as Users or Everyone).
func CheckPrivateAccess(path string) error {
	user, err := privateWindowsUser()
	if err != nil {
		return windowsACLError("check", "current_user_failed", err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return windowsACLError("check", "read_security_info_failed", err)
	}
	if sd == nil {
		return windowsACLError("check", "missing_security_descriptor", nil)
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil {
		return windowsACLError("check", "parse_owner_failed", err)
	}
	if !privateWindowsSID(owner, user) {
		return windowsACLError("check", "unexpected_owner", nil)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return windowsACLError("check", "read_dacl_failed", err)
	}
	if acl == nil {
		return windowsACLError("check", "null_dacl", nil)
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(acl, i, &ace); err != nil {
			return windowsACLError("check", "read_ace_failed", err)
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || uintptr(ace.Header.AceSize) < unsafe.Sizeof(*ace) {
			return windowsACLError("check", "unsupported_ace", nil)
		}
		if ace.Mask != 0 && !privateWindowsSID((*windows.SID)(unsafe.Pointer(&ace.SidStart)), user) {
			return windowsACLError("check", "non_owner_ace", nil)
		}
	}
	return nil
}
