//go:build linux

package security

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/slots"
)

// RemoveChatRuntimeArg is the Landlock launcher's subcommand that removes the deleted chat's runtime folder it is
// started in (GitHub #7108).
const RemoveChatRuntimeArg = "remove-chat-runtime"

// deletedChatRuntime is the name the server gives a deleted chat's runtime folder before removing it.
var deletedChatRuntime = regexp.MustCompile(`^\.deleted-[0-9a-f]{64}-[0-9]+$`)

// IsDeletedChatRuntime reports whether dir is a deleted chat's runtime folder: <state>/cli-runtimes/v1/.deleted-<digest>-<time>,
// a real folder (not a symlink). Nothing else may be removed by RemoveOwnChatRuntime.
func IsDeletedChatRuntime(dir string) bool {
	dir = filepath.Clean(dir)
	v1 := filepath.Dir(dir)
	if !filepath.IsAbs(dir) || !deletedChatRuntime.MatchString(filepath.Base(dir)) || filepath.Base(v1) != "v1" || filepath.Base(filepath.Dir(v1)) != "cli-runtimes" {
		return false
	}
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir()
}

// RemoveOwnChatRuntime removes a deleted chat's runtime folder as far as the calling account can: as a slot account,
// the files and folders its CLI wrote. It refuses any other folder.
func RemoveOwnChatRuntime(dir string) error {
	if !IsDeletedChatRuntime(dir) {
		return fmt.Errorf("refused: not a deleted chat's runtime folder")
	}
	return os.RemoveAll(dir)
}

// RemoveSlotChatRuntime runs RemoveOwnChatRuntime as slot in dir, through slotctl and the slot's Landlock launcher
// (already on slotctl's allow-list, and slotctl only starts it in a folder its allow-list names).
func RemoveSlotChatRuntime(ctx context.Context, slot, dir string) error {
	if !IsDeletedChatRuntime(dir) {
		return fmt.Errorf("refused: not a deleted chat's runtime folder")
	}
	runner, err := landlockRunnerPath()
	if err != nil {
		return err
	}
	home := slots.HomeOf(slot)
	if home == "" {
		home = "/"
	}
	cmd := exec.CommandContext(ctx, runner, RemoveChatRuntimeArg)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home}
	wrapped, err := slots.WrapCommand(ctx, cmd, slot)
	if err != nil {
		return err
	}
	wrapped.Dir = "/"
	if out, runErr := wrapped.CombinedOutput(); runErr != nil {
		return fmt.Errorf("slot pass failed: %v: %s", runErr, strings.TrimSpace(string(out)))
	}
	return nil
}
