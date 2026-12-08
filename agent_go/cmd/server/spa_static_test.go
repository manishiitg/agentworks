package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSPAStaticServesPWAManifestAndServiceWorkerHeaders(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"index.html":           "<!doctype html><html></html>",
		"manifest.json":        `{"name":"AgentWorks","display":"standalone"}`,
		"manifest.webmanifest": `{"name":"AgentWorks","display":"standalone"}`,
		"notify-sw.js":         `self.addEventListener('push', () => {})`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	h := spaStaticFileHandler(root)

	t.Run("manifest.webmanifest has application/manifest+json and no-cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
			t.Fatalf("Content-Type=%q, want application/manifest+json", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("Cache-Control=%q, want no-cache", cc)
		}
	})

	t.Run("manifest.json has json content-type and no-cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/manifest.json", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("Content-Type=%q, want application/json", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("Cache-Control=%q, want no-cache", cc)
		}
	})

	t.Run("notify-sw.js has no-cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/notify-sw.js", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("Cache-Control=%q, want no-cache", cc)
		}
	})
}
