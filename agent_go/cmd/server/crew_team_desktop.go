package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"golang.org/x/sync/singleflight"

	"github.com/manishiitg/coding-agent-loop/workspace/publication"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

const (
	desktopTeamStatusFreshTTL      = 20 * time.Second
	desktopTeamStatusStaleTTL      = 5 * time.Minute
	desktopTeamStatusRemoteTimeout = 5 * time.Second
	desktopTeamStatusMaxEntries    = 128
)

type desktopTeamStatusRemote struct {
	team      crewTeam
	clashes   []crewTeamClash
	clashesOK bool
}

type desktopTeamStatusCacheEntry struct {
	data       desktopTeamStatusRemote
	expires    time.Time
	staleUntil time.Time
}

var desktopTeamStatusCache = struct {
	sync.Mutex
	entries    map[string]desktopTeamStatusCacheEntry
	refreshing map[string]bool
	group      singleflight.Group
}{
	entries:    make(map[string]desktopTeamStatusCacheEntry),
	refreshing: make(map[string]bool),
}

func desktopTeamStatusCacheKey(owner, connID, project string) string {
	return owner + "\x00" + connID + "\x00" + project
}

func cloneDesktopTeamStatusRemote(src desktopTeamStatusRemote) desktopTeamStatusRemote {
	cp := src
	if src.clashes != nil {
		cp.clashes = append([]crewTeamClash(nil), src.clashes...)
	}
	return cp
}

func invalidateDesktopTeamStatusCache(owner, connID, project string) {
	key := desktopTeamStatusCacheKey(owner, connID, project)
	desktopTeamStatusCache.Lock()
	delete(desktopTeamStatusCache.entries, key)
	desktopTeamStatusCache.Unlock()
}

func storeDesktopTeamStatusCache(key string, data desktopTeamStatusRemote, now time.Time) {
	desktopTeamStatusCache.Lock()
	for k, cached := range desktopTeamStatusCache.entries {
		if now.After(cached.staleUntil) {
			delete(desktopTeamStatusCache.entries, k)
		}
	}
	if len(desktopTeamStatusCache.entries) >= desktopTeamStatusMaxEntries {
		for k := range desktopTeamStatusCache.entries {
			delete(desktopTeamStatusCache.entries, k)
			break
		}
	}
	desktopTeamStatusCache.entries[key] = desktopTeamStatusCacheEntry{
		data:       cloneDesktopTeamStatusRemote(data),
		expires:    now.Add(desktopTeamStatusFreshTTL),
		staleUntil: now.Add(desktopTeamStatusStaleTTL),
	}
	desktopTeamStatusCache.Unlock()
}

func fetchDesktopTeamStatusRemote(ctx context.Context, owner string, c desktopConnection, project string) (desktopTeamStatusRemote, error) {
	ok, release := desktopProxyTryAcquire(c.ID)
	if !ok {
		return desktopTeamStatusRemote{}, &crewRemoteTransportError{Message: "cannot reach your company's server; local changes stay on this computer"}
	}
	if release != nil {
		defer release()
	}
	reqCtx, cancel := context.WithTimeout(ctx, desktopTeamStatusRemoteTimeout)
	defer cancel()

	var t crewTeam
	if err := crewTeamRemoteJSON(withCrewTeamCaller(reqCtx, "desktop_status"), owner, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &t); err != nil {
		var transportErr *crewRemoteTransportError
		if errors.As(err, &transportErr) {
			markDesktopProxyUnreachable(c.ID)
		}
		return desktopTeamStatusRemote{}, err
	}
	clearDesktopProxyUnreachable(c.ID)

	out := desktopTeamStatusRemote{team: t}
	if t.FolderAccess && t.Folder.ID != "" {
		var open struct {
			Clashes []crewTeamClash `json:"clashes"`
		}
		if err := crewTeamRemoteJSON(reqCtx, owner, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/clashes?folder_id="+url.QueryEscape(t.Folder.ID), nil, &open); err == nil {
			out.clashes = open.Clashes
			out.clashesOK = true
		}
	}
	return out, nil
}

func cachedDesktopTeamStatus(ctx context.Context, owner string, c desktopConnection, project string) (desktopTeamStatusRemote, bool, error) {
	key := desktopTeamStatusCacheKey(owner, c.ID, project)
	now := time.Now()
	desktopTeamStatusCache.Lock()
	if entry, ok := desktopTeamStatusCache.entries[key]; ok && now.Before(entry.staleUntil) {
		cached := cloneDesktopTeamStatusRemote(entry.data)
		needsRefresh := !now.Before(entry.expires) && !desktopTeamStatusCache.refreshing[key] && !crewTeamRefusedRecently(project)
		if needsRefresh {
			desktopTeamStatusCache.refreshing[key] = true
		}
		desktopTeamStatusCache.Unlock()
		if needsRefresh {
			go func() {
				defer func() {
					desktopTeamStatusCache.Lock()
					delete(desktopTeamStatusCache.refreshing, key)
					desktopTeamStatusCache.Unlock()
				}()
				fresh, err := fetchDesktopTeamStatusRemote(context.Background(), owner, c, project)
				if err == nil {
					noteCrewTeamRead(project, nil)
					storeDesktopTeamStatusCache(key, fresh, time.Now())
					return
				}
				noteCrewTeamRead(project, err)
				var httpErr *crewRemoteHTTPError
				if errors.As(err, &httpErr) && (httpErr.Status == http.StatusForbidden || httpErr.Status == http.StatusNotFound || httpErr.Status == http.StatusUnauthorized) {
					invalidateDesktopTeamStatusCache(owner, c.ID, project)
				}
			}()
		}
		return cached, !desktopProxyInCooldown(c.ID), nil
	}
	desktopTeamStatusCache.Unlock()

	if crewTeamRefusedRecently(project) {
		return desktopTeamStatusRemote{}, false, &crewRemoteHTTPError{Status: http.StatusForbidden, Code: "team_forbidden", Message: "This team is no longer accessible."}
	}

	value, err, _ := desktopTeamStatusCache.group.Do(key, func() (any, error) {
		fresh, err := fetchDesktopTeamStatusRemote(ctx, owner, c, project)
		if err != nil {
			noteCrewTeamRead(project, err)
			return desktopTeamStatusRemote{}, err
		}
		noteCrewTeamRead(project, nil)
		storeDesktopTeamStatusCache(key, fresh, time.Now())
		return fresh, nil
	})
	if err != nil {
		return desktopTeamStatusRemote{}, false, err
	}
	return cloneDesktopTeamStatusRemote(value.(desktopTeamStatusRemote)), true, nil
}

// crewTeamShareSize counts the files a share choice would sync from this Crew's folder, by the same rules as a sync.
func crewTeamShareSize(root string, share crewTeamFolder) (count, bytes int64) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if publication.ExcludedDirectory(rel) || !crewTeamAllowed(rel+"/file.txt") || !share.walks(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink == 0 && crewTeamAllowed(rel) && share.holds(rel) {
			if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
				count++
				bytes += info.Size()
			}
		}
		return nil
	})
	return count, bytes
}

// Only the desktop itself may inspect its saved account's local working path.
// Remote callers continue to use the folder-only server APIs.
func (api *StreamingAPI) handleDesktopTeamStatus(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	owner := GetUserFromContext(r.Context()).UserID
	c, e := desktopConnectionFor(owner, mux.Vars(r)["connection"])
	if e != nil {
		externalError(w, 404, "connection_missing", "Connect your company in the app first.")
		return
	}
	project := mux.Vars(r)["project"]
	remote, reachable, err := cachedDesktopTeamStatus(r.Context(), owner, c, project)
	if err != nil {
		externalError(w, 409, "team_offline", "Your company is offline. Your downloaded folders remain on this computer.")
		return
	}
	t := remote.team
	if !t.FolderAccess {
		externalError(w, 403, "team_folder_forbidden", "Ask the owner to allow you to edit the shared folder.")
		return
	}
	dir, e := crewTeamLocalDir(owner, c, project, t.Folder.ID)
	if e != nil {
		externalError(w, 400, "team_unavailable", e.Error())
		return
	}
	b, e := readCrewTeamLocal(dir)
	if e != nil && err == nil {
		_, b, e = api.ensureCrewTeamLocal(r.Context(), owner, c, t)
	}
	if e != nil {
		externalError(w, 409, "team_unavailable", "Connect to your company once to download this shared folder.")
		return
	}
	status := b.Status
	message := b.Error
	if !reachable {
		status = "offline"
		message = "Saved on " + machineDisplayLabel(currentMachineKind(), desktopMacDisplayName()) + ". Changes will send when connected."
	}
	if len(b.TooLarge) > 0 && message == "" {
		message = crewTeamTooLargeNotice(b.TooLarge)
	}
	// Skipped files, minus the ones synced on purpose; only single files can be chosen (exact paths, never folders).
	op := b.onPurpose()
	skipped, choosable := []string{}, []string{}
	for _, rel := range crewTeamSkipped(b.Root, t.Folder) {
		if op[rel] {
			continue
		}
		skipped = append(skipped, rel)
		if info, err := os.Lstat(filepath.Join(b.Root, filepath.FromSlash(rel))); err == nil && info.Mode().IsRegular() {
			choosable = append(choosable, rel)
		}
	}
	mine := []string{}
	for _, rel := range b.SyncAnyway {
		if !slices.Contains(b.StopSyncing, rel) {
			mine = append(mine, rel)
		}
	}
	// The Sync line, worded like the website's (crewTeamCopyLine), so both apps show one line for a copy.
	line, problem, attention, progress := crewTeamMacCopyLineWithClashes(r.Context(), owner, c, project, t, dir, b, reachable, remote.clashes, remote.clashesOK)
	externalJSON(w, map[string]any{"project_id": project, "local_folder": b.Root, "local_project_id": b.LocalProject, "status": status, "message": message, "last_synced": b.LastSynced, "file_count": len(b.Files),
		"skipped": skipped, "skipped_files": choosable, "synced_on_purpose": mine, "too_large": b.TooLarge, "previous_folders": crewTeamPreviousLocalFolders(dir, b), "progress": progress,
		"line": line, "problem": problem, "attention": attention, "state": crewTeamSyncWord(b, problem, attention, progress), "stale": crewTeamSyncStale(b, problem || progress != nil, time.Now())})
}

// setCrewTeamSyncAnyway is this person's own choice for one file that looks like it holds passwords or keys (owner,
// 5 Nov): on syncs it to everyone in the Team from the next round; off removes it from the shared folder and keeps it
// on this computer. Only files the folder skips can be chosen, by exact path.
func setCrewTeamSyncAnyway(ctx context.Context, dir, rel string, on bool) error {
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	defer unlock()
	b, err := readCrewTeamLocal(dir)
	if err != nil {
		return err
	}
	if on {
		info, err := os.Lstat(filepath.Join(b.Root, filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() || !publication.CredentialPath(rel) || !crewTeamAllowed(rel, crewTeamOnPurpose{rel: true}) {
			return fmt.Errorf("choose one of the skipped files in this shared folder")
		}
		if !slices.Contains(b.SyncAnyway, rel) {
			b.SyncAnyway = append(b.SyncAnyway, rel)
		}
		b.StopSyncing = slices.DeleteFunc(b.StopSyncing, func(p string) bool { return p == rel })
	} else {
		if !slices.Contains(b.SyncAnyway, rel) && !slices.Contains(b.FolderOnPurpose, rel) {
			return fmt.Errorf("that file is not synced on purpose")
		}
		b.SyncAnyway = slices.DeleteFunc(b.SyncAnyway, func(p string) bool { return p == rel })
		if !slices.Contains(b.StopSyncing, rel) {
			b.StopSyncing = append(b.StopSyncing, rel)
		}
	}
	b.Status = "pending"
	if err = saveCrewTeamLocal(dir, b); err != nil {
		return err
	}
	log.Printf("[CREW_TEAM] local project=%s event=sync_anyway path=%q on=%t", b.Project, rel, on)
	return nil
}

func (api *StreamingAPI) handleDesktopTeamSyncAnyway(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	var input struct {
		Path string `json:"path"`
		On   bool   `json:"on"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&input) != nil || input.Path == "" {
		externalError(w, 400, "invalid_request", "Choose a skipped file.")
		return
	}
	dir, err := api.crewTeamLocalDirFor(r.Context(), GetUserFromContext(r.Context()).UserID, mux.Vars(r)["connection"], mux.Vars(r)["project"])
	if err != nil {
		externalError(w, 409, "team_unavailable", err.Error())
		return
	}
	if err = setCrewTeamSyncAnyway(r.Context(), dir, input.Path, input.On); err != nil {
		externalError(w, 400, "sync_anyway_failed", err.Error())
		return
	}
	invalidateDesktopTeamStatusCache(GetUserFromContext(r.Context()).UserID, mux.Vars(r)["connection"], mux.Vars(r)["project"])
	externalJSON(w, map[string]any{"path": input.Path, "on": input.On})
}

// crewTeamLocalDirFor is this computer's copy of a team's current shared folder.
func (api *StreamingAPI) crewTeamLocalDirFor(ctx context.Context, owner, connection, project string) (string, error) {
	c, err := desktopConnectionFor(owner, connection)
	if err != nil {
		return "", fmt.Errorf("Connect your company in the app first.")
	}
	var t crewTeam
	if err = crewTeamRemoteJSON(withCrewTeamCaller(ctx, "desktop_local_dir"), owner, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &t); err != nil {
		return "", fmt.Errorf("Your company is offline; try again when connected.")
	}
	if !t.FolderAccess {
		return "", fmt.Errorf("This team has no shared folder for you.")
	}
	dir, err := crewTeamLocalDir(owner, c, project, t.Folder.ID)
	if err != nil {
		return "", err
	}
	if _, err = readCrewTeamLocal(dir); err != nil {
		return "", fmt.Errorf("This shared folder is not on this computer yet.")
	}
	return dir, nil
}

// Names only: excluded bytes never enter shared content or diagnostics.
func crewTeamSkipped(root string, folder crewTeamFolder) []string {
	out := []string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return nil
		}
		if p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		// Only what the Team shares: a Crew sharing team/ never lists the rest of the Crew (owner, 12 Nov).
		if d.IsDir() && !folder.walks(rel) {
			return filepath.SkipDir
		}
		if !d.IsDir() && !folder.holds(rel) {
			return nil
		}
		if publication.CredentialPath(rel) {
			out = append(out, rel)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() && (publication.ExcludedDirectory(rel) || strings.HasPrefix(rel, "_system")) {
			return filepath.SkipDir
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// Previously downloaded files remain on this person's computer after a folder
// change. These paths are local status only, never another person's grant.
func crewTeamPreviousLocalFolders(dir string, current crewTeamLocal) []string {
	out := []string{}
	entries, err := os.ReadDir(filepath.Dir(dir))
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		previous, err := readCrewTeamLocal(filepath.Join(filepath.Dir(dir), entry.Name()))
		if err == nil && previous.Project == current.Project && previous.Connection == current.Connection && previous.RemoteUser == current.RemoteUser && previous.FolderID != current.FolderID && previous.Root != current.Root {
			out = append(out, previous.Root)
		}
	}
	return out
}

// crewTeamMacCopyLine is this Mac's copy's one sync line, shown by the Team panel, Team › Files and team_sync sync:
// a round in progress, else the copy's state with any open clash by file. attention is amber, problem red.
func crewTeamMacCopyLine(ctx context.Context, owner string, c desktopConnection, project string, t crewTeam, dir string, b crewTeamLocal, reachable bool) (string, bool, bool, *crewTeamRound) {
	return crewTeamMacCopyLineWithClashes(ctx, owner, c, project, t, dir, b, reachable, nil, false)
}

func crewTeamMacCopyLineWithClashes(ctx context.Context, owner string, c desktopConnection, project string, t crewTeam, dir string, b crewTeamLocal, reachable bool, cachedClashes []crewTeamClash, hasCachedClashes bool) (string, bool, bool, *crewTeamRound) {
	progress := crewTeamRoundFor(dir)
	line, problem, attention := crewTeamCopyLine(b, t.Folder)
	switch {
	case progress != nil:
		line, problem, attention = crewAccessProgressLine(*progress), false, false
	case !reachable:
		line, problem, attention = "Can't sync: your company's server can't be reached. Changes here send when it's back.", true, false
	default:
		// An open clash stays on this Mac's line too, by file, until someone sorts it out (owner, 5 Nov).
		var clashes []crewTeamClash
		if hasCachedClashes {
			clashes = append([]crewTeamClash(nil), cachedClashes...)
		} else {
			var open struct {
				Clashes []crewTeamClash `json:"clashes"`
			}
			if crewTeamRemoteJSON(ctx, owner, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/clashes?folder_id="+url.QueryEscape(t.Folder.ID), nil, &open) == nil {
				clashes = open.Clashes
			}
		}
		if len(clashes) > 0 {
			slices.Reverse(clashes) // the server lists newest first
			if paths := crewTeamOpenClashPaths(clashes); len(paths) > 0 {
				line += " · " + crewTeamClashLine(paths) // a clash is on the line, not a failure
				attention = true
			}
		}
	}
	return line, problem, attention, progress
}
