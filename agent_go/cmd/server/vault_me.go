package server

import (
	"log"
	"net/http"
	"regexp"
	"slices"

	"github.com/gorilla/mux"
)

// A person's own Vault on this server, for their own Mac (Vault step 5A, PLAT-856). The Mac signed in to this server
// lists the person's Vault apps here, calls one, or reads one secret, and gets only what the same person may use in
// their own turn on this server: the same Vault grants, checked again on every request. Only the person's own sign-in
// is accepted; access tokens, MCP and bot callers are refused. Secret values are never logged.

var vaultMeIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func (api *StreamingAPI) registerVaultMeRoutes(r *mux.Router) {
	r.HandleFunc("/vault/me/tools", api.handleVaultMeTools).Methods("GET")
	r.HandleFunc("/vault/me/mcp/{conn}", api.handleVaultMeMCP).Methods("GET", "POST", "DELETE")
	r.HandleFunc("/vault/me/secret/{name}", api.handleVaultMeSecret).Methods("GET")
	// "All my computers" (my_computers_vault.go): the person's own keys here, saved and removed from their Mac.
	r.HandleFunc("/vault/me/secret/{name}", api.handleVaultMeSecretSave).Methods("PUT")
	r.HandleFunc("/vault/me/secret/{name}", api.handleVaultMeSecretRemove).Methods("DELETE")
	r.HandleFunc("/vault/me/keys", api.handleVaultMeKeys).Methods("GET")
	// Two accounts of one person (linked_accounts.go).
	r.HandleFunc("/account/links", api.handleAccountLinks).Methods("GET", "POST")
	r.HandleFunc("/account/links/{id}", api.handleAccountLink).Methods("POST", "DELETE")
	r.HandleFunc("/my-plugin-pins", api.handleMyPluginPins).Methods("GET", "PUT")
	r.HandleFunc("/my-skills", api.handleMySkills).Methods("GET")
	r.HandleFunc("/my-skills/{slug}", api.handleMySkillGet).Methods("GET")
	r.HandleFunc("/my-skills/{slug}", api.handleMySkillSave).Methods("PUT")
	r.HandleFunc("/my-skills/{slug}", api.handleMySkillRemove).Methods("DELETE")
	r.HandleFunc("/vault/me/company-keys", api.handleVaultMeCompanyKeys).Methods("GET")
	r.HandleFunc("/vault/me/connections/{id}", api.handleVaultMeAppRemove).Methods("DELETE")
	// Vault step 5B (vault_move.go): the server takes a moved sign-in; the Mac app's route moves one there.
	r.HandleFunc("/vault/me/connections/import", api.handleVaultMeImport).Methods("POST")
	r.HandleFunc("/desktop-connections/{connection}/vault-apps/{id}/move", api.handleDesktopVaultMove).Methods("POST")
	// A chat moving online carries the person's Google account (online_google.go).
	r.HandleFunc("/vault/me/google/import", api.handleVaultMeGoogleImport).Methods("POST")
}

// vaultMeCaller is the signed-in person on a company server; anything else is refused.
func vaultMeCaller(w http.ResponseWriter, r *http.Request) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if IsLocalMode() {
		writeUsersError(w, http.StatusNotFound, "This is only on your company's server.")
		return "", false
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" || claims.AccessToken != nil || !plainSessionClaims(claims) || !activeMCPPerson(claims.UserID) {
		writeUsersError(w, http.StatusForbidden, "Sign in to this server from your Mac's Settings to use your Vault there.")
		return "", false
	}
	return claims.UserID, true
}

// handleVaultMeTools lists the person's Vault apps on this server with their tools: the rows their own turn here gets.
func (api *StreamingAPI) handleVaultMeTools(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	rows, err := vaultServersFor(r.Context(), person)
	if err != nil {
		log.Printf("[VAULT_ME] user=%s list result=unavailable err=%v", person, err)
		writeUsersError(w, http.StatusServiceUnavailable, "Your Vault on this server can't be read right now; try again.")
		return
	}
	// The rows are marked with which apps are the person's own, so a Mac can use those in all its projects.
	out := append([]vaultRuntimeServer{}, rows...)
	if own, _, err := ownVaultItems(r.Context(), person); err == nil {
		for i := range out {
			out[i].Own = own[out[i].ID]
		}
	}
	for _, apps := range linkedApps(r.Context(), person) {
		for _, app := range apps {
			if !slices.ContainsFunc(out, func(row vaultRuntimeServer) bool { return row.ID == app.ID }) {
				out = append(out, app)
			}
		}
	}
	logOnChange("vault_me_list|"+person, "[VAULT_ME] user=%s list result=ok apps=%d", person, len(out))
	writeUsersJSON(w, http.StatusOK, map[string]any{"servers": out})
}

// handleVaultMeMCP forwards one MCP request for one of the person's Vault apps to the gateway as that person, after
// checking that the app is in their current inventory; the gateway then checks their grants and argument rules.
func (api *StreamingAPI) handleVaultMeMCP(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	conn := mux.Vars(r)["conn"]
	if !vaultMeIDPattern.MatchString(conn) || r.Header.Get("Origin") != "" {
		writeUsersError(w, http.StatusBadRequest, "Choose one of your Vault apps.")
		return
	}
	target, secret, err := gatewayAdminServiceConfig()
	if err != nil || !vaultConfigured() {
		writeUsersError(w, http.StatusServiceUnavailable, "Vault is not set up on this server.")
		return
	}
	rows, err := vaultServersFor(r.Context(), person)
	if err != nil {
		log.Printf("[VAULT_ME] user=%s conn=%s result=unavailable err=%v", person, conn, err)
		writeUsersError(w, http.StatusServiceUnavailable, "Your Vault on this server can't be read right now; try again.")
		return
	}
	// An app of the person's linked account is used as that account.
	actor := ""
	if slices.ContainsFunc(rows, func(row vaultRuntimeServer) bool { return row.ID == conn }) {
		actor = person
	} else {
		actor = linkedAppHolder(r.Context(), person, conn)
	}
	if actor == "" {
		log.Printf("[VAULT_ME] user=%s conn=%s result=refused reason=not_in_vault", person, conn)
		writeUsersError(w, http.StatusForbidden, "This app isn't in your Vault on this server, or you can't use it.")
		return
	}
	log.Printf("[VAULT_ME] user=%s conn=%s method=%s as=%s result=forwarded", person, conn, r.Method, actor)
	vaultGatewayMCPProxy(target, secret, "/api/admin/runtime/mcp", vaultDelegation{Person: actor, Connector: conn}).ServeHTTP(w, r)
}

// handleVaultMeSecret answers one secret value the person may use on this server (the Vault grants a turn here uses).
// The name is logged, never the value.
func (api *StreamingAPI) handleVaultMeSecret(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	name := mux.Vars(r)["name"]
	// Values go to the person's Mac (its server makes this request), never to a web page.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeUsersError(w, http.StatusForbidden, "Secret values are only sent to your Mac.")
		return
	}
	if !vaultMeIDPattern.MatchString(name) {
		writeUsersError(w, http.StatusBadRequest, "Give a secret name, for example GITHUB_TOKEN.")
		return
	}
	rows, err := permittedGlobalSecrets(r.Context(), person)
	if err != nil {
		log.Printf("[VAULT_ME] user=%s secret=%s result=unavailable", person, name)
		writeUsersError(w, http.StatusServiceUnavailable, "Your Vault on this server can't be read right now; try again.")
		return
	}
	// own=1 asks for the person's own key only (a project not linked to this server).
	ownOnly := r.URL.Query().Get("own") == "1"
	var own map[string]bool
	ownKeys := func() map[string]bool {
		if own == nil {
			if _, own, err = ownVaultItems(r.Context(), person); own == nil {
				own = map[string]bool{}
			}
		}
		return own
	}
	if ownOnly {
		ownKeys()
		if err != nil {
			log.Printf("[VAULT_ME] user=%s secret=%s own=true result=unavailable", person, name)
			writeUsersError(w, http.StatusServiceUnavailable, "Your Vault on this server can't be read right now; try again.")
			return
		}
		rows = slices.DeleteFunc(slices.Clone(rows), func(row globalSecretEntry) bool { return !own[row.Name] })
	}
	// The exact name first; otherwise the one secret whose plain name matches (a Vault secret reaches scripts by it, and
	// a Mac may ask by the name the key has in that Mac's own Vault). With several, the person's own one.
	short := vaultSecretShortName(name)
	var match *globalSecretEntry
	for i := range rows {
		if rows[i].Name == name {
			match = &rows[i]
			break
		}
	}
	if match == nil {
		found := []*globalSecretEntry{}
		for i := range rows {
			if vaultSecretShortName(rows[i].Name) == short {
				found = append(found, &rows[i])
			}
		}
		if len(found) > 1 {
			mine := ownKeys()
			found = slices.DeleteFunc(found, func(row *globalSecretEntry) bool { return !mine[row.Name] })
		}
		if len(found) == 1 {
			match = found[0]
		}
	}
	if match == nil {
		match = linkedSecret(r.Context(), person, short)
	}
	if match == nil || match.Value == "" {
		log.Printf("[VAULT_ME] user=%s secret=%s result=not_found", person, name)
		writeUsersError(w, http.StatusNotFound, name+" isn't in your Vault on this server, or you can't use it.")
		return
	}
	log.Printf("[VAULT_ME] user=%s secret=%s own=%t result=ok", person, name, ownOnly)
	writeUsersJSON(w, http.StatusOK, map[string]string{"name": match.Name, "value": match.Value})
}
