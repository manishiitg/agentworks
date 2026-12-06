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
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	workspaceutils "github.com/manishiitg/coding-agent-loop/workspace/utils"
)

// The header-summary poll (every 5s per open tab) used to re-read every
// workflow.json through the workspace service whenever a 5s cache expired,
// which was nearly every poll. The index keeps parsed manifests and
// revalidates with the single folder listing discovery already makes: that
// listing carries each workflow.json's size and mtime, so only changed
// manifests are re-read. Writes made through this server mark their folder
// dirty so a same-second rewrite is never missed; a periodic full re-read
// covers anything the stamps could not see.
const manifestIndexFullReadInterval = 5 * time.Minute

var (
	manifestMutationGeneration atomic.Uint64
	manifestDirtyFolders       sync.Map // workflow folder -> struct{}
	manifestDirtyAll           atomic.Bool
)

// noteWorkspaceMutation records a workspace write or delete made by this
// server. Only workflow.json files and folder removals affect the index.
func noteWorkspaceMutation(filePath string, folder bool) {
	invalidateHotDocuments(filePath, folder)
	publishCrewPanelPathChanged(filePath)
	clean := strings.Trim(path.Clean("/"+strings.TrimSpace(filePath)), "/")
	invalidateDashboardListCacheForPath(clean, folder)
	if liveFeedReportPath(clean) {
		publishReportChanged(clean)
	}
	switch {
	case folder:
		if parts := strings.Split(clean, "/"); len(parts) >= 2 && parts[0] == "Workflow" {
			// Discovery's folder listing detects removals. Re-read only the
			// affected workflow, not every other workflow on the server.
			manifestDirtyFolders.Store(strings.Join(parts[:2], "/"), struct{}{})
		} else {
			manifestDirtyAll.Store(true)
		}
	case path.Base(clean) == "workflow.json" || path.Base(clean) == "script.json":
		dir := path.Dir(clean)
		manifestDirtyFolders.Store(dir, struct{}{})
		// Crew Python scripts live at Workflow/<id>/code/script.json while the
		// manifest index keys them by Workflow/<id>.
		if path.Base(clean) == "script.json" && path.Base(dir) == "code" {
			manifestDirtyFolders.Store(path.Dir(dir), struct{}{})
		}
	case automationRecordNames[path.Base(clean)]:
		if parts := strings.Split(clean, "/"); len(parts) >= 2 && parts[0] == "Workflow" {
			manifestDirtyFolders.Store(strings.Join(parts[:2], "/"), struct{}{})
		} else {
			return
		}
	default:
		return
	}
	manifestMutationGeneration.Add(1)
	noteScheduleSummaryChange()
}

// invalidateWorkflowManifestIndex forces the next discovery to re-read every
// manifest (used by explicit cache invalidation from schedule/workflow edits).
func invalidateWorkflowManifestIndex() {
	manifestDirtyAll.Store(true)
	manifestMutationGeneration.Add(1)
	noteScheduleSummaryChange()
}

type manifestStamp struct {
	modified string
	size     int64
	known    bool // the listing included this folder's children
	present  bool // workflow.json exists in the listing
}

type manifestIndexEntry struct {
	stamp    manifestStamp
	manifest *WorkflowManifest
	// failed: this workflow.json could not be read. It stays out of the
	// results and is read again only when the file changes, instead of on
	// every discovery.
	failed bool
}

type workflowManifestIndex struct {
	mu           sync.Mutex
	entries      map[string]manifestIndexEntry
	order        []string
	built        bool
	seenGen      uint64
	workspaceURL string
	checkedAt    time.Time
	fullAt       time.Time

	// Swappable for tests.
	list func(context.Context) ([]string, map[string]manifestStamp, error)
	read func(context.Context, string) (*WorkflowManifest, bool, error)
}

var workflowManifests = &workflowManifestIndex{
	list: listWorkflowFoldersWithManifestStamps,
	read: readWorkflowManifestNoMigrate,
}

// discover returns the current manifests, revalidating at most every
// `freshness` (or immediately after a local manifest write).
func (x *workflowManifestIndex) discover(ctx context.Context, freshness time.Duration) ([]DiscoveredWorkflow, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	wsURL := getWorkspaceAPIURL()
	if x.built && wsURL != x.workspaceURL {
		x.built = false
		x.entries = nil
		x.order = nil
	}
	gen := manifestMutationGeneration.Load()
	now := time.Now()
	if x.built && gen == x.seenGen && freshness > 0 && now.Sub(x.checkedAt) < freshness {
		return x.snapshotLocked(), nil
	}

	folders, stamps, err := x.list(ctx)
	if err != nil {
		return nil, err
	}
	dirtyAll := manifestDirtyAll.Swap(false)
	full := !x.built || now.Sub(x.fullAt) >= manifestIndexFullReadInterval || dirtyAll

	next := make(map[string]manifestIndexEntry, len(folders))
	order := make([]string, 0, len(folders))
	for _, folder := range folders {
		stamp := stamps[folder]
		_, dirty := manifestDirtyFolders.LoadAndDelete(folder)
		if stamp.known && !stamp.present {
			continue // listed children contain no workflow.json
		}
		prev, ok := x.entries[folder]
		if ok && !full && !dirty && stamp.known && stamp == prev.stamp {
			next[folder] = prev
			if !prev.failed {
				order = append(order, folder)
			}
			continue
		}
		if ok && prev.failed && !dirty && stamp.known && stamp == prev.stamp {
			next[folder] = prev // unchanged since it failed; the full re-read does not retry it either
			continue
		}
		manifest, exists, readErr := x.read(ctx, folder)
		if readErr != nil {
			log.Printf("[WARN] workflow manifest index: error reading manifest from %s: %v (not retried until it changes)", folder, readErr)
			if stamp.known {
				next[folder] = manifestIndexEntry{stamp: stamp, failed: true}
			}
			continue
		}
		if !exists {
			continue
		}
		next[folder] = manifestIndexEntry{stamp: stamp, manifest: manifest}
		order = append(order, folder)
	}

	for folder := range x.entries {
		if _, kept := next[folder]; !kept {
			manifestDirtyFolders.Delete(folder)
		}
	}
	x.entries, x.order = next, order
	x.built, x.seenGen, x.workspaceURL, x.checkedAt = true, gen, wsURL, now
	if full {
		x.fullAt = now
	}
	return x.snapshotLocked(), nil
}

func (x *workflowManifestIndex) snapshotLocked() []DiscoveredWorkflow {
	out := make([]DiscoveredWorkflow, 0, len(x.order))
	for _, folder := range x.order {
		out = append(out, DiscoveredWorkflow{WorkspacePath: folder, Manifest: x.entries[folder].manifest})
	}
	return out
}

// listWorkflowFoldersWithManifestStamps is listWorkspaceFolders plus each
// folder's workflow.json size/mtime from the same response (non-root
// listings include metadata).
func listWorkflowFoldersWithManifestStamps(ctx context.Context) ([]string, map[string]manifestStamp, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", getWorkspaceAPIURL()+"/api/documents", nil)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create request: %w", err)
	}
	q := req.URL.Query()
	q.Add("folder", "Workflow")
	q.Add("max_depth", "1")
	req.URL.RawQuery = q.Encode()

	resp, err := workspaceHTTPClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to call workspace API: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return []string{}, map[string]manifestStamp{}, nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("workspace API returned status %d: %s", resp.StatusCode, string(body))
	}
	folders, stamps, err := parseWorkflowFolderListing(body)
	if err != nil {
		return nil, nil, err
	}
	bindings, err := readCrewExecutables()
	if err != nil {
		return nil, nil, err
	}
	var autoStamp string
	var hasAutoStamp bool
	if len(bindings) > 0 && colocatedWorkspace() {
		autoStamp, hasAutoStamp = crewPanelAutomationStamp(ctx)
	}
	ctx = crewroot.EnsureReadResolver(ctx, fsutil.WorkspaceDocsRoot())
	for _, binding := range bindings {
		if binding.Kind == "script" {
			if !slices.Contains(folders, binding.Root) {
				folders = append(folders, binding.Root)
			}
			stamps[binding.Root] = crewScriptManifestStamp(ctx, binding, autoStamp, hasAutoStamp)
		}
	}
	return folders, stamps, nil
}

// crewScriptManifestStamp computes a stat-based change stamp for a Crew Python
// script manifest on a colocated workspace. Without a known stamp, every 5s
// discovery expiry re-read every script's script.json and parent Crew manifest
// while holding workflowManifests.mu.
func crewScriptManifestStamp(ctx context.Context, binding crewExecutableBinding, autoStamp string, hasAutoStamp bool) manifestStamp {
	if !hasAutoStamp || !colocatedWorkspace() {
		return manifestStamp{present: true}
	}
	docs := fsutil.WorkspaceDocsRoot()
	resolver, _, _ := crewroot.ReadResolverForContext(ctx, docs)
	var automationDir string
	fileToken := func(virtual string, required bool) (string, int64, string, bool) {
		physical, err := workspaceutils.ResolveUserPathWithResolver(docs, virtual, "", resolver)
		if err != nil {
			if !required && automationDir != "" && errors.Is(err, crewroot.ErrCrewFolderMissing) {
				if info, statErr := os.Stat(automationDir); statErr == nil && info.IsDir() {
					if ct, ok := hotChangeTime(info); ok {
						return fmt.Sprintf("d:%d:%d:%d", info.ModTime().UnixNano(), ct[0], ct[1]), 0, "", true
					}
				}
			}
			return "", 0, "", false
		}
		st, state := statHotDocument(physical)
		switch state {
		case hotPresent:
			ct, ok := hotChangeTime(st.file)
			if !ok {
				return "", 0, "", false
			}
			return fmt.Sprintf("p:%d:%d:%d:%d", st.file.Size(), st.file.ModTime().UnixNano(), ct[0], ct[1]), st.file.Size(), physical, true
		case hotMissing:
			if required {
				return "", 0, "", false
			}
			ct, ok := hotChangeTime(st.file)
			if !ok {
				return "", 0, "", false
			}
			return fmt.Sprintf("m:%d:%d:%d", st.file.ModTime().UnixNano(), ct[0], ct[1]), 0, physical, true
		default:
			return "", 0, "", false
		}
	}
	scriptTok, scriptSize, scriptPhysical, ok := fileToken(path.Join(binding.Root, "code/script.json"), true)
	if !ok {
		return manifestStamp{present: true}
	}
	// scriptPhysical is <automation>/code/<id>/script.json; if .agentworks/settings/
	// has not been created yet, stamp <automation> so creating settings/ invalidates.
	automationDir = filepath.Dir(filepath.Dir(filepath.Dir(scriptPhysical)))
	productTok, _, _, ok := fileToken(path.Join(binding.CrewRoot, "product.json"), false)
	if !ok {
		return manifestStamp{present: true}
	}
	runtimeTok, _, _, ok := fileToken(path.Join(binding.CrewRoot, "workflow.json"), false)
	if !ok {
		return manifestStamp{present: true}
	}
	owner, _ := crewProjectOwnerID(binding.CrewRoot)
	var b strings.Builder
	b.Grow(len(scriptTok) + len(productTok) + len(runtimeTok) + len(autoStamp) + len(owner) + len(binding.ID) + 16)
	b.WriteString(binding.ID)
	b.WriteByte('|')
	b.WriteString(owner)
	b.WriteByte('|')
	b.WriteString(strconv.FormatInt(scriptSize, 10))
	b.WriteByte('|')
	b.WriteString(scriptTok)
	b.WriteByte('|')
	b.WriteString(productTok)
	b.WriteByte('|')
	b.WriteString(runtimeTok)
	b.WriteByte('|')
	b.WriteString(autoStamp)
	return manifestStamp{known: true, present: true, size: scriptSize, modified: b.String()}
}

type workflowListingNode struct {
	Filepath     string                `json:"filepath"`
	Type         string                `json:"type"`
	Size         int64                 `json:"size"`
	LastModified string                `json:"last_modified"`
	Children     []workflowListingNode `json:"children"`
}

func parseWorkflowFolderListing(body []byte) ([]string, map[string]manifestStamp, error) {
	var apiResp struct {
		Data []workflowListingNode `json:"data"`
	}
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return nil, nil, fmt.Errorf("failed to parse folder listing: %w", err)
	}
	var folders []string
	stamps := map[string]manifestStamp{}
	for _, root := range apiResp.Data {
		for _, child := range root.Children {
			if child.Type != "folder" || child.Filepath == "" {
				continue
			}
			folders = append(folders, child.Filepath)
			stamp := manifestStamp{known: child.Children != nil}
			for _, file := range child.Children {
				if path.Base(file.Filepath) == "workflow.json" && file.Type != "folder" {
					stamp.present = true
					stamp.size = file.Size
					stamp.modified = file.LastModified
					// Without an mtime the stamp cannot prove anything unchanged.
					if file.LastModified == "" {
						stamp.known = false
					}
				}
			}
			stamps[child.Filepath] = stamp
		}
	}
	return folders, stamps, nil
}
