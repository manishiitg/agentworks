package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	mcpagent "github.com/manishiitg/mcpagent/agent"
)

// A coding CLI's shell reads a secret's current value with `mcpbridge secret NAME` (owner, 5 Nov, the decisions log):
// SECRET_* is copied into a program when it starts, so a secret added or changed while a chat runs never reached it.
// The read answers from the same selection the launch uses, re-read now: a turn that gets no SECRET_* gets nothing
// here (Run turns, a profile with secrets turned off), a Team member gets the owner's lent secrets, and the same plain
// name wins as in the environment. The value goes only to the caller and is never logged.

type sessionSecretSource struct {
	User          string
	Session       string    // the session this was recorded for: Vault lending follows the project owner (turnSecretsOwner)
	Folder        string    // req.SelectedFolder: whose project secrets and lent Vault apply (projectSecretsOwner)
	WorkspacePath string    // req.secretsWorkspacePath: where this turn's selected secrets are stored
	ProfileID     string    // a product profile's ID for a Crew chat
	CrewProfile   bool      // a Crew/product chat: its selection lives in the product manifest
	RunMode       bool      // crewAskOnly: no secrets at all
	Disabled      bool      // the profile turned secrets off
	Globals       *[]string // the launch's global selection, used when the current one cannot be read
}

var sessionSecretSources sync.Map

// recordSessionSecretSource notes, where a turn builds its CLI's SECRET_* environment, how to resolve it again.
func recordSessionSecretSource(sessionID string, source sessionSecretSource) {
	if strings.TrimSpace(sessionID) != "" {
		source.Session = sessionID
		sessionSecretSources.Store(sessionID, source)
	}
}

type resolvedSecret = struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// currentSessionSecrets re-reads the session's secret selection now, the same way the launch built SECRET_*.
func (api *StreamingAPI) currentSessionSecrets(ctx context.Context, source sessionSecretSource) []resolvedSecret {
	if source.RunMode || source.Disabled {
		return nil
	}
	ctx = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: source.User, Username: source.User})
	globals := source.Globals
	path := strings.TrimSpace(source.WorkspacePath)
	if source.CrewProfile {
		if project := serverCrewForPath(source.Folder); project != "" {
			names := api.crewVaultSecretNames(ctx, project)
			globals = &names
		} else {
			selected, err := productSelectedGlobalSecrets(ctx, source.ProfileID, source.Folder)
			if err != nil {
				return nil
			}
			globals = selected
		}
	} else if caps, found, err := LoadManifestForExecution(ctx, path); path != "" && err == nil && found {
		if caps.SelectedGlobalSecretNames != nil {
			globals = caps.SelectedGlobalSecretNames
		}
	}

	merged := api.mergeGlobalSecretsFor(ctx, api.turnSecretsOwner(source.Session, source.User, source.Folder), globals)
	// Parity with turnSelectedSecretEnv (#4165, #4966): on an active owner-eligible turn in an online project,
	// `mcpbridge secret NAME` also resolves the acting person's own personal Vault keys (Crew vault wins on clash).
	// Blocked turns (teammate/User asks, bots, webhooks, workflows, Run turns) clear ownChatTurns on turn start.
	if source.Session != "" && ownChatTurnPerson(source.Session) == source.User {
		merged = api.withOwnChatKeys(context.Background(), source.User, source.Folder, true, merged)
	}
	// On the Mac, fetched again from the Crew's company server on every read, like the launch.
	return api.addServerVaultSecrets(ctx, source.User, source.Folder, merged, globals)
}

// sessionSecretsResolver is how the read resolves a session's secrets (replaced in tests only).
var sessionSecretsResolver = (*StreamingAPI).currentSessionSecrets

var secretNamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)

// handleSessionSecretRead answers `mcpbridge secret NAME` for the session its own bridge token names.
func (api *StreamingAPI) handleSessionSecretRead(w http.ResponseWriter, r *http.Request) {
	reply := func(status int, body map[string]string) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	// Only the chat's own read-only token ("<session>#secret-read", minted for its shell): the process-wide token and
	// the bridge's tool token never read a secret, and the read-only token reaches no tool route.
	tokenSession, ok := common.VerifyBridgeToken(strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
	sessionID, readOnly := strings.CutSuffix(tokenSession, mcpagent.SecretReadTokenSuffix)
	if !ok || !readOnly || sessionID == "" {
		reply(http.StatusUnauthorized, map[string]string{"error": "this needs the chat's own secret-read token"})
		return
	}
	// The token lives with the chat's reply: only while a turn runs in it, and never once it is a Run turn.
	if !api.sessionTurnRunning(sessionID) {
		log.Printf("[SECRET_READ] session=%s result=refused reason=no_running_turn", sessionID)
		reply(http.StatusForbidden, map[string]string{"error": "secrets can be read only while this chat's reply is running"})
		return
	}
	if cfg := common.GetSessionShellConfig(sessionID); cfg != nil && cfg.CrewAskReadOnly {
		log.Printf("[SECRET_READ] session=%s result=refused reason=run_turn", sessionID)
		reply(http.StatusForbidden, map[string]string{"error": "this chat gets no secrets"})
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || !secretNamePattern.MatchString(strings.TrimPrefix(strings.TrimSpace(in.Name), "SECRET_")) {
		reply(http.StatusBadRequest, map[string]string{"error": "give a secret name, for example GITHUB_TOKEN"})
		return
	}
	name := strings.TrimPrefix(strings.TrimSpace(in.Name), "SECRET_")
	raw, found := sessionSecretSources.Load(sessionID)
	if !found {
		log.Printf("[SECRET_READ] session=%s secret=%s result=not_found reason=no_turn", sessionID, name)
		reply(http.StatusNotFound, map[string]string{"error": "this chat has no secrets set up yet"})
		return
	}
	source := raw.(sessionSecretSource)
	if source.RunMode || source.Disabled {
		log.Printf("[SECRET_READ] session=%s secret=%s result=refused reason=no_secrets_for_this_turn", sessionID, name)
		reply(http.StatusForbidden, map[string]string{"error": "this chat gets no secrets"})
		return
	}
	misses := serverVaultSecretMisses{}
	for _, secret := range sessionSecretsResolver(api, context.WithValue(r.Context(), serverVaultSecretMissKey{}, misses), source) {
		if secret.Name == name && secret.Value != "" {
			log.Printf("[SECRET_READ] session=%s secret=%s result=ok", sessionID, name)
			reply(http.StatusOK, map[string]string{"value": secret.Value})
			return
		}
	}
	if reason := misses[name]; reason != "" {
		log.Printf("[SECRET_READ] session=%s secret=%s result=not_found reason=company_server", sessionID, name)
		reply(http.StatusServiceUnavailable, map[string]string{"error": reason})
		return
	}
	log.Printf("[SECRET_READ] session=%s secret=%s result=not_found", sessionID, name)
	reply(http.StatusNotFound, map[string]string{"error": name + " isn't selected for this chat. Add it to this project's secrets in Vault, or ask the project's owner to lend it."})
}

// secretsTurnDisabled: the profile turned secrets off for its turns.
func secretsTurnDisabled(profile *resolvedAgentProfile) bool {
	return profile != nil && profile.Definition.Runtime.Capabilities.Secrets == agentprofiles.CapabilityDisabled
}

func (api *StreamingAPI) resolveTurnSecretSelection(
	ctx context.Context,
	sessionID string,
	req QueryRequest,
	resolvedProfile *resolvedAgentProfile,
) *[]string {
	selection := req.SelectedGlobalSecrets
	if selection == nil && resolvedProfile == nil {
		folder := strings.TrimSpace(req.SelectedFolder)
		if folder == "" {
			if active, _ := api.getActiveSession(sessionID); active != nil {
				folder = strings.TrimSpace(active.WorkspacePath)
			}
		}
		if strings.HasPrefix(folder, "Workflow/") {
			if caps, found, err := LoadManifestForExecution(ctx, folder); err == nil && found && caps.SelectedGlobalSecretNames != nil {
				selection = caps.SelectedGlobalSecretNames
			}
		}
	}
	return selection
}

// turnSecretSelectionFingerprint builds a stable, network-free key describing
// every input that determines a turn's SECRET_* environment (#6305).
func (api *StreamingAPI) turnSecretSelectionFingerprint(
	ctx context.Context,
	sessionID, currentUserID string,
	req QueryRequest,
	resolvedProfile *resolvedAgentProfile,
	crewAskOnly bool,
) (string, *[]string) {
	disabled := crewAskOnly || secretsTurnDisabled(resolvedProfile)
	if disabled {
		return "disabled:" + strconv.FormatBool(crewAskOnly) + ":" + strconv.FormatBool(secretsTurnDisabled(resolvedProfile)), nil
	}
	selection := api.resolveTurnSecretSelection(ctx, sessionID, req, resolvedProfile)
	owner := api.turnSecretsOwner(sessionID, currentUserID, req.SelectedFolder)
	ownVault := personOwnVaultTurn(ctx, req, sessionID, crewAskOnly)
	var b strings.Builder
	b.WriteString("owner=")
	b.WriteString(owner)
	b.WriteString("|user=")
	b.WriteString(currentUserID)
	b.WriteString("|folder=")
	b.WriteString(strings.TrimSpace(req.SelectedFolder))
	b.WriteString("|own=")
	b.WriteString(strconv.FormatBool(ownVault))
	b.WriteString("|sel=")
	if selection == nil {
		b.WriteString("<nil>")
	} else {
		names := make([]string, 0, len(*selection))
		for _, n := range *selection {
			if trimmed := strings.TrimSpace(n); trimmed != "" {
				names = append(names, trimmed)
			}
		}
		sort.Strings(names)
		b.WriteString(strings.Join(names, ","))
	}
	return b.String(), selection
}

// turnSelectedSecretEnv returns this turn's SECRET_* environment map under the
// same selection and access rules used for shell execution (empty on Run/Ask
// turns or when the profile disables secrets).
func (api *StreamingAPI) turnSelectedSecretEnv(
	ctx context.Context,
	sessionID, currentUserID string,
	req QueryRequest,
	resolvedProfile *resolvedAgentProfile,
	crewAskOnly bool,
	serverVaultRound context.Context,
) map[string]string {
	out, _ := api.turnSelectedSecretEnvWithMeta(ctx, sessionID, currentUserID, req, resolvedProfile, crewAskOnly, serverVaultRound)
	return out
}

// turnSelectedSecretEnvWithMeta resolves this turn's SECRET_* env map and
// reports whether any secret value came from the remote company server Vault.
func (api *StreamingAPI) turnSelectedSecretEnvWithMeta(
	ctx context.Context,
	sessionID, currentUserID string,
	req QueryRequest,
	resolvedProfile *resolvedAgentProfile,
	crewAskOnly bool,
	serverVaultRound context.Context,
) (map[string]string, bool) {
	if crewAskOnly || secretsTurnDisabled(resolvedProfile) {
		return map[string]string{}, false
	}
	selection := api.resolveTurnSecretSelection(ctx, sessionID, req, resolvedProfile)
	if serverVaultRound == nil {
		serverVaultRound = withServerVaultSecretRound(context.Background())
	}
	secrets := api.mergeGlobalSecretsFor(context.Background(), api.turnSecretsOwner(sessionID, currentUserID, req.SelectedFolder), selection)
	secrets = api.withOwnChatKeys(context.Background(), currentUserID, req.SelectedFolder, personOwnVaultTurn(ctx, req, sessionID, crewAskOnly), secrets)
	localCount := len(secrets)
	secrets = api.addServerVaultSecrets(serverVaultRound, currentUserID, req.SelectedFolder, secrets, selection)
	hasRemote := len(secrets) > localCount
	out := make(map[string]string, len(secrets))
	for _, s := range secrets {
		out["SECRET_"+s.Name] = s.Value
	}
	return out, hasRemote
}

// secretReadFile is where a chat's CLI shell finds what `mcpbridge secret NAME` needs: <its private HOME>/.agentworks/
// secret-read. The private home is per chat session (cliruntime digest of user, project, session, provider), and a
// session runs one turn at a time, so the file is that chat's alone. Rewritten at every turn start: the token rotates
// hourly, and the route answers only while the turn runs, so a file left after a turn reads nothing.
const secretReadFileName = ".agentworks/secret-read"

// secretReadCommand is the command the skill names: ~/.agentworks/bin/mcpbridge secret NAME.
const secretReadCommand = ".agentworks/bin/mcpbridge"

func (api *StreamingAPI) writeSecretReadFile(sessionID, home string) {
	token := common.BridgeTokenForSession(sessionID + mcpagent.SecretReadTokenSuffix)
	if strings.TrimSpace(home) == "" || token == "" {
		return
	}
	body, _ := json.Marshal(map[string]string{"url": strings.TrimRight(api.GetAPIURL(), "/"), "session": sessionID, "token": token})
	path := filepath.Join(home, secretReadFileName)
	// The home's folders are setgid to the person's slot group: 0640 lets that slot (and no one else) read it.
	if err := os.MkdirAll(filepath.Dir(path), 0o2770); err != nil {
		log.Printf("[SECRET_READ] file session=%s result=failed reason=%q", sessionID, err.Error())
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o640); err != nil || os.Rename(tmp, path) != nil {
		_ = os.Remove(tmp)
		log.Printf("[SECRET_READ] file session=%s result=failed reason=write", sessionID)
		return
	}
	// The shell finds the command at a fixed place in its own home: ~/.agentworks/bin/mcpbridge.
	bridge := strings.TrimSpace(os.Getenv("MCP_BRIDGE_BINARY"))
	if bridge == "" {
		bridge, _ = exec.LookPath("mcpbridge")
	}
	link := filepath.Join(home, secretReadCommand)
	if current, err := os.Readlink(link); bridge != "" && current != bridge {
		_ = os.MkdirAll(filepath.Dir(link), 0o2770)
		_ = os.Remove(link)
		if err = os.Symlink(bridge, link); err != nil {
			log.Printf("[SECRET_READ] file session=%s result=failed reason=command_link", sessionID)
			return
		}
	}
	log.Printf("[SECRET_READ] file session=%s result=written command=%t", sessionID, bridge != "")
}
