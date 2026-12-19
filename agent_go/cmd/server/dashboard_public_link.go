package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// A public link (owner, 6 Nov, decisions log, PLAT-856-509) is a frozen copy of one published dashboard or artifact that
// anyone with the link opens without signing in: dashboardStaticFiles' page and runtime, kept in app-private state under
// a random code. It has no Ask, no function buttons and no live API. It is Share's fourth choice, "Anyone with the link"
// (#6416): choosing it makes or refreshes the copy, and choosing any other access deletes it. The page is served into an opaque sandbox origin, so its scripts cannot reach a
// viewer's session or storage on this site.

const (
	dashboardPublicState = "dashboard-public-links"
	// One asset may be 20 MB in a static export. 25 MB holds that with the 1.7 MB runtime, is about what a phone can
	// still parse from one embedded snapshot, and bounds what an unauthenticated visitor can pull per open; the 64 MB
	// export limit is for files a Builder deploys to a host of their own.
	dashboardPublicMaxBytes = 25 << 20
	dashboardPublicMacCrew  = "A public link isn't available yet for a project that lives on a Mac. It is coming later."
)

// Each open is about six requests, so this is some 40 opens a minute from one address, an office included.
var dashboardPublicLimiter = &loginRateLimiter{failures: map[string]*loginFailures{}, limit: 240, window: time.Minute, lockout: time.Minute, now: time.Now}

var dashboardPublicRuntime = map[string]string{
	"report-preview.js":  "text/javascript; charset=utf-8",
	"dashboard-react.js": "text/javascript; charset=utf-8",
	"dashboard.css":      "text/css; charset=utf-8",
}

var dashboardPublicToken = regexp.MustCompile(`aw_(pat|cli|mcp)_[A-Za-z0-9_-]{16,}`)

// dashboardPublicMu orders saves and deletes; the slow capture runs outside it.
var dashboardPublicMu sync.Mutex

type dashboardPublicRecord struct {
	Removed   bool      `json:"removed,omitempty"`
	Code      string    `json:"code"`
	ProjectID string    `json:"project_id"`
	Root      string    `json:"root"`
	Dashboard string    `json:"dashboard_id"`
	Revision  string    `json:"revision"`
	Actor     string    `json:"actor"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Bytes     int       `json:"bytes"`
	// ImageType is the frozen cover image's type, saved beside the page as "image" (#8960).
	ImageType string `json:"image_type,omitempty"`
}

// dashboardPublicDialog is the confirm box before a link goes public, worded here; the screens only lay it out.
type dashboardPublicDialog struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	Warning string `json:"warning"`
	Note    string `json:"note"`
	Cancel  string `json:"cancel"`
	Confirm string `json:"confirm"`
}

// dashboardPublicView is one dashboard's public link as its owner sees it, every line written here.
type dashboardPublicView struct {
	DashboardID string                 `json:"dashboard_id"`
	Title       string                 `json:"title,omitempty"`
	Artifact    bool                   `json:"artifact,omitempty"`
	Label       string                 `json:"label"`
	On          bool                   `json:"on"`
	URL         string                 `json:"url,omitempty"`
	Line        string                 `json:"line,omitempty"`
	CopyLabel   string                 `json:"copy_label,omitempty"`
	UpdateLabel string                 `json:"update_label,omitempty"`
	Dialog      *dashboardPublicDialog `json:"dialog,omitempty"`
	Blocked     string                 `json:"blocked,omitempty"`
}

func dashboardPublicDate(t time.Time) string { return t.UTC().Format("2 Jan 2006, 15:04 UTC") }

func dashboardPublicViewOf(id, title string, artifact bool, record *dashboardPublicRecord) dashboardPublicView {
	view := dashboardPublicView{DashboardID: id, Title: title, Artifact: artifact, Label: "Public link"}
	if record == nil {
		view.Dialog = &dashboardPublicDialog{
			Title:   fmt.Sprintf("Make %q public?", title),
			Body:    "Anyone with the link can open this page, without signing in.",
			Warning: "Everything on this page goes public, including the data behind it (its query results, even columns the page doesn't show).",
			Note:    "It is a frozen copy: it does not change until you update it, and nobody can ask questions or press buttons on it. Turning it off stops the link at once.",
			Cancel:  "Cancel", Confirm: "Make public",
		}
		return view
	}
	view.On, view.URL = true, publicBaseURL()+"/p/"+record.Code
	view.Line = "Anyone with this link sees this page as it was on " + dashboardPublicDate(record.UpdatedAt) + "."
	view.CopyLabel, view.UpdateLabel = "Copy", "Update it"
	return view
}

func dashboardPublicDir() (string, error) {
	root, err := crewroot.StateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, dashboardPublicState), nil
}

func newDashboardPublicCode() (string, error) {
	code := make([]byte, 16)
	if _, err := rand.Read(code); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(code), nil
}

func validDashboardPublicCode(code string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(code)
	return err == nil && len(raw) == 16
}

func readDashboardPublicRecord(dir, code string) (dashboardPublicRecord, error) {
	var record dashboardPublicRecord
	data, err := os.ReadFile(filepath.Join(dir, code, "record.json"))
	if err != nil {
		return record, err
	}
	return record, json.Unmarshal(data, &record)
}

// dashboardPublicRecords are a project's public links by dashboard. A server has few, so reading the folder is enough.
func dashboardPublicRecords(root string) map[string]dashboardPublicRecord {
	records := map[string]dashboardPublicRecord{}
	dir, err := dashboardPublicDir()
	if err != nil {
		return records
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return records
	}
	for _, entry := range entries {
		if !validDashboardPublicCode(entry.Name()) {
			continue
		}
		if record, err := readDashboardPublicRecord(dir, entry.Name()); err == nil && record.Root == root {
			records[record.Dashboard] = record
		}
	}
	return records
}

// saveDashboardPublicPage swaps in a whole new copy, so a reader never gets half of an update.
func saveDashboardPublicPage(record dashboardPublicRecord, files map[string]string) error {
	dir, err := dashboardPublicDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	staged, err := os.MkdirTemp(dir, ".page-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(staged, "record.json"), data, 0o600); err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(staged, name), []byte(content), 0o600); err != nil {
			return err
		}
	}
	live, old := filepath.Join(dir, record.Code), staged+".old"
	if err := os.Rename(live, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	defer os.RemoveAll(old)
	return os.Rename(staged, live)
}

// dashboardPublicMainOwner: this feature is the Crew's main owner's alone, not a co-owner's or a Team member's.
func dashboardPublicMainOwner(ctx context.Context, claims *UserClaims, target dashboardTarget) bool {
	if claims == nil {
		return false
	}
	crew, ok := resolveCrewPath(ctx, claims.UserID, target.Root)
	return ok && crew.OwnerID == sanitizeUserIDForPath(claims.UserID)
}

func dashboardPublicMacCrewBlocked(id string) bool { return IsLocalMode() || crewRelayTwin(id) }

// dashboardPublicSecretIn names a secret value or sign-in token held in the page, if any. A dashboard's data can carry
// one in from a file or a database row; the secrets looked for are the ones this Crew's scripts receive. ok is false
// when those can't be read (crewSelectedSecretEnv answers nil; a Crew that selects none gets an empty map): the page
// then can't be cleared, so it does not go public.
func (api *StreamingAPI) dashboardPublicSecretIn(ctx context.Context, target dashboardTarget, owner, page string) (found string, ok bool) {
	secrets := api.crewSelectedSecretEnv(ctx, crewProfileID, target.Root, target.Root, owner)
	if secrets == nil {
		return "", false
	}
	for _, pair := range os.Environ() {
		if name, value, ok := strings.Cut(pair, "="); ok && strings.HasPrefix(name, "SECRET_") {
			secrets[name] = value
		}
	}
	for name, value := range secrets {
		if len(value) < 6 {
			continue
		}
		// The page's data is a JSON string with < escaped, so look for that spelling too.
		var encoded strings.Builder
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(value)
		inJSON := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(encoded.String()), `"`), `"`), "<", `\u003c`)
		if strings.Contains(page, value) || strings.Contains(page, inJSON) {
			return "$" + name, true
		}
	}
	if dashboardPublicToken.MatchString(page) {
		return "a sign-in token", true
	}
	return "", true
}

func dashboardPublicFailure(status int, code, message string) error {
	return &wf.FileError{Status: status, Code: code, Message: message}
}

// dashboardSharePages lists the project's published pages and picks the one a share speaks about: page (a dashboard_id
// or its document path), else the main page, else the first. chosen is nil when a named page is not published.
func dashboardSharePages(ctx context.Context, root, page string) (chosen *dashboards.Dashboard, published []dashboards.Dashboard) {
	page = strings.TrimSpace(page)
	if rest, ok := strings.CutPrefix(page, dashboards.Prefix); ok {
		page, _, _ = strings.Cut(rest, "/")
	}
	listed, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: root, Action: "list"})
	if err != nil {
		return nil, nil
	}
	for _, d := range listed.Dashboards {
		if d.Managed {
			published = append(published, d)
		}
	}
	for i := range published {
		if page != "" && published[i].ID == page || page == "" && published[i].ID == defaultDashboardID {
			return &published[i], published
		}
	}
	if page == "" && len(published) > 0 {
		return &published[0], published
	}
	return nil, published
}

// shareDashboardPublic is Share's "Anyone with the link" for one page: it makes the page's frozen copy, or refreshes it
// when it is on. The signed-in audience stays as it is. Only the project's main owner, on a project on the server.
func (api *StreamingAPI) shareDashboardPublic(ctx context.Context, claims *UserClaims, target dashboardTarget, page string) (string, error) {
	switch {
	case target.Kind != "crew":
		return "", dashboardPublicFailure(409, "crew_only", "Anyone with the link is for projects for now. Choose team, people or company.")
	case dashboardPublicMacCrewBlocked(target.ID):
		return "", dashboardPublicFailure(409, "mac_crew", dashboardPublicMacCrew)
	case !dashboardPublicMainOwner(ctx, claims, target):
		return "", dashboardPublicFailure(403, "forbidden", "Only this project's owner can make a page public.")
	case claims.AccessToken != nil && !claims.AccessToken.Allows("runs:execute"):
		return "", dashboardPublicFailure(403, "insufficient_scope", "Making a public copy renders the page with your data, so this connection needs runs:execute consent.")
	}
	if refusal := crewSetupLockRefusalFor(target.Root, claims.UserID, "share"); refusal != "" {
		return "", dashboardFailure(http.StatusForbidden, refusal)
	}
	chosen, _ := dashboardSharePages(ctx, target.Root, page)
	if chosen == nil {
		return "", dashboardPublicFailure(409, "no_published_page", "Name a published page (dashboard_id) to make public, or publish it first.")
	}
	return chosen.ID, api.saveDashboardPublicCopy(ctx, claims, target, chosen.ID)
}

// endDashboardPublicCopy deletes the page's public copy when the owner chose another access for it.
func endDashboardPublicCopy(ctx context.Context, claims *UserClaims, target dashboardTarget, page, access string) error {
	if target.Kind != "crew" {
		return nil
	}
	chosen, _ := dashboardSharePages(ctx, target.Root, page)
	if chosen == nil {
		return nil
	}
	dashboardPublicMu.Lock()
	defer dashboardPublicMu.Unlock()
	record, found := dashboardPublicRecords(target.Root)[chosen.ID]
	if !found {
		return nil
	}
	dir, err := dashboardPublicDir()
	if err == nil {
		err = os.RemoveAll(filepath.Join(dir, record.Code))
	}
	if err != nil {
		log.Printf("[DASHBOARD_PUBLIC] event=off_failed project=%s dashboard=%s reason=%q", target.ID, chosen.ID, err)
		return dashboardPublicFailure(500, "public_link_failed", "The access changed, but the public link could not be turned off. Choose it again to retry.")
	}
	log.Printf("[DASHBOARD_PUBLIC] event=off actor=%s project=%s dashboard=%s access=%s bytes=%d", sanitizeUserIDForPath(claims.UserID), target.ID, chosen.ID, access, record.Bytes)
	return nil
}

// saveDashboardPublicCopy freezes the page's current published version under its public code, a new code the first time.
func (api *StreamingAPI) saveDashboardPublicCopy(ctx context.Context, claims *UserClaims, target dashboardTarget, id string) error {
	actor := sanitizeUserIDForPath(claims.UserID)
	current, found := dashboardPublicRecords(target.Root)[id]
	event := map[bool]string{false: "on", true: "update"}[found]
	if publicBaseURL() == "" {
		return dashboardPublicFailure(503, "public_url_missing", "This server has no public address yet, so it can't make a public link.")
	}
	now := time.Now()
	options, files, err := api.dashboardStaticFiles(ctx, claims, target, dashboardExportOptions{Dashboard: id, Theme: "light"}, dashboardStaticPage{Footer: "As of " + dashboardPublicDate(now) + " · Made with AgentWorks"})
	if err != nil {
		return err
	}
	secret, checked := api.dashboardPublicSecretIn(ctx, target, claims.UserID, files["index.html"])
	if !checked {
		log.Printf("[DASHBOARD_PUBLIC] refused action=%s actor=%s project=%s dashboard=%s reason=secrets_unavailable", event, actor, target.ID, id)
		return dashboardPublicFailure(409, "secrets_unavailable", "This project's secrets can't be checked right now, so nothing was made public. Check the secrets this project uses, then try again.")
	}
	if secret != "" {
		log.Printf("[DASHBOARD_PUBLIC] refused action=%s actor=%s project=%s dashboard=%s reason=secret_in_page", event, actor, target.ID, id)
		return dashboardPublicFailure(422, "secret_in_page", "This page holds the value of "+secret+", so it can't be made public. Take that value off the page, publish it again and retry.")
	}
	size := 0
	for _, content := range files {
		size += len(content)
	}
	if size > dashboardPublicMaxBytes {
		log.Printf("[DASHBOARD_PUBLIC] refused action=%s actor=%s project=%s dashboard=%s bytes=%d reason=too_large", event, actor, target.ID, id, size)
		return dashboardPublicFailure(422, "too_large", fmt.Sprintf("This page is %d MB, over the %d MB limit for a public link. Use fewer or smaller images, then try again.", size>>20, dashboardPublicMaxBytes>>20))
	}
	dashboardPublicMu.Lock()
	defer dashboardPublicMu.Unlock()
	// A deleted definition cannot acquire a new frozen copy after capture.
	if _, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: target.Root, Action: "get", ID: id}); err != nil {
		return err
	}
	// The capture took a while: read the link again, so an Off in between wins and two choices share one code.
	latest, stillOn := dashboardPublicRecords(target.Root)[id]
	if found && !stillOn {
		return dashboardPublicFailure(409, "public_link_off", "This public link was turned off meanwhile. Choose Anyone with the link again to make a new one.")
	}
	current, found = latest, stillOn
	record := dashboardPublicRecord{Code: current.Code, ProjectID: target.ID, Root: target.Root, Dashboard: id, Revision: options.Revision, Actor: actor, CreatedAt: current.CreatedAt, UpdatedAt: now, Bytes: size}
	if !found {
		if record.Code, err = newDashboardPublicCode(); err != nil {
			return err
		}
		record.CreatedAt = now
	}
	// The runtime sits beside the page; the page's address has no folder, so name it in full.
	const relative = `<script src="./report-preview.js"></script>`
	if !strings.Contains(files["index.html"], relative) {
		return dashboardPublicFailure(422, "export_failed", "The dashboard could not be frozen into a public page.")
	}
	files["index.html"] = strings.ReplaceAll(files["index.html"], relative, `<script src="/p/`+record.Code+`/report-preview.js"></script>`)
	if got, e := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: target.Root, Action: "get", ID: id}); e == nil && got.Snapshot != nil {
		var data []byte
		if cover, kind, e := dashboards.ImageOf(*got.Snapshot); e == nil {
			data, record.ImageType = previewImage(ctx, claims, target.Root, target.ID, id, cover, kind)
		} else {
			log.Printf("[DASHBOARD_IMAGE] event=card_used project=%s dashboard=%s reason=%q", target.ID, id, dashboardFailureReason(e))
		}
		if data == nil {
			data, record.ImageType = pageCard(got.Snapshot.Title, got.Snapshot.Description), "image/png"
		}
		files["image"] = string(data)
		files["index.html"] = withPreviewImage(files["index.html"], publicImageURL(record.Code, record.Revision))
	}
	if err := saveDashboardPublicPage(record, files); err != nil {
		log.Printf("[DASHBOARD_PUBLIC] save failed project=%s dashboard=%s: %v", target.ID, id, err)
		return dashboardPublicFailure(500, "public_link_failed", "The public page could not be saved. Try again.")
	}
	log.Printf("[DASHBOARD_PUBLIC] action=%s actor=%s project=%s dashboard=%s bytes=%d", event, actor, target.ID, id, size)
	return nil
}

func (api *StreamingAPI) registerDashboardPublicRoutes(router *mux.Router) {
	router.HandleFunc("/p/{code}", api.handleDashboardPublicPage).Methods(http.MethodGet)
	router.HandleFunc("/p/{code}/{file}", api.handleDashboardPublicPage).Methods(http.MethodGet)
}

// dashboardPublicCSP: "sandbox allow-scripts" without allow-same-origin gives the page an opaque origin. The runtime and
// the page's styles load only from this site's address for the page; everything else on it is inline or embedded, and
// the document frame it renders in is a data: URL. 'self' still means this site under the sandbox; the full address is
// listed as well for browsers that read it differently.
func dashboardPublicCSP(code string) string {
	source := "'self' 'unsafe-inline'"
	if base := publicBaseURL(); base != "" {
		source += " " + base + "/p/" + code + "/"
	}
	return "sandbox allow-scripts; default-src 'none'; script-src " + source + "; style-src " + source + "; img-src data: blob:; font-src 'self' data: blob:; media-src data: blob:; frame-src data: " + publicVersionFrameSrc(code) + "; connect-src 'none'; form-action 'none'"
}

// handleDashboardPublicPage is GET /p/{code} and its runtime files, outside sign-in: the random code is the only key and
// it opens this frozen copy, nothing else. Every refusal is the same plain 404.
func (api *StreamingAPI) handleDashboardPublicPage(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Del("Set-Cookie")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Robots-Tag", "noindex")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	ip := clientIPOf(r)
	if !dashboardPublicLimiter.allow(ip) {
		http.Error(w, "Too many requests. Wait a minute and try again.", http.StatusTooManyRequests)
		return
	}
	dashboardPublicLimiter.fail(ip)
	vars := mux.Vars(r)
	code, name := vars["code"], vars["file"]
	if name == "version" {
		servePublicPageVersion(w, r, code)
		return
	}
	if name == "image" {
		servePublicPageImage(w, r, code)
		return
	}
	if name == "" && artifactShareCode.MatchString(code) {
		serveArtifactGrant(w, r, code, true, false)
		return
	}
	dir, err := dashboardPublicDir()
	if err != nil || !validDashboardPublicCode(code) {
		http.NotFound(w, r)
		return
	}
	record, err := readDashboardPublicRecord(dir, code)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if record.Removed {
		header.Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte("<!doctype html><html><head><title>Dashboard removed</title></head><body><main><h1>This dashboard was removed</h1><p>Ask the person who shared it.</p></main></body></html>"))
		return
	}
	if dashboardPublicProjectGone(record.Root) {
		dashboardPublicMu.Lock()
		err := os.RemoveAll(filepath.Join(dir, code))
		dashboardPublicMu.Unlock()
		log.Printf("[DASHBOARD_PUBLIC] action=removed reason=crew_gone project=%s dashboard=%s bytes=%d err=%v", record.ProjectID, record.Dashboard, record.Bytes, err)
		http.NotFound(w, r)
		return
	}
	contentType := "text/html; charset=utf-8"
	if name != "" {
		if contentType = dashboardPublicRuntime[name]; contentType == "" {
			http.NotFound(w, r)
			return
		}
		header.Set("Cache-Control", "no-cache") // no data in these; the check keeps Off and Update immediate
	} else {
		page, err := publicDashboardPage(dir, code, record.Revision)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		header.Set("Content-Security-Policy", dashboardPublicCSP(code))
		header.Set("Content-Type", contentType)
		http.ServeContent(w, r, "", record.UpdatedAt, bytes.NewReader(page))
		return
	}
	file, err := os.Open(filepath.Join(dir, code, name))
	if err != nil {
		header.Del("Content-Security-Policy")
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	header.Set("Content-Type", contentType)
	http.ServeContent(w, r, "", info.ModTime(), file)
}

// A deleted Crew takes its public pages with it, on the first request after it went. A registry that can't be read says
// nothing about the Crew, so that never deletes a page.
func dashboardPublicProjectGone(root string) bool {
	id, ok := projectIdentityOf(root)
	if !ok {
		return true
	}
	projects, err := defaultProjectOwners().All()
	if err != nil {
		return false
	}
	_, found := projects[projectOwnerKey(id.Product, id.Folder)]
	return !found
}
