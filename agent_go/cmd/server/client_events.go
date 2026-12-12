package server

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The website and phone report what they see on a Crew chat's connection (PLAT-856-509), so a "my phone lost the
// chat" report can be traced from both ends. Logs only: the backend decides nothing from these. IDs and short codes,
// never message text; rate-limited per person. A screen_error also carries the error's message, the top of its stack
// and the page path (no query), so a blank screen can be traced from the server log; the Mac app forwards its own.
var clientEventKinds = map[string]bool{
	"network_offline": true, "network_online": true, "page_hidden": true, "page_visible": true,
	"reconnect_attempt": true, "reconnect_gave_up": true, "send_stuck": true, "file_open_failed": true, "mac_off_notice": true, "app_reloaded": true,
	"project_opened":      true, // a project on another connection opened here: detail is what opened it
	"project_created":     true, // a project was created from New project: detail is local/ssh/server (+ _existing / _failed)
	"project_menu_listed": true, // a newly created project appeared in the left menu: detail is local/ssh/server
	"notify_open":         true, // a Web Push notification tap opened a chat/Needs-you route: detail carries mode, ms, tab hit, event count
	"screen_error":        true, // a screen crash or uncaught error: detail is where it was caught; message, top of stack and page path
	"team_join":           true, // a Team invite step only the screen sees (#7510): detail is bar_shown, not_now, join_tapped or welcome_shown
	"team_invite_share":   true, // the invite window's "Share your agents" ticks were saved (#7510): detail is applied=,unticked=,failed= counts
}

// clientTeamJoinEvents are the invite steps the server can't see; it logs the rest where it decides.
var clientTeamJoinEvents = map[string]bool{"bar_shown": true, "not_now": true, "join_tapped": true, "welcome_shown": true}

var (
	clientEventID     = regexp.MustCompile(`^[A-Za-z0-9._:=-]{0,160}$`)
	clientEventDetail = regexp.MustCompile(`^[a-z0-9_=.,-]{0,64}$`)
)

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
		log.Printf("[CLIENT_EVENT] username=%s device=%s project=%s kind=screen_error detail=%s route=%q message=%q stack=%q", logUsernameForUserID(user), clientDeviceClass(r.UserAgent()), logContextValue(in.Project), logContextValue(in.Detail), clientEventText(in.Route, 1, 200), clientEventText(in.Message, 1, 300), clientEventText(in.Stack, 4, 800))
	} else {
		log.Printf("[CLIENT_EVENT] username=%s device=%s project=%s conversation=%s submission=%s kind=%s detail=%s", logUsernameForUserID(user), clientDeviceClass(r.UserAgent()), logContextValue(in.Project), logContextValue(in.Conversation), logContextValue(in.Submission), in.Kind, logContextValue(in.Detail))
	}
	w.WriteHeader(http.StatusNoContent)
}

// clientEventText keeps the first lines of a screen error's text, joined with " | " and cut to max characters.
func clientEventText(text string, lines, max int) string {
	parts := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	if len(parts) > lines {
		parts = parts[:lines]
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	text = strings.Join(parts, " | ")
	if len(text) > max {
		text = text[:max]
	}
	return text
}
