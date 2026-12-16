package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"golang.org/x/sync/singleflight"
)

// Company Skills sync on local-mode machines (Mac + SSH, #6731):
// A Mac or headless Linux SSH machine running in local mode has no local Company Skills registry.
// When signed in to a company server (either via a paired project or a single non-SSH company
// server connection), all Company Skills reads, installs, authoring actions, slash-picker
// entries, and turn-start auto-updates proxy to that server as the signed-in person via
// desktopServerDo. The company server remains the sole source of truth and enforces all ACLs.
//
// Performance: hot chat paths (turn-start auto-update, slash-picker, list_skills update notes)
// use a bounded stale-while-revalidate summary cache with a monotonic generation counter so
// normal turns never block on cross-network HTTPS latency. Explicit catalog/get/write calls
// go live to the server and refresh or invalidate the cache immediately.

const (
	remoteCompanySkillsFresh      = 60 * time.Second
	remoteCompanySkillsStaleMax   = 15 * time.Minute
	remoteCompanySkillsTimeout    = 10 * time.Second
	remoteCompanySkillsPkgTimeout = 20 * time.Second
	remoteCompanySkillsMaxBytes   = 64 << 20
)

type remoteCompanySkillsListResponse struct {
	Withdrawals              []pluginWithdrawal           `json:"withdrawals,omitempty"`
	PluginCatalogComplete    bool                         `json:"plugin_catalog_complete"`
	AllowWithdrawnPluginCopy bool                         `json:"allow_withdrawn_plugin_copy"`
	Skills                   []companyskills.SkillSummary `json:"skills"`
	CanPublish               bool                         `json:"can_publish"`
	CanPublishScripts        bool                         `json:"can_publish_scripts"`
	CurrentUserID            string                       `json:"current_user_id,omitempty"`
	IsAdmin                  bool                         `json:"is_admin,omitempty"`
}

type remoteCompanySkillsCacheEntry struct {
	at     time.Time
	resp   remoteCompanySkillsListResponse
	digest string
	gen    uint64
}

var (
	remoteCompanySkillsCache      sync.Map // "owner|connID" -> remoteCompanySkillsCacheEntry
	remoteCompanySkillsRefreshing sync.Map // "owner|connID" -> struct{}
	remoteCompanySkillsFlight     singleflight.Group
	remoteCompanySkillsGen        uint64
	remoteCompanySkillsInvalidGen uint64
)

func resetRemoteCompanySkillsCacheForTest() {
	remoteCompanySkillsCache.Range(func(k, _ any) bool {
		remoteCompanySkillsCache.Delete(k)
		return true
	})
	remoteCompanySkillsRefreshing.Range(func(k, _ any) bool {
		remoteCompanySkillsRefreshing.Delete(k)
		return true
	})
	atomic.StoreUint64(&remoteCompanySkillsGen, 0)
	atomic.StoreUint64(&remoteCompanySkillsInvalidGen, 0)
	resetRemoteSharedGuidanceCacheForTest()
}

func companySkillsCacheKey(owner, connID string) string {
	return owner + "|" + connID
}

func companySkillsDigest(items []companyskills.SkillSummary) string {
	if len(items) == 0 {
		return ""
	}
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = it.Slug + "=" + it.Version
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n")
}

func remoteSkillListHasChanges(items []companyskills.SkillSummary, installed map[string]string) bool {
	if len(installed) == 0 {
		return false
	}
	bySlug := make(map[string]string, len(items))
	for _, it := range items {
		bySlug[it.Slug] = it.Version
	}
	for slug, installedVer := range installed {
		latestVer, ok := bySlug[slug]
		if ok && latestVer != "" && latestVer != installedVer {
			return true
		}
	}
	return false
}

// companySkillsRemoteServerFor picks the authoritative company server for a local-mode
// Mac or SSH machine: paired project's server first, otherwise the single non-SSH company
// server connection (ignoring SSH-kind connections).
func companySkillsRemoteServerFor(person, workspace string) (desktopConnection, bool, string) {
	if !IsLocalMode() {
		return desktopConnection{}, false, "not_local"
	}
	person = strings.TrimSpace(person)
	if person == "" {
		return desktopConnection{}, false, "no_owner"
	}
	if strings.TrimSpace(workspace) != "" {
		p, paired, err := pairedServerCrewFor(person, workspace)
		if err != nil {
			return desktopConnection{}, false, "server_sign_in_missing"
		}
		if paired {
			return p.conn, true, "paired"
		}
	}
	conns, err := teamServerConnections(person)
	switch {
	case err != nil || len(conns) == 0:
		return desktopConnection{}, false, "no_server"
	case len(conns) > 1:
		return desktopConnection{}, false, "several_servers"
	default:
		return conns[0], true, "signed_in_server"
	}
}

func remoteCompanySkillsNotLinkedError(reason string) *companyskills.Error {
	switch reason {
	case "several_servers":
		return &companyskills.Error{
			Code:    "INVALID_ARGUMENT",
			Message: "This machine is connected to multiple company servers; open a paired project to use Company Skills.",
		}
	case "server_sign_in_missing":
		return &companyskills.Error{
			Code:    "UNAUTHENTICATED",
			Message: "Sign in to your company server in Settings to use Company Skills.",
		}
	default:
		return &companyskills.Error{
			Code:    "UNAVAILABLE",
			Message: "Connect this machine to a company server in Settings to use Company Skills.",
		}
	}
}

func parseRemoteCompanySkillsError(status int, body []byte, fallback string) *companyskills.Error {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil && envelope.Error.Message != "" {
		code := envelope.Error.Code
		if code == "" {
			code = companySkillsErrorCodeForStatus(status)
		}
		return &companyskills.Error{Code: code, Message: envelope.Error.Message}
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" || strings.HasPrefix(msg, "<") {
		msg = fallback
	}
	return &companyskills.Error{Code: companySkillsErrorCodeForStatus(status), Message: msg}
}

func companySkillsErrorCodeForStatus(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "FORBIDDEN"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		return "BUSY"
	default:
		return "INVALID_ARGUMENT"
	}
}

func remoteCompanySkillsDo(ctx context.Context, person string, conn desktopConnection, method, route string, payload any, timeout time.Duration) (int, []byte, error) {
	if timeout <= 0 {
		timeout = remoteCompanySkillsTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, strings.TrimRight(conn.Server, "/")+route, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := desktopServerDo(crewTeamHTTPClient(reqCtx), person, conn, req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, remoteCompanySkillsMaxBytes))
	return resp.StatusCode, data, err
}

func storeRemoteCompanySkillsCache(owner string, conn desktopConnection, resp remoteCompanySkillsListResponse) uint64 {
	resp.Withdrawals = nil
	if resp.Skills == nil {
		resp.Skills = []companyskills.SkillSummary{}
	}
	key := companySkillsCacheKey(owner, conn.ID)
	digest := companySkillsDigest(resp.Skills)
	var gen uint64
	if raw, ok := remoteCompanySkillsCache.Load(key); ok {
		prev := raw.(remoteCompanySkillsCacheEntry)
		if prev.digest == digest && prev.gen > 0 {
			gen = prev.gen
		}
	}
	if gen == 0 {
		gen = atomic.AddUint64(&remoteCompanySkillsGen, 1)
		log.Printf("[COMPANY_SKILLS] event=remote_catalog_changed owner=%s server=%s skills=%d gen=%d", logUsernameForUserID(owner), conn.Name, len(resp.Skills), gen)
	}
	remoteCompanySkillsCache.Store(key, remoteCompanySkillsCacheEntry{
		at:     time.Now(),
		resp:   resp,
		digest: digest,
		gen:    gen,
	})
	return gen
}

func invalidateRemoteCompanySkillsCache(owner, connID string) {
	key := companySkillsCacheKey(owner, connID)
	atomic.AddUint64(&remoteCompanySkillsInvalidGen, 1)
	remoteCompanySkillsCache.Delete(key)
	remoteCompanySkillsFlight.Forget(key)
	atomic.AddUint64(&remoteCompanySkillsGen, 1)
	invalidateRemoteSharedGuidanceCache(owner, connID)
}

func filterCompanySkillSummaries(items []companyskills.SkillSummary, query string) []companyskills.SkillSummary {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return items
	}
	out := make([]companyskills.SkillSummary, 0, len(items))
	for _, it := range items {
		hay := strings.ToLower(it.Slug + " " + it.Name + " " + it.Description + " " + it.PublishedByName)
		if strings.Contains(hay, q) {
			out = append(out, it)
		}
	}
	return out
}

// remoteCompanySkillsListFresh fetches the live Company Skills list from the linked company server.
// Returns result in {"ok", "sign_in", "unreachable", "refused"}.
func remoteCompanySkillsListFresh(ctx context.Context, person string, conn desktopConnection, query string) (remoteCompanySkillsListResponse, string, *companyskills.Error) {
	route := "/api/company-skills"
	if q := strings.TrimSpace(query); q != "" {
		route += "?query=" + url.QueryEscape(q)
	} else if ctx.Value(pluginWithdrawalListKey{}) == true {
		route += "?withdrawals=1"
	}
	started := time.Now()
	startInvalidGen := atomic.LoadUint64(&remoteCompanySkillsInvalidGen)
	status, body, err := remoteCompanySkillsDo(ctx, person, conn, http.MethodGet, route, nil, remoteCompanySkillsTimeout)
	if err != nil {
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=list result=unreachable ms=%d reason=%q", logUsernameForUserID(person), conn.Name, time.Since(started).Milliseconds(), err)
		return remoteCompanySkillsListResponse{}, "unreachable", &companyskills.Error{Code: "BUSY", Message: "Could not reach company server " + conn.Name + "."}
	}
	if status == http.StatusUnauthorized {
		invalidateRemoteCompanySkillsCache(person, conn.ID)
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=list result=sign_in ms=%d reason=unauthorized", logUsernameForUserID(person), conn.Name, time.Since(started).Milliseconds())
		return remoteCompanySkillsListResponse{}, "sign_in", &companyskills.Error{Code: "UNAUTHENTICATED", Message: "Sign in to " + conn.Name + " in Settings to use Company Skills."}
	}
	if status != http.StatusOK {
		csErr := parseRemoteCompanySkillsError(status, body, fmt.Sprintf("Company server %s returned HTTP %d.", conn.Name, status))
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=list result=refused status=%d ms=%d reason=%s", logUsernameForUserID(person), conn.Name, status, time.Since(started).Milliseconds(), csErr.Code)
		return remoteCompanySkillsListResponse{}, "refused", csErr
	}
	var out remoteCompanySkillsListResponse
	if json.Unmarshal(body, &out) != nil {
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=list result=refused ms=%d reason=invalid_json", logUsernameForUserID(person), conn.Name, time.Since(started).Milliseconds())
		return remoteCompanySkillsListResponse{}, "refused", &companyskills.Error{Code: "BUSY", Message: "Invalid Company Skills response from " + conn.Name + "."}
	}
	if out.Skills == nil {
		out.PluginCatalogComplete = false
		out.Skills = []companyskills.SkillSummary{}
	}
	if strings.TrimSpace(query) == "" && atomic.LoadUint64(&remoteCompanySkillsInvalidGen) == startInvalidGen {
		storeRemoteCompanySkillsCache(person, conn, out)
	}
	log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=list result=ok count=%d ms=%d", logUsernameForUserID(person), conn.Name, len(out.Skills), time.Since(started).Milliseconds())
	return out, "ok", nil
}

type remoteCompanySkillsFlightResult struct {
	resp   remoteCompanySkillsListResponse
	result string
}

func remoteCompanySkillsListSingleflight(ctx context.Context, key, person string, conn desktopConnection) (remoteCompanySkillsListResponse, string) {
	ch := remoteCompanySkillsFlight.DoChan(key, func() (any, error) {
		out, result, _ := remoteCompanySkillsListFresh(context.Background(), person, conn, "")
		return remoteCompanySkillsFlightResult{resp: out, result: result}, nil
	})
	select {
	case <-ctx.Done():
		return remoteCompanySkillsListResponse{}, "canceled"
	case res := <-ch:
		val, _ := res.Val.(remoteCompanySkillsFlightResult)
		return val.resp, val.result
	}
}

// remoteCompanySkillsListCached serves hot-path Company Skills reads using stale-while-revalidate.
// When allowBlocking is false (turn-start and interactive picker fast paths), a cold cache triggers
// one singleflight background fetch and returns (empty, 0, false) immediately so hot paths never
// block on cross-network latency.
func remoteCompanySkillsListCached(ctx context.Context, person string, conn desktopConnection, allowBlocking bool) (remoteCompanySkillsListResponse, uint64, bool) {
	resp, gen, ready, _ := remoteCompanySkillsListCachedSource(ctx, person, conn, allowBlocking)
	return resp, gen, ready
}

func remoteCompanySkillsListCachedSource(ctx context.Context, person string, conn desktopConnection, allowBlocking bool) (remoteCompanySkillsListResponse, uint64, bool, string) {
	key := companySkillsCacheKey(person, conn.ID)
	var stale remoteCompanySkillsCacheEntry
	hasStale := false
	if raw, ok := remoteCompanySkillsCache.Load(key); ok {
		entry := raw.(remoteCompanySkillsCacheEntry)
		age := time.Since(entry.at)
		if age < remoteCompanySkillsFresh {
			return entry.resp, entry.gen, true, "cache_fresh"
		}
		if age < remoteCompanySkillsStaleMax {
			stale = entry
			hasStale = true
		}
	}
	triggerBg := func() {
		if _, already := remoteCompanySkillsRefreshing.LoadOrStore(key, struct{}{}); !already {
			go func(key, person string, conn desktopConnection) {
				defer remoteCompanySkillsRefreshing.Delete(key)
				_, _ = remoteCompanySkillsListSingleflight(context.Background(), key, person, conn)
			}(key, person, conn)
		}
	}
	if hasStale {
		triggerBg()
		return stale.resp, stale.gen, true, "cache_stale"
	}
	if !allowBlocking {
		triggerBg()
		return remoteCompanySkillsListResponse{}, 0, false, "cold_async"
	}
	out, result := remoteCompanySkillsListSingleflight(ctx, key, person, conn)
	if result != "ok" {
		return remoteCompanySkillsListResponse{}, 0, false, "unavailable"
	}
	if raw, ok := remoteCompanySkillsCache.Load(key); ok {
		entry := raw.(remoteCompanySkillsCacheEntry)
		return entry.resp, entry.gen, true, "live"
	}
	return out, atomic.LoadUint64(&remoteCompanySkillsGen), true, "live"
}

func remoteCompanySkillGet(ctx context.Context, person, workspace, slug string) (*companyskills.SkillPackage, error) {
	conn, ok, reason := companySkillsRemoteServerFor(person, workspace)
	if !ok {
		logOnChange("company_skills_get|"+person+"|"+workspace, "[COMPANY_SKILLS] event=remote_sync_skipped owner=%s workspace=%q op=get reason=%s", logUsernameForUserID(person), workspace, reason)
		return nil, remoteCompanySkillsNotLinkedError(reason)
	}
	return remoteCompanySkillGetFrom(ctx, person, conn, slug)
}

func remoteCompanySkillGetFrom(ctx context.Context, person string, conn desktopConnection, slug string) (*companyskills.SkillPackage, error) {
	norm := companyskills.NormalizeSlug(slug)
	if norm == "" {
		return nil, &companyskills.Error{Code: "INVALID_ARGUMENT", Message: "Skill slug is required."}
	}
	started := time.Now()
	status, body, err := remoteCompanySkillsDo(ctx, person, conn, http.MethodGet, "/api/company-skills/"+url.PathEscape(norm), nil, remoteCompanySkillsPkgTimeout)
	if err != nil {
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=get slug=%s result=unreachable ms=%d reason=%q", logUsernameForUserID(person), conn.Name, norm, time.Since(started).Milliseconds(), err)
		return nil, &companyskills.Error{Code: "BUSY", Message: "Could not reach company server " + conn.Name + "."}
	}
	if status == http.StatusUnauthorized {
		remoteCompanySkillsCache.Delete(companySkillsCacheKey(person, conn.ID))
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=get slug=%s result=sign_in ms=%d reason=unauthorized", logUsernameForUserID(person), conn.Name, norm, time.Since(started).Milliseconds())
		return nil, &companyskills.Error{Code: "UNAUTHENTICATED", Message: "Sign in to " + conn.Name + " in Settings to use Company Skills."}
	}
	if status != http.StatusOK {
		csErr := parseRemoteCompanySkillsError(status, body, fmt.Sprintf("Could not fetch company skill %s (HTTP %d).", norm, status))
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=get slug=%s result=refused status=%d ms=%d reason=%s", logUsernameForUserID(person), conn.Name, norm, status, time.Since(started).Milliseconds(), csErr.Code)
		return nil, csErr
	}
	var pkg companyskills.SkillPackage
	if json.Unmarshal(body, &pkg) != nil {
		return nil, &companyskills.Error{Code: "BUSY", Message: "Invalid skill package from " + conn.Name + "."}
	}
	log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=get slug=%s result=ok files=%d ms=%d", logUsernameForUserID(person), conn.Name, norm, len(pkg.Files), time.Since(started).Milliseconds())
	return &pkg, nil
}

func remoteCompanySkillTargets(ctx context.Context, person, workspace, query string) ([]companySkillTargetPerson, []companySkillTargetTeam, error) {
	conn, ok, reason := companySkillsRemoteServerFor(person, workspace)
	if !ok {
		return nil, nil, remoteCompanySkillsNotLinkedError(reason)
	}
	route := "/api/company-skills/targets"
	if q := strings.TrimSpace(query); q != "" {
		route += "?query=" + url.QueryEscape(q)
	}
	started := time.Now()
	status, body, err := remoteCompanySkillsDo(ctx, person, conn, http.MethodGet, route, nil, remoteCompanySkillsTimeout)
	if err != nil {
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=targets result=unreachable ms=%d reason=%q", logUsernameForUserID(person), conn.Name, time.Since(started).Milliseconds(), err)
		return nil, nil, &companyskills.Error{Code: "BUSY", Message: "Could not reach company server " + conn.Name + "."}
	}
	if status == http.StatusNotFound {
		// Older company servers before /api/company-skills/targets still expose /api/users/directory.
		dStatus, dBody, dErr := remoteCompanySkillsDo(ctx, person, conn, http.MethodGet, "/api/users/directory", nil, remoteCompanySkillsTimeout)
		if dErr == nil && dStatus == http.StatusOK {
			var dir struct {
				Users []companySkillTargetPerson `json:"users"`
			}
			if json.Unmarshal(dBody, &dir) == nil {
				q := strings.ToLower(strings.TrimSpace(query))
				people := make([]companySkillTargetPerson, 0, len(dir.Users))
				for _, u := range dir.Users {
					if q != "" {
						hay := strings.ToLower(u.ID + " " + u.Name + " " + u.Username + " " + u.Email)
						if !strings.Contains(hay, q) {
							continue
						}
					}
					people = append(people, u)
				}
				return people, []companySkillTargetTeam{}, nil
			}
		}
	}
	if status != http.StatusOK {
		return nil, nil, parseRemoteCompanySkillsError(status, body, fmt.Sprintf("Could not list company skill targets (HTTP %d).", status))
	}
	var out struct {
		People []companySkillTargetPerson `json:"people"`
		Teams  []companySkillTargetTeam   `json:"teams"`
	}
	if json.Unmarshal(body, &out) != nil {
		return nil, nil, &companyskills.Error{Code: "BUSY", Message: "Invalid targets response from " + conn.Name + "."}
	}
	if out.People == nil {
		out.People = []companySkillTargetPerson{}
	}
	if out.Teams == nil {
		out.Teams = []companySkillTargetTeam{}
	}
	log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=targets result=ok people=%d teams=%d ms=%d", logUsernameForUserID(person), conn.Name, len(out.People), len(out.Teams), time.Since(started).Milliseconds())
	return out.People, out.Teams, nil
}

func remoteCompanySkillPublish(ctx context.Context, person, workspace string, payload map[string]any) (companyskills.SkillSummary, error) {
	conn, ok, reason := companySkillsRemoteServerFor(person, workspace)
	if !ok {
		return companyskills.SkillSummary{}, remoteCompanySkillsNotLinkedError(reason)
	}
	started := time.Now()
	status, body, err := remoteCompanySkillsDo(ctx, person, conn, http.MethodPost, "/api/company-skills", payload, remoteCompanySkillsPkgTimeout)
	if err != nil {
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=publish result=unreachable ms=%d reason=%q", logUsernameForUserID(person), conn.Name, time.Since(started).Milliseconds(), err)
		return companyskills.SkillSummary{}, &companyskills.Error{Code: "BUSY", Message: "Could not reach company server " + conn.Name + "."}
	}
	if status != http.StatusOK {
		csErr := parseRemoteCompanySkillsError(status, body, fmt.Sprintf("Publish failed on %s (HTTP %d).", conn.Name, status))
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=publish result=refused status=%d ms=%d reason=%s", logUsernameForUserID(person), conn.Name, status, time.Since(started).Milliseconds(), csErr.Code)
		return companyskills.SkillSummary{}, csErr
	}
	var summary companyskills.SkillSummary
	if json.Unmarshal(body, &summary) != nil {
		return companyskills.SkillSummary{}, &companyskills.Error{Code: "BUSY", Message: "Invalid publish response from " + conn.Name + "."}
	}
	invalidateRemoteCompanySkillsCache(person, conn.ID)
	log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=publish slug=%s result=ok ms=%d", logUsernameForUserID(person), conn.Name, summary.Slug, time.Since(started).Milliseconds())
	return summary, nil
}

func remoteCompanySkillUpdateAccess(ctx context.Context, person, workspace, slug, access string, allowedUsers, allowedTeams []string) (companyskills.SkillSummary, error) {
	conn, ok, reason := companySkillsRemoteServerFor(person, workspace)
	if !ok {
		return companyskills.SkillSummary{}, remoteCompanySkillsNotLinkedError(reason)
	}
	norm := companyskills.NormalizeSlug(slug)
	if norm == "" {
		return companyskills.SkillSummary{}, &companyskills.Error{Code: "INVALID_ARGUMENT", Message: "Skill slug is required."}
	}
	payload := map[string]any{
		"access":        access,
		"allowed_users": allowedUsers,
		"allowed_teams": allowedTeams,
	}
	started := time.Now()
	status, body, err := remoteCompanySkillsDo(ctx, person, conn, http.MethodPut, "/api/company-skills/"+url.PathEscape(norm)+"/access", payload, remoteCompanySkillsTimeout)
	if err != nil {
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=set_access slug=%s result=unreachable ms=%d reason=%q", logUsernameForUserID(person), conn.Name, norm, time.Since(started).Milliseconds(), err)
		return companyskills.SkillSummary{}, &companyskills.Error{Code: "BUSY", Message: "Could not reach company server " + conn.Name + "."}
	}
	if status != http.StatusOK {
		csErr := parseRemoteCompanySkillsError(status, body, fmt.Sprintf("Update access failed on %s (HTTP %d).", conn.Name, status))
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=set_access slug=%s result=refused status=%d ms=%d reason=%s", logUsernameForUserID(person), conn.Name, norm, status, time.Since(started).Milliseconds(), csErr.Code)
		return companyskills.SkillSummary{}, csErr
	}
	var summary companyskills.SkillSummary
	if json.Unmarshal(body, &summary) != nil {
		return companyskills.SkillSummary{}, &companyskills.Error{Code: "BUSY", Message: "Invalid access response from " + conn.Name + "."}
	}
	invalidateRemoteCompanySkillsCache(person, conn.ID)
	log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=set_access slug=%s result=ok ms=%d", logUsernameForUserID(person), conn.Name, summary.Slug, time.Since(started).Milliseconds())
	return summary, nil
}

func remoteCompanySkillDelete(ctx context.Context, person, workspace, slug string) error {
	conn, ok, reason := companySkillsRemoteServerFor(person, workspace)
	if !ok {
		return remoteCompanySkillsNotLinkedError(reason)
	}
	norm := companyskills.NormalizeSlug(slug)
	if norm == "" {
		return &companyskills.Error{Code: "INVALID_ARGUMENT", Message: "Skill slug is required."}
	}
	started := time.Now()
	status, body, err := remoteCompanySkillsDo(ctx, person, conn, http.MethodDelete, "/api/company-skills/"+url.PathEscape(norm), nil, remoteCompanySkillsTimeout)
	if err != nil {
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=delete slug=%s result=unreachable ms=%d reason=%q", logUsernameForUserID(person), conn.Name, norm, time.Since(started).Milliseconds(), err)
		return &companyskills.Error{Code: "BUSY", Message: "Could not reach company server " + conn.Name + "."}
	}
	if status != http.StatusOK {
		csErr := parseRemoteCompanySkillsError(status, body, fmt.Sprintf("Delete failed on %s (HTTP %d).", conn.Name, status))
		log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=delete slug=%s result=refused status=%d ms=%d reason=%s", logUsernameForUserID(person), conn.Name, norm, status, time.Since(started).Milliseconds(), csErr.Code)
		return csErr
	}
	invalidateRemoteCompanySkillsCache(person, conn.ID)
	log.Printf("[COMPANY_SKILLS] event=remote_fetch owner=%s server=%s op=delete slug=%s result=ok ms=%d", logUsernameForUserID(person), conn.Name, norm, time.Since(started).Milliseconds())
	return nil
}
