package agycli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/internal/slotfs"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// agyIsolatedHome gives one run its own MCP catalogue and permission list.
// The catalogue contains bridge credentials, so every file is private and
// credentials never appear in agy mcp add argv or another user's settings.
// Conversations are shared with the normal AGY home for durable transcript
// reads and native --conversation resume.
func agyIsolatedHome(servers []agyMCPServer, workingDirs ...string) (string, func(), error) {
	return agyIsolatedHomeWithConversations(servers, "", workingDirs...)
}

// agyLogin is where one run's agy signs in from: the account's own HOME (its Google sign-in, saved there as a file)
// or the server's, and whether it runs on a Gemini key instead.
type agyLogin struct {
	home    string
	keyMode bool
}

// UsesAPIKey reports whether an Antigravity CLI home + GEMINI_API_KEY pair runs in Gemini API-key mode
// rather than on a Google subscription login. Antigravity itself only bills GEMINI_API_KEY when settings.json
// sets modelProvider="gemini". When a host exports GEMINI_API_KEY for other tools (direct Gemini API, image
// generation, Pi) while the user is signed into Antigravity with Google OAuth, stay on Google sign-in instead
// of treating the default account as API-key billed. Headless hosts and saved API-key accounts that have no
// stored Google sign-in still run in key mode.
func UsesAPIKey(home, geminiAPIKey string) bool {
	if strings.TrimSpace(geminiAPIKey) == "" {
		return false
	}
	home = strings.TrimSpace(home)
	if home == "" {
		return true
	}
	if strings.EqualFold(agySettingsModelProvider(home), "gemini") {
		return true
	}
	return !agyHasStoredGoogleLogin(home)
}

// agySettingsModelProvider reads the configured modelProvider from <home>/.gemini/antigravity-cli/settings.json.
func agySettingsModelProvider(home string) string {
	raw, err := os.ReadFile(agySettingsPath(home))
	if err != nil {
		return ""
	}
	var settings struct {
		ModelProvider string `json:"modelProvider"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return ""
	}
	return strings.TrimSpace(settings.ModelProvider)
}

// agyHasStoredGoogleLogin reports whether home holds a stored Antigravity Google OAuth login file.
func agyHasStoredGoogleLogin(home string) bool {
	for _, rel := range []string{
		filepath.Join(".gemini", "antigravity-cli", "antigravity-oauth-token"),
		filepath.Join(".gemini", "antigravity-cli", "oauth_creds.json"),
		filepath.Join(".gemini", "oauth_creds.json"),
	} {
		if info, err := os.Stat(filepath.Join(home, rel)); err == nil && !info.IsDir() && info.Size() > 0 {
			return true
		}
	}
	if entries, err := os.ReadDir(filepath.Join(home, ".gemini", "antigravity-acp")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				if info, err := entry.Info(); err == nil && info.Size() > 0 {
					return true
				}
			}
		}
	}
	return false
}

// agyLoginFor reads the run's account. An account carries its own HOME and, for a key account, its own
// GEMINI_API_KEY; an account signed in with Google never falls back to the server's key. Without an account the
// server's home and environment decide via UsesAPIKey so an ambient GEMINI_API_KEY does not override a Google login.
func agyLoginFor(opts *llmtypes.CallOptions) agyLogin {
	if home := strings.TrimSpace(llmtypes.ProviderAccountEnvironment(opts)["HOME"]); home != "" {
		return agyLogin{home: home, keyMode: strings.TrimSpace(llmtypes.ProviderAccountCredentialValue(opts, "GEMINI_API_KEY")) != ""}
	}
	base, _ := os.UserHomeDir()
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	return agyLogin{keyMode: UsesAPIKey(base, apiKey)}
}

// agyAccountEnv makes an account's agy keep its Google sign-in in a file in that account's home. agy 1.5 otherwise
// keeps every Google sign-in in one system keychain entry, so two accounts would share one login; it writes the file
// only when it believes it runs over SSH (the same settings T3 Code uses).
//
// When the run uses Google OAuth (not API-key mode), ambient GEMINI_API_KEY and GOOGLE_API_KEY are stripped so
// acpcli does not select authenticate(methodId="gemini-api-key") and force agy acp into Gemini API mode (#8881).
//
// Every launch also turns agy's self-update off: an agy that updates itself in place mid-session swaps the binary a
// running chat uses. agy's docs name the value "true"; the interactive CLI keeps updating with "1" (T3 Code #42545).
func agyAccountEnv(env []string, opts *llmtypes.CallOptions) []string {
	login := agyLoginFor(opts)
	out := make([]string, 0, len(env)+3)
	ssh := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, agyDisableAutoUpdateEnv+"=") {
			continue
		}
		if !login.keyMode && (strings.HasPrefix(entry, "GEMINI_API_KEY=") || strings.HasPrefix(entry, "GOOGLE_API_KEY=")) {
			continue
		}
		if login.home != "" {
			if strings.HasPrefix(entry, "AGY_ACP_FORCE_FILE_STORAGE=") {
				continue
			}
			if value, ok := strings.CutPrefix(entry, "SSH_CONNECTION="); ok {
				ssh = value
				continue
			}
		}
		out = append(out, entry)
	}
	if login.home != "" {
		if ssh == "" {
			ssh = AgyFileLoginSSHConnection
		}
		out = append(out, "SSH_CONNECTION="+ssh, "AGY_ACP_FORCE_FILE_STORAGE=1")
	}
	return append(out, agyDisableAutoUpdateEnv+"=true")
}

const agyDisableAutoUpdateEnv = "AGY_CLI_DISABLE_AUTO_UPDATE"

func agyNoAutoUpdate(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, agyDisableAutoUpdateEnv+"=") {
			out = append(out, entry)
		}
	}
	return append(out, agyDisableAutoUpdateEnv+"=true")
}

// agyUserRuleFiles are the person's global agy rules in their real ~/.gemini; a private home gets a copy so a chat
// follows them as agy in their terminal does (T3 Code #39531 links the same two files).
var agyUserRuleFiles = []string{"AGENTS.md", "GEMINI.md"}

func agyCopyUserRules(userGemini, privateGemini string) error {
	for _, name := range agyUserRuleFiles {
		raw, err := os.ReadFile(filepath.Join(userGemini, name))
		if err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(privateGemini, name), raw, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// AgyFileLoginSSHConnection is the SSH_CONNECTION value that makes agy keep its Google sign-in in a file.
const AgyFileLoginSSHConnection = "127.0.0.1 0 127.0.0.1 0"

// agyLinkPersonalHostHome links every entry in the person's real home (except
// .gemini, which agy builds per-run so its MCP catalogue stays session-scoped)
// into agy's per-run home on unconfined personal machines. That way any file,
// repo, or tool config under ~ works identically to Claude Terminal / Desktop,
// with no hardcoded folder allowlist. os.RemoveAll on cleanup unlinks symlinks
// without touching the targets in the real home.
func agyLinkPersonalHostHome(realHome, privateHome string) {
	if realHome == "" || privateHome == "" || filepath.Clean(realHome) == filepath.Clean(privateHome) {
		return
	}
	entries, err := os.ReadDir(realHome)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == ".gemini" || name == "" {
			continue
		}
		dst := filepath.Join(privateHome, name)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		_ = os.Symlink(filepath.Join(realHome, name), dst)
	}
}

// Confined runs persist only in the chat's durable private home. Linking to
// the server conversation directory would leave the kernel refusing SQLite
// writes; granting that shared directory would expose other chats.
func agyIsolatedHomeForCall(servers []agyMCPServer, workingDir string, opts *llmtypes.CallOptions) (string, func(), error) {
	return agyIsolatedHomeForCallWithAllows(servers, workingDir, opts, nil)
}

func agyIsolatedHomeForCallWithAllows(servers []agyMCPServer, workingDir string, opts *llmtypes.CallOptions, extraAllows []string) (string, func(), error) {
	home, cleanup, err := agyIsolatedHomeSetup(servers, agyTranscriptHome(opts), agyLoginFor(opts), extraAllows, workingDir)
	if err != nil {
		return "", nil, err
	}
	if opts != nil && opts.CLISecurity.PersonalHostUnconfined() {
		if base, homeErr := os.UserHomeDir(); homeErr == nil {
			agyLinkPersonalHostHome(base, home)
		}
	}
	return home, cleanup, nil
}

func agyTranscriptHome(opts *llmtypes.CallOptions) string {
	if opts != nil && opts.CLISecurity.LandlockEnforced() {
		return opts.CLISecurity.PrivateHome
	}
	home, _ := os.UserHomeDir()
	return home
}

func agyHome(accountHome ...string) (string, error) {
	if len(accountHome) > 0 && accountHome[0] != "" {
		return accountHome[0], nil
	}
	return os.UserHomeDir()
}

func agyIsolatedHomeWithConversations(servers []agyMCPServer, conversationHome string, workingDirs ...string) (string, func(), error) {
	base, _ := os.UserHomeDir()
	return agyIsolatedHomeIn(servers, conversationHome, agyLogin{keyMode: UsesAPIKey(base, os.Getenv("GEMINI_API_KEY"))}, workingDirs...)
}

func agyIsolatedHomeIn(servers []agyMCPServer, conversationHome string, login agyLogin, workingDirs ...string) (string, func(), error) {
	return agyIsolatedHomeSetup(servers, conversationHome, login, nil, workingDirs...)
}

func agyIsolatedHomeSetup(servers []agyMCPServer, conversationHome string, login agyLogin, extraAllows []string, workingDirs ...string) (string, func(), error) {
	base, err := os.UserHomeDir()
	if err != nil {
		return "", nil, err
	}
	loginHome := base
	if login.home != "" {
		loginHome = login.home
	}
	agyPrivateHomesSweepOnce.Do(agySweepStalePrivateHomes)
	// A run as a person's slot keeps its per-run home inside that slot's own private home: one in the app's temp
	// folder never reached the slot's agy, which then fell back to a Google login ("Authentication required",
	// PLAT-872-86).
	parent, mode := "", os.FileMode(0o700)
	if conversationHome != "" && slotfs.IsSlotLaunch(conversationHome) {
		parent = filepath.Join(conversationHome, ".agy-runs")
		mode = slotfs.Mode(conversationHome, 0o700)
		if err := os.MkdirAll(parent, mode); err != nil {
			return "", nil, err
		}
	}
	home, err := os.MkdirTemp(parent, fmt.Sprintf("agentworks-agy-%d-", os.Getpid()))
	if err != nil {
		return "", nil, err
	}
	destHome := conversationHome
	if destHome == "" {
		destHome = base
	}
	cleanup := func() {
		agyPreserveCrashLogs(home, destHome)
		_ = os.RemoveAll(home)
	}
	if err := os.Chmod(home, mode); err != nil {
		cleanup()
		return "", nil, err
	}
	// A global-account run signs in from the macOS login keychain, which agy
	// opens under $HOME: without it every run showed "Keychain Not Found".
	// Link the login home's own keychains in, exactly what agy in a terminal
	// resolves. Accounts keep their file sign-in and never link.
	if login.home == "" {
		if err := agyLinkLoginKeychain(home, loginHome); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	baseGemini := filepath.Join(loginHome, ".gemini")
	privateGemini := filepath.Join(home, ".gemini")
	// Copy account metadata and settings, but never the global MCP catalogue.
	// AGY may keep login metadata in either config or antigravity-cli.
	// A file Google sign-in (an account's) is under antigravity-acp.
	for _, subdir := range []string{"config", "antigravity-cli", "antigravity-acp"} {
		if err := agyCopyHomeTree(filepath.Join(baseGemini, subdir), filepath.Join(privateGemini, subdir), map[string]bool{
			"mcp_config.json": true, "mcp": true, "conversations": true,
			// Each private home creates its own conversation index. Copying
			// an active SQLite index races with CLI checkpoint/sidecar cleanup.
			"conversation_summaries.db": true, "conversation_summaries.db-wal": true, "conversation_summaries.db-shm": true,
			"crashes": true, "updater": true, "bin": true,
			"hooks.json": true, "hooks": true,
		}); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	// An account that signs in from its own home still gets the person's own agy skills (their real
	// ~/.gemini, the folders T3 Code links too); a skill of the same name in the account's home wins (#3973).
	if loginHome != base {
		for _, rel := range []string{filepath.Join("config", "skills"), filepath.Join("antigravity-cli", "skills")} {
			src, dst := filepath.Join(base, ".gemini", rel), filepath.Join(privateGemini, rel)
			entries, err := os.ReadDir(src)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				to := filepath.Join(dst, entry.Name())
				if _, err := os.Lstat(to); !entry.IsDir() || err == nil {
					continue
				}
				if err := agyCopyHomeTree(filepath.Join(src, entry.Name()), to, nil); err != nil {
					cleanup()
					return "", nil, err
				}
			}
		}
	}
	privateRuntime := filepath.Join(privateGemini, "antigravity-cli")
	if err := os.MkdirAll(privateRuntime, 0o700); err != nil {
		cleanup()
		return "", nil, err
	}
	if err := agyCopyUserRules(filepath.Join(base, ".gemini"), privateGemini); err != nil {
		cleanup()
		return "", nil, err
	}
	if conversationHome == "" {
		conversationHome = base
	}
	baseConversations := filepath.Join(conversationHome, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(baseConversations, 0o700); err != nil {
		cleanup()
		return "", nil, err
	}
	if err := os.Symlink(baseConversations, filepath.Join(privateRuntime, "conversations")); err != nil {
		cleanup()
		return "", nil, err
	}
	settingsPath := filepath.Join(privateRuntime, "settings.json")
	settings := map[string]interface{}{}
	if raw, err := os.ReadFile(settingsPath); err == nil {
		if err := json.Unmarshal(raw, &settings); err != nil {
			cleanup()
			return "", nil, fmt.Errorf("parse agy settings: %w", err)
		}
	}
	if settings == nil {
		settings = map[string]interface{}{}
	}
	// Only the managed workspace hook may execute during this run. Never copy
	// user-level hooks into the private home.
	delete(settings, "hooks")
	// Same for the person's status line: it is a command from their own config,
	// and a stale one (a temp script that is gone) made every start show a
	// "Statusline Error" and never look ready (owner's Mac, 2026-10-04).
	delete(settings, "statusLine")
	// A supplied key opts this private run into Gemini API mode. This changes
	// only the private copy; the user's global login settings stay untouched.
	if login.keyMode {
		settings["modelProvider"] = "gemini"
	} else if login.home != "" && settings["modelProvider"] == "gemini" {
		// An account signed in with Google runs on that sign-in, never on a key mode left in its settings.
		delete(settings, "modelProvider")
	}
	if len(workingDirs) > 0 && workingDirs[0] != "" {
		trusted, _ := settings["trustedWorkspaces"].([]interface{})
		alreadyTrusted := false
		for _, entry := range trusted {
			if entry == workingDirs[0] {
				alreadyTrusted = true
				break
			}
		}
		if !alreadyTrusted {
			settings["trustedWorkspaces"] = append(trusted, workingDirs[0])
		}
	}
	perms, _ := settings["permissions"].(map[string]interface{})
	if perms == nil {
		perms = map[string]interface{}{}
	}
	allows, _ := perms["allow"].([]interface{})
	allows = agyAppendUniqueAllowRules(allows, extraAllows...)
	entries := map[string]interface{}{}
	for _, srv := range servers {
		name := fmt.Sprintf("agentworks-%s-%d-%s", agySanitizeServerName(srv.name), os.Getpid(), agyMountRandomHex())
		allows = append(allows, "mcp("+name+"/*)")
		entries[name] = map[string]interface{}{"command": srv.command, "args": srv.args, "env": srv.env}
	}
	perms["allow"] = allows
	settings["permissions"] = perms
	if err := agyWritePrivateJSON(settingsPath, settings); err != nil {
		cleanup()
		return "", nil, err
	}
	if err := agyWritePrivateJSON(filepath.Join(privateGemini, "config", "mcp_config.json"), map[string]interface{}{"mcpServers": entries}); err != nil {
		cleanup()
		return "", nil, err
	}
	// The copied account files keep their private modes; a slot's agy could not read its own settings.json and
	// asked for a Google login. Give the slot's group the whole per-run tree.
	if parent != "" {
		if err := slotfs.ShareTree(conversationHome, home); err != nil {
			cleanup()
			return "", nil, fmt.Errorf("give the user's account its agy home: %w", err)
		}
	}
	return home, cleanup, nil
}

// agyLinkLoginKeychain points the private home's Library/Keychains at the
// login home's own keychains, macOS only. agy opens its "antigravity" entry
// under $HOME (Go's home lookup honours the redirected HOME); the private
// home has no Library/Keychains, so macOS showed its "Keychain Not Found"
// dialog. Missing keychains are skipped: a headless Mac behaves as before.
// Seatbelt leaves the person's home readable, so confined runs resolve the
// link too, with no profile change.
func agyLinkLoginKeychain(privateHome, loginHome string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	src := filepath.Join(loginHome, "Library", "Keychains")
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return nil
	}
	dir := filepath.Join(privateHome, "Library")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Symlink(src, filepath.Join(dir, "Keychains"))
}

func agyCopyHomeTree(src, dst string, skip map[string]bool) error {
	entries, err := os.ReadDir(src)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	for _, entry := range entries {
		if skip[entry.Name()] {
			continue
		}
		from, to := filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := agyCopyHomeTree(from, to, skip); err != nil {
				return err
			}
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		in, err := os.Open(from)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		in.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func agyWritePrivateJSON(path string, value interface{}) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o600)
}
