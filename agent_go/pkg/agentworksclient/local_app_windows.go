//go:build windows

package agentworksclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const localAppWindowsPipePrefix = `\\.\pipe\agentworks-local-app-`

var windowsSIDPattern = regexp.MustCompile(`^S-1-5-\d+(?:-\d+)+$`)

// LocalAppWindowsPipeSDDL builds the protected owner-only DACL for the Windows
// local app named pipe: SYSTEM and the current user SID only (no Administrators,
// Users, Authenticated Users, Everyone, or Anonymous ACEs).
func LocalAppWindowsPipeSDDL(userSID string) (string, error) {
	if !windowsSIDPattern.MatchString(userSID) {
		return "", errors.New("invalid Windows user SID for local app pipe")
	}
	return "D:P(A;;GA;;;SY)(A;;GA;;;" + userSID + ")", nil
}

func localAppPipeNameFor(userSID, dir string) (string, error) {
	if !windowsSIDPattern.MatchString(userSID) {
		return "", errors.New("invalid Windows user SID for local app pipe")
	}
	sum := sha256.Sum256([]byte(userSID + "|" + strings.ToLower(filepath.Clean(dir))))
	return localAppWindowsPipePrefix + hex.EncodeToString(sum[:16]), nil
}

// LocalAppSocketPath returns the per-user Windows named pipe path for the local
// AgentWorks desktop app (\\.\pipe\agentworks-local-app-<hash>).
func LocalAppSocketPath() (string, error) {
	user, err := privateWindowsUser()
	if err != nil {
		return "", err
	}
	dir, err := localAppDir()
	if err != nil {
		return "", err
	}
	return localAppPipeNameFor(user.String(), dir)
}

// windowsLocalAppOwnerAllowed accepts only the current user SID or SYSTEM.
// Administrators (BA) and other accounts are explicitly refused.
func windowsLocalAppOwnerAllowed(owner, current *windows.SID) bool {
	return owner != nil && current != nil && (owner.Equals(current) || owner.IsWellKnown(windows.WinLocalSystemSid))
}

// verifyLocalAppPipeServer checks both the named pipe object owner and the
// server process owner before sending any request.
func verifyLocalAppPipeServer(conn net.Conn) error {
	file, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("cannot inspect the AgentWorks app pipe")
	}
	current, err := privateWindowsUser()
	if err != nil {
		return fmt.Errorf("cannot resolve current Windows user: %w", err)
	}
	handle := windows.Handle(file.Fd())
	sd, err := windows.GetSecurityInfo(handle, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("cannot verify the AgentWorks app pipe owner: %w", err)
	}
	if sd == nil {
		return errors.New("unexpected_pipe_owner: AgentWorks app pipe has no security descriptor")
	}
	defer runtime.KeepAlive(sd)
	pipeOwner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("cannot read the AgentWorks app pipe owner: %w", err)
	}
	if !windowsLocalAppOwnerAllowed(pipeOwner, current) {
		return errors.New("unexpected_pipe_owner: the AgentWorks app pipe belongs to another Windows account")
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(handle, &pid); err != nil {
		return fmt.Errorf("cannot verify the AgentWorks app pipe server process: %w", err)
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		// Standard users cannot open a SYSTEM process handle; kernel-verified
		// pipe object owner == SYSTEM above is authoritative for that case.
		if pipeOwner.IsWellKnown(windows.WinLocalSystemSid) && errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return nil
		}
		return fmt.Errorf("cannot inspect the AgentWorks app pipe server process: %w", err)
	}
	defer windows.CloseHandle(proc)
	var token windows.Token
	if err = windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("cannot inspect the AgentWorks app pipe server token: %w", err)
	}
	defer token.Close()
	procUser, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	if !windowsLocalAppOwnerAllowed(procUser.User.Sid, current) {
		return errors.New("unexpected_pipe_owner: the AgentWorks app pipe server runs as another Windows account")
	}
	return nil
}

func dialLocalApp(ctx context.Context) (net.Conn, error) {
	pipe, err := LocalAppSocketPath()
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(pipe, `\\.\pipe\`) {
		return nil, errors.New("refusing non-local AgentWorks app pipe path")
	}
	conn, err := winio.DialPipeAccessImpLevel(ctx, pipe, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
	if err != nil {
		return nil, fmt.Errorf("Open the AgentWorks app to connect this chat locally (%w)", err)
	}
	if err = verifyLocalAppPipeServer(conn); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func localAppReady() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := dialLocalApp(ctx)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}
