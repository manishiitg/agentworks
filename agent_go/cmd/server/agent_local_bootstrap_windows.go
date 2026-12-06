//go:build windows

package server

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strings"

	"github.com/Microsoft/go-winio"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"golang.org/x/sys/windows"
)

type localAppWindowsListener struct {
	net.Listener
}

func (l *localAppWindowsListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	logOnChange("local_bootstrap|allow|windows", "[AGENTBRIDGE] event=local_bootstrap_allow os=windows owner=%s", GetDefaultUserID())
	return conn, nil
}

func isWindowsPipeExistsError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_PIPE_BUSY) ||
		errors.Is(err, windows.ERROR_ALREADY_EXISTS) ||
		errors.Is(err, os.ErrExist)
}

func listenLocalAgentSocket(pipePath string) (net.Listener, error) {
	if !strings.HasPrefix(pipePath, `\\.\pipe\`) {
		log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=windows reason=invalid_pipe_path")
		return nil, fmt.Errorf("local app pipe path must start with \\\\.\\pipe\\")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=windows reason=current_user_failed")
		return nil, err
	}
	sddl, err := agentworksclient.LocalAppWindowsPipeSDDL(user.User.Sid.String())
	if err != nil {
		log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=windows reason=sddl_failed")
		return nil, err
	}
	// go-winio ListenPipe sets FILE_PIPE_REJECT_REMOTE_CLIENTS and uses
	// FILE_CREATE on the first handle, failing closed if the pipe already exists.
	listener, err := winio.ListenPipe(pipePath, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    64 << 10,
		OutputBufferSize:   64 << 10,
	})
	if err != nil {
		if isWindowsPipeExistsError(err) {
			log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=windows reason=pipe_already_exists")
			return nil, fmt.Errorf("pipe_already_exists: local app pipe %s is already owned by another process (%w)", pipePath, err)
		}
		log.Printf("[AGENTBRIDGE] event=local_bootstrap_refused os=windows reason=listen_failed")
		return nil, err
	}
	return &localAppWindowsListener{Listener: listener}, nil
}
