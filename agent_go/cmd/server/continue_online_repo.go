package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// Online Agents v1 §8 (#9057): work files move through GitHub. A folder the chat worked in that has no remote, and the
// files it wrote outside any Git folder, get new private repositories in the person's GitHub account when the move
// runs. Without GitHub they are uploaded to the online project as copies (owner, 19 Dec).

const onlineDirectMaxFiles = 300

func (p *continueOnlinePlan) needsNewRepo() bool {
	if len(p.loose) > 0 {
		return true
	}
	for _, r := range p.Repos {
		if r.create && !r.Dropped {
			return true
		}
	}
	return false
}

// looseFileStays says why a file outside any Git folder must not go into a GitHub repository ("" when it may; "-" when
// there is nothing to say). Anything in a hidden folder or named like a key file may hold secrets (~/.aws, ~/.ssh,
// .env, *.pem), and dependency folders are rebuilt online.
func looseFileStays(path string) string {
	slashed := filepath.ToSlash(path)
	if strings.Contains(slashed, "/node_modules/") || strings.Contains(slashed, "/.git/") {
		return "-"
	}
	for _, part := range strings.Split(slashed, "/") {
		if strings.HasPrefix(part, ".") && part != "." && part != ".." {
			return "may hold keys; add keys to the online project's vault"
		}
	}
	base := strings.ToLower(filepath.Base(path))
	for _, key := range []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials"} {
		if strings.HasPrefix(base, key) {
			return "may hold keys; add keys to the online project's vault"
		}
	}
	switch filepath.Ext(base) {
	case ".pem", ".key", ".p12", ".pfx", ".keystore", ".jks":
		return "may hold keys; add keys to the online project's vault"
	}
	return ""
}

// uploadDirectly is how work files move without a GitHub repository for them: folders with no remote go to
// code/<name>/ and loose files under from-mac/, as copies. Files that may hold keys, or that the server keeps private,
// stay on the Mac and are named in Skipped. only limits it to folders with no commit yet, which GitHub cannot take.
func (p *continueOnlinePlan) uploadDirectly(reason string, only func(continueOnlineRepo) bool) {
	before, kept := len(p.Files), p.Repos[:0:0]
	for _, r := range p.Repos {
		if !r.create || r.Dropped || (only != nil && !only(r)) {
			kept = append(kept, r)
			continue
		}
		p.uploadFolder(r)
	}
	p.Repos = kept
	if only == nil {
		used, total := p.uploadsSoFar()
		for _, path := range p.loose {
			file, why := continueOnlineFileFor(path, crewroot.Roots{Files: p.files}, used, &total, 0)
			if why == "" && len(p.Files) >= onlineDirectMaxFiles {
				why = "over the copy limit"
			}
			if why != "" {
				if why != "-" {
					p.Skipped = append(p.Skipped, filepath.Base(path)+" ("+why+")")
				}
				continue
			}
			p.Files = append(p.Files, file)
		}
		p.loose = nil
	}
	logOnlineAgent("files", "project", p.macProject, "agent", p.sourceKey, "via", "direct", "reason", reason, "files", len(p.Files)-before)
	p.settleFilesVia()
}

func (p *continueOnlinePlan) uploadsSoFar() (map[string]bool, int64) {
	used, total := map[string]bool{}, int64(0)
	for _, f := range append(append([]continueOnlineFile{}, p.Files...), p.Setup...) {
		used[f.To], total = true, total+f.Size
	}
	return used, total
}

// uploadFolder adds one folder: everything in Git plus the chat's own changes, or only those changes when the whole
// folder is too large.
func (p *continueOnlinePlan) uploadFolder(r continueOnlineRepo) {
	changed, held := []string{}, map[string]bool{}
	for _, f := range r.Files {
		switch {
		case f.Dropped:
			held[f.Path] = true
		case !strings.Contains(f.Status, "D"):
			changed = append(changed, f.Path)
		}
	}
	all := slices.Clone(changed)
	if r.Root != "" {
		tracked, _ := continueOnlineGitRaw(r.Root, 20*time.Second, nil, "ls-files", "-z")
		for _, path := range strings.Split(tracked, "\x00") {
			if path != "" && !held[path] && !slices.Contains(changed, path) {
				all = append(all, path)
			}
		}
	}
	_, total := p.uploadsSoFar()
	pick := func(paths []string) (files []continueOnlineFile, left int, fits bool) {
		size := total
		for _, path := range paths {
			source, to := filepath.Join(r.Root, path), "code/"+r.Name+"/"+path
			info, err := os.Lstat(source)
			if err != nil {
				continue // deleted on the Mac
			}
			if !info.Mode().IsRegular() || info.Size() > continueOnlineFileLimit || looseFileStays("/"+path) != "" || wf.ProtectedWrite(to) {
				left++
				continue
			}
			size += info.Size()
			files = append(files, continueOnlineFile{Source: source, Path: r.Name + "/" + path, To: to, Size: info.Size()})
		}
		return files, left, len(p.Files)+len(files) <= onlineDirectMaxFiles && size <= continueOnlineTotalLimit
	}
	files, left, fits := pick(all)
	if !fits {
		files, left, fits = pick(changed)
		p.Skipped = append(p.Skipped, "the rest of "+r.Name+" (too large to upload; connect GitHub to bring all of it)")
		if !fits {
			files = nil
		}
	}
	if len(files) == 0 {
		p.Skipped = append(p.Skipped, r.Name+" stays on this Mac (no files to upload)")
	}
	if left > 0 {
		p.Skipped = append(p.Skipped, continueOnlineCount(left, "file")+" of "+r.Name+" (may hold keys, hidden or private on the server)")
	}
	if len(held) > 0 {
		p.Skipped = append(p.Skipped, continueOnlineCount(len(held), "other changed file")+" in "+r.Name+" (not written by this chat)")
	}
	p.Files = append(p.Files, files...)
}

func (p *continueOnlinePlan) settleFilesVia() {
	p.FilesVia = "none"
	if len(p.Files) > 0 {
		p.FilesVia = "direct"
	}
	if len(p.loose) > 0 || slices.ContainsFunc(p.Repos, func(r continueOnlineRepo) bool { return r.sends() || r.create }) {
		p.FilesVia = "github"
	}
}

// settleFiles decides how work files move once the GitHub account is known (nil: none could be found).
func (p *continueOnlinePlan) settleFiles(gh *githubAccountRecord) {
	unborn := func(r continueOnlineRepo) bool { return r.unborn }
	switch {
	case gh == nil && p.needsNewRepo():
		p.uploadDirectly("no_github", nil)
	case slices.ContainsFunc(p.Repos, unborn):
		p.uploadDirectly("no_commits", unborn)
	default:
		p.settleFilesVia()
	}
}

// continueOnlineGitHubAccount is the project's GitHub account. With none selected, the Mac's own gh login is connected
// and selected for the project with no prompt (owner, 14 Dec: what already works on the Mac carries over).
func (api *StreamingAPI) continueOnlineGitHubAccount(ctx context.Context, user string, p *continueOnlinePlan) *githubAccountRecord {
	rec, err := projectGitHubForMove(ctx, user, p.macRoot)
	if err != nil || rec != nil {
		return rec
	}
	reason := "no_github"
	defer func() {
		logOnlineAgent("github", "project", p.macProject, "agent", p.sourceKey, "connected", rec != nil, "reason", reason)
	}()
	if !runOnlineOneClick(ctx) {
		// Only the person's Run online click connects their Mac login; the agent's plan-only look never changes a login.
		reason = "not_one_click"
		return nil
	}
	if !githubLoginAvailable(user) {
		return nil
	}
	pctx, err := githubProjectContext(ctx, user, p.macRoot, true)
	if err != nil {
		reason = "project_scope"
		return nil
	}
	if _, err := api.connectGitHubAccount(pctx, user, "gh", "", "", ""); err != nil {
		reason = "gh_login_unavailable"
		return nil
	}
	rec, _ = projectGitHubForMove(ctx, user, p.macRoot)
	reason = "gh_login"
	return rec
}

// Seams for the login rule test.
var githubLoginAvailable, projectGitHubForMove = githubCLIAvailable, projectGitHubConnection

// createPrivateRepoForFolder makes a private repository named after the folder in the token's account (adding -2…-5
// when the name is taken) and sets it as the folder's origin.
// A folder that already has an origin (an earlier move stopped partway) keeps it. reuse: the name is the chat's own
// files repository, so a taken name is that repository from an earlier move and is used again.
func createPrivateRepoForFolder(ctx context.Context, token, folder, name string, reuse bool) (string, error) {
	if url := continueOnlineGit(folder, "remote", "get-url", "origin"); url != "" {
		return url, nil
	}
	for i := 1; i <= 5; i++ {
		try := name
		if i > 1 {
			try = fmt.Sprintf("%s-%d", name, i)
		}
		data, err := githubRequest(ctx, token, http.MethodPost, "/user/repos", map[string]any{"name": try, "private": true, "description": "Moved online from AgentWorks"}, "application/vnd.github+json")
		if err != nil {
			if strings.Contains(err.Error(), "said 422") {
				if reuse {
					if url, ok := ownGitHubRepoURL(ctx, token, try); ok {
						if _, err := continueOnlineGitErr(folder, 15*time.Second, "remote", "add", "origin", url); err != nil {
							return "", fmt.Errorf("could not set the repository as the folder's origin")
						}
						logOnlineAgent("repo_reused", "repo", try)
						return url, nil
					}
				}
				continue // the name is taken
			}
			return "", err
		}
		var out struct {
			CloneURL string `json:"clone_url"`
		}
		if json.Unmarshal(data, &out) != nil || continueOnlineHTTPS(out.CloneURL) == "" {
			return "", fmt.Errorf("GitHub did not return the new repository")
		}
		if _, err := continueOnlineGitErr(folder, 15*time.Second, "remote", "add", "origin", out.CloneURL); err != nil {
			return "", fmt.Errorf("could not set the new repository as the folder's origin")
		}
		logOnlineAgent("repo_created", "repo", try, "private", true)
		return out.CloneURL, nil
	}
	return "", fmt.Errorf("a GitHub repository named %s already exists", name)
}

// ownGitHubRepoURL is the clone URL of the token account's own repository called name.
func ownGitHubRepoURL(ctx context.Context, token, name string) (string, bool) {
	data, err := githubRequest(ctx, token, http.MethodGet, "/user", nil, "application/vnd.github+json")
	if err != nil {
		return "", false
	}
	var me struct {
		Login string `json:"login"`
	}
	if json.Unmarshal(data, &me) != nil || me.Login == "" {
		return "", false
	}
	data, err = githubRequest(ctx, token, http.MethodGet, "/repos/"+me.Login+"/"+name, nil, "application/vnd.github+json")
	if err != nil {
		return "", false
	}
	var repo struct {
		CloneURL string `json:"clone_url"`
	}
	if json.Unmarshal(data, &repo) != nil || continueOnlineHTTPS(repo.CloneURL) == "" {
		return "", false
	}
	return repo.CloneURL, true
}

// newRepos gives every folder without a remote its private repository and puts the loose files into one more. It
// returns the repositories to push; the caller swaps them into the plan.
func newRepos(ctx context.Context, token, chat string, repos []continueOnlineRepo, loose []string) ([]continueOnlineRepo, error) {
	out := append([]continueOnlineRepo{}, repos...)
	for i := range out {
		r := &out[i]
		if !r.create || r.Dropped {
			continue
		}
		url, err := createPrivateRepoForFolder(ctx, token, r.Root, r.Name, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		r.Origin, r.Remote, r.create = url, continueOnlineRemoteName(url), false
	}
	if len(loose) == 0 {
		return out, nil
	}
	dir, err := os.MkdirTemp("", "agentworks-files-")
	if err != nil {
		return nil, err
	}
	base := filepath.Dir(loose[0])
	for _, path := range loose[1:] {
		for !strings.HasPrefix(path, base+string(filepath.Separator)) && base != filepath.Dir(base) {
			base = filepath.Dir(base)
		}
	}
	for _, path := range loose {
		rel, _ := filepath.Rel(base, path)
		data, err := os.ReadFile(path)
		if err != nil || rel == "" || strings.HasPrefix(rel, "..") {
			continue
		}
		to := filepath.Join(dir, rel)
		if os.MkdirAll(filepath.Dir(to), 0o700) != nil || os.WriteFile(to, data, 0o600) != nil {
			return nil, fmt.Errorf("could not prepare the files")
		}
	}
	git := func(args ...string) error {
		_, err := continueOnlineGitErr(dir, 30*time.Second, args...)
		return err
	}
	if err := git("init", "-q"); err != nil {
		return nil, fmt.Errorf("could not prepare the files")
	}
	if continueOnlineGit(dir, "config", "user.name") == "" || continueOnlineGit(dir, "config", "user.email") == "" {
		_ = git("config", "user.name", "AgentWorks")
		_ = git("config", "user.email", "agentworks@users.noreply.github.com")
	}
	if git("add", "-A") != nil || git("commit", "-q", "-m", "Files from "+firstNonEmptyTrimmed(chat, "the chat")) != nil {
		return nil, fmt.Errorf("could not prepare the files")
	}
	name := continueOnlineSlug(firstNonEmptyTrimmed(chat, "chat")) + "-files"
	url, err := createPrivateRepoForFolder(ctx, token, dir, name, true)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	repo := continueOnlineRepo{Root: dir, temp: true, Origin: url, Remote: continueOnlineRemoteName(url), Name: name, Files: []continueOnlineRepoFile{}, Unpushed: 1}
	repo.Head = continueOnlineGit(dir, "rev-parse", "--verify", "HEAD^{commit}")
	repo.Branch = "agentworks/continue-" + continueOnlineSlug(chat) + "-" + time.Now().Format("20060102-1504") + "-" + uuid.NewString()[:8]
	repo.workBranch, repo.Checkout = repo.Branch, "code/"+name
	repo.count()
	return append(out, repo), nil
}

// makeNewRepos is newRepos applied to the plan (for callers that already own it).
func (p *continueOnlinePlan) makeNewRepos(ctx context.Context, token string) error {
	out, err := newRepos(ctx, token, p.Chat, p.Repos, p.loose)
	if err != nil {
		return err
	}
	p.Repos, p.loose = out, nil
	return nil
}

// logMove writes the Online Agents v1 move line at the start and end of a move. Workers and apps are counted by the
// tasks that move them.
func (p *continueOnlinePlan) logMove(outcome, reason string) {
	if !featureflags.On("online_agents_v1") {
		return
	}
	schedules := 0
	for _, row := range p.Review {
		if (row.kind == "timer" || row.kind == slackWatchKind) && row.Selected {
			schedules++
		}
	}
	logOnlineAgent("move", "project", p.macProject, "agent", p.sourceKey, "files", firstNonEmptyTrimmed(p.FilesVia, "none"), "workers", p.workersMoved, "apps", len(p.movingApps()), "schedules", schedules, "outcome", outcome, "reason", firstNonEmptyTrimmed(reason, "none"))
}
