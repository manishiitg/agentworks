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
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/brainrepo"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/mcpagent/executor"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

const (
	toolBrainSearch = "brain_search"
	toolBrainRepos  = "brain_repos"

	brainSourceOrganization = "organization"
	brainSourceTeam         = "team"
	brainSourceProject      = "project"
)

// effectiveBrainRepo is one deduplicated Knowledge Base repository resolved across
// Organization, Team, and Project layers (#8859, #8870).
type effectiveBrainRepo struct {
	Repo             string
	Description      string
	Source           string   // primary badge: organization | team | project
	Sources          []string // all attached layers in priority order
	Audience         string   // everyone | teams (when attached at organization level)
	AllowedTeams     []string
	AllowedTeamNames []string
}

type brainSearchHitWithSource struct {
	brainrepo.SearchHit
	Source  string   `json:"source,omitempty"`
	Sources []string `json:"sources,omitempty"`
}

type brainRepoAccumulator struct {
	byKey map[string]*effectiveBrainRepo
	order []string
}

func newBrainRepoAccumulator(capHint int) *brainRepoAccumulator {
	return &brainRepoAccumulator{
		byKey: make(map[string]*effectiveBrainRepo, capHint),
		order: make([]string, 0, capHint),
	}
}

func (a *brainRepoAccumulator) add(rawRepo, source, description, audience string, allowedTeams, allowedTeamNames []string) {
	slug, err := brainrepo.NormalizeRepoSlug(rawRepo)
	if err != nil {
		return
	}
	key := strings.ToLower(slug)
	if existing, ok := a.byKey[key]; ok {
		found := false
		for _, s := range existing.Sources {
			if s == source {
				found = true
				break
			}
		}
		if !found {
			existing.Sources = append(existing.Sources, source)
		}
		if existing.Description == "" && description != "" {
			existing.Description = strings.TrimSpace(description)
		}
		if existing.Audience == "" && audience != "" {
			existing.Audience = audience
			existing.AllowedTeams = append([]string(nil), allowedTeams...)
			existing.AllowedTeamNames = append([]string(nil), allowedTeamNames...)
		}
		return
	}
	a.byKey[key] = &effectiveBrainRepo{
		Repo:             slug,
		Description:      strings.TrimSpace(description),
		Source:           source,
		Sources:          []string{source},
		Audience:         audience,
		AllowedTeams:     append([]string(nil), allowedTeams...),
		AllowedTeamNames: append([]string(nil), allowedTeamNames...),
	}
	a.order = append(a.order, key)
}

func (a *brainRepoAccumulator) addEffective(entry effectiveBrainRepo) {
	key := strings.ToLower(entry.Repo)
	if _, ok := a.byKey[key]; ok {
		for _, src := range entry.Sources {
			a.add(entry.Repo, src, entry.Description, entry.Audience, entry.AllowedTeams, entry.AllowedTeamNames)
		}
		return
	}
	cp := entry
	cp.Sources = append([]string(nil), entry.Sources...)
	cp.AllowedTeams = append([]string(nil), entry.AllowedTeams...)
	cp.AllowedTeamNames = append([]string(nil), entry.AllowedTeamNames...)
	a.byKey[key] = &cp
	a.order = append(a.order, key)
}

func (a *brainRepoAccumulator) addOrgRepos(person string) {
	orgRepos := companyBrainReposForPerson(person, nil)
	if len(orgRepos) == 0 {
		return
	}
	teamNames, _ := companyBrainTeamNameMap()
	for _, r := range orgRepos {
		var names []string
		for _, tid := range r.AllowedTeams {
			if n := strings.TrimSpace(teamNames[tid]); n != "" {
				names = append(names, n)
			} else if strings.TrimSpace(tid) != "" {
				names = append(names, tid)
			}
		}
		a.add(r.Repo, brainSourceOrganization, r.Description, r.Access, r.AllowedTeams, names)
	}
}

func (a *brainRepoAccumulator) ordered() []effectiveBrainRepo {
	out := make([]effectiveBrainRepo, 0, len(a.order))
	for _, key := range a.order {
		out = append(out, *a.byKey[key])
	}
	return out
}

func (a *brainRepoAccumulator) sorted() []effectiveBrainRepo {
	out := a.ordered()
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Repo) < strings.ToLower(out[j].Repo)
	})
	return out
}

// effectiveBrainRepos resolves and deduplicates Knowledge Base repositories across
// Organization (companyBrainReposForPerson), Team (teamBrainRepoForProject), and
// Project (workflow_manifest capabilities.brain_repos). Pure local read; never blocks on HTTP.
func effectiveBrainRepos(ctx context.Context, person, workspace string) []effectiveBrainRepo {
	acc := newBrainRepoAccumulator(4)
	// 1. Organization-level repos (everyone + caller's Company Teams).
	acc.addOrgRepos(person)
	// 2. Team-level repo (optional 1 repo per Team, wired via teamBrainRepoForProject).
	if projectID := brainRepoProjectID(workspace); projectID != "" {
		if teamRepo := strings.TrimSpace(teamBrainRepoForProject(projectID)); teamRepo != "" {
			acc.add(teamRepo, brainSourceTeam, "", "", nil, nil)
		}
	}
	// 3. Project-level repos (workflow_manifest capabilities.brain_repos).
	for _, slug := range projectBrainRepos(ctx, workspace) {
		acc.add(slug, brainSourceProject, "", "", nil, nil)
	}
	return acc.sorted()
}

func brainRepoProjectID(workspace string) string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return ""
	}
	if roots, ok, err := crewStorageRoots(workspace); err == nil && ok && strings.TrimSpace(roots.ID) != "" {
		return strings.TrimSpace(roots.ID)
	}
	if project := strings.TrimSpace(crewPanelProjectForPath(workspace)); project != "" {
		return project
	}
	if rec, ok := crewOwnerRecordAt(workspace); ok && strings.TrimSpace(rec.ProjectID) != "" {
		return strings.TrimSpace(rec.ProjectID)
	}
	return ""
}

func effectiveBrainRepoSlugs(items []effectiveBrainRepo) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Repo)
	}
	return out
}

// teamBrainUIItems returns the effective Knowledge Base repositories for the Team panel
// ("Team Brain"): the Team's own repo (if set, primary source "team") plus inherited
// Organization repos for this person (primary source "organization"), hydrated with local
// mirror status and per-user GitHub access.
func teamBrainUIItems(ctx context.Context, person, teamBrainRepo string) []brainRepoUIItem {
	acc := newBrainRepoAccumulator(4)
	// Team view prioritizes the Team's own repo first, then inherited Organization repos.
	if strings.TrimSpace(teamBrainRepo) != "" {
		acc.add(teamBrainRepo, brainSourceTeam, "", "", nil, nil)
	}
	acc.addOrgRepos(person)
	ordered := acc.ordered()
	if len(ordered) == 0 {
		return nil
	}
	mgr, err := brainRepoManager()
	if err != nil {
		return nil
	}
	items, _, _ := buildBrainRepoUIItemsForCaller(ctx, mgr, person, "", ordered)
	return items
}

func enrichBrainSearchHits(hits []brainrepo.SearchHit, effective []effectiveBrainRepo) []brainSearchHitWithSource {
	byKey := make(map[string]effectiveBrainRepo, len(effective))
	for _, item := range effective {
		byKey[strings.ToLower(item.Repo)] = item
	}
	out := make([]brainSearchHitWithSource, 0, len(hits))
	for _, h := range hits {
		item := brainSearchHitWithSource{SearchHit: h}
		if eff, ok := byKey[strings.ToLower(h.Repo)]; ok {
			item.Source = eff.Source
			item.Sources = eff.Sources
		}
		out = append(out, item)
	}
	return out
}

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
		brainRepoInstance.manager = brainrepo.NewManager(dir)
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

type brainAuthCandidate struct {
	Source string // "project_github", "saved_github", "gh_cli"
	Token  string // never logged
}

var brainLocalGHCLICache struct {
	mu      sync.Mutex
	fetched time.Time
	items   []brainAuthCandidate
}

const brainLocalGHCLICacheTTL = 2 * time.Minute

// brainLocalCLIHostAllowed reports whether this server is a single-user local installation
// (packaged app OR source build via ./run_agentworks) where the local user's own gh CLI
// accounts and git/SSH credentials belong to this caller.
func brainLocalCLIHostAllowed(person string) bool {
	if !IsLocalMode() || IsMultiUserMode() {
		return false
	}
	p := strings.TrimSpace(person)
	return p == "" || p == GetDefaultUserID()
}

func cachedLocalGHCLITokens(ctx context.Context) []brainAuthCandidate {
	brainLocalGHCLICache.mu.Lock()
	if !brainLocalGHCLICache.fetched.IsZero() && time.Since(brainLocalGHCLICache.fetched) < brainLocalGHCLICacheTTL {
		out := append([]brainAuthCandidate(nil), brainLocalGHCLICache.items...)
		brainLocalGHCLICache.mu.Unlock()
		return out
	}
	brainLocalGHCLICache.mu.Unlock()

	accounts, err := githubReadCLIAccounts(ctx)
	if err != nil || len(accounts) == 0 {
		brainLocalGHCLICache.mu.Lock()
		brainLocalGHCLICache.fetched = time.Now()
		brainLocalGHCLICache.items = nil
		brainLocalGHCLICache.mu.Unlock()
		return nil
	}
	seen := map[string]bool{}
	var out []brainAuthCandidate
	for _, login := range accounts {
		tok, err := githubReadCLIToken(ctx, login)
		tok = strings.TrimSpace(tok)
		if err != nil || tok == "" || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, brainAuthCandidate{Source: "gh_cli", Token: tok})
	}
	brainLocalGHCLICache.mu.Lock()
	brainLocalGHCLICache.fetched = time.Now()
	brainLocalGHCLICache.items = append([]brainAuthCandidate(nil), out...)
	brainLocalGHCLICache.mu.Unlock()
	return out
}

// callerGitHubCandidatesForBrain collects ONLY the calling person's own GitHub auth candidates
// in priority order: project GitHub account -> an online project's own GITHUB_TOKEN (the login Run online moves, which
// everyone who works in the project already has in their turns) -> other saved GitHub accounts (OAuth/PAT) ->
// local gh CLI accounts (single-user local host) -> local git/SSH fallback.
func callerGitHubCandidatesForBrain(ctx context.Context, person, workspace string) (candidates []brainAuthCandidate, sources []string, localFallback bool) {
	seenTok := map[string]bool{}
	seenSrc := map[string]bool{}
	addCand := func(source, tok string) {
		tok = strings.TrimSpace(tok)
		if tok == "" || seenTok[tok] {
			return
		}
		seenTok[tok] = true
		candidates = append(candidates, brainAuthCandidate{Source: source, Token: tok})
		if !seenSrc[source] {
			seenSrc[source] = true
			sources = append(sources, source)
		}
	}

	if strings.TrimSpace(person) != "" {
		// 1. Project's selected GitHub connection (OAuth or PAT).
		if workspace != "" {
			if rec, err := projectGitHubConnection(ctx, person, workspace); err == nil && rec != nil {
				addCand("project_github", githubTokenValue(rec))
			}
			addCand("project_vault", projectVaultGitHubToken(ctx, person, workspace))
		}
		// 2. Caller's other saved GitHub connections (OAuth or PAT).
		for _, rec := range gitHubConnections(person) {
			r := rec
			addCand("saved_github", githubTokenValue(&r))
		}
	}

	// 3. Single-user local host: all signed-in gh CLI accounts + native git/SSH fallback.
	if brainLocalCLIHostAllowed(person) {
		for _, cand := range cachedLocalGHCLITokens(ctx) {
			addCand(cand.Source, cand.Token)
		}
		localFallback = true
		if !seenSrc["local_git_ssh"] {
			seenSrc["local_git_ssh"] = true
			sources = append(sources, "local_git_ssh")
		}
	}
	return candidates, sources, localFallback
}

// projectVaultGitHubToken is the GITHUB_TOKEN in an online project's own Vault, for the people who work in the project
// (owner, co-owner, User). "" on a Mac, for anyone else, and when the Vault has none.
func projectVaultGitHubToken(ctx context.Context, person, workspace string) string {
	project := serverCrewForPath(workspace)
	if project == "" || runningServerAPI == nil {
		return ""
	}
	switch crewRoleOf(workspace, person) {
	case crewRoleOwner, crewRoleCoOwner, crewRoleUser:
	default:
		return ""
	}
	for _, name := range runningServerAPI.crewVaultSecretNames(ctx, project) {
		if vaultSecretShortName(name) == onlineKeyGitHub {
			if value, ok := managedGlobalValue(name); ok && strings.TrimSpace(value) != "" {
				return value
			}
		}
	}
	return ""
}

// callerGitHubTokenForBrain resolves the caller's primary GitHub token and whether local
// git/SSH fallback is allowed. Kept for callers that need a quick connected check.
func callerGitHubTokenForBrain(ctx context.Context, person, workspace string) (token string, localBypass bool) {
	cands, _, localFallback := callerGitHubCandidatesForBrain(ctx, person, workspace)
	if len(cands) > 0 {
		return cands[0].Token, localFallback
	}
	return "", localFallback
}

// resolveBrainRepoAuth tries each of the caller's own GitHub auth candidates for a specific repo
// and returns the first token with pull access, falling back to native local git/SSH on single-user
// local hosts.
func resolveBrainRepoAuth(ctx context.Context, person, workspace, slug string) (string, brainrepo.AccessResult) {
	cands, _, localFallback := callerGitHubCandidatesForBrain(ctx, person, workspace)
	return resolveBrainRepoAuthWithCandidates(ctx, person, slug, cands, localFallback)
}

func resolveBrainRepoAuthWithCandidates(ctx context.Context, person, slug string, cands []brainAuthCandidate, localFallback bool) (string, brainrepo.AccessResult) {
	checker := brainRepoAccessChecker()
	var lastResult brainrepo.AccessResult
	for _, cand := range cands {
		res := checker.Check(ctx, person, cand.Token, slug)
		if res.Pull {
			return cand.Token, res
		}
		lastResult = res
	}
	if localFallback {
		return "", brainrepo.AccessResult{Repo: slug, Pull: true, Push: true}
	}
	if lastResult.Repo == "" {
		lastResult = brainrepo.AccessResult{Repo: slug, Reason: "no GitHub token"}
	}
	return "", lastResult
}

func buildBrainRepoUIItemsForCaller(ctx context.Context, mgr *brainrepo.Manager, person, workspace string, effective []effectiveBrainRepo) ([]brainRepoUIItem, []string, bool) {
	cands, authSources, localFallback := callerGitHubCandidatesForBrain(ctx, person, workspace)
	items := make([]brainRepoUIItem, 0, len(effective))
	for _, eff := range effective {
		st, err := mgr.Status(eff.Repo)
		if err != nil {
			continue
		}
		_, acc := resolveBrainRepoAuthWithCandidates(ctx, person, eff.Repo, cands, localFallback)
		items = append(items, buildBrainRepoUIItem(st, eff, acc))
	}
	return items, authSources, localFallback
}

type brainRepoSkipped struct {
	Repo   string `json:"repo"`
	Reason string `json:"reason"`
}

func authorizeBrainReposForCaller(ctx context.Context, person, workspace string, repos []string) (allowed []string, skipped []brainRepoSkipped, tokensByRepo map[string]string) {
	cands, _, localFallback := callerGitHubCandidatesForBrain(ctx, person, workspace)
	tokensByRepo = make(map[string]string, len(repos))
	for _, slug := range repos {
		tok, res := resolveBrainRepoAuthWithCandidates(ctx, person, slug, cands, localFallback)
		if res.Pull {
			allowed = append(allowed, slug)
			tokensByRepo[strings.ToLower(slug)] = tok
		} else {
			skipped = append(skipped, brainRepoSkipped{Repo: slug, Reason: res.Reason})
		}
	}
	return allowed, skipped, tokensByRepo
}

type brainOpError struct {
	status int
	code   string
	msg    string
}

func (e *brainOpError) Error() string { return e.msg }

func addProjectBrainRepoForCaller(ctx context.Context, mgr *brainrepo.Manager, person, workspace, rawRepo, logEvent string) (slug string, updated []string, st brainrepo.RepoStatus, synced bool, opErr *brainOpError) {
	norm, err := brainrepo.NormalizeRepoSlug(rawRepo)
	if err != nil {
		return "", nil, brainrepo.RepoStatus{}, false, &brainOpError{status: http.StatusBadRequest, code: "INVALID_ARGUMENT", msg: err.Error()}
	}
	if !crewProjectOwnedByCallerStrict(person, workspace) {
		return "", nil, brainrepo.RepoStatus{}, false, &brainOpError{status: http.StatusForbidden, code: "FORBIDDEN", msg: "Only this project's owner can add Knowledge Base repositories."}
	}
	tok, acc := resolveBrainRepoAuth(ctx, person, workspace, norm)
	if !acc.Pull {
		return "", nil, brainrepo.RepoStatus{}, false, &brainOpError{status: http.StatusForbidden, code: "FORBIDDEN", msg: fmt.Sprintf("Your GitHub account cannot access %s (%s).", norm, acc.Reason)}
	}
	current := projectBrainRepos(ctx, workspace)
	next, err := setProjectBrainRepos(ctx, person, workspace, append(current, norm))
	if err != nil {
		return "", nil, brainrepo.RepoStatus{}, false, &brainOpError{status: http.StatusForbidden, code: "FORBIDDEN", msg: err.Error()}
	}
	status, syncErr := mgr.Sync(ctx, norm, tok, true)
	if syncErr != nil {
		log.Printf("[BRAIN_REPO] event=%s repo=%s person=%s reason=%s", logEvent, norm, logUsernameForUserID(person), brainSyncFailureReason(syncErr))
	}
	return norm, next, status, syncErr == nil, nil
}

func removeProjectBrainRepoForCaller(ctx context.Context, person, workspace, rawRepo string) (slug string, updated []string, opErr *brainOpError) {
	norm, err := brainrepo.NormalizeRepoSlug(rawRepo)
	if err != nil {
		return "", nil, &brainOpError{status: http.StatusBadRequest, code: "INVALID_ARGUMENT", msg: err.Error()}
	}
	if !crewProjectOwnedByCallerStrict(person, workspace) {
		return "", nil, &brainOpError{status: http.StatusForbidden, code: "FORBIDDEN", msg: "Only this project's owner can remove Knowledge Base repositories."}
	}
	current := projectBrainRepos(ctx, workspace)
	next := make([]string, 0, len(current))
	for _, item := range current {
		if !strings.EqualFold(item, norm) {
			next = append(next, item)
		}
	}
	saved, err := setProjectBrainRepos(ctx, person, workspace, next)
	if err != nil {
		return "", nil, &brainOpError{status: http.StatusForbidden, code: "FORBIDDEN", msg: err.Error()}
	}
	return norm, saved, nil
}

func syncAdmittedBrainRepoForCaller(ctx context.Context, mgr *brainrepo.Manager, surface, person, workspace string, effective []effectiveBrainRepo, rawRepo string) (brainrepo.RepoStatus, *brainOpError) {
	norm, err := brainrepo.NormalizeRepoSlug(rawRepo)
	if err != nil {
		return brainrepo.RepoStatus{}, &brainOpError{status: http.StatusBadRequest, code: "INVALID_ARGUMENT", msg: err.Error()}
	}
	matched, admitted := containsEffectiveBrainRepo(effective, norm)
	if !admitted {
		log.Printf("[BRAIN_REPO] event=sync_repo_refused surface=%s repo=%s person=%s reason=not_admitted", surface, norm, logUsernameForUserID(person))
		return brainrepo.RepoStatus{}, &brainOpError{status: http.StatusForbidden, code: "FORBIDDEN", msg: fmt.Sprintf("repository %q is not attached to this project", norm)}
	}
	tok, acc := resolveBrainRepoAuth(ctx, person, workspace, matched.Repo)
	if !acc.Pull {
		return brainrepo.RepoStatus{}, &brainOpError{status: http.StatusForbidden, code: "FORBIDDEN", msg: fmt.Sprintf("Your GitHub account cannot access %s (%s).", matched.Repo, acc.Reason)}
	}
	st, err := mgr.Sync(ctx, matched.Repo, tok, true)
	if err != nil {
		return brainrepo.RepoStatus{}, &brainOpError{status: http.StatusBadGateway, code: "SYNC_FAILED", msg: err.Error()}
	}
	return st, nil
}

func searchEffectiveBrainReposForCaller(ctx context.Context, surface, person, workspace string, effective []effectiveBrainRepo, query, repoFilter string, limit int) (map[string]any, *brainOpError) {
	currentRepos := effectiveBrainRepoSlugs(effective)
	if len(currentRepos) == 0 {
		return map[string]any{
			"hits":    []brainSearchHitWithSource{},
			"message": "No GitHub Knowledge Base repositories are attached to this project.",
		}, nil
	}
	targetRepos := currentRepos
	if strings.TrimSpace(repoFilter) != "" {
		norm, err := brainrepo.NormalizeRepoSlug(repoFilter)
		if err != nil {
			return nil, &brainOpError{status: http.StatusBadRequest, code: "INVALID_ARGUMENT", msg: err.Error()}
		}
		matched, admitted := containsEffectiveBrainRepo(effective, norm)
		if !admitted {
			log.Printf("[BRAIN_REPO] event=search_repo_refused surface=%s repo=%s person=%s reason=not_admitted", surface, norm, logUsernameForUserID(person))
			return nil, &brainOpError{status: http.StatusForbidden, code: "FORBIDDEN", msg: fmt.Sprintf("repository %q is not attached to this project", norm)}
		}
		targetRepos = []string{matched.Repo}
	}
	allowed, skipped, tokensByRepo := authorizeBrainReposForCaller(ctx, person, workspace, targetRepos)
	if len(allowed) == 0 {
		return map[string]any{
			"hits":          []brainSearchHitWithSource{},
			"skipped_repos": skipped,
			"message":       "Connect GitHub or ensure your GitHub account has read access to the attached Knowledge Base repositories.",
		}, nil
	}
	mgr, err := brainRepoManager()
	if err != nil {
		return nil, &brainOpError{status: http.StatusInternalServerError, code: "INTERNAL", msg: err.Error()}
	}
	hits, err := mgr.SearchWithTokens(ctx, allowed, func(s string) string { return tokensByRepo[strings.ToLower(s)] }, query, limit)
	if err != nil {
		return nil, &brainOpError{status: http.StatusBadRequest, code: "SEARCH_FAILED", msg: err.Error()}
	}
	payload := map[string]any{
		"hits": enrichBrainSearchHits(hits, effective),
	}
	if len(skipped) > 0 {
		payload["skipped_repos"] = skipped
	}
	return payload, nil
}

// createBrainRepoTools registers:
//   - brain_repos (list/add/remove/sync) for every project chat so agents can set up or inspect Knowledge Bases
//   - brain_search whenever the project has any effective Knowledge Base repo (Organization, Team, Project,
//     or caller's Personal repos when running in a proven viewer-only private chat)
func createBrainRepoTools(userID, sessionID, workspace string, workflowMode bool) ([]llmtypes.Tool, map[string]interface{}, map[string]string) {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return nil, nil, nil
	}

	var tools []llmtypes.Tool
	executors := map[string]interface{}{}
	categories := map[string]string{}

	manageParams := &llmtypes.Parameters{
		Type: "object",
		Properties: map[string]interface{}{
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"list", "add", "remove", "sync"},
				"description": "list: show accessible Knowledge Base repos with local clone paths and FTS5 index status (includes your Personal repos only in a strictly private chat); add: attach a GitHub repo (owner/repo) and sync it; remove: detach a repo; sync: force-pull and re-index an attached repo now.",
			},
			"scope": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"project", "personal"},
				"description": "Optional scope for add/remove (default: project). Use personal in a private chat to manage your own private personal GitHub Brain sources without needing project owner access.",
			},
			"repo": map[string]interface{}{
				"type":        "string",
				"description": "GitHub repository (owner/repo or https://github.com/owner/repo). Required for add, remove, and sync.",
			},
			"description": map[string]interface{}{
				"type":        "string",
				"description": "Optional short description when adding a personal Brain repository (max 200 chars).",
			},
		},
		Required: []string{"action"},
	}
	manageTool := llmtypes.Tool{
		Type: "function",
		Function: &llmtypes.FunctionDefinition{
			Name:        toolBrainRepos,
			Description: "List, attach, detach, or sync GitHub Knowledge Base (Brain) repositories. Project scope requires project ownership; personal scope manages your own private Brain repositories in a strictly private chat without project admin access.",
			Parameters:  manageParams,
		},
	}
	manageExec := func(ctx context.Context, args map[string]interface{}) (string, error) {
		caller := userID
		if claims := GetUserFromContext(ctx); claims != nil && strings.TrimSpace(claims.UserID) != "" {
			caller = claims.UserID
		}
		action := strings.ToLower(strings.TrimSpace(fmt.Sprint(args["action"])))
		scope := strings.ToLower(strings.TrimSpace(fmt.Sprint(args["scope"])))
		if args["scope"] == nil || scope == "" || scope == "<nil>" {
			scope = brainSourceProject
		}
		rawRepo, _ := args["repo"].(string)
		description, _ := args["description"].(string)

		mgr, err := brainRepoManager()
		if err != nil {
			return "", err
		}

		privateOK := false
		privateReason := "workflow_session"
		if !workflowMode {
			privateOK, privateReason = privatePersonalBrainAllowed(ctx, caller, sessionID, workspace)
		}

		switch action {
		case "list":
			var effective []effectiveBrainRepo
			if privateOK {
				effective = effectiveBrainReposWithPersonal(ctx, caller, workspace)
			} else {
				effective = effectiveBrainRepos(ctx, caller, workspace)
				logPersonalBrainExclusion(sessionID, caller, privateReason)
			}
			items, authSources, localFallback := buildBrainRepoUIItemsForCaller(ctx, mgr, caller, workspace, effective)
			payload := map[string]any{
				"repos":               items,
				"can_manage":          crewProjectOwnedByCallerStrict(caller, workspace),
				"can_manage_personal": privateOK,
				"personal_included":   privateOK,
				"github_connected":    localFallback || len(authSources) > 0,
				"auth_sources":        authSources,
			}
			if !privateOK && privateReason != "" {
				payload["personal_excluded_reason"] = privateReason
			}
			b, _ := json.Marshal(payload)
			return string(b), nil

		case "add":
			if scope != brainSourceProject && scope != brainSourcePersonal {
				return "", errors.New("scope must be project or personal")
			}
			if scope == brainSourcePersonal {
				slug, err := brainrepo.NormalizeRepoSlug(rawRepo)
				if err != nil {
					return "", err
				}
				if !privateOK {
					log.Printf("[BRAIN_REPO] event=personal_refused surface=tool action=add person=%s reason=%s", logUsernameForUserID(caller), privateReason)
					return "", errors.New("Personal Brain sources can only be added from a private chat that no one else can read.")
				}
				tok, acc := resolveBrainRepoAuth(ctx, caller, workspace, slug)
				if !acc.Pull {
					return "", fmt.Errorf("Your GitHub account cannot access %s (%s).", slug, acc.Reason)
				}
				updated, norm, err := addPersonalBrainRepo(caller, slug, description)
				if err != nil {
					return "", err
				}
				st, syncErr := mgr.Sync(ctx, norm, tok, true)
				if syncErr != nil {
					log.Printf("[BRAIN_REPO] event=personal_add_initial_sync_failed person=%s reason=%s", logUsernameForUserID(caller), brainSyncFailureReason(syncErr))
				}
				b, _ := json.Marshal(map[string]any{
					"repo":           norm,
					"scope":          brainSourcePersonal,
					"personal_repos": personalBrainRepoSlugs(updated),
					"status":         st,
					"synced":         syncErr == nil,
				})
				return string(b), nil
			}
			slug, updated, st, synced, opErr := addProjectBrainRepoForCaller(ctx, mgr, caller, workspace, rawRepo, "tool_add_initial_sync_failed")
			if opErr != nil {
				return "", opErr
			}
			b, _ := json.Marshal(map[string]any{
				"repo":   slug,
				"scope":  brainSourceProject,
				"repos":  updated,
				"status": st,
				"synced": synced,
			})
			return string(b), nil

		case "remove":
			if scope != brainSourceProject && scope != brainSourcePersonal {
				return "", errors.New("scope must be project or personal")
			}
			if scope == brainSourcePersonal {
				slug, err := brainrepo.NormalizeRepoSlug(rawRepo)
				if err != nil {
					return "", err
				}
				if !privateOK {
					log.Printf("[BRAIN_REPO] event=personal_refused surface=tool action=remove person=%s reason=%s", logUsernameForUserID(caller), privateReason)
					return "", errors.New("Personal Brain sources can only be removed from a private chat that no one else can read.")
				}
				updated, norm, _, err := removePersonalBrainRepo(caller, slug)
				if err != nil {
					return "", err
				}
				b, _ := json.Marshal(map[string]any{
					"removed":        norm,
					"scope":          brainSourcePersonal,
					"personal_repos": personalBrainRepoSlugs(updated),
				})
				return string(b), nil
			}
			slug, updated, opErr := removeProjectBrainRepoForCaller(ctx, caller, workspace, rawRepo)
			if opErr != nil {
				return "", opErr
			}
			b, _ := json.Marshal(map[string]any{"removed": slug, "scope": brainSourceProject, "repos": updated})
			return string(b), nil

		case "sync":
			var effective []effectiveBrainRepo
			if privateOK {
				effective = effectiveBrainReposWithPersonal(ctx, caller, workspace)
			} else {
				effective = effectiveBrainRepos(ctx, caller, workspace)
			}
			st, opErr := syncAdmittedBrainRepoForCaller(ctx, mgr, "tool", caller, workspace, effective, rawRepo)
			if opErr != nil {
				return "", opErr
			}
			b, _ := json.Marshal(map[string]any{"status": st})
			return string(b), nil

		default:
			return "", errors.New("action must be list, add, remove, or sync")
		}
	}

	tools = append(tools, manageTool)
	executors[toolBrainRepos] = manageExec
	categories[toolBrainRepos] = "knowledgebase"

	repos := effectiveBrainRepos(context.Background(), userID, workspace)
	registerSearch := len(repos) > 0
	if !registerSearch && !workflowMode {
		if privateOK, _ := privatePersonalBrainAllowed(context.Background(), userID, sessionID, workspace); privateOK {
			registerSearch = true
		}
	}
	if !registerSearch {
		return tools, executors, categories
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
			Description: "Search attached GitHub Knowledge Base repositories using SQLite FTS5 full-text search. Returns ranked file paths (including local mirror paths you can read directly or search with rg) and snippets. Cite matches as [Title](#brain/owner/repo/relative/path) (repo-relative path segments URL-encoded) in answers. Personal Brain repositories are included only in strictly private chats; never use personal excerpts in shared replies, shared chat history, or Team proposals.",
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

		privateOK := false
		privateReason := "workflow_session"
		if !workflowMode {
			privateOK, privateReason = privatePersonalBrainAllowed(ctx, caller, sessionID, workspace)
		}
		var effective []effectiveBrainRepo
		if privateOK {
			effective = effectiveBrainReposWithPersonal(ctx, caller, workspace)
		} else {
			effective = effectiveBrainRepos(ctx, caller, workspace)
			logPersonalBrainExclusion(sessionID, caller, privateReason)
		}
		payload, opErr := searchEffectiveBrainReposForCaller(ctx, "tool", caller, workspace, effective, query, repoFilter, limit)
		if opErr != nil {
			return "", opErr
		}
		b, _ := json.Marshal(payload)
		return string(b), nil
	}

	tools = append(tools, tool)
	executors[toolBrainSearch] = execFn
	categories[toolBrainSearch] = "knowledgebase"

	return tools, executors, categories
}

// connectedBrainReposPromptLine builds a deterministic, prompt-cache-safe Knowledge Base summary for ## Connected here.
// Pure local read: no timestamps, counts, or network calls.
func connectedBrainReposPromptLine(ctx context.Context, person, workspacePath string) string {
	repos := effectiveBrainRepos(ctx, person, workspacePath)
	if len(repos) == 0 {
		return ""
	}
	mgr, err := brainRepoManager()
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("- **Knowledge Bases** (GitHub-backed local mirrors, synced automatically in the background — inspect and search files directly on the local path with your native Read/Glob/Grep/`rg`/`ls` tools first; use `brain_search` as a secondary option for ranked FTS5 search, and propose edits via `git`/GitHub PRs):")
	for _, eff := range repos {
		st, err := mgr.Status(eff.Repo)
		if err != nil {
			continue
		}
		b.WriteString("\n  - `")
		b.WriteString(st.Repo)
		b.WriteString("` [")
		b.WriteString(eff.Source)
		b.WriteString("] (`")
		b.WriteString(st.LocalPath)
		b.WriteString("`)")
		summary := st.ReadmeSummary
		if summary == "" {
			summary = eff.Description
		}
		if summary != "" {
			b.WriteString(": ")
			b.WriteString(summary)
		}
	}
	return b.String()
}

type brainRepoUIItem struct {
	Repo             string                 `json:"repo"`
	Description      string                 `json:"description,omitempty"`
	LocalPath        string                 `json:"local_path"`
	ReadmeSummary    string                 `json:"readme_summary,omitempty"`
	HeadSHA             string                 `json:"head_sha,omitempty"`
	LastSyncedAt        string                 `json:"last_synced_at,omitempty"`
	Synced           bool                   `json:"synced"`
	FTSDocCount      int                    `json:"fts_doc_count,omitempty"`
	GitHubURL        string                 `json:"github_url"`
	Source           string                 `json:"source,omitempty"`
	Sources          []string               `json:"sources,omitempty"`
	Audience         string                 `json:"audience,omitempty"`
	AllowedTeams     []string               `json:"allowed_teams,omitempty"`
	AllowedTeamNames []string               `json:"allowed_team_names,omitempty"`
	Access           brainrepo.AccessResult `json:"access"`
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
	if ok, reason := brainViewerPanelClaimsAllowed(r, claims); !ok {
		log.Printf("[BRAIN_REPO] event=viewer_panel_refused surface=http method=%s person=%s reason=%s", r.Method, logUsernameForUserID(claims.UserID), reason)
		externalError(w, http.StatusForbidden, "FORBIDDEN", "Brain panel endpoints require a signed-in viewer session; agents must use brain_repos or brain_search tools.")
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
		if ok, reason := brainWorkspaceAccessibleForCaller(r.Context(), claims, workspace); !ok {
			log.Printf("[BRAIN_REPO] event=workspace_refused surface=http method=GET person=%s reason=%s", logUsernameForUserID(person), reason)
			externalError(w, http.StatusForbidden, "FORBIDDEN", "You do not have access to this project's Brain sources.")
			return
		}
		mgr, err := brainRepoManager()
		if err != nil {
			externalError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
			return
		}
		effective := effectiveBrainReposWithPersonal(r.Context(), person, workspace)
		items, authSources, localFallback := buildBrainRepoUIItemsForCaller(r.Context(), mgr, person, workspace, effective)
		knowledgebaseWriteJSON(w, map[string]any{
			"repos":               items,
			"can_manage":          crewProjectOwnedByCallerStrict(person, workspace),
			"can_manage_personal": true,
			"github_connected":    localFallback || len(authSources) > 0,
			"auth_sources":        authSources,
		})

	case http.MethodPost:
		var req struct {
			WorkspacePath string `json:"workspace_path"`
			Action        string `json:"action"`      // add | remove | sync
			Scope         string `json:"scope"`       // project (default) | personal
			Repo          string `json:"repo"`
			Description   string `json:"description"` // optional for personal add
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid request body.")
			return
		}
		scope := strings.ToLower(strings.TrimSpace(req.Scope))
		if scope == "" {
			scope = brainSourceProject
		}
		if scope != brainSourceProject && scope != brainSourcePersonal {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "scope must be project or personal.")
			return
		}
		workspace := strings.TrimSpace(req.WorkspacePath)
		if workspace == "" && scope != brainSourcePersonal {
			externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "workspace_path is required.")
			return
		}
		if workspace != "" {
			if ok, reason := brainWorkspaceAccessibleForCaller(r.Context(), claims, workspace); !ok {
				log.Printf("[BRAIN_REPO] event=workspace_refused surface=http method=POST person=%s reason=%s", logUsernameForUserID(person), reason)
				externalError(w, http.StatusForbidden, "FORBIDDEN", "You do not have access to this project's Brain sources.")
				return
			}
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

		switch strings.TrimSpace(req.Action) {
		case "add":
			if scope == brainSourcePersonal {
				tok, acc := resolveBrainRepoAuth(r.Context(), person, workspace, slug)
				if !acc.Pull {
					externalError(w, http.StatusForbidden, "FORBIDDEN", fmt.Sprintf("Your GitHub account cannot access %s (%s).", slug, acc.Reason))
					return
				}
				updated, norm, err := addPersonalBrainRepo(person, slug, req.Description)
				if err != nil {
					externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
					return
				}
				st, syncErr := mgr.Sync(r.Context(), norm, tok, true)
				if syncErr != nil {
					log.Printf("[BRAIN_REPO] event=personal_add_initial_sync_failed person=%s reason=%s", logUsernameForUserID(person), brainSyncFailureReason(syncErr))
				}
				knowledgebaseWriteJSON(w, map[string]any{
					"scope":          brainSourcePersonal,
					"repos":          personalBrainRepoSlugs(updated),
					"personal_repos": personalBrainRepoSlugs(updated),
					"status":         st,
					"synced":         syncErr == nil,
				})
				return
			}
			_, updated, st, synced, opErr := addProjectBrainRepoForCaller(r.Context(), mgr, person, workspace, slug, "add_initial_sync_failed")
			if opErr != nil {
				externalError(w, opErr.status, opErr.code, opErr.msg)
				return
			}
			knowledgebaseWriteJSON(w, map[string]any{
				"scope":  brainSourceProject,
				"repos":  updated,
				"status": st,
				"synced": synced,
			})

		case "remove":
			if scope == brainSourcePersonal {
				updated, _, _, err := removePersonalBrainRepo(person, slug)
				if err != nil {
					externalError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
					return
				}
				knowledgebaseWriteJSON(w, map[string]any{
					"scope":          brainSourcePersonal,
					"repos":          personalBrainRepoSlugs(updated),
					"personal_repos": personalBrainRepoSlugs(updated),
				})
				return
			}
			_, updated, opErr := removeProjectBrainRepoForCaller(r.Context(), person, workspace, slug)
			if opErr != nil {
				externalError(w, opErr.status, opErr.code, opErr.msg)
				return
			}
			knowledgebaseWriteJSON(w, map[string]any{"scope": brainSourceProject, "repos": updated})

		case "sync":
			effective := effectiveBrainReposWithPersonal(r.Context(), person, workspace)
			st, opErr := syncAdmittedBrainRepoForCaller(r.Context(), mgr, "http", person, workspace, effective, slug)
			if opErr != nil {
				externalError(w, opErr.status, opErr.code, opErr.msg)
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
	if ok, reason := brainViewerPanelClaimsAllowed(r, claims); !ok {
		log.Printf("[BRAIN_REPO] event=viewer_panel_refused surface=http method=POST_SEARCH person=%s reason=%s", logUsernameForUserID(claims.UserID), reason)
		externalError(w, http.StatusForbidden, "FORBIDDEN", "Brain panel search requires a signed-in viewer session; agents must use brain_search.")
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
	workspace := strings.TrimSpace(req.WorkspacePath)
	if workspace != "" {
		if ok, reason := brainWorkspaceAccessibleForCaller(r.Context(), claims, workspace); !ok {
			log.Printf("[BRAIN_REPO] event=workspace_refused surface=http method=POST_SEARCH person=%s reason=%s", logUsernameForUserID(claims.UserID), reason)
			externalError(w, http.StatusForbidden, "FORBIDDEN", "You do not have access to this project's Brain sources.")
			return
		}
	}
	effective := effectiveBrainReposWithPersonal(r.Context(), claims.UserID, workspace)
	payload, opErr := searchEffectiveBrainReposForCaller(r.Context(), "http", claims.UserID, workspace, effective, req.Query, req.Repo, req.Limit)
	if opErr != nil {
		externalError(w, opErr.status, opErr.code, opErr.msg)
		return
	}
	knowledgebaseWriteJSON(w, payload)
}

func brainReposConfigKey(workspace string) string {
	return strings.Join(effectiveBrainRepoSlugs(effectiveBrainRepos(context.Background(), "", workspace)), ",")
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

// externalBrainReposDefinition registers brain_repos in the external MCP / CLI bridge catalog
// so Claude Code, Codex, AGY, and MCP chats can list, attach, remove, and sync project Knowledge Bases.
func externalBrainReposDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(toolBrainRepos, "List, attach, detach, or sync GitHub Knowledge Base (Brain) repositories for this project. Works standalone on Mac (using local gh/SSH) and automatically includes inherited Organization and Team repos when connected.", true, false, map[string]any{
		"crew_id": externalString("Project ID."),
		"action": map[string]any{
			"type":        "string",
			"enum":        []any{"list", "add", "remove", "sync"},
			"description": "list: show effective repos across Organization/Team/Project with clone paths and FTS5 index status; add: attach owner/repo to this project and sync; remove: detach a project-level repo; sync: force-pull and re-index now.",
		},
		"repo": externalString("GitHub repository (owner/repo or https://github.com/owner/repo). Required for add, remove, and sync."),
	}, "crew_id", "action")
}

func (api *StreamingAPI) externalBrainReposCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !activeMCPPerson(claims.UserID) {
		externalError(w, http.StatusForbidden, "forbidden", "An active AgentWorks account is required.")
		return
	}
	crewID := externalArg(args, "crew_id")
	action := strings.ToLower(strings.TrimSpace(externalArg(args, "action")))
	if crewID == "" {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "crew_id is required.")
		return
	}
	if action == "add" || action == "remove" {
		if status, message := externalCrewAuthorGate(claims); status != 0 {
			externalError(w, status, "forbidden", message)
			return
		}
		if token := claims.AccessToken; token != nil && (!token.Allows("crews:write") || !token.AllowsCrew(crewID)) {
			externalError(w, http.StatusForbidden, "insufficient_scope", "This connection cannot edit this project.")
			return
		}
	} else if token := claims.AccessToken; token != nil && (!token.Allows("crews:read") || !token.AllowsCrew(crewID)) {
		externalError(w, http.StatusForbidden, "insufficient_scope", "This connection cannot read this project.")
		return
	}
	crew, _, _, ok := api.externalCrewResolve(r.Context(), claims, crewID)
	if !ok {
		externalError(w, http.StatusNotFound, "not_found", "Project not found or not allowed.")
		return
	}
	workspace := strings.TrimSpace(crew.Binding.WorkspacePath)
	person := claims.UserID

	mgr, err := brainRepoManager()
	if err != nil {
		externalError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	rawRepo := externalArg(args, "repo")
	scope := strings.ToLower(strings.TrimSpace(externalArg(args, "scope")))
	if scope == brainSourcePersonal {
		log.Printf("[BRAIN_REPO] event=personal_refused surface=external_tool action=%s person=%s reason=external_surface_unverified", action, logUsernameForUserID(person))
		externalError(w, http.StatusForbidden, "forbidden", "Personal Brain sources can only be managed in a private chat or directly in the Brain panel.")
		return
	}

	switch action {
	case "list":
		effective := effectiveBrainRepos(r.Context(), person, workspace)
		items, authSources, localFallback := buildBrainRepoUIItemsForCaller(r.Context(), mgr, person, workspace, effective)
		externalJSON(w, map[string]any{
			"repos":               items,
			"can_manage":          crewProjectOwnedByCallerStrict(person, workspace),
			"can_manage_personal": false,
			"personal_included":   false,
			"github_connected":    localFallback || len(authSources) > 0,
			"auth_sources":        authSources,
		})

	case "add":
		slug, updated, st, synced, opErr := addProjectBrainRepoForCaller(r.Context(), mgr, person, workspace, rawRepo, "external_add_initial_sync_failed")
		if opErr != nil {
			externalError(w, opErr.status, strings.ToLower(opErr.code), opErr.msg)
			return
		}
		externalJSON(w, map[string]any{
			"repo":   slug,
			"repos":  updated,
			"status": st,
			"synced": synced,
		})

	case "remove":
		slug, updated, opErr := removeProjectBrainRepoForCaller(r.Context(), person, workspace, rawRepo)
		if opErr != nil {
			externalError(w, opErr.status, strings.ToLower(opErr.code), opErr.msg)
			return
		}
		externalJSON(w, map[string]any{"removed": slug, "repos": updated})

	case "sync":
		effective := effectiveBrainRepos(r.Context(), person, workspace)
		st, opErr := syncAdmittedBrainRepoForCaller(r.Context(), mgr, "external_tool", person, workspace, effective, rawRepo)
		if opErr != nil {
			externalError(w, opErr.status, strings.ToLower(opErr.code), opErr.msg)
			return
		}
		externalJSON(w, map[string]any{"status": st})

	default:
		externalError(w, http.StatusBadRequest, "invalid_arguments", "action must be list, add, remove, or sync.")
	}
}

// externalBrainSearchDefinition registers brain_search in the external MCP / CLI bridge catalog.
func externalBrainSearchDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(toolBrainSearch, "Search attached GitHub Knowledge Base repositories (Organization, Team, Project) using SQLite FTS5 full-text search. Returns ranked file paths (including local mirror paths you can read directly or search with rg) and snippets. Cite matches as [Title](#brain/owner/repo/relative/path) (repo-relative path segments URL-encoded) in answers; never use personal excerpts in shared replies or Team proposals.", false, false, map[string]any{
		"crew_id": externalString("Project ID."),
		"query":   externalString("Search query (keywords or natural-language question)."),
		"repo":    externalString("Optional owner/repo filter to restrict search to one attached Knowledge Base repo."),
		"limit":   externalInteger(1, 30),
	}, "crew_id", "query")
}

func (api *StreamingAPI) externalBrainSearchCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !activeMCPPerson(claims.UserID) {
		externalError(w, http.StatusForbidden, "forbidden", "An active AgentWorks account is required.")
		return
	}
	crewID := externalArg(args, "crew_id")
	if crewID == "" {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "crew_id is required.")
		return
	}
	if token := claims.AccessToken; token != nil && (!token.Allows("crews:read") || !token.AllowsCrew(crewID)) {
		externalError(w, http.StatusForbidden, "insufficient_scope", "This connection cannot read this project.")
		return
	}
	crew, _, _, ok := api.externalCrewResolve(r.Context(), claims, crewID)
	if !ok {
		externalError(w, http.StatusNotFound, "not_found", "Project not found or not allowed.")
		return
	}
	workspace := strings.TrimSpace(crew.Binding.WorkspacePath)
	person := claims.UserID
	query := strings.TrimSpace(externalArg(args, "query"))
	if query == "" {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "query is required.")
		return
	}
	limit := 10
	if rawLimit, ok := args["limit"].(float64); ok && rawLimit > 0 {
		limit = int(rawLimit)
	}
	effective := effectiveBrainRepos(r.Context(), person, workspace)
	payload, opErr := searchEffectiveBrainReposForCaller(r.Context(), "external_tool", person, workspace, effective, query, externalArg(args, "repo"), limit)
	if opErr != nil {
		externalError(w, opErr.status, strings.ToLower(opErr.code), opErr.msg)
		return
	}
	externalJSON(w, payload)
}

// authorizedBrainMirrorReadPaths returns the existing local `<owner>__<repo>/repo` directories
// for Knowledge Base repositories attached to this workspace that the caller has GitHub read
// access to. Used by CLI sandbox policies (Landlock / Seatbelt) so native tools (ls, rg, Read)
// can read authorized Knowledge Base mirrors read-only without exposing index.sqlite or other
// users' repositories.
func authorizedBrainMirrorReadPaths(ctx context.Context, personID, workspace string) (paths []string, skipped int) {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return nil, 0
	}
	effective := effectiveBrainRepos(ctx, personID, workspace)
	if len(effective) == 0 {
		return nil, 0
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	allowed, skippedList, _ := authorizeBrainReposForCaller(checkCtx, personID, workspace, effectiveBrainRepoSlugs(effective))
	if len(allowed) == 0 {
		return nil, len(skippedList)
	}
	mgr, err := brainRepoManager()
	if err != nil {
		return nil, len(skippedList)
	}
	for _, slug := range allowed {
		st, err := mgr.Status(slug)
		if err != nil || !st.Synced || strings.TrimSpace(st.LocalPath) == "" {
			continue
		}
		clean := filepath.Clean(st.LocalPath)
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			paths = append(paths, clean)
		}
	}
	return paths, len(skippedList)
}

var brainBgSyncState struct {
	mu       sync.Mutex
	inFlight map[string]bool
	ctx      context.Context
	cancel   context.CancelFunc
}

func cancelBrainBackgroundSyncs() {
	brainBgSyncState.mu.Lock()
	cancel := brainBgSyncState.cancel
	brainBgSyncState.cancel = nil
	brainBgSyncState.ctx = nil
	brainBgSyncState.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// triggerBrainMirrorBackgroundSync kicks off a deduplicated, shutdown-aware non-blocking background
// refresh of each caller-authorized Knowledge Base mirror attached to this workspace. Manager.Sync
// enforces a per-repo 60s cooldown, so steady turns are a fast no-op while native filesystem reads
// (ls/rg/Read) stay fresh even when brain_search is never called.
func triggerBrainMirrorBackgroundSync(personID, workspace string) {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" || serverShuttingDown.Load() {
		return
	}
	effective := effectiveBrainRepos(context.Background(), personID, workspace)
	if len(effective) == 0 {
		return
	}
	dedupKey := strings.TrimSpace(personID) + "|" + canonicalCrewWorkspaceRoot(workspace)
	brainBgSyncState.mu.Lock()
	if brainBgSyncState.inFlight == nil {
		brainBgSyncState.inFlight = make(map[string]bool)
	}
	if brainBgSyncState.inFlight[dedupKey] {
		brainBgSyncState.mu.Unlock()
		return
	}
	brainBgSyncState.inFlight[dedupKey] = true
	baseCtx := brainBgSyncState.ctx
	if baseCtx == nil {
		baseCtx, brainBgSyncState.cancel = context.WithCancel(context.Background())
		brainBgSyncState.ctx = baseCtx
	}
	brainBgSyncState.mu.Unlock()

	slugs := effectiveBrainRepoSlugs(effective)
	go func() {
		defer func() {
			brainBgSyncState.mu.Lock()
			delete(brainBgSyncState.inFlight, dedupKey)
			brainBgSyncState.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(baseCtx, 45*time.Second)
		defer cancel()
		allowed, _, tokensByRepo := authorizeBrainReposForCaller(ctx, personID, workspace, slugs)
		if len(allowed) == 0 {
			return
		}
		mgr, err := brainRepoManager()
		if err != nil {
			return
		}
		for _, slug := range allowed {
			if ctx.Err() != nil {
				return
			}
			if _, err := mgr.Sync(ctx, slug, tokensByRepo[strings.ToLower(slug)], false); err != nil {
				log.Printf("[BRAIN_REPO] event=bg_sync_failed repo=%s person=%s reason=%s", slug, logUsernameForUserID(personID), brainSyncFailureReason(err))
			}
		}
	}()
}
