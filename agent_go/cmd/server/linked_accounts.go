package server

import (
	"context"
	"encoding/json"
	"errors"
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
)

// Linked accounts (#7107): one person who signs in with two accounts links them once, and each account then uses the
// other's keys, apps and skills that are on "All my computers". One account asks and the person confirms in the other,
// in Settings › Profile; there is no chat action for it. Nothing else is shared: chats stay separate, a Team still
// shows two people, and nothing in the Vault changes hands, so unlinking takes effect at once.

type accountLink struct {
	Asker    string `json:"asker"`
	Other    string `json:"other"`
	AskedAt  int64  `json:"asked_at"`
	LinkedAt int64  `json:"linked_at,omitempty"` // 0 until the other account confirms
}

func (l accountLink) with(person string) (string, bool) {
	switch person {
	case l.Asker:
		return l.Other, true
	case l.Other:
		return l.Asker, true
	}
	return "", false
}

var accountLinksMu sync.Mutex

func accountLinksPath() (string, error) {
	base, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "linked-accounts.json"), nil
}

func readAccountLinks() ([]accountLink, error) {
	path, err := accountLinksPath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var links []accountLink
	return links, json.Unmarshal(raw, &links)
}

// changeAccountLinks saves what change makes of the links.
func changeAccountLinks(change func([]accountLink) ([]accountLink, error)) error {
	accountLinksMu.Lock()
	defer accountLinksMu.Unlock()
	links, err := readAccountLinks()
	if err == nil {
		links, err = change(links)
	}
	if err != nil {
		return err
	}
	path, err := accountLinksPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsutil.WriteJSONAtomic(path, links, 0o600)
}

// linkedAccounts are the person's other accounts here that both sides linked and that can still sign in.
func linkedAccounts(person string) []string {
	links, err := readAccountLinks()
	if err != nil {
		log.Printf("[ACCOUNT_LINK] event=unreadable user=%s err=%v", person, err)
		return nil
	}
	var out []string
	for _, l := range links {
		if other, mine := l.with(person); mine && l.LinkedAt != 0 && activeMCPPerson(other) && personVaultActive(other) {
			out = append(out, other)
		}
	}
	return out
}

// ownAccounts are the person and their linked accounts, the person first.
func ownAccounts(person string) []string {
	return append([]string{person}, linkedAccounts(person)...)
}

// ownKeyHolder is which of the person's accounts holds the key with this short name; the person when none does.
func ownKeyHolder(ctx context.Context, person, name string) string {
	accounts := ownAccounts(person)
	if len(accounts) == 1 {
		return person
	}
	for _, account := range accounts {
		_, keys, err := ownVaultItems(ctx, account)
		if err != nil {
			continue
		}
		for full := range keys {
			if vaultSecretShortName(full) == name {
				return account
			}
		}
	}
	return person
}

// linkedSecret is a key of one of the person's linked accounts, by its short name.
func linkedSecret(ctx context.Context, person, short string) *globalSecretEntry {
	for _, account := range linkedAccounts(person) {
		rows, err := permittedGlobalSecrets(ctx, account)
		if err != nil {
			continue
		}
		_, own, err := ownVaultItems(ctx, account)
		if err != nil {
			continue
		}
		for i := range rows {
			if own[rows[i].Name] && vaultSecretShortName(rows[i].Name) == short {
				log.Printf("[ACCOUNT_LINK] event=key_used user=%s from=%s secret=%s", person, account, short)
				return &rows[i]
			}
		}
	}
	return nil
}

// linkedApps are the apps of the person's linked accounts by the account they belong to.
func linkedApps(ctx context.Context, person string) map[string][]vaultRuntimeServer {
	out := map[string][]vaultRuntimeServer{}
	for _, account := range linkedAccounts(person) {
		rows, err := vaultServersFor(ctx, account)
		if err != nil {
			continue
		}
		own, _, err := ownVaultItems(ctx, account)
		if err != nil {
			continue
		}
		for _, row := range rows {
			if own[row.ID] {
				row.Own = true
				out[account] = append(out[account], row)
			}
		}
	}
	return out
}

// linkedAppHolder is the linked account whose own app id is; "" when none's is.
func linkedAppHolder(ctx context.Context, person, id string) string {
	for account, rows := range linkedApps(ctx, person) {
		if slices.ContainsFunc(rows, func(row vaultRuntimeServer) bool { return row.ID == id }) {
			return account
		}
	}
	return ""
}

// --- Settings › Profile ------------------------------------------------------------------------------------------

type accountLinkView struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	// State: linked, waiting (the other account has yet to confirm) or asked (this account is the one to confirm).
	State string `json:"state"`
}

func accountLinkViews(person string) ([]accountLinkView, error) {
	links, err := readAccountLinks()
	if err != nil {
		return nil, err
	}
	dir, err := loadUserDirectory()
	if err != nil {
		return nil, err
	}
	out := []accountLinkView{}
	for _, l := range links {
		other, mine := l.with(person)
		if !mine {
			continue
		}
		view := accountLinkView{ID: other, Name: other, State: "linked"}
		for _, u := range dir.Users {
			if u.ID == other {
				view.Name, view.Email = firstNonEmptyTrimmed(u.Username, u.Email, other), u.Email
			}
		}
		switch {
		case l.LinkedAt != 0:
		case l.Asker == person:
			view.State = "waiting"
		default:
			view.State = "asked"
		}
		out = append(out, view)
	}
	return out, nil
}

var errNoSuchLink = errors.New("That account isn't waiting to be linked with yours. Ask again from the other account.")

// handleAccountLinks: GET lists the person's linked accounts; POST {"account": email or username} asks to link one.
func (api *StreamingAPI) handleAccountLinks(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		api.forwardAccountLinks(w, r)
		return
	}
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost {
		var in struct {
			Account string `json:"account"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in)
		if err := askAccountLink(person, strings.TrimSpace(in.Account)); err != nil {
			writeUsersError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	writeAccountLinks(w, person)
}

// handleAccountLink: POST confirms an ask from the other account; DELETE unlinks, declines or takes back an ask.
func (api *StreamingAPI) handleAccountLink(w http.ResponseWriter, r *http.Request) {
	if IsLocalMode() {
		api.forwardAccountLinks(w, r)
		return
	}
	person, ok := vaultMeCaller(w, r)
	if !ok {
		return
	}
	other, err := mux.Vars(r)["id"], error(nil)
	if r.Method == http.MethodDelete {
		err = removeAccountLink(person, other)
	} else {
		err = confirmAccountLink(person, other)
	}
	if err != nil {
		writeUsersError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAccountLinks(w, person)
}

func writeAccountLinks(w http.ResponseWriter, person string) {
	views, err := accountLinkViews(person)
	if err != nil {
		writeUsersError(w, http.StatusServiceUnavailable, "Your linked accounts can't be read right now; try again.")
		return
	}
	writeUsersJSON(w, http.StatusOK, map[string]any{"available": true, "links": views})
}

func askAccountLink(person, account string) error {
	refuse := func(reason, line string) error {
		log.Printf("[ACCOUNT_LINK] event=refused user=%s reason=%s", person, reason)
		return errors.New(line)
	}
	if account == "" {
		return refuse("no_account", "Type your other account's email.")
	}
	dir, err := loadUserDirectory()
	if err != nil {
		return refuse("directory_unavailable", "Accounts can't be read right now; try again.")
	}
	other := ""
	for _, u := range dir.Users {
		if !u.Disabled && (strings.EqualFold(u.Email, account) || strings.EqualFold(u.Username, account) || u.ID == account) {
			other = u.ID
		}
	}
	switch {
	case other == "":
		return refuse("unknown_account", "Nobody on this server has that email. Use the email your other account signs in with.")
	case other == person:
		return refuse("same_account", "That is the account you are signed in with. Type the other one's email.")
	case !personVaultActive(person) || !personVaultActive(other):
		return refuse("no_own_vault", "Both accounts must be able to keep their own keys and apps.")
	}
	return changeAccountLinks(func(links []accountLink) ([]accountLink, error) {
		for _, l := range links {
			if o, mine := l.with(person); mine && o == other {
				return links, nil // linked or asked already; the person sees which
			}
		}
		log.Printf("[ACCOUNT_LINK] event=asked user=%s other=%s", person, other)
		return append(links, accountLink{Asker: person, Other: other, AskedAt: time.Now().Unix()}), nil
	})
}

func confirmAccountLink(person, other string) error {
	err := changeAccountLinks(func(links []accountLink) ([]accountLink, error) {
		for i, l := range links {
			// Only the account that was asked can confirm.
			if l.Other == person && l.Asker == other && l.LinkedAt == 0 {
				links[i].LinkedAt = time.Now().Unix()
				return links, nil
			}
		}
		return nil, errNoSuchLink
	})
	if err != nil {
		log.Printf("[ACCOUNT_LINK] event=refused user=%s other=%s reason=not_asked", person, other)
		return err
	}
	// Both accounts' computers now look for their things on this server.
	markVaultHome(person)
	markVaultHome(other)
	log.Printf("[ACCOUNT_LINK] event=linked user=%s other=%s", person, other)
	return nil
}

func removeAccountLink(person, other string) error {
	return changeAccountLinks(func(links []accountLink) ([]accountLink, error) {
		log.Printf("[ACCOUNT_LINK] event=removed user=%s other=%s", person, other)
		return slices.DeleteFunc(links, func(l accountLink) bool {
			o, mine := l.with(person)
			return mine && o == other
		}), nil
	})
}

// forwardAccountLinks is the Mac app's Settings › Profile: accounts are linked on the person's home server.
func (api *StreamingAPI) forwardAccountLinks(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" || claims.AccessToken != nil {
		writeUsersError(w, http.StatusForbidden, "Sign in to link your accounts.")
		return
	}
	home, ok := homeVaultServer(r.Context(), claims.UserID)
	if !ok {
		writeUsersJSON(w, http.StatusOK, map[string]any{"available": false})
		return
	}
	route := "/api/account/links"
	if id := mux.Vars(r)["id"]; id != "" {
		route += "/" + url.PathEscape(id)
	}
	var payload any
	if r.Method == http.MethodPost {
		in := map[string]string{}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in)
		payload = in
	}
	status, body, err := sendVaultMe(r.Context(), claims.UserID, home, r.Method, route, payload)
	server := firstNonEmptyTrimmed(home.Name, "your company's server")
	var out struct {
		Error string            `json:"error"`
		Links []accountLinkView `json:"links"`
	}
	readable := err == nil && json.Unmarshal(body, &out) == nil
	switch {
	case readable && status == http.StatusOK:
		if r.Method != http.MethodGet {
			forgetMyComputersVault(claims.UserID)
			forgetMySkills(claims.UserID)
		}
		writeUsersJSON(w, http.StatusOK, map[string]any{"available": true, "server": server, "links": out.Links})
	case r.Method == http.MethodGet:
		logOnChange("account_links|"+claims.UserID, "[ACCOUNT_LINK] event=unavailable user=%s conn=%s status=%d", claims.UserID, serverVaultConnShort(home.ID), status)
		writeUsersJSON(w, http.StatusOK, map[string]any{"available": false})
	case readable && out.Error != "":
		writeUsersError(w, http.StatusBadRequest, out.Error)
	default:
		writeUsersError(w, http.StatusBadGateway, server+" can't be reached right now; try again when this computer is online.")
	}
}
