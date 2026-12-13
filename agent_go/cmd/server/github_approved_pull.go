package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Only the trusted account adapter resolves the credential. No redirects,
// arbitrary routes or error bodies are forwarded to the plugin or model.
func githubApprovedPull(ctx context.Context, d pluginReadDecision) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return fetchApprovedPull(ctx, d, func() (string, error) {
		rec, err := projectGitHubConnection(ctx, d.Authority.Actor, d.Target.Project)
		if err != nil || rec == nil || rec.ID != d.Authority.Account || pluginReadIdentity(rec) != d.Authority.AccessRevision {
			return "", pluginReadDenied("account_changed")
		}
		return githubTokenValue(rec), nil
	})
}

func fetchApprovedPull(ctx context.Context, d pluginReadDecision, credential func() (string, error)) (string, error) {
	a, t := d.Authority, d.Target
	if !a.declared || a.Repository != t.Repository || a.Project != t.Project || a.Package != t.Package || !pluginRepo.MatchString(t.Repository) || strings.Contains(t.Repository, "..") || t.Pull < 1 {
		return "", pluginReadDenied("invalid_pull")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	read := func(accept string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/pulls/%d", githubAPIBase, t.Repository, t.Pull), nil)
		if err != nil {
			return nil, pluginReadDenied("invalid_route")
		}
		token, err := credential()
		if err != nil || token == "" {
			return nil, pluginReadDenied("account_unavailable")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", accept)
		res, err := client.Do(req)
		if err != nil {
			return nil, pluginReadDenied("request_failed")
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, pluginReadDenied("read_unavailable")
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, pluginReadLimit+1))
		if err != nil || len(data) > pluginReadLimit {
			return nil, pluginReadDenied("invalid_response")
		}
		return data, nil
	}
	raw, err := read("application/vnd.github+json")
	if err != nil {
		return "", err
	}
	var p struct {
		Number      int
		Title, Body string
		Base        struct {
			Repo struct {
				FullName string `json:"full_name"`
			}
		}
	}
	if json.Unmarshal(raw, &p) != nil || p.Number != t.Pull || !strings.EqualFold(p.Base.Repo.FullName, t.Repository) {
		return "", pluginReadDenied("wrong_pull")
	}
	diff, err := read("application/vnd.github.diff")
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(map[string]string{"title": p.Title, "description": p.Body, "diff": string(diff)})
	if err != nil || len(out) > pluginReadLimit {
		return "", pluginReadDenied("response_limit")
	}
	return string(out), nil
}
