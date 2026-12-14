//go:build linux

package security

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

const sshIncludesChildEnv = "AGENTWORKS_TEST_SSH_INCLUDES_DIR"

// #7992: in the sandbox's user namespace root's files show as nobody's, so ssh refused the host's Included settings
// ("Bad owner or permissions") and git over SSH failed in every online agent. After rehoming, the same settings are
// owned by the user with mode 0644, which ssh accepts.
func TestSSHIncludesAreOwnedByTheUserInTheSandbox(t *testing.T) {
	if dir := os.Getenv(sshIncludesChildEnv); dir != "" {
		runSSHIncludesChild(t, dir)
		return
	}
	target := ""
	for _, candidate := range []string{"/etc/os-release", "/etc/passwd"} {
		var st syscall.Stat_t
		if syscall.Stat(candidate, &st) == nil && st.Uid == 0 && st.Mode&syscall.S_IFMT == syscall.S_IFREG {
			target = candidate
			break
		}
	}
	if target == "" || os.Getuid() == 0 {
		t.Skip("needs a non-root test user and a root-owned file to point at")
	}
	dir := t.TempDir()
	if err := os.Symlink(target, filepath.Join(dir, "20-host.conf")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSSHIncludesAreOwnedByTheUserInTheSandbox$", "-test.v")
	cmd.Env = append(os.Environ(), sshIncludesChildEnv+"="+dir)
	cmd.SysProcAttr = privateTmpSysProcAttr()
	out, err := cmd.CombinedOutput()
	if err != nil && strings.Contains(err.Error(), "operation not permitted") {
		t.Skipf("user namespaces are not allowed for the test binary here: %v", err)
	}
	if err == nil && strings.Contains(string(out), "--- SKIP") {
		t.Skipf("child skipped:\n%s", out)
	}
	if err != nil || !strings.Contains(string(out), "--- PASS") {
		t.Fatalf("child: %v\n%s", err, out)
	}
}

func runSSHIncludesChild(t *testing.T, dir string) {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		t.Fatalf("make mounts private: %v", err)
	}
	path := filepath.Join(dir, "20-host.conf")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var before syscall.Stat_t
	if err := syscall.Stat(path, &before); err != nil {
		t.Fatal(err)
	}
	if int(before.Uid) == os.Getuid() {
		// The test user is the kernel's overflow id, the same id root's files show as here: nothing looks foreign.
		t.Skipf("test user uid %d is the overflow id; root's files do not look foreign to it", os.Getuid())
	}
	rehomeSSHIncludes(dir)
	var after syscall.Stat_t
	if err := syscall.Lstat(path, &after); err != nil {
		t.Fatal(err)
	}
	if int(after.Uid) != os.Getuid() || after.Mode&syscall.S_IFMT != syscall.S_IFREG || after.Mode&0o022 != 0 {
		t.Fatalf("after rehoming: uid=%d mode=%o, want own uid %d, a plain file, no group/other write", after.Uid, after.Mode, os.Getuid())
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("rehomed settings changed (err %v)", err)
	}
}
