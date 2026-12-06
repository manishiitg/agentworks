//go:build windows

package agentworksclient

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestLocalAppWindowsSDDLAndOwnerCheck(t *testing.T) {
	sid := "S-1-5-21-100-200-300-1001"
	sddl, err := LocalAppWindowsPipeSDDL(sid)
	if err != nil {
		t.Fatalf("LocalAppWindowsPipeSDDL: %v", err)
	}
	if sddl != "D:P(A;;GA;;;SY)(A;;GA;;;S-1-5-21-100-200-300-1001)" {
		t.Fatalf("unexpected SDDL: %q", sddl)
	}
	for _, forbidden := range []string{"BA", "BU", "WD", "AU", "AN"} {
		if strings.Contains(sddl, ";;;"+forbidden+")") {
			t.Fatalf("SDDL %q must not contain %s ACE", sddl, forbidden)
		}
	}
	if _, err := LocalAppWindowsPipeSDDL("bad-sid"); err == nil {
		t.Fatal("expected invalid SID to be rejected")
	}

	pipe, err := localAppPipeNameFor(sid, `C:\Users\example\AppData\Roaming\agentworks\local-app`)
	if err != nil {
		t.Fatalf("localAppPipeNameFor: %v", err)
	}
	if !strings.HasPrefix(pipe, `\\.\pipe\agentworks-local-app-`) {
		t.Fatalf("unexpected pipe name: %q", pipe)
	}

	current, err := privateWindowsUser()
	if err != nil {
		t.Fatalf("privateWindowsUser: %v", err)
	}
	sysSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	baSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	usersSID, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	worldSID, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}

	if !windowsLocalAppOwnerAllowed(current, current) {
		t.Fatal("expected current user SID to be allowed")
	}
	if !windowsLocalAppOwnerAllowed(sysSID, current) {
		t.Fatal("expected SYSTEM SID to be allowed")
	}
	if windowsLocalAppOwnerAllowed(baSID, current) {
		t.Fatal("Administrators (BA) SID must NOT be allowed")
	}
	if windowsLocalAppOwnerAllowed(usersSID, current) {
		t.Fatal("Users SID must NOT be allowed")
	}
	if windowsLocalAppOwnerAllowed(worldSID, current) {
		t.Fatal("Everyone SID must NOT be allowed")
	}
}
