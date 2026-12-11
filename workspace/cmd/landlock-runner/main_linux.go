//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"runtime"

	"github.com/manishiitg/coding-agent-loop/workspace/browserreap"
	"github.com/manishiitg/coding-agent-loop/workspace/security"
)

func main() {
	// Landlock restricts the calling thread, and the command inherits that thread's domain on exec: keep both on one
	// OS thread.
	runtime.LockOSThread()
	// Started under a shell's name inside a wrapped command (PLAT-872-84): the shell wrapper.
	if security.WrappedShellInvocation(os.Args[0]) {
		if err := security.RunWrappedShell(os.Args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(126)
		}
		return
	}
	// `landlock-runner reap-browser-helpers`: clean up this account's own leftover agent-browser helpers (orphans and
	// stale files only). The platform runs it as each slot (PLAT-685); it touches nothing another account owns.
	if len(os.Args) == 2 && os.Args[1] == security.ReapBrowserHelpersArg {
		if os.Getuid() == 0 {
			fmt.Fprintln(os.Stderr, "refused: not run as root")
			os.Exit(2)
		}
		done, err := browserreap.ReapOwnLeftovers(browserreap.DefaultDirs())
		for _, line := range done {
			fmt.Println(line)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// `landlock-runner repair-git-modes`: give this account's group back its own bits on the account's files in the
	// .git trees under the current folder. The platform runs it as the Crew owner's slot, once per Crew.
	if len(os.Args) == 2 && os.Args[1] == security.RepairGitModesArg {
		if os.Getuid() == 0 {
			fmt.Fprintln(os.Stderr, "refused: not run as root")
			os.Exit(2)
		}
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		n, err := security.RepairOwnGitModes(cwd)
		fmt.Printf("files=%d\n", n)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// `landlock-runner remove-chat-runtime`: remove the deleted chat's runtime folder this was started in
	// (<state>/cli-runtimes/v1/.deleted-<digest>-<time>; any other folder is refused). The platform runs it as the
	// slot that owns the folder when the chat is deleted (#7108).
	if len(os.Args) == 2 && os.Args[1] == security.RemoveChatRuntimeArg {
		if os.Getuid() == 0 {
			fmt.Fprintln(os.Stderr, "refused: not run as root")
			os.Exit(2)
		}
		cwd, err := os.Getwd()
		if err == nil {
			err = security.RemoveOwnChatRuntime(cwd)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("removed=true")
		return
	}
	configPath := flag.String("config", "", "path to a Landlock policy")
	flag.Parse()
	if *configPath == "" || flag.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "SANDBOX_UNAVAILABLE: usage: landlock-runner --config <path> -- <command> [args...]")
		os.Exit(125)
	}
	config, err := os.Open(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "SANDBOX_UNAVAILABLE: read Landlock policy: %v\n", err)
		os.Exit(125)
	}
	var policy security.LandlockPolicy
	// A field this launcher does not know is a rule it would silently not enforce (an older launcher ignored hidden_paths and a
	// blocked file stayed readable): refuse the policy instead.
	decoder := json.NewDecoder(config)
	decoder.DisallowUnknownFields()
	err = decoder.Decode(&policy)
	_ = config.Close()
	if *configPath == "/proc/self/fd/3" {
		_ = unix.Close(3)
	}
	_ = os.Remove(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "SANDBOX_UNAVAILABLE: decode Landlock policy: %v\n", err)
		os.Exit(125)
	}
	if err := security.RunLandlockLauncher(policy, flag.Args()); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(125)
	}
}
