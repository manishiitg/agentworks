//go:build linux

package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A sandboxed command gets its own /tmp: an empty tmpfs in a private mount
// namespace, with only the folders its policy grants under /tmp (its scratch,
// the browser socket folder) bound back in. Removing /tmp from the Landlock
// grant stopped file access, but Landlock does not govern connect() on
// pathname Unix sockets (no such right on kernel 7.0 / ABI 8), so the shared
// tmux server socket /tmp/tmux-<uid>/default stayed reachable and a sandboxed
// shell could read or type into other users' CLIs (PLAT-364, verified on server A
// 2026-09-28). In the command's own /tmp that socket does not exist.
// /proc/<pid>/root is no way around it: Landlock already denies a sandboxed
// process access to processes outside its domain.
//
// The workspace service creates the user and mount namespaces when it starts
// the launcher (Go cannot unshare a user namespace from a running,
// multi-threaded process), and only its own binary is allowed to by the
// host's AppArmor userns exception. The launcher receives CAP_SYS_ADMIN in
// that namespace only, uses it to mount, and clears it before exec.

// privateTmpDisabledEnv turns the private /tmp off (the command then sees the
// host /tmp, as before). For emergencies only.
const privateTmpDisabledEnv = "AGENTWORKS_SANDBOX_PRIVATE_TMP_DISABLED"

var privateTmpProbe struct {
	once   sync.Once
	ok     bool
	detail string
}

func privateTmpSysProcAttr() *syscall.SysProcAttr {
	uid, gid := os.Getuid(), os.Getgid()
	return &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: uid, HostID: uid, Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: gid, HostID: gid, Size: 1}},
		AmbientCaps: []uintptr{unix.CAP_SYS_ADMIN},
	}
}

// privateTmpAvailable reports, once per process, whether the launcher can
// start in its own namespaces here: it runs the real launcher with a private
// /tmp and /bin/true. Hosts that refuse (no userns permission) keep today's
// behaviour, and the sandbox health detail says so.
func privateTmpAvailable(runner string) bool {
	if strings.EqualFold(strings.TrimSpace(os.Getenv(privateTmpDisabledEnv)), "true") {
		return false
	}
	privateTmpProbe.once.Do(func() {
		// Once per process: the kernel's Landlock ABI decides which scopes a confined command could be given.
		if abi, abiErr := landlockABI(); abiErr != nil {
			log.Printf("[SANDBOX] landlock abi unavailable: %v", abiErr)
		} else {
			log.Printf("[SANDBOX] landlock abi=%d", abi)
		}
		err := runPrivateTmpProbe(runner)
		privateTmpProbe.ok = err == nil
		if err != nil {
			// Health detail names capabilities only, never paths.
			privateTmpProbe.detail = "private /tmp unavailable"
			log.Printf("[SANDBOX] private /tmp unavailable, commands see the host /tmp: %v", err)
		}
	})
	return privateTmpProbe.ok
}

func runPrivateTmpProbe(runner string) error {
	config, err := os.CreateTemp("", "agentworks-landlock-probe-*.json")
	if err != nil {
		return err
	}
	configPath := config.Name()
	defer os.Remove(configPath)
	if err := config.Chmod(0o600); err != nil {
		_ = config.Close()
		return err
	}
	if err := json.NewEncoder(config).Encode(LandlockPolicy{WorkDir: "/", PrivateTmp: true}); err != nil {
		_ = config.Close()
		return err
	}
	if err := config.Close(); err != nil {
		return err
	}
	cmd := exec.Command(runner, "--config", configPath, "--", "/bin/sh", "-c", "test ! -e /tmp/"+filepath.Base(configPath))
	cmd.Env = BuildSafeEnvironment()
	cmd.SysProcAttr = privateTmpSysProcAttr()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

type cliShellWrapProbeResult struct {
	ok     bool
	reason string
}

var (
	cliShellWrapProbeMu    sync.Mutex
	cliShellWrapProbeCache = map[string]cliShellWrapProbeResult{}
)

// CLILandlockShellWrapAvailable reports whether runner can enter its own
// user+mount namespaces for CLI ShellWrap / PrivateTmp / PrivatePTS. Confirmed
// results ("ok" or "userns_restricted") are cached per runner path; a probe
// timeout ("probe_timeout") is not cached so a transient spike fails closed
// without wedging the host permanently.
func CLILandlockShellWrapAvailable(runner string) (bool, string) {
	if strings.EqualFold(strings.TrimSpace(os.Getenv(privateTmpDisabledEnv)), "true") {
		return false, "disabled_by_env"
	}
	key := canonicalPath(runner)
	if key == "" {
		key = strings.TrimSpace(runner)
	}
	cliShellWrapProbeMu.Lock()
	if cached, ok := cliShellWrapProbeCache[key]; ok {
		cliShellWrapProbeMu.Unlock()
		return cached.ok, cached.reason
	}
	cliShellWrapProbeMu.Unlock()

	err := runCLIShellWrapProbe(key)
	if err != nil && errors.Is(err, context.DeadlineExceeded) {
		return false, "probe_timeout"
	}
	result := cliShellWrapProbeResult{ok: err == nil, reason: "ok"}
	if err != nil {
		result.reason = "userns_restricted"
	}
	cliShellWrapProbeMu.Lock()
	if cached, ok := cliShellWrapProbeCache[key]; ok {
		cliShellWrapProbeMu.Unlock()
		return cached.ok, cached.reason
	}
	cliShellWrapProbeCache[key] = result
	cliShellWrapProbeMu.Unlock()
	return result.ok, result.reason
}

func runCLIShellWrapProbe(runner string) error {
	config, err := os.CreateTemp("", "agentworks-cli-shellwrap-probe-*.json")
	if err != nil {
		return err
	}
	configPath := config.Name()
	defer os.Remove(configPath)
	if err := config.Chmod(0o600); err != nil {
		_ = config.Close()
		return err
	}
	probe := LandlockPolicy{
		WorkDir: "/",
		ShellWrap: &ShellWrap{
			Inner: LandlockPolicy{WorkDir: "/"},
		},
	}
	if err := json.NewEncoder(config).Encode(probe); err != nil {
		_ = config.Close()
		return err
	}
	if err := config.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, runner, "--config", configPath, "--", "/bin/true")
	cmd.Env = BuildSafeEnvironment()
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("CLI ShellWrap probe timed out: %w", context.DeadlineExceeded)
		}
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// enterPrivateTmp runs in the launcher, inside the namespaces the service
// created, before Landlock is applied.
func enterPrivateTmp(policy LandlockPolicy) error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}
	if err := maskDir("/tmp", "mode=1777", privateTmpKeepPaths(policy)); err != nil {
		return fmt.Errorf("mount private /tmp: %w", err)
	}
	rehomeSSHIncludes(sshIncludeDir)
	for _, root := range policy.PrivateRoots {
		root = filepath.Clean(root)
		if err := maskDir(root, "mode=0711", keepPathsUnder(policy, root)); err != nil {
			return fmt.Errorf("hide %s: %w", root, err)
		}
	}
	if err := applyReadOnlyOverlays(policy.ReadOnlyOverlays); err != nil {
		return err
	}
	if err := applyHiddenPaths(append(append([]string(nil), policy.HiddenPaths...), userManagerSockets()...)); err != nil {
		return err
	}
	if err := applyShellWrap(policy.ShellWrap); err != nil {
		return err
	}
	// The mount capability is for the steps above only.
	if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil {
		return fmt.Errorf("clear ambient capabilities: %w", err)
	}
	return nil
}

// sshIncludeDir holds the host's extra ssh settings, pulled in by /etc/ssh/ssh_config's Include line.
const sshIncludeDir = "/etc/ssh/ssh_config.d"

// rehomeSSHIncludes lets ssh and git over SSH work in the sandbox (#7992). ssh refuses an Included settings file
// unless root or the user owns it, and this user namespace maps only the user's own id, so root's files show as
// nobody's and every ssh stopped with "Bad owner or permissions". The folder gets a tmpfs the user owns, holding
// copies of the same files (symlinks followed), so ssh reads the same settings. Nothing changes on the host.
// It never stops the command: a failure is one line on stderr and ssh then fails as it did before.
//
// Keys carried with a chat moved online (#8053) are added here as one more setting naming them, so plain ssh uses
// them as git over SSH does.
func rehomeSSHIncludes(dir string) {
	carried := carriedSSHConfig(os.Getenv("HOME"))
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 && carried == "" {
		return
	}
	copies := map[string][]byte{}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue // a folder, or a file ssh could not read either
		}
		copies[entry.Name()] = data
	}
	if err := unix.Mount("tmpfs", dir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0755"); err != nil {
		fmt.Fprintf(os.Stderr, "agentworks sandbox: ssh settings in %s could not be prepared (%v); ssh may report bad permissions\n", dir, err)
		return
	}
	for name, data := range copies {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "agentworks sandbox: ssh setting %s could not be copied (%v)\n", name, err)
		}
	}
	if carried != "" {
		if err := os.WriteFile(filepath.Join(dir, carriedKeysConfigName), []byte(carried), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "agentworks sandbox: carried ssh keys could not be named (%v)\n", err)
		}
	}
}

// maskDir replaces what a folder shows with an empty tmpfs, keeping only the listed paths inside it: each is held
// open before the tmpfs hides it, recreated, and bound back onto itself. A missing path stays missing.
func maskDir(target, options string, keepPaths []string) error {
	type held struct {
		path string
		fd   int
		dir  bool
	}
	var keep []held
	for _, path := range keepPaths {
		fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			continue // a missing grant stays missing, as without the tmpfs
		}
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			_ = unix.Close(fd)
			continue
		}
		keep = append(keep, held{path: path, fd: fd, dir: st.Mode&unix.S_IFMT == unix.S_IFDIR})
	}
	if err := unix.Mount("tmpfs", target, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, options); err != nil {
		return err
	}
	for _, h := range keep {
		if h.dir {
			if err := os.MkdirAll(h.path, 0o700); err != nil {
				return fmt.Errorf("recreate %s: %w", h.path, err)
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
				return fmt.Errorf("recreate %s: %w", filepath.Dir(h.path), err)
			}
			f, err := os.OpenFile(h.path, os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return fmt.Errorf("recreate %s: %w", h.path, err)
			}
			_ = f.Close()
		}
		if err := unix.Mount(fmt.Sprintf("/proc/self/fd/%d", h.fd), h.path, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
			return fmt.Errorf("bind %s: %w", h.path, err)
		}
		_ = unix.Close(h.fd)
	}
	return nil
}

// privateTmpKeepPaths lists the policy paths under /tmp, outermost only.
func privateTmpKeepPaths(policy LandlockPolicy) []string {
	var extra []string
	if !policy.BrowserScoped {
		extra = append(extra, browserSocketDir)
	}
	return keepPathsUnder(policy, "/tmp", extra...)
}

// keepPathsUnder lists the policy paths (read, write, working folder, extra) strictly inside root, outermost only.
func keepPathsUnder(policy LandlockPolicy, root string, extra ...string) []string {
	root = filepath.Clean(root)
	candidates := append(append(append(append([]string{}, policy.ReadPaths...), policy.WritePaths...), policy.WorkDir), extra...)
	var under []string
	for _, path := range candidates {
		clean := filepath.Clean(path)
		if clean != root && strings.HasPrefix(clean, root+"/") {
			under = append(under, clean)
		}
	}
	sort.Slice(under, func(i, j int) bool { return len(under[i]) < len(under[j]) })
	var out []string
	for _, path := range under {
		covered := false
		for _, kept := range out {
			if path == kept || strings.HasPrefix(path, kept+"/") {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, path)
		}
	}
	return out
}

// applyReadOnlyOverlays bind-mounts each blocked-write path onto itself
// read-only, so writes, deletes and renames there fail even though Landlock
// grants write on the folder around it. The command cannot undo the mounts:
// it runs without CAP_SYS_ADMIN, and mounts made in a user namespace are
// locked to it. A path that vanished since the policy was built is skipped,
// as the mount-namespace backend does.
func applyReadOnlyOverlays(paths []string) error {
	for _, path := range paths {
		if err := unix.Mount(path, path, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return fmt.Errorf("protect %s: %w", path, err)
		}
		// A remount must keep the flags the kernel locked on the source
		// mount (nosuid, nodev, ...), or it is refused in a user namespace.
		var st unix.Statfs_t
		if err := unix.Statfs(path, &st); err != nil {
			return fmt.Errorf("protect %s: %w", path, err)
		}
		keep := uintptr(st.Flags) & (unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC | unix.MS_NOATIME | unix.MS_NODIRATIME | unix.MS_RELATIME)
		if err := unix.Mount("", path, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|keep, ""); err != nil {
			return fmt.Errorf("protect %s read-only: %w", path, err)
		}
	}
	return nil
}

// userManagerSockets are the account's own service manager's sockets. That manager runs outside Landlock: through it a
// confined command could start an unconfined one as the same account (systemd-run --user) and read what Landlock
// withholds, such as a running CLI's environment (PLAT-872-89). They are hidden from every confined command; the
// account's Docker socket beside them stays.
func userManagerSockets() []string {
	runtime := fmt.Sprintf("/run/user/%d", os.Getuid())
	return []string{filepath.Join(runtime, "bus"), filepath.Join(runtime, "systemd")}
}

// applyHiddenPaths mounts an empty placeholder (mode 000, read-only) over each blocked path, so the command can neither
// read nor change the real file or folder although Landlock grants the folder around it. The placeholders are made in
// the private /tmp and unlinked once mounted, so nothing the command can reach refers to them. A path that vanished
// since the policy was built is skipped, like a read-only overlay.
func applyHiddenPaths(paths []string) error {
	// Sort cleaned paths so parent directories precede descendants, and skip any
	// path already underneath a directory we just hid with a 0000 placeholder:
	// calling Lstat on a child inside a 0000 mount fails with EACCES (#6357).
	ordered := make([]string, 0, len(paths))
	for _, path := range paths {
		if cleaned := filepath.Clean(path); cleaned != "" && cleaned != "." {
			ordered = append(ordered, cleaned)
		}
	}
	sort.Strings(ordered)
	var hiddenDirs []string
	for i, path := range ordered {
		covered := false
		for _, dir := range hiddenDirs {
			if path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return fmt.Errorf("hide %s: %w", path, err)
		}
		source := filepath.Join("/tmp", fmt.Sprintf(".agentworks-hidden-%d", i))
		isDir := st.Mode&unix.S_IFMT == unix.S_IFDIR
		if isDir {
			if err := os.Mkdir(source, 0o000); err != nil {
				return fmt.Errorf("hide %s: %w", path, err)
			}
		} else {
			f, err := os.OpenFile(source, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o000)
			if err != nil {
				return fmt.Errorf("hide %s: %w", path, err)
			}
			_ = f.Close()
		}
		if err := unix.Mount(source, path, "", unix.MS_BIND, ""); err != nil {
			return fmt.Errorf("hide %s: %w", path, err)
		}
		var fs unix.Statfs_t
		if err := unix.Statfs(path, &fs); err != nil {
			return fmt.Errorf("hide %s: %w", path, err)
		}
		keep := uintptr(fs.Flags) & (unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC | unix.MS_NOATIME | unix.MS_NODIRATIME | unix.MS_RELATIME)
		if err := unix.Mount("", path, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|keep, ""); err != nil {
			return fmt.Errorf("hide %s read-only: %w", path, err)
		}
		if isDir {
			_ = os.Remove(source)
			hiddenDirs = append(hiddenDirs, path)
		} else {
			_ = unix.Unlink(source)
		}
	}
	return nil
}
