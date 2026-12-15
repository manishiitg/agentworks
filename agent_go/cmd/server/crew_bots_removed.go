package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"sort"
	"time"
)

// crewRecordRoot is the folder of a project on the server from its registry record.
func crewRecordRoot(rec projectOwnerRecord) string {
	if rec.CanonicalRoot != "" {
		return rec.CanonicalRoot
	}
	return "Crew/" + rec.Folder
}

// moveBotsToShare is the one-off move for removing bots (owner, 15 Dec, #8197): each bot's agent gets "Let the Team
// ask it" on in its project's Team, and the bots leave the project registry. A plain copy of the registry is kept
// first. It runs at start-up and does nothing once no record has bots. Delete it when every server has moved.
func moveBotsToShare(ctx context.Context) {
	if IsLocalMode() {
		return
	}
	reg := defaultProjectOwners()
	if reg == nil || reg.dir == "" {
		return
	}
	raw, err := os.ReadFile(reg.path())
	if err != nil {
		return
	}
	var file struct {
		Projects map[string]struct {
			ProjectID string `json:"project_id"`
			Bots      map[string]struct {
				Maker string `json:"maker"`
			} `json:"bots"`
		} `json:"projects"`
	}
	if json.Unmarshal(raw, &file) != nil {
		return
	}
	keys := make([]string, 0, len(file.Projects))
	for key, rec := range file.Projects {
		if len(rec.Bots) > 0 {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	backup := reg.path() + ".before-bots-removed-" + time.Now().UTC().Format("20060102T150405")
	if err := os.WriteFile(backup, raw, 0o600); err != nil {
		log.Printf("[CREW_TEAM] event=bots_move_skipped reason=%q", "backup failed: "+err.Error())
		return
	}
	moved, failed := 0, 0
	for _, key := range keys {
		rec := file.Projects[key]
		for agent, bot := range rec.Bots {
			if err := setCrewTeamAgentShare(ctx, rec.ProjectID, bot.Maker, agent, true); err != nil {
				failed++
				log.Printf("[CREW_TEAM] event=bot_moved project=%s agent=%s maker=%s shared=false reason=%q", rec.ProjectID, agent, logUsernameForUserID(bot.Maker), err.Error())
				continue
			}
			moved++
			log.Printf("[CREW_TEAM] event=bot_moved project=%s agent=%s maker=%s shared=true", rec.ProjectID, agent, logUsernameForUserID(bot.Maker))
		}
	}
	// Rewriting the registry drops the bots: the record no longer has the field.
	if err := reg.modify(func(map[string]projectOwnerRecord) (bool, error) { return true, nil }); err != nil {
		log.Printf("[CREW_TEAM] event=bots_removed projects=%d moved=%d failed=%d backup=%s reason=%q", len(keys), moved, failed, backup, err.Error())
		return
	}
	log.Printf("[CREW_TEAM] event=bots_removed projects=%d moved=%d failed=%d backup=%s", len(keys), moved, failed, backup)
}
