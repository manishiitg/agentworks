package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The website and phone report what they see on a Crew chat's connection (PLAT-856-509), so a "my phone lost the
// chat" report can be traced from both ends. Logs only: the backend decides nothing from these. IDs and short codes,
// never message text; rate-limited per person. A screen_error is classified into a bounded safe reason=, origin=,
// normalized route shape, allowlisted component/frame tokens and stable signature (never raw client text) and logged
// through logOnChange so first occurrences and changes are kept while repeats stay quiet (PLAT-746-2041).
var clientEventKinds = map[string]bool{
	"network_offline": true, "network_online": true, "page_hidden": true, "page_visible": true,
	"reconnect_attempt": true, "reconnect_gave_up": true, "send_stuck": true, "file_open_failed": true, "mac_off_notice": true, "app_reloaded": true,
	"project_opened":      true, // a project on another connection opened here: detail is what opened it
	"project_created":     true, // a project was created from New project: detail is local/ssh/server (+ _existing / _failed)
	"project_menu_listed": true, // a newly created project appeared in the left menu: detail is local/ssh/server
	"notify_open":         true, // a Web Push notification tap opened a chat/Needs-you route: detail carries mode, ms, tab hit, event count
	"screen_error":        true, // a screen crash or uncaught error: classified into safe reason, origin, route shape, component/frame and signature
	"team_join":           true, // a Team invite step only the screen sees (#7510): detail is bar_shown, not_now, join_tapped or welcome_shown
	"team_invite_share":   true, // the invite window's "Share your agents" ticks were saved (#7510): detail is applied=,unticked=,failed= counts
}

// clientTeamJoinEvents are the invite steps the server can't see; it logs the rest where it decides.
var clientTeamJoinEvents = map[string]bool{"bar_shown": true, "not_now": true, "join_tapped": true, "welcome_shown": true}

var (
	clientEventID            = regexp.MustCompile(`^[A-Za-z0-9._:=-]{0,160}$`)
	clientEventDetail        = regexp.MustCompile(`^[a-z0-9_=.,-]{0,64}$`)
	screenErrorExtensionURL  = regexp.MustCompile(`(?i)\b(?:chrome|moz|safari|safari-web|edge|ms-browser)-extension://`)
	screenErrorAnyURL        = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s)"']+`)
	screenErrorAssetHash     = regexp.MustCompile(`-[A-Za-z0-9_-]{6,12}(\.(?:m?js|css))$`)
	screenErrorSafeComponent = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]{0,47}$`)
	screenErrorSafeIdent     = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$.]{0,47}$`)
	screenErrorSafeFile      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,48}$`)
	screenErrorSafeLineNum   = regexp.MustCompile(`^[0-9]{1,7}$`)
	screenErrorSafeToken     = regexp.MustCompile(`^[A-Za-z0-9._:/<>-]{1,160}$`)
	screenErrorSafeSig       = regexp.MustCompile(`^[a-f0-9]{8}$`)
)

var screenErrorStaticRouteSegments = map[string]bool{
	"projects": true, "d": true, "s": true, "settings": true, "appearance": true, "preview": true,
	"team": true, "dashboards": true, "brain": true, "login": true, "auth": true, "oauth": true,
	"chat": true, "shared": true, "workflows": true, "agents": true, "files": true, "report": true,
	"home": true, "new": true, "invite": true, "join": true, "mobile": true, "tasks": true,
	"automations": true, "connections": true, "notifications": true, "usage": true, "vault": true,
	"skills": true, "memory": true,
}

var screenErrorAllowedReasons = map[string]bool{
	"browser_extension": true, "dom_mutation": true, "react_hooks": true, "chunk_load": true,
	"resize_observer": true, "type_error": true, "reference_error": true, "syntax_error": true,
	"range_error": true, "network_error": true, "browser_security": true, "storage_quota": true,
	"team_agent_unavailable": true, "unhandled_rejection": true, "react_error": true,
	"window_error": true, "client_error": true,
}

var screenErrorAllowedOrigins = map[string]bool{
	"app": true, "extension": true, "vendor": true, "unknown": true,
}

type screenErrorSummary struct {
	Detail    string
	Reason    string
	Origin    string
	Route     string
	Component string
	Frame     string
	Signature string
}

const clientEventsPerMinute = 60

var clientEventBudget = struct {
	sync.Mutex
	window map[string]time.Time
	count  map[string]int
}{window: map[string]time.Time{}, count: map[string]int{}}

func clientEventAllowed(user string, now time.Time) bool {
	clientEventBudget.Lock()
	defer clientEventBudget.Unlock()
	if now.Sub(clientEventBudget.window[user]) > time.Minute {
		clientEventBudget.window[user], clientEventBudget.count[user] = now, 0
	}
	clientEventBudget.count[user]++
	return clientEventBudget.count[user] <= clientEventsPerMinute
}

func handleClientEvent(w http.ResponseWriter, r *http.Request) {
	user := GetUserIDFromContext(r.Context())
	if user == "" {
		externalError(w, 401, "sign_in", "Sign in first.")
		return
	}
	var in struct {
		Kind         string `json:"kind"`
		Project      string `json:"project"`
		Conversation string `json:"conversation"`
		Submission   string `json:"submission"`
		Detail       string `json:"detail"`
		Message      string `json:"message"`
		Stack        string `json:"stack"`
		Route        string `json:"route"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || !clientEventKinds[in.Kind] ||
		!clientEventID.MatchString(in.Project) || !clientEventID.MatchString(in.Conversation) || !clientEventID.MatchString(in.Submission) || !clientEventDetail.MatchString(in.Detail) {
		externalError(w, 400, "invalid_event", "Send a known event kind with IDs and a short code.")
		return
	}
	if !clientEventAllowed(user, time.Now()) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if in.Kind == "team_invite_share" {
		log.Printf("[CREW_TEAM] event=invite_share_list project=%s actor=%s source=screen %s", logContextValue(in.Project), logUsernameForUserID(user), strings.ReplaceAll(in.Detail, ",", " "))
	} else if in.Kind == "team_join" {
		event, rest, _ := strings.Cut(in.Detail, ",")
		if !clientTeamJoinEvents[event] {
			externalError(w, 400, "invalid_event", "Send a known event kind with IDs and a short code.")
			return
		}
		log.Printf("[TEAM_JOIN] event=%s project=%s person=%s source=screen device=%s %s", event, logContextValue(in.Project), user, clientDeviceClass(r.UserAgent()), strings.ReplaceAll(rest, ",", " "))
	} else if in.Kind == "screen_error" {
		device := clientDeviceClass(r.UserAgent())
		summary := summarizeScreenError(in.Detail, in.Route, in.Message, in.Stack)
		logOnChange(
			"client_screen_error|"+user+"|"+device+"|"+summary.Detail+"|"+summary.Signature,
			"[CLIENT_EVENT] username=%s device=%s project=%s kind=screen_error detail=%s reason=%s origin=%s route=%s component=%s frame=%s sig=%s",
			logUsernameForUserID(user), device, logContextValue(in.Project), summary.Detail, summary.Reason, summary.Origin, summary.Route, summary.Component, summary.Frame, summary.Signature,
		)
	} else {
		log.Printf("[CLIENT_EVENT] username=%s device=%s project=%s conversation=%s submission=%s kind=%s detail=%s", logUsernameForUserID(user), clientDeviceClass(r.UserAgent()), logContextValue(in.Project), logContextValue(in.Conversation), logContextValue(in.Submission), in.Kind, logContextValue(in.Detail))
	}
	w.WriteHeader(http.StatusNoContent)
}

func summarizeScreenError(detail, route, message, stack string) screenErrorSummary {
	safeDetail := logContextValue(detail)
	if !clientEventDetail.MatchString(detail) {
		safeDetail = missingServerLogContextValue
	}
	origin := classifyScreenErrorOrigin(stack)
	reason := classifyScreenErrorReason(safeDetail, origin, message, stack)
	normRoute := normalizeScreenErrorRoute(route)
	component := extractScreenErrorComponent(stack)
	frame := extractScreenErrorFrame(stack, origin)
	sig := screenErrorSignature(safeDetail, reason, origin, component, frame)
	return screenErrorSummary{
		Detail:    safeDetail,
		Reason:    reason,
		Origin:    origin,
		Route:     normRoute,
		Component: component,
		Frame:     frame,
		Signature: sig,
	}
}

func screenErrorSignature(detail, reason, origin, component, frame string) string {
	sum := sha256.Sum256([]byte(detail + "|" + reason + "|" + origin + "|" + component + "|" + frame))
	return hex.EncodeToString(sum[:4])
}

func isVendorFrameURL(u string) bool {
	return strings.Contains(u, "/node_modules/") ||
		strings.Contains(u, "react-dom") ||
		strings.Contains(u, "react_refresh") ||
		strings.Contains(u, "@vite/client")
}

func classifyScreenErrorOrigin(stack string) string {
	urls := screenErrorAnyURL.FindAllString(stack, -1)
	if len(urls) == 0 {
		return "unknown"
	}
	var hasExt, hasVendor, hasApp bool
	for _, u := range urls {
		if screenErrorExtensionURL.MatchString(u) {
			hasExt = true
			continue
		}
		if isVendorFrameURL(u) {
			hasVendor = true
			continue
		}
		lower := strings.ToLower(u)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.Contains(u, "/src/") || strings.Contains(u, "/assets/") {
			hasApp = true
		}
	}
	if hasExt && !hasApp && !hasVendor {
		return "extension"
	}
	if hasApp {
		return "app"
	}
	if hasVendor {
		return "vendor"
	}
	if hasExt {
		return "extension"
	}
	return "unknown"
}

func classifyScreenErrorReason(detail, origin, message, stack string) string {
	if origin == "extension" {
		return "browser_extension"
	}
	if strings.HasPrefix(detail, "team_agent_unavailable") {
		return "team_agent_unavailable"
	}
	probe := strings.ToLower(strings.TrimSpace(message))
	if probe == "" {
		probe = strings.ToLower(strings.TrimSpace(stack))
	}
	switch {
	case strings.Contains(probe, "removechild") || strings.Contains(probe, "insertbefore") || strings.Contains(probe, "notfounderror"):
		return "dom_mutation"
	case strings.Contains(probe, "rendered fewer hooks") || strings.Contains(probe, "rendered more hooks") || strings.Contains(probe, "invalid hook call"):
		return "react_hooks"
	case strings.Contains(probe, "dynamically imported module") || strings.Contains(probe, "loading chunk") || strings.Contains(probe, "chunkloaderror") || strings.Contains(probe, "importing a module script failed"):
		return "chunk_load"
	case strings.Contains(probe, "resizeobserver loop"):
		return "resize_observer"
	case strings.Contains(probe, "cannot read propert") || strings.Contains(probe, "undefined is not an object") || strings.Contains(probe, "null is not an object") || strings.Contains(probe, "is not a function") || strings.Contains(probe, "typeerror"):
		return "type_error"
	case strings.Contains(probe, "referenceerror") || strings.Contains(probe, "is not defined"):
		return "reference_error"
	case strings.Contains(probe, "syntaxerror") || strings.Contains(probe, "unexpected token"):
		return "syntax_error"
	case strings.Contains(probe, "rangeerror") || strings.Contains(probe, "maximum call stack"):
		return "range_error"
	case strings.Contains(probe, "networkerror") || strings.Contains(probe, "failed to fetch") || strings.Contains(probe, "load failed") || strings.Contains(probe, "aborterror"):
		return "network_error"
	case strings.Contains(probe, "securityerror"):
		return "browser_security"
	case strings.Contains(probe, "quotaexceedederror"):
		return "storage_quota"
	}
	switch detail {
	case "unhandledrejection":
		return "unhandled_rejection"
	case "react":
		return "react_error"
	case "window.error":
		return "window_error"
	default:
		return "client_error"
	}
}

func normalizeScreenErrorRoute(route string) string {
	route = strings.TrimSpace(route)
	if route == "" || route == missingServerLogContextValue {
		return missingServerLogContextValue
	}
	if i := strings.IndexAny(route, "?#"); i >= 0 {
		route = route[:i]
	}
	parts := strings.Split(route, "/")
	out := make([]string, 0, 4)
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		lower := strings.ToLower(seg)
		if screenErrorStaticRouteSegments[lower] {
			out = append(out, lower)
		} else {
			out = append(out, ":id")
		}
		if len(out) == 4 {
			break
		}
	}
	if len(out) == 0 {
		return "/"
	}
	return "/" + strings.Join(out, "/")
}

func splitScreenErrorStackLines(stack string) []string {
	raw := strings.ReplaceAll(stack, "\r", "")
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		for _, part := range strings.Split(line, " | ") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func extractScreenErrorComponent(stack string) string {
	for _, line := range splitScreenErrorStackLines(stack) {
		rest, ok := strings.CutPrefix(line, "components:")
		if !ok {
			continue
		}
		names := make([]string, 0, 3)
		for _, raw := range strings.Split(rest, "<") {
			name := strings.TrimSpace(raw)
			if screenErrorSafeComponent.MatchString(name) {
				names = append(names, name)
				if len(names) == 3 {
					break
				}
			}
		}
		if len(names) > 0 {
			return strings.Join(names, "<")
		}
	}
	return missingServerLogContextValue
}

func extractScreenErrorFrame(stack, origin string) string {
	if origin == "extension" {
		return "extension"
	}
	lines := splitScreenErrorStackLines(stack)
	var vendorFn string
	for _, line := range lines {
		if strings.HasPrefix(line, "components:") {
			continue
		}
		u := screenErrorAnyURL.FindString(line)
		if u == "" || screenErrorExtensionURL.MatchString(u) {
			continue
		}
		if isVendorFrameURL(u) {
			if vendorFn == "" {
				vendorFn = extractFrameFunction(line)
			}
			continue
		}
		if frame := extractFileLineFromURL(u); frame != "" {
			return frame
		}
	}
	if vendorFn != "" {
		return vendorFn
	}
	if origin == "vendor" {
		return "vendor"
	}
	return missingServerLogContextValue
}

func extractFrameFunction(line string) string {
	rest, ok := strings.CutPrefix(line, "at ")
	if !ok {
		return ""
	}
	rest = strings.TrimPrefix(strings.TrimSpace(rest), "new ")
	fn, _, _ := strings.Cut(rest, " ")
	fn = strings.TrimPrefix(fn, "Object.")
	if screenErrorSafeIdent.MatchString(fn) {
		return fn
	}
	return ""
}

func extractFileLineFromURL(u string) string {
	// URLs in JS stacks look like https://host/assets/index-Hash123.js:2:10767 or
	// http://127.0.0.1:51733/src/components/Foo.tsx?t=123:119:39.
	lineNum := ""
	trimmed := u
	// Strip :col and :line from the end (after the scheme/host).
	if idx := strings.Index(trimmed, "://"); idx >= 0 {
		pathStart := strings.Index(trimmed[idx+3:], "/")
		if pathStart < 0 {
			return ""
		}
		pathPart := trimmed[idx+3+pathStart:]
		// Pull trailing :line or :line:col before trimming query.
		if c1 := strings.LastIndex(pathPart, ":"); c1 > 0 {
			tail := pathPart[c1+1:]
			if screenErrorSafeLineNum.MatchString(tail) {
				before := pathPart[:c1]
				if c2 := strings.LastIndex(before, ":"); c2 > 0 && screenErrorSafeLineNum.MatchString(before[c2+1:]) {
					lineNum = before[c2+1:]
					pathPart = before[:c2]
				} else {
					lineNum = tail
					pathPart = before
				}
			}
		}
		if q := strings.IndexAny(pathPart, "?#"); q >= 0 {
			pathPart = pathPart[:q]
		}
		base := pathPart
		if slash := strings.LastIndex(base, "/"); slash >= 0 {
			base = base[slash+1:]
		}
		base = screenErrorAssetHash.ReplaceAllString(base, "$1")
		if !screenErrorSafeFile.MatchString(base) {
			return ""
		}
		if lineNum != "" {
			return base + ":" + lineNum
		}
		return base
	}
	return ""
}

// parseForwardedScreenError normalizes a Mac-forwarded [CLIENT_EVENT] kind=screen_error line (either legacy lines
// carrying raw message=/stack= text or already-classified lines) into safe structured fields with no raw client text.
func parseForwardedScreenError(line string) (string, screenErrorSummary, bool) {
	if !strings.Contains(line, "[CLIENT_EVENT]") || !strings.Contains(line, "kind=screen_error") {
		return "", screenErrorSummary{}, false
	}
	project := extractLogFieldToken(line, "project=")
	detail := extractLogFieldToken(line, "detail=")
	hasRaw := strings.Contains(line, "message=") || strings.Contains(line, "stack=")
	if !hasRaw {
		reason := extractLogFieldToken(line, "reason=")
		origin := extractLogFieldToken(line, "origin=")
		route := normalizeScreenErrorRoute(extractLogFieldToken(line, "route="))
		component := extractLogFieldToken(line, "component=")
		frame := extractLogFieldToken(line, "frame=")
		sig := extractLogFieldToken(line, "sig=")
		if screenErrorAllowedReasons[reason] && screenErrorAllowedOrigins[origin] &&
			screenErrorSafeToken.MatchString(component) && screenErrorSafeToken.MatchString(frame) &&
			screenErrorSafeSig.MatchString(sig) && clientEventDetail.MatchString(detail) {
			return project, screenErrorSummary{
				Detail:    logContextValue(detail),
				Reason:    reason,
				Origin:    origin,
				Route:     route,
				Component: component,
				Frame:     frame,
				Signature: sig,
			}, true
		}
	}
	route := extractQuotedLogField(line, "route=")
	if route == "" {
		route = extractLogFieldToken(line, "route=")
	}
	message := extractQuotedLogField(line, "message=")
	stack := extractQuotedLogField(line, "stack=")
	return project, summarizeScreenError(detail, route, message, stack), true
}

func extractLogFieldToken(line, prefix string) string {
	idx := strings.Index(line, " "+prefix)
	if idx >= 0 {
		idx++
	} else if strings.HasPrefix(line, prefix) {
		idx = 0
	} else {
		return ""
	}
	rest := line[idx+len(prefix):]
	if end := strings.IndexByte(rest, ' '); end >= 0 {
		return rest[:end]
	}
	return rest
}

func extractQuotedLogField(line, prefix string) string {
	idx := strings.Index(line, " "+prefix+`"`)
	if idx >= 0 {
		idx++
	} else if strings.HasPrefix(line, prefix+`"`) {
		idx = 0
	} else {
		return ""
	}
	rest := line[idx+len(prefix):]
	if len(rest) < 2 || rest[0] != '"' {
		return ""
	}
	escaped := false
	for i := 1; i < len(rest); i++ {
		if escaped {
			escaped = false
			continue
		}
		if rest[i] == '\\' {
			escaped = true
			continue
		}
		if rest[i] == '"' {
			if unquoted, err := strconv.Unquote(rest[:i+1]); err == nil {
				return unquoted
			}
			return rest[1:i]
		}
	}
	// Truncated forwarded line without a closing quote: recover the readable text safely for classification only.
	return rest[1:]
}
