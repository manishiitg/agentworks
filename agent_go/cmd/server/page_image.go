package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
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
func imageDataURL(project, page string, snap *dashboards.Snapshot) string {
	if snap == nil || snap.Image == "" {
		return ""
	}
	data, kind, err := dashboards.ImageOf(*snap)
	if err != nil {
		log.Printf("[DASHBOARD_IMAGE] event=cover_unreadable project=%s dashboard=%s reason=%q", project, page, dashboardFailureReason(err))
		return ""
	}
	return "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// dataURLType is a data: URL's media type.
func dataURLType(u string) string {
	meta, _, _ := strings.Cut(strings.TrimPrefix(u, "data:"), ",")
	kind, _, _ := strings.Cut(meta, ";")
	return kind
}

// previewableImage is whether chat apps and social sites draw this type in a link preview: they show an empty box for SVG.
func previewableImage(kind string) bool { return kind != "" && kind != "image/svg+xml" }

// drawCover is the one step that needs a browser; a test of the callers replaces it.
var drawCover = drawCoverPNG

// previewImage is a cover image as a public page's link preview shows it (#9205): an SVG is drawn to PNG once, when the
// page is shared. nil when it can't be drawn: the preview is then the page's card.
func previewImage(ctx context.Context, claims *UserClaims, root, project, page string, data []byte, kind string) ([]byte, string) {
	if previewableImage(kind) {
		return data, kind
	}
	png, err := drawCover(ctx, claims, root, data)
	if err != nil {
		log.Printf("[DASHBOARD_IMAGE] event=cover_not_drawn project=%s dashboard=%s reason=%q", project, page, dashboardFailureReason(err))
		return nil, ""
	}
	log.Printf("[DASHBOARD_IMAGE] event=cover_drawn project=%s dashboard=%s bytes=%d", project, page, len(png))
	return png, "image/png"
}

// grantPreviewImage is the cover of an Artifact a Mac shares publicly, drawn here because Macs have no headless browser.
func grantPreviewImage(ctx context.Context, claims *UserClaims, q artifactGrantRequest) string {
	if q.Image == "" {
		log.Printf("[DASHBOARD_IMAGE] event=card_used project=%s dashboard=%s reason=no_cover", q.Project, q.Page)
		return ""
	}
	if dataURLType(q.Image) != "image/svg+xml" {
		return q.Image
	}
	_, encoded, _ := strings.Cut(q.Image, ",")
	svg, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	data, kind := previewImage(ctx, claims, perUserChatsFolderFor(claims.UserID), q.Project, q.Page, svg, "image/svg+xml")
	if data == nil {
		return ""
	}
	return "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(data)
}

const (
	maxDrawnSVG  = 90_000           // it goes to the browser inside one command-line argument
	coverTimeout = 12 * time.Second // the Mac waits 20 seconds for the whole share
)

// drawCoverPNG draws an SVG in the headless browser page previews use. As an image it can run nothing and load nothing.
func drawCoverPNG(ctx context.Context, claims *UserClaims, root string, svg []byte) ([]byte, error) {
	if len(svg) > maxDrawnSVG {
		return nil, errors.New("the SVG cover is too large to draw")
	}
	ctx, cancel := context.WithTimeout(ctx, coverTimeout)
	defer cancel()
	run, closeBrowser := headlessBrowser(ctx, claims, root, "cover-"+uuid.NewString())
	defer closeBrowser()
	if _, err := run("open", "about:blank"); err != nil {
		return nil, err
	}
	raw, err := run("eval", `(async()=>{const i=new Image();i.src='data:image/svg+xml;base64,`+base64.StdEncoding.EncodeToString(svg)+`';await i.decode();`+
		`const c=document.createElement('canvas');c.width=1200;c.height=630;const x=c.getContext('2d');x.fillStyle='#fff';x.fillRect(0,0,1200,630);`+
		`const s=Math.min(1200/i.width,630/i.height),w=i.width*s,h=i.height*s;x.drawImage(i,(1200-w)/2,(630-h)/2,w,h);return c.toDataURL('image/png')})()`)
	if err != nil {
		return nil, err
	}
	drawn, err := parseBrowserEvalOutput(raw)
	if err != nil {
		return nil, err
	}
	encoded, found := strings.CutPrefix(drawn, "data:image/png;base64,")
	data, err := base64.StdEncoding.DecodeString(encoded)
	if !found || err != nil || http.DetectContentType(data) != "image/png" {
		return nil, errors.New("the browser returned no PNG")
	}
	return data, nil
}

// publicImageURL is a public page's preview image address, new for each version since chat apps keep an image by its
// address; "" without a public address.
func publicImageURL(code, version string) string {
	if base := publicBaseURL(); base != "" {
		return strings.TrimRight(base, "/") + "/p/" + code + "/image?v=" + version[:min(len(version), 12)]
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
		if err != nil || !g.visibleTo("", true) || !crewTeamAccountActive(g.Owner) {
			http.NotFound(w, r)
			return
		}
		_, encoded, _ := strings.Cut(g.Image, ",")
		if data, err := base64.StdEncoding.DecodeString(encoded); err == nil && len(data) > 0 && previewableImage(dataURLType(g.Image)) {
			serveImage(w, r, data, dataURLType(g.Image))
			return
		}
		serveImage(w, r, pageCard(g.Title, g.Desc), "image/png")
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
	if !previewableImage(record.ImageType) {
		// Shared before covers were drawn, with an SVG: its page names this address, but not its title.
		data, record.ImageType = pageCard("", ""), "image/png"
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
