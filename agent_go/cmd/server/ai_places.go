package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ai_places.go implements GET /api/ai-places and POST /api/ai-places/use-mine (#6842):
// one server-decided contract across This Mac, connected online servers, and SSH machines.
// The backend decides each tool's state, whether "Use my <tool> here" moves/copies/signs in,
// and starts the action; the frontend renders what the backend returns.

var aiPlaceToolOrder = []string{"claude-code", "codex-cli", "cursor-cli", "pi-cli", "muse-cli", "agy-cli"}

type aiPlacesResponse struct {
	Places []aiPlaceView `json:"places"`
}

type aiPlaceView struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"` // "mac" | "online" | "machine"
	Name      string            `json:"name"`
	Reachable bool              `json:"reachable"`
	Tools     []aiPlaceToolView `json:"tools"`
}

type aiPlaceToolView struct {
	Provider     string     `json:"provider"`
	Label        string     `json:"label"`
	State        string     `json:"state"` // "yours" | "company" | "missing" | "expired" | "not_installed" | "not_allowed"
	Reason       string     `json:"reason,omitempty"`
	Method       string     `json:"method,omitempty"` // "move" | "copy" | "sign_in"
	Note         string     `json:"note,omitempty"`
	AccountID    string     `json:"account_id,omitempty"`
	Health       string     `json:"health,omitempty"`
	LastWorkedAt *time.Time `json:"last_worked_at,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	Billing      string     `json:"billing,omitempty"`
}

type aiPlaceUseMineRequest struct {
	Place    string `json:"place"`
	Provider string `json:"provider"`
}

type aiPlaceUseMineResponse struct {
	Done      bool                  `json:"done,omitempty"`
	AccountID string                `json:"account_id,omitempty"`
	SignIn    *aiPlaceSignInSession `json:"sign_in,omitempty"`
}

type aiPlaceSignInSession struct {
	Session   json.RawMessage `json:"session"`
	Place     string          `json:"place"`
	Provider  string          `json:"provider"`
	AccountID string          `json:"account_id"`
	StreamURL string          `json:"stream_url"`
	CancelURL string          `json:"cancel_url"`
}

type aiPlaceLocalCapability struct {
	hasAPIKey   bool
	keyAccount  string
	hasCLILogin bool
}

// handleAIPlaces serves GET /api/ai-places[?place=<mac | connection id>].
func (api *StreamingAPI) handleAIPlaces(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	userID, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	admin := currentUserIsAdmin(r)
	placeFilter := strings.TrimSpace(r.URL.Query().Get("place"))

	localCaps := api.localAIPlaceCapabilities(r.Context(), userID)

	var targets []desktopConnection
	includeLocal := placeFilter == "" || placeFilter == "mac" || placeFilter == "server"
	if desktopBootstrapHost != "" {
		desktopConnectionsMu.Lock()
		connections, _ := readDesktopConnections(userID)
		desktopConnectionsMu.Unlock()
		for _, c := range connections {
			if placeFilter == "" || c.ID == placeFilter {
				targets = append(targets, c)
			}
		}
	}
	if placeFilter != "" && !includeLocal && len(targets) == 0 {
		log.Printf("[AI_PLACE] event=list_refused actor=%s place=%s reason=place_not_found", userID, placeFilter)
		http.Error(w, "place not found", http.StatusNotFound)
		return
	}

	var places []aiPlaceView
	if includeLocal {
		places = append(places, api.buildLocalAIPlace(r.Context(), userID, admin))
	}

	if len(targets) > 0 {
		remoteResults := make([]aiPlaceView, len(targets))
		var wg sync.WaitGroup
		for i, c := range targets {
			wg.Add(1)
			go func(idx int, conn desktopConnection) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				remoteResults[idx] = api.buildRemoteAIPlace(ctx, userID, conn, localCaps)
			}(i, c)
		}
		wg.Wait()
		places = append(places, remoteResults...)
	}

	_ = json.NewEncoder(w).Encode(aiPlacesResponse{Places: places})
}

func (api *StreamingAPI) localAIPlaceCapabilities(ctx context.Context, userID string) map[string]aiPlaceLocalCapability {
	caps := map[string]aiPlaceLocalCapability{}
	stored, _ := LoadProviderKeys(ctx)
	for _, provider := range aiPlaceToolOrder {
		cap := aiPlaceLocalCapability{}
		if getStoredProviderAPIKey(stored, provider) != "" {
			cap.hasAPIKey = true
			cap.keyAccount = "global:" + provider
		}
		caps[provider] = cap
	}
	providerConnectionsMu.Lock()
	records, _ := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	for _, rec := range records {
		if rec.OwnerUserID != userID || rec.ViaConnection != "" {
			continue
		}
		cap := caps[rec.Provider]
		if rec.AuthMethod == "api_key" && strings.TrimSpace(rec.Credential) != "" {
			cap.hasAPIKey = true
			if cap.keyAccount == "" {
				cap.keyAccount = rec.ID
			}
		} else if rec.AuthMethod == "cli_login" {
			cap.hasCLILogin = true
		}
		caps[rec.Provider] = cap
	}
	// On Mac, check if global:<provider> is configured without a stored key (i.e. local CLI login).
	if desktopBootstrapHost != "" {
		views, err := api.listProviderAccountViews(ctx, userID, true, providerAccountScope{Principal: userID})
		if err == nil {
			for _, v := range views {
				if v.Relation == "server" && v.ViaConnection == "" && v.Configured != nil && *v.Configured {
					cap := caps[v.Provider]
					if !cap.hasAPIKey {
						cap.hasCLILogin = true
					}
					caps[v.Provider] = cap
				}
			}
		}
	}
	return caps
}

func (api *StreamingAPI) buildLocalAIPlace(ctx context.Context, userID string, admin bool) aiPlaceView {
	id, kind, name := "server", "online", "This server"
	if desktopBootstrapHost != "" {
		id, kind, name = "mac", "mac", "This Mac"
	}
	views, _ := api.listProviderAccountViews(ctx, userID, admin, providerAccountScope{Principal: userID})
	tools := make([]aiPlaceToolView, 0, len(aiPlaceToolOrder))
	for _, provider := range aiPlaceToolOrder {
		if !providerEnabled(provider) {
			continue
		}
		tool := evaluateAIPlaceToolForActor(ctx, userID, id, kind, name, provider, views, nil, nil, true)
		tools = append(tools, tool)
	}
	return aiPlaceView{ID: id, Kind: kind, Name: name, Reachable: true, Tools: tools}
}

type remoteProviderManifestInfo struct {
	runtimeAvailable        *bool
	personalAccountsAllowed *bool
}

func fetchRemoteProviderManifest(ctx context.Context, owner string, c desktopConnection) map[string]remoteProviderManifestInfo {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Server+"/api/providers/manifest", nil)
	if err != nil {
		return nil
	}
	resp, err := desktopServerDo(desktopHTTPClient(), owner, c, req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var payload struct {
		Providers []struct {
			ID               string `json:"id"`
			RuntimeAvailable *bool  `json:"runtime_available"`
		} `json:"providers"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&payload) != nil {
		return nil
	}
	out := make(map[string]remoteProviderManifestInfo, len(payload.Providers))
	for _, p := range payload.Providers {
		out[p.ID] = remoteProviderManifestInfo{runtimeAvailable: p.RuntimeAvailable}
	}
	return out
}

func (api *StreamingAPI) buildRemoteAIPlace(ctx context.Context, userID string, c desktopConnection, localCaps map[string]aiPlaceLocalCapability) aiPlaceView {
	place, _ := api.remoteAIPlaceAccounts(ctx, userID, c, localCaps)
	return place
}

func (api *StreamingAPI) remoteAIPlaceAccounts(ctx context.Context, userID string, c desktopConnection, localCaps map[string]aiPlaceLocalCapability) (aiPlaceView, []providerAccountView) {
	kind := "online"
	if c.Kind == desktopConnectionKindSSH {
		kind = "machine"
	}
	name := desktopConnectionLabel(c)
	unreachableKey := "ai_place|unreachable|" + firstNonEmptyTrimmed(userID, "default") + "|" + c.ID
	views, status, err := remoteAccountViews(ctx, userID, c)
	if err != nil || status != http.StatusOK {
		logOnChangeEvery(unreachableKey, logOnChangeSteady,
			"[AI_PLACE] event=place_unreachable actor=%s place=%s kind=%s status=%d reason=remote_error", userID, c.ID, kind, status)
		return aiPlaceView{ID: c.ID, Kind: kind, Name: name, Reachable: false, Tools: []aiPlaceToolView{}}, nil
	}
	logOnChangeLast.Delete(unreachableKey)
	manifest := fetchRemoteProviderManifest(ctx, userID, c)
	tools := make([]aiPlaceToolView, 0, len(aiPlaceToolOrder))
	for _, provider := range aiPlaceToolOrder {
		tool := evaluateAIPlaceToolForActor(ctx, userID, c.ID, kind, name, provider, views, manifest, localCaps, false)
		tools = append(tools, tool)
	}
	return aiPlaceView{ID: c.ID, Kind: kind, Name: name, Reachable: true, Tools: tools}, views
}

func evaluateAIPlaceTool(
	ctx context.Context,
	placeID, kind, placeName, provider string,
	views []providerAccountView,
	manifest map[string]remoteProviderManifestInfo,
	localCaps map[string]aiPlaceLocalCapability,
	isLocal bool,
) aiPlaceToolView {
	actor := ""
	if claims := GetUserFromContext(ctx); claims != nil {
		actor = claims.UserID
	}
	return evaluateAIPlaceToolForActor(ctx, actor, placeID, kind, placeName, provider, views, manifest, localCaps, isLocal)
}

func evaluateAIPlaceToolForActor(
	ctx context.Context,
	actor, placeID, kind, placeName, provider string,
	views []providerAccountView,
	manifest map[string]remoteProviderManifestInfo,
	localCaps map[string]aiPlaceLocalCapability,
	isLocal bool,
) aiPlaceToolView {
	label := providerAccountProductName(provider)
	tool := aiPlaceToolView{Provider: provider, Label: label}

	// 1. Check runtime installation.
	if isLocal {
		if _, _, err := detectProviderRuntime(provider); err != nil {
			tool.State = "not_installed"
			tool.Reason = fmt.Sprintf("%s is not installed on %s.", label, placeName)
			return tool
		}
	} else if info, ok := manifest[provider]; ok && info.runtimeAvailable != nil && !*info.runtimeAvailable {
		tool.State = "not_installed"
		tool.Reason = fmt.Sprintf("%s is not installed on %s.", label, placeName)
		return tool
	}

	// 2. Partition accounts for this provider on this place.
	var ownReady, ownExpired, companyReady *providerAccountView
	personalLocked := false
	ownViews, ownCfgNil, ownCfgFalse, ownPaused, ownUnusable := 0, 0, 0, 0, 0
	for i := range views {
		v := &views[i]
		if v.Provider != provider {
			continue
		}
		if v.PersonalAccountsAllowed != nil && !*v.PersonalAccountsAllowed {
			personalLocked = true
		}
		isOwn := false
		isCompany := false
		switch kind {
		case "mac", "machine":
			// On Mac or a single-user SSH machine, Relation=="server" with ViaConnection=="" is the machine's own login.
			if v.ViaConnection != "" {
				isCompany = true
			} else if v.Relation == "own" || v.Relation == "server" {
				isOwn = true
			}
		default: // "online"
			if v.Relation == "own" {
				isOwn = true
			} else if v.Relation == "server" {
				isCompany = true
			}
		}
		configured := v.Configured == nil || *v.Configured
		if isOwn {
			ownViews++
			if v.Configured == nil {
				ownCfgNil++
			} else if !*v.Configured {
				ownCfgFalse++
			}
			if v.Paused {
				ownPaused++
			}
			if !v.Usable {
				ownUnusable++
			}
			if v.Health == "sign_in_needed" {
				if ownExpired == nil {
					ownExpired = v
				}
			} else if v.Usable && configured && !v.Paused {
				if ownReady == nil {
					ownReady = v
				}
			}
		} else if isCompany && v.Usable && configured && !v.Paused && v.Health != "sign_in_needed" {
			if companyReady == nil {
				companyReady = v
			}
		}
	}
	if isLocal && personalProviderConnectionsLocked(provider) {
		personalLocked = true
	}

	method, note := chooseAIPlaceMethod(kind, placeName, provider, localCaps, isLocal)

	switch {
	case ownReady != nil:
		tool.State = "yours"
		tool.AccountID = ownReady.ID
		tool.Health = ownReady.Health
		tool.LastWorkedAt = ownReady.LastWorkedAt
		if isLocal {
			tool.Billing = accountBilling(ctx, provider, ownReady.ID)
			if provider == "pi-cli" {
				if exp := readPiAuthExpiryForAccount(ownReady.ID); exp != nil {
					tool.ExpiresAt = exp
					if exp.Before(time.Now().UTC()) {
						tool.State = "expired"
						tool.Reason = fmt.Sprintf("Your %s sign-in on %s expired.", label, placeName)
						tool.Method = "sign_in"
						tool.Note = fmt.Sprintf("Sign in again to keep using %s on %s.", label, placeName)
					}
				}
			}
		}
	case ownExpired != nil:
		tool.State = "expired"
		tool.AccountID = ownExpired.ID
		tool.Health = ownExpired.Health
		tool.LastWorkedAt = ownExpired.LastWorkedAt
		tool.Reason = fmt.Sprintf("Your %s sign-in on %s needs attention.", label, placeName)
		tool.Method = "sign_in"
		tool.Note = fmt.Sprintf("Sign in again to keep using %s on %s.", label, placeName)
	case companyReady != nil:
		tool.State = "company"
		tool.AccountID = companyReady.ID
		tool.Health = companyReady.Health
		tool.LastWorkedAt = companyReady.LastWorkedAt
		if !personalLocked && method != "" {
			tool.Method = method
			tool.Note = note
		}
	case personalLocked:
		tool.State = "not_allowed"
		tool.Reason = fmt.Sprintf("Personal %s accounts are turned off on %s.", label, placeName)
	default:
		tool.State = "missing"
		tool.Method = method
		tool.Note = note
	}
	actorKey := firstNonEmptyTrimmed(actor, "default")
	logKey := "ai_place|tool_state|" + actorKey + "|" + placeID + "|" + kind + "|" + provider
	if tool.State == "missing" || tool.State == "expired" {
		logOnChangeEvery(logKey, logOnChangeSteady,
			"[AI_PLACE] event=tool_state actor=%s place=%s kind=%s provider=%s state=%s method=%s own_views=%d cfg_nil=%d cfg_false=%d paused=%d unusable=%d",
			actorKey, placeID, kind, provider, tool.State, tool.Method, ownViews, ownCfgNil, ownCfgFalse, ownPaused, ownUnusable)
	} else {
		logOnChangeLast.Delete(logKey)
	}
	return tool
}

func chooseAIPlaceMethod(kind, placeName, provider string, localCaps map[string]aiPlaceLocalCapability, isLocal bool) (method, note string) {
	label := providerAccountProductName(provider)
	if isLocal || kind == "mac" {
		return "sign_in", fmt.Sprintf("Sign in once. It stays on %s for all your chats there.", placeName)
	}
	cap := localCaps[provider]
	if cap.hasAPIKey {
		return "copy", fmt.Sprintf("Copies your saved %s key to %s.", label, placeName)
	}
	// Codex login moves once to an online company server (never duplicated).
	// On SSH machines, keep sign_in unless a server-moved login is already synced there.
	if provider == "codex-cli" && kind == "online" && cap.hasCLILogin {
		return "move", fmt.Sprintf("Moves your Codex login to %s; this Mac then uses it there.", placeName)
	}
	return "sign_in", fmt.Sprintf("Sign in once. It stays on %s for all your chats there.", placeName)
}

// handleAIPlaceUseMine serves POST /api/ai-places/use-mine {place, provider}.
// Idempotent: returns {done:true, account_id} when already ready or after move/copy,
// or {sign_in:{...}} when interactive browser/CLI sign-in is required.
func (api *StreamingAPI) handleAIPlaceUseMine(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	userID, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	var req aiPlaceUseMineRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	placeID := strings.TrimSpace(req.Place)
	provider := strings.TrimSpace(req.Provider)
	if placeID == "" || provider == "" {
		http.Error(w, "place and provider are required", http.StatusBadRequest)
		return
	}
	admin := currentUserIsAdmin(r)
	localCaps := api.localAIPlaceCapabilities(r.Context(), userID)

	// Resolve target place view.
	var place aiPlaceView
	var remoteConn *desktopConnection
	if placeID == "mac" || placeID == "server" {
		place = api.buildLocalAIPlace(r.Context(), userID, admin)
	} else {
		conn, err := desktopConnectionFor(userID, placeID)
		if err != nil {
			log.Printf("[AI_PLACE] event=use_mine_refused actor=%s place=%s provider=%s reason=place_not_found", userID, placeID, provider)
			http.Error(w, "place not found", http.StatusNotFound)
			return
		}
		remoteConn = &conn
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		place = api.buildRemoteAIPlace(ctx, userID, conn, localCaps)
		cancel()
	}
	if !place.Reachable {
		log.Printf("[AI_PLACE] event=use_mine_refused actor=%s place=%s provider=%s reason=unreachable", userID, placeID, provider)
		http.Error(w, place.Name+" is not reachable right now.", http.StatusBadGateway)
		return
	}
	var tool *aiPlaceToolView
	for i := range place.Tools {
		if place.Tools[i].Provider == provider {
			tool = &place.Tools[i]
			break
		}
	}
	if tool == nil {
		log.Printf("[AI_PLACE] event=use_mine_refused actor=%s place=%s provider=%s reason=unknown_provider", userID, placeID, provider)
		http.Error(w, "provider not available on this place", http.StatusBadRequest)
		return
	}

	// Idempotent: already yours and healthy.
	if tool.State == "yours" {
		log.Printf("[AI_PLACE] event=use_mine_done actor=%s place=%s provider=%s state=yours reason=already_ready", userID, placeID, provider)
		_ = json.NewEncoder(w).Encode(aiPlaceUseMineResponse{Done: true, AccountID: tool.AccountID})
		return
	}
	if tool.Method == "" {
		reason := firstNonEmptyTrimmed(tool.Reason, "cannot configure this tool here")
		log.Printf("[AI_PLACE] event=use_mine_refused actor=%s place=%s provider=%s state=%s reason=%s", userID, placeID, provider, tool.State, reason)
		http.Error(w, reason, http.StatusForbidden)
		return
	}

	switch tool.Method {
	case "move":
		status, body := api.providerAccountsForward(r, http.MethodPost, "/api/provider-connections/"+url.PathEscape("global:"+provider)+"/move-to-server", map[string]string{"connectionID": "global:" + provider}, map[string]string{"server": placeID}, api.handleMoveLoginToServer)
		if status >= 300 {
			log.Printf("[AI_PLACE] event=use_mine_refused actor=%s place=%s provider=%s method=move status=%d reason=move_failed", userID, placeID, provider, status)
			http.Error(w, laptopActionErrorText(body), status)
			return
		}
		forgetCompanySync(userID)
		var res struct {
			AccountID string `json:"account_id"`
		}
		_ = json.Unmarshal([]byte(body), &res)
		log.Printf("[AI_PLACE] event=use_mine_done actor=%s place=%s provider=%s method=move account=%s", userID, placeID, provider, res.AccountID)
		_ = json.NewEncoder(w).Encode(aiPlaceUseMineResponse{Done: true, AccountID: res.AccountID})
		return

	case "copy":
		srcAccount := localCaps[provider].keyAccount
		if srcAccount == "" {
			srcAccount = "global:" + provider
		}
		status, body := api.providerAccountsForward(r, http.MethodPost, "/api/desktop-connections/"+url.PathEscape(placeID)+"/provider-accounts", nil, map[string]string{"account_id": srcAccount}, func(rw http.ResponseWriter, req *http.Request) {
			api.copyProviderAccountToServer(rw, req, placeID)
		})
		if status >= 300 {
			log.Printf("[AI_PLACE] event=use_mine_refused actor=%s place=%s provider=%s method=copy status=%d reason=copy_failed", userID, placeID, provider, status)
			http.Error(w, laptopActionErrorText(body), status)
			return
		}
		forgetCompanySync(userID)
		var res struct {
			AccountID string `json:"account_id"`
		}
		_ = json.Unmarshal([]byte(body), &res)
		log.Printf("[AI_PLACE] event=use_mine_done actor=%s place=%s provider=%s method=copy account=%s", userID, placeID, provider, res.AccountID)
		_ = json.NewEncoder(w).Encode(aiPlaceUseMineResponse{Done: true, AccountID: res.AccountID})
		return

	case "sign_in":
		signIn, status, errMsg := api.startAIPlaceSignIn(r, userID, place, remoteConn, tool)
		if errMsg != "" {
			log.Printf("[AI_PLACE] event=use_mine_refused actor=%s place=%s provider=%s method=sign_in status=%d reason=%s", userID, placeID, provider, status, errMsg)
			http.Error(w, errMsg, status)
			return
		}
		log.Printf("[AI_PLACE] event=use_mine_sign_in actor=%s place=%s provider=%s account=%s", userID, placeID, provider, signIn.AccountID)
		_ = json.NewEncoder(w).Encode(aiPlaceUseMineResponse{SignIn: signIn})
		return
	}

	http.Error(w, "unsupported method", http.StatusBadRequest)
}

func (api *StreamingAPI) startAIPlaceSignIn(r *http.Request, userID string, place aiPlaceView, conn *desktopConnection, tool *aiPlaceToolView) (*aiPlaceSignInSession, int, string) {
	provider := tool.Provider
	accountID := tool.AccountID
	if conn == nil {
		// Local Mac / this server: sign in on global:<provider> unless re-signing an existing personal account.
		if accountID == "" || tool.State == "company" {
			accountID = "global:" + provider
		}
		payload := map[string]any{
			"provider":        provider,
			"action":          "authenticate",
			"connection_id":   accountID,
			"cols":            100,
			"rows":            24,
			"replace_running": true,
		}
		status, body := api.providerAccountsForward(r, http.MethodPost, "/api/provider-setup/sessions", nil, payload, api.handleStartProviderSetup)
		if status >= 300 {
			return nil, status, laptopActionErrorText(body)
		}
		var parsed struct {
			Session json.RawMessage `json:"session"`
		}
		var sessID struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		_ = json.Unmarshal(parsed.Session, &sessID)
		return &aiPlaceSignInSession{
			Session:   parsed.Session,
			Place:     place.ID,
			Provider:  provider,
			AccountID: accountID,
			StreamURL: "/api/provider-setup/sessions/" + url.PathEscape(sessID.ID) + "/stream",
			CancelURL: "/api/provider-setup/sessions/" + url.PathEscape(sessID.ID),
		}, http.StatusOK, ""
	}

	// Remote place (online server or SSH machine).
	if place.Kind == "machine" {
		if accountID == "" || tool.State == "company" {
			accountID = "global:" + provider
		}
	} else {
		// Online server: create or reuse a personal cli_login account so we never overwrite company global:<provider>.
		if accountID == "" || tool.State == "company" {
			createdID, status, errMsg := ensureRemoteCLILoginAccount(r.Context(), userID, *conn, provider)
			if errMsg != "" {
				return nil, status, errMsg
			}
			accountID = createdID
		}
	}

	bodyBytes, _ := json.Marshal(map[string]any{
		"provider":        provider,
		"action":          "authenticate",
		"connection_id":   accountID,
		"cols":            100,
		"rows":            24,
		"replace_running": true,
	})
	setupReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, conn.Server+"/api/provider-setup/sessions", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, http.StatusInternalServerError, "could not build sign-in request"
	}
	setupReq.Header.Set("Content-Type", "application/json")
	resp, err := desktopServerDo(desktopHTTPClient(), userID, *conn, setupReq)
	if err != nil {
		return nil, http.StatusBadGateway, place.Name + " could not be reached"
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode >= 300 {
		return nil, resp.StatusCode, laptopActionErrorText(string(raw))
	}
	var parsed struct {
		Session json.RawMessage `json:"session"`
	}
	var sessID struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &parsed)
	_ = json.Unmarshal(parsed.Session, &sessID)
	base := "/api/connections/" + url.PathEscape(conn.ID) + "/api/provider-setup/sessions/" + url.PathEscape(sessID.ID)
	return &aiPlaceSignInSession{
		Session:   parsed.Session,
		Place:     conn.ID,
		Provider:  provider,
		AccountID: accountID,
		StreamURL: base + "/stream",
		CancelURL: base,
	}, http.StatusOK, ""
}

func ensureRemoteCLILoginAccount(ctx context.Context, userID string, c desktopConnection, provider string) (string, int, string) {
	views, status, err := remoteAccountViews(ctx, userID, c)
	if err != nil {
		return "", http.StatusBadGateway, "cannot reach " + desktopConnectionLabel(c)
	}
	if status != http.StatusOK {
		return "", status, fmt.Sprintf("%s refused account lookup (HTTP %d)", desktopConnectionLabel(c), status)
	}
	for _, v := range views {
		if v.Relation == "own" && v.Provider == provider && v.AuthMethod == "cli_login" {
			return v.ID, http.StatusOK, ""
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"provider":     provider,
		"display_name": providerAccountProductName(provider) + " (from my Mac)",
		"auth_method":  "cli_login",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Server+"/api/provider-connections", bytes.NewReader(payload))
	if err != nil {
		return "", http.StatusInternalServerError, "could not create remote account"
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := desktopServerDo(desktopHTTPClient(), userID, c, req)
	if err != nil {
		return "", http.StatusBadGateway, "cannot reach " + desktopConnectionLabel(c)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if resp.StatusCode >= 300 {
		return "", resp.StatusCode, laptopActionErrorText(string(raw))
	}
	var created struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &created) != nil || created.ID == "" {
		return "", http.StatusBadGateway, "invalid response creating account on " + desktopConnectionLabel(c)
	}
	return created.ID, http.StatusOK, ""
}

// readPiAuthExpiryForAccount reads only expiry metadata (never tokens) from a Pi account's auth.json.
func readPiAuthExpiryForAccount(accountID string) *time.Time {
	var home string
	if strings.HasPrefix(accountID, "global:") {
		home, _ = os.UserHomeDir()
	} else {
		home, _ = providerConnectionHome(accountID)
	}
	return readPiAuthExpiryFromHome(home)
}

func readPiAuthExpiryFromHome(home string) *time.Time {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(home, ".pi", "agent", "auth.json"))
	if err != nil {
		return nil
	}
	var entries map[string]struct {
		Refresh   string `json:"refresh"`
		Expires   int64  `json:"expires"`
		ExpiresAt string `json:"expires_at"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	var earliest *time.Time
	for _, entry := range entries {
		// Pi's `expires` is the short-lived (~1h) access token expiry; when a
		// refresh token is present, Pi refreshes it automatically and a real
		// refresh refusal is tracked via account_health (`sign_in_needed`).
		if strings.TrimSpace(entry.Refresh) != "" {
			continue
		}
		var t time.Time
		switch {
		case entry.Expires > 1e12:
			t = time.UnixMilli(entry.Expires).UTC()
		case entry.Expires > 0:
			t = time.Unix(entry.Expires, 0).UTC()
		case strings.TrimSpace(entry.ExpiresAt) != "":
			if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(entry.ExpiresAt)); err == nil {
				t = parsed.UTC()
			}
		}
		if t.IsZero() {
			continue
		}
		if earliest == nil || t.Before(*earliest) {
			cp := t
			earliest = &cp
		}
	}
	return earliest
}
