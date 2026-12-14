package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/mcpagent/netguard"
	"github.com/slack-go/slack"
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
	photo, reason = api.ownSlackPicture(ctx, owner)
	return photo
}

// ownSlackPicture is the picture on the person's own Slack sign-in, or "" and why not.
func (api *StreamingAPI) ownSlackPicture(ctx context.Context, owner string) (string, string) {
	account, ok, err := ownVaultSlack(ctx, owner)
	if err != nil || !ok || account.Status != "active" {
		return "", "no_personal_slack"
	}
	token, id, err := api.slackWaitToken(ctx, owner, vaultServerName(account.ID))
	if err != nil || id != account.ID {
		return "", "account_unavailable"
	}
	identity, err := fetchSlackAuthTestIdentity(ctx, token)
	if err != nil || identity.UserID == "" {
		return "", "account_unavailable"
	}
	user, err := slackWaitClient(token).GetUserInfoContext(ctx, identity.UserID)
	if err != nil || user == nil || user.ID != identity.UserID || user.IsBot {
		return "", "profile_unavailable"
	}
	return slackProfileJPEG(ctx, user)
}

// companySlackPicture is the picture of the person with this email in the company Slack (the server's own Slack app,
// with users:read and users:read.email), or "" and why not (#8027).
var companySlackPicture = func(ctx context.Context, email string) (string, string) {
	conn, found := slackAppConnection("")
	if !found || strings.TrimSpace(conn.WorkspacePath) != "" || !conn.Enabled || strings.TrimSpace(conn.BotToken) == "" {
		return "", "no_company_slack"
	}
	if strings.TrimSpace(email) == "" {
		return "", "no_email"
	}
	user, err := slackWaitClient(conn.BotToken).GetUserByEmailContext(ctx, strings.ToLower(strings.TrimSpace(email)))
	if err != nil {
		if strings.Contains(err.Error(), "missing_scope") {
			return "", "missing_scope"
		}
		if strings.Contains(err.Error(), "users_not_found") {
			return "", "not_in_slack"
		}
		return "", "lookup_failed"
	}
	if user == nil || user.IsBot || user.Deleted || !strings.EqualFold(strings.TrimSpace(user.Profile.Email), strings.TrimSpace(email)) {
		return "", "not_in_slack"
	}
	return slackProfileJPEG(ctx, user)
}

// slackProfileJPEG downloads a Slack profile's own picture (never Slack's default one) as the stored small JPEG.
func slackProfileJPEG(ctx context.Context, user *slack.User) (string, string) {
	picture := firstNonEmptyTrimmed(user.Profile.Image192, user.Profile.Image512, user.Profile.Image72)
	if !slackProfileImageAllowed(picture) {
		return "", "no_picture"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, picture, nil)
	if err != nil {
		return "", "image_unavailable"
	}
	client := netguard.Client(5 * time.Second)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return "", "image_unavailable"
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", "image_unavailable"
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, avatarInputBytes+1))
	if err != nil || len(data) == 0 {
		return "", "image_unavailable"
	}
	result, err := normalizeUserAvatar(userAvatarRequest{Operation: "set", Image: data})
	if err != nil {
		return "", "image_unavailable"
	}
	return result.JPEG, "ready"
}

func slackProfileImageAllowed(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" &&
		strings.HasSuffix(strings.ToLower(u.Hostname()), ".slack-edge.com") && !strings.Contains(u.Path, "/img/avatars/")
}

// slackAvatarPrefillTried keeps the pre-fill to one try per person while the server runs.
var slackAvatarPrefillTried sync.Map

// prefillSlackAvatar gives a person who signs in with no picture their Slack one (owner, 14 Dec, #8027): from the
// company Slack by their email, else from their own Slack sign-in. It never replaces a picture they set, and saves it
// with no set time, so a picture the person sets anywhere (and the Mac app copies between servers) always wins.
func (api *StreamingAPI) prefillSlackAvatar(userID string) {
	if IsLocalMode() || strings.TrimSpace(userID) == "" {
		return
	}
	if dir, err := loadUserDirectory(); err != nil || dir == nil || dir.byID(userID) == nil || dir.byID(userID).Avatar != nil {
		return
	}
	if _, tried := slackAvatarPrefillTried.LoadOrStore(userID, true); tried {
		return
	}
	go api.runSlackAvatarPrefill(userID)
}

func (api *StreamingAPI) runSlackAvatarPrefill(userID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, source, reason := "skipped", "", ""
	defer func() {
		log.Printf("[PROFILE_AVATAR] event=slack_prefill user=%q result=%s source=%s reason=%s", userID, result, firstNonEmptyTrimmed(source, "none"), reason)
	}()
	dir, err := loadUserDirectory()
	if err != nil || dir == nil || dir.byID(userID) == nil {
		reason = "no_account"
		return
	}
	email := dir.byID(userID).Email
	photo, why := companySlackPicture(ctx, email)
	source = "company_slack"
	if photo == "" {
		own, ownWhy := api.ownSlackPicture(ctx, userID)
		if own == "" {
			reason = why + "," + ownWhy
			source = ""
			return
		}
		photo, source = own, "own_slack"
	}
	userDirectoryMutationMu.Lock()
	defer userDirectoryMutationMu.Unlock()
	file, err := readUserDirectoryFile()
	if err != nil {
		result, reason = "failed", "account_read_failed"
		return
	}
	rec := file.byID(userID)
	switch {
	case rec == nil:
		reason = "no_account"
		return
	case rec.Avatar != nil:
		reason = "has_picture"
		return
	}
	digest := sha256.Sum256([]byte("\x00\x00" + photo))
	rec.Avatar, rec.AvatarUpdatedAt = &userAvatar{JPEG: photo, Revision: hex.EncodeToString(digest[:12])}, ""
	if err := saveUserDirectory(file); err != nil {
		result, reason = "failed", "account_write_failed"
		return
	}
	result, reason = "saved", "ready"
}
