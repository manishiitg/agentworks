package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/agycli"
)

// Per-account actions (docs/design/provider_accounts.md, "Implementation
// notes"): a non-interactive status check and sign-out, for the server
// account and every user account alike. Both run the CLI's own command with
// that account's environment (its own HOME for a user account, the service
// HOME for the server account). No credential value is ever returned.

// providerStatusCommands are each CLI's own non-interactive status command:
//   - claude auth status --json   (loggedIn, email, orgName; it reports
//     loggedIn for ANY non-empty token, so a real check follows on verify)
//   - codex login status          (exit 0 and "Logged in using ...")
//   - cursor-agent status --format json (isAuthenticated, userInfo.email)
//   - agy login --status          (agy 1.5.28+: exit 0 and "Signed in as <email> (<method>).";
//     falls back to `agy models` on older agy or when GEMINI_API_KEY is set)
//
// Muse has no status command; its login is read from auth.json (see
// museAccountStatus).
var providerStatusCommands = map[string]providerSetupCommand{
	"claude-code": {command: "claude", args: []string{"auth", "status", "--json"}},
	"codex-cli":   {command: "codex", args: []string{"login", "status"}},
	"cursor-cli":  {command: "cursor-agent", args: []string{"status", "--format", "json"}},
	"agy-cli":     {command: "agy", args: []string{"login", "--status"}},
}

// claudeVerifyCommand is the one real round trip that proves a Claude login
// works (the cheapest model, one turn, no MCP servers).
var claudeVerifyCommand = providerSetupCommand{command: "claude", args: []string{"-p", "hi", "--model", "claude-haiku-5-5", "--max-turns", "1", "--strict-mcp-config", "--permission-mode", "dontAsk"}}

// agyModelsCommand lists Antigravity models without starting a model turn:
// verifies an OAuth login on verify=1, checks GEMINI_API_KEY accounts, and
// serves as fallback on older agy releases without `agy login --status`.
var agyModelsCommand = providerSetupCommand{command: "agy", args: []string{"models"}}

// providerLogoutCommands are each CLI's own logout, verified with --help:
// `claude auth logout`, `codex logout`, `cursor-agent logout`, `muse logout`,
// `agy logout` (agy 1.5.28+). Every supported browser-login CLI has one, so no
// login files are removed by hand.
var providerLogoutCommands = map[string]providerSetupCommand{
	"claude-code": {command: "claude", args: []string{"auth", "logout"}},
	"codex-cli":   {command: "codex", args: []string{"logout"}},
	"cursor-cli":  {command: "cursor-agent", args: []string{"logout"}},
	"muse-cli":    {command: "muse", args: []string{"logout"}},
	"agy-cli":     {command: "agy", args: []string{"logout"}},
}

var (
	providerStatusTimeout = 20 * time.Second
	providerVerifyTimeout = 90 * time.Second
	providerLogoutTimeout = 30 * time.Second
)

// providerAccountStatus is what a status check may return: a state, and the
// account identity when the CLI reports one. Never a credential.
type providerAccountStatus = apicontract.ProviderAccountStatus

// providerAccountTarget is the environment an action on one account runs
// with.
type providerAccountTarget struct {
	ID         string
	Provider   string
	Server     bool
	Record     *storedProviderConnection
	Env        []string
	Home       string
	OwnerLabel string
}

func (t providerAccountTarget) label() string {
	if t.Server {
		return "server account"
	}
	return "private account " + t.ID
}

// resolveProviderAccountTarget finds account id and builds the environment
// its actions run with: a user account's own HOME, or the service HOME with
// the server's keys for the server account.
// globalProviderAccountTarget is the shared server account ("global:<provider>"): the server's own login and keys.
func globalProviderAccountTarget(ctx context.Context, provider string) (providerAccountTarget, error) {
	if !providerEnabled(provider) {
		return providerAccountTarget{}, fmt.Errorf("provider is not enabled")
	}
	id := "global:" + provider
	home, _ := os.UserHomeDir()
	return providerAccountTarget{ID: id, Provider: provider, Server: true, Env: providerConnectionSetupEnvironment(providerConnectionEnvLabel(provider, id), MergedProviderAPIKeys(ctx), true), Home: home}, nil
}

func (api *StreamingAPI) resolveProviderAccountTarget(ctx context.Context, id, provider string) (providerAccountTarget, error) {
	if strings.HasPrefix(id, "global:") {
		return globalProviderAccountTarget(ctx, strings.TrimPrefix(id, "global:"))
	}
	providerConnectionsMu.Lock()
	records, err := loadProviderConnections(ctx)
	providerConnectionsMu.Unlock()
	if err != nil {
		return providerAccountTarget{}, err
	}
	for i := range records {
		if records[i].ID != id {
			continue
		}
		record := records[i]
		if !providerEnabled(record.Provider) {
			return providerAccountTarget{}, fmt.Errorf("provider is not enabled")
		}
		keys, err := providerConnectionRuntimeKeys(record)
		if err != nil {
			return providerAccountTarget{}, err
		}
		env := providerConnectionSetupEnvironment(providerConnectionEnvLabel(record.Provider, id), keys)
		if record.Provider == "agy-cli" {
			// Status, model and sign-out checks read the account's file login like its sign-in and chats do,
			// never the macOS keychain (absent under the account's home, so agy asked to reset it).
			env = append(env, "SSH_CONNECTION="+agycli.AgyFileLoginSSHConnection, "AGY_ACP_FORCE_FILE_STORAGE=1")
		}
		return providerAccountTarget{ID: id, Provider: record.Provider, Record: &record, Env: env, Home: keys.RuntimeEnvironment["HOME"]}, nil
	}
	return providerAccountTarget{}, fmt.Errorf("connection unavailable")
}

// providerAccountManagedBy reports whether caller manages the account: the
// owner or an admin for a user account, an admin for the server account.
func providerAccountManagedBy(target providerAccountTarget, caller string, admin bool) bool {
	if target.Server {
		return admin
	}
	return admin || (target.Record != nil && target.Record.OwnerUserID == caller)
}

// nonInteractiveCLIEnv strips inherited TERM/COLORTERM and forces TERM=dumb for
// non-interactive CLI status/models/logout probes so CLIs never block waiting on
// terminal capability queries without a TTY. Interactive chat turns keep their TERM.
func nonInteractiveCLIEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, "TERM=") || strings.HasPrefix(entry, "COLORTERM=") {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "TERM=dumb")
}

// runProviderAccountCommand runs one CLI command with the account's
// environment in a throwaway directory and returns its output.
func runProviderAccountCommand(ctx context.Context, target providerAccountTarget, spec providerSetupCommand, timeout time.Duration) (string, error) {
	dir, err := os.MkdirTemp("", "agentworks-provider-action-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := exec.CommandContext(runCtx, spec.command, spec.args...)
	command.Env = nonInteractiveCLIEnv(target.Env)
	command.Dir = dir
	if len(spec.readPaths) > 0 {
		cleanup, confineErr := confineProviderSetup(command, target.Provider, target.Env, !target.Server, spec.readPaths...)
		if confineErr != nil {
			return "", confineErr
		}
		defer cleanup()
	}
	output, err := command.CombinedOutput()
	if len(output) > 64*1024 {
		output = output[:64*1024]
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return string(output), fmt.Errorf("timed out")
	}
	return string(output), err
}

var providerSecretLike = regexp.MustCompile(`(?i)(sk-[a-z0-9_\-]{6,}|[a-z0-9_\-]{32,})`)

// providerTerminalEscapes are terminal escapes in CLI output: OSC sequences first, then CSI and single-key escapes.
var providerTerminalEscapes = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b\[[0-9;:?>]*[ -/]*[@-~]|\x1b.|\x07`)

// safeProviderText keeps one short line of CLI text with anything that looks
// like a key or token removed.
func safeProviderText(raw string) string {
	text := strings.ReplaceAll(providerTerminalEscapes.ReplaceAllString(raw, ""), "\r", "")
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			line = providerSecretLike.ReplaceAllString(line, "[hidden]")
			if len(line) > 200 {
				line = line[:200]
			}
			return line
		}
	}
	return ""
}

func safeIdentity(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || providerSecretLike.MatchString(value) || len(value) > 120 {
		return ""
	}
	return value
}

func envValue(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if key, value, ok := strings.Cut(env[i], "="); ok && key == name {
			return value
		}
	}
	return ""
}

// checkProviderAccountStatus runs the account's status check. verify adds the
// real round trip for Claude Code.
func checkProviderAccountStatus(ctx context.Context, target providerAccountTarget, verify bool) providerAccountStatus {
	status := providerAccountStatus{State: "unknown", CheckedAt: time.Now().UTC()}
	// A company account on the Mac runs on its server's login; the Mac holds only a placeholder, which the program's
	// own status command would report as signed out. The server decides whether it is offered.
	if target.Record != nil && target.Record.ViaConnection != "" {
		status.State, status.Identity = "signed_in", "company account"
		return status
	}
	// A login the server's proxy holds for its owner: the proxy knows whether it is signed in.
	if target.Record != nil && target.Record.AuthMethod == providerAuthServerLogin {
		return serverLoginStatus(*target.Record)
	}
	// A company login held in the server's company model proxy (e.g. promoted from a personal server login):
	// the proxy owns the login rather than the service's local CLI HOME.
	if target.Server {
		if email := modelProxySignedInAs(target.Provider); email != "" {
			status.State, status.Identity = "signed_in", safeIdentity(email)
			if verify {
				status.Verified = true
				base, key, ok := companyModelProxyUpstream()
				if !ok {
					status.State, status.Detail = "unknown", "The server's model proxy did not start."
					return status
				}
				verifyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				req, reqErr := http.NewRequestWithContext(verifyCtx, http.MethodGet, base+"/v1/models", nil)
				if reqErr != nil {
					status.State, status.Detail = "unknown", "Cannot check the server's model proxy."
					return status
				}
				req.Header.Set("Authorization", "Bearer "+key)
				resp, respErr := companyProxyClient.Do(req)
				if respErr != nil {
					status.State, status.Detail = "unknown", "The server's model proxy is not answering."
					return status
				}
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				resp.Body.Close()
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
					status.State, status.Detail = "key_rejected", fmt.Sprintf("Model proxy returned HTTP %d.", resp.StatusCode)
				} else if resp.StatusCode >= 400 {
					status.State, status.Detail = "unknown", fmt.Sprintf("Model proxy returned HTTP %d.", resp.StatusCode)
				}
			}
			return status
		}
	}
	switch target.Provider {
	case "claude-code":
		output, err := runProviderAccountCommand(ctx, target, providerStatusCommands["claude-code"], providerStatusTimeout)
		var parsed struct {
			LoggedIn bool   `json:"loggedIn"`
			Email    string `json:"email"`
			OrgName  string `json:"orgName"`
		}
		if jsonErr := json.Unmarshal([]byte(strings.TrimSpace(output)), &parsed); jsonErr != nil {
			status.Detail = statusError(err, output)
			return status
		}
		if !parsed.LoggedIn {
			status.State = "signed_out"
			return status
		}
		status.State, status.Identity = "signed_in", safeIdentity(firstNonEmptyTrimmed(parsed.Email, parsed.OrgName))
		if verify {
			status.Verified = true
			if verifyOutput, verifyErr := runProviderAccountCommand(ctx, target, claudeVerifyCommand, providerVerifyTimeout); verifyErr != nil {
				status.State, status.Detail = "key_rejected", safeProviderText(verifyOutput)
			}
		}
	case "codex-cli":
		output, err := runProviderAccountCommand(ctx, target, providerStatusCommands["codex-cli"], providerStatusTimeout)
		line := safeProviderText(output)
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				status.State, status.Detail = "signed_out", line
			} else {
				status.Detail = statusError(err, output)
			}
			return status
		}
		status.State = "signed_in"
		// "Logged in using ChatGPT" / "Logged in using an API key - sk-...":
		// keep the method, never what follows the dash.
		method, _, _ := strings.Cut(strings.TrimPrefix(line, "Logged in using "), " - ")
		status.Identity = safeIdentity(firstNonEmptyTrimmed(codexLoginEmail(target), method))
	case "cursor-cli":
		spec, err := cursorAccountCommand(ctx, "status")
		if err != nil {
			status.Detail = "Cursor is still being set up. Try again shortly."
			return status
		}
		output, err := runProviderAccountCommand(ctx, target, spec, providerStatusTimeout)
		var parsed struct {
			IsAuthenticated bool `json:"isAuthenticated"`
			UserInfo        struct {
				Email string `json:"email"`
			} `json:"userInfo"`
		}
		if jsonErr := json.Unmarshal([]byte(strings.TrimSpace(output)), &parsed); jsonErr != nil {
			status.Detail = statusError(err, output)
			return status
		}
		switch {
		case parsed.IsAuthenticated:
			status.State, status.Identity = "signed_in", safeIdentity(parsed.UserInfo.Email)
		case envValue(target.Env, "CURSOR_API_KEY") != "":
			status.State = "key_rejected"
		default:
			status.State = "signed_out"
			status.Detail = "Sign in again to use Cursor."
		}
	case "agy-cli":
		return agyAccountStatus(ctx, target, verify, status)
	case "muse-cli":
		status.State, status.Identity = museAccountStatus(target)
	case "pi-cli":
		if target.Record != nil && target.Record.AuthMethod == "cli_login" {
			return piCLILoginAccountStatus(target)
		}
		// A model key account (PLAT-717): the real check is one request
		// with the key; without it, the saved key counts as set up.
		service, ok := byokServiceFor(target.Record)
		if !ok {
			status.Detail = "This CLI has no status check."
			return status
		}
		if !verify {
			status.State, status.Identity = "signed_in", service.Label+" key"
			return status
		}
		if endpoint, err := byokEndpoint(service, target.Record.BaseURL); err == nil {
			service = endpoint
		}
		return byokAccountStatus(checkByokKey(ctx, service, target.Record.Credential))
	default:
		status.Detail = "This CLI has no status check."
	}
	return status
}

func piCLILoginAccountStatus(target providerAccountTarget) providerAccountStatus {
	status := providerAccountStatus{State: "signed_out", Detail: "Sign in inside Pi with /login to use this account."}
	agentDir := strings.TrimSpace(envValue(target.Env, "PI_CODING_AGENT_DIR"))
	if agentDir == "" {
		if home := strings.TrimSpace(envValue(target.Env, "HOME")); home != "" {
			agentDir = filepath.Join(home, ".pi", "agent")
		}
	}
	if agentDir == "" {
		return status
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "auth.json"))
	if err != nil {
		return status
	}
	var entries map[string]map[string]any
	if err := json.Unmarshal(raw, &entries); err != nil || len(entries) == 0 {
		return status
	}
	want := ""
	if target.Record != nil {
		want = strings.TrimSpace(target.Record.UnderlyingProvider)
	}
	found := ""
	if want != "" {
		if len(entries[want]) > 0 {
			found = want
		}
	} else {
		for k, v := range entries {
			if len(v) > 0 {
				found = k
				break
			}
		}
	}
	if found == "" {
		return status
	}
	status.State = "signed_in"
	status.Detail = ""
	if found == "google-ai-ultra" {
		status.Identity = "Google AI Ultra"
	} else {
		status.Identity = found
	}
	return status
}

func statusError(err error, output string) string {
	var execErr *exec.Error
	if errors.As(err, &execErr) {
		return "The CLI is not installed on the server."
	}
	if detail := safeProviderText(output); detail != "" {
		return detail
	}
	if err != nil {
		return "The status check failed."
	}
	return ""
}

// museAccountStatus reads Muse's own login record. Muse has no status
// command; `muse login` stores the Meta login in
// $XDG_CONFIG_HOME/muse/auth.json (else $HOME/.config/muse/auth.json)
// under providers.meta. Only user_email is read back.
func museAccountStatus(target providerAccountTarget) (state, identity string) {
	if envValue(target.Env, "META_API_KEY") != "" {
		return "signed_in", "API key"
	}
	configHome := envValue(target.Env, "XDG_CONFIG_HOME")
	if configHome == "" {
		home := envValue(target.Env, "HOME")
		if home == "" {
			home = target.Home
		}
		configHome = filepath.Join(home, ".config")
	}
	raw, err := os.ReadFile(filepath.Join(configHome, "muse", "auth.json"))
	if err != nil {
		return "signed_out", ""
	}
	var parsed struct {
		Providers map[string]struct {
			UserEmail string `json:"user_email"`
		} `json:"providers"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return "unknown", ""
	}
	meta, ok := parsed.Providers["meta"]
	if !ok {
		return "signed_out", ""
	}
	return "signed_in", safeIdentity(meta.UserEmail)
}

func agyAccountStatus(ctx context.Context, target providerAccountTarget, verify bool, status providerAccountStatus) providerAccountStatus {
	// `agy login --status` inspects stored OAuth credentials only and exits 1
	// when a host or account authenticates with GEMINI_API_KEY / GOOGLE_API_KEY.
	// An ambient GEMINI_API_KEY on a Google-signed-in server account must not
	// override Google OAuth status checks (#8881).
	home := strings.TrimSpace(target.Home)
	if home == "" {
		home = strings.TrimSpace(envValue(target.Env, "HOME"))
	}
	apiKey := firstNonEmptyTrimmed(envValue(target.Env, "GEMINI_API_KEY"), envValue(target.Env, "GOOGLE_API_KEY"))
	usesKey := apiKey != ""
	if target.Server {
		usesKey = agycli.UsesAPIKey(home, apiKey)
	}
	if usesKey {
		return agyModelsAccountStatus(ctx, target, verify, status)
	}
	filteredEnv := make([]string, 0, len(target.Env))
	for _, entry := range target.Env {
		if strings.HasPrefix(entry, "GEMINI_API_KEY=") || strings.HasPrefix(entry, "GOOGLE_API_KEY=") {
			continue
		}
		filteredEnv = append(filteredEnv, entry)
	}
	target.Env = filteredEnv
	output, err := runProviderAccountCommand(ctx, target, providerStatusCommands["agy-cli"], providerStatusTimeout)
	if err == nil {
		status.State = "signed_in"
		status.Identity = firstNonEmptyTrimmed(parseAgyLoginStatusIdentity(output), "Google sign-in")
		if verify {
			status.Verified = true
			verifyOutput, verifyErr := runProviderAccountCommand(ctx, target, agyModelsCommand, providerStatusTimeout)
			if len(parseAgyModelList(verifyOutput)) == 0 {
				status.State = "key_rejected"
				status.Detail = firstNonEmptyTrimmed(safeProviderText(verifyOutput), statusError(verifyErr, verifyOutput))
			}
		}
		return status
	}
	lower := strings.ToLower(output)
	if isAgyLoginStatusUnsupported(lower) {
		log.Printf("[PROVIDER_ACCOUNT] event=agy_status_fallback account=%s reason=login_status_unsupported", target.ID)
		return agyModelsAccountStatus(ctx, target, verify, status)
	}
	if strings.Contains(lower, "not signed in") || strings.Contains(lower, "not logged") || strings.Contains(lower, "sign in") || strings.Contains(lower, "log in") {
		status.State, status.Detail = "signed_out", "Sign in again to use Antigravity."
		return status
	}
	status.Detail = statusError(err, output)
	return status
}

func agyModelsAccountStatus(ctx context.Context, target providerAccountTarget, verify bool, status providerAccountStatus) providerAccountStatus {
	output, err := runProviderAccountCommand(ctx, target, agyModelsCommand, providerStatusTimeout)
	lower := strings.ToLower(output)
	switch {
	case len(parseAgyModelList(output)) > 0:
		status.State, status.Identity = "signed_in", "Google sign-in"
		if envValue(target.Env, "GEMINI_API_KEY") != "" || envValue(target.Env, "GOOGLE_API_KEY") != "" {
			status.Identity = "Gemini key"
		}
		if verify {
			status.Verified = true
		}
	case strings.Contains(lower, "not signed in") || strings.Contains(lower, "not logged") || strings.Contains(lower, "sign in") || strings.Contains(lower, "log in"):
		status.State, status.Detail = "signed_out", "Sign in again to use Antigravity."
	default:
		status.Detail = statusError(err, output)
	}
	return status
}

// parseAgyLoginStatusIdentity extracts the account email or label from
// `agy login --status` ("Signed in as user@example.com (Google OAuth).").
func parseAgyLoginStatusIdentity(output string) string {
	const prefix = "signed in as "
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(strings.ToLower(line), prefix) {
			continue
		}
		rest := strings.TrimSpace(line[len(prefix):])
		rest = strings.TrimSuffix(rest, ".")
		if before, _, ok := strings.Cut(rest, " ("); ok && strings.TrimSpace(before) != "" {
			rest = strings.TrimSpace(before)
		}
		return safeIdentity(rest)
	}
	return ""
}

func isAgyLoginStatusUnsupported(lower string) bool {
	return strings.Contains(lower, "unrecognized command") ||
		strings.Contains(lower, "unknown command") ||
		strings.Contains(lower, "unknown login subcommand") ||
		strings.Contains(lower, "flag provided but not defined") ||
		strings.Contains(lower, "unknown flag")
}

// codexLoginEmail reads the email of a ChatGPT login from Codex's own login record ($CODEX_HOME/auth.json, else
// $HOME/.codex/auth.json): the "email" claim of the saved ID token, read without its signature, for display only.
// `codex login status` names only the method.
func codexLoginEmail(target providerAccountTarget) string {
	raw, err := os.ReadFile(codexLoginFile(target))
	if err != nil {
		return ""
	}
	var parsed struct {
		Tokens struct {
			IDToken string `json:"id_token"`
		} `json:"tokens"`
	}
	var claims struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(raw, &parsed) != nil || !jwtClaims(parsed.Tokens.IDToken, &claims) || !strings.Contains(claims.Email, "@") {
		return ""
	}
	return claims.Email
}

// GET /api/provider-connections/{id}/status[?verify=1&workspace_path=] —
// anyone who may see and use the account, or who manages it.
func (api *StreamingAPI) handleProviderAccountStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	caller, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	target, err := api.resolveProviderAccountTarget(r.Context(), mux.Vars(r)["connectionID"], "")
	if err != nil {
		http.Error(w, "connection unavailable", http.StatusNotFound)
		return
	}
	manager := providerAccountManagedBy(target, caller, currentUserIsAdmin(r))
	if !manager {
		allowed := false
		if target.Server {
			allowed = api.serverAccountAvailableToCaller(r.Context(), caller, target.Provider)
		} else if _, admitErr := api.admitProviderAccount(r.Context(), providerAccountScope{Principal: caller, WorkspacePath: r.URL.Query().Get("workspace_path")}, target.Provider, target.ID); admitErr == nil {
			allowed = true
		}
		if !allowed {
			http.Error(w, "connection unavailable", http.StatusNotFound)
			return
		}
	}
	// The real check sends one model request on the account: only its
	// managers may spend that; everyone else gets the free status command.
	verify := r.URL.Query().Get("verify") == "1" && manager
	status := checkProviderAccountStatus(r.Context(), target, verify)
	rememberProviderAccountStatus(target.ID, status)
	signInCleared := false
	if verify && status.State == "signed_in" {
		signInCleared = accountSignIns.clear(target.Provider, target.ID, "status_verified")
	}
	if verify || status.State != "signed_in" {
		log.Printf("[PROVIDER_ACCOUNT] event=status_check account=%s provider=%s verify=%t state=%s sign_in_cleared=%t", target.ID, target.Provider, verify, status.State, signInCleared)
	}
	_ = json.NewEncoder(w).Encode(status)
}

// POST /api/provider-connections/{id}/sign-out — runs the CLI's own logout in
// the account's environment. User browser-login accounts: owner or admin.
// The server account: admins only. The account record stays.
func (api *StreamingAPI) handleProviderAccountSignOut(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	caller, ok := requireSignedIn(w, r)
	if !ok {
		return
	}
	target, err := api.resolveProviderAccountTarget(r.Context(), mux.Vars(r)["connectionID"], "")
	if err != nil {
		http.Error(w, "connection unavailable", http.StatusNotFound)
		return
	}
	if !providerAccountManagedBy(target, caller, currentUserIsAdmin(r)) {
		log.Printf("[PROVIDER_ACCOUNT] event=sign_out_refused account=%s person=%s reason=not_authorized", target.ID, caller)
		if target.Server {
			writeWorkflowPermissionDenied(w, "admin")
		} else {
			http.Error(w, "connection unavailable", http.StatusNotFound)
		}
		return
	}
	var input struct {
		IncludeMacApp bool `json:"include_mac_app"`
		ClearSavedKey bool `json:"clear_saved_key"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&input)
	}
	// Cancel any active setup PTY session on this account before signing out.
	api.providerSetupManager().stopForBinding(target.ID, "account_signed_out")
	if target.Server && (input.IncludeMacApp || input.ClearSavedKey) {
		closed := api.closeSessionsOnProviderAccount(target.ID)
		macAppStopped := false
		if input.IncludeMacApp {
			_ = os.Remove(lendFile(target.Provider))
			companyProxy.signOut(target.Provider)
			macAppStopped = true
		}
		keyCleared := false
		if input.ClearSavedKey {
			stored, loadErr := LoadProviderKeys(r.Context())
			if loadErr != nil {
				log.Printf("[PROVIDER_ACCOUNT] event=company_disconnect_failed provider=%s person=%s reason=load_keys_failed error=%v", target.Provider, caller, loadErr)
				http.Error(w, "could not load saved provider keys", http.StatusInternalServerError)
				return
			}
			if stored != nil && clearStoredProviderKey(stored, target.Provider) {
				if saveErr := SaveProviderKeys(r.Context(), stored); saveErr != nil {
					log.Printf("[PROVIDER_ACCOUNT] event=company_disconnect_failed provider=%s person=%s reason=save_keys_failed error=%v", target.Provider, caller, saveErr)
					http.Error(w, "could not clear saved provider key", http.StatusInternalServerError)
					return
				}
				keyCleared = true
			}
		}
		cliSignedOut := false
		if spec, ok := providerLogoutCommands[target.Provider]; ok {
			canRun := true
			if target.Provider == "cursor-cli" {
				var cmdErr error
				spec, cmdErr = cursorAccountCommand(r.Context(), "logout")
				if cmdErr != nil {
					canRun = false
				}
			}
			if canRun {
				if output, runErr := runProviderAccountCommand(r.Context(), target, spec, providerLogoutTimeout); runErr == nil {
					cliSignedOut = true
				} else if !macAppStopped && !keyCleared {
					w.WriteHeader(http.StatusBadGateway)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "sign-out failed: " + firstNonEmptyTrimmed(safeProviderText(output), runErr.Error())})
					return
				}
			}
		}
		envManaged := serverAccountHasEnvKey(target.Provider)
		status := checkProviderAccountStatus(r.Context(), target, false)
		rememberProviderAccountStatus(target.ID, status)
		accountSignIns.clear(target.Provider, target.ID, "signed_out")
		log.Printf("[PROVIDER_ACCOUNT] event=company_disconnect provider=%s person=%s cli_signout=%t mac_app_stopped=%t key_cleared=%t env_managed=%t sessions_closed=%d",
			target.Provider, caller, cliSignedOut, macAppStopped, keyCleared, envManaged, closed)
		_ = json.NewEncoder(w).Encode(apicontract.SignOutAccountResult{
			SignedOut:     true,
			MacAppStopped: macAppStopped,
			KeyCleared:    keyCleared,
			EnvManaged:    envManaged,
			Status:        &status,
		})
		return
	}
	if target.Record != nil && target.Record.AuthMethod == providerAuthServerLogin {
		closed := api.closeSessionsOnProviderAccount(target.ID)
		modelProxyFor(target.Record.OwnerUserID).signOut(target.Provider)
		if err := rotateServerLoginPlaceholder(r.Context(), target.ID); err != nil {
			log.Printf("[SERVER_LOGIN] event=sign_out_warning account=%s reason=placeholder_rotate_failed error=%v", target.ID, err)
		}
		log.Printf("[SERVER_LOGIN] %s signed out %s's own %s login (account %s, stopped %d session(s))", caller, target.Record.OwnerUserID, target.Provider, target.ID, closed)
		status := serverLoginStatus(*target.Record)
		rememberProviderAccountStatus(target.ID, status)
		accountSignIns.clear(target.Provider, target.ID, "signed_out")
		_ = json.NewEncoder(w).Encode(apicontract.SignOutAccountResult{SignedOut: true, Status: &status})
		return
	}
	if target.Record != nil && target.Record.AuthMethod != "cli_login" {
		http.Error(w, "this account uses a key, not a browser login; remove it or change its key instead", http.StatusBadRequest)
		return
	}
	spec, ok := providerLogoutCommands[target.Provider]
	if !ok {
		http.Error(w, "this CLI has no sign-out", http.StatusBadRequest)
		return
	}
	if target.Provider == "cursor-cli" {
		var err error
		spec, err = cursorAccountCommand(r.Context(), "logout")
		if err != nil {
			http.Error(w, "Cursor is still being set up. Try again shortly.", http.StatusServiceUnavailable)
			return
		}
	}
	// Stop the CLIs running on this account before its login goes away.
	closed := api.closeSessionsOnProviderAccount(target.ID)
	log.Printf("[PROVIDER_SETUP] %s sign-out for %s by %s (stopped %d session(s))", target.Provider, target.label(), caller, closed)
	output, runErr := runProviderAccountCommand(r.Context(), target, spec, providerLogoutTimeout)
	if runErr != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "sign-out failed: " + firstNonEmptyTrimmed(safeProviderText(output), runErr.Error())})
		return
	}
	status := checkProviderAccountStatus(r.Context(), target, false)
	rememberProviderAccountStatus(target.ID, status)
	accountSignIns.clear(target.Provider, target.ID, "signed_out")
	_ = json.NewEncoder(w).Encode(apicontract.SignOutAccountResult{SignedOut: true, Status: &status})
}

func clearStoredProviderKey(stored *StoredProviderKeys, provider string) bool {
	if stored == nil {
		return false
	}
	switch provider {
	case "claude-code":
		if strings.TrimSpace(stored.ClaudeCode) != "" {
			stored.ClaudeCode = ""
			return true
		}
	case "codex-cli":
		if strings.TrimSpace(stored.CodexCLI) != "" {
			stored.CodexCLI = ""
			return true
		}
	case "cursor-cli":
		if strings.TrimSpace(stored.CursorCLI) != "" {
			stored.CursorCLI = ""
			return true
		}
	case "pi-cli":
		changed := false
		if strings.TrimSpace(stored.PiCLI) != "" {
			stored.PiCLI = ""
			changed = true
		}
		if len(stored.PiProviderKeys) > 0 {
			stored.PiProviderKeys = nil
			changed = true
		}
		return changed
	}
	return false
}

func serverAccountHasEnvKey(provider string) bool {
	for _, name := range serverAccountEnvNames[provider] {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return true
		}
	}
	return false
}
