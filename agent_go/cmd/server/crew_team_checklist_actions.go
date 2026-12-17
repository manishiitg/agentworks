package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"sort"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

func crewChecklistAction(action string) bool {
	switch action {
	case "context", "context_save", "context_propose", "context_remove", "context_version", "catch_up_get", "catch_up_save_prompt", "catch_up_mark_seen", "setup_list", "setup_get", "setup_kit", "setup_plugins", "setup_plugin_dismiss", "setup_hint_dismiss", "setup_share", "setup_edit", "setup_remove", "setup_checklist", "setup_targets", "setup_apply", "setup_skip", "onboarding", "onboarding_save", "onboarding_bundle", "onboarding_bundle_publish":
		return true
	}
	return false
}

// crewChecklistReadAction is a setup action that only reads: anyone in the Team may call it, also through a shared agent.
func crewChecklistReadAction(action string) bool {
	return action == "context" || action == "context_version" || action == "catch_up_get" || action == "setup_list" || action == "setup_get" || action == "setup_targets" || action == "setup_kit" || action == "setup_plugins" || action == "onboarding" || action == "onboarding_bundle"
}

type crewChecklistInput struct {
	Title       string                   `json:"title"`
	Instruction crewChecklistInstruction `json:"instruction"`
	Items       []crewChecklistItem      `json:"items"`
	Keys        []crewChecklistKey       `json:"keys"`
	Assignees   []string                 `json:"assignees"`
}

// The HTTP/native/MCP adapters all reach this service after resolving the
// caller. The agent actor is a separate trusted argument, never an input field.
func (api *StreamingAPI) crewChecklistAction(ctx context.Context, claims *UserClaims, project, action string, args map[string]any, actor crewChecklistActor) (out any, err error) {
	defer func() {
		if err != nil {
			person := ""
			if claims != nil {
				person = claims.UserID
			}
			checklistOutcome(project, "", person, action, err)
		}
	}()
	if len(externalArg(args, "setup_id")) > 128 {
		return nil, fmt.Errorf("Choose a setup from setup_list")
	}
	if isTeamCatchUpAction(action) {
		return api.teamCatchUpAction(ctx, claims, project, action, args)
	}
	write := action == "context_propose" || action == "setup_plugin_dismiss" || action == "setup_hint_dismiss" || action == "context_save" || action == "context_remove" || action == "setup_share" || action == "setup_edit" || action == "setup_remove" || action == "setup_checklist" || action == "setup_apply" || action == "setup_skip" || action == "onboarding_save" || action == "onboarding_bundle_publish"
	team, err := crewChecklistTeam(claims, project, write)
	// No Team, a Team that is off or one without its shared folder has nothing to set up: the list is empty, not a
	// refusal, and is not logged (the app does not ask then; an older app still may).
	var refused crewChecklistRefusal
	if action == "setup_list" && (errors.As(err, &refused) && (refused.reason == "no_team" || refused.reason == "team_off") || err == nil && (!team.On || team.Folder.ID == "")) {
		return map[string]any{"setups": []map[string]any{}, "to_do": 0}, nil
	}
	if err != nil {
		return nil, err
	}
	switch action {
	case "context_propose":
		return teamKnowledgeReview(ctx, claims, project, action, args)
	case "context", "context_save", "context_remove", "context_version":
		return api.teamSourceAction(ctx, claims, team, action, args)
	case "setup_plugins":
		return crewTeamPlugins(team, claims.UserID, "")
	case "setup_plugin_dismiss":
		notice := externalArg(args, "plugin_notice")
		if notice == "" {
			return nil, fmt.Errorf("Choose a shared plugin notice")
		}
		return crewTeamPlugins(team, claims.UserID, notice)
	case "setup_hint_dismiss":
		if err := crewTeamDismissOnboardingHint(claims.UserID, team.ProjectID); err != nil {
			return nil, fmt.Errorf("Couldn't save that. Try again")
		}
		return map[string]any{"dismissed": true}, nil
	case "setup_kit":
		return api.crewTeamKit(ctx, claims, project, team)
	case "onboarding_bundle":
		return api.crewTeamOnboardingBundleView(ctx, team, claims.UserID)
	case "onboarding_bundle_publish":
		return api.crewTeamOnboardingBundlePublish(ctx, team, claims.UserID, args)
	case "onboarding", "onboarding_save":
		if !featureflags.On("team_onboarding") {
			return map[string]any{"off": true}, nil
		}
		if action == "onboarding" {
			return crewOnboardingView(team, claims.UserID)
		}
		return saveCrewOnboardingPlan(team, claims.UserID, args)
	case "setup_targets":
		targets, err := crewChecklistTargetsForChat(ctx, claims, project, externalArg(args, "current_conversation"), externalArg(args, "current_chat"))
		if err == nil {
			matches := 0
			for _, row := range targets {
				if row["online"] == true && row["current"] == true {
					matches++
				}
			}
			logOnChange("setup_targets|"+project+"|"+claims.UserID, "[TEAM_SETUP] project=%q person=%q operation=targets outcome=done count=%d current_matches=%d automatic=%t", project, claims.UserID, len(targets), matches, matches == 1)
		}
		return map[string]any{"agents": targets}, err
	case "setup_apply":
		return api.applyCrewChecklist(ctx, claims, project, args)
	case "setup_skip":
		id := externalArg(args, "setup_id")
		if id == "" {
			return nil, fmt.Errorf("Choose a setup to skip")
		}
		skip := true
		if raw, ok := args["skip"]; ok && raw != nil {
			value, ok := raw.(bool)
			if !ok {
				return nil, fmt.Errorf("Set skip to true or false")
			}
			skip = value
		}
		progress, err := setCrewChecklistSkipped(claims, project, id, skip)
		if err != nil {
			return nil, err
		}
		publishCrewPanelChanged(project)
		return map[string]any{"setup_id": id, "skipped": progress.Skipped}, nil
	case "setup_share", "setup_edit":
		raw, err := json.Marshal(args["setup"])
		if err != nil {
			return nil, err
		}
		var input crewChecklistInput
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&input); err != nil {
			return nil, fmt.Errorf("Give the setup title, shared instruction file and checklist")
		}
		id := externalArg(args, "setup_id")
		if action == "setup_share" {
			id = ""
		}
		if action == "setup_edit" && id == "" {
			return nil, fmt.Errorf("Choose a setup to edit")
		}
		revision, err := crewChecklistUint(args, "setup_revision")
		if err != nil {
			return nil, err
		}
		value, err := saveCrewChecklist(claims, project, crewChecklist{ID: id, Title: input.Title, Instruction: input.Instruction, Items: input.Items, Keys: input.Keys, Assignees: input.Assignees}, revision)
		if err != nil {
			return nil, err
		}
		publishCrewPanelChanged(project)
		return map[string]any{"setup_id": value.ID, "revision": value.Revision}, nil
	case "setup_remove":
		id := externalArg(args, "setup_id")
		if id == "" {
			return nil, fmt.Errorf("Choose a setup to remove")
		}
		revision, err := crewChecklistUint(args, "setup_revision")
		if err != nil {
			return nil, err
		}
		if err = removeCrewChecklist(claims, project, team, id, revision); err != nil {
			return nil, err
		}
		publishCrewPanelChanged(project)
		return map[string]any{"setup_id": id, "removed": true}, nil
	case "setup_checklist":
		revision, err := crewChecklistUint(args, "setup_revision")
		if err != nil {
			return nil, err
		}
		instruction, err := crewChecklistUint(args, "instruction_revision")
		if err != nil {
			return nil, err
		}
		var done, installed map[string]bool
		raw, _ := json.Marshal(args["done"])
		if args["done"] != nil && json.Unmarshal(raw, &done) != nil {
			return nil, fmt.Errorf("Give the checklist item IDs and whether each is done")
		}
		raw, _ = json.Marshal(args["installed"])
		if args["installed"] != nil && json.Unmarshal(raw, &installed) != nil {
			return nil, fmt.Errorf("Give the MCP or skill names and whether each is installed")
		}
		if len(done) == 0 && len(installed) == 0 {
			return nil, fmt.Errorf("Give the checklist item IDs, or the MCPs and skills, you checked")
		}
		result, err := writeCrewChecklistProgress(claims, project, externalArg(args, "setup_id"), actor, revision, instruction, done, installed)
		if err != nil {
			return nil, err
		}
		publishCrewPanelChanged(project)
		return result, nil
	case "setup_list", "setup_get":
		data, err := readCrewChecklists(project)
		if err != nil {
			return nil, err
		}
		state, err := readCrewTeamCurrentState(project)
		if err != nil {
			return nil, err
		}
		list := []map[string]any{}
		todo := 0
		// Resolve admitted count-only identities once per batch, never per setup.
		members := map[string]string{}
		candidates := append([]crewTeamPerson{{UserID: team.OwnerID}}, team.People...)
		for _, member := range candidates {
			if !member.Invited && team.member(member.UserID) && crewTeamAccountActive(member.UserID) {
				members[member.UserID] = shareOwnerLabel(member.UserID)
			}
		}
		for _, setup := range sortedCrewChecklists(data) {
			if token := claims.AccessToken; token != nil && token.FileGuard != nil && !token.FileGuard.Allows(setup.Instruction.Path, false) {
				continue
			}
			current, versionErr := crewChecklistInstructionVersion(claims, team, setup.Instruction.Path, state)
			if versionErr != nil {
				current = 0
			}
			progress := setup.Progress[claims.UserID]
			done := crewChecklistDone(setup, progress, current)
			forYou := crewChecklistFor(setup, claims.UserID)
			skipped, pending := crewChecklistPending(setup, progress, done, forYou)
			if pending {
				todo++
			}
			summary := map[string]any{"id": setup.ID, "title": setup.Title, "shared_by": shareOwnerLabel(setup.SharedBy), "revision": setup.Revision, "instruction_revision": current, "done": done, "total": len(setup.Items), "instructions_available": current != 0, "for_you": forYou, "skipped": skipped, "pending": pending}
			if setup.reading() {
				summary["reading"] = true
			}
			people := []map[string]any{}
			assigned := []string{} // names; empty means everyone
			for person, name := range members {
				if !crewChecklistFor(setup, person) {
					continue
				}
				if len(setup.Assignees) > 0 {
					assigned = append(assigned, name)
				}
				pProg := setup.Progress[person]
				pDone := crewChecklistDone(setup, pProg, current)
				entry := map[string]any{"person_id": person, "name": name, "done": pDone, "total": len(setup.Items)}
				if pDone < len(setup.Items) && pProg.Skipped {
					entry["skipped"] = true
				}
				people = append(people, entry)
			}
			sort.Slice(people, func(i, j int) bool { return people[i]["person_id"].(string) < people[j]["person_id"].(string) })
			sort.Strings(assigned)
			summary["people"] = people
			summary["assigned_to"] = assigned
			var needs map[string][]crewChecklistKeyState
			if action == "setup_get" && setup.ID == externalArg(args, "setup_id") {
				// Everyone the Todo is for sees what each person has: names and states only, never values.
				ids := []string{claims.UserID}
				for _, row := range people {
					if id := row["person_id"].(string); id != claims.UserID {
						ids = append(ids, id)
					}
				}
				needs = api.crewChecklistNeedStates(ctx, project, setup, ids, current)
				for _, row := range people {
					row["needs"] = needs[row["person_id"].(string)]
				}
			}
			if action == "setup_list" {
				list = append(list, summary)
				continue
			}
			if setup.ID != externalArg(args, "setup_id") {
				continue
			}
			if versionErr != nil {
				return nil, fmt.Errorf("This setup is unavailable; ask the sharer to restore its shared instruction file")
			}
			if setup.reading() {
				summary["instruction"] = crewChecklistInstruction{Path: setup.Instruction.Path, Revision: current}
				summary["instructions"] = "Open the shared Artifact in Team Onboarding and mark it read yourself."
				return summary, nil
			}
			text, err := crewChecklistReadInstructions(project, setup.Instruction.Path, state)
			if err != nil {
				return nil, err
			}
			mine := map[string]bool{}
			p := setup.Progress[claims.UserID]
			if p.SetupRevision == setup.Revision && p.InstructionRevision == current {
				for key, value := range p.Done {
					mine[key] = value
				}
			}

			summary["updated_at"] = setup.UpdatedAt
			summary["instruction"] = crewChecklistInstruction{Path: setup.Instruction.Path, Revision: current}
			summary["instructions"] = text
			summary["items"] = setup.Items
			summary["keys"] = setup.Keys
			summary["key_status"] = append([]crewChecklistKeyState{}, needs[claims.UserID]...)
			summary["my_items"] = mine
			// Presence of a required key reference does not claim it is configured.
			// Agents inspect way/Vault through their existing admitted tools.
			log.Printf("[TEAM_SETUP] project=%q setup=%q person=%q operation=get outcome=done", project, setup.ID, claims.UserID)
			return summary, nil
		}
		if action == "setup_get" {
			return nil, fmt.Errorf("That Team setup is unavailable")
		}
		logOnChange("setup_list|"+project+"|"+claims.UserID, "[TEAM_SETUP] project=%q person=%q operation=list outcome=done count=%d", project, claims.UserID, len(list))
		return map[string]any{"setups": list, "to_do": todo}, nil
	}
	return nil, fmt.Errorf("Choose list, get, share, edit or update checklist")
}

func crewChecklistUint(args map[string]any, key string) (uint64, error) {
	if args[key] == nil {
		return 0, nil
	}
	raw, err := json.Marshal(args[key])
	if err != nil {
		return 0, err
	}
	var value uint64
	if json.Unmarshal(raw, &value) != nil {
		return 0, fmt.Errorf("Use the current setup revision from get")
	}
	return value, nil
}

func crewChecklistReadInstructions(project, rel string, state crewTeamFileState) (string, error) {
	dir, err := crewTeamContentDir(project)
	if err != nil {
		return "", err
	}
	file, err := openCrewTeamFile(filepath.Join(dir, "files"), rel, state.onPurpose())
	if err != nil {
		return "", fmt.Errorf("The shared instruction file is unavailable")
	}
	defer file.Close()
	limit := int64(64 << 10)
	if filepath.Ext(rel) == ".html" {
		limit = dashboardTeamMaxBytes
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > limit {
		return "", fmt.Errorf("Use an instruction document smaller than 64 KB")
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return "", fmt.Errorf("Use UTF-8 Markdown instructions")
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != state.Versions[rel].File.Hash {
		return "", errCrewChecklistChanged
	}
	return string(raw), nil
}
