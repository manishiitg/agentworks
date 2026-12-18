package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Online Agents v1 §8 (#9057): work files move only through GitHub. A folder the chat worked in that has no remote,
// and the files it wrote outside any Git folder, get new private repositories in the person's GitHub account when the
// move runs. Without GitHub only the work files stay behind; everything else still moves.

const noGitHubNotice = "Connect GitHub to bring files. Everything else still moves."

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

// settleFiles decides how work files move once the GitHub account is known (nil: none could be found).
func (p *continueOnlinePlan) settleFiles(gh *githubAccountRecord) {
	if gh == nil && p.needsNewRepo() {
		kept := p.Repos[:0]
		for _, r := range p.Repos {
			if r.create {
				p.Skipped = append(p.Skipped, r.Name+" stays on this Mac (no GitHub)")
				continue
			}
			kept = append(kept, r)
		}
		p.Repos = kept
		if len(p.loose) > 0 {
			p.Skipped = append(p.Skipped, continueOnlineCount(len(p.loose), "file")+" outside a Git folder stay on this Mac (no GitHub)")
			p.loose = nil
		}
		p.Notices = append(p.Notices, noGitHubNotice)
	}
	p.FilesVia = "none"
	if len(p.Repos) > 0 || len(p.loose) > 0 {
		p.FilesVia = "github"
	}
}

// continueOnlineGitHubAccount is the project's GitHub account. With none selected, the Mac's own gh login is connected
// and selected for the project with no prompt (owner, 14 Dec: what already works on the Mac carries over).
func (api *StreamingAPI) continueOnlineGitHubAccount(ctx context.Context, user string, p *continueOnlinePlan) *githubAccountRecord {
	rec, err := projectGitHubConnection(ctx, user, p.macRoot)
	if err != nil || rec != nil {
		return rec
	}
	reason := "no_github"
	defer func() {
		logOnlineAgent("github", "project", p.macProject, "agent", p.sourceKey, "connected", rec != nil, "reason", reason)
	}()
	if !githubCLIAvailable(user) {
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
	rec, _ = projectGitHubConnection(ctx, user, p.macRoot)
	reason = "gh_login"
	return rec
}

// createPrivateRepoForFolder makes a private repository named after the folder in the token's account (adding -2…-5
// when the name is taken) and sets it as the folder's origin.
func createPrivateRepoForFolder(ctx context.Context, token, folder, name string) (string, error) {
	for i := 1; i <= 5; i++ {
		try := name
		if i > 1 {
			try = fmt.Sprintf("%s-%d", name, i)
		}
		data, err := githubRequest(ctx, token, http.MethodPost, "/user/repos", map[string]any{"name": try, "private": true, "description": "Moved online from AgentWorks"}, "application/vnd.github+json")
		if err != nil {
			if strings.Contains(err.Error(), "said 422") {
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

// newRepos gives every folder without a remote its private repository and puts the loose files into one more. It
// returns the repositories to push; the caller swaps them into the plan.
func newRepos(ctx context.Context, token, chat string, repos []continueOnlineRepo, loose []string) ([]continueOnlineRepo, error) {
	out := append([]continueOnlineRepo{}, repos...)
	for i := range out {
		r := &out[i]
		if !r.create || r.Dropped {
			continue
		}
		url, err := createPrivateRepoForFolder(ctx, token, r.Root, r.Name)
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
	url, err := createPrivateRepoForFolder(ctx, token, dir, name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	repo := continueOnlineRepo{Root: dir, Origin: url, Remote: continueOnlineRemoteName(url), Name: name, Files: []continueOnlineRepoFile{}, Unpushed: 1}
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
