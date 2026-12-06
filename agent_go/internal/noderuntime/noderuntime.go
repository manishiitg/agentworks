// Package noderuntime gives a local AgentWorks install its own Node.js when the
// computer has none. Coding SDKs, Computer use, npx skills and npm-installed
// coding CLIs all need Node; a fresh laptop often lacks it, and asking
// non-technical people to install it (or to manage nvm) is the wrong first step.
//
// The current Node LTS is downloaded over HTTPS from nodejs.org into the app's
// state folder, checked against the release's published SHA-256 list, and its
// binary folder is put first on this process's PATH so every child process
// finds it. A Node already on the computer is always used as it is.
package noderuntime

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// distBase is the Node.js release server; tests point it at a local TLS server.
var distBase = "https://nodejs.org/dist"

// Package-level hooks for deterministic cross-platform tests.
var (
	hostOS     = runtime.GOOS
	hostArch   = runtime.GOARCH
	httpClient = http.DefaultClient
)

// Runtime is one private Node.js folder: <root>/<version>/ with <root>/current
// pointing at the active version (or holding the active version directly on Windows).
type Runtime struct {
	root string
	mu   sync.Mutex
}

var (
	defaultMu sync.RWMutex
	defaultRT *Runtime
)

// SetDefault installs the runtime that EnsureDefault uses. Servers leave it
// unset: their Node comes from the host setup.
func SetDefault(rt *Runtime) {
	defaultMu.Lock()
	defaultRT = rt
	defaultMu.Unlock()
}

// EnsureDefault makes node, npm and npx available when a default runtime is
// set; without one it does nothing.
func EnsureDefault(ctx context.Context) error {
	defaultMu.RLock()
	rt := defaultRT
	defaultMu.RUnlock()
	if rt == nil {
		return nil
	}
	return rt.Ensure(ctx)
}

// DefaultDir is the folder of the default runtime's private Node.js, or "" when
// none is set. Sandboxed coding programs read it to start Node (the Mac app keeps
// it inside its own closed state folder).
func DefaultDir() string {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	if defaultRT == nil {
		return ""
	}
	return defaultRT.root
}

// New returns the runtime kept under root (for example <state>/node).
func New(root string) *Runtime { return &Runtime{root: root} }

func (r *Runtime) binDir() string {
	if hostOS == "windows" {
		// Official Windows Node.js zips place node.exe, npm.cmd and npx.cmd at the root.
		return filepath.Join(r.root, "current")
	}
	return filepath.Join(r.root, "current", "bin")
}

func nodeBinaryName() string {
	if hostOS == "windows" {
		return "node.exe"
	}
	return "node"
}

// Activate puts an already installed private Node first on PATH. It reports
// whether one was found.
func (r *Runtime) Activate() bool {
	bin := r.binDir()
	if _, err := os.Stat(filepath.Join(bin, nodeBinaryName())); err != nil {
		return false
	}
	path := os.Getenv("PATH")
	for _, dir := range filepath.SplitList(path) {
		if dir == bin {
			return true
		}
	}
	_ = os.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	return true
}

// Ensure leaves an existing Node alone; otherwise it installs the current LTS
// once and activates it.
func (r *Runtime) Ensure(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if available() {
		return nil
	}
	if r.Activate() && available() {
		return nil
	}
	if err := r.install(ctx); err != nil {
		return fmt.Errorf("AgentWorks could not set up Node.js (%v). Check the internet connection and try again, or install Node.js from nodejs.org", err)
	}
	if !r.Activate() || !available() {
		return errors.New("AgentWorks set up Node.js but cannot start it. Install Node.js from nodejs.org and try again")
	}
	return nil
}

func available() bool {
	for _, name := range []string{"node", "npm", "npx"} {
		if _, err := exec.LookPath(name); err != nil {
			return false
		}
	}
	return true
}

func platform() (string, error) {
	osName := map[string]string{"darwin": "darwin", "linux": "linux", "windows": "win"}[hostOS]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[hostArch]
	if osName == "" || arch == "" {
		log.Printf("[NODERUNTIME] event=download_refused os=%s arch=%s reason=unsupported_platform", hostOS, hostArch)
		return "", fmt.Errorf("no Node.js download for %s/%s", hostOS, hostArch)
	}
	return osName + "-" + arch, nil
}

func archiveExtension() string {
	if hostOS == "windows" {
		return ".zip"
	}
	return ".tar.gz"
}

func (r *Runtime) install(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	plat, err := platform()
	if err != nil {
		return err
	}
	version, err := latestLTS(ctx)
	if err != nil {
		return err
	}
	ext := archiveExtension()
	name := "node-" + version + "-" + plat
	file := name + ext
	want, err := publishedSHA256(ctx, version, file)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.root, 0o755); err != nil {
		return err
	}
	archive, err := os.CreateTemp(r.root, "download-*"+ext)
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	sum := sha256.New()
	if err := fetch(ctx, distBase+"/"+version+"/"+file, io.MultiWriter(archive, sum)); err != nil {
		return err
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != want {
		log.Printf("[NODERUNTIME] event=download_refused file=%s reason=sha256_mismatch", file)
		return fmt.Errorf("download of %s did not match its published checksum", file)
	}
	info, err := archive.Stat()
	if err != nil {
		return err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(r.root, "extract-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if ext == ".zip" {
		if err := extractZip(archive, info.Size(), name, staging); err != nil {
			return err
		}
	} else {
		if err := extract(archive, name, staging); err != nil {
			return err
		}
	}
	if hostOS == "windows" {
		// Windows unprivileged accounts cannot create symlinks without Developer Mode.
		// Swap staging directly into <root>/current via atomic directory rename.
		current := filepath.Join(r.root, "current")
		prev := filepath.Join(r.root, "current.prev")
		_ = os.RemoveAll(prev)
		hadCurrent := false
		if _, statErr := os.Stat(current); statErr == nil {
			if err := os.Rename(current, prev); err != nil {
				return err
			}
			hadCurrent = true
		}
		if err := os.Rename(staging, current); err != nil {
			if hadCurrent {
				_ = os.Rename(prev, current)
			}
			return err
		}
		_ = os.RemoveAll(prev)
		return nil
	}
	final := filepath.Join(r.root, version)
	_ = os.RemoveAll(final)
	if err := os.Rename(staging, final); err != nil {
		return err
	}
	link := filepath.Join(r.root, "current.tmp")
	_ = os.Remove(link)
	if err := os.Symlink(version, link); err != nil {
		return err
	}
	return os.Rename(link, filepath.Join(r.root, "current"))
}

func latestLTS(ctx context.Context) (string, error) {
	var body strings.Builder
	if err := fetch(ctx, distBase+"/index.json", &body); err != nil {
		return "", err
	}
	var releases []struct {
		Version string `json:"version"`
		LTS     any    `json:"lts"`
	}
	if err := json.Unmarshal([]byte(body.String()), &releases); err != nil {
		return "", fmt.Errorf("read the Node.js release list: %w", err)
	}
	for _, release := range releases {
		if lts, ok := release.LTS.(string); ok && lts != "" && strings.HasPrefix(release.Version, "v") {
			return release.Version, nil
		}
	}
	return "", errors.New("the Node.js release list has no LTS version")
}

func publishedSHA256(ctx context.Context, version, file string) (string, error) {
	var body strings.Builder
	if err := fetch(ctx, distBase+"/"+version+"/SHASUMS256.txt", &body); err != nil {
		return "", err
	}
	scanner := bufio.NewScanner(strings.NewReader(body.String()))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && fields[1] == file && len(fields[0]) == 64 {
			return strings.ToLower(fields[0]), nil
		}
	}
	log.Printf("[NODERUNTIME] event=download_refused file=%s reason=checksum_missing", file)
	return "", fmt.Errorf("no published checksum for %s", file)
}

func fetch(ctx context.Context, rawURL string, dst io.Writer) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		log.Printf("[NODERUNTIME] event=download_refused reason=non_https_url")
		return fmt.Errorf("refusing non-HTTPS Node.js download URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	baseClient := httpClient
	if baseClient == nil {
		baseClient = http.DefaultClient
	}
	client := *baseClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !strings.EqualFold(next.URL.Scheme, "https") {
			log.Printf("[NODERUNTIME] event=download_refused reason=non_https_redirect")
			return errors.New("refusing non-HTTPS Node.js redirect")
		}
		if len(via) >= 10 {
			log.Printf("[NODERUNTIME] event=download_refused reason=too_many_redirects")
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("[NODERUNTIME] event=download_refused status=%d reason=http_status", resp.StatusCode)
		return fmt.Errorf("%s returned %s", rawURL, resp.Status)
	}
	_, err = io.Copy(dst, resp.Body)
	return err
}

// extractZip unpacks a Windows Node.js .zip release archive, dropping its top
// folder (name). Entries outside that folder, symlinks, or path traversals are refused.
func extractZip(r io.ReaderAt, size int64, name, dest string) error {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		log.Printf("[NODERUNTIME] event=extract_refused reason=invalid_zip")
		return err
	}
	for _, f := range zr.File {
		cleaned := filepath.ToSlash(filepath.Clean(f.Name))
		rel, ok := strings.CutPrefix(cleaned, name)
		rel = strings.TrimPrefix(rel, "/")
		if !ok || rel == "" {
			if ok && f.FileInfo().IsDir() {
				continue
			}
			log.Printf("[NODERUNTIME] event=extract_refused reason=unexpected_archive_entry")
			return fmt.Errorf("unexpected archive entry %q", f.Name)
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if !within(dest, target) {
			log.Printf("[NODERUNTIME] event=extract_refused reason=path_traversal")
			return fmt.Errorf("archive entry %q leaves the install folder", f.Name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			log.Printf("[NODERUNTIME] event=extract_refused reason=zip_symlink_unsupported")
			return fmt.Errorf("archive entry %q is an unsupported zip symlink", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode&0o755|0o600)
		if err != nil {
			rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// extract unpacks the release archive, dropping its top folder (name). Entries
// outside that folder, or links pointing out of the destination, are refused.
func extract(r io.Reader, name, dest string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := strings.CutPrefix(filepath.ToSlash(filepath.Clean(header.Name)), name)
		rel = strings.TrimPrefix(rel, "/")
		if !ok || rel == "" {
			if ok && header.Typeflag == tar.TypeDir {
				continue
			}
			log.Printf("[NODERUNTIME] event=extract_refused reason=unexpected_archive_entry")
			return fmt.Errorf("unexpected archive entry %q", header.Name)
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if !within(dest, target) {
			log.Printf("[NODERUNTIME] event=extract_refused reason=path_traversal")
			return fmt.Errorf("archive entry %q leaves the install folder", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(header.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(header.Linkname) || !within(dest, filepath.Join(filepath.Dir(target), header.Linkname)) {
				log.Printf("[NODERUNTIME] event=extract_refused reason=symlink_escape")
				return fmt.Errorf("archive link %q leaves the install folder", header.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(header.Linkname, target); err != nil {
				return err
			}
		default:
			// Release archives hold only folders, files and links.
		}
	}
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
