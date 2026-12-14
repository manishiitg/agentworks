package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
)

type shortcutChoice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	source      string
}

type shortcutRow struct {
	Choices  []shortcutChoice `json:"choices"`
	Selected string           `json:"selected,omitempty"`
	Saved    bool             `json:"saved"`
}

// A preference names a source, not a runtime selector. Only the current
// invocation inventory may issue the selector for this chat and release.
func pluginShortcuts(skills []nativeSkillChoice, saved map[string]string, defaults []defaultPlugin) map[string]*shortcutRow {
	rows := map[string]*shortcutRow{}
	for name := range saved {
		rows[name] = &shortcutRow{Saved: true, Choices: []shortcutChoice{}}
	}
	for _, s := range skills {
		if s.Shortcut == "" || s.Group == nil {
			continue
		}
		row := rows[s.Shortcut]
		if row == nil {
			row = &shortcutRow{}
			rows[s.Shortcut] = row
		}
		row.Choices = append(row.Choices, shortcutChoice{s.ID, s.Group.Name, s.Description, s.Group.ID})
	}
	for _, d := range defaults {
		if row := rows[d.Command]; row != nil && d.Installed {
			row.Choices = append(row.Choices, shortcutChoice{d.ID, "AgentWorks", d.Description, d.ID})
		}
	}
	for name, row := range rows {
		for _, c := range row.Choices {
			if c.source == saved[name] {
				if row.Selected != "" {
					row.Selected = ""
					break
				}
				row.Selected = c.ID
			}
		}
	}
	return rows
}

func changeShortcut(saved map[string]string, rows map[string]*shortcutRow, name, id string) bool {
	row := rows[name]
	if row == nil {
		return false
	}
	if id == "" && row.Saved {
		delete(saved, name)
		return true
	}
	for _, c := range row.Choices {
		if id == c.ID {
			saved[name] = c.source
			return true
		}
	}
	return false
}

func shortcutFile(person, root string) string {
	return path.Join(workspaceref.PhysicalPath(person, "preferences"), fmt.Sprintf("shortcuts-%x.json", sha256.Sum256([]byte(strings.TrimRight(root, "/")))))
}

var shortcutWrite sync.Mutex

func (catalog *nativeSkillCatalog) shortcuts(r *http.Request, change bool) error {
	user, root := GetUserIDFromContext(r.Context()), r.URL.Query().Get("workspace_path")
	if user == "" || root == "" {
		return fmt.Errorf("missing project")
	}
	if change {
		shortcutWrite.Lock()
		defer shortcutWrite.Unlock()
	}
	file := shortcutFile(user, root)
	saved := map[string]string{}
	raw, exists, err := readFileFromWorkspace(r.Context(), file)
	if err != nil || (exists && (json.Unmarshal([]byte(raw), &saved) != nil || saved == nil)) {
		return fmt.Errorf("preference read")
	}
	rows := pluginShortcuts(catalog.Skills, saved, nil)
	var defaults []defaultPlugin
	for _, d := range defaultPlugins {
		if rows[d.Command] != nil {
			defaults = append(defaults, d)
		}
	}
	if len(defaults) > 0 {
		removed, err := removedPlugins(r.Context(), root)
		if err != nil {
			return fmt.Errorf("manifest")
		}
		for i, d := range defaults {
			defaults[i].Installed = !removed[d.ID]
		}
		rows = pluginShortcuts(catalog.Skills, saved, defaults)
	}
	if change {
		var input struct {
			Shortcut string  `json:"shortcut"`
			ID       *string `json:"id"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.ID == nil || !changeShortcut(saved, rows, input.Shortcut, *input.ID) {
			return fmt.Errorf("invalid selection")
		}
		data, _ := json.Marshal(saved)
		if writeRawFileToWorkspace(r.Context(), file, string(data)) != nil {
			return fmt.Errorf("preference write")
		}
		rows = pluginShortcuts(catalog.Skills, saved, defaults)
		log.Printf("[PLUGINS] event=shortcut_saved project=%s user=%s shortcut=%q source=%q", root, user, input.Shortcut, saved[input.Shortcut])
	}
	for name, row := range rows {
		if row.Saved || len(row.Choices) > 1 {
			logOnChange("plugin_shortcut|"+user+"|"+root+"|"+name, "[PLUGINS] event=shortcut project=%s user=%s shortcut=%q choices=%d default=%t stale=%t", root, user, name, len(row.Choices), row.Selected != "", row.Saved && row.Selected == "")
		}
	}
	catalog.Shortcuts = rows
	return nil
}
