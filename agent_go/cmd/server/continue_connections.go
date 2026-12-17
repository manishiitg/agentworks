package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

// Testable boundaries for transfer-time live inventory checks; defaults call the real live endpoints.
var (
	continueCheckFetchServerTools = fetchServerVaultTools
	continueCheckFetchServerOwn   = fetchMacOwnVault
	continueCheckDestResources    = remoteDestinationResources
	continueCheckHomeVault        = homeVaultServer
	continueCheckGoogleAccount    = continueOnlineGoogleAccount
)

// continueConnectionCheck caches the single source inventory read and lazy live destination reads
// for one transfer run, avoiding duplicate or background calls while verifying actual inventory.
type continueConnectionCheck struct {
	ctx    context.Context
	userID string
	plan   *continueOnlinePlan

	srcInv    projectVaultInventory
	srcInvErr error

	destLoaded bool
	dest       *destinationResources

	serverToolsLoaded bool
	serverTools       []vaultRuntimeServer
	serverToolsErr    error

	serverOwnLoaded bool
	serverOwn       macOwnVault
	serverOwnOK     bool

	homeLoaded bool
	homeConn   desktopConnection
	homeOK     bool
}

func (api *StreamingAPI) newContinueConnectionCheck(ctx context.Context, userID string, plan *continueOnlinePlan) *continueConnectionCheck {
	c := &continueConnectionCheck{
		ctx:    ctx,
		userID: userID,
		plan:   plan,
	}
	if plan != nil && strings.TrimSpace(plan.macRoot) != "" {
		c.srcInv, c.srcInvErr = api.projectVaultInventory(ctx, userID, plan.macRoot)
	}
	return c
}

func (c *continueConnectionCheck) destResources() *destinationResources {
	if c == nil || c.plan == nil || strings.TrimSpace(c.plan.ProjectID) == "" {
		return nil
	}
	if !c.destLoaded {
		c.destLoaded = true
		c.dest = continueCheckDestResources(c.ctx, c.userID, c.plan.conn, c.plan.ProjectID)
	}
	return c.dest
}

func (c *continueConnectionCheck) refreshDestResources() *destinationResources {
	if c == nil {
		return nil
	}
	c.destLoaded = false
	return c.destResources()
}

func (c *continueConnectionCheck) liveServerTools() ([]vaultRuntimeServer, error) {
	if c == nil || c.plan == nil || c.plan.Machine || c.plan.conn.Server == "" {
		return nil, errors.New("server_unavailable")
	}
	if !c.serverToolsLoaded {
		c.serverToolsLoaded = true
		c.serverTools, c.serverToolsErr = continueCheckFetchServerTools(c.ctx, c.userID, c.plan.conn)
	}
	return c.serverTools, c.serverToolsErr
}

func (c *continueConnectionCheck) liveServerOwnKeys() (macOwnVault, bool) {
	if c == nil || c.plan == nil || c.plan.Machine || c.plan.conn.Server == "" {
		return macOwnVault{}, false
	}
	if !c.serverOwnLoaded {
		c.serverOwnLoaded = true
		entry := continueCheckFetchServerOwn(c.ctx, c.userID, c.plan.conn)
		c.serverOwn, c.serverOwnOK = entry.own, entry.ok
	}
	return c.serverOwn, c.serverOwnOK
}

func (c *continueConnectionCheck) homeVault() (desktopConnection, bool) {
	if c == nil {
		return desktopConnection{}, false
	}
	if !c.homeLoaded {
		c.homeLoaded = true
		c.homeConn, c.homeOK = continueCheckHomeVault(c.ctx, c.userID)
	}
	return c.homeConn, c.homeOK
}

func (c *continueConnectionCheck) srcInventoryUnavailable() bool {
	if c == nil {
		return false
	}
	if c.srcInvErr != nil {
		return true
	}
	if !c.srcInv.Incomplete {
		return false
	}
	if vaultConfigured() {
		return true
	}
	if len(c.srcInv.Shared) > 0 || len(c.srcInv.Servers) > 0 {
		return true
	}
	if c.plan != nil {
		for _, row := range c.plan.Review {
			if row.Selected && (row.kind == "key" || row.kind == "home_key" || row.kind == "app") {
				return true
			}
		}
	}
	// When Vault is unconfigured on this Mac and the project uses no Vault items,
	// projectVaultInventory still adds the single "Vaults could not be loaded" notice;
	// any other incomplete notice (Google, Slack, computer, or test-injected incomplete) fails closed.
	if len(c.srcInv.Notices) == 1 && strings.HasPrefix(c.srcInv.Notices[0], "Vaults could not be loaded") {
		return false
	}
	return true
}

func (c *continueConnectionCheck) googleInventoryUnavailable() bool {
	if c == nil {
		return false
	}
	if c.srcInvErr != nil {
		return true
	}
	if !c.srcInv.Incomplete {
		return false
	}
	for _, n := range c.srcInv.Notices {
		if strings.Contains(strings.ToLower(n), "google") {
			return true
		}
	}
	return len(c.srcInv.Notices) == 0
}

func findVaultItem(inv projectVaultInventory, kind, id string) (projectVaultItem, bool) {
	for _, g := range inv.Vaults {
		for _, item := range g.Items {
			if item.Kind == kind && item.ID == id {
				return item, true
			}
		}
	}
	return projectVaultItem{}, false
}

func findVaultSecretByShortName(inv projectVaultInventory, shortName string) (projectVaultItem, bool) {
	for _, g := range inv.Vaults {
		for _, item := range g.Items {
			if item.Kind == "shared_secret" && (item.Name == shortName || vaultSecretShortName(item.ID) == shortName) {
				return item, true
			}
		}
	}
	return projectVaultItem{}, false
}

// boundedTransferKeyReason maps a Vault key transfer error to a bounded, static reason code and
// actionable message; raw error text is never returned or logged.
func boundedTransferKeyReason(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "already exists") || strings.Contains(low, "conflict") || strings.Contains(low, "different value"):
		return "key_conflict", "already exists in destination Vault with a different value; check or replace it there"
	case strings.Contains(low, "forbidden") || strings.Contains(low, "permission") || strings.Contains(low, "owner") || strings.Contains(low, "denied") || strings.Contains(low, "sign in") || strings.Contains(low, "401") || strings.Contains(low, "403"):
		return "permission_denied", "destination Vault permission denied; check your sign-in and project role"
	case strings.Contains(low, "unreachable") || strings.Contains(low, "timeout") || strings.Contains(low, "unavailable") || strings.Contains(low, "can't be reached") || strings.Contains(low, "502") || strings.Contains(low, "503") || strings.Contains(low, "504"):
		return "vault_unreachable", "destination Vault could not be reached"
	case strings.Contains(low, "not found") || strings.Contains(low, "missing"):
		return "key_missing", "key was not found in your Vault"
	case strings.Contains(low, "select") || strings.Contains(low, "attach"):
		return "select_failed", "could not attach the key to the destination project"
	case strings.Contains(low, "verify") || strings.Contains(low, "confirm"):
		return "unverified", "could not verify the key in the destination Vault"
	default:
		return "vault_save_failed", "could not save key in destination Vault; check in Vault"
	}
}

// boundedTransferAppReason maps a Vault/MCP app transfer failure to a bounded, static reason code
// and actionable message; raw provider or Vault error strings are never returned or logged.
func boundedTransferAppReason(status int, rawErr string) (string, string) {
	low := strings.ToLower(strings.TrimSpace(rawErr))
	switch {
	case strings.Contains(low, "same company vault") || strings.Contains(low, "home vault") || strings.Contains(low, "different server"):
		return "home_vault_mismatch", "sign in to the same company Vault server and account on the dev box"
	case strings.Contains(low, "disconnected") || strings.Contains(low, "revoked"):
		return "connector_disconnected", "disconnected or revoked in your Vault; reconnect in Vault"
	case strings.Contains(low, "custom sign-in") || strings.Contains(low, "custom oauth"):
		return "custom_sign_in", "custom sign-in app must be connected in the destination Vault"
	case status == http.StatusUnauthorized || status == http.StatusForbidden || strings.Contains(low, "forbidden") || strings.Contains(low, "permission") || strings.Contains(low, "owner") || strings.Contains(low, "denied"):
		return "permission_denied", "destination Vault permission denied; check your sign-in and project role"
	case status == http.StatusNotFound:
		return "unsupported_destination", "destination does not support moving this app; connect it in Vault"
	case status == http.StatusConflict || strings.Contains(low, "already exists") || strings.Contains(low, "conflict"):
		return "already_exists", "already exists in destination Vault; check or sign in there"
	case status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout || strings.Contains(low, "unreachable") || strings.Contains(low, "timeout") || strings.Contains(low, "unavailable") || strings.Contains(low, "can't be reached"):
		return "destination_unreachable", "destination Vault could not be reached"
	case strings.Contains(low, "select") || strings.Contains(low, "attach"):
		return "select_failed", "could not select this app for the destination project"
	case strings.Contains(low, "verify") || strings.Contains(low, "confirm"):
		return "unverified", "could not verify this app at the destination; check in Vault"
	case strings.Contains(low, "move sign-in"):
		return "sign_in_move_failed", "could not move sign-in to your company Vault; connect it in Vault"
	default:
		return "app_connect_failed", "could not connect this app at the destination; check in Vault"
	}
}

// boundedHomeKeyInstallReason maps a dev-box home_key attach error to a bounded static code and message.
func boundedHomeKeyInstallReason(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "same company vault") || strings.Contains(low, "home vault"):
		return "home_vault_mismatch", "sign in to the same company Vault server and account on the dev box"
	case strings.Contains(low, "not found") || strings.Contains(low, "missing"):
		return "home_key_missing", "key was not found in your home Vault on the dev box"
	case strings.Contains(low, "incomplete") || strings.Contains(low, "unreachable") || strings.Contains(low, "unavailable") || strings.Contains(low, "can't be reached"):
		return "home_vault_unavailable", "could not read your home Vault on the dev box"
	case strings.Contains(low, "select") || strings.Contains(low, "attach"):
		return "home_key_select_failed", "could not attach this key to the dev box project"
	case strings.Contains(low, "verify") || strings.Contains(low, "confirm"):
		return "home_key_unverified", "could not verify this key in the dev box Vault"
	case strings.Contains(low, "forbidden") || strings.Contains(low, "permission") || strings.Contains(low, "owner"):
		return "permission_denied", "dev box Vault permission denied; check your sign-in"
	default:
		return "home_key_attach_failed", "check this key in the dev box Vault"
	}
}

// installErr runs the same destination setup call as install, preserving the destination's
// actionable safe error message when verification fails.
func (p *continueOnlinePlan) installErr(ctx context.Context, user string, in transferInstall) error {
	var out struct{ Verified bool }
	if err := crewTeamRemoteJSON(ctx, user, p.conn, http.MethodPost, "/api/agent-destinations/"+url.PathEscape(p.ProjectID)+"/setup", in, &out); err != nil {
		return err
	}
	if !out.Verified {
		return errors.New("destination did not confirm the setup")
	}
	return nil
}

// verifySelectedKeyMissingReason explains why a reviewed key row could not be collected at transfer time.
func verifySelectedKeyMissingReason(row *transferChoice, inv projectVaultInventory, invErr error) string {
	if row == nil {
		return ""
	}
	if invErr != nil || inv.Incomplete {
		return row.Label + " (could not read Mac Vault)"
	}
	if row.ref == onlineKeyGitHub {
		return row.Label + " (GitHub login unavailable on this Mac)"
	}
	if row.ref == onlineKeyKnownHosts || strings.HasPrefix(row.ref, onlineKeySSHPrefix) {
		return row.Label + " (SSH key no longer readable on this Mac)"
	}
	if item, ok := findVaultSecretByShortName(inv, row.ref); ok {
		if !item.Selected {
			return row.Label + " (unselected on this Mac since review)"
		}
		if item.Status != "" && item.Status != "stored" {
			return row.Label + " (unavailable in Mac Vault)"
		}
	}
	return row.Label + " (removed or unreadable in Mac Vault)"
}

// verifyHomeKeyTransfer checks a selected personal "All my computers" key against actual Mac
// inventory and attaches + verifies it on the dev box.
func (api *StreamingAPI) verifyHomeKeyTransfer(ctx context.Context, userID string, plan *continueOnlinePlan, row *transferChoice, check *continueConnectionCheck) (bool, string) {
	if !plan.Machine {
		return false, "Check " + row.Label + " in Vault (home Vault key attach applies to dev boxes)"
	}
	if check.srcInventoryUnavailable() {
		log.Printf("[CONTINUE_ONLINE] event=connection_check project=%s online_project=%s kind=home_key name=%s outcome=failed reason=source_inventory_unavailable", plan.macProject, plan.ProjectID, row.ref)
		return false, "Could not verify " + row.Label + " in Mac Vault; check the dev box Vault"
	}
	item, found := findVaultSecretByShortName(check.srcInv, row.ref)
	if !found || !item.Selected || !item.Everywhere || item.Location != "server" || item.Status != "stored" {
		log.Printf("[CONTINUE_ONLINE] event=connection_check project=%s online_project=%s kind=home_key name=%s outcome=failed reason=source_missing_or_disconnected", plan.macProject, plan.ProjectID, row.ref)
		return false, row.Label + " is missing, unselected or disconnected since review; check Vault"
	}
	home, ok := check.homeVault()
	if !ok || home.Server == "" || home.User.ID == "" {
		log.Printf("[CONTINUE_ONLINE] event=connection_check project=%s online_project=%s kind=home_key name=%s outcome=failed reason=home_vault_unavailable", plan.macProject, plan.ProjectID, row.ref)
		return false, "Sign in to your home Vault server on this Mac and dev box to use " + row.Label
	}
	if err := plan.installErr(ctx, userID, transferInstall{Home: home.Server, Person: home.User.ID, ExistingKey: row.ref}); err != nil {
		code, detail := boundedHomeKeyInstallReason(err)
		log.Printf("[CONTINUE_ONLINE] event=connection_check project=%s online_project=%s actor=%s kind=home_key name=%s outcome=failed reason=%s", plan.macProject, plan.ProjectID, userID, row.ref, code)
		return false, "Could not attach " + row.Label + " on the dev box (" + detail + ")"
	}
	log.Printf("[CONTINUE_ONLINE] event=connection_check project=%s online_project=%s actor=%s kind=home_key name=%s outcome=ok", plan.macProject, plan.ProjectID, userID, row.ref)
	return true, "Using existing " + row.Label
}

// verifyMissingAppReason explains why a reviewed MCP app row could not be prepared for transfer.
func verifyMissingAppReason(ctx context.Context, row *transferChoice, inv projectVaultInventory, invErr error) string {
	if row == nil {
		return ""
	}
	if invErr != nil || inv.Incomplete {
		return row.Label + " (could not read Mac Vault)"
	}
	item, found := findVaultItem(inv, "mcp", row.ref)
	if !found {
		return row.Label + " (removed or revoked since review)"
	}
	if !item.Selected {
		return row.Label + " (unselected on this Mac since review)"
	}
	if item.Status != "connected" {
		return row.Label + " (disconnected or needs attention on this Mac; reconnect in Vault)"
	}
	if vaultConnectionID.MatchString(item.ID) {
		if conn, err := vaultSavedConnection(ctx, item.ID); err == nil {
			switch {
			case strings.TrimSpace(conn.UpstreamURL) == "":
				return row.Label + " (local Mac app cannot move automatically; connect it at the destination)"
			case conn.OAuthServer != "" && isCustomVaultOAuthServer(conn.OAuthServer):
				return row.Label + " (custom sign-in app cannot move automatically; connect it in the destination Vault)"
			case conn.OAuthServer == "":
				return row.Label + " (saved app key could not be read on this Mac)"
			}
		}
	}
	return row.Label + " (unavailable on this Mac; connect it in the destination Vault)"
}

// verifyGoogleTransfer checks that the reviewed Google account still matches the Mac project's
// selected account and is actively connected before attempting to carry it.
func (api *StreamingAPI) verifyGoogleTransfer(ctx context.Context, userID string, plan *continueOnlinePlan, row *transferChoice, check *continueConnectionCheck) (bool, string) {
	if check.googleInventoryUnavailable() {
		log.Printf("[ONLINE_KEYS] event=carried project=%s actor=%s kind=google name=%q outcome=failed reason=source_inventory_unavailable", plan.ProjectID, userID, row.ref)
		return false, "Google Apps: could not verify Mac account status; sign in once at the destination"
	}
	svc, account, ok := continueCheckGoogleAccount(userID, plan.macRoot)
	if !ok || row.ref != account.ID {
		log.Printf("[ONLINE_KEYS] event=carried project=%s actor=%s kind=google name=%q outcome=failed reason=source_changed", plan.ProjectID, userID, row.ref)
		return false, "Google Apps: selected account changed or was detached on this Mac; reconnect or sign in once at the destination"
	}
	if !account.Enabled || account.Status != services.GmailConnectionConnected {
		log.Printf("[ONLINE_KEYS] event=carried project=%s actor=%s kind=google name=%q outcome=failed reason=source_disconnected", plan.ProjectID, userID, account.ID)
		return false, "Google Apps: disconnected on this Mac; reconnect here or sign in once at the destination"
	}
	if invItem, found := findVaultItem(check.srcInv, "google", account.ID); found && invItem.Status != "connected" {
		log.Printf("[ONLINE_KEYS] event=carried project=%s actor=%s kind=google name=%q outcome=failed reason=inventory_disconnected", plan.ProjectID, userID, account.ID)
		return false, "Google Apps: disconnected on this Mac; reconnect here or sign in once at the destination"
	}
	line := api.continueOnlineCarryGoogle(ctx, userID, plan, svc, account)
	return line == googleCarryWorks, line
}

// verifyAdditionalConnections checks selected Vault keys, Slack/MCP connections, Google accounts,
// and unsupported review rows that were not already transferred by the review checkboxes.
// Anything missing, disconnected, revoked, or unsupported at the destination is returned with a
// specific actionable reason (never secret values) so transfer never silently reports Ready.
func (api *StreamingAPI) verifyAdditionalConnections(ctx context.Context, userID string, plan *continueOnlinePlan, check *continueConnectionCheck) []string {
	problems := []string{}
	addProblem := func(msg string) {
		msg = strings.TrimSpace(msg)
		if msg != "" && !slices.Contains(problems, msg) {
			problems = append(problems, msg)
		}
	}

	if check.srcInventoryUnavailable() {
		addProblem("Could not check all Mac Vault, Slack and Google connections; verify them at the destination")
	}

	// Build lookup maps of review rows so we respect explicit opt-outs and avoid duplicate reports.
	reviewCovered := map[string]*transferChoice{}
	for _, row := range plan.Review {
		switch row.kind {
		case "key", "home_key":
			reviewCovered["secret:"+row.ref] = row
		case "app":
			reviewCovered["mcp:"+row.ref] = row
		case "google":
			reviewCovered["google:"+row.ref] = row
		case "slack":
			reviewCovered["slack:"+row.ref] = row
		}
	}

	destLabel := firstNonEmptyTrimmed(plan.Server, "the destination")
	if plan.Machine {
		destLabel = "the dev box"
	}

	var ownApps map[string]bool
	ownLoaded := false
	isOwnApp := func(id string) bool {
		if !ownLoaded {
			ownLoaded = true
			ownApps, _, _ = ownVaultItems(ctx, userID)
		}
		return ownApps[id]
	}

	pairedConnID := ""
	pairedChecked := false
	sourceCompanyServerID := func() string {
		if !pairedChecked {
			pairedChecked = true
			if p, paired, err := pairedServerCrewFor(userID, plan.macRoot); err == nil && paired {
				pairedConnID = p.conn.ID
			} else if conns, err := desktopConnectionsOf(userID); err == nil && len(conns) == 1 {
				pairedConnID = conns[0].ID
			}
		}
		return pairedConnID
	}

	seenItems := map[string]bool{}
	for _, group := range check.srcInv.Vaults {
		for _, item := range group.Items {
			if !item.Selected || item.OverriddenByProject || item.Kind == "computer" {
				continue
			}
			itemKey := item.Kind + ":" + item.ID
			if seenItems[itemKey] {
				continue
			}
			seenItems[itemKey] = true

			switch item.Kind {
			case "shared_secret":
				short := firstNonEmptyTrimmed(item.Name, vaultSecretShortName(item.ID))
				if row := reviewCovered["secret:"+short]; row != nil {
					if !row.Unavailable {
						continue // Either carried (Selected) or explicitly unchecked by user.
					}
					addProblem(row.Label + " (" + firstNonEmptyTrimmed(row.Detail, "not supported at "+destLabel) + ")")
					continue
				}
				if item.Status != "stored" {
					addProblem(short + " (Vault key unavailable on this Mac; check in Vault)")
					continue
				}
				if plan.Machine {
					dest := check.destResources()
					if dest != nil && dest.VaultKnown && slices.Contains(dest.Keys, short) {
						continue
					}
					addProblem(short + " (not available in the dev box Vault; add or select it there)")
					continue
				}
				dest := check.destResources()
				if dest != nil && dest.VaultKnown && slices.Contains(dest.Keys, short) {
					continue
				}
				if item.Everywhere && item.Location == "server" {
					home, hasHome := check.homeVault()
					switch {
					case !hasHome || home.ID != plan.conn.ID:
						addProblem(short + " (lives in a different Vault server; add it in the destination project's Vault)")
					case home.User.ID == "" || home.User.ID != plan.conn.User.ID:
						addProblem(short + " (destination server is signed in as a different account)")
					default:
						own, ok := check.liveServerOwnKeys()
						if !ok {
							addProblem(short + " (could not verify your Vault on " + destLabel + "; check connection)")
						} else if !slices.Contains(own.Keys, short) {
							addProblem(short + " (missing or revoked in your Vault on " + destLabel + "; add it in Vault)")
						}
					}
					continue
				}
				if item.Location == "server" && !item.CanSelect && item.Source == "Company key" {
					// Auto-included company key from the paired company server: valid when targeting that same server.
					if srcConn := sourceCompanyServerID(); srcConn != "" && srcConn == plan.conn.ID {
						continue
					}
					addProblem(short + " (company key is on another server; check Organization or Project Vault on " + destLabel + ")")
					continue
				}
				addProblem(short + " (Vault key stays on this Mac; add it in the destination project's Vault)")

			case "mcp":
				if row := reviewCovered["mcp:"+item.ID]; row != nil {
					if !row.Unavailable {
						continue // Either carried (Selected) or explicitly unchecked by user.
					}
					addProblem(row.Label + " (" + firstNonEmptyTrimmed(row.Detail, "not supported at "+destLabel) + ")")
					continue
				}
				label := firstNonEmptyTrimmed(item.Name, item.Provider, item.ID)
				if item.Status != "connected" {
					addProblem(label + " (disconnected or needs attention on this Mac; reconnect in Vault)")
					continue
				}
				provider := strings.ToLower(strings.TrimSpace(item.Provider))
				if item.Location == "server" {
					conn8, connectorID, hasServerID := parseServerVaultName(item.ID)
					sameServer := hasServerID && conn8 == serverVaultConnShort(plan.conn.ID) && serverVaultName(plan.conn.ID, connectorID) == item.ID
					if plan.Machine {
						dest := check.destResources()
						if dest != nil && dest.VaultKnown && provider != "" && slices.Contains(dest.Providers, provider) {
							continue
						}
						addProblem(label + " (not connected on the dev box; select it in the dev box Vault)")
						continue
					}
					if sameServer {
						tools, err := check.liveServerTools()
						if err == nil && slices.ContainsFunc(tools, func(r vaultRuntimeServer) bool { return r.ID == connectorID }) {
							continue
						}
						if err != nil {
							addProblem(label + " (could not verify your Vault on " + destLabel + "; check connection)")
							continue
						}
					}
					dest := check.destResources()
					if dest != nil && dest.VaultKnown && provider != "" && slices.Contains(dest.Providers, provider) {
						continue
					}
					if hasServerID && !sameServer {
						addProblem(label + " (connected on another server; connect it on " + destLabel + ")")
					} else {
						addProblem(label + " (disconnected or revoked in Vault on " + destLabel + "; reconnect in Vault)")
					}
					continue
				}
				// Local Mac MCP that was not portable into plan.Review (local/stdio, custom OAuth, or shared group app).
				dest := check.destResources()
				if dest != nil && dest.VaultKnown && provider != "" && slices.Contains(dest.Providers, provider) {
					continue
				}
				reason := "cannot move automatically; connect it in the destination Vault"
				if vaultConnectionID.MatchString(item.ID) {
					if conn, err := vaultSavedConnection(ctx, item.ID); err == nil {
						switch {
						case conn.OAuthServer != "" && isCustomVaultOAuthServer(conn.OAuthServer):
							reason = "custom sign-in app cannot move automatically; connect it in the destination Vault"
						case strings.TrimSpace(conn.UpstreamURL) == "":
							reason = "local Mac app cannot move automatically; connect a server version at the destination"
						case !isOwnApp(item.ID):
							reason = "shared Vault app stays on this Mac; connect it at the destination"
						}
					}
				} else if !isOwnApp(item.ID) {
					reason = "shared Vault app stays on this Mac; connect it at the destination"
				}
				addProblem(label + " (" + reason + ")")

			case "slack":
				if row := reviewCovered["slack:"+item.ID]; row != nil && !row.Selected && !row.Unavailable {
					continue
				}
				if row := reviewCovered["mcp:"+item.ID]; row != nil && !row.Selected && !row.Unavailable {
					continue
				}
				label := firstNonEmptyTrimmed(item.Name, "Slack")
				if item.Status != "connected" {
					addProblem(label + " (disconnected on this Mac; reconnect Slack at " + destLabel + ")")
					continue
				}
				dest := check.destResources()
				if dest != nil && dest.VaultKnown && slices.Contains(dest.Providers, "slack") {
					continue
				}
				if !plan.Machine {
					if tools, err := check.liveServerTools(); err == nil && slices.ContainsFunc(tools, func(r vaultRuntimeServer) bool {
						return strings.EqualFold(strings.TrimSpace(r.Provider), "slack")
					}) {
						continue
					}
				}
				addProblem(label + " (Slack connection stays on this Mac; connect Slack at " + destLabel + ")")

			case "google":
				if row := reviewCovered["google:"+item.ID]; row != nil {
					if !row.Unavailable {
						continue // Either carried (Selected) or explicitly unchecked by user.
					}
					addProblem(row.Label + " (" + firstNonEmptyTrimmed(row.Detail, "connect Google Apps at "+destLabel) + ")")
					continue
				}
				label := firstNonEmptyTrimmed(item.Name, "Google Apps")
				if item.Status != "connected" {
					addProblem(label + " (disconnected on this Mac; reconnect or sign in once at " + destLabel + ")")
					continue
				}
				addProblem(label + " (cannot move automatically; connect Google Apps at " + destLabel + ")")
			}
		}
	}

	// Any unsupported required connection surfaced on plan.Review as Unavailable (e.g., by reviewContinuation).
	for _, row := range plan.Review {
		if !row.Unavailable || (row.Group != transferSecrets && row.Group != transferApps) {
			continue
		}
		detail := firstNonEmptyTrimmed(row.Detail, "not supported at "+destLabel)
		addProblem(row.Label + " (" + detail + ")")
	}

	if len(problems) > 0 {
		log.Printf("[CONTINUE_ONLINE] event=connection_check project=%s online_project=%s machine=%t outcome=incomplete problems=%d src_incomplete=%t",
			plan.macProject, plan.ProjectID, plan.Machine, len(problems), check.srcInventoryUnavailable())
	} else {
		log.Printf("[CONTINUE_ONLINE] event=connection_check project=%s online_project=%s machine=%t outcome=ok problems=0",
			plan.macProject, plan.ProjectID, plan.Machine)
	}
	return problems
}
