package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Set once, show everywhere (#5229): the Mac app keeps the person's picture the same on this Mac and on every server
// it is signed in to. The newest change wins, by the time it was set: a change on the Mac is copied to the servers,
// and a change made on a server's website (or by an agent there) is copied to the Mac and from it to the other
// servers. A copy keeps the original time, so copies never bounce back. A server that is offline catches up when the
// Mac next reaches it (it comes online, or its project list loads).

const avatarSyncTimeout = 15 * time.Second
const avatarSyncEvery = 2 * time.Minute

var avatarSyncState = struct {
	sync.Mutex
	last    map[string]time.Time
	running map[string]bool
}{last: map[string]time.Time{}, running: map[string]bool{}}

// syncAvatarSoon checks one server in the background, at most every couple of minutes.
func (api *StreamingAPI) syncAvatarSoon(owner string, c desktopConnection, trigger string) {
	if !IsLocalMode() || owner == "" || c.ID == "" || c.Token == "" {
		return
	}
	key := owner + "\x00" + c.ID
	avatarSyncState.Lock()
	if avatarSyncState.running[key] || time.Since(avatarSyncState.last[key]) < avatarSyncEvery {
		avatarSyncState.Unlock()
		return
	}
	avatarSyncState.running[key], avatarSyncState.last[key] = true, time.Now()
	avatarSyncState.Unlock()
	go func() {
		defer func() {
			avatarSyncState.Lock()
			delete(avatarSyncState.running, key)
			avatarSyncState.Unlock()
		}()
		defer recoverDetachedGoroutine("avatar_sync", c.ID)
		ctx, cancel := context.WithTimeout(context.Background(), avatarSyncTimeout)
		defer cancel()
		if syncAvatarWith(ctx, owner, c, trigger) == "pulled" {
			api.syncAvatarAll(owner, c.ID, "pulled")
		}
	}()
}

// syncAvatarAll copies the Mac's picture to every signed-in server except one, in parallel, and waits for them.
func (api *StreamingAPI) syncAvatarAll(owner, except, trigger string) {
	desktopConnectionsMu.Lock()
	records, err := readDesktopConnections(owner)
	desktopConnectionsMu.Unlock()
	if err != nil {
		log.Printf("[PROFILE_AVATAR] event=sync user=%q result=failed reason=connections_unreadable err=%v", owner, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), avatarSyncTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, c := range records {
		if c.ID == except || c.Token == "" || c.Kind == desktopConnectionKindSSH {
			continue
		}
		wg.Add(1)
		go func(c desktopConnection) {
			defer wg.Done()
			defer recoverDetachedGoroutine("avatar_sync", c.ID)
			syncAvatarWith(ctx, owner, c, trigger)
			avatarSyncState.Lock()
			avatarSyncState.last[owner+"\x00"+c.ID] = time.Now()
			avatarSyncState.Unlock()
		}(c)
	}
	wg.Wait()
}

// syncAvatarWith brings this Mac and one server to the newest picture. It returns pushed, pulled, in_sync or failed.
func syncAvatarWith(ctx context.Context, owner string, c desktopConnection, trigger string) string {
	failed := func(reason string, err error) string {
		logOnChange("avatar_sync|"+owner+"|"+c.ID, "[PROFILE_AVATAR] event=sync connection=%s trigger=%s result=failed reason=%s err=%v", c.ID, trigger, reason, err)
		return "failed"
	}
	dir, err := loadUserDirectory()
	if err != nil || dir == nil {
		return failed("local_account_unreadable", err)
	}
	var local *UserRecord
	if rec := dir.byID(owner); rec != nil {
		own := *rec
		local = &own
	}
	localAt := ""
	localHasAvatar := false
	localUsername, localEmail := "user", ""
	if local != nil {
		localAt = local.AvatarUpdatedAt
		localHasAvatar = local.Avatar != nil && (local.Avatar.JPEG != "" || local.Avatar.Icon != "")
		if local.Username != "" {
			localUsername = local.Username
		}
		localEmail = local.Email
	}
	client := desktopHTTPClient()
	var remote ownAvatarView
	status, err := avatarServerCall(ctx, client, owner, c, http.MethodGet, "/api/account/avatar", nil, &remote)
	if err != nil {
		return failed(avatarSyncReason(status, "read"), err)
	}
	remoteHasAvatar := remote.AvatarURL != "" || remote.AvatarIcon != ""
	switch avatarSyncDirection(remote.UpdatedAt, remoteHasAvatar, localAt, localHasAvatar) {
	case 1:
		next, err := downloadAvatar(ctx, client, owner, c, remote)
		if err != nil {
			return failed("download_failed", err)
		}
		pullAt := avatarStamp(remote.UpdatedAt)
		if code, message := saveOwnAvatar(owner, localUsername, localEmail, next, pullAt); code != 0 {
			return failed("local_save_failed", fmt.Errorf("%d %s", code, message))
		}
		log.Printf("[PROFILE_AVATAR] event=sync connection=%s trigger=%s result=pulled removed=%t at=%s", c.ID, trigger, next == nil, pullAt)
		logOnChange("avatar_sync|"+owner+"|"+c.ID, "[PROFILE_AVATAR] event=sync connection=%s result=in_sync at=%s", c.ID, pullAt)
		return "pulled"
	case -1:
		if local == nil {
			return failed("no_local_account", nil)
		}
		pushAt := localAt
		if pushAt == "" {
			pushAt = avatarStamp("")
		}
		req := userAvatarRequest{Operation: "remove", UpdatedAt: pushAt}
		if a := local.Avatar; a != nil {
			req.Operation, req.Color = "set", a.Color
			if a.JPEG != "" {
				if req.Image, err = base64.StdEncoding.DecodeString(a.JPEG); err != nil {
					return failed("local_picture_unreadable", err)
				}
			} else {
				req.Icon = a.Icon
			}
		}
		if status, err = avatarServerCall(ctx, client, owner, c, http.MethodPut, "/api/account/avatar", req, nil); err != nil {
			return failed(avatarSyncReason(status, "write"), err)
		}
		if localAt == "" {
			_, _ = saveOwnAvatar(owner, localUsername, localEmail, local.Avatar, pushAt)
		}
		invalidateDesktopProxyCache(owner, c.ID)
		log.Printf("[PROFILE_AVATAR] event=sync connection=%s trigger=%s result=pushed operation=%s at=%s", c.ID, trigger, req.Operation, pushAt)
		logOnChange("avatar_sync|"+owner+"|"+c.ID, "[PROFILE_AVATAR] event=sync connection=%s result=in_sync at=%s", c.ID, pushAt)
		return "pushed"
	}
	logOnChange("avatar_sync|"+owner+"|"+c.ID, "[PROFILE_AVATAR] event=sync connection=%s result=in_sync at=%s", c.ID, localAt)
	return "in_sync"
}

// avatarSyncDirection decides pull (1), push (-1) or in_sync (0) between a server and this Mac.
// When neither side recorded a set time (pictures saved before #5229), whichever side has a picture wins.
func avatarSyncDirection(remoteAt string, remoteHasAvatar bool, localAt string, localHasAvatar bool) int {
	if d := avatarNewer(remoteAt, localAt); d != 0 {
		return d
	}
	if remoteAt == "" && localAt == "" {
		switch {
		case remoteHasAvatar && !localHasAvatar:
			return 1
		case localHasAvatar && !remoteHasAvatar:
			return -1
		}
	}
	return 0
}

// avatarNewer compares two set times: 1 when a is newer, -1 when b is newer, 0 when equal or neither was ever set.
func avatarNewer(a, b string) int {
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	switch {
	case errA != nil && errB != nil:
		return 0
	case errB != nil || (errA == nil && ta.After(tb)):
		return 1
	case errA != nil || tb.After(ta):
		return -1
	}
	return 0
}

func avatarSyncReason(status int, step string) string {
	switch {
	case status == 401 || status == 403:
		return "signed_out"
	case status == 0:
		return "server_unreachable"
	}
	return step + "_refused_" + fmt.Sprint(status)
}

// avatarServerCall sends one profile request to a connected server with the saved sign-in.
func avatarServerCall(ctx context.Context, client *http.Client, owner string, c desktopConnection, method, path string, body any, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Server, "/")+path, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := desktopServerDo(client, owner, c, req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("status %d", resp.StatusCode)
	}
	if out != nil {
		if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

// downloadAvatar turns a server's picture into this Mac's: the photo is fetched and checked again, an icon is copied.
func downloadAvatar(ctx context.Context, client *http.Client, owner string, c desktopConnection, remote ownAvatarView) (*userAvatar, error) {
	if remote.AvatarURL == "" {
		if remote.AvatarIcon == "" {
			return nil, nil
		}
		return normalizeUserAvatar(userAvatarRequest{Operation: "set", Icon: remote.AvatarIcon, Color: remote.AvatarColor})
	}
	if !strings.HasPrefix(remote.AvatarURL, "/api/account/avatars/") {
		return nil, fmt.Errorf("unexpected picture address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Server, "/")+remote.AvatarURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := desktopServerDo(client, owner, c, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	image, err := io.ReadAll(io.LimitReader(resp.Body, avatarInputBytes+1))
	if err != nil {
		return nil, err
	}
	color := remote.AvatarColor
	if color == "" {
		color = "blue"
	}
	return normalizeUserAvatar(userAvatarRequest{Operation: "set", Image: image, Color: color})
}
