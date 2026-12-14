package server

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Update nudge (#8071, behind the update_nudge feature flag). A server tells each
// Mac that connects whether it nudges people to update and the oldest Mac app it
// supports (set by its owner in the server's private config; unset means none).
// The Mac's own backend gathers what its servers said and the app shows it; the
// Mac app's updater decides when the card turns into a banner.

const minMacAppVersionEnv = "AGENTWORKS_MIN_MAC_APP_VERSION"

// minMacAppVersion is this server's oldest supported Mac app ("" for none).
func minMacAppVersion() string {
	return crewMacAppVersion(os.Getenv(minMacAppVersionEnv))
}

// appVersionBefore reports whether version a is older than b ("1.9.0" < "1.10.0").
func appVersionBefore(a, b string) bool {
	return versionNewer(appVersionParts(b), appVersionParts(a))
}

func appVersionParts(v string) []int {
	var out []int
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".") {
		n, _ := strconv.Atoi(part)
		out = append(out, n)
	}
	return out
}

// crewRelayUpdatePolicy tells a Mac that just connected what this server says
// about updates, and logs a Mac older than the server's minimum.
func crewRelayUpdatePolicy(sock *crewMacSocket) {
	if !featureflags.On("update_nudge") {
		return
	}
	minimum := minMacAppVersion()
	if minimum != "" && sock.version != "" && appVersionBefore(sock.version, minimum) {
		log.Printf("[UPDATE] event=mac_below_minimum owner=%s device=%s mac=%q app_version=%s minimum=%s", sanitizeUserIDForPath(sock.owner), sock.device, sock.name, sock.version, minimum)
	}
	if sock.send != nil {
		_ = sock.send(crewRelayMessage{Type: "update.policy", UpdateNudge: true, MinAppVersion: minimum})
	}
}

// What each connected server told this Mac, by connection ID.
type desktopUpdatePolicy struct {
	nudge   bool
	minimum string
	server  string
}

var desktopUpdatePolicies sync.Map

func desktopUpdatePolicySet(connectionID, serverName string, msg crewRelayMessage) {
	policy := desktopUpdatePolicy{nudge: msg.UpdateNudge, minimum: crewMacAppVersion(msg.MinAppVersion), server: serverName}
	desktopUpdatePolicies.Store(connectionID, policy)
	logOnChange("update_policy|"+connectionID, "[UPDATE] event=server_policy connection=%s nudge=%t minimum=%q", connectionID, policy.nudge, policy.minimum)
}

type updateNudgeView struct {
	Nudge   bool   `json:"nudge"`             // show the growing nudge (this installation's flag, or a connected server's)
	Minimum string `json:"minimum,omitempty"` // set only when this app is older than a connected server needs
	Server  string `json:"server,omitempty"`  // the server that needs it
	Current string `json:"current,omitempty"`
}

func desktopUpdateNudgeView(current string) updateNudgeView {
	view := updateNudgeView{Nudge: featureflags.On("update_nudge"), Current: crewMacAppVersion(current)}
	desktopUpdatePolicies.Range(func(_, value any) bool {
		policy, _ := value.(desktopUpdatePolicy)
		view.Nudge = view.Nudge || policy.nudge
		if policy.minimum != "" && view.Current != "" && appVersionBefore(view.Current, policy.minimum) &&
			(view.Minimum == "" || appVersionBefore(view.Minimum, policy.minimum)) {
			view.Minimum, view.Server = policy.minimum, policy.server
		}
		return true
	})
	return view
}

// handleUpdateNudge is GET /api/update-nudge: what the Mac app's update card and banner may show.
func (api *StreamingAPI) handleUpdateNudge(w http.ResponseWriter, r *http.Request) {
	view := desktopUpdateNudgeView(desktopRelayAppVersion())
	logOnChange("update_nudge_view", "[UPDATE] event=nudge_view nudge=%t current=%s minimum=%q server=%q", view.Nudge, view.Current, view.Minimum, view.Server)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(view)
}
