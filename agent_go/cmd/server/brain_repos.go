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
	"sort"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/brainrepo"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/mcpagent/executor"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

const toolBrainSearch = "brain_search"

var brainRepoInstance struct {
	sync.Mutex
	baseDir string
	manager *brainrepo.Manager
	checker *brainrepo.AccessChecker
}

func brainReposBaseDir() (string, error) {
	if override := strings.TrimSpace(os.Getenv("AGENTWORKS_BRAIN_REPOS_DIR")); override != "" {
		return filepath.Clean(override), nil
	}
	if IsLocalMode() {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".agentworks", "brain-repos"), nil
	}
	state, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "brain-repos"), nil
}

func brainRepoManager() (*brainrepo.Manager, error) {
	dir, err := brainReposBaseDir()
	if err != nil {
		return nil, err
	}
	brainRepoInstance.Lock()
	defer brainRepoInstance.Unlock()
	if brainRepoInstance.manager == nil || brainRepoInstance.baseDir != dir {
		brainRepoInstance.baseDir = dir
		brainRepoInstance.manager = brainrepo.NewManager(dir, brainrepo.AutoEmbedderFromEnv())
	}
	return brainRepoInstance.manager, nil
}

func brainRepoAccessChecker() *brainrepo.AccessChecker {
	brainRepoInstance.Lock()
	defer brainRepoInstance.Unlock()
	if brainRepoInstance.checker == nil {
		brainRepoInstance.checker = brainrepo.NewAccessChecker(githubAPIURL, 0)
	}
	return brainRepoInstance.checker
}

// projectBrainRepos reads and normalizes the sorted list of attached GitHub Knowledge Base repos for a project.
func projectBrainRepos(ctx context.Context, workspace string) []string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return nil
	}
	raw, found, err := readProjectRuntimeManifest(ctx, crewProfileID, workspace)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return nil
	}
	var manifest struct {
		Capabilities struct {
			BrainRepos []string `json:"brain_repos"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return nil
	}
	return normalizeBrainRepoList(manifest.Capabilities.BrainRepos)
}

func normalizeBrainRepoList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		slug, err := brainrepo.NormalizeRepoSlug(item)
		if err != nil {
			continue
		}
		key := strings.ToLower(slug)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, slug)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i]) < strings.ToLower(out[j])
	})
	return out
}

func setProjectBrainRepos(ctx context.Context, owner, workspace string, repos []string) ([]string, error) {
	if !crewProjectOwnedByCallerStrict(owner, workspace) {
		return nil, errors.New("Only this project's owner can manage its Knowledge Base repositories.")
	}
	cleaned := normalizeBrainRepoList(repos)
	if err := mutateProjectRuntimeManifest(ctx, crewProfileID, workspace, func(_ map[string]any, caps map[string]any) (bool, error) {
		if len(cleaned) == 0 {
			delete(caps, "brain_repos")
		} else {
			caps["brain_repos"] = cleaned
		}
		return true, nil
	}); err != nil {
		return nil, err
	}
	publishCrewPanelForPerson(owner)
	return cleaned, nil
}

// callerGitHubTokenForBrain resolves ONLY the calling person's own GitHub token (never borrowing another user's).
// On local single-user Mac mode, returns ("", true) so local gh/SSH credentials apply automatically.
func callerGitHubTokenForBrain(ctx context.Context, person, workspace string) (token string, localBypass bool) {
	if localGitHubCLIAllowed(person) {
		return "", true
	}
	if strings.TrimSpace(person) == "" {
		return "", false
	}
	// Prefer the project's selected GitHub connection if it belongs to this caller.
	if rec, err := projectGitHubConnection(ctx, person, workspace); err == nil && rec != nil {
		if val := strings.TrimSpace(githubTokenValue(rec)); val != "" {
			return val, false
		}
	}
	for _, rec := range gitHubConnections(person) {
		r := rec
		if val := strings.TrimSpace(githubTokenValue(&r)); val != "" {
			return val, false
		}
	}
	return "", false
}

type brainRepoSkipped struct {
	Repo   string `json:"repo"`
	Reason string `json:"reason"`
}

func authorizeBrainReposForCaller(ctx context.Context, person, workspace string, repos []string) (allowed []string, skipped []brainRepoSkipped, token string) {
	tok, localBypass := callerGitHubTokenForBrain(ctx, person, workspace)
	if localBypass {
		return repos, nil, ""
	}
	checker := brainRepoAccessChecker()
	for _, slug := range repos {
		res := checker.Check(ctx, person, tok, slug)
		if res.Pull {
			allowed = append(allowed, slug)
		} else {
			skipped = append(skipped, brainRepoSkipped{Repo: slug, Reason: res.Reason})
		}
	}
	return allowed, skipped, tok
}

// createBrainRepoTools registers the lightweight brain_search tool when a project has GitHub Knowledge Base repos.
func createBrainRepoTools(userID, workspace string) ([]llmtypes.Tool, map[string]interface{}, map[string]string) {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return nil, nil, nil
	}
	repos := projectBrainRepos(context.Background(), workspace)
	if len(repos) == 0 {
		return nil, nil, nil
	}

	params := &llmtypes.Parameters{
		Type: "object",
		Properties: map[string]interface{}{
			"query": map[string]interface{}{
				"type":        "string",
				"description": "Search query (keywords or natural-language question).",
			},
			"repo": map[string]interface{}{
				"type":        "string",
				"description": "Optional owner/repo filter to restrict search to one attached Knowledge Base repo.",
			},
			"limit": map[string]interface{}{
				"type":        "integer",
				"description": "Maximum number of ranked results to return (default 10, max 30).",
			},
		},
		Required: []string{"query"},
	}

	tool := llmtypes.Tool{
		Type: "function",
		Function: &llmtypes.FunctionDefinition{
			Name:        toolBrainSearch,
			Description: "Search attached GitHub Knowledge Base repositories using hybrid full-text (FTS5) and semantic embedding search. Returns ranked file paths (including local mirror paths you can read directly or search with rg) and snippets.",
			Parameters:  params,
		},
	}

	execFn := func(ctx context.Context, args map[string]interface{}) (string, error) {
		caller := userID
		if claims := GetUserFromContext(ctx); claims != nil && strings.TrimSpace(claims.UserID) != "" {
			caller = claims.UserID
		}
		query, _ := args["query"].(string)
		repoFilter, _ := args["repo"].(string)
		limit := 10
		if rawLimit, ok := args["limit"].(float64); ok && rawLimit > 0 {
			limit = int(rawLimit)
		} else if rawLimit, ok := args["limit"].(int); ok && rawLimit > 0 {
			limit = rawLimit
		}

		currentRepos := projectBrainRepos(ctx, workspace)
		if len(currentRepos) == 0 {
			return `{"hits":[],"message":"No GitHub Knowledge Base repositories are attached to this project."}`, nil
		}
		targetRepos := currentRepos
		if strings.TrimSpace(repoFilter) != "" {
			norm, err := brainrepo.NormalizeRepoSlug(repoFilter)
			if err != nil {
				return "", err
			}
			found := false
			for _, r := range currentRepos {
				if strings.EqualFold(r, norm) {
					targetRepos = []string{r}
					found = true
					break
				}
			}
			if !found {
				return "", fmt.Errorf("repository %q is not attached to this project", norm)
			}
		}

		allowed, skipped, tok := authorizeBrainReposForCaller(ctx, caller, workspace, targetRepos)
		if len(allowed) == 0 {
			payload := map[string]any{
				"hits":          []brainrepo.SearchHit{},
				"skipped_repos": skipped,
				"message":       "Connect GitHub or ensure your GitHub account has read access to the attached Knowledge Base repositories.",
			}
			b, _ := json.Marshal(payload)
			return string(b), nil
		}

		mgr, err := brainRepoManager()
		if err != nil {
			return "", err
		}
		hits, err := mgr.Search(ctx, allowed, tok, query, limit)
		if err != nil {
			return "", err
		}
		payload := map[string]any{
			"hits": hits,
		}
		if len(skipped) > 0 {
			payload["skipped_repos"] = skipped
		}
		b, _ := json.Marshal(payload)
		return string(b), nil
	}

	return []llmtypes.Tool{tool},
		map[string]interface{}{toolBrainSearch: execFn},
		map[string]string{toolBrainSearch: "knowledgebase"}
}

// connectedBrainReposPromptLine builds a deterministic, prompt-cache-safe Knowledge Base summary for ## Connected here.
// Pure local read: no timestamps, counts, or network calls.
func connectedBrainReposPromptLine(ctx context.Context, workspacePath string) string {
	repos := projectBrainRepos(ctx, workspacePath)
	if len(repos) == 0 {
		return ""
	}
	mgr, err := brainRepoManager()
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("- **Knowledge Bases** (GitHub-backed local mirrors — read files or run `rg` directly on the local path, use `brain_search` for ranked/semantic search, and push edits via `git`/PRs):")
	for _, slug := range repos {
		st, err := mgr.Status(slug)
		if err != nil {
			continue
		}
		b.WriteString("\n  - `")
		b.WriteString(st.Repo)
		b.WriteString("` (`")
		b.WriteString(st.LocalPath)
		b.WriteString("`)")
		if st.ReadmeSummary != "" {
			b.WriteString(": ")
			b.WriteString(st.ReadmeSummary)
		}
	}
	return b.String()
}

type brainRepoUIItem struct {
	Repo          string                 `json:"repo"`
	LocalPath     string                 `json:"local_path"`
	ReadmeSummary string                 `json:"readme_summary,omitempty"`
	HeadSHA       string                 `json:"head_sha,omitempty"`
	LastSyncedAt  string                 `json:"last_synced_at,omitempty"`
	Synced        bool                   `json:"synced"`
	GitHubURL     string                 `json:"github_url"`
	Access        brainrepo.AccessResult `json:"access"`
}

func (api *StreamingAPI) handleBrainRepos(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Sign in required.")
		return
	}
	person := claims.UserID

	switch r.Method {
	case http.MethodGet:
		workspace := strings.TrimSpace(r.URL.Query().Get("workspace_path"))
		if workspace == "" {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "workspace_path is required.")
			return
		}
		mgr, err := brainRepoManager()
		if err != nil {
			externalError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
			return
		}
		repos := projectBrainRepos(r.Context(), workspace)
		tok, localBypass := callerGitHubTokenForBrain(r.Context(), person, workspace)
		checker := brainRepoAccessChecker()

		items := make([]brainRepoUIItem, 0, len(repos))
		for _, slug := range repos {
			st, err := mgr.Status(slug)
			if err != nil {
				continue
			}
			var acc brainrepo.AccessResult
			if localBypass {
				acc = brainrepo.AccessResult{Repo: slug, Pull: true, Push: true}
			} else {
				acc = checker.Check(r.Context(), person, tok, slug)
			}
			items = append(items, brainRepoUIItem{
				Repo:          st.Repo,
				LocalPath:     st.LocalPath,
				ReadmeSummary: st.ReadmeSummary,
				HeadSHA:       st.HeadSHA,
				LastSyncedAt:  st.LastSyncedAt,
				Synced:        st.Synced,
				GitHubURL:     "https://github.com/" + st.Repo,
				Access:        acc,
			})
		}
		knowledgebaseWriteJSON(w, map[string]any{
			"repos":            items,
			"can_manage":       crewProjectOwnedByCallerStrict(person, workspace),
			"github_connected": localBypass || tok != "",
		})

	case http.MethodPost:
		var req struct {
			WorkspacePath string `json:"workspace_path"`
			Action        string `json:"action"` // add | remove | sync
			Repo          string `json:"repo"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid request body.")
			return
		}
		workspace := strings.TrimSpace(req.WorkspacePath)
		if workspace == "" {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "workspace_path is required.")
			return
		}
		slug, err := brainrepo.NormalizeRepoSlug(req.Repo)
		if err != nil {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
			return
		}
		mgr, err := brainRepoManager()
		if err != nil {
			externalError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
			return
		}
		tok, localBypass := callerGitHubTokenForBrain(r.Context(), person, workspace)

		switch strings.TrimSpace(req.Action) {
		case "add":
			if !crewProjectOwnedByCallerStrict(person, workspace) {
				externalError(w, http.StatusForbidden, "FORBIDDEN", "Only this project's owner can add Knowledge Base repositories.")
				return
			}
			if !localBypass {
				acc := brainRepoAccessChecker().Check(r.Context(), person, tok, slug)
				if !acc.Pull {
					externalError(w, http.StatusForbidden, "FORBIDDEN", fmt.Sprintf("Your GitHub account cannot access %s (%s).", slug, acc.Reason))
					return
				}
			}
			current := projectBrainRepos(r.Context(), workspace)
			updated, err := setProjectBrainRepos(r.Context(), person, workspace, append(current, slug))
			if err != nil {
				externalError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
				return
			}
			st, syncErr := mgr.Sync(r.Context(), slug, tok, true)
			if syncErr != nil {
				log.Printf("[BRAIN_REPO] event=add_initial_sync_failed repo=%s person=%s reason=%v", slug, person, syncErr)
			}
			knowledgebaseWriteJSON(w, map[string]any{
				"repos":  updated,
				"status": st,
				"synced": syncErr == nil,
			})

		case "remove":
			if !crewProjectOwnedByCallerStrict(person, workspace) {
				externalError(w, http.StatusForbidden, "FORBIDDEN", "Only this project's owner can remove Knowledge Base repositories.")
				return
			}
			current := projectBrainRepos(r.Context(), workspace)
			next := make([]string, 0, len(current))
			for _, item := range current {
				if !strings.EqualFold(item, slug) {
					next = append(next, item)
				}
			}
			updated, err := setProjectBrainRepos(r.Context(), person, workspace, next)
			if err != nil {
				externalError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
				return
			}
			knowledgebaseWriteJSON(w, map[string]any{"repos": updated})

		case "sync":
			if !localBypass {
				acc := brainRepoAccessChecker().Check(r.Context(), person, tok, slug)
				if !acc.Pull {
					externalError(w, http.StatusForbidden, "FORBIDDEN", fmt.Sprintf("Your GitHub account cannot access %s (%s).", slug, acc.Reason))
					return
				}
			}
			st, err := mgr.Sync(r.Context(), slug, tok, true)
			if err != nil {
				externalError(w, http.StatusBadGateway, "SYNC_FAILED", err.Error())
				return
			}
			knowledgebaseWriteJSON(w, map[string]any{"status": st})

		default:
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "action must be add, remove, or sync.")
		}

	default:
		externalError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Use GET or POST.")
	}
}

func (api *StreamingAPI) handleBrainReposSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		externalError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Use POST.")
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Sign in required.")
		return
	}
	var req struct {
		WorkspacePath string `json:"workspace_path"`
		Query         string `json:"query"`
		Repo          string `json:"repo"`
		Limit         int    `json:"limit"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid request body.")
		return
	}
	repos := projectBrainRepos(r.Context(), req.WorkspacePath)
	if strings.TrimSpace(req.Repo) != "" {
		norm, err := brainrepo.NormalizeRepoSlug(req.Repo)
		if err != nil {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
			return
		}
		repos = []string{norm}
	}
	allowed, skipped, tok := authorizeBrainReposForCaller(r.Context(), claims.UserID, req.WorkspacePath, repos)
	if len(allowed) == 0 {
		knowledgebaseWriteJSON(w, map[string]any{"hits": []brainrepo.SearchHit{}, "skipped_repos": skipped})
		return
	}
	mgr, err := brainRepoManager()
	if err != nil {
		externalError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	hits, err := mgr.Search(r.Context(), allowed, tok, req.Query, req.Limit)
	if err != nil {
		externalError(w, http.StatusBadRequest, "SEARCH_FAILED", err.Error())
		return
	}
	knowledgebaseWriteJSON(w, map[string]any{"hits": hits, "skipped_repos": skipped})
}

func brainReposConfigKey(workspace string) string {
	return strings.Join(projectBrainRepos(context.Background(), workspace), ",")
}

func knowledgebaseWriteJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

// bindWorkflowStepIdentity gives a workflow's knowledgebase tools the identity of the authenticated request
// that set the session up, for calls arriving through that session's token-authenticated bridge.
func bindWorkflowStepIdentity(requestCtx context.Context, rootSession string, executors map[string]interface{}, categories map[string]string) {
	claims := GetUserFromContext(requestCtx)
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || strings.TrimSpace(rootSession) == "" {
		return
	}
	bound := *claims
	for name, category := range categories {
		if category != "knowledgebase" {
			continue
		}
		run, ok := executors[name].(func(context.Context, map[string]interface{}) (string, error))
		if !ok {
			continue
		}
		executors[name] = func(ctx context.Context, args map[string]interface{}) (string, error) {
			if GetUserFromContext(ctx) == nil {
				caller := executor.SessionIDFromContext(ctx)
				if caller == "" {
					caller, _ = ctx.Value(common.ChatSessionIDKey).(string)
				}
				if caller != "" && (caller == rootSession || mcpclient.GetSessionRegistry().HTTPSessionForMCPSession(caller) == rootSession) {
					identity := bound
					ctx = context.WithValue(ctx, UserContextKey, &identity)
				}
			}
			return run(ctx, args)
		}
	}
}
