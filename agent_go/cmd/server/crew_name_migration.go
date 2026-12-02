package server

import (
	"context"
	"encoding/json"
	"log"
	"path"
	"strings"
)

// moveCrewIdentityNameToTitle is a one-off (owner, 2 Dec): a project has one name, its product.json title. Projects
// renamed before kept the new name in identity.name while the title stayed the old one (often "New project"), so
// screens disagreed. On start, with the automation-records import, each Crew's identity name becomes its title and the
// identity block is removed, after the old file goes to the private automation-records backup. Once moved there is
// nothing left to do. Remove this once every server and Mac has started on this version.
func moveCrewIdentityNameToTitle(ctx context.Context, root string) {
	file := path.Join(root, "product.json")
	raw, found, err := readFileFromWorkspace(ctx, file)
	if err != nil || !found {
		if err != nil {
			log.Printf("[CREW_NAME] event=migrate_failed root=%s error=%v", root, err)
		}
		return
	}
	updated, id, changed, err := crewManifestWithOneName(raw)
	if err != nil || !changed {
		if err != nil {
			log.Printf("[CREW_NAME] event=migrate_failed root=%s error=%v", root, err)
		}
		return
	}
	if err := backupAutomationFile(file, "", raw); err != nil {
		log.Printf("[CREW_NAME] event=migrate_failed root=%s reason=backup error=%v", root, err)
		return
	}
	if err := writeFileToWorkspace(ctx, file, updated); err != nil {
		log.Printf("[CREW_NAME] event=migrate_failed root=%s error=%v", root, err)
		return
	}
	log.Printf("[CREW_NAME] event=migrated project=%s root=%s", id, root)
}

// crewManifestWithOneName moves a non-empty identity.name into title and drops the identity block. changed is false
// when the manifest has no identity block.
func crewManifestWithOneName(raw string) (updated, id string, changed bool, err error) {
	var manifest map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return "", "", false, err
	}
	id, _ = manifest["id"].(string)
	identity, present := manifest["identity"]
	if !present {
		return raw, id, false, nil
	}
	if block, ok := identity.(map[string]interface{}); ok {
		if name, _ := block["name"].(string); strings.TrimSpace(name) != "" {
			manifest["title"] = strings.TrimSpace(name)
		}
	}
	delete(manifest, "identity")
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", id, false, err
	}
	return string(encoded) + "\n", id, true, nil
}
