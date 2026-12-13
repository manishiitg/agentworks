package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var pluginReleaseURL = regexp.MustCompile(`^https://github\.com/([a-zA-Z0-9_-]+/[a-zA-Z0-9_.-]+)/releases/tag/(v?[0-9]{1,8}\.[0-9]{1,8}\.[0-9]{1,8}(-[a-zA-Z0-9.-]{1,48})?)$`)
var pluginCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Resolve the tag on every new review. The existing preview digest binds
// the resolved commit, so a moved tag cannot reuse an earlier approval.
func (p *catalogPublication) pinRelease(ctx context.Context, transport http.RoundTripper) error {
	if !strings.Contains(p.GitHub, "/releases/tag/") {
		return nil
	}
	match := pluginReleaseURL.FindStringSubmatch(p.GitHub)
	if match == nil || strings.Contains(p.GitHub, "..") || strings.Contains(p.GitHub, "/./") {
		return errors.New("choose a GitHub release such as v1.2.3")
	}
	client := http.Client{Timeout: 12 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+match[1]+"/commits/refs/tags/"+match[2], nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github.sha")
	resp, err := client.Do(req)
	if err != nil {
		log.Print("[PLUGINS] event=pin_refused reason=github_unreachable")
		return errors.New("could not reach GitHub; retry sharing")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	sha := strings.TrimSpace(string(data))
	if err != nil || resp.StatusCode != http.StatusOK || !pluginCommit.MatchString(sha) {
		log.Printf("[PLUGINS] event=pin_refused reason=release_unavailable status=%d", resp.StatusCode)
		return errors.New("could not verify this public GitHub release; check the version or try again")
	}
	p.release = match[2]
	p.GitHub = "https://github.com/" + match[1] + "/tree/" + sha
	log.Print("[PLUGINS] event=release_pinned source=github")
	return nil
}
