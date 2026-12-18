package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	workflow "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowkb"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Crew executable identities live outside editable workspace files. The shared
// Crew root resolver routes definitions/code separately from runtime state.
// PLAT-746-265: a display name or manifest owner is never an execution authority.
type crewExecutableBinding = crewroot.ExecutableBinding

var crewExecutablesMu sync.Mutex

var errCrewWorkflowNameTaken = errors.New("this project already has a workflow with that name. Choose a different name")

// crewWorkflowNamesMu makes "is this name free?" and "save it" one step, so two creates or renames cannot both take a name.
var crewWorkflowNamesMu sync.Mutex

func crewExecutablesPath() (string, error) {
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "ownership", "crew-executables"), nil
}

func crewExecutableWorkspace(raw string) string {
	clean := filepath.ToSlash(filepath.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")))
	if docs := strings.TrimSpace(os.Getenv("WORKSPACE_DOCS_PATH")); docs != "" && filepath.IsAbs(clean) {
		if rel, err := filepath.Rel(docs, clean); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			clean = filepath.ToSlash(rel)
		}
	}
	return path.Clean(strings.Trim(clean, "/"))
}

func crewExecutableKey(raw string) string { return workflowOwnerKey(crewExecutableWorkspace(raw)) }

func crewExecutableFile(root string) (string, error) {
	dir, err := crewExecutablesPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(root)))), nil
}

func readCrewExecutables() (map[string]crewExecutableBinding, error) {
	dir, err := crewExecutablesPath()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	result := map[string]crewExecutableBinding{}
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		var binding crewExecutableBinding
		if err == nil {
			err = json.Unmarshal(raw, &binding)
		}
		if err != nil {
			log.Printf("[CREW_EXECUTABLE] unavailable record=%s reason=%v", entry.Name(), err)
			continue
		}
		expected, _ := crewExecutableFile(binding.Root)
		if binding.Root != crewExecutableKey(binding.Root) || filepath.Base(expected) != entry.Name() {
			continue
		}
		if binding.Kind != "script" {
			continue
		}
		result[binding.Root] = binding
	}
	return result, nil
}

// crewWorkflowsOf lists every Python workflow of a Crew, in a stable order (by ID). A Crew can hold any number of them.
func crewWorkflowsOf(crewWorkspace string) []crewExecutableBinding {
	records, err := readCrewExecutables()
	if err != nil || crewWorkspace == "" {
		return nil
	}
	var result []crewExecutableBinding
	for _, binding := range records {
		if canonicalCrewWorkspaceRoot(binding.CrewRoot) == canonicalCrewWorkspaceRoot(crewWorkspace) {
			result = append(result, binding)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ID != result[j].ID {
			return result[i].ID < result[j].ID
		}
		return result[i].Root < result[j].Root
	})
	return result
}

// crewWorkflowNameKey makes names compare equal when they differ only in letter case or spacing.
func crewWorkflowNameKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

// crewWorkflowNameTaken reports whether another workflow of the Crew (not exceptID) already has this name.
// A workflow whose saved script cannot be read is skipped: it cannot be compared, and it must not block the Crew.
// Hold crewWorkflowNamesMu around this check and the save that follows it.
func crewWorkflowNameTaken(ctx context.Context, crewID, name, exceptID string) (bool, error) {
	want := crewWorkflowNameKey(name)
	records, err := readCrewExecutables()
	if err != nil {
		return false, err
	}
	for _, binding := range records {
		if binding.Kind != "script" || binding.CrewID != crewID || binding.ID == exceptID {
			continue
		}
		definition, readErr := readCrewScript(ctx, binding.Root)
		if readErr != nil || definition == nil {
			log.Printf("[CREW_EXECUTABLE] name_check_skip id=%s reason=script_unavailable", binding.ID)
			continue
		}
		if crewWorkflowNameKey(definition.Name) == want {
			return true, nil
		}
	}
	return false, nil
}

func findCrewExecutable(rawRoot string) (*crewExecutableBinding, error) {
	workspace := crewExecutableWorkspace(rawRoot)

	root := crewExecutableKey(workspace)
	if root == "" {
		return nil, nil
	}
	file, err := crewExecutableFile(root)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read executable binding: %w", err)
	}
	var binding crewExecutableBinding
	if err := json.Unmarshal(data, &binding); err != nil {
		return nil, fmt.Errorf("read executable binding: %w", err)
	}
	if binding.Root != root || binding.ID == "" || binding.CrewID == "" || binding.Kind != "script" {
		return nil, fmt.Errorf("invalid executable binding")
	}
	owner, found := crewProjectOwnerID(binding.CrewRoot)
	if !found || owner == "" {
		return nil, fmt.Errorf("owning project is unavailable")
	}
	return &binding, nil
}

// Old workflows may have a folder name distinct from their stable manifest ID.
// Resolve through the private registry; never synthesize a filesystem path from
// an ID or accept an editable manifest as ownership evidence.
func findCrewExecutableByID(id string) (*crewExecutableBinding, error) {
	bindings, err := readCrewExecutables()
	if err != nil {
		return nil, err
	}
	var result *crewExecutableBinding
	for _, binding := range bindings {
		if binding.ID != id {
			continue
		}
		if result != nil {
			return nil, fmt.Errorf("workflow identity is registered more than once")
		}
		copy := binding
		result = &copy
	}
	return result, nil
}

func validCrewLinkedAgent(crewID, raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", nil
	}
	if key == crewID {
		return key, nil
	}
	if rest, ok := strings.CutPrefix(key, crewID+codeChatSideMarker); ok && strings.TrimSpace(rest) != "" && !strings.ContainsAny(rest, "/\\ \t\r\n") {
		return key, nil
	}
	return "", fmt.Errorf("choose an agent in this project")
}

func updateCrewExecutableLinkedAgent(binding crewExecutableBinding, linkedAgent string) (crewExecutableBinding, error) {
	crewExecutablesMu.Lock()
	defer crewExecutablesMu.Unlock()
	binding.Root = crewExecutableKey(binding.Root)
	if binding.Root == "" {
		return binding, fmt.Errorf("invalid executable root")
	}
	file, err := crewExecutableFile(binding.Root)
	if err != nil {
		return binding, err
	}
	binding.LinkedAgent = strings.TrimSpace(linkedAgent)
	data, err := json.MarshalIndent(binding, "", "  ")
	if err != nil {
		return binding, err
	}
	if err = writeRegistryFileAtomically(file, data); err != nil {
		return binding, err
	}
	invalidateWorkflowManifestIndex()
	return binding, nil
}

func registerCrewExecutable(binding crewExecutableBinding) error {
	crewExecutablesMu.Lock()
	defer crewExecutablesMu.Unlock()
	binding.Root = crewExecutableKey(binding.Root)
	if binding.RuntimeRoot == "" {
		binding.RuntimeRoot = "automations/" + binding.ID
	}
	if binding.Root == "" {
		return fmt.Errorf("invalid executable root")
	}
	file, err := crewExecutableFile(binding.Root)
	if err != nil {
		return err
	}
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("executable already registered")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.MarshalIndent(binding, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	if err = writeRegistryFileAtomically(file, data); err != nil {
		return err
	}
	invalidateWorkflowManifestIndex()
	return nil
}

// Removing a Crew also removes its executable identities. Use the stable
// server-owned Crew ID, so a stale folder name cannot retain an orphan binding.
func removeCrewExecutableBindings(crewID string) error {
	if strings.TrimSpace(crewID) == "" {
		return fmt.Errorf("Project identity is required for executable cleanup")
	}
	crewExecutablesMu.Lock()
	defer crewExecutablesMu.Unlock()
	bindings, err := readCrewExecutables()
	if err != nil {
		return err
	}
	for root, binding := range bindings {
		if binding.CrewID != crewID {
			continue
		}
		file, err := crewExecutableFile(root)
		if err != nil {
			return err
		}
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	invalidateWorkflowManifestIndex()
	return nil
}

// removeCrewExecutableBinding forgets one workflow of a Crew, which frees the Crew's single
// workflow slot. Its files go first (crew_executables_manage.go), so a failed delete can be retried.
func removeCrewExecutableBinding(crewID, id string) error {
	if strings.TrimSpace(crewID) == "" || strings.TrimSpace(id) == "" {
		return fmt.Errorf("Project and workflow identity are required")
	}
	crewExecutablesMu.Lock()
	defer crewExecutablesMu.Unlock()
	bindings, err := readCrewExecutables()
	if err != nil {
		return err
	}
	for root, binding := range bindings {
		if binding.CrewID != crewID || binding.ID != id {
			continue
		}
		file, err := crewExecutableFile(root)
		if err != nil {
			return err
		}
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	invalidateWorkflowManifestIndex()
	return nil
}

// All actions use the existing Crew resolver, including its co-owner and token
// checks. A Run person cannot author executables through this Builder endpoint.
// A workflow's description is one or two plain sentences saying what it is for.
const maxCrewWorkflowDescription = 500

func (api *StreamingAPI) handleCrewExecutables(w http.ResponseWriter, r *http.Request) {
	if api.projectActions == nil || api.projectActions.registry == nil {
		http.Error(w, "Project services are unavailable", http.StatusServiceUnavailable)
		return
	}
	caller := GetUserIDFromContext(r.Context())
	profile, err := api.projectActions.registry.Resolve("work", 0, caller)
	if err != nil {
		http.Error(w, "Project is unavailable", http.StatusNotFound)
		return
	}
	project, err := resolveCrewProjectBinding(r.Context(), caller, profile, r.URL.Query().Get("crew_id"), "")
	if err != nil || !project.OwnedByCaller {
		http.Error(w, "Only this project's owners can manage its workflows.", http.StatusForbidden)
		return
	}
	root := project.Binding.WorkspacePath
	if r.Method == http.MethodGet {
		records, err := readCrewExecutables()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		type entry struct {
			crewExecutableBinding
			Manifest *WorkflowManifest `json:"manifest"`
			// What a person can change before a run, and the saved settings that fill it in (a Python workflow's script.json).
			Inputs       []workflow.Variable      `json:"inputs,omitempty"`
			InputPresets []workflow.VariableGroup `json:"input_presets,omitempty"`
			// The other files a Python workflow's main.py uses (helpers, prompts), relative to its code folder.
			Files []string `json:"files,omitempty"`
		}
		entries := []entry{}
		for _, binding := range records {
			if binding.CrewRoot != root {
				continue
			}
			manifest, found, err := ReadWorkflowManifest(r.Context(), binding.Root)
			if err != nil {
				// One unavailable saved script must not hide the other workflows.
				// Do not log manifest contents or change the saved binding on a GET.
				log.Printf("[CREW_EXECUTABLE] list_skip id=%s reason=manifest_unavailable", binding.ID)
				continue
			}
			if found {
				var inputs []workflow.Variable
				var presets []workflow.VariableGroup
				var files []string
				if binding.Kind == "script" {
					codeRoot := path.Join(binding.Root, "code")
					if listed, listErr := listWorkspaceFilesRecursive(r.Context(), codeRoot); listErr == nil {
						for _, name := range listed {
							name = strings.TrimPrefix(strings.TrimPrefix(name, codeRoot), "/")
							if name != "main.py" && name != "script.json" && crewScriptEditableFile(name) {
								files = append(files, name)
							}
						}
					}
					if definition, readErr := readCrewScript(r.Context(), binding.Root); readErr == nil {
						inputs, presets = definition.Inputs, definition.InputPresets
					}
				}
				entries = append(entries, entry{crewExecutableBinding: binding, Manifest: manifest, Inputs: inputs, InputPresets: presets, Files: files})
			}
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Manifest.Label < entries[j].Manifest.Label })
		w.Header().Set("Content-Type", "application/json")
		agents, err := crewExecutableAgentChoices(r.Context(), caller, project.OwnerID, project.Binding.ResourceID, root)
		if err != nil {
			http.Error(w, "Could not load this project's agents", http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"executables": entries, "agents": agents})
		return
	}
	if refuseCrewOwnerOnline(w, r, crewProjectIDOfRoot(root), caller) {
		return
	}
	if !workflowPermissionInfoForClaims(GetUserFromContext(r.Context())).CanWriteWorkflows {
		http.Error(w, "Your account cannot edit workflows. Ask an administrator to restore edit access.", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		api.renameCrewWorkflow(w, r, project.Binding.ResourceID)
		return
	case http.MethodDelete:
		api.deleteCrewWorkflow(w, r, project.Binding.ResourceID)
		return
	}
	var input struct {
		Name        string `json:"name"`
		Kind        string `json:"kind"`
		Description string `json:"description"`
		Icon        string `json:"icon"`
		LinkedAgent string `json:"linked_agent"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "Enter a workflow name.", http.StatusBadRequest)
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	linkedAgent, linkErr := validCrewLinkedAgent(project.Binding.ResourceID, input.LinkedAgent)
	if linkErr != nil {
		http.Error(w, linkErr.Error(), http.StatusBadRequest)
		return
	}
	if len(input.Description) > maxCrewWorkflowDescription {
		http.Error(w, "Keep the description short (up to 500 characters).", http.StatusBadRequest)
		return
	}
	icon := strings.TrimSpace(input.Icon)
	if reason := workflowtypes.ValidateIcon(icon); reason != "" {
		http.Error(w, "The workflow's icon must be one emoji (like 📊) or a small image: "+reason+".", http.StatusBadRequest)
		return
	}
	if input.Kind != "" && input.Kind != "script" {
		http.Error(w, "Create a Python workflow in this project.", http.StatusBadRequest)
		return
	}
	if input.Name == "" || len(input.Name) > 120 {
		http.Error(w, "Enter a workflow name (up to 120 characters).", http.StatusBadRequest)
		return
	}
	// PLAT-746: every new workflow is a Python script. A Crew can hold several; each has its own name.
	// The name check and the save are one step, so two creates cannot both take the same name.
	crewWorkflowNamesMu.Lock()
	taken, nameErr := crewWorkflowNameTaken(r.Context(), project.Binding.ResourceID, input.Name, "")
	if nameErr != nil {
		crewWorkflowNamesMu.Unlock()
		http.Error(w, nameErr.Error(), http.StatusInternalServerError)
		return
	}
	if taken {
		crewWorkflowNamesMu.Unlock()
		http.Error(w, errCrewWorkflowNameTaken.Error(), http.StatusConflict)
		return
	}
	id := uuid.NewString()
	binding := crewExecutableBinding{ID: id, CrewID: project.Binding.ResourceID, CrewRoot: root, Root: "Workflow/" + id, Kind: "script", LinkedAgent: linkedAgent}
	if err := registerCrewExecutable(binding); err != nil {
		crewWorkflowNamesMu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("[CREW_EXECUTABLE] event=created id=%s crew=%s linked_agent=%s", binding.ID, binding.CrewID, binding.LinkedAgent)
	registerWorkflowOwner(binding.Root, project.OwnerID)
	if err := initializeCrewScriptSource(r.Context(), binding, input.Name, input.Description, icon); err != nil {
		crewWorkflowNamesMu.Unlock()
		http.Error(w, err.Error(), 500)
		return
	}
	crewWorkflowNamesMu.Unlock()
	if api.scheduler != nil {
		api.scheduler.InvalidateWorkflowManifestCache()
	}
	queueAppAutoLink(root, "workflow_created") // the new workflow joins the app its name matches (#8041)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(binding)
}

// PLAT-746-265: KB authorization also reads manifests directly from disk.
// Resolve both consumers and sources through the same trusted parent audience.
func init() { workflowkb.ManifestAuthority = crewExecutableKnowledgeAudience }

func crewExecutableKnowledgeAudience(root string, manifest workflowkb.Manifest) (workflowkb.Manifest, error) {
	binding, err := findCrewExecutable(root)
	if err != nil || binding == nil {
		return manifest, err
	}
	if manifest.ID != binding.ID {
		return manifest, fmt.Errorf("knowledge executable identity does not match its project")
	}
	id, ok := projectIdentityOf(binding.CrewRoot)
	if !ok {
		return manifest, fmt.Errorf("knowledge project is unavailable")
	}
	record, found := defaultProjectOwners().Lookup(id.Product, id.Folder)
	if !found || record.OwnerID == "" {
		return manifest, fmt.Errorf("knowledge project owner is unavailable")
	}
	manifest.CreatedBy = record.OwnerID
	// Keep source-specific writer opt-in; only audience/ownership are inherited.
	if manifest.Access == nil {
		manifest.Access = &struct {
			Owners           []string `json:"owners"`
			Readers          []string `json:"readers"`
			AllowedKBWriters []string `json:"allowed_kb_writers"`
		}{}
	}
	manifest.Access.Owners = append([]string{record.OwnerID}, crewCoOwnerIDs(binding.CrewRoot)...)
	// Its People (main owner, co-owners, Users, Teams) are its owners above; the dashboard's audience opens pages only (#4545).
	manifest.Access.Readers = nil
	manifest.Everyone = false
	return manifest, nil
}
