package musecli

import (
	"os"
	"testing"
)

// tmux runs every pane command through $SHELL, falling back to the account's
// login shell. The build host runs tests as an account whose login shell is
// nologin, so each real tmux pane exited at once and its server quit. Give
// tests the ordinary shell a person or the product account has.
func TestMain(m *testing.M) {
	if os.Getenv("SHELL") == "" {
		_ = os.Setenv("SHELL", "/bin/sh")
	}
	os.Exit(m.Run())
}
