package brainrepo

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	repoPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// NormalizeRepoSlug validates and canonicalizes a GitHub "owner/repo" slug.
// Accepts plain "owner/repo" or full https://github.com/owner/repo(.git) URLs.
func NormalizeRepoSlug(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://github.com/")
	s = strings.TrimPrefix(s, "http://github.com/")
	s = strings.TrimPrefix(s, "github.com/")
	s = strings.TrimPrefix(s, "git@github.com:")
	s = strings.TrimSuffix(s, ".git")
	s = strings.Trim(s, "/")

	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return "", fmt.Errorf("invalid GitHub repository %q: expected owner/repo", raw)
	}
	owner, repo := parts[0], parts[1]
	if !ownerPattern.MatchString(owner) {
		return "", fmt.Errorf("invalid GitHub repository owner %q", owner)
	}
	if !repoPattern.MatchString(repo) || repo == "." || repo == ".." || strings.Contains(repo, "..") {
		return "", fmt.Errorf("invalid GitHub repository name %q", repo)
	}
	return owner + "/" + repo, nil
}

// MirrorDirName maps a validated "owner/repo" slug to a safe single directory name.
func MirrorDirName(slug string) (string, error) {
	norm, err := NormalizeRepoSlug(slug)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(strings.ToLower(norm), "/", "__"), nil
}

// RepoDir returns the local git mirror path (<base>/<owner>__<repo>/repo).
func RepoDir(baseDir, slug string) (string, error) {
	dir, err := MirrorDirName(slug)
	if err != nil {
		return "", err
	}
	return filepath.Join(baseDir, dir, "repo"), nil
}

// IndexPath returns the SQLite index path (<base>/<owner>__<repo>/index.sqlite).
func IndexPath(baseDir, slug string) (string, error) {
	dir, err := MirrorDirName(slug)
	if err != nil {
		return "", err
	}
	return filepath.Join(baseDir, dir, "index.sqlite"), nil
}
