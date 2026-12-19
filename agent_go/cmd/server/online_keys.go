package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Moving a chat online carries what it used on the Mac (owner, 14 Dec, #8025): the Mac project's selected Vault keys,
// the person's GitHub login and their SSH keys go into the online project's Vault, and every online turn sets them up
// again in the agent's own home. The person selects what to carry on the review card. Values travel only through the
// Vault's set_secret over the signed-in Mac connection and are never logged, shown or returned: logs carry names.

const (
	onlineKeySSHPrefix     = "SSH_KEY_"
	onlineKeyKnownHosts    = "SSH_KNOWN_HOSTS"
	onlineKeyGitHub        = "GITHUB_TOKEN"
	onlineKeySSHFileLimit  = 64 * 1024
	onlineKeySSHMaxFiles   = 16
	onlineKeysHomeDir      = ".agentworks/keys"
	onlineKeysGitConfig    = ".agentworks/keys/gitconfig"
	onlineKeysGitHubToken  = ".agentworks/keys/github-token"
	onlineKeysKnownHosts   = ".agentworks/keys/known_hosts"
	onlineKeysGitIncludeOK = "# agentworks keys"
)

var onlineKeyNameUnsafe = regexp.MustCompile(`[^A-Z0-9_]+`)

type onlineKeyItem struct {
	kind  string // secret, github or ssh
	name  string
	value string
}

// continueOnlineCarry is what the card says moves with the chat: counts only.
type continueOnlineCarry struct {
	GitHub bool   `json:"github"`
	SSH    int    `json:"ssh_keys"`
	Keys   int    `json:"keys"`
	Apps   int    `json:"apps"`
	Line   string `json:"line"`
}

// onlineAppItem is one app (MCP tools) the Mac chat used: the request that adds it to the online project's vault. A
// key app carries its key in memory for that one call; a sign-in app carries no token (#8053).
type onlineAppItem struct {
	name          string
	in            vaultMoveRequest
	homeConnector string // existing personal server app, not another copy
	vaultID       string // the app's connection in the Mac's Vault
}

// continueOnlineMoveSignIn moves one of the person's own signed-in Mac apps to their Vault on the server the chat moves
// to (the "All my computers" move, #7107), refusing when that server isn't their Vault's home. Replaced in tests.
var continueOnlineMoveSignIn = func(api *StreamingAPI, ctx context.Context, person, appID, serverID string) (vaultPlaceOutcome, error) {
	return api.setVaultItemPlace(ctx, person, "mcp", appID, "all", serverID, false)
}

// sshKeySecretName is the Vault name for an SSH key file: id_ed25519 -> SSH_KEY_ID_ED25519.
func sshKeySecretName(file string) string {
	name := onlineKeyNameUnsafe.ReplaceAllString(strings.ToUpper(strings.TrimSpace(file)), "_")
	name = strings.Trim(name, "_")
	if name == "" {
		return ""
	}
	return onlineKeySSHPrefix + name
}

// sshKeyFileName is the file an SSH_KEY_ secret is restored to: SSH_KEY_ID_ED25519 -> id_ed25519.
func sshKeyFileName(secret string) string {
	return strings.ToLower(strings.TrimPrefix(secret, onlineKeySSHPrefix))
}

// macSSHKeys reads the person's private SSH keys (files whose text is a private key) and known_hosts from ~/.ssh on
// this Mac. ~/.ssh/config stays: its Host lines name Mac paths. Values stay in memory for the Vault call only.
func macSSHKeys(home string) []onlineKeyItem {
	dir := filepath.Join(home, ".ssh")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := []onlineKeyItem{}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || strings.HasSuffix(entry.Name(), ".pub") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() == 0 || info.Size() > onlineKeySSHFileLimit {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		text := string(data)
		switch {
		case entry.Name() == "known_hosts":
			out = append(out, onlineKeyItem{kind: "ssh", name: onlineKeyKnownHosts, value: text})
		case strings.Contains(text, "-----BEGIN") && strings.Contains(text, "PRIVATE KEY-----"):
			if name := sshKeySecretName(entry.Name()); name != "" && len(out) < onlineKeySSHMaxFiles {
				out = append(out, onlineKeyItem{kind: "ssh", name: name, value: text})
			}
		}
	}
	return out
}

// continueOnlineKeyItems is everything the Mac chat used that moves: the project's selected Vault keys, the GitHub
// login and the SSH keys. A name is sent once; the GitHub login wins over a Vault key of the same name.
func (api *StreamingAPI) continueOnlineKeyItems(ctx context.Context, userID string, plan *continueOnlinePlan) []onlineKeyItem {
	inv, invErr := api.projectVaultInventory(ctx, userID, plan.macRoot)
	return api.continueOnlineKeyItemsFromInventory(ctx, userID, plan, inv, invErr)
}

func (api *StreamingAPI) continueOnlineKeyItemsFromInventory(ctx context.Context, userID string, plan *continueOnlinePlan, inv projectVaultInventory, invErr error) []onlineKeyItem {
	items := []onlineKeyItem{}
	seen := map[string]bool{}
	add := func(item onlineKeyItem) {
		if item.name == "" || item.value == "" || seen[item.name] || !vaultSecretUserName.MatchString(item.name) {
			return
		}
		seen[item.name] = true
		items = append(items, item)
	}
	if token := api.macGitHubToken(ctx, userID, plan.macRoot); token != "" {
		add(onlineKeyItem{kind: "github", name: onlineKeyGitHub, value: token})
	}
	if invErr == nil {
		_, own, _ := ownVaultItems(ctx, userID)
		for _, name := range inv.Shared {
			if !own[name] {
				continue
			}
			if value, ok := managedGlobalValue(name); ok {
				add(onlineKeyItem{kind: "secret", name: vaultSecretShortName(name), value: value})
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && !plan.Machine {
		for _, item := range macSSHKeys(home) {
			add(item)
		}
	}
	return items
}

// macGitHubToken is the GitHub login this Mac project uses: its GitHub connection, a GITHUB_TOKEN Vault key, or the
// gh CLI login of the Mac's own person.
func (api *StreamingAPI) macGitHubToken(ctx context.Context, userID, root string) string {
	if rec, err := projectGitHubConnection(ctx, userID, root); err != nil {
		return ""
	} else if rec != nil {
		return githubTokenValue(rec)
	}
	_, own, _ := ownVaultItems(ctx, userID)
	for name := range own {
		if vaultSecretShortName(name) == onlineKeyGitHub {
			if value, ok := managedGlobalValue(name); ok && value != "" {
				return value
			}
		}
	}
	if githubCLIAvailable(userID) {
		if accounts, err := githubReadCLIAccounts(ctx); err == nil && len(accounts) == 1 {
			if token, err := githubReadCLIToken(ctx, accounts[0]); err == nil {
				return token
			}
		} else if err == nil {
			// Several logins: the one that reads this project's Knowledge Bases is the one its agent needs online.
			for _, repo := range effectiveBrainRepoSlugs(movingBrainRepos(effectiveBrainRepos(ctx, userID, root))) {
				if token, acc := resolveBrainRepoAuthWithCandidates(ctx, userID, repo, cachedLocalGHCLITokens(ctx), false); acc.Pull && token != "" {
					return token
				}
			}
		}
	}
	return ""
}

// continueOnlineAppItems is every Vault app the Mac project uses (its selected apps on this Mac), ready to add to the
// online project. Apps that run as commands on the Mac are not Vault apps and stay; a custom sign-in app stays too.
// Keys are read only when withKeys (the move itself); the card only counts.
func (api *StreamingAPI) continueOnlineAppItems(ctx context.Context, userID string, plan *continueOnlinePlan, withKeys bool) []onlineAppItem {
	inv, err := api.projectVaultInventory(ctx, userID, plan.macRoot)
	return api.continueOnlineAppItemsFromInventory(ctx, userID, plan, withKeys, inv, err)
}

func (api *StreamingAPI) continueOnlineAppItemsFromInventory(ctx context.Context, userID string, plan *continueOnlinePlan, withKeys bool, inv projectVaultInventory, invErr error) []onlineAppItem {
	if invErr != nil {
		return nil
	}
	out, seen := []onlineAppItem{}, map[string]bool{}
	own, _, _ := ownVaultItems(ctx, userID)
	for _, group := range inv.Vaults {
		for _, item := range group.Items {
			if item.Kind != "mcp" || !item.Selected || seen[item.ID] || (withKeys && !plan.wants("app", item.ID)) {
				continue
			}
			seen[item.ID] = true
			if item.Status != "connected" {
				log.Printf("[ONLINE_KEYS] event=carried project=%s actor=%s kind=mcp name=%q outcome=skipped reason=source_disconnected", plan.ProjectID, userID, firstNonEmptyTrimmed(item.Name, item.Provider, item.ID))
				continue
			}
			if item.Everywhere && item.Location == "server" {
				if _, id, ok := parseServerVaultName(item.ID); ok {
					out = append(out, onlineAppItem{name: firstNonEmptyTrimmed(item.Name, item.Provider), vaultID: item.ID, homeConnector: id})
				}
				continue
			}
			if !own[item.ID] || !vaultConnectionID.MatchString(item.ID) {
				continue
			}
			conn, err := vaultSavedConnection(ctx, item.ID)
			if err != nil || strings.TrimSpace(conn.UpstreamURL) == "" {
				continue
			}
			name := firstNonEmptyTrimmed(conn.Label, conn.Provider, item.Name)
			in := vaultMoveRequest{Label: conn.Label, UpstreamURL: conn.UpstreamURL, CrewID: plan.ProjectID}
			switch {
			case conn.OAuthServer != "" && isCustomVaultOAuthServer(conn.OAuthServer):
				log.Printf("[ONLINE_KEYS] event=carried project=%s maker=%s kind=mcp name=%q outcome=skipped reason=custom_sign_in", plan.ProjectID, logUsernameForUserID(userID), name)
				continue
			case conn.OAuthServer != "":
				in.OAuthServer = conn.OAuthServer
			case withKeys:
				if _, ok := vaultMoveKey(ctx, userID, item.ID, conn, &in); !ok {
					log.Printf("[ONLINE_KEYS] event=carried project=%s maker=%s kind=mcp name=%q outcome=skipped reason=key_unreadable", plan.ProjectID, logUsernameForUserID(userID), name)
					continue
				}
			}
			out = append(out, onlineAppItem{name: name, in: in, vaultID: item.ID})
		}
	}
	return out
}

// continueOnlineCarryApps adds each app to the online project's vault through the server's import (signed-in Mac
// connection). An app already there counts as moved only when verified active at the destination. It returns how many
// moved, the names (with actionable reasons) that did not, and the names that still need one sign-in online.
//
// A sign-in app (Slack as me, Notion, ...) moves with its sign-in (owner, 15 Dec: "people log in on their Mac and it
// should automatically work online"): it goes to the person's own Vault on that server, which their own chats in every
// project there use, and the Mac keeps using it through the server. The move proves the sign-in renews there first; when
// it can't (another server is their Vault's home, no refresh token, the provider refuses), the app is added to the
// online project for one sign-in there, as before.
func (api *StreamingAPI) continueOnlineCarryApps(ctx context.Context, userID string, plan *continueOnlinePlan, apps []onlineAppItem) (int, []string, []string) {
	return api.continueOnlineCarryAppsChecked(ctx, userID, plan, apps, &continueConnectionCheck{ctx: ctx, userID: userID, plan: plan})
}

func (api *StreamingAPI) continueOnlineCarryAppsChecked(ctx context.Context, userID string, plan *continueOnlinePlan, apps []onlineAppItem, check *continueConnectionCheck) (int, []string, []string) {
	if check == nil {
		check = &continueConnectionCheck{ctx: ctx, userID: userID, plan: plan}
	}
	saved, failed, signIn := 0, []string{}, []string{}
	for _, app := range apps {
		if app.homeConnector != "" {
			home, hasHome := check.homeVault()
			verified, reason, detail := false, "", ""
			switch {
			case !hasHome || home.User.ID == "" || serverVaultName(home.ID, app.homeConnector) != app.vaultID:
				reason = "home_vault_mismatch"
				detail = "lives in a different Vault server; connect it in the destination Vault"
			case plan.Machine:
				if err := plan.installErr(ctx, userID, transferInstall{Home: home.Server, Person: home.User.ID, Connector: app.homeConnector}); err != nil {
					reason, detail = boundedTransferAppReason(0, err.Error())
				} else {
					verified = true
				}
			case home.ID != plan.conn.ID:
				reason = "different_server"
				detail = "lives in a different Vault server; connect it in the destination Vault"
			case home.User.ID != plan.conn.User.ID:
				reason = "different_account"
				detail = "destination server is signed in as a different account"
			default:
				tools, err := check.liveServerTools()
				switch {
				case err != nil:
					reason = "server_vault_unreachable"
					detail = "could not verify your Vault on the destination server; check connection"
				case slices.ContainsFunc(tools, func(r vaultRuntimeServer) bool { return r.ID == app.homeConnector && r.Own }):
					verified = true
				default:
					reason = "connector_revoked_or_disconnected"
					detail = "disconnected or revoked in your Vault; reconnect in Vault"
				}
			}
			if verified {
				saved++
			} else {
				failed = append(failed, fmt.Sprintf("%s (%s)", app.name, detail))
			}
			log.Printf("[AGENT_DESTINATION] event=personal_app project=%s verified=%t reason=%s", plan.ProjectID, verified, reason)
			continue
		}
		if plan.Machine {
			ok, detail := api.machineAppErr(ctx, userID, plan, app)
			if ok {
				saved++
			} else {
				failed = append(failed, fmt.Sprintf("%s (%s)", app.name, detail))
			}
			log.Printf("[AGENT_DESTINATION] event=machine_app project=%s connected=%t", plan.ProjectID, ok)
			continue
		}
		app.in.CrewID = plan.ProjectID
		outcome, reason := "ok", ""
		if app.in.OAuthServer != "" && app.vaultID != "" {
			moved, err := continueOnlineMoveSignIn(api, ctx, userID, app.vaultID, plan.conn.ID)
			if err == nil && moved.Moved {
				saved++
				log.Printf("[ONLINE_KEYS] event=carried project=%s maker=%s kind=mcp name=%q outcome=ok reason=sign_in_moved_to_your_vault", plan.ProjectID, logUsernameForUserID(userID), app.name)
				continue
			}
			// setVaultItemPlace logs its own reason; this line says the move fell back.
			log.Printf("[ONLINE_KEYS] event=sign_in_not_moved project=%s maker=%s name=%q needs_replace=%t fallback=project_sign_in", plan.ProjectID, logUsernameForUserID(userID), app.name, moved.NeedsReplace)
		}
		status, answer := postOnlineAppImport(ctx, userID, plan.conn, app.in)
		switch {
		case status == http.StatusOK && answer.NeedsSignIn:
			reason = "needs_sign_in"
			saved++
			signIn = append(signIn, app.name)
		case status == http.StatusOK:
			if strings.TrimSpace(answer.ID) == "" {
				outcome, reason = "failed", "missing_connection_id"
				failed = append(failed, app.name+" (destination did not confirm the app connection)")
			} else {
				saved++
			}
		case status == http.StatusConflict:
			dest := check.destResources()
			provider := strings.ToLower(strings.TrimSpace(firstNonEmptyTrimmed(app.in.OAuthServer, app.in.Provider)))
			switch {
			case dest != nil && dest.VaultKnown && provider != "" && slices.Contains(dest.Providers, provider):
				reason = "existing_verified"
				saved++
			case app.in.OAuthServer != "" && dest != nil && dest.VaultKnown:
				outcome, reason = "needs_sign_in", "existing_needs_sign_in"
				saved++
				signIn = append(signIn, app.name)
			case app.in.OAuthServer != "":
				outcome, reason = "failed", "existing_unverified"
				failed = append(failed, app.name+" (already in destination Vault, but status could not be verified; check or sign in there)")
			default:
				outcome, reason = "failed", "existing_unhealthy"
				failed = append(failed, app.name+" (already in destination Vault, but disconnected or needs attention; check in Vault)")
			}
		default:
			var detail string
			reason, detail = boundedTransferAppReason(status, answer.Error)
			outcome = "failed"
			failed = append(failed, fmt.Sprintf("%s (%s)", app.name, detail))
		}
		log.Printf("[ONLINE_KEYS] event=carried project=%s maker=%s kind=mcp name=%q outcome=%s reason=%q", plan.ProjectID, logUsernameForUserID(userID), app.name, outcome, reason)
	}
	return saved, failed, signIn
}

type onlineAppImportAnswer struct {
	ID          string `json:"id"`
	Error       string `json:"error"`
	NeedsSignIn bool   `json:"needs_sign_in"`
}

func postOnlineAppImport(ctx context.Context, owner string, c desktopConnection, in vaultMoveRequest) (int, onlineAppImportAnswer) {
	var answer onlineAppImportAnswer
	body, _ := json.Marshal(in)
	callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, strings.TrimRight(c.Server, "/")+"/api/vault/me/connections/import", bytes.NewReader(body))
	if err != nil {
		answer.Error = "connect to the server again"
		return http.StatusBadRequest, answer
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := crewTeamHTTPClient(callCtx).Do(req)
	if err != nil {
		answer.Error = "the server can't be reached"
		return http.StatusBadGateway, answer
	}
	defer resp.Body.Close()
	_ = saveRenewedDesktopToken(owner, c, resp.Header.Get("X-Renewed-Token"))
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&answer)
	return resp.StatusCode, answer
}

// carrySummary counts items for the card's plain line.
func carrySummary(items []onlineKeyItem, apps int) *continueOnlineCarry {
	out := &continueOnlineCarry{Apps: apps}
	for _, item := range items {
		switch {
		case item.kind == "github":
			out.GitHub = true
		case item.kind == "ssh" && item.name != onlineKeyKnownHosts:
			out.SSH++
		case item.kind == "secret":
			out.Keys++
		}
	}
	parts := []string{}
	if out.GitHub {
		parts = append(parts, "your GitHub login")
	}
	if out.SSH > 0 {
		parts = append(parts, continueOnlineCount(out.SSH, "SSH key"))
	}
	if out.Keys > 0 {
		parts = append(parts, continueOnlineCount(out.Keys, "key"))
	}
	if out.Apps > 0 {
		parts = append(parts, continueOnlineCount(out.Apps, "tool"))
	}
	if len(parts) == 0 {
		return nil
	}
	list := parts[0]
	if len(parts) > 1 {
		list = strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
	}
	out.Line = strings.ToUpper(list[:1]) + list[1:] + " move with this chat. Anyone working in it uses them."
	return out
}

// Both the optional GitHub action and the move use the public Vault action. Without
// crew_id the same action targets the personal vault, so never send an empty project.
func saveOnlineProjectKey(ctx context.Context, userID string, plan *continueOnlinePlan, name, value string) error {
	if strings.TrimSpace(plan.ProjectID) == "" {
		return fmt.Errorf("choose an online project before moving keys")
	}
	_, err := callServerTool(ctx, userID, plan.conn, "vault", map[string]any{
		"action": "mine_set_secret", "crew_id": plan.ProjectID, "name": name, "value": value, "replace": false,
	})
	return err
}

// continueOnlineCarryKeys keeps existing destination keys and never overwrites a conflicting login. It
// returns how many were saved and the names (with actionable reasons, never values) that were not.
func (api *StreamingAPI) continueOnlineCarryKeys(ctx context.Context, userID string, plan *continueOnlinePlan, items []onlineKeyItem) (int, []string) {
	return api.continueOnlineCarryKeysChecked(ctx, userID, plan, items, &continueConnectionCheck{ctx: ctx, userID: userID, plan: plan})
}

func (api *StreamingAPI) continueOnlineCarryKeysChecked(ctx context.Context, userID string, plan *continueOnlinePlan, items []onlineKeyItem, check *continueConnectionCheck) (int, []string) {
	if check == nil {
		check = &continueConnectionCheck{ctx: ctx, userID: userID, plan: plan}
	}
	saved, failed := 0, []string{}
	var available *destinationResources
	if !plan.Machine && len(items) > 0 {
		available = check.destResources()
	}
	for _, item := range items {
		if available != nil && available.VaultKnown && slices.Contains(available.Keys, item.name) {
			log.Printf("[AGENT_DESTINATION] event=key_kept project=%s name=%s reason=existing", plan.ProjectID, item.name)
			saved++
			continue
		}
		var err error
		if plan.Machine {
			err = plan.installErr(ctx, userID, transferInstall{Key: item.name, Value: item.value})
		} else {
			err = saveOnlineProjectKey(ctx, userID, plan, item.name, item.value)
		}
		outcome, reason := "ok", ""
		if err != nil {
			var detail string
			reason, detail = boundedTransferKeyReason(err)
			outcome = "failed"
			failed = append(failed, fmt.Sprintf("%s (%s)", item.name, detail))
		} else {
			saved++
		}
		log.Printf("[ONLINE_KEYS] event=carried project=%s maker=%s kind=%s name=%s outcome=%s reason=%q", plan.ProjectID, logUsernameForUserID(userID), item.kind, item.name, outcome, reason)
	}
	return saved, failed
}

// restoreOnlineKeys sets up an online project's carried keys in a turn's private home, every turn: SSH keys and
// known_hosts under ~/.agentworks/keys, and a git config that git reads from $HOME (ssh itself reads the account's
// home, so git uses the keys through core.sshCommand). GitHub works for git over https through a credential helper
// that reads the token file, and for gh through its hosts file. Files are group-readable for the person's slot, as
// the secret-read file is; ssh accepts a key it does not own.
func restoreOnlineKeys(project, person, home, workDir string, secrets []resolvedSecret) {
	if strings.TrimSpace(home) == "" {
		return
	}
	keys := map[string]string{}
	for _, secret := range secrets {
		if onlineCarriedName(secret.Name) {
			keys[secret.Name] = secret.Value
		}
	}
	if len(keys) == 0 {
		return
	}
	dir := filepath.Join(home, onlineKeysHomeDir)
	if err := os.MkdirAll(dir, 0o2770); err != nil {
		logOnChange("online_keys_restore|"+project+"|"+person, "[ONLINE_KEYS] event=restored project=%s maker=%s outcome=failed reason=mkdir", project, logUsernameForUserID(person))
		return
	}
	mode := onlineKeyFileMode(home)
	write := func(rel, value string, perm os.FileMode) bool {
		path := filepath.Join(home, rel)
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(value), perm); err != nil || os.Chmod(tmp, perm) != nil || os.Rename(tmp, path) != nil {
			_ = os.Remove(tmp)
			return false
		}
		return true
	}
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	sort.Strings(names)
	idents, failed, git := []string{}, 0, []string{onlineKeysGitIncludeOK}
	for _, name := range names {
		value := keys[name]
		switch {
		case strings.HasPrefix(name, onlineKeySSHPrefix):
			rel := filepath.Join(onlineKeysHomeDir, sshKeyFileName(name))
			if !strings.HasSuffix(value, "\n") {
				value += "\n"
			}
			if write(rel, value, mode) {
				idents = append(idents, filepath.Join(home, rel))
			} else {
				failed++
			}
		case name == onlineKeyKnownHosts:
			if !write(onlineKeysKnownHosts, value, 0o660) {
				failed++
			}
		case name == onlineKeyGitHub:
			if write(onlineKeysGitHubToken, strings.TrimSpace(value)+"\n", mode) {
				tokenFile := filepath.Join(home, onlineKeysGitHubToken)
				git = append(git, "[credential \"https://github.com\"]", fmt.Sprintf("\thelper = \"!f() { echo username=x-access-token; printf 'password='; cat '%s'; }; f\"", tokenFile))
				ghDir := filepath.Join(home, ".config", "gh")
				if _, err := os.Stat(filepath.Join(ghDir, "hosts.yml")); os.IsNotExist(err) && os.MkdirAll(ghDir, 0o2770) == nil {
					_ = write(filepath.Join(".config", "gh", "hosts.yml"), "github.com:\n    oauth_token: "+strings.TrimSpace(value)+"\n    git_protocol: https\n", mode)
				}
			} else {
				failed++
			}
		}
	}
	if len(idents) > 0 {
		command := "ssh -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=" + filepath.Join(home, onlineKeysKnownHosts)
		for _, ident := range idents {
			command += " -i " + ident
		}
		git = append(git, "[core]", "\tsshCommand = "+command)
	}
	files, filesFailed := restoreCarriedFiles(home, workDir, secrets, write, mode)
	failed += filesFailed
	include := false
	if len(git) > 1 && write(onlineKeysGitConfig, strings.Join(git, "\n")+"\n", 0o640) {
		include = ensureGitInclude(filepath.Join(home, ".gitconfig"), filepath.Join(home, onlineKeysGitConfig))
	}
	logOnChange("online_keys_restore|"+project+"|"+person, "[ONLINE_KEYS] event=restored project=%s maker=%s kind=ssh count=%d github=%t files=%d git_include=%t failed=%d outcome=ok",
		project, logUsernameForUserID(person), len(idents), keys[onlineKeyGitHub] != "", files, include, failed)
}

// onlineKeyFileMode is 0600 when this process is the home's owner (a single-account server) and 0640 when the home
// belongs to the person's slot group, so the slot can read it and nobody else can.
func onlineKeyFileMode(home string) os.FileMode {
	if info, err := os.Stat(home); err == nil && info.Mode()&os.ModeSetgid != 0 {
		return 0o640
	}
	return 0o600
}

// ensureGitInclude makes ~/.gitconfig include the keys' git config once. A .gitconfig this process cannot change is
// left alone (the agent can still use the keys file by path).
func ensureGitInclude(gitconfig, include string) bool {
	line := "[include]\n\tpath = " + include + "\n"
	data, err := os.ReadFile(gitconfig)
	switch {
	case os.IsNotExist(err):
		return os.WriteFile(gitconfig, []byte(line), 0o660) == nil
	case err != nil:
		return false
	case strings.Contains(string(data), include):
		return true
	}
	f, err := os.OpenFile(gitconfig, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.WriteString("\n" + line)
	return err == nil
}

// restoreOnlineTurnKeys is the turn-start hook: on the server, for an online project's chat, it reads the project's
// Vault keys and restores the carried ones in the turn's private home.
func (api *StreamingAPI) restoreOnlineTurnKeys(ctx context.Context, person, workspace, home, workDir string) {
	if IsLocalMode() {
		return
	}
	project := serverCrewForPath(workspace)
	if project == "" {
		return
	}
	wanted := false
	for _, name := range api.crewVaultSecretNames(ctx, project) {
		if onlineCarriedName(vaultSecretShortName(name)) {
			wanted = true
			break
		}
	}
	if !wanted {
		return
	}
	secrets, err := api.projectRunSecrets(ctx, person, workspace, nil)
	if err != nil {
		logOnChange("online_keys_read|"+project+"|"+person, "[ONLINE_KEYS] event=restored project=%s maker=%s outcome=failed reason=vault_read", project, logUsernameForUserID(person))
		return
	}
	restoreOnlineKeys(project, person, home, workDir, secrets)
}

// onlineCarriedName is a Vault name a move from the Mac wrote and every turn puts back.
func onlineCarriedName(name string) bool {
	return name == onlineKeyGitHub || name == onlineKeyKnownHosts || strings.HasPrefix(name, onlineKeySSHPrefix) || strings.HasPrefix(name, onlineCarriedFilePrefix)
}
