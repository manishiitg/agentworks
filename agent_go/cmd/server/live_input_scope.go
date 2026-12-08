package server

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/chathistory"
)

// A retained coding CLI applies its environment once, at launch, and messages
// typed into it while it lives never pass through turn setup, where a changed
// secret would relaunch it. So a rotated workflow secret stayed old for as
// long as people kept talking to the live CLI (PLAT-658). These counters let
// live delivery see that the secrets a session launched with have changed.
var (
	secretScopeMu          sync.Mutex
	workflowSecretVersions = map[string]uint64{}
	sessionSecretScopes    = map[string]sessionSecretScope{}
	sessionRetainedSecrets = map[string]retainedSecretState{}
	secretMutationVersion  atomic.Uint64
)

type sessionSecretScope struct {
	path    string
	version uint64
}

// retainedSecretState records metadata (never secret values) about the SECRET_*
// shell environment already applied to a live retained session so subsequent
// retained turns can skip redundant remote Vault round-trips when neither the
// selection nor local/connection state changed (#6305).
type retainedSecretState struct {
	fingerprint     string
	mutationVersion uint64
	hasRemoteSecret bool
	resolvedAt      time.Time
}

func markSecretStateChanged() {
	secretMutationVersion.Add(1)
}

func currentSecretMutationVersion() uint64 {
	return secretMutationVersion.Load()
}

func recordSessionRetainedSecretState(sessionID, fingerprint string, mutationVersion uint64, hasRemoteSecret bool, resolvedAt time.Time) {
	if sessionID == "" {
		return
	}
	if resolvedAt.IsZero() {
		resolvedAt = time.Now()
	}
	secretScopeMu.Lock()
	sessionRetainedSecrets[sessionID] = retainedSecretState{
		fingerprint:     fingerprint,
		mutationVersion: mutationVersion,
		hasRemoteSecret: hasRemoteSecret,
		resolvedAt:      resolvedAt,
	}
	secretScopeMu.Unlock()
}

func clearSessionRetainedSecretState(sessionID string) {
	if sessionID == "" {
		return
	}
	secretScopeMu.Lock()
	delete(sessionRetainedSecrets, sessionID)
	secretScopeMu.Unlock()
}

func resetRetainedSecretStatesForTest() {
	secretScopeMu.Lock()
	sessionRetainedSecrets = map[string]retainedSecretState{}
	secretScopeMu.Unlock()
}

// canReuseSessionRetainedSecrets reports whether sessionID's already-applied
// SECRET_* shell env can be reused without re-fetching secrets on a retained
// turn. Any session that actually holds a remote Vault secret still revalidates
// synchronously once serverVaultSecretFresh (30s) elapses (#5996).
func canReuseSessionRetainedSecrets(sessionID, fingerprint string, now time.Time) (bool, bool, int64, string) {
	if sessionID == "" || fingerprint == "" {
		return false, false, 0, "no_state"
	}
	curVersion := currentSecretMutationVersion()
	secretScopeMu.Lock()
	state, ok := sessionRetainedSecrets[sessionID]
	secretScopeMu.Unlock()
	if !ok {
		return false, false, 0, "no_state"
	}
	ageMS := now.Sub(state.resolvedAt).Milliseconds()
	if ageMS < 0 {
		ageMS = 0
	}
	if state.fingerprint != fingerprint {
		return false, state.hasRemoteSecret, ageMS, "selection_changed"
	}
	if state.mutationVersion != curVersion {
		return false, state.hasRemoteSecret, ageMS, "secrets_mutated"
	}
	if state.hasRemoteSecret && now.Sub(state.resolvedAt) >= serverVaultSecretFresh {
		return false, true, ageMS, "remote_ttl_expired"
	}
	return true, state.hasRemoteSecret, ageMS, "unchanged"
}

func secretScopeKey(workspacePath string) string {
	if normalized, err := chathistory.NormalizeWorkflowSecretPath(workspacePath); err == nil {
		return normalized
	}
	return workspacePath
}

func markWorkflowSecretsChanged(workspacePath string) {
	key := secretScopeKey(workspacePath)
	secretScopeMu.Lock()
	workflowSecretVersions[key]++
	secretScopeMu.Unlock()
	markSecretStateChanged()
}

// recordSessionSecretScope notes, at turn setup, which workflow's secrets the
// session's CLI is launched or reused with. An empty path clears it.
func recordSessionSecretScope(sessionID, workspacePath string) {
	if sessionID == "" {
		return
	}
	secretScopeMu.Lock()
	defer secretScopeMu.Unlock()
	if workspacePath == "" {
		delete(sessionSecretScopes, sessionID)
		return
	}
	key := secretScopeKey(workspacePath)
	sessionSecretScopes[sessionID] = sessionSecretScope{path: key, version: workflowSecretVersions[key]}
}

func sessionSecretsChanged(sessionID string) bool {
	secretScopeMu.Lock()
	defer secretScopeMu.Unlock()
	scope, ok := sessionSecretScopes[sessionID]
	return ok && workflowSecretVersions[scope.path] != scope.version
}
