package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// "All my computers" (#7107). A person's own key or app can live on one computer ("This Mac only") or in their own
// Vault on their company's server ("All my computers"), where every computer signed in as them uses it. It is moved,
// never copied: there is one place to change it, and a sign-in that renews itself cannot log its own copy out.
//
// A Mac may be signed in to several servers, so the person's items need one home that every computer agrees on: the
// server that received the first moved item (it remembers when), else the one most of this Mac's projects are linked
// to. Only the person's own items come from the home server; what a project's linked server offers is unchanged.

// --- The server side ---------------------------------------------------------------------------------------------

type vaultHomeRecord struct {
	Since int64 `json:"since"`
}

func vaultHomePath(person string) (string, error) {
	base, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "vault-home", sanitizeUserIDForPath(person)+".json"), nil
}

// vaultHomeSince is when person first moved an item here from one of their computers; 0 when they never did.
func vaultHomeSince(person string) int64 {
	path, err := vaultHomePath(person)
	if err != nil {
		return 0
	}
	raw, err := os.ReadFile(path)
	var rec vaultHomeRecord
	if err != nil || json.Unmarshal(raw, &rec) != nil {
		return 0
	}
	return rec.Since
}

func markVaultHome(person string) {
	if vaultHomeSince(person) != 0 {
		return
	}
	path, err := vaultHomePath(person)
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
			err = fsutil.WriteJSONAtomic(path, vaultHomeRecord{Since: time.Now().Unix()}, 0o600)
		}
	}
	log.Printf("[VAULT_PLACE] event=home_marked user=%s ok=%t", person, err == nil)
}

// ownVaultItems are the IDs of the apps and the Vault names of the keys in person's own "My accounts" vault.
func ownVaultItems(ctx context.Context, person string) (apps, keys map[string]bool, err error) {
	apps, keys = map[string]bool{}, map[string]bool{}
	if !vaultConfigured() {
		return apps, keys, nil
	}
	list, err := personalVaults(ctx, person)
	if err != nil {
		return nil, nil, err
	}
	for _, v := range list.Vaults {
		if v.Role != "owner" || v.Group.Name != personalVaultName {
			continue
		}
		for _, c := range v.Connections {
			apps[c.ID] = true
		}
		for _, name := range v.SecretNames {
			keys[name] = true
		}
	}
	return apps, keys, nil
}

// GET /api/vault/me/keys -> {"keys": [short names], "home_since": unix} — the person's own keys here, names only.
func (api *StreamingAPI) handleVaultMeKeys(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	_, keys, err := ownVaultItems(r.Context(), person)
	if err != nil {
		log.Printf("[VAULT_ME] user=%s keys result=unavailable err=%v", person, err)
		writeUsersError(w, http.StatusServiceUnavailable, "Your Vault on this server can't be read right now; try again.")
		return
	}
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	since := vaultHomeSince(person)
	for _, account := range linkedAccounts(person) {
		if _, theirs, err := ownVaultItems(r.Context(), account); err == nil {
			for name := range theirs {
				names = append(names, name)
			}
		}
		if at := vaultHomeSince(account); at != 0 && (since == 0 || at < since) {
			since = at
		}
	}
	names = shortSecretNames(names)
	logOnChange("vault_me_keys|"+person, "[VAULT_ME] user=%s keys result=ok keys=%d home=%t", person, len(names), since != 0)
	writeUsersJSON(w, http.StatusOK, map[string]any{"keys": names, "home_since": since})
}

// vaultMeKeyChange admits a change to one of the person's own keys from their Mac and names the key's vault.
func vaultMeKeyChange(w http.ResponseWriter, r *http.Request) (person, vaultID, name, full string, ok bool) {
	if person, ok = vaultMeCaller(w, r); !ok {
		return
	}
	ok = false
	name = mux.Vars(r)["name"]
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		log.Printf("[VAULT_PLACE] event=key_refused user=%s secret=%s reason=web_page", person, name)
		writeUsersError(w, http.StatusForbidden, "Keys are moved here from your Mac.")
		return
	}
	if !personVaultActive(person) || !vaultConfigured() {
		log.Printf("[VAULT_PLACE] event=key_refused user=%s secret=%s reason=no_own_vault", person, name)
		writeUsersError(w, http.StatusForbidden, "Your account can't keep its own keys on this server.")
		return
	}
	if !vaultSecretUserName.MatchString(name) {
		writeUsersError(w, http.StatusBadRequest, "Give a key name, for example GITHUB_TOKEN.")
		return
	}
	// A key of the person's linked account is changed where it is.
	if holder := ownKeyHolder(r.Context(), person, name); holder != person {
		log.Printf("[ACCOUNT_LINK] event=key_change user=%s from=%s secret=%s", person, holder, name)
		person = holder
	}
	var err error
	if vaultID, err = ensurePersonalVault(r.Context(), person); err == nil {
		full, err = vaultSecretName(vaultID, name)
	}
	if err != nil {
		log.Printf("[VAULT_PLACE] event=key_refused user=%s secret=%s reason=vault_unavailable", person, name)
		writeUsersError(w, http.StatusServiceUnavailable, "Your Vault on this server can't be reached right now; try again.")
		return
	}
	ok = true
	return
}

// PUT /api/vault/me/secret/{name} {"value", "replace"} -> 200 | 409 {"exists": true} when another value is saved.
func (api *StreamingAPI) handleVaultMeSecretSave(w http.ResponseWriter, r *http.Request) {
	person, vaultID, name, full, ok := vaultMeKeyChange(w, r)
	if !ok {
		return
	}
	var in struct {
		Value   string `json:"value"`
		Replace bool   `json:"replace"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in) != nil || strings.TrimSpace(in.Value) == "" {
		writeUsersError(w, http.StatusBadRequest, "Send the key's value.")
		return
	}
	saved, exists := managedGlobalValue(full)
	if exists && saved != in.Value && !in.Replace {
		log.Printf("[VAULT_PLACE] event=key_refused user=%s secret=%s reason=different_value_exists", person, name)
		writeUsersJSON(w, http.StatusConflict, map[string]any{"error": "You already have a different " + name + " on all your computers.", "exists": true})
		return
	}
	if err := api.setVaultSecret(r.Context(), person, vaultID, name, in.Value, true); err != nil {
		log.Printf("[VAULT_PLACE] event=key_refused user=%s secret=%s reason=not_saved err=%v", person, name, err)
		writeUsersError(w, http.StatusBadGateway, name+" couldn't be saved on your company's server; try again.")
		return
	}
	markVaultHome(person)
	log.Printf("[VAULT_PLACE] event=key_saved user=%s secret=%s replaced=%t", person, name, exists)
	writeUsersJSON(w, http.StatusOK, map[string]any{"name": name})
}

// DELETE /api/vault/me/secret/{name}: the person moved their own key back to one computer.
func (api *StreamingAPI) handleVaultMeSecretRemove(w http.ResponseWriter, r *http.Request) {
	person, vaultID, name, _, ok := vaultMeKeyChange(w, r)
	if !ok {
		return
	}
	if err := api.removeVaultSecret(r.Context(), person, vaultID, name); err != nil {
		log.Printf("[VAULT_PLACE] event=key_not_removed user=%s secret=%s err=%v", person, name, err)
		writeUsersError(w, http.StatusBadGateway, name+" couldn't be removed from your company's server; try again.")
		return
	}
	log.Printf("[VAULT_PLACE] event=key_removed user=%s secret=%s", person, name)
	writeUsersJSON(w, http.StatusOK, map[string]any{"name": name})
}

// DELETE /api/vault/me/connections/{id}: the person removed one of their own apps from all their computers.
func (api *StreamingAPI) handleVaultMeAppRemove(w http.ResponseWriter, r *http.Request) {
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	id := mux.Vars(r)["id"]
	refuse := func(status int, reason, line string) {
		log.Printf("[VAULT_PLACE] event=app_not_removed user=%s conn=%s reason=%s", person, id, reason)
		writeUsersError(w, status, line)
	}
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		refuse(http.StatusForbidden, "web_page", "Apps are removed here from your Mac.")
		return
	}
	if holder := linkedAppHolder(r.Context(), person, id); holder != "" {
		log.Printf("[ACCOUNT_LINK] event=app_change user=%s from=%s conn=%s", person, holder, id)
		person = holder
	}
	apps, _, err := ownVaultItems(r.Context(), person)
	if err != nil {
		refuse(http.StatusServiceUnavailable, "vault_unavailable", "Your Vault on this server can't be reached right now; try again.")
		return
	}
	vaultID, err := ensurePersonalVault(r.Context(), person)
	if err != nil || !apps[id] || !vaultConnectionID.MatchString(id) {
		refuse(http.StatusForbidden, "not_own_app", "Only your own apps can be removed here.")
		return
	}
	if _, err := vaultPersonRequest(r.Context(), person, http.MethodDelete, "/api/vaults/"+url.PathEscape(vaultID)+"/connectors/"+url.PathEscape(id), nil); err != nil {
		refuse(http.StatusBadGateway, "vault_refused", "The app couldn't be removed; try again.")
		return
	}
	mutex := platformMCPOAuthMutex("vault:" + id)
	mutex.Lock()
	advanceVaultOAuthGeneration(id)
	removeVaultCredentialFiles(id)
	mutex.Unlock()
	log.Printf("[VAULT_PLACE] event=app_removed user=%s conn=%s", person, id)
	writeUsersJSON(w, http.StatusOK, map[string]any{"id": id})
}

// --- The Mac side ------------------------------------------------------------------------------------------------

// macVaultSource is one server a Mac project takes Vault items from. ownOnly keeps it to the person's own items.
type macVaultSource struct {
	conn    desktopConnection
	ownOnly bool
}

// macOwnVault is what one server says about the person's own keys there (names only).
type macOwnVault struct {
	Keys      []string `json:"keys"`
	HomeSince int64    `json:"home_since"`
}

type macOwnVaultEntry struct {
	at  time.Time
	own macOwnVault
	ok  bool
}

type homeVaultEntry struct {
	at      time.Time
	servers string // the sign-ins it was chosen from
	connID  string
}

const (
	macOwnVaultFresh = time.Minute
	macOwnVaultStale = 10 * time.Minute
	homeVaultFresh   = 5 * time.Minute
)

var (
	macOwnVaultCache      sync.Map // person|connection -> macOwnVaultEntry
	macOwnVaultRefreshing sync.Map
	homeVaultCache        sync.Map // person -> homeVaultEntry
	homeVaultRefreshing   sync.Map
)

func resetMyComputersVaultCaches() {
	for _, m := range []*sync.Map{&macOwnVaultCache, &macOwnVaultRefreshing, &homeVaultCache, &homeVaultRefreshing} {
		m.Clear()
	}
}

// forgetMyComputersVault drops what this Mac remembers of person's server items, so a change shows at once.
func forgetMyComputersVault(person string) {
	invalidateServerVaultCachesForOwner(person)
	macOwnVaultCache.Range(func(k, _ any) bool {
		if key, ok := k.(string); ok && strings.HasPrefix(key, person+"|") {
			macOwnVaultCache.Delete(k)
		}
		return true
	})
	homeVaultCache.Delete(person)
	serverVaultToolsCache.Lock()
	for key := range serverVaultToolsCache.entries {
		if strings.HasPrefix(key, person+"\x00") {
			delete(serverVaultToolsCache.entries, key)
		}
	}
	serverVaultToolsCache.Unlock()
}

func fetchMacOwnVault(ctx context.Context, person string, conn desktopConnection) macOwnVaultEntry {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	started := time.Now()
	body, result := serverVaultGet(ctx, person, conn, "/api/vault/me/keys")
	entry := macOwnVaultEntry{at: time.Now()}
	if result == "ok" && json.Unmarshal(body, &entry.own) == nil {
		entry.ok = true
	}
	// An older server has no such route: it answers refused, and simply has nothing for all computers.
	logOnChange("vault_own_keys|"+person+"|"+conn.ID, "[VAULT_REMOTE] user=%s conn=%s own_keys result=%s ok=%t keys=%d home=%t ms=%d", person, serverVaultConnShort(conn.ID), result, entry.ok, len(entry.own.Keys), entry.own.HomeSince != 0, time.Since(started).Milliseconds())
	macOwnVaultCache.Store(person+"|"+conn.ID, entry)
	return entry
}

// macOwnVaultFor is the person's own keys on conn's server: remembered for a minute, then refreshed in the background.
func macOwnVaultFor(ctx context.Context, person string, conn desktopConnection) (macOwnVault, bool) {
	key := person + "|" + conn.ID
	if cached, ok := macOwnVaultCache.Load(key); ok {
		entry := cached.(macOwnVaultEntry)
		age := time.Since(entry.at)
		if age < macOwnVaultFresh {
			return entry.own, entry.ok
		}
		if age < macOwnVaultStale {
			if _, busy := macOwnVaultRefreshing.LoadOrStore(key, struct{}{}); !busy {
				go func() {
					defer macOwnVaultRefreshing.Delete(key)
					// A server that does not answer keeps what it last said, until that is too old to use.
					if next := fetchMacOwnVault(context.Background(), person, conn); !next.ok && entry.ok {
						macOwnVaultCache.Store(key, entry)
					}
				}()
			}
			return entry.own, entry.ok
		}
	}
	entry := fetchMacOwnVault(ctx, person, conn)
	return entry.own, entry.ok
}

// homeVaultServer is the server person's "All my computers" items live on, when this computer is signed in to one.
func homeVaultServer(ctx context.Context, person string) (desktopConnection, bool) {
	if !IsLocalMode() || person == "" {
		return desktopConnection{}, false
	}
	conns, err := teamServerConnections(person)
	if err != nil || len(conns) == 0 {
		return desktopConnection{}, false
	}
	ids := make([]string, 0, len(conns))
	for _, c := range conns {
		ids = append(ids, c.ID)
	}
	servers := strings.Join(ids, ",")
	pick := func(id string) (desktopConnection, bool) {
		for _, c := range conns {
			if c.ID == id {
				return c, true
			}
		}
		return desktopConnection{}, false
	}
	if cached, ok := homeVaultCache.Load(person); ok {
		if entry := cached.(homeVaultEntry); entry.servers == servers {
			if time.Since(entry.at) >= homeVaultFresh {
				if _, busy := homeVaultRefreshing.LoadOrStore(person, struct{}{}); !busy {
					go func() {
						defer homeVaultRefreshing.Delete(person)
						chooseHomeVault(context.Background(), person, servers, conns)
					}()
				}
			}
			return pick(entry.connID)
		}
	}
	return pick(chooseHomeVault(ctx, person, servers, conns))
}

// chooseHomeVault asks every signed-in server once and remembers the answer.
func chooseHomeVault(ctx context.Context, person, servers string, conns []desktopConnection) string {
	own := make([]macOwnVault, len(conns))
	answered := make([]bool, len(conns))
	var wg sync.WaitGroup
	for i, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			own[i], answered[i] = macOwnVaultFor(ctx, person, c)
		}()
	}
	wg.Wait()
	linked := map[string]int{}
	if len(conns) > 1 {
		linked = linkedProjectsByServer(person)
	}
	best, reason := -1, "none"
	for i := range conns {
		if !answered[i] {
			continue
		}
		switch {
		case best < 0:
			best = i
		case own[i].HomeSince != 0 && (own[best].HomeSince == 0 || own[i].HomeSince < own[best].HomeSince):
			best = i
		case own[best].HomeSince == 0 && own[i].HomeSince == 0 && linked[conns[i].ID] > linked[conns[best].ID]:
			best = i
		}
	}
	id := ""
	if best >= 0 {
		id, reason = conns[best].ID, "most_linked_projects"
		switch {
		case own[best].HomeSince != 0:
			reason = "has_moved_items"
		case len(conns) == 1:
			reason = "only_server"
		}
	}
	logOnChange("vault_home|"+person, "[VAULT_PLACE] event=home_server user=%s conn=%s servers=%d reason=%s", person, serverVaultConnShort(id), len(conns), reason)
	entry := homeVaultEntry{at: time.Now(), servers: servers, connID: id}
	if best < 0 {
		// Nobody answered: ask again in a minute rather than in five.
		entry.at = entry.at.Add(macOwnVaultFresh - homeVaultFresh)
	}
	homeVaultCache.Store(person, entry)
	return id
}

// linkedProjectsByServer counts this Mac's projects of person linked to each saved server.
func linkedProjectsByServer(person string) map[string]int {
	out := map[string]int{}
	records, err := defaultProjectOwners().All()
	if err != nil {
		return out
	}
	for _, rec := range records {
		if rec.OwnerID != person || rec.ProjectID == "" {
			continue
		}
		if b, err := crewroot.ReadSync(rec.ProjectID); err == nil && b != nil && b.Side == "local" && b.ConnectionID != "" {
			out[b.ConnectionID]++
		}
	}
	return out
}

// macVaultSources are the servers a Mac project's Vault items come from besides this Mac's own Vault: the project's
// linked server (everything the person may use there), then their home server (only their own items). err means the
// linked server's sign-in is missing; the home server is still returned.
func macVaultSources(ctx context.Context, person, root string) ([]macVaultSource, error) {
	if !IsLocalMode() || person == "" {
		return nil, nil
	}
	p, paired, err := pairedServerCrewFor(person, root)
	out := []macVaultSource{}
	if err == nil && paired {
		out = append(out, macVaultSource{conn: p.conn})
		// Signed in to that one server only: it is also the home, and everything there is already listed.
		if conns, connErr := teamServerConnections(person); connErr == nil && len(conns) == 1 && conns[0].ID == p.conn.ID {
			return out, nil
		}
	}
	if home, ok := homeVaultServer(ctx, person); ok && !(len(out) > 0 && out[0].conn.ID == home.ID) {
		out = append(out, macVaultSource{conn: home, ownOnly: true})
	}
	return out, err
}

// macServerKey reports whether name is one of the person's own keys on a server this Mac project can use.
func macServerKey(ctx context.Context, person, root, name string) bool {
	sources, _ := macVaultSources(ctx, person, root)
	for _, src := range sources {
		if own, ok := macOwnVaultFor(ctx, person, src.conn); ok && slices.Contains(own.Keys, vaultSecretShortName(name)) {
			return true
		}
	}
	return false
}

// macServerKeyAnywhere is macServerKey for a Mac project not named here: the person's own key on any server this Mac is
// signed in to. Whether the project gets its value is decided when it is read.
func macServerKeyAnywhere(ctx context.Context, person, name string) bool {
	if !IsLocalMode() || person == "" {
		return false
	}
	conns, err := teamServerConnections(person)
	if err != nil {
		return false
	}
	for _, conn := range conns {
		if own, ok := macOwnVaultFor(ctx, person, conn); ok && slices.Contains(own.Keys, vaultSecretShortName(name)) {
			return true
		}
	}
	return false
}

// addServerVaultItems lists, in a Mac project's Vault panel, the person's items on their servers beside this Mac's own,
// and says which of the Mac's own items can be switched to all computers (the caller's Yours rows).
func (api *StreamingAPI) addServerVaultItems(ctx context.Context, lender, root string, yours []projectVaultItem, movable map[string]bool, localVaultID string, chosenOnly bool, chosen []string, secretUsed func(string) bool) []projectVaultItem {
	home, hasHome := homeVaultServer(ctx, lender)
	hasKey := map[string]bool{}
	for i := range yours {
		if yours[i].Kind == "shared_secret" {
			hasKey[vaultSecretShortName(yours[i].ID)] = true
		}
		yours[i].CanMove = hasHome && movable[yours[i].Kind+":"+yours[i].ID]
	}
	sources, _ := macVaultSources(ctx, lender, root)
	for _, src := range sources {
		atHome := hasHome && src.conn.ID == home.ID
		rows, err := cachedServerVaultTools(ctx, lender, src.conn)
		if err == nil {
			for _, row := range rows {
				if src.ownOnly && !row.Own || slices.ContainsFunc(yours, func(i projectVaultItem) bool { return i.Kind == "mcp" && i.ID == row.Name }) {
					continue
				}
				yours = append(yours, projectVaultItem{
					ID: row.Name, Name: strings.TrimSuffix(row.Label, serverVaultLabelSuffix), Provider: row.Provider, Kind: "mcp",
					Source: "you", Location: "server", Status: "connected", Everywhere: row.Own && atHome,
					Selected: !chosenOnly || slices.Contains(chosen, row.Name), CanSelect: true,
				})
			}
		}
		own, _ := macOwnVaultFor(ctx, lender, src.conn)
		for _, short := range own.Keys {
			if hasKey[short] {
				continue // this Mac's own key with the name is the one used here
			}
			hasKey[short] = true
			// Listed under the name it would have in this Mac's Vault, so a project's tick survives moving it.
			id := short
			if full, err := vaultSecretName(localVaultID, short); err == nil {
				id = full
			}
			yours = append(yours, projectVaultItem{ID: id, Name: short, Kind: "shared_secret", Source: "you", Location: "server", Status: "stored", Selected: secretUsed(id), CanSelect: true, CanReveal: atHome && id != short, Everywhere: atHome, CanMove: atHome})
		}
	}
	return yours
}

// sendVaultMe is one change to the person's own Vault on conn's server.
func sendVaultMe(ctx context.Context, person string, conn desktopConnection, method, route string, payload any) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(conn.Server, "/")+route, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+conn.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := crewTeamHTTPClient(ctx).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if err := saveRenewedDesktopToken(person, conn, resp.Header.Get("X-Renewed-Token")); err != nil {
		log.Printf("[VAULT_PLACE] user=%s conn=%s renewed sign-in not saved", person, serverVaultConnShort(conn.ID))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, data, err
}

// vaultPlaceOutcome is what moving an item did. NeedsReplace asks the person first: another value has that name there.
type vaultPlaceOutcome struct {
	Moved        bool   `json:"moved"`
	NeedsReplace bool   `json:"needs_replace,omitempty"`
	Message      string `json:"message"`
}

// setVaultItemPlace moves one of the person's own keys or apps between this Mac and all their computers.
func (api *StreamingAPI) setVaultItemPlace(ctx context.Context, person, kind, id, place, expectedHome string, replace bool) (vaultPlaceOutcome, error) {
	name := vaultSecretShortName(id)
	if kind == "" {
		// A chat may leave it out: an app is named by its connection ID, a key by its name.
		kind = "shared_secret"
		if app := strings.TrimPrefix(id, "vault_"); strings.HasPrefix(app, serverVaultPrefix) || vaultConnectionID.MatchString(app) {
			kind = "mcp"
		}
	}
	refuse := func(reason, line string) (vaultPlaceOutcome, error) {
		log.Printf("[VAULT_PLACE] event=move_refused user=%s kind=%s item=%s place=%s reason=%s", person, kind, name, place, reason)
		return vaultPlaceOutcome{}, errors.New(line)
	}
	if !IsLocalMode() {
		return refuse("not_mac", "Choose this in the AgentWorks app on your Mac.")
	}
	if !personVaultActive(person) {
		return refuse("no_own_vault", "Your account can't keep its own keys and apps.")
	}
	if place != "all" && place != "mac" {
		return refuse("bad_place", "Choose all (all your computers) or mac (this Mac only).")
	}
	home, ok := homeVaultServer(ctx, person)
	if !ok {
		return refuse("no_home_server", "Sign in to your company's server in Settings first. Your keys and apps reach your other computers through it.")
	}
	if expectedHome != "" && (home.ID != expectedHome || place != "all" || replace || strings.HasPrefix(id, serverVaultPrefix)) {
		return refuse("destination_mismatch", "Choose an item on this Mac and check the destination again. Nothing was moved.")
	}
	server := firstNonEmptyTrimmed(home.Name, "your company's server")
	unreachable := server + " can't be reached right now; try again when this Mac is online. Nothing was moved."
	done := func(line string) (vaultPlaceOutcome, error) {
		forgetMyComputersVault(person)
		log.Printf("[VAULT_PLACE] event=moved user=%s conn=%s kind=%s item=%s place=%s", person, serverVaultConnShort(home.ID), kind, name, place)
		publishCrewPanelForPerson(person)
		return vaultPlaceOutcome{Moved: true, Message: line}, nil
	}
	ask := func(line string) (vaultPlaceOutcome, error) {
		log.Printf("[VAULT_PLACE] event=move_refused user=%s kind=%s item=%s place=%s reason=different_value_exists", person, kind, name, place)
		return vaultPlaceOutcome{NeedsReplace: true, Message: line}, nil
	}
	switch kind {
	case "mcp":
		if place == "mac" {
			return refuse("app_stays", "An app on all your computers can't move back. Remove it from all your computers, then connect it on this Mac.")
		}
		if strings.HasPrefix(id, serverVaultPrefix) {
			return vaultPlaceOutcome{Moved: true, Message: "This app is already on all your computers."}, nil
		}
		_, out := api.moveVaultAppToServer(ctx, person, home, strings.TrimPrefix(id, "vault_"))
		if moved, _ := out["moved"].(bool); !moved {
			line, _ := out["error"].(string)
			return refuse("app_not_moved", firstNonEmptyTrimmed(line, "This app couldn't move; try again."))
		}
		label, _ := out["label"].(string)
		return done(firstNonEmptyTrimmed(label, "The app") + " is on all your computers now.")
	case "shared_secret":
	default:
		return refuse("bad_kind", "Choose one of your keys (shared_secret) or apps (mcp).")
	}
	if !vaultSecretUserName.MatchString(name) {
		return refuse("bad_name", "Choose one of your keys from this project's Vault panel.")
	}
	vaultID, err := ensurePersonalVault(ctx, person)
	if err != nil {
		return refuse("vault_unavailable", "Your Vault on this Mac can't be reached right now; try again.")
	}
	full, err := vaultSecretName(vaultID, name)
	if err != nil {
		return refuse("bad_name", err.Error())
	}
	local, here := managedGlobalValue(full)
	route := "/api/vault/me/secret/" + url.PathEscape(name)
	if place == "all" {
		if !here {
			if macServerKey(ctx, person, "", name) {
				return vaultPlaceOutcome{Moved: true, Message: name + " is already on all your computers."}, nil
			}
			return refuse("no_such_key", "You have no key called "+name+" on this Mac.")
		}
		if slices.ContainsFunc(gitHubConnections(person), func(rec githubAccountRecord) bool { return rec.SecretName == full }) {
			return refuse("github_connection", "This GitHub sign-in belongs to this Mac. Connect GitHub on your other computer instead.")
		}
		status, body, err := sendVaultMe(ctx, person, home, http.MethodPut, route, map[string]any{"value": local, "replace": replace})
		switch {
		case err != nil:
			return refuse("unreachable", unreachable)
		case status == http.StatusConflict:
			return ask("You already have a different " + name + " on all your computers. Replace it with this Mac's?")
		case status == http.StatusUnauthorized:
			return refuse("sign_in", "Sign in to "+server+" again from Settings, then try again.")
		case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
			return refuse("old_server", server+" can't keep keys for all your computers yet; it needs an update.")
		case status != http.StatusOK:
			var out struct{ Error string }
			_ = json.Unmarshal(body, &out)
			return refuse("server_refused", firstNonEmptyTrimmed(out.Error, name+" couldn't move; try again."))
		}
		if err := api.removeVaultSecret(ctx, person, vaultID, name); err != nil {
			return refuse("local_copy_left", name+" is on all your computers, but this Mac's copy couldn't be removed; try again.")
		}
		return done(name + " is on all your computers now.")
	}
	body, result := serverVaultGet(ctx, person, home, route+"?own=1")
	var got struct {
		Value string `json:"value"`
	}
	switch {
	case result == "sign_in":
		return refuse("sign_in", "Sign in to "+server+" again from Settings, then try again.")
	case result == "unreachable":
		return refuse("unreachable", unreachable)
	case result != "ok" || json.Unmarshal(body, &got) != nil || got.Value == "":
		return refuse("no_such_key", "You have no key called "+name+" on all your computers.")
	}
	if here && local != got.Value && !replace {
		return ask("This Mac already has a different " + name + ". Replace it with the one from all your computers?")
	}
	if err := api.setVaultSecret(ctx, person, vaultID, name, got.Value, true); err != nil {
		return refuse("not_saved_here", name+" couldn't be saved on this Mac; try again.")
	}
	if status, _, err := sendVaultMe(ctx, person, home, http.MethodDelete, route, nil); err != nil || status != http.StatusOK {
		return refuse("server_copy_left", name+" is saved on this Mac, but couldn't be taken off your other computers; try again.")
	}
	return done(name + " is on this Mac only now.")
}

// keyOnlyOnServer is the home server holding person's key name, when this Mac has none of its own with that name: what
// is done to the key here (a new value, removing it, viewing it) is done there.
func keyOnlyOnServer(ctx context.Context, person, vaultID, name string) (desktopConnection, bool) {
	if !IsLocalMode() {
		return desktopConnection{}, false
	}
	full, err := vaultSecretName(vaultID, name)
	if err != nil {
		return desktopConnection{}, false
	}
	if _, here := managedGlobalValue(full); here {
		return desktopConnection{}, false
	}
	home, ok := homeVaultServer(ctx, person)
	if !ok {
		return desktopConnection{}, false
	}
	own, ok := macOwnVaultFor(ctx, person, home)
	return home, ok && slices.Contains(own.Keys, name)
}

// saveOwnKey stores a key in the person's own Vault: on their server when that is where the key lives, so a new value
// reaches all their computers instead of hiding behind a copy on this Mac.
func (api *StreamingAPI) saveOwnKey(ctx context.Context, person, vaultID, name, value string, replace bool) error {
	home, onServer := keyOnlyOnServer(ctx, person, vaultID, name)
	if !onServer {
		return api.setVaultSecret(ctx, person, vaultID, name, value, replace)
	}
	if strings.TrimSpace(value) == "" {
		return errors.New("a non-empty value is required")
	}
	status, _, err := sendVaultMe(ctx, person, home, http.MethodPut, "/api/vault/me/secret/"+url.PathEscape(name), map[string]any{"value": value, "replace": replace})
	log.Printf("[VAULT_PLACE] event=key_updated user=%s conn=%s secret=%s status=%d ok=%t", person, serverVaultConnShort(home.ID), name, status, err == nil && status == http.StatusOK)
	switch {
	case err == nil && status == http.StatusOK:
		forgetMyComputersVault(person)
		return nil
	case err == nil && status == http.StatusConflict:
		return errors.New("this vault already has a secret with that name; replace it explicitly")
	}
	return errors.New(name + " is kept on your company's server, which couldn't be reached; try again")
}

// removeKeyOnServer deletes a key that lives on all the person's computers; false when the key is not such a one.
func (api *StreamingAPI) removeKeyOnServer(ctx context.Context, person, vaultID, name string) (bool, error) {
	home, onServer := keyOnlyOnServer(ctx, person, vaultID, name)
	if !onServer {
		return false, nil
	}
	status, _, err := sendVaultMe(ctx, person, home, http.MethodDelete, "/api/vault/me/secret/"+url.PathEscape(name), nil)
	ok := err == nil && status == http.StatusOK
	log.Printf("[VAULT_PLACE] event=key_deleted user=%s conn=%s secret=%s status=%d ok=%t", person, serverVaultConnShort(home.ID), name, status, ok)
	if !ok {
		return false, errors.New(name + " is kept on your company's server, which couldn't be reached; try again")
	}
	forgetMyComputersVault(person)
	publishCrewPanelForPerson(person)
	return true, nil
}

// revealKeyOnServer is the value of a key of the person's that lives on all their computers, for the person's own
// screen on this Mac. name is the name the key has in this Mac's own Vault (addServerVaultItems).
func (api *StreamingAPI) revealKeyOnServer(ctx context.Context, person, name string) (string, bool) {
	claims := GetUserFromContext(ctx)
	if !IsLocalMode() || !isVaultSecretName(name) || claims == nil || claims.AccessToken != nil || !personVaultActive(person) {
		return "", false
	}
	if _, here := managedGlobalValue(name); here {
		return "", false
	}
	vaultID, err := ensurePersonalVault(ctx, person)
	if err != nil {
		return "", false
	}
	short := vaultSecretShortName(name)
	if full, err := vaultSecretName(vaultID, short); err != nil || full != name {
		return "", false
	}
	home, onServer := keyOnlyOnServer(ctx, person, vaultID, short)
	if !onServer {
		return "", false
	}
	body, result := serverVaultGet(ctx, person, home, "/api/vault/me/secret/"+url.PathEscape(short)+"?own=1")
	var got struct {
		Value string `json:"value"`
	}
	ok := result == "ok" && json.Unmarshal(body, &got) == nil && got.Value != ""
	log.Printf("[VAULT_PLACE] event=key_viewed user=%s conn=%s secret=%s ok=%t", person, serverVaultConnShort(home.ID), short, ok)
	return got.Value, ok
}

// removeAppOnServer removes one of the person's own apps from all their computers (its srv_ name on this Mac).
func (api *StreamingAPI) removeAppOnServer(ctx context.Context, person, name string) (string, error) {
	conn8, id, ok := parseServerVaultName(name)
	if !IsLocalMode() || !ok {
		return "", errors.New("Choose one of your apps from this project's Vault panel.")
	}
	conn, err := serverVaultConnection(person, conn8)
	if err != nil {
		return "", err
	}
	status, body, err := sendVaultMe(ctx, person, conn, http.MethodDelete, "/api/vault/me/connections/"+url.PathEscape(id), nil)
	log.Printf("[VAULT_PLACE] event=app_deleted user=%s conn=%s app=%s status=%d", person, serverVaultConnShort(conn.ID), id, status)
	if err != nil {
		return "", errors.New("Your company's server can't be reached right now; try again when this Mac is online.")
	}
	if status != http.StatusOK {
		var out struct{ Error string }
		_ = json.Unmarshal(body, &out)
		return "", errors.New(firstNonEmptyTrimmed(out.Error, "The app couldn't be removed; try again."))
	}
	forgetMyComputersVault(person)
	publishCrewPanelForPerson(person)
	return "Removed the app and its sign-in from all your computers.", nil
}
