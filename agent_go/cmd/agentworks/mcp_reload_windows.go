package main

import (
	"errors"
	"io"
	"os"
)

// Windows cannot replace a running process in place; the chat's MCP process
// keeps its program until the chat reconnects.
func reloadableStdin(io.Reader) (*os.File, bool) { return nil, false }

func execMCPReload(string, []string) error {
	return errors.New("reloading in place is not supported on Windows")
}
