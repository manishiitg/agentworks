package server

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

// personalSlackPreferences stores a person's all-projects default Slack workspace
// and any per-project override or off choice (#7447). Stored under the person's
// own preferences folder alongside replies.json so it never mixes with teammates.
type personalSlackPreferences struct {
	// DefaultConnectionID is the user's chosen all-projects default Slack workspace ID.
	// Empty means the first connected workspace from ownVaultSlacks.
	DefaultConnectionID string `json:"default_connection_id,omitempty"`
	// ProjectOverrides maps normalized workspace root -> connectionID, or personalSlackProjectOff ("off").
	ProjectOverrides map[string]string `json:"project_overrides,omitempty"`
}

const personalSlackProjectOff = "off"

var personalSlackPreferencesMu sync.Mutex

func personalSlackPreferencesPath(user string) string {
	return filepath.ToSlash(filepath.Join(workspaceref.PhysicalPath(user, "preferences"), "slack.json"))
}

func normalizeSlackProjectRoot(workspace string) string {
	return strings.Trim(strings.TrimSpace(workspace), "/")
}

func loadPersonalSlackPreferences(ctx context.Context, user string) personalSlackPreferences {
	user = strings.TrimSpace(user)
	if user == "" {
		return personalSlackPreferences{}
	}
	raw, exists, err := readFileFromWorkspace(ctx, personalSlackPreferencesPath(user))
	if err != nil || !exists {
		return personalSlackPreferences{}
	}
	var pref personalSlackPreferences
	if json.Unmarshal([]byte(raw), &pref) != nil {
		return personalSlackPreferences{}
	}
	pref.DefaultConnectionID = strings.TrimSpace(pref.DefaultConnectionID)
	return pref
}

func updatePersonalSlackPreferences(ctx context.Context, user string, mutate func(pref *personalSlackPreferences)) (personalSlackPreferences, error) {
	user = strings.TrimSpace(user)
	personalSlackPreferencesMu.Lock()
	defer personalSlackPreferencesMu.Unlock()
	pref := loadPersonalSlackPreferences(ctx, user)
	mutate(&pref)
	if len(pref.ProjectOverrides) == 0 {
		pref.ProjectOverrides = nil
	}
	raw, _ := json.Marshal(pref)
	if err := writeRawFileToWorkspace(ctx, personalSlackPreferencesPath(user), string(raw)); err != nil {
		return pref, err
	}
	return pref, nil
}

// personalSlackDefaultID picks user's all-projects default Slack workspace from ownSlacks:
// saved DefaultConnectionID if still present & active, else the first active workspace.
func personalSlackDefaultID(pref personalSlackPreferences, ownSlacks []personalSlackConnection) string {
	if pref.DefaultConnectionID != "" {
		for _, c := range ownSlacks {
			if c.ID == pref.DefaultConnectionID && c.Status == "active" {
				return c.ID
			}
		}
	}
	for _, c := range ownSlacks {
		if c.Status == "active" {
			return c.ID
		}
	}
	return ""
}

// resolvePersonalSlackForProject resolves which of user's own Slack workspaces is active for workspace (#7447):
//   - activeID: active workspace ID ("" if off or none connected)
//   - defaultID: user's all-projects default workspace ID
//   - isOverride: true when this project explicitly overrides defaultID with another workspace
//   - isOff: true when user turned Slack off in this project
func resolvePersonalSlackForProject(ctx context.Context, user, workspace string, explicitServers []string, chosenOnly bool, ownSlacks []personalSlackConnection) (activeID, defaultID string, isOverride, isOff bool) {
	pref := loadPersonalSlackPreferences(ctx, user)
	defaultID = personalSlackDefaultID(pref, ownSlacks)
	root := normalizeSlackProjectRoot(workspace)
	if root == "" {
		return defaultID, defaultID, false, false
	}
	activeSet := map[string]bool{}
	for _, c := range ownSlacks {
		if c.Status == "active" {
			activeSet[c.ID] = true
		}
	}
	if override := strings.TrimSpace(pref.ProjectOverrides[root]); override != "" {
		if override == personalSlackProjectOff {
			return "", defaultID, false, true
		}
		if activeSet[override] {
			return override, defaultID, override != defaultID, false
		}
	}
	// Honor an existing explicit project pick (from before #7447) if it names one of user's active Slacks.
	for _, s := range explicitServers {
		if cid, ok := strings.CutPrefix(vaultSelectionName(strings.TrimSpace(s)), "vault_"); ok && activeSet[cid] {
			return cid, defaultID, cid != defaultID, false
		}
	}
	// If the project previously switched to chosen-apps-only with NO Slack selected and no preference recorded,
	// default still applies automatically (#7447: connect once -> works across all projects).
	if defaultID != "" {
		return defaultID, defaultID, false, false
	}
	return "", "", false, false
}

func setPersonalSlackDefault(ctx context.Context, user, connectionID string) error {
	_, err := updatePersonalSlackPreferences(ctx, user, func(pref *personalSlackPreferences) {
		pref.DefaultConnectionID = strings.TrimSpace(connectionID)
	})
	if err == nil {
		log.Printf("[SLACK_ACCOUNTS] event=set_default actor=%s account=%s", user, connectionID)
	}
	return err
}

func setPersonalSlackProjectOverride(ctx context.Context, user, workspace, value string) error {
	root := normalizeSlackProjectRoot(workspace)
	if root == "" {
		return nil
	}
	_, err := updatePersonalSlackPreferences(ctx, user, func(pref *personalSlackPreferences) {
		if value == "" {
			delete(pref.ProjectOverrides, root)
			return
		}
		if pref.ProjectOverrides == nil {
			pref.ProjectOverrides = map[string]string{}
		}
		pref.ProjectOverrides[root] = strings.TrimSpace(value)
	})
	if err == nil {
		log.Printf("[SLACK_ACCOUNTS] event=project_pref actor=%s item=%s value=%q", user, root, value)
	}
	return err
}
