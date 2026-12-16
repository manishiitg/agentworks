package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/internal/filesnapshots"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Branch / PR review (PLAT-746-200): what the current branch adds on top of
// its base, the same view as a pull request's "Files changed":
// git diff <merge-base(base, HEAD)> HEAD. The compare response pins both
// commits, and the per-file diff takes those exact commits, so a refresh in
// between cannot mix two versions.
//
// The default base is the open pull request's target branch, else the repo's
// default branch (origin/HEAD, then main, then master). The branch's own
// upstream (origin/<same branch>) is never consulted: comparing with it would
// hide everything already pushed.

// workspaceGitRefRe accepts plain branch names (main, origin/main, feature/x);
// option-like or revision-expression input is refused before git sees it.
var workspaceGitRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

type workspaceGitBranchFile = apicontract.GitBranchFile
type workspaceGitPullRequest = apicontract.GitPullRequestRef
type workspaceGitBranchCompare = apicontract.GitBranchCompare

func workspaceGitOutput(ctx context.Context, dir string, args ...string) (string, bool) {
	out, err := workspaceGitCommand(ctx, dir, args...).Output()
	return strings.TrimSpace(string(out)), err == nil
}

// workspaceGitResolveRef returns the commit a branch name points at ("" when
// the name is invalid or unknown).
func workspaceGitResolveRef(ctx context.Context, dir, ref string) string {
	if !workspaceGitRefRe.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".lock") {
		return ""
	}
	sha, ok := workspaceGitOutput(ctx, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if !ok || !workspaceGitCommitRe.MatchString(sha) {
		return ""
	}
	return sha
}

// workspaceGitDefaultBase picks the base: the pull request's target, else the
// default branch. It never returns the checked-out branch itself, and the
// branch's upstream is not a candidate.
func workspaceGitDefaultBase(ctx context.Context, dir, branch string, pr *workspaceGitPullRequest) (string, string) {
	patterns := []string{
		"refs/remotes/origin/HEAD",
		"refs/remotes/origin/main",
		"refs/heads/main",
		"refs/remotes/origin/master",
		"refs/heads/master",
	}
	prBase := ""
	if pr != nil && pr.Base != "" && workspaceGitRefRe.MatchString(pr.Base) && !strings.Contains(pr.Base, "..") && !strings.HasSuffix(pr.Base, ".lock") {
		prBase = pr.Base
		patterns = append([]string{"refs/remotes/origin/" + prBase, "refs/heads/" + prBase}, patterns...)
	}
	args := append([]string{"for-each-ref", "--format=%(refname)\t%(objectname)\t%(symref:short)"}, patterns...)
	if raw, ok := workspaceGitOutput(ctx, dir, args...); ok {
		byShort := map[string]string{}
		originHead := ""
		for _, line := range strings.Split(raw, "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 3)
			if len(parts) < 2 {
				continue
			}
			refname, sha := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			symref := ""
			if len(parts) == 3 {
				symref = strings.TrimSpace(parts[2])
			}
			if !workspaceGitCommitRe.MatchString(sha) {
				continue
			}
			if refname == "refs/remotes/origin/HEAD" && symref != "" && workspaceGitRefRe.MatchString(symref) {
				originHead = symref
				byShort[symref] = sha
				continue
			}
			if rest, ok := strings.CutPrefix(refname, "refs/remotes/"); ok {
				byShort[rest] = sha
			} else if rest, ok := strings.CutPrefix(refname, "refs/heads/"); ok {
				byShort[rest] = sha
			}
		}
		candidates := make([]string, 0, 7)
		if prBase != "" {
			candidates = append(candidates, "origin/"+prBase, prBase)
		}
		if originHead != "" {
			candidates = append(candidates, originHead)
		}
		candidates = append(candidates, "origin/main", "main", "origin/master", "master")
		for _, candidate := range candidates {
			if candidate == branch {
				continue
			}
			if sha := byShort[candidate]; sha != "" {
				return candidate, sha
			}
		}
		return "", ""
	}
	// Fallback if for-each-ref is unavailable.
	candidates := []string{}
	if pr != nil && pr.Base != "" {
		candidates = append(candidates, "origin/"+pr.Base, pr.Base)
	}
	if head, ok := workspaceGitOutput(ctx, dir, "symbolic-ref", "--short", "-q", "refs/remotes/origin/HEAD"); ok && head != "" {
		candidates = append(candidates, head)
	}
	candidates = append(candidates, "origin/main", "main", "origin/master", "master")
	for _, candidate := range candidates {
		if candidate == branch {
			continue
		}
		if sha := workspaceGitResolveRef(ctx, dir, candidate); sha != "" {
			return candidate, sha
		}
	}
	return "", ""
}

// workspaceGitBranchPullRequest finds the open pull request for branch with
// the Crew owner's connected GitHub account (nil when there is none, the repo
// is not on GitHub, or GitHub does not answer).
func workspaceGitBranchPullRequest(ctx context.Context, dir, branch, githubOwner string) *workspaceGitPullRequest {
	if branch == "" || githubOwner == "" {
		return nil
	}
	remote, ok := workspaceGitOutput(ctx, dir, "config", "--get", "remote.origin.url")
	repo := filesnapshots.GitHubRepo(remote)
	if !ok || repo == "" {
		return nil
	}
	rec, _ := projectGitHubConnection(ctx, githubOwner, githubProjectRoot(ctx))
	if rec == nil {
		return nil
	}
	token := githubTokenValue(rec)
	if token == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var prs []struct {
		Number int    `json:"number"`
		URL    string `json:"html_url"`
		Base   struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	q := url.Values{"head": {strings.SplitN(repo, "/", 2)[0] + ":" + branch}, "state": {"open"}, "per_page": {"1"}}
	if !githubGET(ctx, token, "/repos/"+repo+"/pulls?"+q.Encode(), &prs) || len(prs) == 0 {
		return nil
	}
	pr := &workspaceGitPullRequest{Number: prs[0].Number, URL: prs[0].URL}
	if workspaceGitRefRe.MatchString(prs[0].Base.Ref) {
		pr.Base = prs[0].Base.Ref
	}
	if !strings.HasPrefix(pr.URL, "https://github.com/") {
		pr.URL = ""
	}
	return pr
}

// workspaceGitBranchFiles lists the files changed between two commits with
// their added/removed line counts (renames show as a delete and an add).
func workspaceGitBranchFiles(ctx context.Context, dir, base, head string) ([]workspaceGitBranchFile, bool, error) {
	names, err := workspaceGitCommand(ctx, dir, "diff", "--name-status", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", base, head).Output()
	if err != nil {
		return nil, false, err
	}
	numstat, err := workspaceGitCommand(ctx, dir, "diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", base, head).Output()
	if err != nil {
		return nil, false, err
	}
	type counts struct {
		added, removed int
		binary         bool
	}
	lines := map[string]counts{}
	for _, record := range bytes.Split(numstat, []byte{0}) {
		parts := strings.SplitN(string(record), "\t", 3)
		if len(parts) != 3 {
			continue
		}
		added, errA := strconv.Atoi(parts[0])
		removed, errR := strconv.Atoi(parts[1])
		lines[parts[2]] = counts{added, removed, errA != nil || errR != nil}
	}
	files := []workspaceGitBranchFile{}
	fields := bytes.Split(names, []byte{0})
	for i := 0; i+1 < len(fields); i += 2 {
		code, path := string(fields[i]), string(fields[i+1])
		if code == "" || path == "" {
			continue
		}
		if len(files) >= workspaceGitMaxFiles {
			return files, true, nil
		}
		status := "modified"
		switch code[0] {
		case 'A':
			status = "added"
		case 'D':
			status = "deleted"
		}
		c := lines[path]
		files = append(files, workspaceGitBranchFile{Path: path, Status: status, Added: c.added, Removed: c.removed, Binary: c.binary})
	}
	return files, false, nil
}

func serveWorkspaceGitBranchCompare(w http.ResponseWriter, ctx context.Context, repoDir, base, githubOwner string) {
	base = strings.TrimSpace(base)
	if base != "" && (!workspaceGitRefRe.MatchString(base) || strings.Contains(base, "..")) {
		writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid base"})
		return
	}
	result := workspaceGitBranchCompare{Files: []workspaceGitBranchFile{}}
	result.Branch, _ = workspaceGitOutput(ctx, repoDir, "symbolic-ref", "--short", "-q", "HEAD")
	head := workspaceGitResolveRef(ctx, repoDir, "HEAD")
	if head == "" {
		result.Base = base
		result.Note = "This project has no commits yet. Choose Uncommitted to see its changes."
		writeWorkspaceGitJSON(w, http.StatusOK, result)
		return
	}
	result.HeadSHA = head
	result.PR = workspaceGitBranchPullRequest(ctx, repoDir, result.Branch, githubOwner)
	baseCommit := ""
	if base != "" {
		result.Base, baseCommit = base, workspaceGitResolveRef(ctx, repoDir, base)
		if baseCommit == "" {
			result.Note = "The branch " + base + " was not found in this project. Choose another one."
		}
	} else {
		result.Base, baseCommit = workspaceGitDefaultBase(ctx, repoDir, result.Branch, result.PR)
		if baseCommit == "" {
			result.Note = "There is no other branch to compare with yet. Choose Uncommitted to see changes not saved in a commit."
		}
	}
	if remotes, _ := workspaceGitOutput(ctx, repoDir, "remote"); remotes != "" {
		if n, ok := workspaceGitOutput(ctx, repoDir, "rev-list", "--count", head, "--not", "--remotes"); ok {
			result.Unpushed, _ = strconv.Atoi(n)
		}
	}
	if baseCommit == "" {
		writeWorkspaceGitJSON(w, http.StatusOK, result)
		return
	}
	mergeBase, ok := workspaceGitOutput(ctx, repoDir, "merge-base", baseCommit, head)
	if !ok || !workspaceGitCommitRe.MatchString(mergeBase) {
		result.Note = "This branch shares no history with " + result.Base + ". Choose another branch to compare with."
		writeWorkspaceGitJSON(w, http.StatusOK, result)
		return
	}
	result.BaseSHA = mergeBase
	files, truncated, err := workspaceGitBranchFiles(ctx, repoDir, mergeBase, head)
	if err != nil {
		writeWorkspaceGitJSON(w, http.StatusInternalServerError, map[string]string{"error": "git failed"})
		return
	}
	result.Files, result.Truncated = files, truncated
	writeWorkspaceGitJSON(w, http.StatusOK, result)
}

func serveWorkspaceGitBranchDiff(w http.ResponseWriter, ctx context.Context, repoDir, file, baseSHA, headSHA string) {
	if file == "" || !workspaceGitCommitRe.MatchString(baseSHA) || !workspaceGitCommitRe.MatchString(headSHA) {
		writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "file, base_sha and head_sha are required"})
		return
	}
	out, err := workspaceGitCommand(ctx, repoDir, "diff", "--no-ext-diff", "--no-textconv", "--no-color", baseSHA, headSHA, "--", file).Output()
	if err != nil {
		writeWorkspaceGitJSON(w, http.StatusNotFound, map[string]string{"error": "This comparison is no longer available. Refresh and try again."})
		return
	}
	truncated := false
	if len(out) > workspaceGitMaxDiffBytes {
		out, truncated = out[:workspaceGitMaxDiffBytes], true
	}
	writeWorkspaceGitJSON(w, http.StatusOK, apicontract.GitDiffResponse{Diff: string(out), Truncated: truncated})
}

// workspaceGitUntrackedDiff shows a new, not yet added file as all-added lines
// (git diff against HEAD leaves it out). Only a regular file git reports as
// untracked is read.
func workspaceGitUntrackedDiff(ctx context.Context, repoDir, file string) []byte {
	listed, err := workspaceGitCommand(ctx, repoDir, "ls-files", "--others", "--exclude-standard", "-z", "--", file).Output()
	if err != nil || string(bytes.TrimRight(listed, "\x00")) != file {
		return nil
	}
	full := filepath.Join(repoDir, filepath.FromSlash(file))
	if info, err := os.Lstat(full); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	if _, ok := workspaceGitConfined(repoDir, full); !ok {
		return nil
	}
	out, err := workspaceGitCommand(ctx, repoDir, "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--no-color", "--", os.DevNull, file).Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
		return nil
	}
	return out
}

// workspaceGitEmptyTree is Git's empty tree, the "parent" of a first commit.
const workspaceGitEmptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

type workspaceGitCommitDetail = apicontract.GitCommitDetail

// serveWorkspaceGitCommit is one commit for the diff pane (#2922 task 4): its
// message, author and time, and the files it changed against its first parent.
func serveWorkspaceGitCommit(w http.ResponseWriter, ctx context.Context, repoDir, commit string) {
	if !workspaceGitCommitRe.MatchString(commit) {
		writeWorkspaceGitJSON(w, http.StatusBadRequest, map[string]string{"error": "commit is required"})
		return
	}
	out, err := workspaceGitCommand(ctx, repoDir, "show", "-s", "--no-color", "--date=iso-strict", "--format=%H%x1f%an%x1f%ad%x1f%s%x1f%P%x1f%b", commit+"^{commit}").Output()
	parts := strings.SplitN(strings.TrimRight(string(out), "\n"), "\x1f", 6)
	if err != nil || len(parts) != 6 || !workspaceGitCommitRe.MatchString(parts[0]) {
		writeWorkspaceGitJSON(w, http.StatusNotFound, map[string]string{"error": "commit not found"})
		return
	}
	parents := strings.Fields(parts[4])
	detail := workspaceGitCommitDetail{Hash: parts[0], Author: parts[1], Date: parts[2], Subject: parts[3], Body: strings.TrimSpace(parts[5]), Parent: workspaceGitEmptyTree, Merge: len(parents) > 1}
	if len(parents) > 0 {
		detail.Parent = parents[0]
	}
	if len(detail.Body) > 8<<10 {
		detail.Body = detail.Body[:8<<10]
	}
	files, truncated, err := workspaceGitBranchFiles(ctx, repoDir, detail.Parent, detail.Hash)
	if err != nil {
		writeWorkspaceGitJSON(w, http.StatusNotFound, map[string]string{"error": "This commit's files could not be read."})
		return
	}
	detail.Files, detail.Truncated = files, truncated
	if remote, err := workspaceGitCommand(ctx, repoDir, "remote", "get-url", "origin").Output(); err == nil {
		if base := workspaceGitHubURL(string(remote)); base != "" {
			detail.WebURL = base + "/commit/" + detail.Hash
		}
	}
	writeWorkspaceGitJSON(w, http.StatusOK, detail)
}
