package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type teamPluginRow struct {
	catalogPluginRef
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Notice  string `json:"notice,omitempty"`
}

// Track eligibility, not installation. An empty value means already acknowledged.
// One account can see the same release through several Teams and devices.
var teamPluginMu sync.Mutex

func teamPluginSnapshot(items []companyskills.SkillSummary, person, project, dismiss string, memberships []string, prior map[string]string) ([]teamPluginRow, map[string]string) {
	rows := []teamPluginRow{}
	next := map[string]string{}
	for _, item := range items {
		if item.Slug == "" || item.Version == "" || !slices.ContainsFunc(item.AllowedTeams, func(id string) bool { return slices.Contains(memberships, id) }) {
			continue
		}
		id := companySkillSourcePrefix + item.Slug
		if len(item.PluginGuides) > 0 {
			id = catalogBundlePrefix + item.Slug
		}
		event, known := prior[id]
		if prior != nil && !known && item.PublishedBy != person {
			event = uuid.NewString()
		}
		here := slices.Contains(item.AllowedTeams, project)
		if here && event == dismiss || item.PublishedBy == person {
			event = ""
		}
		next[id] = event
		if here {
			rows = append(rows, teamPluginRow{catalogPluginRef{id, item.Version}, item.Name, item.DisplayVersion, event})
		}
	}
	return rows, next
}

func crewTeamPlugins(team crewTeam, person, dismiss string) (any, error) {
	project := team.ProjectID
	if !team.On || !crewTeamMember(project, person) {
		return nil, fmt.Errorf("Join this Team to see its plugins")
	}
	store, err := companySkillsStore()
	if err != nil {
		return nil, fmt.Errorf("Could not check shared plugins")
	}
	root, err := crewroot.StateRoot()
	if err != nil || root == "" {
		return nil, fmt.Errorf("Could not open plugin notices")
	}
	dir := filepath.Join(root, "team-plugin-notices")
	file := filepath.Join(dir, sanitizeUserIDForPath(person)+".json")
	teamPluginMu.Lock()
	defer teamPluginMu.Unlock()
	// Only actual member audiences, never an admin's expanded catalog or a direct grant.
	memberships := []string{project}
	for _, ref := range store.ReferencedTeamIDs() {
		if ref != project && crewTeamMember(ref, person) {
			memberships = append(memberships, ref)
		}
	}
	items, err := store.ListFor(companyskills.Actor{UserID: person, TeamIDs: memberships}, "")
	if err != nil {
		return nil, fmt.Errorf("Could not list shared plugins")
	}
	var prior map[string]string
	raw, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(raw, &prior)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("Could not read plugin notices")
	}
	rows, next := teamPluginSnapshot(items, person, project, dismiss, memberships, prior)
	if prior == nil || !maps.Equal(prior, next) {
		if os.MkdirAll(dir, 0700) != nil || fsutil.WriteJSONAtomic(file, next, 0600) != nil {
			return nil, fmt.Errorf("Could not save plugin notices")
		}
	}
	pending := 0
	for _, row := range rows {
		if row.Notice != "" {
			pending++
		}
	}
	logOnChange("team_plugins|"+project+"|"+person, "[TEAM_SETUP] event=plugins project=%q person=%q count=%d pending=%d", project, person, len(rows), pending)
	return map[string]any{"plugins": rows}, nil
}
