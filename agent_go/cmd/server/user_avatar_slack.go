package server

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/manishiitg/mcpagent/netguard"
)

// A preview is not a save. Only the authenticated person's own Slack sign-in
// supplies both the identity and image. No project selection or caller URL.
func (api *StreamingAPI) slackPicturePreview(parent context.Context, owner string) (photo string) {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	reason := "no_personal_slack"
	defer func() {
		log.Printf("[PROFILE_AVATAR] event=slack_preview user=%q available=%t reason=%s", owner, photo != "", reason)
	}()
	account, ok, err := ownVaultSlack(ctx, owner)
	if err != nil || !ok || account.Status != "active" {
		return ""
	}
	reason = "account_unavailable"
	token, id, err := api.slackWaitToken(ctx, owner, vaultServerName(account.ID))
	if err != nil || id != account.ID {
		return ""
	}
	identity, err := fetchSlackAuthTestIdentity(ctx, token)
	if err != nil || identity.UserID == "" {
		return ""
	}
	reason = "profile_unavailable"
	user, err := slackWaitClient(token).GetUserInfoContext(ctx, identity.UserID)
	if err != nil || user == nil || user.ID != identity.UserID || user.IsBot {
		return ""
	}
	picture := firstNonEmptyTrimmed(user.Profile.Image192, user.Profile.Image512, user.Profile.Image72)
	if !slackProfileImageAllowed(picture) {
		return ""
	}
	reason = "image_unavailable"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, picture, nil)
	if err != nil {
		return ""
	}
	client := netguard.Client(5 * time.Second)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, avatarInputBytes+1))
	if err != nil || len(data) == 0 {
		return ""
	}
	result, err := normalizeUserAvatar(userAvatarRequest{Operation: "set", Image: data})
	if err != nil {
		return ""
	}
	reason = "ready"
	return result.JPEG
}

func slackProfileImageAllowed(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" &&
		strings.HasSuffix(strings.ToLower(u.Hostname()), ".slack-edge.com") && !strings.Contains(u.Path, "/img/avatars/")
}
