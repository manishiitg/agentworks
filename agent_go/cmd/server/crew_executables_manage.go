package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Rename and delete for a Crew's workflow. Both run inside handleCrewExecutables, so they use the
// same Crew owner, account and "owner is online on a Mac" checks as creating a workflow.

var errCrewWorkflowNotFound = errors.New("that workflow was not found in this project")

// crewWorkflowByID returns this Crew's own Python workflow with that ID. A workflow of another
// Crew is never returned, so one Crew's owner cannot touch another Crew's workflow.
func crewWorkflowByID(crewID, id string) (*crewExecutableBinding, error) {
	binding, err := findCrewExecutableByID(strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if binding == nil || binding.Kind != "script" || binding.CrewID != crewID {
		return nil, errCrewWorkflowNotFound
	}
	return binding, nil
}

// renameCrewWorkflow updates a workflow's name (in script.json) and/or linked_agent (on its binding).
// Its ID, files and runs stay as they are.
func (api *StreamingAPI) renameCrewWorkflow(w http.ResponseWriter, r *http.Request, crewID string) {
	var input struct {
		ID          string  `json:"id"`
		Name        string  `json:"name"`
		LinkedAgent *string `json:"linked_agent"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "Enter a workflow name or linked agent.", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(input.Name)
	if name == "" && input.LinkedAgent == nil {
		http.Error(w, "Enter a workflow name (up to 120 characters).", http.StatusBadRequest)
		return
	}
	if len(name) > 120 {
		http.Error(w, "Enter a workflow name (up to 120 characters).", http.StatusBadRequest)
		return
	}
	var linkedAgent string
	if input.LinkedAgent != nil {
		var linkErr error
		linkedAgent, linkErr = validCrewLinkedAgent(crewID, *input.LinkedAgent)
		if linkErr != nil {
			http.Error(w, linkErr.Error(), http.StatusBadRequest)
			return
		}
	}
	binding, err := crewWorkflowByID(crewID, input.ID)
	if errors.Is(err, errCrewWorkflowNotFound) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Could not read this workflow.", http.StatusInternalServerError)
		return
	}
	if name != "" {
		crewWorkflowNamesMu.Lock()
		if taken, nameErr := crewWorkflowNameTaken(r.Context(), binding.CrewID, name, binding.ID); nameErr != nil {
			crewWorkflowNamesMu.Unlock()
			http.Error(w, "Could not check the name. Try again.", http.StatusInternalServerError)
			return
		} else if taken {
			crewWorkflowNamesMu.Unlock()
			http.Error(w, errCrewWorkflowNameTaken.Error(), http.StatusConflict)
			return
		}
		definition, err := readCrewScript(r.Context(), binding.Root)
		if err != nil {
			crewWorkflowNamesMu.Unlock()
			http.Error(w, "Could not read this workflow.", http.StatusInternalServerError)
			return
		}
		definition.Name = name
		if err := saveCrewScriptDefinition(r.Context(), binding, definition, nil); err != nil {
			crewWorkflowNamesMu.Unlock()
			http.Error(w, "Could not save the new name: "+err.Error(), http.StatusInternalServerError)
			return
		}
		crewWorkflowNamesMu.Unlock()
	}
	if input.LinkedAgent != nil {
		updated, err := updateCrewExecutableLinkedAgent(*binding, linkedAgent)
		if err != nil {
			http.Error(w, "Could not save the linked agent: "+err.Error(), http.StatusInternalServerError)
			return
		}
		binding = &updated
		log.Printf("[CREW_EXECUTABLE] event=linked_agent_updated id=%s crew=%s linked_agent=%s", binding.ID, binding.CrewID, binding.LinkedAgent)
	}
	if api.scheduler != nil {
		api.scheduler.InvalidateWorkflowManifestCache()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"id": binding.ID, "name": name, "linked_agent": binding.LinkedAgent})
}

// removeCrewWorkflowFiles removes everything a workflow keeps on disk: its code, its runs and data, its saved
// settings (schedules, web addresses, functions) and its definition folder. Each folder must sit inside the
// Crew's own automation folder and end with this workflow's ID. The Crew's shared database is not touched.
func removeCrewWorkflowFiles(binding crewExecutableBinding) error {
	layout, found, err := crewroot.LookupExecutable(getWorkspaceDocsAbsPath(), binding.Root)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("this workflow's folders are unavailable")
	}
	folders := []string{layout.Code, layout.Runtime, layout.Settings, layout.Definitions}
	for _, folder := range folders {
		if folder == "" || folder == layout.Crew.Automation || !crewroot.Within(layout.Crew.Automation, folder) || filepath.Base(folder) != binding.ID {
			return fmt.Errorf("refusing to remove a folder that is not this workflow's own")
		}
	}
	if err := keepProjectDatabase(binding, layout, folders); err != nil {
		return err
	}
	forgetAutomationRecordsUnder(context.Background(), layout.Settings)
	var failures []error
	for _, folder := range folders {
		if err := os.RemoveAll(folder); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// crewWorkflowDeleteRefusal is a delete the person must sort out first; its text is shown as is.
type crewWorkflowDeleteRefusal struct{ reason string }

func (e crewWorkflowDeleteRefusal) Error() string { return e.reason }

// keepProjectDatabase protects a project whose registration still keeps its database (and managed dashboards)
// inside this workflow's folders, as the old workflow-to-project conversion left it (database_root). Before the
// folders go, the database moves to the project's own db/ and the pointer is cleared, so deleting the workflow
// never deletes the project's data (#4137). If the project already has a separate db/ with files, the delete
// is refused instead of choosing between two databases.
func keepProjectDatabase(binding crewExecutableBinding, layout crewroot.ExecutableLayout, folders []string) error {
	if layout.Crew.DatabaseRoot == "" {
		return nil
	}
	held := filepath.Join(layout.Crew.Automation, filepath.FromSlash(layout.Crew.DatabaseRoot))
	inside := false
	for _, folder := range folders {
		if folder != "" && crewroot.Within(folder, held) {
			inside = true
		}
	}
	if !inside {
		return nil
	}
	identity, ok := projectIdentityOf(binding.CrewRoot)
	if !ok {
		return fmt.Errorf("this workflow's project is unavailable")
	}
	target := filepath.Join(layout.Crew.Automation, "db")
	moved := false
	if _, err := os.Lstat(held); err == nil {
		entries, readErr := os.ReadDir(target)
		switch {
		case readErr == nil && len(entries) > 0:
			return crewWorkflowDeleteRefusal{"This project's database and dashboards are still kept inside this workflow, and the project also has its own db folder with files. Move or remove one of them first (ask the Builder), then delete the workflow."}
		case readErr == nil:
			if err := os.Remove(target); err != nil {
				return err
			}
		case !os.IsNotExist(readErr):
			return readErr
		}
		if err := os.Rename(held, target); err != nil {
			return fmt.Errorf("could not move the project's database out of this workflow: %w", err)
		}
		moved = true
	} else if !os.IsNotExist(err) {
		return err
	}
	err := defaultProjectOwners().modify(func(projects map[string]projectOwnerRecord) (bool, error) {
		key := projectOwnerKey(identity.Product, identity.Folder)
		record, found := projects[key]
		if !found || record.DatabaseRoot == "" {
			return false, nil
		}
		record.DatabaseRoot = ""
		projects[key] = record
		return true, nil
	})
	if err != nil {
		if moved {
			if undoErr := os.Rename(target, held); undoErr != nil {
				log.Printf("[CREW_WORKFLOW_DELETE] workflow=%s database moved to %s but its pointer stayed: %v", binding.ID, target, undoErr)
			}
		}
		return fmt.Errorf("could not update where the project's database lives: %w", err)
	}
	log.Printf("[CREW_WORKFLOW_DELETE] crew=%s workflow=%s project database kept (moved=%t)", binding.CrewID, binding.ID, moved)
	return nil
}

// deleteCrewWorkflow removes the workflow, its files and its run history. The Crew then has no workflow, so a new
// one can be made. The files go before the saved record, so a failed delete can be tried again.
func (api *StreamingAPI) deleteCrewWorkflow(w http.ResponseWriter, r *http.Request, crewID string) {
	binding, err := crewWorkflowByID(crewID, r.URL.Query().Get("id"))
	if errors.Is(err, errCrewWorkflowNotFound) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "Could not read this workflow.", http.StatusInternalServerError)
		return
	}
	// Work out the run history to remove before the folders are gone.
	historyRoot, err := scheduleHistoryRemovalScope(binding.Root)
	if err != nil {
		http.Error(w, "Could not find this workflow's run history: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := removeCrewWorkflowFiles(*binding); err != nil {
		log.Printf("[CREW_WORKFLOW_DELETE] crew=%s workflow=%s files_failed: %v", crewID, binding.ID, err)
		var refusal crewWorkflowDeleteRefusal
		if errors.As(err, &refusal) {
			http.Error(w, refusal.reason, http.StatusConflict)
			return
		}
		http.Error(w, "Could not remove all of this workflow's files. Try again.", http.StatusInternalServerError)
		return
	}
	if err := purgeRemovedScheduleHistory(r.Context(), historyRoot); err != nil {
		http.Error(w, "The files were removed, but the run history cleanup failed. Try again.", http.StatusInternalServerError)
		return
	}
	noteScheduleSummaryChange()

	// Stop what the deleted workflow still holds in memory.
	deleteWorkflowRuntime(binding.ID)
	api.workflowOrchestratorContextMux.Lock()
	cancel := api.workflowOrchestratorContexts[binding.ID]
	delete(api.workflowOrchestratorContexts, binding.ID)
	api.workflowOrchestratorContextMux.Unlock()
	if cancel != nil {
		cancel()
	}
	api.workflowStepIDMux.Lock()
	delete(api.workflowStepIDs, binding.ID)
	api.workflowStepIDMux.Unlock()
	api.workflowObjectiveMux.Lock()
	delete(api.workflowObjectives, binding.ID)
	api.workflowObjectiveMux.Unlock()

	if err := removeCrewExecutableBinding(crewID, binding.ID); err != nil {
		http.Error(w, "The files were removed, but the workflow record could not be removed. Try again.", http.StatusInternalServerError)
		return
	}
	invalidateWorkflowManifestIndex()
	if api.scheduler != nil {
		api.scheduler.InvalidateWorkflowManifestCache()
	}
	log.Printf("[CREW_WORKFLOW_DELETE] crew=%s workflow=%s removed", crewID, binding.ID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "id": binding.ID})
}
