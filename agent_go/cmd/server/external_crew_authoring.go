package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"log"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspaceref"
	"github.com/manishiitg/coding-agent-loop/workspace/publication"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
	"gopkg.in/yaml.v3"
)

// External Crew authoring (crews:write): create a Crew from a local CLI,
// edit everything about it, and move it between accounts and servers as a
// portable spec. Every write reuses the path the app already uses for that
// part of a Crew: the server-side creation layout (writeCrewCreationManifests),
// the capability selection writer, the
// functions.json writer with project_functions_define's checks, and the project
// schedule service.
//
// Access: Crews have one owner (crew_access.go). Only the owner edits a Crew,
// exactly as in the app; every other user with the Crew product runs it.
// Disabled accounts and bot routes never write.

var externalCrewWriteTools = map[string]bool{"create_crew": true, "update_crew": true, "import_crew": true, "write_crew_file": true}

const (
	crewSpecKind          = "agentworks.crew"
	crewSpecSchemaVersion = 1
	crewSpecMaxFiles      = 200
	crewSpecMaxFilesBytes = 4 << 20
	crewSpecMaxFunctions  = 50
	crewSpecMaxSchedules  = 20
	crewSharingModel      = "A project has one main owner (its creator). A project on the server has co-owners who build it too (one People list: team_sync action=people; only the owner makes or unmakes a co-owner); a project on a Mac has its Team instead. New projects start Only me. Use Share (Only me / Chosen people / Everyone) to let others open it, ask it and call its functions; only its owner and co-owners or Team members edit it."
)

// crewSpec is the portable Crew definition: create_crew's input, export_crew's
// output and import_crew's input: identity, selected skills and project files.
type crewSpec struct {
	RootPath         string                         `json:"root_path,omitempty"`
	SchemaVersion    int                            `json:"schema_version,omitempty"`
	Kind             string                         `json:"kind,omitempty"`
	Name             string                         `json:"name"`
	ChatInstructions string                         `json:"chat_instructions,omitempty"`
	SelectedSkills   []string                       `json:"selected_skills,omitempty"`
	Files            map[string]string              `json:"files,omitempty"`
	Functions        []crewFunctionSpec             `json:"functions,omitempty"`
	Schedules        []crewScheduleSpec             `json:"schedules,omitempty"`
	LLMConfig        *workflowtypes.PresetLLMConfig `json:"llm_config,omitempty"`
}

// crewScheduleSpec is a project schedule as authors send it; omitted fields
// keep their current value on update.
type crewScheduleSpec struct {
	ID             string   `json:"id,omitempty"`
	Name           string   `json:"name,omitempty"`
	Description    string   `json:"description,omitempty"`
	Message        string   `json:"message,omitempty"`
	Messages       []string `json:"messages,omitempty"`
	CronExpression string   `json:"cron_expression,omitempty"`
	Timezone       string   `json:"timezone,omitempty"`
	CadenceHours   *int     `json:"cadence_hours,omitempty"`
	RunAt          string   `json:"run_at,omitempty"` // one-time: RFC3339 instant; replaces cron/cadence
	PreferredHour  *int     `json:"preferred_hour,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
	RunDestination string   `json:"run_destination,omitempty"`
}

func (spec crewScheduleSpec) applyTo(schedule *productschedule.Schedule) error {
	if value := strings.TrimSpace(spec.Name); value != "" {
		schedule.Name = value
	}
	if value := strings.TrimSpace(spec.Description); value != "" {
		schedule.Description = value
	}
	if len(spec.Messages) > 0 {
		schedule.Messages = nil
		for _, message := range spec.Messages {
			schedule.Messages = append(schedule.Messages, strings.TrimSpace(message))
		}
	} else if value := strings.TrimSpace(spec.Message); value != "" {
		schedule.Messages = []string{value}
	}
	// A schedule has exactly one timing form; naming a new one replaces the old.
	if value := strings.TrimSpace(spec.CronExpression); value != "" {
		schedule.CronExpression, schedule.CadenceHours, schedule.RunAt = value, 0, ""
	}
	if value := strings.TrimSpace(spec.Timezone); value != "" {
		schedule.Timezone = value
	}
	if spec.CadenceHours != nil {
		schedule.CadenceHours = *spec.CadenceHours
		if *spec.CadenceHours > 0 {
			schedule.CronExpression, schedule.RunAt = "", ""
		}
	}
	if value := strings.TrimSpace(spec.RunAt); value != "" {
		schedule.RunAt, schedule.CronExpression, schedule.CadenceHours = value, "", 0
	}
	if spec.PreferredHour != nil {
		hour := *spec.PreferredHour
		schedule.PreferredHour = &hour
	}
	if spec.Enabled != nil {
		schedule.Enabled = *spec.Enabled
	}
	if strings.TrimSpace(spec.RunDestination) != "" {
		destination, err := parseRunDestination(spec.RunDestination)
		if err != nil {
			return err
		}
		destination.apply(schedule)
	}
	return nil
}

// newSchedule builds a new, validated schedule from spec (enabled unless the
// spec says otherwise).
func (spec crewScheduleSpec) newSchedule() (productschedule.Schedule, error) {
	schedule := productschedule.Schedule{ID: uuid.NewString(), Enabled: true}
	if err := spec.applyTo(&schedule); err != nil {
		return schedule, err
	}
	return schedule, productschedule.Validate(schedule)
}

func crewScheduleSpecFrom(schedule productschedule.Schedule, withID bool) crewScheduleSpec {
	enabled := schedule.Enabled
	out := crewScheduleSpec{
		Name: schedule.Name, Description: schedule.Description, Messages: append([]string(nil), schedule.Messages...),
		CronExpression: schedule.CronExpression, RunAt: schedule.RunAt, Timezone: schedule.Timezone, PreferredHour: schedule.PreferredHour,
		Enabled: &enabled, RunDestination: scheduleRunDestination(schedule),
	}
	if schedule.CadenceHours > 0 {
		hours := schedule.CadenceHours
		out.CadenceHours = &hours
	}
	if withID {
		out.ID = schedule.ID
	}
	return out
}

// crewIdentityChecks applies the name limit the Crew identity tool (set_work_identity) and Builder creation enforce. A
// project has a name and no description (owner, 25 Nov): its agents keep their own purposes.
func crewIdentityChecks(name string) error {
	if name == "" || utf8.RuneCountInString(name) > 60 {
		return fmt.Errorf("crew name must be 1-60 characters")
	}
	return nil
}

// crewSpecFilePath confines one spec file to the Crew's ordinary project
// files: never its manifests, functions.json (edited through functions),
// private chats (builder/), databases (db/) or git metadata.
func crewSpecFilePath(root, rel string) (string, error) {
	clean := strings.TrimSpace(rel)
	if clean == "" || path.IsAbs(clean) || path.Clean(clean) != clean || strings.HasPrefix(clean, "../") || clean == crewFunctionsFileName || clean == ".git" || strings.HasPrefix(clean, ".git/") {
		return "", fmt.Errorf("file path %q is not an editable project file", rel)
	}
	full, ok := confineSharedProjectPath(root, clean)
	if !ok {
		return "", fmt.Errorf("file path %q is not an editable project file", rel)
	}
	return full, nil
}

func checkCrewSpecFiles(files map[string]string) error {
	if len(files) > crewSpecMaxFiles {
		return fmt.Errorf("at most %d files per call", crewSpecMaxFiles)
	}
	total := 0
	for rel, content := range files {
		if _, err := crewSpecFilePath("crew", rel); err != nil {
			return err
		}
		if len(content) > sharedProjectFileContentCap || isSharedProjectBinaryContent(content) {
			return fmt.Errorf("file %q must be text up to %d bytes", rel, sharedProjectFileContentCap)
		}
		total += len(content)
	}
	if total > crewSpecMaxFilesBytes {
		return fmt.Errorf("files may total at most %d bytes", crewSpecMaxFilesBytes)
	}
	return nil
}

func writeCrewSpecFiles(ctx context.Context, root string, files map[string]string) error {
	names := make([]string, 0, len(files))
	for rel := range files {
		names = append(names, rel)
	}
	sort.Strings(names)
	for _, rel := range names {
		full, err := crewSpecFilePath(root, rel)
		if err != nil {
			return err
		}
		if err := createWorkspaceFolder(ctx, path.Dir(full)); err != nil {
			return fmt.Errorf("create folder for %s: %w", rel, err)
		}
		if err := writeRawFileToWorkspace(ctx, full, files[rel]); err != nil {
			return fmt.Errorf("write %s: %w", rel, err)
		}
	}
	return nil
}

func crewLocalSkillManifest(name string) string { return "skills/" + name + "/SKILL.md" }

func projectSkillDefinition(rel string) bool {
	return strings.HasPrefix(rel, "skills/") && strings.HasSuffix(rel, "/SKILL.md") && strings.Count(rel, "/") == 2
}

// Default new definitions and retain guidance-only on ordinary rewrites. Never infer author
// intent from a missing flag at discovery time: imports and legacy installs
// use the defaults of their own format.
func authoredSkillDocument(project, rel, content, previous string, exists bool) string {
	if !projectSkillDefinition(rel) {
		return content
	}
	front, _, err := skills.ParseSkillFile(content)
	if err != nil || front.UserInvocable != nil {
		return content
	}
	if exists {
		old, _, err := skills.ParseSkillFile(previous)
		if err != nil || old.UserInvocable == nil || *old.UserInvocable {
			return content
		}
	}
	// Keep comments, unknown metadata and the original body byte-for-byte.
	eol := "\n"
	if strings.HasPrefix(content, "---\r\n") {
		eol = "\r\n"
	}
	updated := "---" + eol + "user-invocable: false" + content[3:]
	if _, _, err := skills.ParseSkillFile(updated); err != nil {
		// A flow-style map or null flag cannot take another block key.
		header, body, _ := strings.Cut(content[3:], "\n---")
		var fields map[string]yaml.Node
		if yaml.Unmarshal([]byte(header), &fields) != nil || fields == nil {
			return content
		}
		fields["user-invocable"] = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"}
		data, err := yaml.Marshal(fields)
		if err != nil {
			return content
		}
		updated = "---\n" + string(data) + "---" + body
	}
	log.Printf("[PROJECT_SKILL] event=author_default project=%q existing=%t folder=%q user_invocable=false", project, exists, path.Base(path.Dir(rel)))
	return updated
}

// checkCrewSkillsAvailable accepts built-in skills and project-local skills (skills/<name>/SKILL.md) either already in
// the Crew or arriving in this same call. Unknown names fail before anything
// is written.
func checkCrewSkillsAvailable(ctx context.Context, root string, names []string, incoming map[string]string) error {
	builtinScope := root
	if builtinScope == "" {
		builtinScope = "Crew"
	}
	for _, name := range names {
		if skills.IsBuiltinSkillIn(builtinScope, name) {
			continue
		}
		if _, ok := incoming[crewLocalSkillManifest(name)]; ok {
			continue
		}
		if root != "" {
			if _, found, err := readFileFromWorkspace(ctx, root+"/"+crewLocalSkillManifest(name)); err == nil && found {
				continue
			}
		}
		if root != "" {
			if _, err := skills.GetSkillIn(getWorkspaceAPIURL(), root, name); err == nil {
				continue
			}
		}
		return fmt.Errorf("skill %q is not installed in this project; ship it under files as %s or install it in this project", name, crewLocalSkillManifest(name))
	}
	return nil
}

// normalizeCrewSpec trims and checks a whole spec without touching storage
// (skill availability aside), so a bad spec never leaves a half-made Crew.
func normalizeCrewSpec(spec crewSpec) (crewSpec, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	var instructionsErr error
	spec.ChatInstructions, instructionsErr = workflowtypes.NormalizeChatInstructions(spec.ChatInstructions)
	if instructionsErr != nil {
		return spec, instructionsErr
	}
	if config := spec.LLMConfig; config != nil {
		if config.SchemaVersion != 2 || config.Mode != workflowtypes.LLMConfigModeExplicit && config.Mode != workflowtypes.LLMConfigModeProviderProfile {
			return spec, fmt.Errorf("choose an existing model configuration")
		}
		if config.Mode == workflowtypes.LLMConfigModeExplicit && (config.BuilderLLM == nil || strings.TrimSpace(config.BuilderLLM.Provider) == "" || strings.TrimSpace(config.BuilderLLM.ModelID) == "") || config.Mode == workflowtypes.LLMConfigModeProviderProfile && strings.TrimSpace(config.Provider) == "" {
			return spec, fmt.Errorf("choose a provider and model for this project")
		}
	}
	if spec.Kind != "" && spec.Kind != crewSpecKind {
		return spec, fmt.Errorf("spec kind must be %q", crewSpecKind)
	}
	if spec.SchemaVersion > crewSpecSchemaVersion {
		return spec, fmt.Errorf("spec schema_version %d is newer than this server supports (%d)", spec.SchemaVersion, crewSpecSchemaVersion)
	}
	if err := crewIdentityChecks(spec.Name); err != nil {
		return spec, err
	}
	names, err := validateCrewCreationNames("skill", spec.SelectedSkills)
	if err != nil {
		return spec, err
	}
	spec.SelectedSkills = names
	if err := checkCrewSpecFiles(spec.Files); err != nil {
		return spec, err
	}
	if len(spec.Functions) > crewSpecMaxFunctions || len(spec.Schedules) > crewSpecMaxSchedules {
		return spec, fmt.Errorf("at most %d functions and %d schedules", crewSpecMaxFunctions, crewSpecMaxSchedules)
	}
	seen := map[string]bool{}
	for i := range spec.Functions {
		spec.Functions[i] = spec.Functions[i].normalized()
		if err := spec.Functions[i].validate(); err != nil {
			return spec, fmt.Errorf("function %q: %w", spec.Functions[i].Name, err)
		}
		if seen[spec.Functions[i].Name] {
			return spec, fmt.Errorf("function %q is declared twice", spec.Functions[i].Name)
		}
		seen[spec.Functions[i].Name] = true
	}
	for i, schedule := range spec.Schedules {
		if _, err := schedule.newSchedule(); err != nil {
			return spec, fmt.Errorf("schedule %d: %w", i+1, err)
		}
	}
	return spec, nil
}

// externalCrewAuthorGate is the account-level half of every Crew write:
// a signed-in, enabled person account (not a bot route) that may use the
// Crew product. Ownership of an existing Crew is checked separately.
func externalCrewAuthorGate(claims *UserClaims) (int, string) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		return http.StatusUnauthorized, "Sign in to AgentWorks."
	}
	if userAccessForClaims(claims).Disabled {
		return http.StatusForbidden, "This account is disabled."
	}
	if workflowAccessForClaims(claims) == WorkflowAccessRead {
		return http.StatusForbidden, "This connection cannot create or edit projects. Sign in to your own account to build one."
	}
	if !productEnabled("work") || !userAllowedProduct(claims, "work") {
		return http.StatusForbidden, "The project product is not available to this account."
	}
	return 0, ""
}

// crewCreateGate is externalCrewAuthorGate plus the account's create permission: "can create" is the one switch for
// making new workflows, Relays and Crews. An editor or viewer edits and uses what exists but makes no new Crew.
func crewCreateGate(claims *UserClaims) (int, string) {
	if status, message := externalCrewAuthorGate(claims); status != 0 {
		return status, message
	}
	if !userAccessForClaims(claims).CanCreateIn("work") {
		return http.StatusForbidden, "This account cannot create projects. An administrator can allow it under the account's create permissions."
	}
	return 0, ""
}

func (api *StreamingAPI) externalCrewAuthoringCall(w http.ResponseWriter, r *http.Request, name string, args map[string]any) {
	ctx := r.Context()
	claims := GetUserFromContext(ctx)
	if externalCrewWriteTools[name] {
		if status, message := externalCrewAuthorGate(claims); status != 0 {
			externalError(w, status, "forbidden", message)
			return
		}
	}
	switch name {
	case "write_crew_file":
		api.externalWriteCrewFile(w, r, claims, args)
	case "create_crew", "import_crew":
		if status, message := crewCreateGate(claims); status != 0 {
			externalError(w, status, "forbidden", message)
			return
		}
		// A new Crew is outside any Crew list a bounded token names; only
		// a connection reaching all of the user's Crews may mint one.
		if claims.AccessToken != nil && !claims.AccessToken.AllCrews {
			externalError(w, http.StatusForbidden, "insufficient_scope", "Creating a project needs a connection that covers all your projects.")
			return
		}
		var spec crewSpec
		raw := any(args)
		if name == "import_crew" {
			raw = args["spec"]
		}
		if err := remarshalExternalArgs(raw, &spec); err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return
		}
		projectID := uuid.NewString()
		if name == "create_crew" {
			for rel, content := range spec.Files {
				spec.Files[rel] = authoredSkillDocument(projectID, strings.TrimSpace(rel), content, "", false)
			}
		}
		enableSchedules := name == "create_crew"
		if name == "import_crew" {
			enableSchedules, _ = args["enable_schedules"].(bool)
		}
		crewID, setupErr := api.createWorkspaceFromSpec(ctx, claims, "work", spec, enableSchedules, projectID)
		if setupErr != nil && crewID == "" {
			externalError(w, http.StatusBadRequest, "crew_not_created", externalCrewCreateError(crewID, setupErr))
			return
		}
		crew, manifest, summary, ok := api.externalCrewResolve(ctx, claims, crewID)
		if !ok {
			out := map[string]any{"crew_id": crewID, "created": true}
			if setupErr != nil {
				out["warnings"] = []string{projectCreationWarning(setupErr)}
			}
			externalJSON(w, out)
			return
		}
		out := externalCrewDescription(ctx, crew, manifest, summary)
		out["created"] = true
		if setupErr != nil {
			out["warnings"] = []string{projectCreationWarning(setupErr)}
		}
		externalJSON(w, out)
	case "update_crew", "export_crew":
		crew, manifest, summary, ok := api.externalCrewResolve(ctx, claims, externalArg(args, "crew_id"))
		if !ok {
			externalError(w, http.StatusNotFound, "not_found", "Project not found or not allowed for this connection.")
			return
		}
		// Export carries the Crew's skill files and function instructions,
		// which Run-mode users never see; only those who build the Crew (its owner and Team) may take it away.
		if !crew.OwnedByCaller {
			externalError(w, http.StatusForbidden, "forbidden", fmt.Sprintf("Only the people who build this project (its owner, %v, and its Team) can %s it.", summary["owner"], strings.TrimSuffix(name, "_crew")))
			return
		}
		if name == "update_crew" && refuseCrewOwnerOnline(w, r, manifest.ID, claims.UserID) {
			return
		}
		if name == "export_crew" {
			spec, err := exportCrewSpec(ctx, crew, manifest)
			if err != nil {
				externalError(w, http.StatusBadGateway, "workspace_unavailable", err.Error())
				return
			}
			externalJSON(w, map[string]any{"spec": spec})
			return
		}
		var update crewUpdate
		if err := remarshalExternalArgs(args, &update); err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return
		}
		if err := api.updateCrewFromSpec(ctx, claims, crew, manifest, update); err != nil {
			externalError(w, http.StatusBadRequest, "update_failed", err.Error())
			return
		}
		crew, manifest, summary, ok = api.externalCrewResolve(ctx, claims, manifest.ID)
		if !ok {
			externalJSON(w, map[string]any{"crew_id": manifest.ID, "updated": true})
			return
		}
		out := externalCrewDescription(ctx, crew, manifest, summary)
		out["updated"] = true
		if full, _ := args["return_spec"].(bool); !full {
			out = externalCrewUpdateReply(out, update)
		}
		externalJSON(w, out)
	default:
		externalError(w, http.StatusNotFound, "unknown_tool", "Tool is not exposed by this API.")
	}
}

func externalCrewCreateError(crewID string, err error) string {
	if crewID == "" {
		return err.Error()
	}
	return fmt.Sprintf("Project %s was created but not finished: %v. Fix it with workspace action=update.", crewID, err)
}

func remarshalExternalArgs(raw any, out any) error {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, out)
}

// createCrewFromSpec creates a Crew in the caller's own tree with the UI
// creation layout, then applies files, skills, functions and
// schedules. The spec is fully checked first; a later storage failure
// returns the new Crew's ID so the author can finish it with update_crew.
func (api *StreamingAPI) createCrewFromSpec(ctx context.Context, claims *UserClaims, spec crewSpec, enableSchedules bool) (string, error) {
	return api.createWorkspaceFromSpec(ctx, claims, "work", spec, enableSchedules)
}

func (api *StreamingAPI) createWorkspaceFromSpec(ctx context.Context, claims *UserClaims, profileID string, spec crewSpec, enableSchedules bool, reservedID ...string) (string, error) {
	creation := workspaceCreation{}
	if len(reservedID) > 0 {
		creation.ReservedID = reservedID[0]
	}
	return api.createWorkspace(ctx, claims, profileID, spec, enableSchedules, creation)
}

// workspaceCreation carries what only server code may choose for a new Crew: its identity.
type workspaceCreation struct {
	MineFor     string
	SyncBinding *crewroot.SyncBinding
	ReservedID  string
	Restore     bool
	// TeamLink: the server copy of the caller's own Mac project, made when they start its Team (crewSync create).
	// It is checked with projectLinkGate, which does not need the account's create permission (#7308).
	TeamLink bool
}

func (api *StreamingAPI) createWorkspace(ctx context.Context, claims *UserClaims, profileID string, spec crewSpec, enableSchedules bool, creation workspaceCreation) (string, error) {
	if len(spec.Functions) > 0 {
		if err := requireServerInteractive("crew_create_with_functions"); err != nil {
			return "", err
		}
	}
	if creation.TeamLink {
		if creation.SyncBinding == nil || creation.SyncBinding.Mode != "relay" || creation.SyncBinding.Side != "server" || len(spec.Functions) > 0 || len(spec.Schedules) > 0 || len(spec.Files) > 0 || spec.RootPath != "" {
			return "", fmt.Errorf("a Team link is an empty server copy of a Mac project")
		}
		if status, message, reason := projectLinkGate(claims, profileID); status != 0 {
			user := ""
			if claims != nil {
				user = logUsernameForUserID(claims.UserID)
			}
			log.Printf("[CREW_RELAY] event=team_link_refused user=%s reason=%s", user, reason)
			return "", &crewSyncFailure{Code: "team_link_refused", Message: message, Status: status}
		}
	} else if status, message := projectCreationGate(claims, profileID); status != 0 {
		return "", fmt.Errorf("%s", message)
	}
	spec, err := normalizeCrewSpec(spec)
	if err != nil {
		return "", err
	}
	if spec.RootPath != "" {
		spec.RootPath, err = validateNewLocalCrewRoot(spec.RootPath)
		if err != nil {
			return "", err
		}
	}
	if err := checkCrewSkillsAvailable(ctx, "", spec.SelectedSkills, spec.Files); err != nil {
		return "", err
	}
	if len(spec.Schedules) > 0 && api.projectActions == nil {
		return "", fmt.Errorf("schedules are unavailable on this server")
	}
	if api.agentProfiles == nil {
		return "", fmt.Errorf("the project product is unavailable")
	}
	userID := claims.UserID
	profile, err := api.agentProfiles.Resolve(profileID, 0, userID)
	if err != nil {
		return "", err
	}
	projectsRoot, err := projectProfileProjectsRoot(profile, userID)
	if err != nil {
		return "", fmt.Errorf("invalid project projects root: %w", err)
	}
	runtimeRoot := crewCreationRoot(profileID, agentProfileRuntimeWorkspace(userID, projectsRoot))
	crewID := uuid.NewString()
	if creation.ReservedID != "" {
		if _, err := uuid.Parse(creation.ReservedID); err != nil {
			return "", fmt.Errorf("invalid reserved project identity")
		}
		crewID = creation.ReservedID
	}
	workspacePath := crewCreationPath(runtimeRoot, spec.Name, crewID[:8])
	if projectExistsAtPath(ctx, workspacePath) {
		return "", fmt.Errorf("crew folder collision; retry")
	}
	if _, err := writeCrewCreationManifests(ctx, userID, profile, profileID, "", spec.Name, crewID, workspacePath, nil, crewCreationOptions{MineFor: creation.MineFor, SyncBinding: creation.SyncBinding, LLMConfig: spec.LLMConfig, LocalRoot: spec.RootPath, Restore: creation.Restore}); err != nil {
		return "", err
	}
	if spec.ChatInstructions != "" {
		if err := updateCrewChatInstructions(ctx, workspacePath, spec.ChatInstructions); err != nil {
			return crewID, err
		}
	}
	if folder, shared := workspaceref.MustParse(workspacePath).SharedProject(); shared {
		defer ensureSharedCrewFolderAccess(folder, userID)
	}
	if err := writeCrewSpecFiles(ctx, workspacePath, spec.Files); err != nil {
		return crewID, err
	}
	if err := applyCrewCreationSelections(ctx, profileID, workspacePath, spec.SelectedSkills, nil, nil); err != nil {
		return crewID, err
	}
	if len(spec.Functions) > 0 {
		target := triggerTarget{Kind: triggerCallerCrew, Path: workspacePath, Label: spec.Name, CrewID: crewID, CrewProfile: profileID, CrewOwner: sanitizeUserIDForPath(userID)}
		functions := []crewFunction{}
		now := time.Now().UTC()
		for _, fn := range spec.Functions {
			functions, _ = upsertCrewFunction(functions, fn, externalCrewAuthorStamp(claims), now)
		}
		if err := writeCrewFunctions(ctx, target, functions); err != nil {
			return crewID, err
		}
	}
	for _, scheduleSpec := range spec.Schedules {
		schedule, _ := scheduleSpec.newSchedule()
		if !enableSchedules {
			schedule.Enabled = false
		}
		if _, err := api.projectActions.CreateProjectSchedule(ctx, userID, profileID, crewID, schedule); err != nil {
			return crewID, fmt.Errorf("schedule %q: %w", schedule.Name, err)
		}
	}
	return crewID, nil
}

func externalCrewAuthorStamp(claims *UserClaims) string {
	return externalCrewCaller(claims).Label
}

// crewUpdate is update_crew's input: identity fields plus optional sections.
type crewUpdate struct {
	CrewID string  `json:"crew_id"`
	Name   *string `json:"name"`
	Skills *struct {
		Set    *[]string `json:"set"`
		Add    []string  `json:"add"`
		Remove []string  `json:"remove"`
	} `json:"skills"`
	Functions *struct {
		Upsert []crewFunctionSpec `json:"upsert"`
		Delete []string           `json:"delete"`
	} `json:"functions"`
	Schedules *struct {
		Add    []crewScheduleSpec `json:"add"`
		Update []crewScheduleSpec `json:"update"`
		Remove []string           `json:"remove"`
	} `json:"schedules"`
	Files       map[string]string `json:"files"`
	RemoveFiles []string          `json:"remove_files"`
}

// updateCrewFromSpec checks every section before writing any of them, then
// applies identity, files, skills, functions and schedules in that order.
func (api *StreamingAPI) updateCrewFromSpec(ctx context.Context, claims *UserClaims, crew crewProjectBinding, manifest productProjectManifest, update crewUpdate) error {
	root := crew.Binding.WorkspacePath
	if reason := publishedWriteRefusal(ctx, root); reason != "" {
		return fmt.Errorf("%s", reason)
	}
	trimmed := func(value *string) *string {
		if value == nil {
			return nil
		}
		out := strings.TrimSpace(*value)
		return &out
	}
	name := trimmed(update.Name)
	identityChanged := name != nil
	if identityChanged {
		if err := crewIdentityChecks(*name); err != nil {
			return err
		}
	}
	if err := checkCrewSpecFiles(update.Files); err != nil {
		return err
	}
	for _, rel := range update.RemoveFiles {
		if _, err := crewSpecFilePath(root, rel); err != nil {
			return err
		}
	}
	var skillSet, skillAdd, skillRemove []string
	if update.Skills != nil {
		var err error
		if update.Skills.Set != nil {
			if skillSet, err = validateCrewCreationNames("skill", *update.Skills.Set); err != nil {
				return err
			}
		}
		if skillAdd, err = validateCrewCreationNames("skill", update.Skills.Add); err != nil {
			return err
		}
		if skillRemove, err = validateCrewCreationNames("skill", update.Skills.Remove); err != nil {
			return err
		}
		if err := checkCrewSkillsAvailable(ctx, root, append(append([]string{}, skillSet...), skillAdd...), update.Files); err != nil {
			return err
		}
	}
	target := triggerTarget{Kind: triggerCallerCrew, Path: root, Label: manifest.displayTitle(), CrewID: manifest.ID, CrewProfile: manifest.Product, CrewOwner: crew.OwnerID}
	var functions []crewFunction
	if update.Functions != nil {
		if len(update.Functions.Upsert) > 0 {
			if err := requireServerInteractive("function_define"); err != nil {
				return err
			}
		}
		var err error
		if functions, err = readCrewFunctions(ctx, target); err != nil {
			return err
		}
		if len(update.Functions.Upsert) > crewSpecMaxFunctions {
			return fmt.Errorf("at most %d functions per call", crewSpecMaxFunctions)
		}
		for i := range update.Functions.Upsert {
			update.Functions.Upsert[i] = update.Functions.Upsert[i].normalized()
			if err := update.Functions.Upsert[i].validate(); err != nil {
				return fmt.Errorf("function %q: %w", update.Functions.Upsert[i].Name, err)
			}
		}
		for _, remove := range update.Functions.Delete {
			if _, found := findCrewFunction(functions, strings.TrimSpace(remove)); !found {
				return fmt.Errorf("crew has no function %q", remove)
			}
		}
	}
	var scheduleAdds []productschedule.Schedule
	// A retry after a dropped connection must be safe: an add whose name already exists is already there, and a
	// remove of an id that is gone is already removed (PLAT-837).
	scheduleExists := map[string]bool{}
	scheduleNames := map[string]bool{}
	if update.Schedules != nil {
		if api.projectActions == nil {
			return fmt.Errorf("schedules are unavailable on this server")
		}
		current := map[string]productschedule.Schedule{}
		for _, schedule := range manifest.Schedules {
			current[schedule.ID] = schedule
			scheduleExists[schedule.ID] = true
			scheduleNames[strings.ToLower(strings.TrimSpace(schedule.Name))] = true
		}
		for i, spec := range update.Schedules.Add {
			schedule, err := spec.newSchedule()
			if err != nil {
				return fmt.Errorf("new schedule %d: %w", i+1, err)
			}
			if name := strings.ToLower(strings.TrimSpace(schedule.Name)); name != "" && scheduleNames[name] {
				continue
			}
			scheduleNames[strings.ToLower(strings.TrimSpace(schedule.Name))] = true
			scheduleAdds = append(scheduleAdds, schedule)
		}
		for _, spec := range update.Schedules.Update {
			existing, ok := current[strings.TrimSpace(spec.ID)]
			if !ok {
				return fmt.Errorf("crew has no schedule %q", spec.ID)
			}
			if err := spec.applyTo(&existing); err != nil {
				return err
			}
			if err := productschedule.Validate(existing); err != nil {
				return err
			}
		}
	}

	if identityChanged {
		if err := updateCrewIdentity(ctx, root, name); err != nil {
			return err
		}
	}
	for rel, content := range update.Files {
		clean := strings.TrimSpace(rel)
		if !projectSkillDefinition(clean) {
			continue
		}
		previous, exists, err := readFileFromWorkspace(ctx, root+"/"+clean)
		if err != nil {
			return err
		}
		update.Files[rel] = authoredSkillDocument(crew.Binding.ResourceID, clean, content, previous, exists)
	}
	if err := writeCrewSpecFiles(ctx, root, update.Files); err != nil {
		return err
	}
	for _, rel := range update.RemoveFiles {
		full, _ := crewSpecFilePath(root, rel)
		if err := deleteWorkspaceFile(ctx, full); err != nil {
			return fmt.Errorf("remove %s: %w", rel, err)
		}
	}
	if update.Skills != nil {
		if err := updateProductSelectedSkills(ctx, manifest.Product, root, func(current []string) []string {
			if update.Skills.Set != nil {
				current = skillSet
			}
			drop := map[string]bool{}
			for _, name := range skillRemove {
				drop[name] = true
			}
			next := []string{}
			for _, name := range append(append([]string{}, current...), skillAdd...) {
				if !drop[name] {
					next = append(next, name)
				}
			}
			return next
		}); err != nil {
			return fmt.Errorf("update skills: %w", err)
		}
	}
	if update.Functions != nil {
		now := time.Now().UTC()
		for _, fn := range update.Functions.Upsert {
			functions, _ = upsertCrewFunction(functions, fn, externalCrewAuthorStamp(claims), now)
		}
		drop := map[string]bool{}
		for _, name := range update.Functions.Delete {
			drop[strings.TrimSpace(name)] = true
		}
		kept := functions[:0]
		for _, fn := range functions {
			if !drop[fn.Name] {
				kept = append(kept, fn)
			}
		}
		if err := writeCrewFunctions(ctx, target, kept); err != nil {
			return err
		}
	}
	if update.Schedules != nil {
		userID := claims.UserID
		for _, schedule := range scheduleAdds {
			if _, err := api.projectActions.CreateProjectSchedule(ctx, userID, manifest.Product, manifest.ID, schedule); err != nil {
				return fmt.Errorf("schedule %q: %w", schedule.Name, err)
			}
		}
		for _, spec := range update.Schedules.Update {
			var applyErr error
			if _, err := api.projectActions.UpdateProjectSchedule(ctx, userID, projectScheduleJobID(manifest.Product, manifest.ID, strings.TrimSpace(spec.ID)), func(schedule *productschedule.Schedule) {
				applyErr = spec.applyTo(schedule)
			}); err != nil {
				return fmt.Errorf("schedule %q: %w", spec.ID, err)
			}
			if applyErr != nil {
				return applyErr
			}
		}
		for _, id := range update.Schedules.Remove {
			if !scheduleExists[strings.TrimSpace(id)] {
				continue
			}
			if err := api.projectActions.DeleteProjectSchedule(ctx, userID, projectScheduleJobID(manifest.Product, manifest.ID, strings.TrimSpace(id))); err != nil {
				return fmt.Errorf("schedule %q: %w", id, err)
			}
		}
	}
	return nil
}

// updateCrewIdentity renames a Crew: its one name is the manifest title (owner, 2 Dec), the same field set_work_identity
// writes; unrelated manifest fields pass through untouched.
func updateCrewIdentity(ctx context.Context, root string, name *string) error {
	if name == nil {
		return nil
	}
	manifestPath := root + "/product.json"
	lock := productConversationRegistryMutex(manifestPath)
	lock.Lock()
	defer lock.Unlock()
	raw, found, err := readFileFromWorkspace(ctx, manifestPath)
	if err != nil || !found {
		return firstError(err, fmt.Errorf("crew manifest not found"))
	}
	var document map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		return fmt.Errorf("decode crew manifest: %w", err)
	}
	document["title"] = *name
	delete(document, "identity")
	document["updated_at"] = time.Now().UTC().Format(time.RFC3339)
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	return writeFileToWorkspace(ctx, manifestPath, string(encoded)+"\n")
}

// exportCrewSpec renders a Crew as a portable spec: identity, skills with
// the project-local skill files they need, declared functions, schedules
// (without IDs). Private areas (chats,
// databases, MEMORY.md, secrets, model connections) are never exported.
func exportCrewSpec(ctx context.Context, crew crewProjectBinding, manifest productProjectManifest) (crewSpec, error) {
	root := crew.Binding.WorkspacePath
	spec := crewSpec{
		SchemaVersion: crewSpecSchemaVersion, Kind: crewSpecKind,
		Name:             manifest.displayTitle(),
		ChatInstructions: manifest.ChatInstructions,
		SelectedSkills:   append([]string(nil), manifest.Capabilities.SelectedSkills...),
	}
	files := map[string]string{}
	for _, name := range spec.SelectedSkills {
		folder := root + "/skills/" + name
		listing, exists, err := listWorkspaceFolder(ctx, folder, sharedProjectFileTreeDepth)
		if err != nil || !exists {
			continue
		}
		entries, _ := flattenSharedProjectFiles(root, listing)
		for _, entry := range entries {
			if entry.Type != "file" || !strings.HasPrefix(entry.Path, "skills/"+name+"/") {
				continue
			}
			content, found, err := readFileFromWorkspace(ctx, root+"/"+entry.Path)
			if err != nil {
				return spec, fmt.Errorf("read %s: %w", entry.Path, err)
			}
			if found && len(content) <= sharedProjectFileContentCap && !isSharedProjectBinaryContent(content) {
				files[entry.Path] = content
			}
		}
	}
	if len(files) > 0 {
		spec.Files = files
	}
	target := triggerTarget{Kind: triggerCallerCrew, Path: root, Label: manifest.displayTitle(), CrewID: manifest.ID, CrewProfile: manifest.Product, CrewOwner: crew.OwnerID}
	functions, err := readCrewFunctions(ctx, target)
	if err != nil {
		return spec, err
	}
	for _, fn := range functions {
		spec.Functions = append(spec.Functions, crewFunctionSpec{Name: fn.Name, Description: fn.Description, Instructions: fn.Instructions, InputSchema: fn.InputSchema, ResultSchema: fn.ResultSchema, Execution: fn.Execution, Agent: fn.Agent, RequireApproval: fn.RequireApproval})
	}
	for _, schedule := range manifest.Schedules {
		spec.Schedules = append(spec.Schedules, crewScheduleSpecFrom(schedule, false))
	}
	return spec, nil
}

// externalCrewDescription is get_crew's answer: the full editable spec plus
// ownership and how the caller may use the Crew.
func externalCrewDescription(ctx context.Context, crew crewProjectBinding, manifest productProjectManifest, summary map[string]interface{}) map[string]any {
	label := fmt.Sprint(summary["name"])
	schedules := []crewScheduleSpec{}
	for _, schedule := range manifest.Schedules {
		schedules = append(schedules, crewScheduleSpecFrom(schedule, true))
	}
	yourAccess := "run"
	if crew.OwnedByCaller {
		yourAccess = "owner"
		if crew.CoOwner {
			yourAccess = "co_owner"
		}
	}
	out := map[string]any{
		"crew_id": manifest.ID, "name": label,
		"chat_instructions": manifest.ChatInstructions,
		"owner":             summary["owner"],
		"skills":            append([]string{}, manifest.Capabilities.SelectedSkills...),
		"schedules":         schedules,
		"functions":         externalCrewFunctionSummaries(ctx, crew, manifest, label),
		"access": map[string]any{
			"owner": summary["owner"], "your_access": yourAccess, "can_edit": crew.OwnedByCaller,
			"sharing": crewSharingModel,
		},
	}
	if files := crewFilesPath(crew.Binding.WorkspacePath); files != crew.Binding.WorkspacePath {
		out["files_path"] = files
		out["user_files_prefix"] = "_files/"
	}
	if llm := manifest.Capabilities.LLMConfig; llm != nil {
		out["model"] = map[string]any{"mode": llm.Mode, "provider": llm.Provider}
	}
	return out
}

// externalCrewSpecSchemas returns the catalog schema for a crew spec's
// properties plus the function and schedule item schemas update_crew reuses.
func externalCrewSpecSchemas() (map[string]any, map[string]any, map[string]any) {
	str := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	jsonSchema := map[string]any{"type": "object", "description": "JSON Schema subset: type object|array|string|number|integer|boolean, properties, required, items, enum."}
	fnSpec := map[string]any{"type": "object", "additionalProperties": false, "required": []any{"name", "description", "instructions"}, "properties": map[string]any{
		"name":          str("snake_case function name, e.g. triage_ticket."),
		"description":   str("What the function does, for callers."),
		"instructions":  str("What the project does when this function is called."),
		"input_schema":  jsonSchema,
		"result_schema": jsonSchema,
		"execution":        map[string]any{"type": "string", "enum": []any{"tab", runDestinationNew}, "description": crewFunctionExecutionHelp},
		"agent":            map[string]any{"type": "string", "description": crewFunctionAgentHelp},
		"require_approval": map[string]any{"type": "boolean", "description": "Ask a maintainer to approve via Needs you before running when called by someone else (default false)."},
	}}
	scheduleSpec := map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
		"id":              str("Schedule ID (update only; from workspace action=get)."),
		"name":            str("Schedule name."),
		"description":     str("Optional note."),
		"message":         str("The instruction sent to the project on each run."),
		"messages":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Several instructions, sent one turn at a time."},
		"cron_expression": str("Five-field cron, e.g. 0 9 * * 1-5."),
		"timezone":        str("IANA timezone, e.g. Asia/Kolkata."),
		"cadence_hours":   map[string]any{"type": "integer", "minimum": 0, "description": "Run this many hours after the last run (instead of cron)."},
		"preferred_hour":  map[string]any{"type": "integer", "minimum": 0, "maximum": 23},
		"enabled":         map[string]any{"type": "boolean"},
		"run_destination": map[string]any{"type": "string", "enum": runDestinationEnumAny(), "description": runDestinationHelp},
	}}
	props := map[string]any{
		"root_path":         str("Local app only, at creation: full path of an existing folder to use directly. Project resources are kept in its .agentworks folder; existing files and instructions are preserved. Omit for a managed folder."),
		"schema_version":    map[string]any{"type": "integer"},
		"kind":              map[string]any{"type": "string", "enum": []any{crewSpecKind}},
		"name":              map[string]any{"type": "string", "minLength": 1, "maxLength": 60, "description": "Display name."},
		"chat_instructions": map[string]any{"type": "string", "maxLength": workflowtypes.ChatInstructionsLimit, "description": "Optional shared app chat guidance. No secrets; never grants authority."},
		"selected_skills":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Skill folder names: built-in, installed on the server, or shipped under files as skills/<name>/SKILL.md."},
		"files":             map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Project-relative text files (path -> content), e.g. skills/<name>/SKILL.md. Manifests, functions.json, builder/ and db/ are refused."},
		"functions":         map[string]any{"type": "array", "items": fnSpec},
		"schedules":         map[string]any{"type": "array", "items": scheduleSpec},
	}
	return props, fnSpec, scheduleSpec
}

// externalCrewUpdateReply is update_crew's answer unless the caller asks for the whole spec (return_spec): what was
// applied and the Crew's current names, not every function's instructions and schemas, which cost thousands of tokens
// for a one-file change. get_crew returns the full description.
func externalCrewUpdateReply(full map[string]any, update crewUpdate) map[string]any {
	changed := []string{}
	for name, set := range map[string]bool{
		"name":   update.Name != nil,
		"skills": update.Skills != nil, "functions": update.Functions != nil, "schedules": update.Schedules != nil,
		"files": len(update.Files) > 0, "remove_files": len(update.RemoveFiles) > 0,
	} {
		if set {
			changed = append(changed, name)
		}
	}
	sort.Strings(changed)
	functions := []string{}
	if list, ok := full["functions"].([]map[string]interface{}); ok {
		for _, fn := range list {
			functions = append(functions, fmt.Sprint(fn["name"]))
		}
	}
	schedules := []map[string]any{}
	if list, ok := full["schedules"].([]crewScheduleSpec); ok {
		for _, schedule := range list {
			entry := map[string]any{"id": schedule.ID, "name": schedule.Name}
			if schedule.Enabled != nil {
				entry["enabled"] = *schedule.Enabled
			}
			schedules = append(schedules, entry)
		}
	}
	files := make([]string, 0, len(update.Files))
	for path := range update.Files {
		files = append(files, path)
	}
	sort.Strings(files)
	return map[string]any{
		"crew_id": full["crew_id"], "name": full["name"], "updated": true,
		"changed": changed, "skills": full["skills"], "functions": functions, "schedules": schedules,
		"files_written": files, "files_removed": update.RemoveFiles,
		"note": "Compact reply. workspace action=get returns the full spec; pass return_spec=true to get it here.",
	}
}

// externalWriteCrewFile writes one project file of a Crew its caller owns, text or binary (an image, PDF or spreadsheet),
// through the same guarded, revision-checked writer as a workflow's write_file. The Crew's manifests, functions.json, its
// chats (builder/), databases and hidden folders are refused. Everyone who can run the Crew may write under shared/<their id>/ (bounded in size); the owner writes anywhere editable. Without expected_revision the file's current revision is
// read first, so the write replaces it (update_crew files does the same); a request_id makes a retry safe.
func (api *StreamingAPI) externalWriteCrewFile(w http.ResponseWriter, r *http.Request, claims *UserClaims, args map[string]any) {
	if req, ok := api.externalCrewWriteRequest(w, r, claims, args, -1); ok {
		externalPostSharedFileWrite(w, r, req)
	}
}

// externalCrewWriteRequest runs every check of a Crew file write and gives the checked request; on a refusal the reply
// is written. upload is a chunked upload's size, whose bytes go separately; -1 for content in args.
func (api *StreamingAPI) externalCrewWriteRequest(w http.ResponseWriter, r *http.Request, claims *UserClaims, args map[string]any, upload int64) (wf.WriteRequest, bool) {
	ctx := r.Context()
	refused := wf.WriteRequest{}
	crew, _, _, ok := api.externalCrewResolve(ctx, claims, externalArg(args, "crew_id"))
	if !ok {
		externalError(w, http.StatusNotFound, "not_found", "Project not found or not allowed for this connection.")
		return refused, false
	}
	rel := externalArg(args, "path")
	root := agentProfileRuntimeWorkspace(crew.OwnerID, crew.Binding.WorkspacePath)
	clean, err := wf.CleanRelative(rel)
	// Everyone who can run the Crew has one place to put files: shared/<their id>/. The people who build the Crew (its owner and Team) write anywhere editable.
	sharedFolder := "shared/" + sanitizeUserIDForPath(claims.UserID)
	inOwnShared := err == nil && strings.HasPrefix(clean, sharedFolder+"/")
	if !crew.OwnedByCaller && !inOwnShared {
		externalError(w, http.StatusForbidden, "forbidden", "Only the people who build this project (its owner and Team) can write its files; you can add files under "+sharedFolder+"/ .")
		return refused, false
	}
	if refusal := crewSetupLockPathRefusal(crew.Binding.WorkspacePath, clean, claims.UserID, "write_crew_file"); err == nil && refusal != "" {
		externalError(w, http.StatusForbidden, "setup_locked", refusal)
		return refused, false
	}
	if crew.OwnedByCaller && !inOwnShared && claims.AccessToken != nil && !claims.AccessToken.Allows("crews:write") {
		externalError(w, http.StatusForbidden, "insufficient_scope", "Writing outside "+sharedFolder+"/ needs crews:write.")
		return refused, false
	}
	if _, pathErr := crewSpecFilePath(root, rel); pathErr != nil || err != nil || wf.ProtectedWrite(clean) {
		externalError(w, http.StatusForbidden, "protected_path", "That path is not an editable project file (manifests, functions.json, chats, databases and hidden folders are protected).")
		return refused, false
	}
	_, hasText := args["content"]
	_, hasBinary := args["content_base64"]
	if upload < 0 && hasText == hasBinary {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Pass content (UTF-8 text) or content_base64 (a binary file), exactly one.")
		return refused, false
	}
	if !crew.OwnedByCaller {
		size, fileLimit := upload, int64(crewSharedUploadMaxBytes)
		if upload < 0 {
			size, fileLimit = externalContentSize(args), crewSharedFileMaxBytes
		}
		if message := externalCrewSharedFolderRoom(ctx, root, sharedFolder, clean, size, fileLimit); message != "" {
			externalError(w, http.StatusRequestEntityTooLarge, "quota_exceeded", message)
			return refused, false
		}
	}
	expected := externalArg(args, "expected_revision")
	authored := upload < 0 && projectSkillDefinition(clean)
	var previous string
	if expected == "" || authored && expected != wf.MissingRevision {
		current, err := externalFileRequest(ctx, wf.Request{Root: root, Operation: "read", Path: clean})
		if err != nil {
			externalFailure(w, err)
			return refused, false
		}
		previous = current.Content
		if expected == "" {
			expected = current.Revision
			if !current.Exists {
				expected = wf.MissingRevision
			}
		}
	}
	requestID := externalArg(args, "request_id")
	if requestID == "" {
		requestID = uuid.NewString()
	}
	req := wf.WriteRequest{Root: root, Path: rel, Content: externalArg(args, "content"), ContentBase64: externalArg(args, "content_base64"), ExpectedRevision: expected, RequestID: requestID,
		Actor: claims.UserID, Identity: wf.EditIdentity{UserID: claims.UserID, Username: claims.Username, Source: "public_mcp"}}
	if authored {
		apply := func(content string) string {
			return authoredSkillDocument(crew.Binding.ResourceID, clean, content, previous, expected != wf.MissingRevision)
		}
		if hasText {
			req.Content = apply(req.Content)
		} else if data, err := base64.StdEncoding.DecodeString(req.ContentBase64); err == nil && utf8.Valid(data) {
			if updated := apply(string(data)); updated != string(data) {
				req.ContentBase64 = base64.StdEncoding.EncodeToString([]byte(updated))
			}
		}
	}
	if claims.AccessToken != nil {
		req.Identity.ConnectionID = claims.AccessToken.ID
		req.Guard = claims.AccessToken.FileGuard
		req.Actor += "/" + claims.AccessToken.ID
	}
	return req, true
}

// Limits for what a person who does not own the Crew may leave in their shared/<id>/ folder, so one account cannot fill
// the disk: a file at most 5 MiB (decoded) as content, 64 MB as a chunked upload, the folder at most 1 GB and 200 files
// (owner, 6 Nov).
const (
	crewSharedFileMaxBytes   = 5 << 20
	crewSharedUploadMaxBytes = publication.MaxFileBytes
	crewSharedFolderMaxBytes = 1 << 30
	crewSharedFolderMaxFiles = 200
)

// externalContentSize is the decoded size of a write's content.
func externalContentSize(args map[string]any) int64 {
	if encoded := externalArg(args, "content_base64"); encoded != "" {
		return int64(base64.StdEncoding.DecodedLen(len(encoded)))
	}
	return int64(len(externalArg(args, "content")))
}

// externalCrewSharedFolderRoom returns why a non-owner's write does not fit, or "" when it does. Replacing an existing
// file counts only the growth.
func externalCrewSharedFolderRoom(ctx context.Context, root, folder, clean string, size, fileLimit int64) string {
	if size > fileLimit {
		return fmt.Sprintf("A file in %s/ may be at most %d MiB.", folder, fileLimit>>20)
	}
	listing, err := externalFileRequest(ctx, wf.Request{Root: root, Operation: "list", Path: folder, Depth: 8, Limit: 1000})
	if err != nil {
		return ""
	}
	var total int64
	files, replacing := 0, int64(0)
	for _, entry := range listing.Entries {
		if entry.Type != "file" {
			continue
		}
		files++
		total += entry.Size
		if entry.Path == clean || strings.TrimPrefix(entry.Path, root+"/") == clean {
			replacing = entry.Size
		}
	}
	if replacing == 0 && files >= crewSharedFolderMaxFiles {
		return fmt.Sprintf("%s/ already holds %d files, the most allowed.", folder, files)
	}
	if total-replacing+size > crewSharedFolderMaxBytes {
		return fmt.Sprintf("%s/ would pass %d MiB.", folder, crewSharedFolderMaxBytes>>20)
	}
	return ""
}
