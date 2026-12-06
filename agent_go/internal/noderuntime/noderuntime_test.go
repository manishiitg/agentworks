package noderuntime

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A private Node is installed only when the download matches the release's
// published SHA-256 over HTTPS; a matching one lands first on PATH with its npm/npx links.
func TestInstallChecksPublishedChecksumAndActivates(t *testing.T) {
	origOS, origArch := hostOS, hostArch
	t.Cleanup(func() { hostOS, hostArch = origOS, origArch })
	hostOS, hostArch = "linux", "amd64"

	plat, err := platform()
	if err != nil {
		t.Fatal(err)
	}
	name := "node-v1.2.3-" + plat
	archive := tarball(t, name)
	for _, tc := range []struct {
		name     string
		checksum string
		wantErr  bool
	}{
		{"matching checksum installs", sha(archive), false},
		{"tampered download is refused", sha([]byte("other")), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/index.json":
					_, _ = w.Write([]byte(`[{"version":"v1.3.0","lts":false},{"version":"v1.2.3","lts":"Test"}]`))
				case "/v1.2.3/SHASUMS256.txt":
					_, _ = w.Write([]byte(tc.checksum + "  " + name + ".tar.gz\n"))
				case "/v1.2.3/" + name + ".tar.gz":
					_, _ = w.Write(archive)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			oldBase, oldClient := distBase, httpClient
			distBase, httpClient = srv.URL, srv.Client()
			defer func() { distBase, httpClient = oldBase, oldClient }()
			t.Setenv("PATH", t.TempDir())

			rt := New(t.TempDir())
			err := rt.install(context.Background())
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "checksum") {
					t.Fatalf("tampered download installed: %v", err)
				}
				if rt.Activate() {
					t.Fatal("a refused download left a usable Node behind")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !rt.Activate() || !strings.HasPrefix(os.Getenv("PATH"), rt.binDir()) {
				t.Fatalf("private Node not first on PATH: %s", os.Getenv("PATH"))
			}
			if target, err := os.Readlink(filepath.Join(rt.binDir(), "npx")); err != nil || target != "../lib/npx-cli.js" {
				t.Fatalf("npx link = %q, %v", target, err)
			}
		})
	}
}

func TestInstallWindowsZipChecksChecksumAndActivates(t *testing.T) {
	origOS, origArch := hostOS, hostArch
	t.Cleanup(func() { hostOS, hostArch = origOS, origArch })
	hostOS, hostArch = "windows", "amd64"

	plat, err := platform()
	if err != nil {
		t.Fatal(err)
	}
	if plat != "win-x64" {
		t.Fatalf("platform = %q, want win-x64", plat)
	}
	name := "node-v22.14.0-" + plat
	archive := zipArchive(t, map[string]string{
		name + "/node.exe": "MZ",
		name + "/npm.cmd":  "@echo off\r\n",
		name + "/npx.cmd":  "@echo off\r\n",
	})
	for _, tc := range []struct {
		name     string
		checksum string
		wantErr  bool
	}{
		{"matching zip checksum installs and activates", sha(archive), false},
		{"tampered zip is refused before extraction", sha([]byte("tampered")), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/index.json":
					_, _ = w.Write([]byte(`[{"version":"v22.14.0","lts":"Jod"}]`))
				case "/v22.14.0/SHASUMS256.txt":
					_, _ = w.Write([]byte(tc.checksum + "  " + name + ".zip\n"))
				case "/v22.14.0/" + name + ".zip":
					_, _ = w.Write(archive)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			oldBase, oldClient := distBase, httpClient
			distBase, httpClient = srv.URL, srv.Client()
			defer func() { distBase, httpClient = oldBase, oldClient }()
			t.Setenv("PATH", t.TempDir())

			rt := New(t.TempDir())
			err := rt.install(context.Background())
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "checksum") {
					t.Fatalf("tampered zip installed: %v", err)
				}
				if rt.Activate() {
					t.Fatal("refused zip left an activatable Node behind")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !rt.Activate() || !strings.HasPrefix(os.Getenv("PATH"), rt.binDir()) {
				t.Fatalf("Windows private Node not first on PATH: %s", os.Getenv("PATH"))
			}
			if _, err := os.Stat(filepath.Join(rt.binDir(), "node.exe")); err != nil {
				t.Fatalf("node.exe missing in %s: %v", rt.binDir(), err)
			}
		})
	}
}

func TestFetchRefusesNonHTTPS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	var buf bytes.Buffer
	err := fetch(context.Background(), srv.URL+"/index.json", &buf)
	if err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Fatalf("expected non-HTTPS refusal, got %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("non-HTTPS body was written: %q", buf.String())
	}
}

func TestExtractZipRefusesPathTraversal(t *testing.T) {
	bad := zipArchive(t, map[string]string{
		"node-v22.14.0-win-x64/../../evil.exe": "bad",
	})
	dest := t.TempDir()
	err := extractZip(bytes.NewReader(bad), int64(len(bad)), "node-v22.14.0-win-x64", dest)
	if err == nil {
		t.Fatal("expected path traversal zip entry to be refused")
	}
}

func zipArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tarball(t *testing.T, name string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(h *tar.Header, body string) {
		h.Size = int64(len(body))
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	add(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755}, "")
	add(&tar.Header{Name: name + "/bin/node", Typeflag: tar.TypeReg, Mode: 0o755}, "#!/bin/sh\n")
	add(&tar.Header{Name: name + "/bin/npm", Typeflag: tar.TypeReg, Mode: 0o755}, "#!/bin/sh\n")
	add(&tar.Header{Name: name + "/lib/npx-cli.js", Typeflag: tar.TypeReg, Mode: 0o644}, "")
	add(&tar.Header{Name: name + "/bin/npx", Typeflag: tar.TypeSymlink, Linkname: "../lib/npx-cli.js"}, "")
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Opt-in live smoke test used in CI on real Windows and Linux runners:
// downloads official LTS Node.js over HTTPS from nodejs.org, checks SHASUMS256,
// extracts atomically, puts it first on PATH, and runs `node --version`.
func TestLiveNodeDownloadSmoke(t *testing.T) {
	if os.Getenv("AGENTWORKS_SMOKE_LIVE_NODE") != "1" {
		t.Skip("set AGENTWORKS_SMOKE_LIVE_NODE=1 to run live nodejs.org download smoke test")
	}
	t.Setenv("PATH", t.TempDir())
	rt := New(t.TempDir())
	if err := rt.Ensure(context.Background()); err != nil {
		t.Fatalf("Ensure failed on %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
	}
	nodeBin := filepath.Join(rt.binDir(), nodeBinaryName())
	out, err := exec.Command(nodeBin, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("exec %s --version failed: %v (%s)", nodeBin, err, string(out))
	}
	ver := strings.TrimSpace(string(out))
	if !strings.HasPrefix(ver, "v") {
		t.Fatalf("unexpected node --version output: %q", ver)
	}
	t.Logf("[NODE_SMOKE] os=%s arch=%s bin=%s version=%s", runtime.GOOS, runtime.GOARCH, nodeBin, ver)
}
