package server

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Pinned official Cloudflare cloudflared release + verified GitHub asset SHA-256 digests.
const cloudflaredPinnedVersion = "2026.12.0"

type cloudflaredAssetSpec struct {
	Filename string
	SHA256   string
	Archive  bool // true for .tgz (darwin), false for raw binary (linux)
}

var cloudflaredAssets = map[string]cloudflaredAssetSpec{
	"darwin/arm64": {
		Filename: "cloudflared-darwin-arm64.tgz",
		SHA256:   "898c3fbb9660b56c1badc03e9cb978e9c503c206dc9ce611126da681de726d60",
		Archive:  true,
	},
	"darwin/amd64": {
		Filename: "cloudflared-darwin-amd64.tgz",
		SHA256:   "09d1bf18ac1659e14d008e4111be2e312b0227173ace39f96219c8e1fa3bf5a7",
		Archive:  true,
	},
	"linux/amd64": {
		Filename: "cloudflared-linux-amd64",
		SHA256:   "55a73f40dfac9bee4a3bde83d8e8ff9364ba35816c4921adca949dc4fb9ba3ef",
		Archive:  false,
	},
	"linux/arm64": {
		Filename: "cloudflared-linux-arm64",
		SHA256:   "113022beb797eb4bb1fa4a32f451aac7ea013dbfad1a55ee22b59c424bf2d373",
		Archive:  false,
	},
}

func directRemoteManagedBinPath() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name = "cloudflared.exe"
	}
	return filepath.Join(root, "bin", name), nil
}

func findCloudflaredBinary() (string, bool) {
	if envBin := strings.TrimSpace(os.Getenv("AGENTWORKS_CLOUDFLARED_BIN")); envBin != "" {
		if st, err := os.Stat(envBin); err == nil && !st.IsDir() {
			return envBin, true
		}
		return "", false
	}
	if managed, err := directRemoteManagedBinPath(); err == nil {
		if st, err := os.Stat(managed); err == nil && !st.IsDir() {
			return managed, true
		}
	}
	if p, err := exec.LookPath("cloudflared"); err == nil && p != "" {
		return p, true
	}
	for _, candidate := range []string{"/opt/homebrew/bin/cloudflared", "/usr/local/bin/cloudflared"} {
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

func findTailscaleBinary() (string, bool) {
	if envBin := strings.TrimSpace(os.Getenv("AGENTWORKS_TAILSCALE_BIN")); envBin != "" {
		if st, err := os.Stat(envBin); err == nil && !st.IsDir() {
			return envBin, true
		}
		return "", false
	}
	if p, err := exec.LookPath("tailscale"); err == nil && p != "" {
		return p, true
	}
	for _, candidate := range []string{
		"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
		"/opt/homebrew/bin/tailscale",
		"/usr/local/bin/tailscale",
	} {
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

// downloadAndVerifyCloudflared fetches the pinned official cloudflared release,
// verifies its SHA-256 digest before extracting, and atomically installs it into
// <stateRoot>/bin/cloudflared.
func (m *directRemoteManager) downloadAndVerifyCloudflared(ctx context.Context) (string, error) {
	platformKey := runtime.GOOS + "/" + runtime.GOARCH
	spec, ok := cloudflaredAssets[platformKey]
	if !ok {
		return "", fmt.Errorf("automatic cloudflared download is not supported on %s; install cloudflared manually", platformKey)
	}
	destPath, err := directRemoteManagedBinPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", fmt.Errorf("create helper directory: %w", err)
	}

	baseURL := strings.TrimRight(m.downloadBaseURL, "/")
	if baseURL == "" {
		baseURL = fmt.Sprintf("https://github.com/cloudflare/cloudflared/releases/download/%s", cloudflaredPinnedVersion)
	}
	downloadURL := baseURL + "/" + spec.Filename

	client := m.httpClient
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "AgentWorks-DirectRemote/1.0")
	log.Printf("[DIRECT_TUNNEL] event=helper_download_start version=%s platform=%s", cloudflaredPinnedVersion, platformKey)

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download cloudflared: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download cloudflared failed (HTTP %d)", resp.StatusCode)
	}

	tmpArchive, err := os.CreateTemp(filepath.Dir(destPath), "cloudflared-dl-*")
	if err != nil {
		return "", err
	}
	tmpArchivePath := tmpArchive.Name()
	defer os.Remove(tmpArchivePath)

	hasher := sha256.New()
	// Cap download size at 150 MiB to guard against runaway responses.
	limited := io.LimitReader(resp.Body, 150<<20)
	if _, err := io.Copy(io.MultiWriter(tmpArchive, hasher), limited); err != nil {
		tmpArchive.Close()
		return "", fmt.Errorf("read cloudflared download: %w", err)
	}
	if err := tmpArchive.Close(); err != nil {
		return "", err
	}

	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotHash, spec.SHA256) {
		log.Printf("[DIRECT_TUNNEL] event=helper_download_refused reason=sha256_mismatch expected=%s got=%s", spec.SHA256, gotHash)
		return "", fmt.Errorf("cloudflared download failed integrity check (SHA-256 mismatch)")
	}

	tmpBin, err := os.CreateTemp(filepath.Dir(destPath), "cloudflared-bin-*")
	if err != nil {
		return "", err
	}
	tmpBinPath := tmpBin.Name()
	defer os.Remove(tmpBinPath)

	if spec.Archive {
		if err := extractCloudflaredFromTarGz(tmpArchivePath, tmpBin); err != nil {
			tmpBin.Close()
			return "", fmt.Errorf("extract cloudflared archive: %w", err)
		}
	} else {
		src, err := os.Open(tmpArchivePath)
		if err != nil {
			tmpBin.Close()
			return "", err
		}
		_, copyErr := io.Copy(tmpBin, src)
		src.Close()
		if copyErr != nil {
			tmpBin.Close()
			return "", copyErr
		}
	}
	if err := tmpBin.Chmod(0o755); err != nil {
		tmpBin.Close()
		return "", err
	}
	if err := tmpBin.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpBinPath, destPath); err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("xattr", "-d", "com.apple.quarantine", destPath).Run()
	}
	log.Printf("[DIRECT_TUNNEL] event=helper_download_complete version=%s platform=%s", cloudflaredPinnedVersion, platformKey)
	return destPath, nil
}

func extractCloudflaredFromTarGz(archivePath string, dst io.Writer) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == "cloudflared" {
			_, err := io.Copy(dst, io.LimitReader(tr, 150<<20))
			return err
		}
	}
	return fmt.Errorf("cloudflared binary not found in archive")
}
