package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Hand off a task (#6721 v4, part 3): start a new online agent in the Team's online project from a GitHub repository
// plus one task (+ menu, chat, or MCP tool from Claude Code / Codex). Unpushed changes go along only when switched on;
// starts Only me; a card in the source chat follows it from working to done with Open and Continue on this Mac.
// Out of scope: hand-offs with no repository, and a board of many hand-offs.

const handOffToolName = "hand_off"

var handOffStoreMu sync.Mutex

type handOffRepoOption struct {
	Root          string `json:"-"`
	Origin        string `json:"-"`
	Name          string `json:"name"`
	Remote        string `json:"remote"`
	DefaultBranch string `json:"default_branch"`
	DirtyCount    int    `json:"dirty_count"`
	Unpushed      int    `json:"unpushed"`
	Fetch         string `json:"fetch"` // ok, needs_key, unknown
}

type handOffRecord struct {
	ID                string `json:"id"`
	MacProject        string `json:"mac_project"`
	SourceKey         string `json:"source_key"`
	Title             string `json:"title"`
	Task              string `json:"task"`
	RepoName          string `json:"repo_name"`
	RepoRemote        string `json:"repo_remote"`
	Branch            string `json:"branch"`
	IncludeUnpushed   bool   `json:"include_unpushed"`
	OnlineProject     string `json:"online_project"`
	OnlineProjectName string `json:"online_project_name"`
	OnlineConnection  string `json:"online_connection"`
	ChatID            string `json:"chat_id"`
	AgentName         string `json:"agent_name"`
	Status            string `json:"status"` // working, done, failed
	LastSummary       string `json:"last_summary,omitempty"`
	Error             string `json:"error,omitempty"`
	StartedAt         string `json:"started_at"`
	UpdatedAt         string `json:"updated_at"`
}

type handOffPreview struct {
	Ready             bool                `json:"ready"`
	Problem           string              `json:"problem,omitempty"`
	Server            string              `json:"server,omitempty"`
	OnlineProject     string              `json:"online_project,omitempty"`
	OnlineProjectName string              `json:"online_project_name,omitempty"`
	NewProject        bool                `json:"new_project,omitempty"`
	CanAddKey         bool                `json:"can_add_key,omitempty"`
	OwnerName         string              `json:"owner_name,omitempty"`
	Repos             []handOffRepoOption `json:"repos"`
	Items             []handOffRecord     `json:"items"`
}

func handOffStorePath(privateRoot string) string {
	if privateRoot == "" {
		return ""
	}
	return filepath.Join(privateRoot, "continue-online", "handoffs.json")
}

func loadHandOffRecords(privateRoot string) []handOffRecord {
	path := handOffStorePath(privateRoot)
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var records []handOffRecord
	if json.Unmarshal(data, &records) != nil {
		return nil
	}
	return records
}

func saveHandOffRecords(privateRoot string, records []handOffRecord) {
	path := handOffStorePath(privateRoot)
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	if len(records) > 30 {
		records = records[len(records)-30:]
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o600)
}

func handOffDefaultBranch(top string) string {
	if ref := continueOnlineGit(top, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); ref != "" {
		return strings.TrimPrefix(ref, "origin/")
	}
	if branch := continueOnlineGit(top, "rev-parse", "--abbrev-ref", "HEAD"); branch != "" && branch != "HEAD" {
		return branch
	}
	return "main"
}

// handOffDiscoverRepos finds git repositories with an origin remote inside the Mac project folder.
func handOffDiscoverRepos(filesRoot string) []handOffRepoOption {
	candidates := []string{filesRoot}
	if entries, err := os.ReadDir(filesRoot); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			sub := filepath.Join(filesRoot, entry.Name())
			// Skip subdirectories that have no .git entry before spawning git (#6900).
			if _, err := os.Stat(filepath.Join(sub, ".git")); err != nil {
				continue
			}
			candidates = append(candidates, sub)
		}
	}
	seen := map[string]bool{}
	tops := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		top := continueOnlineGit(dir, "rev-parse", "--show-toplevel")
		if top == "" || seen[top] {
			continue
		}
		seen[top] = true
		tops = append(tops, top)
	}
	if len(tops) == 0 {
		return []handOffRepoOption{}
	}
	type rawRepo struct {
		top           string
		origin        string
		defaultBranch string
		dirtyCount    int
		unpushed      int
	}
	found := make([]rawRepo, len(tops))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, top := range tops {
		wg.Add(1)
		go func(idx int, repoTop string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			origin := continueOnlineGit(repoTop, "remote", "get-url", "origin")
			if origin == "" {
				return
			}
			unpushed := 0
			_, _ = fmt.Sscan(continueOnlineGit(repoTop, "rev-list", "--count", "HEAD", "--not", "--remotes"), &unpushed)
			found[idx] = rawRepo{
				top:           repoTop,
				origin:        origin,
				defaultBranch: handOffDefaultBranch(repoTop),
				dirtyCount:    continueOnMacDirtyCount(repoTop),
				unpushed:      unpushed,
			}
		}(i, top)
	}
	wg.Wait()

	names := map[string]bool{}
	out := make([]handOffRepoOption, 0, len(found))
	for _, item := range found {
		if item.origin == "" {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(continueOnlineHTTPS(item.origin)), ".git")
		if name == "" || name == "." || names[name] {
			name = filepath.Base(item.top)
		}
		names[name] = true
		out = append(out, handOffRepoOption{
			Root:          item.top,
			Origin:        item.origin,
			Name:          name,
			Remote:        continueOnlineRemoteName(item.origin),
			DefaultBranch: item.defaultBranch,
			DirtyCount:    item.dirtyCount,
			Unpushed:      item.unpushed,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func handOffTitleFromTask(title, task string) string {
	title = strings.TrimSpace(title)
	if title != "" {
		if r := []rune(title); len(r) > 60 {
			return strings.TrimSpace(string(r[:60]))
		}
		return title
	}
	line := strings.TrimSpace(strings.Split(strings.TrimSpace(task), "\n")[0])
	if r := []rune(line); len(r) > 48 {
		line = strings.TrimSpace(string(r[:48]))
	}
	return firstNonEmptyTrimmed(line, "Online task")
}

type handOffStepTimings struct {
	destMS    int64
	reposMS   int64
	fetchMS   int64
	refreshMS int64
}

func (api *StreamingAPI) handOffContext(ctx context.Context, userID, macProject string) (crewroot.Roots, *continueOnlinePlan, []handOffRepoOption, error) {
	roots, plan, repos, _, err := api.handOffContextTimed(ctx, userID, macProject)
	return roots, plan, repos, err
}

func (api *StreamingAPI) handOffContextTimed(ctx context.Context, userID, macProject string) (crewroot.Roots, *continueOnlinePlan, []handOffRepoOption, handOffStepTimings, error) {
	var timings handOffStepTimings
	roots, err := continueOnMacProjectRoots(ctx, userID, macProject)
	if err != nil {
		return crewroot.Roots{}, nil, nil, timings, err
	}
	plan := &continueOnlinePlan{macProject: macProject, macRoot: roots.Virtual, files: roots.Files, macName: continueOnlineProjectName(ctx, roots.Virtual, roots)}
	tDest := time.Now()
	api.continueOnlineDestination(ctx, userID, plan)
	timings.destMS = time.Since(tDest).Milliseconds()
	tRepos := time.Now()
	repos := handOffDiscoverRepos(roots.Files)
	timings.reposMS = time.Since(tRepos).Milliseconds()
	if len(repos) == 0 && plan.Problem == "" {
		plan.Problem = "Hand off needs a repository on GitHub in this project. Clone or connect a repository here first."
	}
	for _, r := range repos {
		plan.Repos = append(plan.Repos, continueOnlineRepo{Root: r.Root, Origin: r.Origin, Name: r.Name, Remote: r.Remote, Changed: 1})
	}
	tFetch := time.Now()
	api.continueOnlineFetchCheck(ctx, userID, plan)
	timings.fetchMS = time.Since(tFetch).Milliseconds()
	for i := range repos {
		if i < len(plan.Repos) {
			repos[i].Fetch = plan.Repos[i].Fetch
		}
	}
	plan.Ready = plan.Problem == ""
	return roots, plan, repos, timings, nil
}

// handOffRecordsOnly loads saved hand-off records without running git discovery, WAN /tab, or
// GitHub fetch checks (#6900). Only when at least one record is still "working" does it resolve
// the team binding and refresh status from the remote server.
func (api *StreamingAPI) handOffRecordsOnly(ctx context.Context, userID, macProject string) ([]handOffRecord, int, int64, error) {
	roots, err := continueOnMacProjectRoots(ctx, userID, macProject)
	if err != nil {
		return nil, 0, 0, err
	}
	handOffStoreMu.Lock()
	all := loadHandOffRecords(roots.Private)
	handOffStoreMu.Unlock()
	working := 0
	for _, rec := range all {
		if rec.Status == "working" && rec.OnlineProject != "" && rec.ChatID != "" {
			working++
		}
	}
	if working == 0 {
		return all, 0, 0, nil
	}
	tRefresh := time.Now()
	if _, binding, conn, bindErr := api.desktopCrewChatBinding(ctx, macProject); bindErr == nil && binding != nil && conn.ID != "" {
		plan := &continueOnlinePlan{macProject: macProject, conn: conn, team: binding.PeerProjectID}
		all = api.refreshHandOffStatuses(ctx, userID, macProject, roots, plan, all)
	}
	return all, working, time.Since(tRefresh).Milliseconds(), nil
}

func (api *StreamingAPI) refreshHandOffStatuses(ctx context.Context, userID, macProject string, roots crewroot.Roots, plan *continueOnlinePlan, records []handOffRecord) []handOffRecord {
	if plan.team == "" || plan.conn.ID == "" {
		return records
	}
	changed := false
	for i := range records {
		rec := &records[i]
		if rec.Status != "working" || rec.OnlineProject == "" || rec.ChatID == "" {
			continue
		}
		var payload continueToMacPayload
		remotePath := "/api/crew-teams/" + url.PathEscape(plan.team) + "/continue-to-mac?project=" + url.QueryEscape(rec.OnlineProject) + "&chat_id=" + url.QueryEscape(rec.ChatID)
		if err := crewTeamRemoteJSON(ctx, userID, plan.conn, http.MethodGet, remotePath, nil, &payload); err != nil {
			continue
		}
		if payload.Note != "" && payload.Note != rec.LastSummary {
			rec.LastSummary = payload.Note
			rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			changed = true
		}
		if !payload.Running && (payload.MessageCount > 0 || payload.Stopped) {
			rec.Status = "done"
			rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			changed = true
		}
	}
	if changed {
		handOffStoreMu.Lock()
		saveHandOffRecords(roots.Private, records)
		handOffStoreMu.Unlock()
	}
	return records
}

func (api *StreamingAPI) startTaskHandOff(ctx context.Context, userID, macProject, sourceKey, task, title, repoName string, includeUnpushed bool) (*handOffRecord, error) {
	task = strings.TrimSpace(task)
	if task == "" {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused project=%s reason=empty_task", macProject)
		return nil, fmt.Errorf("describe the task to hand off")
	}
	roots, plan, repos, err := api.handOffContext(ctx, userID, macProject)
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused project=%s reason=project_not_found err=%q", macProject, err)
		return nil, err
	}
	if len(repos) == 0 {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused project=%s reason=no_repository", macProject)
		return nil, fmt.Errorf("hand off needs a repository on GitHub in this project; clone or connect one here first")
	}
	if plan.Problem != "" {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused project=%s reason=%q", macProject, plan.Problem)
		return nil, fmt.Errorf("%s", plan.Problem)
	}
	chosen := repos[0]
	if repoName = strings.TrimSpace(repoName); repoName != "" {
		matched := false
		for _, r := range repos {
			if strings.EqualFold(r.Name, repoName) {
				chosen, matched = r, true
				break
			}
		}
		if !matched {
			log.Printf("[CONTINUE_ONLINE] event=handoff_refused project=%s repo=%q reason=repo_not_found", macProject, repoName)
			return nil, fmt.Errorf("repository %q was not found in this project", repoName)
		}
	}
	if chosen.Fetch == "needs_key" {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused project=%s online_project=%s repo=%s reason=needs_github_key", macProject, plan.ProjectID, chosen.Name)
		return nil, fmt.Errorf("%s has no GITHUB_TOKEN in its vault, so its agent can't fetch %s (a private repository). Add GITHUB_TOKEN to %s's vault first.", plan.ProjectName, chosen.Name, plan.ProjectName)
	}
	if plan.NewProject && plan.ProjectID == "" {
		made, createErr := api.createOnlineProjectFromMac(ctx, userID, macProject, plan.conn, plan.ProjectName)
		var created struct {
			Project string `json:"project"`
			Name    string `json:"name"`
			Team    string `json:"team"`
		}
		_ = json.Unmarshal([]byte(made), &created)
		if createErr != nil || created.Project == "" || created.Team != "in its Users" {
			log.Printf("[CONTINUE_ONLINE] event=handoff_failed project=%s reason=create_project_failed err=%q", macProject, createErr)
			return nil, fmt.Errorf("the online project could not be made; try again")
		}
		plan.ProjectID, plan.ProjectName = created.Project, firstNonEmptyTrimmed(created.Name, plan.ProjectName)
	}
	agentTitle := handOffTitleFromTask(title, task)
	branch := chosen.DefaultBranch
	checkout := "code/" + chosen.Name
	if includeUnpushed && (chosen.DirtyCount > 0 || chosen.Unpushed > 0) {
		branch = "agentworks/handoff-" + continueOnlineSlug(agentTitle) + "-" + time.Now().Format("20060102-1504")
		snapshotRepo := continueOnlineRepo{Root: chosen.Root, Origin: chosen.Origin, Name: chosen.Name, Remote: chosen.Remote, Branch: branch, Checkout: checkout, Files: continueOnlineStatus(chosen.Root)}
		sha, snapErr := continueOnlineSnapshot(snapshotRepo)
		if snapErr == nil {
			_, snapErr = continueOnlineGitErr(chosen.Root, 2*time.Minute, "push", "origin", "+"+sha+":refs/heads/"+branch)
		}
		if snapErr != nil {
			log.Printf("[CONTINUE_ONLINE] event=handoff_failed project=%s repo=%s reason=push_failed err=%q", macProject, chosen.Name, snapErr)
			return nil, fmt.Errorf("could not push %s to %s: %v", branch, chosen.Remote, snapErr)
		}
	}
	https := continueOnlineHTTPS(chosen.Origin)
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "Task handed off from %q on the person's Mac:\n\n%s\n\n", plan.macName, task)
	if includeUnpushed && (chosen.DirtyCount > 0 || chosen.Unpushed > 0) {
		fmt.Fprintf(&prompt, "Repository: %s (branch %s, including unpushed changes from the Mac).\nIf %s is missing: git clone %s %s. Then: git -C %s fetch origin %s && git -C %s checkout %s\n", chosen.Name, branch, checkout, https, checkout, checkout, branch, checkout, branch)
	} else {
		workBranch := "agentworks/handoff-" + continueOnlineSlug(agentTitle) + "-" + time.Now().Format("20060102-1504")
		fmt.Fprintf(&prompt, "Repository: %s from %s on GitHub.\nIf %s is missing: git clone %s %s. Then: git -C %s fetch origin %s && git -C %s checkout -B %s origin/%s\n", chosen.Name, branch, checkout, https, checkout, checkout, branch, checkout, workBranch, branch)
		branch = workBranch
	}
	prompt.WriteString("For a private repository fetch with the GITHUB_TOKEN key (https://x-access-token:$SECRET_GITHUB_TOKEN@<host>/<path>), never printing it. Push your work to your branch when done and end with a concise summary (and PR link if you opened one).")

	metaBranches := []continueOnlineMetaRepo{{Name: chosen.Name, Remote: chosen.Remote, Branch: branch, Checkout: checkout}}
	var reply continueOnlineReply
	remoteCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := api.continueOnlineRemote(remoteCtx, userID, plan.conn, plan.team, map[string]any{
		"project_id":  plan.ProjectID,
		"name":        agentTitle,
		"source":      plan.macName,
		"source_key":  sourceKey,
		"mac_project": macProject,
		"branches":    metaBranches,
		"message":     prompt.String(),
	}, &reply); err != nil {
		log.Printf("[CONTINUE_ONLINE] event=handoff_failed project=%s online_project=%s reason=start_failed err=%q", macProject, plan.ProjectID, err)
		return nil, fmt.Errorf("the online agent could not be started: %s", laptopActionErrorText(err.Error()))
	}
	now := time.Now().UTC().Format(time.RFC3339)
	status := "working"
	if !reply.StillWorking && strings.TrimSpace(reply.Reply) != "" {
		status = "done"
	}
	rec := handOffRecord{
		ID:                uuid.NewString(),
		MacProject:        macProject,
		SourceKey:         sourceKey,
		Title:             agentTitle,
		Task:              task,
		RepoName:          chosen.Name,
		RepoRemote:        chosen.Remote,
		Branch:            branch,
		IncludeUnpushed:   includeUnpushed,
		OnlineProject:     plan.ProjectID,
		OnlineProjectName: plan.ProjectName,
		OnlineConnection:  plan.conn.ID,
		ChatID:            reply.ChatID,
		AgentName:         firstNonEmptyTrimmed(reply.Name, agentTitle),
		Status:            status,
		LastSummary:       strings.TrimSpace(reply.Reply),
		StartedAt:         now,
		UpdatedAt:         now,
	}
	handOffStoreMu.Lock()
	records := append(loadHandOffRecords(roots.Private), rec)
	saveHandOffRecords(roots.Private, records)
	handOffStoreMu.Unlock()
	log.Printf("[CONTINUE_ONLINE] event=handoff_started project=%s online_project=%s chat=%s repo=%s branch=%s include_unpushed=%t status=%s", macProject, plan.ProjectID, reply.ChatID, chosen.Name, branch, includeUnpushed, status)
	return &rec, nil
}

// handleCrewTeamHandOffs is GET/POST /crew-teams/{project}/hand-offs on the Mac.
func (api *StreamingAPI) handleCrewTeamHandOffs(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !IsLocalMode() || claims == nil || ownerOfCrewProjectID(project) != claims.UserID {
		externalJSON(w, handOffPreview{Repos: []handOffRepoOption{}, Items: []handOffRecord{}})
		return
	}
	if r.Method == http.MethodGet {
		started := time.Now()
		chatKey := strings.TrimSpace(r.URL.Query().Get("key"))
		itemsOnlyRaw := strings.TrimSpace(r.URL.Query().Get("items_only"))
		itemsOnly := itemsOnlyRaw == "1" || strings.EqualFold(itemsOnlyRaw, "true")
		if itemsOnly {
			all, working, refreshMS, err := api.handOffRecordsOnly(r.Context(), claims.UserID, project)
			if err != nil {
				externalError(w, 409, "hand_off_unavailable", err.Error())
				return
			}
			items := []handOffRecord{}
			for _, rec := range all {
				if chatKey == "" || rec.SourceKey == chatKey || rec.SourceKey == "" {
					items = append(items, rec)
				}
			}
			totalMS := time.Since(started).Milliseconds()
			if totalMS >= 200 {
				log.Printf("[HAND_OFFS] event=get project=%s mode=items_only items=%d working=%d repos=0 total_ms=%d dest_ms=0 repos_ms=0 fetch_ms=0 refresh_ms=%d",
					project, len(items), working, totalMS, refreshMS)
			} else {
				logOnChange("hand_offs_get:"+project+":items_only", "[HAND_OFFS] event=get project=%s mode=items_only items=%d working=%d repos=0 total_ms=%d dest_ms=0 repos_ms=0 fetch_ms=0 refresh_ms=%d",
					project, len(items), working, totalMS, refreshMS)
			}
			externalJSON(w, handOffPreview{
				Repos: []handOffRepoOption{},
				Items: items,
			})
			return
		}
		roots, plan, repos, timings, err := api.handOffContextTimed(r.Context(), claims.UserID, project)
		if err != nil {
			externalError(w, 409, "hand_off_unavailable", err.Error())
			return
		}
		handOffStoreMu.Lock()
		all := loadHandOffRecords(roots.Private)
		handOffStoreMu.Unlock()
		working := 0
		for _, rec := range all {
			if rec.Status == "working" && rec.OnlineProject != "" && rec.ChatID != "" {
				working++
			}
		}
		tRefresh := time.Now()
		all = api.refreshHandOffStatuses(r.Context(), claims.UserID, project, roots, plan, all)
		timings.refreshMS = time.Since(tRefresh).Milliseconds()
		items := []handOffRecord{}
		for _, rec := range all {
			if chatKey == "" || rec.SourceKey == chatKey || rec.SourceKey == "" {
				items = append(items, rec)
			}
		}
		totalMS := time.Since(started).Milliseconds()
		if totalMS >= 200 {
			log.Printf("[HAND_OFFS] event=get project=%s mode=full items=%d working=%d repos=%d total_ms=%d dest_ms=%d repos_ms=%d fetch_ms=%d refresh_ms=%d",
				project, len(items), working, len(repos), totalMS, timings.destMS, timings.reposMS, timings.fetchMS, timings.refreshMS)
		} else {
			logOnChange("hand_offs_get:"+project+":full", "[HAND_OFFS] event=get project=%s mode=full items=%d working=%d repos=%d total_ms=%d dest_ms=%d repos_ms=%d fetch_ms=%d refresh_ms=%d",
				project, len(items), working, len(repos), totalMS, timings.destMS, timings.reposMS, timings.fetchMS, timings.refreshMS)
		}
		externalJSON(w, handOffPreview{
			Ready:             plan.Ready,
			Problem:           plan.Problem,
			Server:            plan.Server,
			OnlineProject:     plan.ProjectID,
			OnlineProjectName: plan.ProjectName,
			NewProject:        plan.NewProject,
			CanAddKey:         plan.CanAddKey,
			OwnerName:         plan.OwnerName,
			Repos:             repos,
			Items:             items,
		})
		return
	}
	var in struct {
		Action          string `json:"action"`
		Key             string `json:"key"`
		ID              string `json:"id"`
		Task            string `json:"task"`
		Title           string `json:"title"`
		Repo            string `json:"repo"`
		IncludeUnpushed bool   `json:"include_unpushed"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in) != nil {
		log.Printf("[CONTINUE_ONLINE] event=handoff_refused project=%s reason=invalid_arguments", project)
		externalError(w, 400, "invalid_arguments", "Send the task to hand off.")
		return
	}
	if in.Action == "dismiss" {
		roots, err := continueOnMacProjectRoots(r.Context(), claims.UserID, project)
		if err != nil {
			externalError(w, 404, "not_found", err.Error())
			return
		}
		handOffStoreMu.Lock()
		all := loadHandOffRecords(roots.Private)
		kept := make([]handOffRecord, 0, len(all))
		for _, rec := range all {
			if rec.ID != in.ID {
				kept = append(kept, rec)
			}
		}
		saveHandOffRecords(roots.Private, kept)
		handOffStoreMu.Unlock()
		log.Printf("[CONTINUE_ONLINE] event=handoff_dismissed project=%s id=%s", project, in.ID)
		externalJSON(w, map[string]any{"ok": true})
		return
	}
	rec, err := api.startTaskHandOff(r.Context(), claims.UserID, project, strings.TrimSpace(in.Key), in.Task, in.Title, in.Repo, in.IncludeUnpushed)
	if err != nil {
		externalError(w, 409, "hand_off_failed", err.Error())
		return
	}
	externalJSON(w, rec)
}

// handOffToolDefinition adds hand_off to the external MCP tool catalog (so Claude Code, Codex and other agents
// connected to the Mac app can hand off tasks and check status, #6721 v4).
func handOffToolDefinition(add func(name, description string, write, scoped bool, props map[string]any, required ...string)) {
	props := map[string]any{
		"action":           map[string]any{"type": "string", "enum": []any{"start", "status"}, "description": "start (default) starts a new online agent from the repository on GitHub plus one task; status checks your recent hand-offs."},
		"task":             map[string]any{"type": "string", "description": "For action=start: the task for the online agent (its first message)."},
		"title":            map[string]any{"type": "string", "description": "Optional short name for the new online agent."},
		"repo":             map[string]any{"type": "string", "description": "Optional repository name when the project has more than one."},
		"include_unpushed": map[string]any{"type": "boolean", "description": "Default false: start from the repository on GitHub. Set true to also push unpushed/uncommitted changes on a new branch."},
		"crew_id":          map[string]any{"type": "string", "description": "Optional Mac project ID; omitted uses this project."},
		"handoff_id":       map[string]any{"type": "string", "description": "Optional hand-off ID for action=status."},
	}
	add(handOffToolName, "Hand off a fresh task to a new online agent in your Team's online project (from the repository on GitHub plus one task; starts Only me; unpushed changes stay on this Mac unless include_unpushed=true). Use action=status to check how a hand-off is going.", true, false, props)
}

func (api *StreamingAPI) resolveMacProjectForHandOff(ctx context.Context, userID, crewID string) (string, error) {
	if id := strings.TrimSpace(crewID); id != "" {
		if ownerOfCrewProjectID(id) != userID {
			return "", fmt.Errorf("hand off works from your own project on your Mac")
		}
		return id, nil
	}
	doc, err := defaultProductConversationRegistryStore().loadDocument(ctx, productConversationRegistryPath(userID))
	if err != nil {
		return "", err
	}
	projects := map[string]bool{}
	for _, rec := range doc.Entries {
		pid := crewResourceProjectID(rec.ConversationKey)
		if pid != "" && ownerOfCrewProjectID(pid) == userID {
			projects[pid] = true
		}
	}
	if len(projects) == 1 {
		for pid := range projects {
			return pid, nil
		}
	}
	if len(projects) == 0 {
		return "", fmt.Errorf("no Mac project found; pass crew_id")
	}
	return "", fmt.Errorf("pass crew_id to choose which Mac project to hand off from")
}

// externalHandOffCall handles MCP calls to hand_off from Claude Code, Codex, or other external agents.
func (api *StreamingAPI) externalHandOffCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if !IsLocalMode() || claims == nil {
		log.Printf("[CONTINUE_ONLINE] event=handoff_mcp_refused reason=not_local")
		externalError(w, 403, "hand_off_unavailable", "hand_off runs from your Mac app.")
		return
	}
	project, err := api.resolveMacProjectForHandOff(r.Context(), claims.UserID, externalArg(args, "crew_id"))
	if err != nil {
		log.Printf("[CONTINUE_ONLINE] event=handoff_mcp_refused reason=%q", err)
		externalError(w, 400, "invalid_arguments", err.Error())
		return
	}
	result, err := api.runHandOffTool(r.Context(), claims.UserID, project, project, args)
	if err != nil {
		externalError(w, 409, "hand_off_failed", err.Error())
		return
	}
	externalJSON(w, result)
}

func (api *StreamingAPI) runHandOffTool(ctx context.Context, userID, macProject, sourceKey string, args map[string]any) (map[string]any, error) {
	action := strings.TrimSpace(stringToolArg(args, "action"))
	if action == "" {
		action = "start"
	}
	switch action {
	case "status":
		all, _, _, err := api.handOffRecordsOnly(ctx, userID, macProject)
		if err != nil {
			return nil, err
		}
		wantID := strings.TrimSpace(stringToolArg(args, "handoff_id"))
		matched := []handOffRecord{}
		for _, rec := range all {
			if wantID != "" && rec.ID != wantID {
				continue
			}
			matched = append(matched, rec)
		}
		return map[string]any{"hand_offs": matched, "count": len(matched)}, nil
	case "start":
		includeUnpushed, _ := args["include_unpushed"].(bool)
		rec, err := api.startTaskHandOff(ctx, userID, macProject, sourceKey, stringToolArg(args, "task"), stringToolArg(args, "title"), stringToolArg(args, "repo"), includeUnpushed)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"handoff_id":       rec.ID,
			"title":            rec.Title,
			"online_project":   rec.OnlineProjectName,
			"chat_id":          rec.ChatID,
			"repo":             rec.RepoName,
			"branch":           rec.Branch,
			"include_unpushed": rec.IncludeUnpushed,
			"status":           rec.Status,
			"summary":          rec.LastSummary,
			"visibility":       "Only me (share it later)",
		}, nil
	default:
		return nil, fmt.Errorf("action must be start or status")
	}
}

// registerHandOffTool registers hand_off in a Mac project's own chat so typing "hand this off online: ..." uses the
// exact same backend and card as the + menu and Claude Code / Codex.
func (api *StreamingAPI) registerHandOffTool(registrar definitionToolRegistrar, gate *productToolGate, userID, sessionID, workspacePath string) error {
	if !IsLocalMode() || strings.TrimSpace(userID) == "" {
		return nil
	}
	roots, found, err := crewStorageRoots(workspacePath)
	if err != nil || !found || roots.Owner != userID {
		return nil
	}
	params := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action":           map[string]interface{}{"type": "string", "enum": []string{"start", "status"}, "description": "start (default) hands off a fresh task to a new online agent; status checks how recent hand-offs are going."},
			"task":             map[string]interface{}{"type": "string", "description": "For action=start: the task for the online agent."},
			"title":            map[string]interface{}{"type": "string", "description": "Optional short name for the new online agent."},
			"repo":             map[string]interface{}{"type": "string", "description": "Optional repository name when this project has more than one."},
			"include_unpushed": map[string]interface{}{"type": "boolean", "description": "Default false: start from GitHub. Set true only when the person asks to send unpushed changes."},
			"handoff_id":       map[string]interface{}{"type": "string", "description": "Optional hand-off ID for action=status."},
		},
	}
	execute := func(ctx context.Context, args map[string]interface{}) (string, error) {
		sourceKey := sessionID
		if sourceKey == "" {
			sourceKey = roots.ID
		}
		res, runErr := api.runHandOffTool(ctx, userID, roots.ID, sourceKey, args)
		if runErr != nil {
			return "", runErr
		}
		raw, _ := json.Marshal(res)
		return string(raw), nil
	}
	description := "Hand off a fresh task to a new online agent in this Team's online project, starting from the repository on GitHub plus one task (this chat is not moved). Starts Only me; unpushed changes stay here unless include_unpushed=true. Use action=status to check how a hand-off is going."
	gate.Declare(handOffToolName)
	return registrar.RegisterCustomTool(handOffToolName, description, params, execute, "code_chat_tools")
}
