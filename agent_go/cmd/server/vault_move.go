package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/mcpagent/oauth"
	oauth2 "golang.org/x/oauth2"
)

// Move a signed-in Vault app from the Mac to the person's own Vault on their company's server (Vault step 5B, PLAT-856).
// It is a move, not a copy: two copies renewing the same sign-in log each other out when the provider rotates its
// refresh token (the reason desktop_provider_accounts.go does not copy self-renewing logins). The Mac opens its three
// sealed credential files (the token, the sign-in setup and the app registration; each is sealed to its own path, so
// only the plaintext can move) and sends them over the person's saved server sign-in. The server makes the app in the
// person's "My accounts" Vault, seals the files under its own connection id and renews the sign-in once with them. Only
// when that renewal works does the Mac delete its copy; otherwise the server deletes what it made and the Mac keeps
// its app. Values are never logged.

// vaultMoveRequest is what the Mac sends: the Mac app's provider details and its opened credential files.
type vaultMoveRequest struct {
	Label       string          `json:"label"`
	UpstreamURL string          `json:"upstream_url"`
	OAuthServer string          `json:"oauth_server"`
	Token       json.RawMessage `json:"token"`
	Config      json.RawMessage `json:"config"`
	Client      json.RawMessage `json:"client,omitempty"`
	// An app without a sign-in moves with its saved key instead (none for an open app): oauth_server is empty.
	Provider   string `json:"provider,omitempty"`
	Credential string `json:"credential,omitempty"`
	AuthScheme string `json:"auth_scheme,omitempty"`
	Transport  string `json:"transport,omitempty"`
	// CrewID puts the app in that online project's vault instead of the person's own (a chat moving online carries
	// its apps, #8053). A key app comes with its key; a sign-in app is added for one sign-in there, its token stays.
	CrewID string `json:"crew_id,omitempty"`
}

// vaultMoveAppName is the app's name in the plain lines: the catalog app, or a custom app's label.
func vaultMoveAppName(oauthServer, label string) string {
	if isCustomVaultOAuthServer(oauthServer) {
		return firstNonEmptyTrimmed(label, strings.TrimPrefix(oauthServer, customVaultOAuthPrefix), "This app")
	}
	return firstNonEmptyTrimmed(oauthServer, label, "This app")
}

func vaultMoveRefusedLine(app string) string {
	return app + " wouldn't move this sign-in. Sign in to " + app + " once on the server; your Mac keeps its own sign-in."
}

// errVaultMoveRefused means the server could not renew the sign-in with the moved files (or its setup for this app
// differs), so the person signs in on the server instead.
var errVaultMoveRefused = errors.New("sign-in not movable")

// errVaultAppAlreadyHere means the person already has this app, which needs no key, on the server.
var errVaultAppAlreadyHere = errors.New("app already here")

// POST /api/vault/me/connections/import (the company server, the person's own sign-in from their Mac)
// -> 200 {"id", "label", "synced"} | 409 {"error": "<App> wouldn't move this sign-in. ...", "open_vault": true}
func (api *StreamingAPI) handleVaultMeImport(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	// Credentials come from the person's Mac (its server makes this request), never from a web page.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeUsersError(w, http.StatusForbidden, "Apps are moved here from your Mac.")
		return
	}
	var in vaultMoveRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || strings.TrimSpace(in.UpstreamURL) == "" || len(in.Label) > 100 ||
		in.CrewID == "" && in.OAuthServer != "" && (len(in.Token) == 0 || len(in.Config) == 0) || in.OAuthServer == "" && strings.TrimSpace(in.Provider) == "" {
		writeUsersError(w, http.StatusBadRequest, "Move a signed-in app from your Mac's Vault.")
		return
	}
	if in.CrewID != "" {
		api.importVaultAppToCrew(w, r, person, in)
		return
	}
	if !personVaultActive(person) || !vaultConfigured() {
		writeUsersError(w, http.StatusForbidden, "Your account can't keep its own Vault apps on this server.")
		return
	}
	app := vaultMoveAppName(in.OAuthServer, firstNonEmptyTrimmed(in.Label, in.Provider))
	var id, label string
	var synced bool
	var err error
	if in.OAuthServer == "" {
		id, label, err = importVaultKeyApp(r.Context(), person, in)
		synced = err == nil
	} else {
		id, label, synced, err = api.importVaultConnection(r.Context(), person, in)
	}
	switch {
	case errors.Is(err, errVaultAppAlreadyHere):
		log.Printf("[VAULT_MOVE] user=%s provider=%s result=refused reason=already_here", person, in.Provider)
		writeUsersJSON(w, http.StatusConflict, map[string]any{"error": "You already have " + app + " on all your computers. Remove this Mac's copy if you don't need both."})
	case err != nil && in.OAuthServer == "":
		log.Printf("[VAULT_MOVE] user=%s provider=%s result=error kind=key err_type=%T", person, in.Provider, err)
		writeUsersJSON(w, http.StatusBadGateway, map[string]any{"error": app + " doesn't work from your company's server, so it stays on your Mac."})
	case errors.Is(err, errVaultMoveRefused):
		log.Printf("[VAULT_MOVE] user=%s provider=%s result=refresh_failed", person, in.OAuthServer)
		writeUsersJSON(w, http.StatusConflict, map[string]any{"error": vaultMoveRefusedLine(app), "open_vault": true})
	case err != nil:
		log.Printf("[VAULT_MOVE] user=%s provider=%s result=error err_type=%T", person, in.OAuthServer, err)
		writeUsersJSON(w, http.StatusBadGateway, map[string]any{"error": app + " couldn't be added to your Vault on this server; try again. Your Mac keeps its own sign-in.", "open_vault": true})
	default:
		markVaultHome(person)
		log.Printf("[VAULT_MOVE] user=%s provider=%s conn=%s result=moved synced=%t", person, firstNonEmptyTrimmed(in.OAuthServer, in.Provider), id, synced)
		writeUsersJSON(w, http.StatusOK, map[string]any{"id": id, "label": label, "synced": synced})
	}
}

// importVaultKeyApp makes the person's own app here with its saved key. The Vault service connects to it first, so an
// app that only answers on the Mac's own network, or a key it refuses, is not kept.
func importVaultKeyApp(ctx context.Context, person string, in vaultMoveRequest) (string, string, error) {
	vaultID, err := ensurePersonalVault(ctx, person)
	if err != nil {
		return "", "", err
	}
	return importVaultKeyAppTo(ctx, person, vaultID, in)
}

// importVaultAppToCrew puts an app a chat used on the Mac into the online project's vault as the chat moves there
// (#8053, owner 14 Dec: everything the chat uses moves). Only the project's owners may (crewVaultFor). A key app is
// made with its key; a sign-in app from the catalog is added for one sign-in there, and the Mac keeps its own sign-in.
func (api *StreamingAPI) importVaultAppToCrew(w http.ResponseWriter, r *http.Request, person string, in vaultMoveRequest) {
	ctx := r.Context()
	crew := strings.TrimSpace(in.CrewID)
	logLine := func(result, reason string) {
		log.Printf("[VAULT_MOVE] event=crew_import user=%s project=%s provider=%s sign_in=%t result=%s reason=%q", logUsernameForUserID(person), crew, firstNonEmptyTrimmed(in.OAuthServer, in.Provider), in.OAuthServer != "", result, reason)
	}
	if !vaultConfigured() {
		logLine("refused", "no_vault")
		writeUsersError(w, http.StatusForbidden, "This server has no Vault for apps.")
		return
	}
	vaultID, err := api.crewVaultFor(ctx, person, crew)
	if err != nil {
		logLine("refused", "not_project_owner")
		writeUsersError(w, http.StatusForbidden, "Only the online project's owners can add its apps.")
		return
	}
	defer forgetCrewVaultContents(crew)
	app := vaultMoveAppName(in.OAuthServer, firstNonEmptyTrimmed(in.Label, in.Provider))
	if in.OAuthServer != "" {
		if isCustomVaultOAuthServer(in.OAuthServer) {
			logLine("refused", "custom_sign_in")
			writeUsersJSON(w, http.StatusBadGateway, map[string]any{"error": app + " needs its own sign-in online; add it in the project's Vault."})
			return
		}
		body, _ := json.Marshal(map[string]string{"Provider": in.OAuthServer, "Label": strings.TrimSpace(in.Label)})
		data, err := vaultPersonRequest(ctx, person, http.MethodPost, "/api/vaults/"+url.PathEscape(vaultID)+"/connectors", body)
		var made struct{ ID, Label string }
		switch {
		case err != nil && strings.Contains(err.Error(), "already exists"):
			logLine("already_here", "")
			writeUsersJSON(w, http.StatusConflict, map[string]any{"error": app + " is already in this project."})
		case err != nil || json.Unmarshal(data, &made) != nil || !vaultConnectionID.MatchString(made.ID):
			logLine("error", "add_failed")
			writeUsersJSON(w, http.StatusBadGateway, map[string]any{"error": app + " couldn't be added to the online project; add it in its Vault."})
		default:
			logLine("added", "needs_sign_in")
			writeUsersJSON(w, http.StatusOK, map[string]any{"id": made.ID, "label": firstNonEmptyTrimmed(made.Label, in.Label), "needs_sign_in": true})
		}
		return
	}
	id, label, err := importVaultKeyAppTo(ctx, person, vaultID, in)
	switch {
	case errors.Is(err, errVaultAppAlreadyHere):
		logLine("already_here", "")
		writeUsersJSON(w, http.StatusConflict, map[string]any{"error": app + " is already in this project."})
	case err != nil:
		logLine("error", "key_app_failed")
		writeUsersJSON(w, http.StatusBadGateway, map[string]any{"error": app + " doesn't work from this server, so it stays on the Mac."})
	default:
		logLine("added", "")
		writeUsersJSON(w, http.StatusOK, map[string]any{"id": id, "label": label})
	}
}

// importVaultKeyAppTo makes an app with its saved key in vaultID (the person's own vault or an online project's).
func importVaultKeyAppTo(ctx context.Context, person, vaultID string, in vaultMoveRequest) (string, string, error) {
	label := firstNonEmptyTrimmed(in.Label, in.Provider)
	connectors := "/api/vaults/" + url.PathEscape(vaultID) + "/connectors"
	payload := map[string]any{
		"Name": in.Provider, "Label": label, "URL": in.UpstreamURL, "Credential": in.Credential, "AuthScheme": in.AuthScheme, "Transport": in.Transport,
	}
	data, err := vaultPersonRequest(ctx, person, http.MethodPost, connectors, vaultPromoteJSON(payload))
	if err != nil && strings.Contains(err.Error(), "already exists") {
		// They already have this app here. Without a key it is the same app; with one it can be another account.
		if in.Credential == "" {
			return "", "", errVaultAppAlreadyHere
		}
		payload["Slug"] = "t" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
		data, err = vaultPersonRequest(ctx, person, http.MethodPost, connectors, vaultPromoteJSON(payload))
	}
	if err != nil {
		return "", "", err
	}
	var made vaultOAuthConnection
	if json.Unmarshal(data, &made) != nil || !vaultConnectionID.MatchString(made.ID) {
		return "", "", errors.New("Vault returned no connection ID")
	}
	if made.OAuthServer != "" || made.OAuthCredentialID != "" {
		_, _ = vaultPersonRequest(context.WithoutCancel(ctx), person, http.MethodDelete, connectors+"/"+url.PathEscape(made.ID), nil)
		return "", "", errors.New("the app asks for a sign-in here")
	}
	return made.ID, firstNonEmptyTrimmed(made.Label, label), nil
}

// importVaultConnection makes the person's own app here with the moved files and renews its sign-in once. Anything
// short of a renewed sign-in removes what it made.
func (api *StreamingAPI) importVaultConnection(ctx context.Context, person string, in vaultMoveRequest) (string, string, bool, error) {
	vaultID, err := ensurePersonalVault(ctx, person)
	if err != nil {
		return "", "", false, err
	}
	label := strings.TrimSpace(in.Label)
	payload := map[string]any{"Provider": in.OAuthServer, "Label": label}
	if isCustomVaultOAuthServer(in.OAuthServer) {
		payload = map[string]any{"Import": true, "OAuth": true, "Name": strings.TrimPrefix(in.OAuthServer, customVaultOAuthPrefix), "URL": in.UpstreamURL, "Label": label}
	}
	data, err := vaultPersonRequest(ctx, person, http.MethodPost, "/api/vaults/"+url.PathEscape(vaultID)+"/connectors", vaultPromoteJSON(payload))
	if err != nil {
		return "", "", false, err
	}
	var made struct{ ID, Label string }
	if json.Unmarshal(data, &made) != nil || !vaultConnectionID.MatchString(made.ID) {
		return "", "", false, errors.New("Vault returned no connection ID")
	}
	id := made.ID
	mutex := platformMCPOAuthMutex("vault:" + id)
	undo := func() {
		mutex.Lock()
		advanceVaultOAuthGeneration(id)
		removeVaultCredentialFiles(id)
		mutex.Unlock()
		if _, err := vaultPersonRequest(context.WithoutCancel(ctx), person, http.MethodDelete, "/api/vaults/"+url.PathEscape(vaultID)+"/connectors/"+url.PathEscape(id), nil); err != nil {
			log.Printf("[VAULT_MOVE] user=%s conn=%s undo failed err_type=%T", person, id, err)
		}
	}
	if err := api.proveMovedSignIn(ctx, id, in); err != nil {
		undo()
		return "", "", false, err
	}
	// The renewed sign-in now lives only here: from this point nothing is undone (the provider may have rotated the
	// Mac's refresh token). The tool sync makes the app active; if it fails, Refresh in Vault retries it.
	_, syncErr := vaultPersonRequest(ctx, person, http.MethodPost, "/api/vaults/"+url.PathEscape(vaultID)+"/connectors/"+url.PathEscape(id)+"/sync", nil)
	if syncErr != nil {
		log.Printf("[VAULT_MOVE] user=%s conn=%s tool sync after move failed err_type=%T", person, id, syncErr)
	}
	return id, firstNonEmptyTrimmed(made.Label, label), syncErr == nil, nil
}

// proveMovedSignIn writes the moved files under connection id (sealed to their new paths) and renews the sign-in once
// with them, through the same reader and refresh the Vault broker uses.
func (api *StreamingAPI) proveMovedSignIn(ctx context.Context, id string, in vaultMoveRequest) error {
	c, err := vaultConnection(ctx, id)
	if err != nil {
		return err
	}
	if c.UpstreamURL != in.UpstreamURL {
		return fmt.Errorf("%w: upstream differs", errVaultMoveRefused)
	}
	template, err := api.vaultOAuthTemplate(ctx, id, c.OAuthServer, c.UpstreamURL)
	if err != nil {
		return fmt.Errorf("%w: setup unavailable", errVaultMoveRefused)
	}
	var saved oauth.OAuthConfig
	if json.Unmarshal(in.Config, &saved) != nil || saved.AuthURL != template.OAuth.AuthURL || saved.TokenURL != template.OAuth.TokenURL || saved.Resource != template.OAuth.Resource {
		return fmt.Errorf("%w: sign-in setup differs", errVaultMoveRefused)
	}
	saved.TokenFile = template.OAuth.TokenFile
	saved.ClientSecretFile = ""
	var token oauth2.Token
	if json.Unmarshal(in.Token, &token) != nil || token.RefreshToken == "" {
		return fmt.Errorf("%w: no refresh token", errVaultMoveRefused)
	}
	// Mark the moved token expired, so the one renewal below must use the moved refresh token.
	token.Expiry = time.Now().Add(-time.Hour)
	mutex := platformMCPOAuthMutex("vault:" + id)
	mutex.Lock()
	defer mutex.Unlock()
	config, _ := json.Marshal(saved)
	if err := oauth.WriteTokenFile(vaultCredentialConfigPath(id), config); err != nil {
		return err
	}
	if len(in.Client) > 0 && string(in.Client) != "null" {
		var client registeredClient
		if json.Unmarshal(in.Client, &client) != nil {
			return errors.New("invalid app registration")
		}
		raw, _ := json.Marshal(client)
		if err := oauth.WriteTokenFile(getUserClientFilePath(platformMCPTokenUserID, vaultCredentialName(id)), raw); err != nil {
			return err
		}
	}
	if err := oauth.NewTokenStore(saved.TokenFile).Save(&token); err != nil {
		return err
	}
	cfg, err := api.vaultOAuthConfig(ctx, id, c.OAuthServer, c.UpstreamURL)
	if err != nil {
		return fmt.Errorf("%w: setup unreadable", errVaultMoveRefused)
	}
	renewCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if access, err := oauth.NewManager(cfg.OAuth, api.logger).GetAccessToken(renewCtx); err != nil || access == "" {
		return fmt.Errorf("%w: renewal failed", errVaultMoveRefused)
	}
	return nil
}

// POST /api/desktop-connections/{connection}/vault-apps/{id}/move (the Mac app; the person's own saved server sign-in)
// -> 200 {"moved": true, "server_id", "label"}
// -> 4xx/5xx {"moved": false, "error": "<plain line>", "open_vault_url"?: "<server>/vault"}
func (api *StreamingAPI) handleDesktopVaultMove(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !IsLocalMode() {
		desktopJSONError(w, http.StatusNotFound, "Apps move from the Mac app.")
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	c, err := desktopConnectionFor(owner, mux.Vars(r)["connection"])
	if err != nil {
		desktopJSONError(w, http.StatusNotFound, "Connection is unavailable. Connect to the server again.")
		return
	}
	status, out := api.moveVaultAppToServer(r.Context(), owner, c, mux.Vars(r)["id"])
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

// moveVaultAppToServer moves one of the person's signed-in Vault apps on this Mac to their Vault on c's server. The
// app's sign-in lock is held throughout, so this Mac never renews the sign-in while it moves.
func (api *StreamingAPI) moveVaultAppToServer(ctx context.Context, owner string, c desktopConnection, id string) (int, map[string]any) {
	refuse := func(status int, line string) (int, map[string]any) {
		return status, map[string]any{"moved": false, "error": line}
	}
	// Apps that run on this Mac (its own commands) are not Vault connections.
	if !vaultConnectionID.MatchString(id) {
		return refuse(http.StatusBadRequest, "Runs on your Mac; it can't move.")
	}
	conn, err := vaultSavedConnection(ctx, id)
	if err != nil {
		return refuse(http.StatusNotFound, "This app isn't in your Vault on this Mac.")
	}
	if !api.vaultActorCanManage(ctx, owner, id) {
		return refuse(http.StatusForbidden, "Only the app's owner can move it.")
	}
	signedIn := conn.OAuthServer != "" && conn.OAuthCredentialID == id
	app := vaultMoveAppName(conn.OAuthServer, firstNonEmptyTrimmed(conn.Label, conn.Provider))
	logMove := func(result string) {
		log.Printf("[VAULT_MOVE] user=%s conn=%s server=%s provider=%s signed_in=%t result=%s", owner, id, serverVaultConnShort(c.ID), firstNonEmptyTrimmed(conn.OAuthServer, conn.Provider), signedIn, result)
	}
	mutex := platformMCPOAuthMutex("vault:" + id)
	mutex.Lock()
	locked := true
	defer func() {
		if locked {
			mutex.Unlock()
		}
	}()
	in := vaultMoveRequest{Label: conn.Label, UpstreamURL: conn.UpstreamURL}
	if signedIn {
		line, ok := vaultMoveSignIn(id, conn, &in)
		if !ok {
			logMove("not_signed_in")
			return refuse(http.StatusConflict, line)
		}
	} else if line, ok := vaultMoveKey(ctx, owner, id, conn, &in); !ok {
		logMove("key_unavailable")
		return refuse(http.StatusConflict, line)
	}
	body, _ := json.Marshal(in)
	moveCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(moveCtx, http.MethodPost, strings.TrimRight(c.Server, "/")+"/api/vault/me/connections/import", bytes.NewReader(body))
	if err != nil {
		logMove("error")
		return refuse(http.StatusBadRequest, "Connect to the server again.")
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := crewTeamHTTPClient(moveCtx).Do(req)
	if err != nil {
		logMove("error")
		return refuse(http.StatusBadGateway, "Your company's server can't be reached right now; try again when this Mac is online. "+app+" stays on your Mac.")
	}
	defer resp.Body.Close()
	if err := saveRenewedDesktopToken(owner, c, resp.Header.Get("X-Renewed-Token")); err != nil {
		log.Printf("[VAULT_MOVE] user=%s server=%s renewed sign-in not saved", owner, serverVaultConnShort(c.ID))
	}
	var answer struct {
		ID        string `json:"id"`
		Label     string `json:"label"`
		Error     string `json:"error"`
		OpenVault bool   `json:"open_vault"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&answer)
	if resp.StatusCode != http.StatusOK || !vaultConnectionID.MatchString(answer.ID) {
		result, status, line := "error", http.StatusBadGateway, strings.TrimSpace(answer.Error)
		switch {
		case resp.StatusCode == http.StatusConflict:
			result, status = "conflict", http.StatusConflict
		case resp.StatusCode == http.StatusUnauthorized:
			status, line = http.StatusUnauthorized, "Sign in to "+firstNonEmptyTrimmed(c.Name, "your company's server")+" again from Settings, then try again."
		case resp.StatusCode == http.StatusNotFound:
			line = firstNonEmptyTrimmed(c.Name, "Your company's server") + " can't take Vault apps yet; update it first."
		}
		if line == "" {
			line = app + " couldn't move; try again. Your Mac keeps its own sign-in."
		}
		logMove(result)
		out := map[string]any{"moved": false, "error": line}
		if answer.OpenVault {
			out["open_vault_url"] = strings.TrimRight(c.Server, "/") + "/vault"
		}
		return status, out
	}
	// The server renewed the sign-in: from now on only it renews. Remove this Mac's copy, then its app.
	advanceVaultOAuthGeneration(id)
	removeVaultCredentialFiles(id)
	mutex.Unlock()
	locked = false
	var removeErr error
	if conn.VaultID != "" {
		_, removeErr = vaultPersonRequest(ctx, owner, http.MethodDelete, "/api/vaults/"+url.PathEscape(conn.VaultID)+"/connectors/"+url.PathEscape(id), nil)
	} else {
		_, removeErr = vaultServiceRequest(ctx, owner, http.MethodDelete, "/api/admin/connectors/"+id, nil)
	}
	if removeErr != nil {
		log.Printf("[VAULT_MOVE] user=%s conn=%s local app not removed err_type=%T", owner, id, removeErr)
	}
	logMove("moved")
	api.retickMovedVaultApp(ctx, owner, id, serverVaultName(c.ID, answer.ID))
	return http.StatusOK, map[string]any{"moved": true, "server_id": answer.ID, "label": firstNonEmptyTrimmed(answer.Label, conn.Label)}
}

// vaultMoveSignIn opens the app's three sealed credential files into in; line says why not.
func vaultMoveSignIn(id string, conn vaultOAuthConnection, in *vaultMoveRequest) (string, bool) {
	again := "Sign in to " + vaultMoveAppName(conn.OAuthServer, conn.Label) + " on this Mac first, or sign in to it on the server."
	token, tokenErr := oauth.ReadTokenFile(getUserTokenFilePath(platformMCPTokenUserID, vaultCredentialName(id)))
	rawConfig, configErr := oauth.ReadTokenFile(vaultCredentialConfigPath(id))
	var config oauth.OAuthConfig
	if tokenErr != nil || configErr != nil || json.Unmarshal(rawConfig, &config) != nil {
		return again, false
	}
	// The setup moves without this Mac's file paths; a client secret kept in its own file travels inline.
	if config.ClientSecret == "" && config.ClientSecretFile != "" {
		if secret, err := oauth.ReadClientSecretFile(config.ClientSecretFile); err == nil {
			config.ClientSecret = secret
		}
	}
	config.TokenFile, config.ClientSecretFile = "", ""
	cleanConfig, _ := json.Marshal(config)
	in.OAuthServer, in.Token, in.Config = conn.OAuthServer, token, cleanConfig
	if client, err := oauth.ReadTokenFile(getUserClientFilePath(platformMCPTokenUserID, vaultCredentialName(id))); err == nil && len(client) > 0 {
		in.Client = client
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return again, false
	}
	return "", true
}

// vaultMoveKey puts the app's saved key (none for an open app) into in; line says why not.
func vaultMoveKey(ctx context.Context, owner, id string, conn vaultOAuthConnection, in *vaultMoveRequest) (string, bool) {
	app := firstNonEmptyTrimmed(conn.Label, conn.Provider, "This app")
	if conn.VaultID == "" || conn.OAuthServer != "" {
		return "Sign in to " + app + " on this Mac first, or sign in to it on the server.", false
	}
	data, err := vaultPersonRequest(ctx, owner, http.MethodGet, "/api/vaults/"+url.PathEscape(conn.VaultID)+"/connectors/"+url.PathEscape(id)+"/credentials", nil)
	var saved struct{ Credential, AuthScheme, Transport string }
	if err != nil || json.Unmarshal(data, &saved) != nil {
		return app + " can't move from this Mac.", false
	}
	in.Provider, in.Credential, in.AuthScheme, in.Transport = conn.Provider, saved.Credential, saved.AuthScheme, saved.Transport
	return "", true
}

// retickMovedVaultApp keeps a moved app chosen where it was: a Crew on "chosen apps only" that picked the Mac's app
// now picks the same app from the server (reviewer, 5 Nov), so nobody re-picks it.
func (api *StreamingAPI) retickMovedVaultApp(ctx context.Context, owner, oldID, serverName string) {
	records, err := defaultProjectOwners().All()
	if err != nil {
		return
	}
	old := vaultServerName(oldID)
	for _, rec := range records {
		if rec.OwnerID != owner {
			continue
		}
		root := crewProjectRootByID(rec.ProjectID)
		if root == "" {
			continue
		}
		selected, chosenOnly, err := projectAppSelection(ctx, root)
		if err != nil || !chosenOnly || !containsExactString(selected, old) {
			continue
		}
		err = api.setProjectSelectedServers(ctx, root, func(current []string) []string {
			out := []string{}
			for _, name := range current {
				if name != old {
					out = append(out, name)
				}
			}
			if !containsExactString(out, serverName) {
				out = append(out, serverName)
			}
			return out
		})
		log.Printf("[VAULT_MOVE] user=%s project=%s reticked=%s ok=%t", owner, rec.ProjectID, serverName, err == nil)
	}
}
