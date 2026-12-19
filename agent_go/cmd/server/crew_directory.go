package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	virtualtools "github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/virtual-tools"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workflowtypes"
	"github.com/manishiitg/coding-agent-loop/workspace/publication"
)

// Crew directory (Crew Run mode): every crew has a single owner and is
// read-only for everyone else, so the Crew UI lists other owners' crews
// from here and reads their files through the mediated endpoints below.
// The browser proxy refuses raw cross-user workspace traffic, which makes
// these endpoints the only path to another owner's crew tree.
//
// Visibility is universal, but workflow names stay access-controlled: the
// crew's workflow references are filtered to workflows the caller may
// open, so a crew reused across workflows never names one the caller
// cannot see. Private crew areas (the owner's chat transcripts under
// builder/, run databases under db/) and the raw owner manifests
// (product.json, workflow.json) are excluded from the tree and the file
// reader, and trigger endpoint material, secret values, and LLM
// connection IDs are never serialized.

type sharedProjectSummary struct {
	CanBuild      bool   `json:"can_build"`
	ID            string `json:"id"`
	Title         string `json:"title"`
	Description   string `json:"description,omitempty"`
	Name          string `json:"name,omitempty"`
	OwnerID       string `json:"owner_id"`
	OwnerUsername string `json:"owner_username,omitempty"`
	// WorkspacePath is the owner's physical crew root. The UI needs it
	// to scope chat history; file reads for shared crews go through the
	// mediated endpoints, never through the proxy with this path.
	WorkspacePath string `json:"workspace_path"`
	FilesPath     string `json:"files_path"`
	// FilesName is the Files root's name when FilesPath is not the Crew's own folder name: a Team member's copy
	// (team-copies/<member>) shows as the Crew, never as their account id (owner, 5 Nov).
	FilesName            string                     `json:"files_name,omitempty"`
	CreatedAt            string                     `json:"created_at,omitempty"`
	UpdatedAt            string                     `json:"updated_at,omitempty"`
	LLM                  *sharedProjectLLM          `json:"llm,omitempty"`
	SelectedServers      []string                   `json:"selected_servers,omitempty"`
	SelectedSkills       []string                   `json:"selected_skills,omitempty"`
	SelectedGlobalSecret []string                   `json:"selected_global_secrets,omitempty"`
	WorkflowContextPaths []string                   `json:"workflow_context_paths,omitempty"`
	Triggers             []sharedProjectTrigger     `json:"triggers,omitempty"`
	Schedules            []productschedule.Schedule `json:"schedules,omitempty"`
}

type sharedProjectLLM struct {
	Provider        string `json:"provider,omitempty"`
	ModelID         string `json:"model_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

type sharedProjectTrigger struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Enabled        bool           `json:"enabled"`
	Kind           string         `json:"kind,omitempty"`
	Message        string         `json:"message,omitempty"`
	RunDestination string         `json:"run_destination,omitempty"`
	Caller         *triggerCaller `json:"caller,omitempty"`
}

type sharedProjectFileEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
}

type sharedProjectFileResponse struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated,omitempty"`
}

// sharedProjectExcludedTopSegments are crew-root subtrees no reader may
// list or open: the owner's private chat transcripts (builder/) and run
// databases (db/).
var sharedProjectExcludedTopSegments = map[string]bool{"builder": true, "db": true}

// sharedProjectExcludedRootFiles are crew-root files no reader may list
// or open raw: the owner's manifests carry LLM connection IDs, encrypted
// webhook secrets, and unfiltered workflow references. Readers still see
// the same configuration through the listing endpoint's sanitized
// summary, so raw access adds nothing but the secrets.
var sharedProjectExcludedRootFiles = map[string]bool{"product.json": true, "workflow.json": true}

// sharedProjectHiddenPath reports a crew-relative path readers may never
// list or open: the private subtrees, the raw manifests, and anything under
// a dot-segment at any depth. Dot-folders hold credentials and tool state:
// .sandbox-cache/home is the project's HOME (git credentials, ssh keys, CLI
// logins), plus .git (remote URLs with tokens), .env files, .ssh, .claude.
// Before this, any reader could open .sandbox-cache/home/.git-credentials
// of a Crew (server A 2026-09-28).
func sharedProjectHiddenPath(rel string) bool {
	// A worktree agents keep in a repository's .worktrees (or
	// .claude/worktrees) folder is judged like the repository itself: its dot
	// folder hid every worktree file from the reply card and Changes (2 Dec).
	rel = filesnapshots.WithoutWorktreeFolder(strings.Trim(rel, "/"))
	// Crew sync copies the owner's secret files to the server; shared readers never see them (PLAT-856-509).
	if sharedProjectExcludedRootFiles[rel] || publication.CredentialPath(rel) {
		return true
	}
	parts := strings.Split(rel, "/")
	if sharedProjectExcludedTopSegments[parts[0]] {
		return true
	}
	for _, part := range parts {
		if strings.HasPrefix(part, ".") && part != "." {
			return true
		}
	}
	return false
}

const (
	sharedProjectFileTreeDepth  = 4
	sharedProjectFileTreeCap    = 1000
	sharedProjectFileContentCap = 256 << 10
)

// GET /api/agent-profiles/{id}/shared-projects — crews owned by other
// users. The caller's own crews are omitted: the Crew UI already lists
// those from the caller's own projects root.
func (api *StreamingAPI) handleListSharedProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	profileID := strings.TrimSpace(mux.Vars(r)["id"])
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || profileID == "" || api == nil || api.agentProfiles == nil {
		writeAgentProfileError(w, http.StatusNotFound, "shared projects not found")
		return
	}
	profile, err := api.agentProfiles.Resolve(profileID, 0, claims.UserID)
	if err != nil || !userAllowedProduct(claims, profile.Product) {
		writeAgentProfileError(w, http.StatusNotFound, "shared projects not found")
		return
	}
	if !strings.EqualFold(strings.TrimSpace(profile.Runtime.Conversation.Mode), agentprofiles.ConversationModeKeyed) ||
		!strings.EqualFold(strings.TrimSpace(profile.Runtime.Conversation.KeyType), agentprofiles.ConversationKeyTypeProject) {
		writeAgentProfileError(w, http.StatusNotFound, "shared projects not found")
		return
	}
	if !isProjectProfileID(profile.ID) {
		writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"projects": []sharedProjectSummary{}})
		return
	}
	if !projectSharingEnabled() {
		writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"projects": []sharedProjectSummary{}})
		return
	}
	rows := []sharedProjectSummary{}
	var callerTeamSet *crewCallerTeamProjectSet
	if !IsLocalMode() {
		callerTeamSet = buildCrewCallerTeamProjectSet(claims.UserID)
	}
	for _, ownerID := range crewProjectOwnerCandidates(claims.UserID) {
		for _, row := range listSharedProjectsForOwnerWithTeamSet(r.Context(), claims, profile, ownerID, callerTeamSet) {
			if isDirectTunnelRequest(r) && !directRemote.AllowsProject(row.ID) {
				continue
			}
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].UpdatedAt != rows[j].UpdatedAt {
			return rows[i].UpdatedAt > rows[j].UpdatedAt
		}
		return rows[i].Title < rows[j].Title
	})
	writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"projects": rows})
}

// GET /api/agent-profiles/{id}/own-shared-projects: the Crews the caller owns that live at the shared root
// (Crew/<folder>, PLAT-442 step 4). The Crew UI lists the caller's own Crews from their projects root, which a moved
// Crew has left; this is how it finds them. Only the caller's own, by the server's owner registry; only for the Crew
// product; the response names where each lives, nothing of its content.
func (api *StreamingAPI) handleListOwnSharedProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	profileID := strings.TrimSpace(mux.Vars(r)["id"])
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || profileID == "" || api == nil || api.agentProfiles == nil {
		writeAgentProfileError(w, http.StatusNotFound, "projects not found")
		return
	}
	profile, err := api.agentProfiles.Resolve(profileID, 0, claims.UserID)
	if err != nil || !userAllowedProduct(claims, profile.Product) || !isProjectProfileID(profile.ID) {
		writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"projects": []map[string]string{}})
		return
	}
	type ownProject struct {
		ID            string `json:"id"`
		Title         string `json:"title,omitempty"`
		WorkspacePath string `json:"workspace_path"`
		FilesPath     string `json:"files_path"`
		// RemoteRoute: a project on the caller's own computer reached through this server (#7963); it has no files
		// here and is not an online project, so the screen opens it by ID and reads nothing at its workspace path.
		RemoteRoute bool `json:"remote_route,omitempty"`
	}
	rows := []ownProject{}
	forEachProjectOfOwner(r.Context(), claims, profile, claims.UserID, false, readCrewProjectMetadata, func(root string, project productProjectManifest) {
		if isDirectTunnelRequest(r) && !directRemote.AllowsProject(project.ID) {
			return
		}
		rows = append(rows, ownProject{ID: project.ID, Title: project.Title, WorkspacePath: root, FilesPath: crewFilesPath(root)})
	})
	// The owner's own browser and phone open their Remote Routes like their other projects; an app or agent signed in
	// with a token (the Mac app lists its own machines itself) does not get them.
	if !IsLocalMode() && claims.AccessToken == nil && profile.ID == crewProfileID {
		for _, row := range remoteRouteNavigationItems(claims, "") {
			rows = append(rows, ownProject{ID: row.route.ID, Title: firstNonEmptyTrimmed(row.route.Title, "Mac project"), WorkspacePath: remoteRouteWorkspacePrefix + row.route.ID, RemoteRoute: true})
		}
	}

	sort.SliceStable(rows, func(i, j int) bool { return rows[i].WorkspacePath < rows[j].WorkspacePath })
	writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"projects": rows})
}

// POST /api/agent-profiles/{id}/projects/reserve: where the UI should create a new Crew (PLAT-442). With the shared-root
// switch on, the server picks Crew/<slug>-<id8>, registers the caller as owner and gives the folder its owner's slot
// group, so a Crew the browser then fills never needs a later move. Switch off, or another product: shared=false and
// the browser creates in its own tree as before.
func (api *StreamingAPI) handleReserveAgentProfileProject(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	profileID := strings.TrimSpace(mux.Vars(r)["id"])
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || profileID == "" || api == nil || api.agentProfiles == nil {
		writeAgentProfileError(w, http.StatusNotFound, "profile not found")
		return
	}
	profile, err := api.agentProfiles.Resolve(profileID, 0, claims.UserID)
	if err != nil || !userAllowedProduct(claims, profile.Product) {
		writeAgentProfileError(w, http.StatusNotFound, "profile not found")
		return
	}
	isCrew := strings.EqualFold(strings.TrimSpace(profile.ID), crewProfileID)
	// The app reserves every new project here first (Crews, Code, Video Studio), so this refuses an account without
	// the create permission for that product in both layouts (PLAT-760, PLAT-767).
	if isCrew {
		if status, msg := crewCreateGate(claims); status != 0 {
			writeAgentProfileError(w, status, msg)
			return
		}
	} else if !userAccessForClaims(claims).CanCreateIn(profile.Product) {
		writeAgentProfileError(w, http.StatusForbidden, "This account cannot create new projects in this product. An administrator can allow it under the account's create permissions.")
		return
	}
	if !isProjectProfileID(profile.ID) {
		writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"shared": false})
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || strings.TrimSpace(body.Title) == "" {
		writeAgentProfileError(w, http.StatusBadRequest, "title is required")
		return
	}
	if status, message := projectCreationGate(claims, profile.ID); status != 0 {
		writeAgentProfileError(w, status, message)
		return
	}
	id, err := api.createWorkspaceFromSpec(r.Context(), claims, profile.ID, crewSpec{Name: body.Title}, false)
	if err != nil {
		writeAgentProfileError(w, http.StatusBadRequest, externalCrewCreateError(id, err))
		return
	}
	created, err := api.createdProjectResponse(r.Context(), claims, profile.ID, id)
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, externalCrewCreateError(id, err))
		return
	}
	writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"shared": true, "id": id, "workspace_path": created["workspace_path"]})
}

func listSharedProjectsForOwner(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, ownerID string) []sharedProjectSummary {
	return listSharedProjectsForOwnerWithTeamSet(ctx, claims, profile, ownerID, nil)
}

func listSharedProjectsForOwnerWithTeamSet(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, ownerID string, teamSet *crewCallerTeamProjectSet) []sharedProjectSummary {
	return listProjectsForOwnerWithTeamSet(ctx, claims, profile, ownerID, true, teamSet)
}

// listProjectsForOwner lists an owner's projects of one product. sharedOnly
// keeps only Crews the owner shares (the Crew directory and everything built
// on it); the admin Code listing passes false, since Code is never shared and
// a reviewer must see every Code (PLAT-725 filtered them all out).
func listProjectsForOwner(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, ownerID string, sharedOnly bool) []sharedProjectSummary {
	return listProjectsForOwnerWithTeamSet(ctx, claims, profile, ownerID, sharedOnly, nil)
}

func listProjectsForOwnerWithTeamSet(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, ownerID string, sharedOnly bool, teamSet *crewCallerTeamProjectSet) []sharedProjectSummary {
	rows := []sharedProjectSummary{}
	forEachProjectOfOwnerWithTeamSet(ctx, claims, profile, ownerID, sharedOnly, teamSet, readCrewProjectManifests, func(root string, manifest productProjectManifest) {
		rows = append(rows, summarizeSharedProject(ctx, claims, ownerID, root, manifest))
	})
	return rows
}

// forEachProjectOfOwner calls use once per project of ownerID that this caller may see. A caller that needs only
// IDs and names passes readCrewProjectMetadata, which skips each project's settings, functions and schedules.
func forEachProjectOfOwner(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, ownerID string, sharedOnly bool,
	read func(context.Context, string, string) (productProjectManifest, error), use func(string, productProjectManifest)) {
	forEachProjectOfOwnerWithTeamSet(ctx, claims, profile, ownerID, sharedOnly, nil, read, use)
}

func forEachProjectOfOwnerWithTeamSet(ctx context.Context, claims *UserClaims, profile agentprofiles.Profile, ownerID string, sharedOnly bool, teamSet *crewCallerTeamProjectSet,
	read func(context.Context, string, string) (productProjectManifest, error), use func(string, productProjectManifest)) {
	paths, _, err := listProjectManifestPaths(ctx, defaultProductProjectStore(), ownerID, profile)
	if err != nil {
		return
	}
	if sharedOnly && teamSet == nil && !IsLocalMode() && claims != nil {
		teamSet = buildCrewCallerTeamProjectSet(claims.UserID)
	}
	seenManifests := make(map[string]bool)
	seenProjects := make(map[string]bool)
	// Leftover folders (no product.json) are summed into one line per owner: one owner's ~135 leftovers each logged
	// their own line after every restart (675 lines in 5h on the test server, log check 9 Dec, #6634).
	// Only the owner's full listing logs it: a shared-only listing sees fewer folders, and alternating counts
	// would defeat logOnChange.
	noManifest := 0
	if !sharedOnly {
		defer func() { logProjectsSkippedNoManifest(ownerID, noManifest) }()
	}
	for _, candidate := range paths {
		if !strings.HasSuffix(candidate, "/product.json") || seenManifests[candidate] {
			continue
		}
		// The workspace API can include a folder both beneath the requested
		// root and as a top-level item, yielding the same manifest twice.
		seenManifests[candidate] = true
		projectRoot := strings.TrimSuffix(candidate, "/product.json")
		if !projectDiscoveryRootIsCurrent(projectRoot) {
			continue
		}
		// One check: reuse the request-scoped Team membership set instead of scanning every Team per project (#6988).
		if sharedOnly && !crewSharedWithTeamSet(projectRoot, claims.UserID, teamSet) {
			continue
		}

		// A caller that gave up would fail every remaining read and report each project as unreadable.
		if ctx.Err() != nil {
			return
		}
		if projectManifestRecentlyMissing(projectRoot) {
			noManifest++
			continue
		}

		manifest, err := read(ctx, profile.ID, projectRoot)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if projectSkipReason(err) == "no_manifest" {
				// A project being created right now has its folder before its product.json; remembering it as a
				// leftover hid the new project for a minute and its first message was lost.
				if projectFolderJustCreated(projectRoot) {
					continue
				}
				// A leftover folder (no product.json) is counted in the owner's summary line, not logged on its own.
				missingProjectManifests.Store(projectRoot, time.Now())
				noManifest++
				continue
			}
			// Listed on every directory poll: a leftover folder (no product.json) logged 130 lines a minute (#5024).
			logOnChange("crew_list|"+projectRoot, "[CREW_LIST] event=project_skipped root=%q owner=%s reason=%s", projectRoot, ownerID, projectSkipReason(err))
			continue
		}
		if seenProjects[manifest.ID] {
			continue
		}
		seenProjects[manifest.ID] = true
		use(projectRoot, manifest)
	}
}

// logProjectsSkippedNoManifest writes one line per owner for the leftover folders (no product.json) a listing skipped,
// again only when the count changes or after logOnChangeSteady. Other skip reasons keep their per-folder line.
func logProjectsSkippedNoManifest(ownerID string, count int) {
	if count <= 0 {
		return
	}
	logOnChangeEvery("crew_list_no_manifest|"+ownerID, logOnChangeSteady, "[CREW_LIST] event=projects_skipped owner=%s reason=no_manifest count=%d", ownerID, count)
}

// A registry entry whose folder has no product.json is not read again for this long, so leftovers are not read on
// every directory poll. It is short because a project being created can be listed before its file is written.
const missingProjectManifestRetry = time.Minute

var missingProjectManifests sync.Map

func projectManifestRecentlyMissing(root string) bool {
	at, ok := missingProjectManifests.Load(root)
	return ok && time.Since(at.(time.Time)) < missingProjectManifestRetry
}

// projectFolderJustCreated reports a project folder younger than the retry window: creation writes its
// product.json moments later, so it is not a leftover yet.
func projectFolderJustCreated(root string) bool {
	info, err := os.Stat(filepath.Join(fsutil.WorkspaceDocsRoot(), filepath.FromSlash(root)))
	return err == nil && time.Since(info.ModTime()) < missingProjectManifestRetry
}

// readCrewProjectMetadata reads identity and the Main pointer without loading runtime actions.
func readCrewProjectMetadata(ctx context.Context, profileID, projectRoot string) (productProjectManifest, error) {
	raw, found, err := readFileFromWorkspace(ctx, projectRoot+"/product.json")
	if err != nil || !found {
		if err != nil {
			log.Printf("[CREW_MANIFEST] stage=read root=%q cause=%v", projectRoot, err)
			return productProjectManifest{}, sharedProjectNotFoundError{"manifest_unreadable"}
		}
		return productProjectManifest{}, sharedProjectNotFoundError{"no_manifest"}
	}
	var manifest productProjectManifest
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return productProjectManifest{}, sharedProjectNotFoundError{"manifest_invalid"}
	}
	if !strings.EqualFold(strings.TrimSpace(manifest.Product), strings.TrimSpace(profileID)) {
		return productProjectManifest{}, sharedProjectNotFoundError{"other_product"}
	}
	if strings.TrimSpace(manifest.ID) == "" {
		return productProjectManifest{}, sharedProjectNotFoundError{"no_project_id"}
	}
	return manifest, nil
}

// readCrewProjectCapabilities reads identity and runtime capabilities without loading entry/timer actions.
func readCrewProjectCapabilities(ctx context.Context, profileID, projectRoot string) (productProjectManifest, error) {
	manifest, err := readCrewProjectMetadata(ctx, profileID, projectRoot)
	if err != nil {
		return productProjectManifest{}, err
	}
	if isProjectProfileID(profileID) {
		// Falls back to product.json when workflow.json is absent;
		// merging that over itself is a no-op.
		if runtimeRaw, runtimeFound, runtimeErr := readProjectRuntimeManifest(ctx, profileID, projectRoot); runtimeErr == nil && runtimeFound {
			var runtime productProjectManifest
			if err := json.Unmarshal([]byte(runtimeRaw), &runtime); err == nil {
				manifest.Capabilities = runtime.Capabilities
				manifest.Schedules = runtime.Schedules
				manifest.Triggers = runtime.Triggers
				manifest.WorkflowContextPaths = runtime.WorkflowContextPaths
			}
		}
	}
	return manifest, nil
}

// readCrewProjectManifests also expands runtime actions for callers that need them.
func readCrewProjectManifests(ctx context.Context, profileID, projectRoot string) (productProjectManifest, error) {
	manifest, err := readCrewProjectCapabilities(ctx, profileID, projectRoot)
	if err != nil {
		return productProjectManifest{}, err
	}
	if isProjectProfileID(profileID) {
		if err := loadCrewEntryActions(ctx, projectRoot, &manifest); err != nil {
			return productProjectManifest{}, err
		}
		if err := loadCrewTimerActions(ctx, projectRoot, &manifest); err != nil {
			return productProjectManifest{}, err
		}
	}

	return manifest, nil
}

// sharedProjectNotFoundError says why a folder is not a project (no_manifest, other_product, ...), for the log only;
// people see "shared project not found".
type sharedProjectNotFoundError struct{ why string }

func (sharedProjectNotFoundError) Error() string { return "shared project not found" }

func projectSkipReason(err error) string {
	var notFound sharedProjectNotFoundError
	if errors.As(err, &notFound) && notFound.why != "" {
		return notFound.why
	}
	return fmt.Sprintf("%q", err.Error())
}

func summarizeSharedProject(ctx context.Context, claims *UserClaims, ownerID, projectRoot string, manifest productProjectManifest) sharedProjectSummary {
	row := sharedProjectSummary{
		CanBuild:        crewProjectOwnedByCaller(claims.UserID, projectRoot),
		ID:              manifest.ID,
		Title:           manifest.Title,
		Description:     manifest.purpose(),
		Name:            strings.TrimSpace(manifest.Title),
		OwnerID:         ownerID,
		OwnerUsername:   crewOwnerDisplayName(ownerID),
		WorkspacePath:   projectRoot,
		FilesPath:       crewTeamMemberFilesPath(claims.UserID, projectRoot),
		CreatedAt:       strings.TrimSpace(manifest.CreatedAt),
		UpdatedAt:       strings.TrimSpace(manifest.UpdatedAt),
		SelectedServers: savedAppSelection(manifest.Capabilities.SelectedServers),
		SelectedSkills:  append([]string(nil), manifest.Capabilities.SelectedSkills...),
	}
	if crewTeamMemberCopyFolder(row.FilesPath) {
		row.FilesName = row.Title
	}
	row.SelectedGlobalSecret = derefSharedProjectSelection(manifest.Capabilities.SelectedGlobalSecretNames)
	row.LLM = summarizeSharedProjectLLM(manifest.Capabilities.LLMConfig)
	refs := append([]string(nil), manifest.WorkflowContextPaths...)
	refs = append(refs, manifest.Capabilities.WorkflowContextPaths...)
	row.WorkflowContextPaths = visibleWorkflowContextPathsForCaller(ctx, claims, refs)
	for _, trigger := range manifest.Triggers {
		row.Triggers = append(row.Triggers, summarizeSharedProjectTrigger(trigger))
	}
	row.Schedules = append([]productschedule.Schedule(nil), manifest.Schedules...)
	return row
}

func summarizeSharedProjectLLM(config *workflowtypes.PresetLLMConfig) *sharedProjectLLM {
	builder := presetPrimaryLLMForChat(config)
	if builder == nil {
		return nil
	}
	out := &sharedProjectLLM{
		Provider: strings.TrimSpace(builder.Provider),
		ModelID:  strings.TrimSpace(builder.ModelID),
	}
	if effort, ok := builder.Options["reasoning_effort"].(string); ok {
		out.ReasoningEffort = strings.TrimSpace(effort)
	}
	if out.Provider == "" && out.ModelID == "" {
		return nil
	}
	return out
}

func summarizeSharedProjectTrigger(trigger productWebhookTrigger) sharedProjectTrigger {
	out := sharedProjectTrigger{
		ID:             strings.TrimSpace(trigger.ID),
		Name:           strings.TrimSpace(trigger.Name),
		Enabled:        trigger.Enabled,
		Kind:           strings.TrimSpace(trigger.Kind),
		Message:        trigger.Message,
		RunDestination: trigger.shownRunDestination(),
	}
	if trigger.Caller != nil {
		caller := *trigger.Caller
		out.Caller = &caller
	}
	return out
}

func derefSharedProjectSelection(selection *[]string) []string {
	if selection == nil {
		return nil
	}
	out := make([]string, 0, len(*selection))
	for _, name := range *selection {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// visibleWorkflowContextPathsForCaller keeps only the references the
// caller may still open. Detached, revoked, or deleted workflows drop out
// silently rather than failing the whole listing.
func visibleWorkflowContextPathsForCaller(ctx context.Context, claims *UserClaims, paths []string) []string {
	seen := map[string]bool{}
	kept := []string{}
	for _, raw := range paths {
		folder := strings.TrimSuffix(strings.TrimSpace(raw), "/")
		if folder == "" || seen[folder] {
			continue
		}
		seen[folder] = true
		manifest, exists, err := ReadWorkflowManifest(ctx, folder)
		if err != nil || !exists || manifest == nil {
			continue
		}
		if workflowAccessForManifest(claims, manifest) == WorkflowAccessNone || !userAllowedWorkflowID(claims, manifest.ID) {
			continue
		}
		kept = append(kept, folder)
	}
	return kept
}

// authorizeCrewProjectRead verifies the caller may read one crew project:
// any signed-in user with the product, under whichever owner holds it.
// Every denial is a 404 so project IDs are not an oracle.
func (api *StreamingAPI) authorizeCrewProjectRead(r *http.Request, projectID string) (productConversationBinding, productProjectManifest, bool) {
	claims := GetUserFromContext(r.Context())
	profileID := strings.TrimSpace(mux.Vars(r)["id"])
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || profileID == "" || strings.TrimSpace(projectID) == "" || api == nil || api.agentProfiles == nil {
		return productConversationBinding{}, productProjectManifest{}, false
	}
	profile, err := api.agentProfiles.Resolve(profileID, 0, claims.UserID)
	if err != nil || !userAllowedProduct(claims, profile.Product) {
		return productConversationBinding{}, productProjectManifest{}, false
	}
	if crewCollaboratorRestricted(strings.TrimSpace(projectID), claims.UserID) {
		logCollaboratorViewRefusal(strings.TrimSpace(projectID), "", claims.UserID, "files", "not_maintainer")
		return productConversationBinding{}, productProjectManifest{}, false
	}
	crew, err := resolveCrewProjectBinding(r.Context(), claims.UserID, profile, strings.TrimSpace(projectID), "")
	if err != nil {
		return productConversationBinding{}, productProjectManifest{}, false
	}
	manifest, err := readCrewProjectManifests(r.Context(), profile.ID, crew.Binding.WorkspacePath)
	if err != nil || strings.TrimSpace(manifest.ID) != strings.TrimSpace(projectID) {
		return productConversationBinding{}, productProjectManifest{}, false
	}
	return crew.Binding, manifest, true
}

// GET /api/agent-profiles/{id}/shared-projects/{project_id}/files — the
// crew's file tree, crew-relative, minus the excluded private subtrees
// and the raw owner manifests.
func (api *StreamingAPI) handleListSharedProjectFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	binding, _, ok := api.authorizeCrewProjectRead(r, strings.TrimSpace(mux.Vars(r)["project_id"]))
	if !ok {
		writeAgentProfileError(w, http.StatusNotFound, "shared project not found")
		return
	}
	entries := []sharedProjectFileEntry{}
	truncated := false
	if listing, exists, err := listWorkspaceFolder(r.Context(), binding.WorkspacePath, sharedProjectFileTreeDepth); err == nil && exists {
		entries, truncated = flattenSharedProjectFiles(binding.WorkspacePath, listing)
	}
	writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"files": entries, "truncated": truncated})
}

// GET /api/agent-profiles/{id}/shared-projects/{project_id}/file?path=<rel> —
// one text file from the verified crew root, truncated past the cap.
// The raw owner manifests are not servable here; their sanitized
// equivalent is the shared-projects listing summary.
func (api *StreamingAPI) handleGetSharedProjectFile(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	binding, _, ok := api.authorizeCrewProjectRead(r, strings.TrimSpace(mux.Vars(r)["project_id"]))
	if !ok {
		writeAgentProfileError(w, http.StatusNotFound, "shared project not found")
		return
	}
	full, confined := confineSharedProjectPath(binding.WorkspacePath, r.URL.Query().Get("path"))
	if !confined {
		writeAgentProfileError(w, http.StatusNotFound, "shared project file not found")
		return
	}
	raw, found, err := readFileFromWorkspace(r.Context(), full)
	if err != nil || !found {
		writeAgentProfileError(w, http.StatusNotFound, "shared project file not found")
		return
	}
	if isSharedProjectBinaryContent(raw) {
		writeAgentProfileError(w, http.StatusUnsupportedMediaType, "shared project file is not readable as text")
		return
	}
	response := sharedProjectFileResponse{Path: strings.TrimPrefix(workflowtypes.CanonicalCrewAttachmentRoot(full), workflowtypes.CanonicalCrewAttachmentRoot(binding.WorkspacePath)+"/"), Content: raw}
	if len(response.Content) > sharedProjectFileContentCap {
		response.Content = response.Content[:sharedProjectFileContentCap]
		response.Truncated = true
	}
	writeAgentProfileJSON(w, http.StatusOK, response)
}

// confineSharedProjectPath resolves a crew-relative file path against the
// verified root. Absolute paths, escapes, the excluded private subtrees,
// and the raw owner manifests fail closed. The exact-name match scopes
// the manifest exclusion to the crew root: a nested same-named file is
// ordinary project data, not a Crew manifest.
func confineSharedProjectPath(root, rel string) (string, bool) {
	rel = filepath.ToSlash(filepath.Clean("/" + strings.TrimSpace(rel)))
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || rel == "." || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/../") {
		return "", false
	}
	if sharedProjectHiddenPath(rel) {
		return "", false
	}
	return workflowtypes.CanonicalCrewAttachmentRoot(root) + "/" + rel, true
}

func flattenSharedProjectFiles(root string, listing virtualtools.WorkspaceFolderListing) ([]sharedProjectFileEntry, bool) {
	prefix := workflowtypes.CanonicalCrewAttachmentRoot(root) + "/"
	entries := []sharedProjectFileEntry{}
	truncated := false
	// A path is listed once: the workspace listing can name an entry both as a child and again at the level above it
	// (every file and folder showed twice in a shared Crew, server B 2026-10-09).
	listed := map[string]bool{}
	var walk func(items []virtualtools.WorkspaceFolderItem) bool
	walk = func(items []virtualtools.WorkspaceFolderItem) bool {
		for _, item := range items {
			// The listing's own root (and any foreign path) has no
			// crew-relative form; still descend so children are visited.
			clean := workflowtypes.CanonicalCrewAttachmentRoot(item.FilePath)
			if rel := strings.TrimPrefix(clean, prefix); rel != clean && rel != "" {
				if !sharedProjectHiddenPath(rel) && !listed[rel] {
					listed[rel] = true
					kind := "file"
					if strings.EqualFold(strings.TrimSpace(item.Type), "folder") {
						kind = "folder"
					}
					if len(entries) >= sharedProjectFileTreeCap {
						return false
					}
					entries = append(entries, sharedProjectFileEntry{Path: rel, Type: kind})
				}
			}
			if len(item.Children) > 0 && !walk(item.Children) {
				return false
			}
		}
		return true
	}
	if !walk(listing) {
		truncated = true
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, truncated
}

func isSharedProjectBinaryContent(raw string) bool {
	head := raw
	if len(head) > 8192 {
		head = head[:8192]
	}
	return strings.IndexByte(head, 0) >= 0
}

// whatsappOtherCrews lists other owners' crews for a WhatsApp pairing's @list
// and @switch: the same crews the Crew UI lists for this user, read-only.
func (api *StreamingAPI) whatsappOtherCrews(ctx context.Context, userID string) []services.WhatsAppOtherCrew {
	userID = strings.TrimSpace(userID)
	if api == nil || api.agentProfiles == nil || userID == "" {
		return nil
	}
	claims := botWorkflowAccessClaims(userID, "", services.ChannelRoute{})
	profile, err := api.agentProfiles.Resolve("work", 0, userID)
	if err != nil || !userAllowedProduct(claims, profile.Product) {
		return nil
	}
	var crews []services.WhatsAppOtherCrew
	var callerTeamSet *crewCallerTeamProjectSet
	if !IsLocalMode() {
		callerTeamSet = buildCrewCallerTeamProjectSet(userID)
	}
	for _, ownerID := range crewProjectOwnerCandidates(userID) {
		for _, row := range listSharedProjectsForOwnerWithTeamSet(ctx, claims, profile, ownerID, callerTeamSet) {
			crews = append(crews, services.WhatsAppOtherCrew{ID: row.ID, Title: firstNonEmptyTrimmed(row.Title, row.Name), OwnerName: row.OwnerUsername, WorkspacePath: row.WorkspacePath})
		}
	}
	return crews
}

// GET /api/agent-profiles/{id}/project-sharing: the folders of the caller's own Crews they made private (every other
// Crew they own is shared with every user of the Crew product while project sharing is on).
func (api *StreamingAPI) handleGetProjectSharing(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !strings.EqualFold(strings.TrimSpace(mux.Vars(r)["id"]), crewProfileID) || !userAllowedProduct(claims, "work") {
		writeAgentProfileError(w, http.StatusNotFound, "projects not found")
		return
	}
	all, err := defaultProjectOwners().All()
	if err != nil {
		writeAgentProfileError(w, http.StatusInternalServerError, "project sharing is unavailable")
		return
	}
	owner := cleanManifestOwner(claims.UserID)
	private := []string{}
	for _, rec := range all {
		if rec.Product == "work" && rec.Private && rec.OwnerID == owner {
			private = append(private, rec.Folder)
		}
	}
	sort.Strings(private)
	writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"sharing": projectSharingEnabled(), "private_folders": private})
}

// PUT /api/agent-profiles/{id}/projects/{project_id}/sharing: retired. A Crew is shared by sharing its dashboard
// (PLAT-750), which edits the same owner-registry record; this older switch only says where to go.
func (api *StreamingAPI) handlePutProjectSharing(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeAgentProfileError(w, http.StatusConflict, "Share this project from its dashboard: open the dashboard and press Share.")
}
