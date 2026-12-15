package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

// Moving a chat online carries the person's Google account (owner, 15 Dec, #8188): the Mac reads the refresh token of
// the account its project uses and sends it, with the Mac's Google app's client ID, over the signed-in Mac connection.
// The server keeps it only when its own Google sign-in app has the same client ID and Google renews the token as that
// person's account; otherwise the person signs in to Google once online. Tokens are never logged or shown.

const (
	googleImportSignInLine = "Sign in to Google once online; this server uses a different Google sign-in app."
	googleCarryWorks       = "Google account works online"
	googleCarrySignIn      = "Google: sign in once online"
	googleCarryNotMoved    = "Google account not moved; sign in to Google once online"
)

// googleImportRequest is what the Mac sends: the account, its Google app's client ID (never the secret), its refresh
// token and the access it was given, so the online account asks for the same.
type googleImportRequest struct {
	Email                 string                        `json:"email"`
	ClientID              string                        `json:"client_id"`
	RefreshToken          string                        `json:"refresh_token"`
	AllowReadAccess       bool                          `json:"allow_read_access,omitempty"`
	AllowAgentWriteAccess bool                          `json:"allow_agent_write_access,omitempty"`
	Services              []services.GoogleServiceGrant `json:"services,omitempty"`
}

type googleImportAnswer struct {
	ID          string `json:"id"`
	Already     bool   `json:"already"`
	DefaultSet  bool   `json:"default_set"`
	Error       string `json:"error"`
	Reason      string `json:"reason"`
	NeedsSignIn bool   `json:"needs_sign_in"`
}

// Replaceable in tests: the gog store, the Mac's Google app, the server's Google app and Google itself.
var (
	googleCarryExport = func(ctx context.Context, svc *services.GmailService, id string) (string, error) {
		return svc.ExportGogRefreshToken(ctx, id)
	}
	googleCarryClientID = func(clientName string) (string, error) {
		id, _, err := services.GetOAuthClientSecret(clientName)
		return id, err
	}
	googleImportServerApp     = platformGoogleApp
	googleImportEnsureClient  = services.EnsurePlatformOAuthClient
	googleImportVerifyRefresh = services.VerifyGoogleRefreshToken
	googleImportAccount       = func(ctx context.Context, svc *services.GmailService, id, email, refreshToken string, scopes []string) error {
		if err := svc.ImportPersonalRefreshToken(ctx, id, email, refreshToken); err != nil {
			return err
		}
		return svc.CompleteGogConnection(ctx, id, email, scopes)
	}
)

// continueOnlineGoogleAccount is the person's Google account the Mac project uses: the one chosen for it, or their
// all-projects default. An account not signed in through gog is not carried.
func continueOnlineGoogleAccount(userID, macRoot string) (*services.GmailService, services.GmailConnection, bool) {
	if strings.TrimSpace(macRoot) == "" {
		return nil, services.GmailConnection{}, false
	}
	svc, err := ensureGmailService()
	if err != nil || svc == nil {
		return nil, services.GmailConnection{}, false
	}
	owner := sanitizeUserIDForPath(userID)
	conn, _, ok := svc.ResolvePersonalProjectAccount(owner, personalConnectionItemRoot(owner, macRoot))
	if !ok || !conn.Personal || conn.AuthBackend != "gog" || strings.TrimSpace(conn.Email) == "" || strings.TrimSpace(conn.ClientName) == "" {
		return nil, services.GmailConnection{}, false
	}
	return svc, conn, true
}

// continueOnlineCarryGoogle sends the account to the online server and returns the move card's line.
func (api *StreamingAPI) continueOnlineCarryGoogle(ctx context.Context, userID string, plan *continueOnlinePlan, svc *services.GmailService, conn services.GmailConnection) string {
	logLine := func(outcome, reason string) {
		log.Printf("[ONLINE_KEYS] event=carried project=%s maker=%s kind=google name=%q outcome=%s reason=%q", plan.ProjectID, logUsernameForUserID(userID), conn.ID, outcome, reason)
	}
	clientID, err := googleCarryClientID(conn.ClientName)
	if err != nil || strings.TrimSpace(clientID) == "" {
		logLine("failed", "no_client_id")
		return googleCarryNotMoved
	}
	token, err := googleCarryExport(ctx, svc, conn.ID)
	if err != nil || token == "" {
		logLine("failed", "export_failed")
		return googleCarryNotMoved
	}
	in := googleImportRequest{
		Email: conn.Email, ClientID: strings.TrimSpace(clientID), RefreshToken: token,
		AllowReadAccess: conn.AllowReadAccess, AllowAgentWriteAccess: conn.AllowAgentWriteAccess, Services: conn.Services,
	}
	var status int
	var answer googleImportAnswer
	if plan.Machine {
		if crewTeamRemoteJSON(ctx, userID, plan.conn, http.MethodPost, "/api/agent-destinations/"+plan.ProjectID+"/setup/google", in, &answer) == nil && answer.ID != "" {
			status = http.StatusOK
		}
	} else {
		status, answer = postOnlineGoogleImport(ctx, userID, plan.conn, in)
	}
	outcome, reason, text := onlineGoogleOutcome(status, answer)
	logLine(outcome, reason)
	return text
}

// onlineGoogleOutcome maps the server's answer to the log outcome and reason and the card's line. An old server
// without the import answers 404: the person signs in once online.
func onlineGoogleOutcome(status int, answer googleImportAnswer) (outcome, reason, text string) {
	switch {
	case status == http.StatusOK && answer.Already:
		return "ok", "already", googleCarryWorks
	case status == http.StatusOK:
		return "ok", "", googleCarryWorks
	case status == http.StatusNotFound:
		return "needs_sign_in", "old_server", googleCarrySignIn
	case answer.NeedsSignIn:
		return "needs_sign_in", firstNonEmptyTrimmed(answer.Reason, fmt.Sprintf("status %d", status)), googleCarrySignIn
	default:
		return "failed", firstNonEmptyTrimmed(answer.Reason, answer.Error, fmt.Sprintf("status %d", status)), googleCarryNotMoved
	}
}

func postOnlineGoogleImport(ctx context.Context, owner string, c desktopConnection, in googleImportRequest) (int, googleImportAnswer) {
	var answer googleImportAnswer
	body, _ := json.Marshal(in)
	callCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, strings.TrimRight(c.Server, "/")+"/api/vault/me/google/import", bytes.NewReader(body))
	if err != nil {
		answer.Reason = "bad_connection"
		return http.StatusBadRequest, answer
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := crewTeamHTTPClient(callCtx).Do(req)
	if err != nil {
		answer.Reason = "unreachable"
		return http.StatusBadGateway, answer
	}
	defer resp.Body.Close()
	_ = saveRenewedDesktopToken(owner, c, resp.Header.Get("X-Renewed-Token"))
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&answer)
	return resp.StatusCode, answer
}

// validGoogleImport checks the request's shape; Google checks the token itself.
func validGoogleImport(in googleImportRequest) bool {
	email := strings.TrimSpace(in.Email)
	at := strings.LastIndex(email, "@")
	return at > 0 && at < len(email)-1 && len(email) <= 320 && !strings.ContainsAny(email, " \t\r\n/\\") &&
		strings.TrimSpace(in.ClientID) != "" && len(in.ClientID) <= 512 &&
		strings.TrimSpace(in.RefreshToken) != "" && len(in.RefreshToken) <= 4096 && len(in.Services) <= 16
}

// POST /api/vault/me/google/import (the company server, the person's own sign-in from their Mac)
// -> 200 {"id", "default_set"} | 200 {"already": true} | 409 {"error", "reason", "needs_sign_in": true}
func (api *StreamingAPI) handleVaultMeGoogleImport(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	api.importPersonalGoogle(w, r, person, "")
}

func (api *StreamingAPI) importPersonalGoogle(w http.ResponseWriter, r *http.Request, person, root string) {
	who := logUsernameForUserID(person)
	refuse := func(status int, reason, line string, signIn bool) {
		log.Printf("[GOOGLE_ACCOUNTS] event=import_refused reason=%s person=%s", reason, who)
		out := map[string]any{"error": line, "reason": reason}
		if signIn {
			out["needs_sign_in"] = true
		}
		writeUsersJSON(w, status, out)
	}
	// The token comes from the person's Mac (its server makes this request), never from a web page.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		refuse(http.StatusForbidden, "web_page", "Google accounts are moved here from your Mac.", false)
		return
	}
	var in googleImportRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || !validGoogleImport(in) {
		refuse(http.StatusBadRequest, "bad_request", "Move a signed-in Google account from your Mac.", false)
		return
	}
	email := strings.TrimSpace(in.Email)
	actor := personalConnectionActor(r.Context())
	if actor == "" || !canManagePersonalConnection(r, actor) {
		refuse(http.StatusForbidden, "not_allowed", "Your account can't keep its own Google accounts on this server.", false)
		return
	}
	svc, err := ensureGmailService()
	if err != nil || svc == nil {
		refuse(http.StatusServiceUnavailable, "no_google_service", "Google accounts aren't available on this server right now; sign in to Google once online.", true)
		return
	}
	if root != "" {
		if current, _, ok := svc.ResolvePersonalProjectAccount(sanitizeUserIDForPath(person), personalConnectionItemRoot(sanitizeUserIDForPath(person), root)); ok && !strings.EqualFold(current.Email, email) {
			refuse(http.StatusConflict, "different_account", "Choose your Google account on the dev box.", true)
			return
		}
	}
	// This account already works here: nothing changes.
	before := svc.ListConnections()
	for _, c := range before {
		if c.Personal && c.OwnerID == actor && c.Enabled && c.Status == services.GmailConnectionConnected && strings.EqualFold(strings.TrimSpace(c.Email), email) {
			log.Printf("[GOOGLE_ACCOUNTS] event=import_already connection=%s person=%s", c.ID, who)
			writeUsersJSON(w, http.StatusOK, map[string]any{"already": true, "id": c.ID})
			return
		}
	}
	// A refresh token works only with the Google app that issued it: the server's personal sign-in app must be the
	// Mac's.
	clientID, clientSecret, ok := googleImportServerApp()
	if !ok {
		refuse(http.StatusConflict, "no_google_app", "This server has no Google sign-in app yet; ask an administrator, then sign in to Google once online.", true)
		return
	}
	if clientID != strings.TrimSpace(in.ClientID) {
		refuse(http.StatusConflict, "different_client", googleImportSignInLine, true)
		return
	}
	ctx := r.Context()
	if _, err := googleImportEnsureClient(ctx, clientID, clientSecret); err != nil {
		refuse(http.StatusBadGateway, "client_setup", "Google sign-in isn't ready on this server; sign in to Google once online.", true)
		return
	}
	verified, scopes, refreshToken, err := googleImportVerifyRefresh(ctx, services.PlatformGoogleClientName, in.RefreshToken)
	if err != nil {
		refuse(http.StatusConflict, "refresh_refused", "Google wouldn't move this sign-in; sign in to Google once online.", true)
		return
	}
	if !strings.EqualFold(verified, email) {
		refuse(http.StatusConflict, "different_account", "This sign-in is for another Google account; sign in to Google once online.", true)
		return
	}
	on := func(v bool) *bool { return &v }
	pending, err := svc.CreateOrReusePersonalGooglePending(ctx, services.GmailConnectionInput{
		Personal: true, OwnerID: actor, DisplayName: googleAppDisplayName(""), ClientName: services.PlatformGoogleClientName,
		AllowReadAccess: on(in.AllowReadAccess), AllowAgentWriteAccess: on(in.AllowAgentWriteAccess), Services: in.Services, ServicesSet: true,
	})
	if err != nil {
		refuse(http.StatusBadGateway, "create_failed", "Your Google account couldn't be added here; sign in to Google once online.", true)
		return
	}
	made := !slices.ContainsFunc(before, func(c services.GmailConnection) bool { return c.ID == pending.ID })
	conn, err := svc.ResolvePersonalGoogleIdentity(ctx, pending.ID, verified)
	if err != nil {
		refuse(http.StatusConflict, "identity_conflict", "This Google account is already saved here with another sign-in app; sign in to Google once online.", true)
		return
	}
	if strings.TrimSpace(conn.Email) != "" && !strings.EqualFold(strings.TrimSpace(conn.Email), verified) {
		refuse(http.StatusConflict, "different_account", "This sign-in is for another Google account; sign in to Google once online.", true)
		return
	}
	if err := googleImportAccount(ctx, svc, conn.ID, verified, refreshToken, scopes); err != nil {
		// Remove only a connection this import made; an unfinished sign-in the person started stays.
		if made && conn.ID == pending.ID {
			_ = svc.DeleteConnection(context.WithoutCancel(ctx), conn.ID)
		}
		refuse(http.StatusBadGateway, "import_failed", "Your Google account couldn't be added here; sign in to Google once online.", true)
		return
	}
	// The first connected personal account is the person's all-projects default (#7447), so this one is when they had
	// none.
	def, hasDefault := svc.PersonalDefaultFor(actor)
	defaultSet := hasDefault && def.ID == conn.ID
	log.Printf("[GOOGLE_ACCOUNTS] event=imported connection=%s person=%s default_set=%t", conn.ID, who, defaultSet)
	writeUsersJSON(w, http.StatusOK, map[string]any{"id": conn.ID, "default_set": defaultSet})
}
