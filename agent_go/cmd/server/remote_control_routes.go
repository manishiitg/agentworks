package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A Remote Route (#7963) is how the server reaches a Local Project on its owner's Mac or connected machine when Remote
// Control is on and the project has no Team. It is a small private record in server state, never a project: no
// owners-registry entry, no Crew folder, so it never counts as an online project. Its server-side relay binding
// (crew-sync/<id>.json) is the same one an older empty online copy had, so the chat relay, the Mac socket and push
// alerts work unchanged. Starting a Team promotes it in place to a server Team record on the same ID and pair.
type remoteControlRoute struct {
	ID              string `json:"id"`
	OwnerID         string `json:"owner_id"`
	SourceProjectID string `json:"source_project_id"`
	Title           string `json:"title"`
	MachineID       string `json:"machine_id,omitempty"`
	MachineName     string `json:"machine_name,omitempty"`
	MachineKind     string `json:"machine_kind,omitempty"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// remoteRouteWorkspacePrefix is the workspace path the website gets for a Remote Route. Nothing exists there: the
// workspace file proxy refuses it, and every chat call goes by project ID to the Mac.
const remoteRouteWorkspacePrefix = "remote-route/"

// The routes are read once per state root and kept in memory; every write and removal updates both.
var remoteRoutes = struct {
	sync.RWMutex
	dir    string
	loaded bool
	byID   map[string]remoteControlRoute
}{}

func remoteRoutesDir() (string, error) {
	state, err := crewroot.StateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "remote-control", "routes"), nil
}

// remoteRoutesIndex returns the loaded index; the caller holds no lock afterwards and must not modify the map.
func remoteRoutesLoad() (string, map[string]remoteControlRoute) {
	dir, err := remoteRoutesDir()
	if err != nil {
		return "", nil
	}
	remoteRoutes.RLock()
	if remoteRoutes.loaded && remoteRoutes.dir == dir {
		byID := remoteRoutes.byID
		remoteRoutes.RUnlock()
		return dir, byID
	}
	remoteRoutes.RUnlock()
	remoteRoutes.Lock()
	defer remoteRoutes.Unlock()
	if remoteRoutes.loaded && remoteRoutes.dir == dir {
		return dir, remoteRoutes.byID
	}
	byID := map[string]remoteControlRoute{}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		var route remoteControlRoute
		if err != nil || json.Unmarshal(data, &route) != nil || route.ID != id || route.OwnerID == "" {
			log.Printf("[REMOTE_CONTROL] event=relay_record_unreadable project=%s reason=invalid_file", id)
			continue
		}
		byID[id] = route
	}
	remoteRoutes.dir, remoteRoutes.loaded, remoteRoutes.byID = dir, true, byID
	return dir, byID
}

// remoteRouteOwnedBy: project is a Remote Route of user's.
func remoteRouteOwnedBy(project, user string) bool {
	route, ok := remoteRouteByID(project)
	return ok && user != "" && route.OwnerID == user
}

func remoteRouteByID(id string) (remoteControlRoute, bool) {
	if id == "" {
		return remoteControlRoute{}, false
	}
	_, byID := remoteRoutesLoad()
	remoteRoutes.RLock()
	defer remoteRoutes.RUnlock()
	route, ok := byID[id]
	return route, ok
}

// remoteRouteFor finds the owner's route for one Local Project on one machine. The same project folder on two
// machines has two routes; an older client that sends no machine matches on the project alone.
func remoteRouteFor(owner, machine, source string) (remoteControlRoute, bool) {
	for _, route := range remoteRoutesOfOwner(owner) {
		if route.SourceProjectID == source && (machine == "" || route.MachineID == "" || route.MachineID == machine) {
			return route, true
		}
	}
	return remoteControlRoute{}, false
}

func remoteRoutesOfOwner(owner string) []remoteControlRoute {
	if owner == "" {
		return nil
	}
	_, byID := remoteRoutesLoad()
	remoteRoutes.RLock()
	out := []remoteControlRoute{}
	for _, route := range byID {
		if route.OwnerID == owner {
			out = append(out, route)
		}
	}
	remoteRoutes.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

func saveRemoteRoute(route remoteControlRoute) error {
	if _, err := uuid.Parse(route.ID); err != nil || route.OwnerID == "" {
		return fmt.Errorf("invalid remote route")
	}
	dir, _ := remoteRoutesLoad()
	if dir == "" {
		return fmt.Errorf("server state is unavailable")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := fsutil.WriteJSONAtomic(filepath.Join(dir, route.ID+".json"), route, 0600); err != nil {
		return err
	}
	remoteRoutes.Lock()
	if remoteRoutes.dir == dir && remoteRoutes.byID != nil {
		next := make(map[string]remoteControlRoute, len(remoteRoutes.byID)+1)
		for k, v := range remoteRoutes.byID {
			next[k] = v
		}
		next[route.ID] = route
		remoteRoutes.byID = next
	}
	remoteRoutes.Unlock()
	return nil
}

// dropRemoteRouteRecord removes the route file only; the relay binding stays (Team promotion keeps it).
func dropRemoteRouteRecord(id string) {
	dir, _ := remoteRoutesLoad()
	if dir == "" {
		return
	}
	_ = os.Remove(filepath.Join(dir, id+".json"))
	remoteRoutes.Lock()
	if remoteRoutes.dir == dir && remoteRoutes.byID != nil {
		next := make(map[string]remoteControlRoute, len(remoteRoutes.byID))
		for k, v := range remoteRoutes.byID {
			if k != id {
				next[k] = v
			}
		}
		remoteRoutes.byID = next
	}
	remoteRoutes.Unlock()
}

// removeRemoteRoute takes a Local Project off the server: the route, its relay binding and its live Mac stream.
func removeRemoteRoute(route remoteControlRoute, reason string) {
	dropRemoteRouteRecord(route.ID)
	removed := removeCrewSyncFiles(route.ID)
	crewRelayStreams.forget(route.OwnerID, route.ID)
	log.Printf("[REMOTE_CONTROL] event=relay_record_removed project=%s source=%s machine=%s owner=%s sync_files_removed=%d reason=%s",
		route.ID, route.SourceProjectID, route.MachineID, logUsernameForUserID(route.OwnerID), removed, reason)
}

// createOrRefreshRemoteRoute answers the Mac's "create" for a project without a Team: a Remote Route, never a project.
func createOrRefreshRemoteRoute(claims *UserClaims, input crewSyncRequest) (crewSyncReply, error) {
	machine := strings.TrimSpace(input.MacID)
	kind := normalizeMachineKind(input.MachineKind)
	now := time.Now().UTC().Format(time.RFC3339)
	if route, ok := remoteRouteFor(claims.UserID, machine, input.SourceID); ok {
		if b, err := crewroot.ReadSync(route.ID); err == nil && b != nil && b.Side == "server" && b.Mode == "relay" {
			if route.Title != input.Name || route.MachineName != input.MacName || route.MachineKind != kind || (route.MachineID == "" && machine != "") {
				route.Title, route.MachineName, route.MachineKind, route.UpdatedAt = input.Name, input.MacName, kind, now
				if route.MachineID == "" {
					route.MachineID = machine
				}
				if err := saveRemoteRoute(route); err != nil {
					return crewSyncReply{}, err
				}
				log.Printf("[REMOTE_CONTROL] event=relay_record_refreshed project=%s source=%s machine=%s kind=%s reason=metadata_changed", route.ID, route.SourceProjectID, route.MachineID, kind)
			}
			return crewSyncReply{ProjectID: route.ID, Binding: b}, nil
		}
		// A route without its binding is half-removed: start over with a new one.
		removeRemoteRoute(route, "binding_missing")
	}
	if status, message, reason := projectLinkGate(claims, crewProfileID); status != 0 {
		log.Printf("[REMOTE_CONTROL] event=relay_record_refused project= actor=%s reason=%s", logUsernameForUserID(claims.UserID), reason)
		return crewSyncReply{}, &crewSyncFailure{Code: "team_link_refused", Message: message, Status: status}
	}
	id := uuid.NewString()
	binding := crewroot.SyncBinding{Mode: "relay", ArchiveOnly: input.ArchiveOnly, SplitFiles: input.SplitFiles, PairID: input.PairID, Side: "server", Editing: "local", PeerProjectID: input.SourceID, MacName: input.MacName, MacID: machine, MachineKind: kind}
	if err := crewroot.WriteSync(id, binding); err != nil {
		return crewSyncReply{}, err
	}
	route := remoteControlRoute{ID: id, OwnerID: claims.UserID, SourceProjectID: input.SourceID, Title: input.Name, MachineID: machine, MachineName: input.MacName, MachineKind: kind, CreatedAt: now, UpdatedAt: now}
	if err := saveRemoteRoute(route); err != nil {
		removeCrewSyncFiles(id)
		return crewSyncReply{}, err
	}
	log.Printf("[REMOTE_CONTROL] event=relay_record_created project=%s source=%s machine=%s kind=%s owner=%s reason=remote_on", id, input.SourceID, machine, kind, logUsernameForUserID(claims.UserID))
	if input.PreviousProjectID != "" {
		moveCrewTeamToTwin(claims.UserID, input.PreviousProjectID, id)
	}
	return crewSyncReply{ProjectID: id, Binding: &binding}, nil
}

// crewRelayOwnerGate admits the owner of a Mac project reached through the server: its Remote Route, or an older
// server copy through the registry. It checks access only; it resolves no folders.
func (api *StreamingAPI) crewRelayOwnerGate(ctx context.Context, claims *UserClaims, id string) error {
	if route, ok := remoteRouteByID(workspaceTokenProjectID(id)); ok {
		if failure := crewSyncClaimsGate(claims, id); failure != nil {
			return failure
		}
		if route.OwnerID != claims.UserID {
			logOnChange("remote_route_refused|"+route.ID+"|"+claims.UserID, "[REMOTE_CONTROL] event=relay_record_refused project=%s actor=%s reason=not_owner", route.ID, logUsernameForUserID(claims.UserID))
			return &crewSyncFailure{Code: crewSyncForbiddenCode, Status: 403, Message: "only this project's owner can reach it from the phone and the web"}
		}
		return nil
	}
	_, err := api.crewSyncRoots(ctx, claims, id)
	return err
}

// unpairRemoteRoute: Remote Control off (or the project deleted) on the Mac that holds the pair.
func unpairRemoteRoute(w http.ResponseWriter, claims *UserClaims, route remoteControlRoute, pair, reason string) {
	if failure := crewSyncClaimsGate(claims, route.ID); failure != nil || route.OwnerID != claims.UserID {
		log.Printf("[REMOTE_CONTROL] event=relay_record_refused project=%s actor=%s reason=not_owner", route.ID, logUsernameForUserID(claims.UserID))
		externalError(w, 403, "sync_unavailable", "only this project's owner can turn this off")
		return
	}
	b, err := crewroot.ReadSync(route.ID)
	if err != nil || b == nil || pair == "" || b.PairID != pair {
		log.Printf("[REMOTE_CONTROL] event=relay_record_refused project=%s actor=%s reason=wrong_pair", route.ID, logUsernameForUserID(claims.UserID))
		externalError(w, 409, "wrong_pair", "Turn this off from the Mac that holds this project.")
		return
	}
	switch reason {
	case "project_deleted", "project_excluded":
	default:
		reason = "remote_off"
	}
	removeRemoteRoute(route, reason)
	externalJSON(w, crewSyncReply{ProjectID: route.ID})
}

// promoteRemoteRoute turns a Remote Route into the server Team record its Team needs, on the same ID and pair
// (Start Team on the Mac). The route file goes; the relay binding stays.
func (api *StreamingAPI) promoteRemoteRoute(ctx context.Context, claims *UserClaims, route remoteControlRoute) error {
	b, err := crewroot.ReadSync(route.ID)
	if err != nil || b == nil {
		return fmt.Errorf("this project is not connected to its Mac right now")
	}
	binding := *b
	name := firstNonEmptyTrimmed(route.Title, "Mac project")
	created, err := api.createWorkspace(ctx, claims, crewProfileID, crewSpec{Name: name}, false, workspaceCreation{SyncBinding: &binding, TeamLink: true, ReservedID: route.ID})
	if err != nil {
		log.Printf("[REMOTE_CONTROL] event=relay_record_promote_failed project=%s actor=%s reason=%q", route.ID, logUsernameForUserID(claims.UserID), err.Error())
		return err
	}
	if err := crewroot.WriteSync(created, binding); err != nil {
		return err
	}
	dropRemoteRouteRecord(route.ID)
	log.Printf("[REMOTE_CONTROL] event=relay_record_promoted project=%s source=%s machine=%s reason=team_enabled", route.ID, route.SourceProjectID, route.MachineID)
	return nil
}

// remoteRouteNavigationItems lists the caller's Remote Routes for their phone and browser, under each machine's name.
func remoteRouteNavigationItems(claims *UserClaims, query string) []remoteRouteNavigation {
	out := []remoteRouteNavigation{}
	for _, route := range remoteRoutesOfOwner(claims.UserID) {
		if query != "" && !strings.Contains(strings.ToLower(route.Title), query) {
			continue
		}
		if token := claims.AccessToken; token != nil && !workspaceDashboardTokenAllows(claims, crewProfileID, route.ID) {
			continue
		}
		b, err := crewroot.ReadSync(route.ID)
		if err != nil || b == nil {
			continue
		}
		out = append(out, remoteRouteNavigation{route: route, binding: b})
	}
	return out
}

type remoteRouteNavigation struct {
	route   remoteControlRoute
	binding *crewroot.SyncBinding
}

// migrateLegacyRelayTwins moves the empty online copies older servers made for Remote Control into Remote Routes, once
// per server: same ID and pair, so the Macs and phones keep working. A copy with a Team on, or people in its Team, stays.
// Each copy is backed up before its folder goes. A copy that is skipped stays an ordinary online project (it keeps
// working as before) and is not retried: the pass writes remote-control/legacy-migration-done.json and later starts
// do nothing. Delete that file to run the pass again.
func (api *StreamingAPI) migrateLegacyRelayTwins(ctx context.Context) {
	if IsLocalMode() {
		return
	}
	state, err := crewroot.StateRoot()
	if err != nil {
		return
	}
	marker := filepath.Join(state, "remote-control", "legacy-migration-done.json")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	entries, _ := os.ReadDir(filepath.Join(state, "crew-sync"))
	migrated, skipped := 0, 0
	reasons := map[string]int{}
	example := map[string]string{}
	skip := func(id, reason string) {
		skipped++
		reasons[reason]++
		if example[reason] == "" {
			example[reason] = id
		}
	}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !ok || strings.HasSuffix(id, "-files") || strings.HasSuffix(id, "-agents") {
			continue
		}
		if _, isRoute := remoteRouteByID(id); isRoute {
			continue
		}
		b, err := crewroot.ReadSync(id)
		if err != nil || b == nil || b.Side != "server" || b.Mode != "relay" || b.Editing != "local" {
			continue
		}
		owner := ownerOfCrewProjectID(id)
		if owner == "" {
			continue
		}
		if t, err := readCrewTeam(id); err == nil && (t.On || len(t.People) > 0 || t.Folder.shared()) {
			skip(id, "has_team")
			continue
		}
		if err := api.migrateLegacyRelayTwin(ctx, owner, id, *b); err != nil {
			// "read_error: no_manifest root=..." counts as read_error/no_manifest.
			reason, _, _ := strings.Cut(strings.Replace(err.Error(), ": ", "/", 1), " ")
			skip(id, reason)
			log.Printf("[REMOTE_CONTROL] event=relay_record_migration_skipped project=%s reason=%q", id, err.Error())
			continue
		}
		migrated++
	}
	// One summary line per server: skip counts by reason, with one example project for each.
	summary := make([]string, 0, len(reasons))
	for reason, n := range reasons {
		summary = append(summary, fmt.Sprintf("%s:%d(e.g.%s)", reason, n, example[reason]))
	}
	sort.Strings(summary)
	log.Printf("[REMOTE_CONTROL] event=relay_record_migration_done migrated=%d skipped=%d skipped_by_reason=%s", migrated, skipped, strings.Join(summary, ","))
	if err := fsutil.WriteJSONAtomic(marker, map[string]any{"done_at": time.Now().UTC().Format(time.RFC3339), "migrated": migrated, "skipped": skipped, "skipped_by_reason": reasons}, 0o600); err != nil {
		log.Printf("[REMOTE_CONTROL] event=relay_record_migration_marker_failed reason=%q", err.Error())
	}
}

func (api *StreamingAPI) migrateLegacyRelayTwin(ctx context.Context, owner, id string, binding crewroot.SyncBinding) error {
	claims := &UserClaims{UserID: owner, Username: owner}
	ctx = context.WithValue(ctx, UserContextKey, claims)
	roots, found, err := crewStorageRoots(crewProjectRootByID(id))
	if err != nil || !found || roots.ID != id || roots.Owner != owner {
		return fmt.Errorf("read_error: folder_not_resolved found=%t", found)
	}
	// The exact manifest problem (no_manifest, manifest_unreadable, other_product, ...) goes in the reason; it was a
	// blind "settings are unavailable" before.
	manifest, err := readCrewProjectMetadata(ctx, crewProfileID, roots.Virtual)
	if err != nil {
		return fmt.Errorf("read_error: %s root=%s", projectSkipReason(err), roots.Virtual)
	}
	if manifest.ID != id {
		return fmt.Errorf("read_error: manifest_id_mismatch root=%s", roots.Virtual)
	}
	title := strings.TrimSpace(manifest.Title)
	backup, err := backupCrewFolders(roots)
	if err != nil {
		return fmt.Errorf("backup_failed: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	route := remoteControlRoute{ID: id, OwnerID: owner, SourceProjectID: binding.PeerProjectID, Title: firstNonEmptyTrimmed(title, "Mac project"), MachineID: binding.MacID, MachineName: binding.MacName, MachineKind: normalizeMachineKind(binding.MachineKind), CreatedAt: now, UpdatedAt: now}
	if err := saveRemoteRoute(route); err != nil {
		return fmt.Errorf("write_failed: %w", err)
	}
	base := httptest.NewRequest(http.MethodDelete, "/", nil).WithContext(context.WithValue(ctx, UserContextKey, claims))
	status, body := scheduleHandler(base, api.handleDeleteAgentProfileProject, http.MethodDelete, "/api/agent-profiles/"+crewProfileID+"/projects/"+id,
		map[string]string{"id": crewProfileID, "project_id": id}, nil, nil)
	if status >= 300 {
		dropRemoteRouteRecord(id)
		return fmt.Errorf("delete_failed status=%d: %s", status, strings.TrimSpace(string(body)))
	}
	// Deleting the folder may take the relay binding with it; the route keeps the same pair.
	if err := crewroot.WriteSync(id, binding); err != nil {
		return fmt.Errorf("binding_write_failed: %w", err)
	}
	log.Printf("[REMOTE_CONTROL] event=relay_record_migrated project=%s source=%s machine=%s backup=%s reason=empty_legacy_twin", id, binding.PeerProjectID, binding.MacID, filepath.Base(backup))
	return nil
}
