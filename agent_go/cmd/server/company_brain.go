package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/brainrepo"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// Organization › Brain (GitHub-backed Knowledge Base repositories, #8870, part of #8859):
// Stores organization-wide GitHub repository references (owner/repo) plus optional Team relevance
// scoping ("everyone" or "teams"). GitHub itself enforces read/write permissions per caller via
// callerGitHubTokenForBrain + brainRepoAccessChecker — scoping here governs automatic inheritance
// into Team Brain and Project Brain, never security.

const (
	companyBrainReposFile  = "company-brain-repos.json"
	externalCompanyBrainTool = "company_brain"

	orgBrainAccessEveryone = "everyone"
	orgBrainAccessTeams    = "teams"
)

type orgBrainRepo struct {
	Repo         string   `json:"repo"`
	Description  string   `json:"description,omitempty"`
	Access       string   `json:"access"` // "everyone" | "teams"
	AllowedTeams []string `json:"allowed_teams,omitempty"`
	AddedBy      string   `json:"added_by,omitempty"`
	AddedAt      string   `json:"added_at,omitempty"`
	UpdatedBy    string   `json:"updated_by,omitempty"`
	UpdatedAt    string   `json:"updated_at,omitempty"`
}

type companyBrainReposState struct {
	Repos []orgBrainRepo `json:"repos"`
}

// companyBrainRepoUIItem matches the shared BrainRepoItem contract across Organization › Brain,
// Team panel › Team Brain, and Project › Brain (#8859, #8870).
type companyBrainRepoUIItem struct {
	Repo             string                 `json:"repo"`
	Description      string                 `json:"description,omitempty"`
	LocalPath        string                 `json:"local_path"`
	ReadmeSummary    string                 `json:"readme_summary,omitempty"`
	HeadSHA             string                 `json:"head_sha,omitempty"`
	LastSyncedAt        string                 `json:"last_synced_at,omitempty"`
	Synced              bool                   `json:"synced"`
	FTSDocCount         int                    `json:"fts_doc_count,omitempty"`
	EmbeddingChunkCount int                    `json:"embedding_chunk_count,omitempty"`
	EmbeddingModel      string                 `json:"embedding_model,omitempty"`
	EmbeddingConfigured bool                   `json:"embedding_configured"`
	GitHubURL           string                 `json:"github_url"`
	Source           string                 `json:"source"`
	Sources          []string               `json:"sources"`
	Audience         string                 `json:"audience"`
	AllowedTeams     []string               `json:"allowed_teams,omitempty"`
	AllowedTeamNames []string               `json:"allowed_team_names,omitempty"`
	AddedBy          string                 `json:"added_by,omitempty"`
	AddedAt          string                 `json:"added_at,omitempty"`
	ForMe            bool                   `json:"for_me,omitempty"`
	Access           brainrepo.AccessResult `json:"access"`
}

type companyBrainReposResponse struct {
	Admin           bool                           `json:"admin"`
	GitHubConnected bool                           `json:"github_connected"`
	Repos           []companyBrainRepoUIItem       `json:"repos"`
	AvailableTeams  []apicontract.CompanyKeyTarget `json:"available_teams,omitempty"`
}

type companyBrainRepoUpsertRequest struct {
	Repo         string   `json:"repo"`
	Description  string   `json:"description,omitempty"`
	Access       string   `json:"access,omitempty"`
	AllowedTeams []string `json:"allowed_teams,omitempty"`
}

var companyBrainStore struct {
	mu    sync.RWMutex
	path  string
	state companyBrainReposState
}

var companyBrainRemoteCache struct {
	mu          sync.Mutex
	lastRefresh time.Time
	refreshing  bool
}

const companyBrainRemoteSyncCooldown = 5 * time.Minute

func companyBrainReposPath() string {
	state, err := workflowCLIStateRoot()
	if err != nil || strings.TrimSpace(state) == "" {
		return ""
	}
	return filepath.Join(state, companyBrainReposFile)
}

func cloneOrgBrainRepo(in orgBrainRepo) orgBrainRepo {
	in.AllowedTeams = append([]string(nil), in.AllowedTeams...)
	return in
}

func cloneCompanyBrainReposState(in companyBrainReposState) companyBrainReposState {
	out := companyBrainReposState{Repos: make([]orgBrainRepo, len(in.Repos))}
	for i, r := range in.Repos {
		out.Repos[i] = cloneOrgBrainRepo(r)
	}
	return out
}

func loadCompanyBrainReposStateLocked(path string) companyBrainReposState {
	if path == "" {
		return companyBrainReposState{Repos: []orgBrainRepo{}}
	}
	if companyBrainStore.path == path && companyBrainStore.state.Repos != nil {
		return companyBrainStore.state
	}
	empty := companyBrainReposState{Repos: []orgBrainRepo{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		companyBrainStore.path = path
		companyBrainStore.state = empty
		return empty
	}
	var loaded companyBrainReposState
	if json.Unmarshal(raw, &loaded) != nil {
		companyBrainStore.path = path
		companyBrainStore.state = empty
		return empty
	}
	if loaded.Repos == nil {
		loaded.Repos = []orgBrainRepo{}
	}
	companyBrainStore.path = path
	companyBrainStore.state = loaded
	return loaded
}

func readCompanyBrainReposState() companyBrainReposState {
	path := companyBrainReposPath()
	companyBrainStore.mu.RLock()
	if path != "" && companyBrainStore.path == path && companyBrainStore.state.Repos != nil {
		out := cloneCompanyBrainReposState(companyBrainStore.state)
		companyBrainStore.mu.RUnlock()
		return out
	}
	companyBrainStore.mu.RUnlock()

	companyBrainStore.mu.Lock()
	defer companyBrainStore.mu.Unlock()
	return cloneCompanyBrainReposState(loadCompanyBrainReposStateLocked(path))
}

func mutateCompanyBrainReposState(fn func(st *companyBrainReposState) error) error {
	path := companyBrainReposPath()
	if path == "" {
		return errors.New("state root is not configured")
	}
	companyBrainStore.mu.Lock()
	defer companyBrainStore.mu.Unlock()
	next := cloneCompanyBrainReposState(loadCompanyBrainReposStateLocked(path))
	if err := fn(&next); err != nil {
		return err
	}
	sort.Slice(next.Repos, func(i, j int) bool {
		return strings.ToLower(next.Repos[i].Repo) < strings.ToLower(next.Repos[j].Repo)
	})
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(path, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	companyBrainStore.path = path
	companyBrainStore.state = cloneCompanyBrainReposState(next)
	return nil
}

// companyBrainReposForPerson returns Organization Brain repos relevant to the given person / team IDs.
// Exported seam for effectiveBrainRepos() (#8859): always a pure local read (never blocks on HTTP)
// so prompt/session assembly stays instant and deterministic. On Mac local mode, reads the local
// cached copy of the connected organization server's repos and triggers a rate-limited background
// refresh when stale. GitHub access is checked separately per caller.
func companyBrainReposForPerson(person string, teamIDs []string) []orgBrainRepo {
	if IsLocalMode() {
		maybeRefreshCompanyBrainReposCacheAsync(person)
		return readCompanyBrainReposState().Repos
	}
	st := readCompanyBrainReposState()
	if len(st.Repos) == 0 {
		return nil
	}
	teamSet := make(map[string]bool, len(teamIDs))
	for _, tid := range teamIDs {
		if trimmed := strings.TrimSpace(tid); trimmed != "" {
			teamSet[trimmed] = true
		}
	}
	if len(teamSet) == 0 && strings.TrimSpace(person) != "" {
		teamSet = personCompanyTeamIDs(person)
	}
	out := make([]orgBrainRepo, 0, len(st.Repos))
	for _, item := range st.Repos {
		if item.Access != orgBrainAccessTeams {
			out = append(out, item)
			continue
		}
		for _, tid := range item.AllowedTeams {
			if teamSet[tid] {
				out = append(out, item)
				break
			}
		}
	}
	return out
}

func saveLocalCompanyBrainReposCache(items []companyBrainRepoUIItem) {
	repos := make([]orgBrainRepo, 0, len(items))
	for _, item := range items {
		// On Mac, cache only repos relevant to the signed-in person (ForMe=true, or legacy
		// server responses before ForMe was added where audience != "teams").
		if !item.ForMe && item.Audience == orgBrainAccessTeams {
			continue
		}
		access := orgBrainAccessEveryone
		if item.Audience == orgBrainAccessTeams {
			access = orgBrainAccessTeams
		}
		repos = append(repos, orgBrainRepo{
			Repo:         item.Repo,
			Description:  item.Description,
			Access:       access,
			AllowedTeams: append([]string(nil), item.AllowedTeams...),
			AddedBy:      item.AddedBy,
			AddedAt:      item.AddedAt,
		})
	}
	_ = mutateCompanyBrainReposState(func(st *companyBrainReposState) error {
		st.Repos = repos
		return nil
	})
	companyBrainRemoteCache.mu.Lock()
	companyBrainRemoteCache.lastRefresh = time.Now()
	companyBrainRemoteCache.mu.Unlock()
}

func maybeRefreshCompanyBrainReposCacheAsync(person string) {
	if !IsLocalMode() || strings.TrimSpace(person) == "" {
		return
	}
	companyBrainRemoteCache.mu.Lock()
	if companyBrainRemoteCache.refreshing || (!companyBrainRemoteCache.lastRefresh.IsZero() && time.Since(companyBrainRemoteCache.lastRefresh) < companyBrainRemoteSyncCooldown) {
		companyBrainRemoteCache.mu.Unlock()
		return
	}
	companyBrainRemoteCache.refreshing = true
	companyBrainRemoteCache.mu.Unlock()

	go func() {
		defer func() {
			companyBrainRemoteCache.mu.Lock()
			companyBrainRemoteCache.refreshing = false
			companyBrainRemoteCache.lastRefresh = time.Now()
			companyBrainRemoteCache.mu.Unlock()
		}()
		conn, ok := companyKeysRemoteServerFor(person, "")
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		status, data, err := companyKeysRemoteDo(ctx, person, conn, http.MethodGet, "/api/company-brain-repos", nil)
		if err != nil || status != http.StatusOK {
			return
		}
		var view companyBrainReposResponse
		if json.Unmarshal(data, &view) == nil {
			saveLocalCompanyBrainReposCache(view.Repos)
		}
	}()
}

// companyBrainReposCountForTeam counts Organization Brain repos inherited by a Company Team.
func companyBrainReposCountForTeam(teamID string) int {
	teamID = strings.TrimSpace(teamID)
	if teamID == "" {
		return 0
	}
	st := readCompanyBrainReposState()
	count := 0
	for _, item := range st.Repos {
		if item.Access != orgBrainAccessTeams || slices.Contains(item.AllowedTeams, teamID) {
			count++
		}
	}
	return count
}

func normalizeOrgBrainAccess(rawAccess string, rawTeams []string) (string, []string, error) {
	access := strings.ToLower(strings.TrimSpace(rawAccess))
	if access == "" {
		if len(rawTeams) > 0 {
			access = orgBrainAccessTeams
		} else {
			access = orgBrainAccessEveryone
		}
	}
	switch access {
	case "organization", "company", orgBrainAccessEveryone:
		return orgBrainAccessEveryone, nil, nil
	case "scoped", orgBrainAccessTeams:
		resolved := resolveCompanyKeyAllowedTeams(rawTeams)
		if len(resolved) == 0 {
			return "", nil, errors.New(`access="teams" requires at least one valid Organization Team in allowed_teams`)
		}
		return orgBrainAccessTeams, resolved, nil
	default:
		return "", nil, errors.New(`access must be "everyone" or "teams"`)
	}
}

func companyBrainTeamNameMap() (map[string]string, []apicontract.CompanyKeyTarget) {
	teams, _ := companyKeyTargetsForAdmin()
	nameByID := make(map[string]string, len(teams))
	for _, t := range teams {
		nameByID[t.ID] = t.Name
	}
	return nameByID, teams
}

func buildCompanyBrainRepoUIItem(ctx context.Context, item orgBrainRepo, mgr *brainrepo.Manager, person string, teamNames map[string]string) companyBrainRepoUIItem {
	ui := companyBrainRepoUIItem{
		Repo:        item.Repo,
		Description: item.Description,
		GitHubURL:   "https://github.com/" + item.Repo,
		Source:      "organization",
		Sources:     []string{"organization"},
		Audience:    orgBrainAccessEveryone,
		AddedBy:     item.AddedBy,
		AddedAt:     item.AddedAt,
	}
	if item.Access == orgBrainAccessTeams {
		ui.Audience = orgBrainAccessTeams
		ui.AllowedTeams = append([]string(nil), item.AllowedTeams...)
		names := make([]string, 0, len(item.AllowedTeams))
		for _, tid := range item.AllowedTeams {
			if name := strings.TrimSpace(teamNames[tid]); name != "" {
				names = append(names, name)
			} else {
				names = append(names, tid)
			}
		}
		ui.AllowedTeamNames = names
	}
	if mgr != nil {
		if st, err := mgr.Status(item.Repo); err == nil {
			ui.LocalPath = st.LocalPath
			ui.ReadmeSummary = st.ReadmeSummary
			ui.HeadSHA = st.HeadSHA
			ui.LastSyncedAt = st.LastSyncedAt
			ui.Synced = st.Synced
			ui.FTSDocCount = st.FTSDocCount
			ui.EmbeddingChunkCount = st.EmbeddingChunkCount
			ui.EmbeddingModel = st.EmbeddingModel
			ui.EmbeddingConfigured = st.EmbeddingConfigured
		}
	}
	_, ui.Access = resolveBrainRepoAuth(ctx, person, "", item.Repo)
	return ui
}

func companyBrainViewForClaims(ctx context.Context, claims *UserClaims) (companyBrainReposResponse, error) {
	person := claims.UserID
	isAdmin := claimsIsAdmin(claims)
	var repos []orgBrainRepo
	if isAdmin {
		repos = readCompanyBrainReposState().Repos
	} else {
		repos = companyBrainReposForPerson(person, nil)
	}
	teamNames, availableTeams := companyBrainTeamNameMap()
	personTeams := personCompanyTeamIDs(person)
	mgr, _ := brainRepoManager()
	_, authSources, localFallback := callerGitHubCandidatesForBrain(ctx, person, "")

	items := make([]companyBrainRepoUIItem, 0, len(repos))
	for _, r := range repos {
		ui := buildCompanyBrainRepoUIItem(ctx, r, mgr, person, teamNames)
		if r.Access != orgBrainAccessTeams {
			ui.ForMe = true
		} else {
			for _, tid := range r.AllowedTeams {
				if personTeams[tid] {
					ui.ForMe = true
					break
				}
			}
		}
		items = append(items, ui)
	}
	resp := companyBrainReposResponse{
		Admin:           isAdmin,
		GitHubConnected: localFallback || len(authSources) > 0,
		Repos:           items,
	}
	if isAdmin {
		resp.AvailableTeams = availableTeams
	}
	return resp, nil
}

func (api *StreamingAPI) companyBrainViewFor(ctx context.Context, claims *UserClaims) (companyBrainReposResponse, error) {
	return companyBrainViewForClaims(ctx, claims)
}

func upsertCompanyBrainRepoState(ctx context.Context, actor string, req companyBrainRepoUpsertRequest, requireExisting bool) (companyBrainRepoUIItem, error) {
	slug, err := brainrepo.NormalizeRepoSlug(req.Repo)
	if err != nil {
		return companyBrainRepoUIItem{}, err
	}
	desc := strings.TrimSpace(req.Description)
	if len(desc) > 240 {
		desc = desc[:240]
	}
	access, allowedTeams, err := normalizeOrgBrainAccess(req.Access, req.AllowedTeams)
	if err != nil {
		return companyBrainRepoUIItem{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var saved orgBrainRepo
	actionName := "add"
	if err := mutateCompanyBrainReposState(func(st *companyBrainReposState) error {
		idx := -1
		for i, existing := range st.Repos {
			if strings.EqualFold(existing.Repo, slug) {
				idx = i
				break
			}
		}
		if requireExisting && idx < 0 {
			return fmt.Errorf("organization brain repo %q not found", slug)
		}
		if idx >= 0 {
			actionName = "set_access"
			rec := st.Repos[idx]
			rec.Repo = slug
			if req.Description != "" || !requireExisting {
				rec.Description = desc
			}
			rec.Access = access
			rec.AllowedTeams = allowedTeams
			rec.UpdatedBy = actor
			rec.UpdatedAt = now
			st.Repos[idx] = rec
			saved = rec
		} else {
			rec := orgBrainRepo{
				Repo:         slug,
				Description:  desc,
				Access:       access,
				AllowedTeams: allowedTeams,
				AddedBy:      actor,
				AddedAt:      now,
				UpdatedBy:    actor,
				UpdatedAt:    now,
			}
			st.Repos = append(st.Repos, rec)
			saved = rec
		}
		return nil
	}); err != nil {
		return companyBrainRepoUIItem{}, err
	}

	log.Printf("[COMPANY_BRAIN] event=repo_updated action=%s repo=%s access=%s teams=%d actor=%s",
		actionName, saved.Repo, saved.Access, len(saved.AllowedTeams), logUsernameForUserID(actor))

	teamNames, _ := companyBrainTeamNameMap()
	mgr, _ := brainRepoManager()
	if actionName == "add" && mgr != nil {
		if tok, acc := resolveBrainRepoAuth(ctx, actor, "", saved.Repo); acc.Pull {
			if _, syncErr := mgr.Sync(ctx, saved.Repo, tok, true); syncErr != nil {
				log.Printf("[COMPANY_BRAIN] event=initial_sync_failed repo=%s actor=%s reason=%v", saved.Repo, logUsernameForUserID(actor), syncErr)
			}
		}
	}
	publishCrewPanelForPerson(actor)
	return buildCompanyBrainRepoUIItem(ctx, saved, mgr, actor, teamNames), nil
}

func (api *StreamingAPI) upsertCompanyBrainRepo(ctx context.Context, actor string, req companyBrainRepoUpsertRequest, requireExisting bool) (companyBrainRepoUIItem, error) {
	return upsertCompanyBrainRepoState(ctx, actor, req, requireExisting)
}

func deleteCompanyBrainRepoState(actor, rawRepo string) (string, error) {
	slug, err := brainrepo.NormalizeRepoSlug(rawRepo)
	if err != nil {
		return "", err
	}
	removed := false
	if err := mutateCompanyBrainReposState(func(st *companyBrainReposState) error {
		next := make([]orgBrainRepo, 0, len(st.Repos))
		for _, item := range st.Repos {
			if strings.EqualFold(item.Repo, slug) {
				removed = true
				continue
			}
			next = append(next, item)
		}
		if !removed {
			return fmt.Errorf("organization brain repo %q not found", slug)
		}
		st.Repos = next
		return nil
	}); err != nil {
		return "", err
	}
	log.Printf("[COMPANY_BRAIN] event=repo_updated action=remove repo=%s actor=%s", slug, logUsernameForUserID(actor))
	publishCrewPanelForPerson(actor)
	return slug, nil
}

func (api *StreamingAPI) deleteCompanyBrainRepo(actor, rawRepo string) (string, error) {
	return deleteCompanyBrainRepoState(actor, rawRepo)
}

// proxyCompanyBrainToServer forwards Organization Brain HTTP requests from a local-mode Mac
// to the signed-in company server.
func (api *StreamingAPI) proxyCompanyBrainToServer(w http.ResponseWriter, r *http.Request, person, method, path string, body []byte) {
	conn, ok := companyKeysRemoteServerFor(person, "")
	if !ok {
		if method == http.MethodGet {
			knowledgebaseWriteJSON(w, companyBrainReposResponse{Admin: false, GitHubConnected: false, Repos: []companyBrainRepoUIItem{}})
			return
		}
		externalError(w, http.StatusServiceUnavailable, "no_company_server", "Sign in to your organization server in Settings to manage Organization Brain repositories.")
		return
	}
	status, data, err := companyKeysRemoteDo(r.Context(), person, conn, method, path, body)
	if err != nil {
		externalError(w, http.StatusBadGateway, "server_unreachable", "Your organization server could not be reached.")
		return
	}
	if status == http.StatusOK {
		if method == http.MethodGet {
			var view companyBrainReposResponse
			if json.Unmarshal(data, &view) == nil {
				saveLocalCompanyBrainReposCache(view.Repos)
			}
		} else {
			companyBrainRemoteCache.mu.Lock()
			companyBrainRemoteCache.lastRefresh = time.Time{}
			companyBrainRemoteCache.mu.Unlock()
			maybeRefreshCompanyBrainReposCacheAsync(person)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// GET /api/company-brain-repos
func (api *StreamingAPI) handleListCompanyBrainRepos(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in required.")
		return
	}
	if IsLocalMode() {
		api.proxyCompanyBrainToServer(w, r, claims.UserID, http.MethodGet, "/api/company-brain-repos", nil)
		return
	}
	view, err := api.companyBrainViewFor(r.Context(), claims)
	if err != nil {
		externalError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	knowledgebaseWriteJSON(w, view)
}

// PUT /api/admin/company-brain-repos
func (api *StreamingAPI) handlePutCompanyBrainRepo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in required.")
		return
	}
	if IsLocalMode() {
		var raw json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&raw); err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "Invalid JSON body.")
			return
		}
		api.proxyCompanyBrainToServer(w, r, claims.UserID, http.MethodPut, "/api/admin/company-brain-repos", raw)
		return
	}
	if !claimsIsAdmin(claims) {
		log.Printf("[COMPANY_BRAIN] event=access_refused action=upsert actor=%s reason=admin_required", logUsernameForUserID(claims.UserID))
		externalError(w, http.StatusForbidden, "forbidden", "Only organization administrators can manage Organization Brain repositories.")
		return
	}
	var req companyBrainRepoUpsertRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "Invalid request body.")
		return
	}
	item, err := api.upsertCompanyBrainRepo(r.Context(), claims.UserID, req, false)
	if err != nil {
		externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
		return
	}
	knowledgebaseWriteJSON(w, map[string]any{"repo": item})
}

// DELETE /api/admin/company-brain-repos/{owner}/{repo}
func (api *StreamingAPI) handleDeleteCompanyBrainRepo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		externalError(w, http.StatusUnauthorized, "unauthorized", "Sign in required.")
		return
	}
	vars := mux.Vars(r)
	rawSlug := strings.TrimSpace(vars["owner"]) + "/" + strings.TrimSpace(vars["repo"])
	if IsLocalMode() {
		remotePath := "/api/admin/company-brain-repos/" + url.PathEscape(strings.TrimSpace(vars["owner"])) + "/" + url.PathEscape(strings.TrimSpace(vars["repo"]))
		api.proxyCompanyBrainToServer(w, r, claims.UserID, http.MethodDelete, remotePath, nil)
		return
	}
	if !claimsIsAdmin(claims) {
		log.Printf("[COMPANY_BRAIN] event=access_refused action=remove repo=%s actor=%s reason=admin_required", rawSlug, logUsernameForUserID(claims.UserID))
		externalError(w, http.StatusForbidden, "forbidden", "Only organization administrators can remove Organization Brain repositories.")
		return
	}
	slug, err := api.deleteCompanyBrainRepo(claims.UserID, rawSlug)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		externalError(w, status, "invalid_arguments", err.Error())
		return
	}
	knowledgebaseWriteJSON(w, map[string]any{"removed": slug})
}

// externalCompanyBrainDefinition registers the company_brain tool in the external MCP catalog
// and project chat brain tool family.
func externalCompanyBrainDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(externalCompanyBrainTool, "Organization Brain repositories (Organization › Brain, GitHub-backed Knowledge Bases). GitHub enforces actual repository permissions per person; Organization/Team scoping controls automatic inheritance into Teams and Projects. action=list lists accessible Organization Brain repos; action=list_targets lists Organization Teams for scoping (admins); action=add adds or updates a GitHub repo (owner/repo, optional description, access=\"everyone\" or \"teams\" with allowed_teams; admins only); action=set_access updates relevance scope or description on an existing repo (admins only); action=remove removes a repo from Organization Brain (admins only).", true, false, map[string]any{
		"action": map[string]any{
			"type":        "string",
			"enum":        []any{"list", "list_targets", "add", "set_access", "remove"},
			"description": "Operation to run on Organization Brain repositories.",
		},
		"repo":        externalString("GitHub repository slug or URL (e.g. acme/handbook). Required for add, set_access, remove."),
		"description": externalString("Short description of what knowledge this repository holds (optional, up to 240 chars)."),
		"access": map[string]any{
			"type":        "string",
			"enum":        []any{"everyone", "teams"},
			"description": "Which Teams/projects auto-inherit this repo: \"everyone\" (default) or \"teams\" (specific Organization Teams via allowed_teams). GitHub still enforces repo read access.",
		},
		"allowed_teams": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Organization Team IDs or names (from action=list_targets) when access=\"teams\".",
		},
		"query": externalString("Optional filter string for action=list or action=list_targets."),
	}, "action")
}

// createCompanyBrainTools registers company_brain for in-app project chats so
// platformtools.Project folds company_brain_list/targets/add/set_access/remove
// into the chat's `brain` tool (same behavior & admin checks as external MCP).
func createCompanyBrainTools(userID string) ([]llmtypes.Tool, map[string]interface{}, map[string]string) {
	params := &llmtypes.Parameters{
		Type: "object",
		Properties: map[string]interface{}{
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"list", "list_targets", "add", "set_access", "remove"},
				"description": "Operation to run on Organization Brain repositories.",
			},
			"repo": map[string]interface{}{
				"type":        "string",
				"description": "GitHub repository slug or URL (e.g. acme/handbook). Required for add, set_access, remove.",
			},
			"description": map[string]interface{}{
				"type":        "string",
				"description": "Short description of what knowledge this repository holds (optional, up to 240 chars).",
			},
			"access": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"everyone", "teams"},
				"description": "Which Teams/projects auto-inherit this repo: \"everyone\" (default) or \"teams\" (specific Organization Teams via allowed_teams). GitHub still enforces repo read access.",
			},
			"allowed_teams": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "Organization Team IDs or names (from list_targets) when access=\"teams\".",
			},
			"query": map[string]interface{}{
				"type":        "string",
				"description": "Optional filter string for list or list_targets.",
			},
		},
		Required: []string{"action"},
	}

	tool := llmtypes.Tool{
		Type: "function",
		Function: &llmtypes.FunctionDefinition{
			Name:        externalCompanyBrainTool,
			Description: "Organization Brain repositories (Organization › Brain, GitHub-backed Knowledge Bases). GitHub enforces actual repository permissions per person; Organization/Team scoping controls automatic inheritance into Teams and Projects. Admins can add, scope, or remove repositories.",
			Parameters:  params,
		},
	}

	exec := func(ctx context.Context, args map[string]interface{}) (string, error) {
		claims := GetUserFromContext(ctx)
		if claims == nil || strings.TrimSpace(claims.UserID) == "" {
			if trimmed := strings.TrimSpace(userID); trimmed != "" {
				claims = &UserClaims{UserID: trimmed}
			} else {
				return "", errors.New("An active AgentWorks account is required.")
			}
		}
		action := strings.ToLower(strings.TrimSpace(externalArg(args, "action")))
		if action != "list" && (crewAskInputFromContext(ctx) != nil || ctx.Value(crewMacSharedAskKey{}) != nil || ctx.Value(directWebhookExecutionKey{}) != nil) {
			log.Printf("[COMPANY_BRAIN] event=access_refused action=%s actor=%s reason=delegated_turn", action, logUsernameForUserID(claims.UserID))
			return "", errors.New("Organization Brain changes require the administrator's own interactive chat.")
		}
		if IsLocalMode() {
			raw, _, _, err := runCompanyBrainRemote(ctx, claims.UserID, action, args)
			if err != nil {
				return "", err
			}
			return string(raw), nil
		}
		payload, _, _, err := runCompanyBrainLocal(ctx, claims, action, args)
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(payload)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}

	return []llmtypes.Tool{tool},
		map[string]interface{}{externalCompanyBrainTool: exec},
		map[string]string{externalCompanyBrainTool: "knowledgebase"}
}

func runCompanyBrainLocal(ctx context.Context, claims *UserClaims, action string, args map[string]any) (any, int, string, error) {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !activeMCPPerson(claims.UserID) {
		return nil, http.StatusForbidden, "forbidden", errors.New("An active AgentWorks account is required.")
	}
	switch action {
	case "list":
		view, err := companyBrainViewForClaims(ctx, claims)
		if err != nil {
			return nil, http.StatusInternalServerError, "internal", err
		}
		q := strings.ToLower(strings.TrimSpace(externalArg(args, "query")))
		repos := view.Repos
		if q != "" {
			filtered := make([]companyBrainRepoUIItem, 0, len(repos))
			for _, item := range repos {
				haystack := strings.ToLower(item.Repo + " " + item.Description + " " + strings.Join(item.AllowedTeamNames, " "))
				if strings.Contains(haystack, q) {
					filtered = append(filtered, item)
				}
			}
			repos = filtered
		}
		return map[string]any{
			"admin":            view.Admin,
			"github_connected": view.GitHubConnected,
			"repos":            repos,
		}, http.StatusOK, "", nil
	case "list_targets":
		if !claimsIsAdmin(claims) {
			log.Printf("[COMPANY_BRAIN] event=access_refused action=list_targets actor=%s reason=admin_required", logUsernameForUserID(claims.UserID))
			return nil, http.StatusForbidden, "forbidden", errors.New("Only organization administrators can manage Organization Brain repositories.")
		}
		_, teams := companyBrainTeamNameMap()
		if q := strings.ToLower(strings.TrimSpace(externalArg(args, "query"))); q != "" {
			ft := make([]apicontract.CompanyKeyTarget, 0, len(teams))
			for _, t := range teams {
				if strings.Contains(strings.ToLower(t.Name+" "+t.ID), q) {
					ft = append(ft, t)
				}
			}
			teams = ft
		}
		return map[string]any{"teams": teams}, http.StatusOK, "", nil
	case "add", "set_access":
		if !claimsIsAdmin(claims) {
			log.Printf("[COMPANY_BRAIN] event=access_refused action=%s repo=%s actor=%s reason=admin_required", action, externalArg(args, "repo"), logUsernameForUserID(claims.UserID))
			return nil, http.StatusForbidden, "forbidden", errors.New("Only organization administrators can manage Organization Brain repositories.")
		}
		req := companyBrainRepoUpsertRequest{
			Repo:         externalArg(args, "repo"),
			Description:  externalArg(args, "description"),
			Access:       externalArg(args, "access"),
			AllowedTeams: parseStringSliceArg(args["allowed_teams"]),
		}
		item, err := upsertCompanyBrainRepoState(ctx, claims.UserID, req, action == "set_access")
		if err != nil {
			return nil, http.StatusBadRequest, "invalid_arguments", err
		}
		return map[string]any{"repo": item}, http.StatusOK, "", nil
	case "remove":
		if !claimsIsAdmin(claims) {
			log.Printf("[COMPANY_BRAIN] event=access_refused action=remove repo=%s actor=%s reason=admin_required", externalArg(args, "repo"), logUsernameForUserID(claims.UserID))
			return nil, http.StatusForbidden, "forbidden", errors.New("Only organization administrators can remove Organization Brain repositories.")
		}
		slug, err := deleteCompanyBrainRepoState(claims.UserID, externalArg(args, "repo"))
		if err != nil {
			return nil, http.StatusBadRequest, "invalid_arguments", err
		}
		return map[string]any{"removed": slug}, http.StatusOK, "", nil
	default:
		return nil, http.StatusBadRequest, "invalid_arguments", errors.New("action must be list, list_targets, add, set_access, or remove.")
	}
}

func runCompanyBrainRemote(ctx context.Context, person, action string, args map[string]any) ([]byte, int, string, error) {
	conn, ok := companyKeysRemoteServerFor(person, "")
	if !ok {
		return nil, http.StatusServiceUnavailable, "no_company_server", errors.New("Sign in to your organization server in Settings to manage Organization Brain repositories.")
	}
	switch action {
	case "list", "list_targets":
		status, data, err := companyKeysRemoteDo(ctx, person, conn, http.MethodGet, "/api/company-brain-repos", nil)
		if err != nil {
			return nil, http.StatusBadGateway, "server_unreachable", errors.New("Your organization server could not be reached.")
		}
		if status != http.StatusOK {
			return nil, status, "brain_operation_failed", errors.New(remoteCompanyKeyErrorText(data, "Could not load Organization Brain repositories."))
		}
		var view companyBrainReposResponse
		if json.Unmarshal(data, &view) != nil {
			return nil, http.StatusBadGateway, "invalid_response", errors.New("Invalid response from organization server.")
		}
		saveLocalCompanyBrainReposCache(view.Repos)
		if action == "list_targets" {
			if !view.Admin {
				return nil, http.StatusForbidden, "forbidden", errors.New("Only organization administrators can manage Organization Brain repositories.")
			}
			out, _ := json.Marshal(map[string]any{"teams": view.AvailableTeams})
			return out, http.StatusOK, "", nil
		}
		out, _ := json.Marshal(map[string]any{
			"admin":            view.Admin,
			"github_connected": view.GitHubConnected,
			"repos":            view.Repos,
		})
		return out, http.StatusOK, "", nil
	case "add", "set_access":
		req := companyBrainRepoUpsertRequest{
			Repo:         externalArg(args, "repo"),
			Description:  externalArg(args, "description"),
			Access:       externalArg(args, "access"),
			AllowedTeams: parseStringSliceArg(args["allowed_teams"]),
		}
		body, _ := json.Marshal(req)
		status, data, err := companyKeysRemoteDo(ctx, person, conn, http.MethodPut, "/api/admin/company-brain-repos", body)
		if err != nil {
			return nil, http.StatusBadGateway, "server_unreachable", errors.New("Your organization server could not be reached.")
		}
		if status != http.StatusOK {
			return nil, status, "brain_operation_failed", errors.New(remoteCompanyKeyErrorText(data, "Could not save Organization Brain repository."))
		}
		companyBrainRemoteCache.mu.Lock()
		companyBrainRemoteCache.lastRefresh = time.Time{}
		companyBrainRemoteCache.mu.Unlock()
		maybeRefreshCompanyBrainReposCacheAsync(person)
		return data, status, "", nil
	case "remove":
		slug, err := brainrepo.NormalizeRepoSlug(externalArg(args, "repo"))
		if err != nil {
			return nil, http.StatusBadRequest, "invalid_arguments", err
		}
		parts := strings.SplitN(slug, "/", 2)
		remotePath := "/api/admin/company-brain-repos/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1])
		status, data, err := companyKeysRemoteDo(ctx, person, conn, http.MethodDelete, remotePath, nil)
		if err != nil {
			return nil, http.StatusBadGateway, "server_unreachable", errors.New("Your organization server could not be reached.")
		}
		if status != http.StatusOK {
			return nil, status, "brain_operation_failed", errors.New(remoteCompanyKeyErrorText(data, "Could not remove Organization Brain repository."))
		}
		companyBrainRemoteCache.mu.Lock()
		companyBrainRemoteCache.lastRefresh = time.Time{}
		companyBrainRemoteCache.mu.Unlock()
		maybeRefreshCompanyBrainReposCacheAsync(person)
		return data, status, "", nil
	default:
		return nil, http.StatusBadRequest, "invalid_arguments", errors.New("action must be list, list_targets, add, set_access, or remove.")
	}
}

func (api *StreamingAPI) externalCompanyBrainCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !activeMCPPerson(claims.UserID) {
		externalError(w, http.StatusForbidden, "forbidden", "An active AgentWorks account is required.")
		return
	}
	action := strings.ToLower(strings.TrimSpace(externalArg(args, "action")))
	if IsLocalMode() {
		api.externalCompanyBrainRemoteCall(w, r, claims.UserID, action, args)
		return
	}
	payload, status, code, err := runCompanyBrainLocal(r.Context(), claims, action, args)
	if err != nil {
		externalError(w, status, code, err.Error())
		return
	}
	externalJSON(w, payload)
}

func (api *StreamingAPI) externalCompanyBrainRemoteCall(w http.ResponseWriter, r *http.Request, person, action string, args map[string]any) {
	data, status, code, err := runCompanyBrainRemote(r.Context(), person, action, args)
	if err != nil {
		externalError(w, status, code, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
