package server

import (
	"context"
	"fmt"
	"log"
)

// UI-only acknowledgement: unlike setup_checklist this is a person's
// statement, not a verification made by a connected agent.
func (api *StreamingAPI) crewReadingStep(ctx context.Context, claims *UserClaims, project, action string, args map[string]any) (any, error) {
	team, err := crewChecklistTeam(claims, project, action == "reading_done")
	if err != nil {
		return nil, err
	}
	state, err := readCrewTeamCurrentState(project)
	if err != nil {
		return nil, err
	}
	if action == "reading_choices" {
		root, err := crewTeamFilesRoot(project)
		if err != nil {
			return nil, err
		}
		place := crewTeamArtifactsPlace{Files: root, Dirs: crewTeamArtifactDirs(team.Folder.Folders)}
		choices := []map[string]any{}
		for _, a := range place.list() {
			revision, e := crewChecklistInstructionVersion(claims, team, a.Path, state)
			if e == nil {
				choices = append(choices, map[string]any{"path": a.Path, "revision": revision, "title": a.Title})
			}
		}
		return map[string]any{"choices": choices}, nil
	}
	result, err := api.crewChecklistAction(ctx, claims, project, "setup_get", args, crewChecklistActor{})
	if err != nil {
		return nil, err
	}
	row := result.(map[string]any)
	if row["reading"] != true {
		return nil, fmt.Errorf("Choose a reading step")
	}
	id := externalArg(args, "setup_id")
	revision, err := crewChecklistUint(args, "setup_revision")
	if err != nil {
		return nil, err
	}
	doc, err := crewChecklistUint(args, "instruction_revision")
	if err != nil {
		return nil, err
	}
	ref := row["instruction"].(crewChecklistInstruction)
	if row["revision"] != revision || doc != ref.Revision || state.Versions[ref.Path].File == nil || state.Versions[ref.Path].Revision != doc {
		return nil, errCrewChecklistChanged
	}
	if action == "reading_open" {
		html, err := crewChecklistReadInstructions(project, ref.Path, state)
		if err != nil {
			return nil, err
		}
		log.Printf("[TEAM_SETUP] event=reading_open project=%q setup=%q person=%q revision=%d", project, id, claims.UserID, doc)
		return map[string]string{"html": html}, nil
	}
	_, err = writeCrewChecklistProgress(claims, project, id, crewChecklistActor{person: claims.UserID, reader: true}, revision, doc, nil, nil)
	if err != nil {
		return nil, err
	}
	publishCrewPanelChanged(project)
	return map[string]bool{"read": true}, nil
}
