package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

// PLAT-746-1041: actual account handlers may change only the caller's avatar;
// image responses are authenticated, bounded re-encodings, never source files.
func TestUserAvatarOwnWritesAndAuthenticatedJPEG(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	saved := withMemoryUserDirectory(t, `{"users":[{"id":"me","username":"example","role":"member","products":["work"]},{"id":"other","username":"other","role":"member","products":["work"]}]}`)
	api := &StreamingAPI{}
	me := &UserClaims{UserID: "me", Username: "example"}
	request := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		api.handleUserAvatar(w, adminRequest(http.MethodPut, "/api/account/avatar", body, me, nil))
		return w
	}
	w := request(`{"operation":"set","icon":"rocket","color":"purple"}`)
	if w.Code != 200 {
		t.Fatalf("set icon: %d %s", w.Code, w.Body.String())
	}
	original := *saved
	scoped := httptest.NewRecorder()
	api.handleUserAvatar(scoped, adminRequest(http.MethodPut, "/api/account/avatar", `{"operation":"set","icon":"star"}`, &UserClaims{UserID: "me", Scope: "report-preview"}, nil))
	if scoped.Code != 403 || *saved != original {
		t.Fatal("scoped report token changed account")
	}

	if w = request(`{"operation":"set","icon":"leaf","user_id":"other"}`); w.Code != 400 || *saved != original {
		t.Fatal("a target selector changed another account")
	}
	src := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 400; x++ {
			src.Set(x, y, color.RGBA{R: 240, G: 80, B: 40, A: 255})
		}
	}
	var photo bytes.Buffer
	if err := png.Encode(&photo, src); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(userAvatarRequest{Operation: "set", Image: photo.Bytes(), Crop: &avatarCrop{Zoom: 2, X: .5, Y: .5}})
	w = request(string(raw))
	if w.Code != 200 {
		t.Fatalf("set photo: %d %s", w.Code, w.Body.String())
	}
	var fields userAvatarFields
	if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil || fields.AvatarURL == "" {
		t.Fatal("missing authenticated photo URL")
	}
	var doc userDirectoryFile
	if err := json.Unmarshal([]byte(*saved), &doc); err != nil {
		t.Fatal(err)
	}
	dir := userDirectory{Users: doc.Users}
	mine := dir.byID("me")
	other := dir.byID("other")
	if mine.Role != UserRoleMember || len(mine.Products) != 1 || other.Avatar != nil || mine.Avatar == nil {
		t.Fatal("avatar write changed unrelated account authority")
	}
	jpegBytes, err := base64.StdEncoding.DecodeString(mine.Avatar.JPEG)
	if err != nil || len(jpegBytes) > avatarStoredBytes {
		t.Fatal("unbounded stored photo")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(jpegBytes))
	if err != nil || cfg.Width != 256 || cfg.Height != 256 {
		t.Fatal("photo was not square re-encoded")
	}
	fetch := func(actor *UserClaims) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		api.handleUserAvatarImage(w, adminRequest(http.MethodGet, fields.AvatarURL, "", actor, map[string]string{"user": "me"}))
		return w
	}
	for _, actor := range []*UserClaims{nil, {UserID: "me", Scope: "report-preview"}, {UserID: "other", AccessToken: &accesstokens.Token{Scopes: []string{"files:read"}}}} {
		if r := fetch(actor); r.Code < 400 || bytes.Equal(r.Body.Bytes(), jpegBytes) {
			t.Fatal("private image readable without admission")
		}
	}
	if allowed := fetch(&UserClaims{UserID: "other", Username: "other"}); allowed.Code != 200 {
		t.Fatal("enabled company directory peer could not read photo")
	}
	// The Company tab shows everyone to everyone: a peer's app token covering all their projects reads the photo,
	// a token limited to some projects still needs a shared Team.
	if allowed := fetch(&UserClaims{UserID: "other", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, AllCrews: true}}); allowed.Code != 200 {
		t.Fatal("all-project app token could not read a company peer's photo")
	}
	if limited := fetch(&UserClaims{UserID: "other", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, CrewIDs: []string{"elsewhere"}}}); limited.Code < 400 {
		t.Fatal("project-limited token read a photo without a shared Team")
	}
	got := fetch(me)
	if got.Code != 200 || got.Header().Get("Content-Type") != "image/jpeg" || !bytes.Equal(got.Body.Bytes(), jpegBytes) {
		t.Fatal("own authenticated image unavailable")
	}
	if bytes.Contains(w.Body.Bytes(), []byte(mine.Avatar.JPEG)) {
		t.Fatal("metadata included photo bytes")
	}
	w = request(`{"operation":"remove"}`)
	if w.Code != 200 {
		t.Fatal("remove failed")
	}
	if got = fetch(me); got.Code != 404 {
		t.Fatal("removed photo URL remained readable")
	}
}

func TestUserAvatarRejectsUnsafeImageAndCrop(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	huge := bytes.Clone(b.Bytes())
	binary.BigEndian.PutUint32(huge[16:20], 9000)
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	cases := []userAvatarRequest{
		{Operation: "set", Image: []byte(`<svg onload="execute()"/>`)},
		{Operation: "set", Image: bytes.Repeat([]byte("x"), avatarInputBytes+1)},
		{Operation: "set", Image: huge},
		{Operation: "set", Image: b.Bytes(), Crop: &avatarCrop{Zoom: 1, X: -1, Y: .5}},
		{Operation: "set", Image: b.Bytes(), Crop: &avatarCrop{Zoom: 0, X: .5, Y: .5}},
		{Operation: "set", Icon: "javascript:alert(1)"},
		{Operation: "set", Icon: "rocket", Color: "url(example.com)"},
	}
	for i, c := range cases {
		if _, err := normalizeUserAvatar(c); err == nil {
			t.Fatalf("unsafe case %d accepted", i)
		}
	}
}

func TestUserAvatarSettingsToolUsesOwnAccountAndAdmittedImage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	panels := &recordingRegistrar{}
	if err := f.api.registerWorkspacePanelChatTools(panels, nil, "owner", "profile-chat", externalCommandCrewRoot, "work"); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	if _, err := panels.tools["profile_picture"].exec(ctx, map[string]any{"operation": "set", "icon": "leaf"}); err != nil {
		t.Fatal(err)
	}
	otherCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "other"})
	if _, err := panels.tools["profile_picture"].exec(otherCtx, map[string]any{"operation": "set", "icon": "star"}); err == nil {
		t.Fatal("chat profile tool changed the bound maker as another person")
	}
	f.api.lastQueryRequests = map[string]QueryRequest{"profile-chat": {AgentMessageFromOtherPerson: true}}
	if _, err := panels.tools["profile_picture"].exec(ctx, map[string]any{"operation": "set", "icon": "star"}); err == nil {
		t.Fatal("teammate-triggered turn changed maker picture")
	}
	icon := f.call(t, "owner", "settings", map[string]any{"action": "profile", "operation": "set", "icon": "rocket", "color": "green"})
	if icon.Code != 200 {
		t.Fatalf("own settings icon: %d %s", icon.Code, icon.Body.String())
	}
	if avatarFieldsFor("owner", "").AvatarIcon != "rocket" || avatarFieldsFor("other", "").AvatarIcon != "" {
		t.Fatal("profile tool crossed accounts")
	}
	refused := f.call(t, "owner", "settings", map[string]any{"action": "profile", "operation": "set", "icon": "leaf", "user_id": "other"})
	if refused.Code < 400 {
		t.Fatal("profile settings accepted target account")
	}
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	// Use the exact relative Crew file admission used for chat attachments.
	f.write(t, externalCommandCrewRoot+"/photo.png", photo.String())
	upload := f.call(t, "owner", "settings", map[string]any{"action": "profile", "operation": "set", "image_file": map[string]any{"crew_id": "team", "path": "photo.png"}})
	if upload.Code != 200 || avatarFieldsFor("owner", "").AvatarURL == "" {
		t.Fatalf("own admitted image: %d %s", upload.Code, upload.Body.String())
	}
	for _, path := range []string{"../../config/users.json", "/etc/passwd", "https://example.com/photo.png"} {
		denied := f.call(t, "owner", "settings", map[string]any{"action": "profile", "operation": "set", "image_file": map[string]any{"crew_id": "team", "path": path}})
		if denied.Code < 400 {
			t.Fatal("profile image escaped admitted Crew file")
		}
	}
	if got := agentMessageAvatarFor(agentMessageEndpoint{UserID: "owner", External: true}); got.AvatarURL != "" || got.AvatarIcon != "" {
		t.Fatal("external account ID resolved to local portrait")
	}
}

// #5229: the Mac copies the newest picture between servers. A copy must keep the time it was set, or the copy
// would look newer than the original and bounce back; a time from the future is never trusted.
func TestUserAvatarCopyKeepsSetTime(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"me","username":"example","role":"member","products":["work"]}]}`)
	api := &StreamingAPI{}
	me := &UserClaims{UserID: "me", Username: "example"}
	put := func(body string) ownAvatarView {
		w := httptest.NewRecorder()
		api.handleUserAvatar(w, adminRequest(http.MethodPut, "/api/account/avatar", body, me, nil))
		var view ownAvatarView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatalf("put: %d %s", w.Code, w.Body.String())
		}
		return view
	}
	if got := put(`{"operation":"set","icon":"rocket","updated_at":"2026-01-02T03:04:05Z"}`).UpdatedAt; got != "2026-01-02T03:04:05Z" {
		t.Fatalf("copied picture time = %q", got)
	}
	if got := put(`{"operation":"remove","updated_at":"2999-01-01T00:00:00Z"}`).UpdatedAt; got == "" || avatarNewer(got, "2999-01-01T00:00:00Z") >= 0 {
		t.Fatalf("future time was trusted: %q", got)
	}
	if avatarNewer("2026-01-02T00:00:00Z", "") != 1 || avatarNewer("", "") != 0 || avatarNewer("2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z") != -1 {
		t.Fatal("newest picture order is wrong")
	}
}

func TestUserAvatarSyncPullsIntoFreshLocalAndHandlesMissingUpdatedAt(t *testing.T) {
	if avatarSyncDirection("", true, "", false) != 1 ||
		avatarSyncDirection("", false, "", true) != -1 ||
		avatarSyncDirection("", false, "", false) != 0 ||
		avatarSyncDirection("", true, "", true) != 0 ||
		avatarSyncDirection("2026-12-02T00:00:00Z", false, "2026-12-01T00:00:00Z", true) != 1 {
		t.Fatal("avatarSyncDirection order is wrong")
	}

	// 1. Fresh local Mac install (no local user record yet) pulls a pre-#5229 remote avatar (empty updated_at).
	t.Setenv("MULTI_USER_MODE", "false")
	withMemoryUserDirectory(t, `{"users":[]}`)
	var remoteView ownAvatarView
	remoteView.AvatarIcon = "rocket"
	remoteView.AvatarColor = "green"
	var pushed []userAvatarRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(remoteView)
		case http.MethodPut:
			var req userAvatarRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			pushed = append(pushed, req)
			remoteView.UpdatedAt = req.UpdatedAt
			if req.Operation == "remove" {
				remoteView.AvatarIcon, remoteView.AvatarColor, remoteView.AvatarURL = "", "", ""
			} else {
				remoteView.AvatarIcon, remoteView.AvatarColor = req.Icon, req.Color
			}
			_ = json.NewEncoder(w).Encode(remoteView)
		}
	}))
	defer srv.Close()

	conn := desktopConnection{ID: "srv-1", Server: srv.URL, Token: "tok-test"}
	if got := syncAvatarWith(context.Background(), "default", conn, "test"); got != "pulled" {
		t.Fatalf("fresh local pull = %q, want pulled", got)
	}
	own := ownAvatarFor("default")
	if own.AvatarIcon != "rocket" || own.AvatarColor != "green" || own.UpdatedAt == "" {
		t.Fatalf("local avatar after pull = %+v", own)
	}

	// 2. Pre-#5229 local avatar (empty avatar_updated_at) pushes to an empty remote and stamps both sides.
	withMemoryUserDirectory(t, `{"users":[{"id":"default","username":"user","role":"admin","admin":true,"can_create":true,"avatar":{"icon":"star","color":"purple","revision":"rev1"}}]}`)
	remoteView = ownAvatarView{}
	pushed = nil
	if got := syncAvatarWith(context.Background(), "default", conn, "test"); got != "pushed" {
		t.Fatalf("legacy local push = %q, want pushed", got)
	}
	if len(pushed) != 1 || pushed[0].Operation != "set" || pushed[0].Icon != "star" || pushed[0].Color != "purple" || pushed[0].UpdatedAt == "" {
		t.Fatalf("pushed = %+v", pushed)
	}
	if own2 := ownAvatarFor("default"); own2.UpdatedAt != pushed[0].UpdatedAt {
		t.Fatalf("local updated_at = %q, want %q", own2.UpdatedAt, pushed[0].UpdatedAt)
	}
	if got := syncAvatarWith(context.Background(), "default", conn, "test"); got != "in_sync" {
		t.Fatalf("second sync = %q, want in_sync", got)
	}
}

// A profile suggestion must never fetch an arbitrary location or a stock picture.
func TestSlackProfileImageBoundary(t *testing.T) {
	if !slackProfileImageAllowed("https://avatars.slack-edge.com/2026/photo_192.jpg") {
		t.Fatal("personal picture refused")
	}
	for _, raw := range []string{"http://avatars.slack-edge.com/photo", "https://avatars.slack-edge.com.example.com/photo", "https://avatars.slack-edge.com@localhost/photo", "https://a.slack-edge.com/img/avatars/avatar.png"} {
		if slackProfileImageAllowed(raw) {
			t.Errorf("accepted %q", raw)
		}
	}
}

// #8027: a person with no picture gets their company Slack one, saved with no set time so a picture they set anywhere
// wins; a picture they already set is never replaced.
func TestSlackAvatarPrefillNeverReplacesASetPicture(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"new","username":"new","email":"new@example.com","role":"member"},{"id":"set","username":"set","email":"set@example.com","role":"member","avatar":{"icon":"star","color":"blue","revision":"r1"},"avatar_updated_at":"2026-12-01T00:00:00Z"}]}`)
	prev := companySlackPicture
	companySlackPicture = func(context.Context, string) (string, string) { return "c2xhY2s=", "ready" }
	t.Cleanup(func() { companySlackPicture = prev })
	api := &StreamingAPI{}
	api.runSlackAvatarPrefill("new")
	api.runSlackAvatarPrefill("set")
	dir, err := readUserDirectoryFile()
	if err != nil {
		t.Fatal(err)
	}
	if got := dir.byID("new"); got.Avatar == nil || got.Avatar.JPEG != "c2xhY2s=" || got.AvatarUpdatedAt != "" {
		t.Fatalf("pre-filled picture = %+v at %q", got.Avatar, got.AvatarUpdatedAt)
	}
	if got := dir.byID("set"); got.Avatar == nil || got.Avatar.Icon != "star" || got.Avatar.JPEG != "" || got.AvatarUpdatedAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("a set picture was replaced: %+v at %q", got.Avatar, got.AvatarUpdatedAt)
	}
}
