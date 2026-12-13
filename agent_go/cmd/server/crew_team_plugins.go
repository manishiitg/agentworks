package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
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

// This account ledger holds pending IDs only. Catalog discovery, first
// visits and installing on another laptop never create a notification.
var teamPluginMu sync.Mutex

func teamPluginNotices(person string, update func(map[string]string) bool) error {
	root, err := crewroot.StateRoot()
	if err != nil || root == "" {
		return fmt.Errorf("Could not open plugin notices")
	}
	dir := filepath.Join(root, "team-share-notices")
	file := filepath.Join(dir, sanitizeUserIDForPath(person)+".json")
	teamPluginMu.Lock()
	defer teamPluginMu.Unlock()
	pending := map[string]string{}
	raw, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(raw, &pending)
	}
	if pending == nil || err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("Could not read plugin notices")
	}
	if update(pending) {
		if os.MkdirAll(dir, 0700) != nil || fsutil.WriteJSONAtomic(file, pending, 0600) != nil {
			return fmt.Errorf("Could not save plugin notices")
		}
	}
	return nil
}

// Compare actual recipients across overlapping Team audiences. A fresh
// share after removal gets a new ID even if neither laptop polled in between.
func recordTeamPluginShare(before, after companyskills.SkillSummary) {
	if slices.Equal(before.AllowedTeams, after.AllowedTeams) {
		return
	}
	old, current := map[string]bool{}, map[string]bool{}
	teams := map[string]crewTeam{}
	for _, id := range append(slices.Clone(before.AllowedTeams), after.AllowedTeams...) {
		if _, ok := teams[id]; ok {
			continue
		}
		t, err := readCrewTeamRecord(id)
		if err != nil || !t.On {
			continue
		}
		teams[id] = t
		for _, person := range crewTeamPeople(id) {
			if slices.Contains(before.AllowedTeams, id) {
				old[person] = true
			}
			if slices.Contains(after.AllowedTeams, id) {
				current[person] = true
			}
		}
	}
	slug := firstNonEmptyTrimmed(after.Slug, before.Slug)
	for person := range current {
		if !old[person] {
			old[person] = false
		}
	}
	for person, had := range old {
		if had == current[person] {
			continue
		}
		err := teamPluginNotices(person, func(pending map[string]string) bool {
			if !current[person] || person == after.PublishedBy || person == after.UpdatedBy {
				if pending[slug] == "" {
					return false
				}
				delete(pending, slug)
			} else {
				pending[slug] = uuid.NewString()
			}
			return true
		})
		if err != nil {
			log.Printf("[TEAM_SETUP] event=plugin_notice_failed person=%q reason=ledger_write", person)
		}
	}
	for _, team := range teams {
		pushCrewTeamRecordChangedForce(team)
	}
	log.Printf("[TEAM_SETUP] event=plugin_share teams=%d recipients=%d", len(teams), len(current))
}

func crewTeamPlugins(team crewTeam, person, dismiss string) (any, error) {
	project := team.ProjectID
	if !team.On || !team.member(person) {
		return nil, fmt.Errorf("Join this Team to see its plugins")
	}
	store, err := companySkillsStore()
	if err != nil {
		return nil, fmt.Errorf("Could not check shared plugins")
	}
	items, err := store.ListFor(companyskills.Actor{UserID: person, TeamIDs: []string{project}}, "")
	if err != nil {
		return nil, fmt.Errorf("Could not list shared plugins")
	}
	rows := []teamPluginRow{}
	err = teamPluginNotices(person, func(notices map[string]string) bool {
		changed := false
		for _, item := range items {
			if !slices.Contains(item.AllowedTeams, project) || item.Slug == "" || item.Version == "" {
				continue
			}
			id := companySkillSourcePrefix + item.Slug
			if len(item.PluginGuides) > 0 {
				id = catalogBundlePrefix + item.Slug
			}
			event := notices[item.Slug]
			if event != "" && event == dismiss {
				delete(notices, item.Slug)
				event = ""
				changed = true
			}
			rows = append(rows, teamPluginRow{catalogPluginRef{id, item.Version}, item.Name, item.DisplayVersion, event})
		}
		return changed
	})
	if err != nil {
		return nil, err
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
