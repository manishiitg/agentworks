package server

import (
	"bytes"
	"encoding/base64"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// A page's cover image (#8960), set by whoever saves it: the Company page's Apps cards show it to everyone who can open
// the page, and a public link uses it as its link preview.

// handleDashboardImage is GET /api/dashboards/{dashboard}/image: the open revision's cover image.
func (api *StreamingAPI) handleDashboardImage(w http.ResponseWriter, r *http.Request) {
	resolved, ok := api.dashboardQuestionRequest(w, r, "")
	if !ok {
		return
	}
	if resolved.Snapshot == nil || resolved.Snapshot.Image == "" {
		externalError(w, 404, "not_found", "This page has no cover image.")
		return
	}
	data, kind, err := dashboards.ImageOf(*resolved.Snapshot)
	if err != nil {
		log.Printf("[DASHBOARD_IMAGE] event=refused dashboard=%s project=%s reason=%q", resolved.Resource.Dashboard, resolved.Target.ID, err)
		externalError(w, 404, "not_found", "This page's cover image can't be read.")
		return
	}
	serveImage(w, r, data, kind)
}

func serveImage(w http.ResponseWriter, r *http.Request, data []byte, kind string) {
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// An SVG opened on its own must not run anything.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// imageDataURL is a snapshot's cover image as a data: URL, for a frozen copy; "" when it has none.
func imageDataURL(snap *dashboards.Snapshot) string {
	if snap == nil || snap.Image == "" {
		return ""
	}
	data, kind, err := dashboards.ImageOf(*snap)
	if err != nil {
		return ""
	}
	return "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// publicImageURL is a public page's preview image address; "" without a public address.
func publicImageURL(code string) string {
	if base := publicBaseURL(); base != "" {
		return strings.TrimRight(base, "/") + "/p/" + code + "/image"
	}
	return ""
}

// servePublicPageImage answers /p/<code>/image for a public grant or a public dashboard link, frozen with the page.
func servePublicPageImage(w http.ResponseWriter, r *http.Request, code string) {
	if artifactShareCode.MatchString(code) {
		dir, err := artifactGrantDir()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		artifactGrantMu.RLock()
		g, err := readArtifactGrant(dir, code)
		artifactGrantMu.RUnlock()
		if err != nil || !g.visibleTo("", true) || !crewTeamAccountActive(g.Owner) || g.Image == "" {
			http.NotFound(w, r)
			return
		}
		meta, encoded, _ := strings.Cut(strings.TrimPrefix(g.Image, "data:"), ",")
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		serveImage(w, r, data, strings.TrimSuffix(meta, ";base64"))
		return
	}
	dir, err := dashboardPublicDir()
	if err != nil || !validDashboardPublicCode(code) {
		http.NotFound(w, r)
		return
	}
	record, err := readDashboardPublicRecord(dir, code)
	if err != nil || record.Removed || record.ImageType == "" || dashboardPublicProjectGone(record.Root) {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(filepath.Join(dir, code, "image"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveImage(w, r, data, record.ImageType)
}

// withPreviewImage adds the link-preview image tags at the top of a public page's head.
func withPreviewImage(page, url string) string {
	tags := dashboards.PreviewImageTag(url)
	if tags == "" {
		return page
	}
	if at := strings.Index(strings.ToLower(page), "<head>"); at >= 0 {
		return page[:at+6] + tags + page[at+6:]
	}
	return tags + page
}
