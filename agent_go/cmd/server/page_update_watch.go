package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

// "This page was updated" (#8935). An open page compares the version it was served with against the current one and,
// when they differ, offers Reload. Signed-in viewers ask the by-code route with ?check=1. A public page cannot make
// requests (connect-src 'none'), so it reloads a tiny hidden /p/<code>/version frame that posts the current version
// to it. The version is never secret: it is a content hash or the page's saved revision.

func pageVersion(page []byte) string {
	sum := sha256.Sum256(page)
	return hex.EncodeToString(sum[:8])
}

// publicVersionPath is the frame a public page checks; the CSP names it exactly because 'self' does not match from a
// sandboxed (opaque) document in every browser.
func publicVersionPath(code string) string { return "/p/" + code + "/version" }

func publicVersionFrameSrc(code string) string {
	src := "'self'"
	if base := publicBaseURL(); base != "" {
		src += " " + base + publicVersionPath(code)
	}
	return src
}

// publicUpdateWatch is appended to a public page: a hidden check frame and the bar. Built with DOM calls and inline
// styles only, so it works under the page's CSP and ignores the page's own styles as far as it can.
func publicUpdateWatch(code, version string) string {
	v, _ := json.Marshal(version)
	u, _ := json.Marshal(publicVersionPath(code))
	return `<script>(function(){var v=` + string(v) + `,u=` + string(u) + `,d=document,f=d.createElement('iframe'),b=null,gone='';` +
		`f.style.display='none';f.title='Update check';f.setAttribute('aria-hidden','true');` +
		`function check(){if(!d.hidden)f.src=u+'?t='+Date.now()}` +
		`addEventListener('message',function(e){if(e.source!==f.contentWindow||!e.data||typeof e.data.awPageVersion!=='string')return;var n=e.data.awPageVersion;if(!n||n===v||n===gone||b)return;` +
		`b=d.createElement('div');b.setAttribute('role','status');b.style.cssText='position:fixed;top:0;left:0;right:0;z-index:2147483647;display:flex;gap:10px;align-items:center;padding:8px 12px;background:#fbeee6;color:#1f1d1a;border-bottom:1px solid #e3b9a3;font:14px/1.4 system-ui,-apple-system,sans-serif';` +
		`var t=d.createElement('span');t.style.flex='1';t.textContent='This page was updated. A new version is available.';` +
		`var r=d.createElement('button');r.textContent='Reload';r.style.cssText='border:0;border-radius:6px;padding:5px 12px;background:#a94a2a;color:#fff;font:inherit;font-weight:600;cursor:pointer';r.onclick=function(){location.reload()};` +
		`var x=d.createElement('button');x.textContent='\u00d7';x.setAttribute('aria-label','Dismiss');x.style.cssText='border:0;background:none;color:inherit;font-size:18px;line-height:1;cursor:pointer';x.onclick=function(){gone=n;b.remove();b=null};` +
		`b.append(t,r,x);d.body.appendChild(b)});` +
		`d.addEventListener('visibilitychange',check);setInterval(check,30000);(d.body||d.documentElement).appendChild(f)})()</script>`
}

// servePublicPageVersion answers /p/<code>/version for a public grant or a public dashboard link: a page that posts
// the current version to the page that framed it. Anything else is the same plain 404 as the page itself.
func servePublicPageVersion(w http.ResponseWriter, r *http.Request, code string) {
	version, ok := publicPageVersion(code)
	if !ok {
		http.NotFound(w, r)
		return
	}
	v, _ := json.Marshal(version)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// No frame-ancestors: the framing page is sandboxed (an opaque origin no source can name), and a version is public.
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'")
	_, _ = w.Write([]byte(`<!doctype html><script>parent.postMessage({awPageVersion:` + string(v) + `},'*')</script>`))
}

func publicPageVersion(code string) (string, bool) {
	if artifactShareCode.MatchString(code) {
		dir, err := artifactGrantDir()
		if err != nil {
			return "", false
		}
		artifactGrantMu.RLock()
		defer artifactGrantMu.RUnlock()
		g, err := readArtifactGrant(dir, code)
		if err != nil || !g.visibleTo("", true) || !crewTeamAccountActive(g.Owner) {
			return "", false
		}
		return g.Revision, true
	}
	dir, err := dashboardPublicDir()
	if err != nil || !validDashboardPublicCode(code) {
		return "", false
	}
	record, err := readDashboardPublicRecord(dir, code)
	if err != nil || record.Removed || dashboardPublicProjectGone(record.Root) {
		return "", false
	}
	return record.Revision, true
}

// publicDashboardPage is a public dashboard link's index.html with the update check added at its end.
func publicDashboardPage(dir, code, version string) ([]byte, error) {
	page, err := os.ReadFile(filepath.Join(dir, code, "index.html"))
	if err != nil {
		return nil, err
	}
	watch := []byte(publicUpdateWatch(code, version))
	if at := bytes.LastIndex(bytes.ToLower(page), []byte("</body>")); at >= 0 {
		return append(page[:at:at], append(watch, page[at:]...)...), nil
	}
	return append(page, watch...), nil
}
