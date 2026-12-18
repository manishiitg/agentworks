package server

import (
	"errors"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
)

// watcherCheckSuperseded: the check stopped because the watcher was edited or paused while it ran (#8890).
func watcherCheckSuperseded(err error) bool {
	return errors.Is(err, conditiontrigger.ErrSuperseded) || errors.Is(err, conditiontrigger.ErrPaused)
}

func watcherSupersededReason(err error) string {
	if errors.Is(err, conditiontrigger.ErrPaused) {
		return "paused"
	}
	return "settings_changed"
}

// watcherAuthErrorCodes are Slack and GitHub refusals that only a new sign-in or more permissions fix.
var watcherAuthErrorCodes = []string{"invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive", "missing_scope", "not_allowed_token_type", "bad credentials", "401 unauthorized"}

// watcherErrorNeedsReconnect decides whether the chat offers "Reconnect in Connections" for a failed check: only a
// sign-in or permission problem. Rate limits, timeouts, a missing channel or a script error show as errors without it.
func watcherErrorNeedsReconnect(err error) bool {
	if err == nil {
		return false
	}
	var noToken errSlackWaitNoToken
	if errors.As(err, &noToken) {
		return true
	}
	text := strings.ToLower(err.Error())
	code := strings.ToLower(slackWaitAPIError(err))
	for _, auth := range watcherAuthErrorCodes {
		if code == auth || strings.Contains(text, auth) {
			return true
		}
	}
	// The server's own sign-in errors tell the person to reconnect (Slack sign-in renewal, saved GitHub account).
	return strings.Contains(text, "reconnect")
}
