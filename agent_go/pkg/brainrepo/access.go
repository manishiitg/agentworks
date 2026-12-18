package brainrepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

const defaultAccessCacheTTL = 5 * time.Minute

// AccessResult describes a calling user's GitHub permissions on one repository.
type AccessResult struct {
	Repo   string `json:"repo"`
	Pull   bool   `json:"pull"`
	Push   bool   `json:"push"`
	Reason string `json:"reason,omitempty"`
}

type cachedAccess struct {
	result    AccessResult
	checkedAt time.Time
}

// AccessChecker verifies per-user GitHub repo permissions via GET /repos/{owner}/{repo}
// with a short in-memory TTL cache.
type AccessChecker struct {
	apiBase string
	client  *http.Client
	ttl     time.Duration

	mu    sync.RWMutex
	cache map[string]cachedAccess
}

// NewAccessChecker creates a GitHub repo permission checker.
func NewAccessChecker(apiBase string, ttl time.Duration) *AccessChecker {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = "https://api.github.com"
	}
	if ttl <= 0 {
		ttl = defaultAccessCacheTTL
	}
	return &AccessChecker{
		apiBase: base,
		client:  &http.Client{Timeout: 10 * time.Second},
		ttl:     ttl,
		cache:   make(map[string]cachedAccess),
	}
}

// Check verifies whether userID (using their own GitHub OAuth token) can read/write slug.
// Never borrows another user's token and never logs token values.
func (c *AccessChecker) Check(ctx context.Context, userID, token, slug string) AccessResult {
	norm, err := NormalizeRepoSlug(slug)
	if err != nil {
		return AccessResult{Repo: slug, Reason: "invalid_repo"}
	}
	token = strings.TrimSpace(token)
	if token == "" {
		log.Printf("[BRAIN_REPO] event=access_refused repo=%s person=%s reason=no_github_token", norm, userID)
		return AccessResult{Repo: norm, Reason: "no_github_token"}
	}

	tokenSum := sha256.Sum256([]byte(token))
	key := userID + "|" + strings.ToLower(norm) + "|" + hex.EncodeToString(tokenSum[:8])
	now := time.Now()
	c.mu.RLock()
	if entry, ok := c.cache[key]; ok && now.Sub(entry.checkedAt) < c.ttl {
		c.mu.RUnlock()
		return entry.result
	}
	c.mu.RUnlock()

	res := c.fetchRemote(ctx, userID, token, norm)
	c.mu.Lock()
	c.cache[key] = cachedAccess{result: res, checkedAt: now}
	c.mu.Unlock()
	return res
}

// InvalidateUser clears cached entries for a user (e.g. after reconnecting GitHub).
func (c *AccessChecker) InvalidateUser(userID string) {
	prefix := userID + "|"
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.cache {
		if strings.HasPrefix(k, prefix) {
			delete(c.cache, k)
		}
	}
}

func (c *AccessChecker) fetchRemote(ctx context.Context, userID, token, slug string) AccessResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBase+"/repos/"+slug, nil)
	if err != nil {
		return AccessResult{Repo: slug, Reason: "request_failed"}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "agentworks-brainrepo")

	resp, err := c.client.Do(req)
	if err != nil {
		log.Printf("[BRAIN_REPO] event=access_refused repo=%s person=%s reason=github_unreachable", slug, userID)
		return AccessResult{Repo: slug, Reason: "github_unreachable"}
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		var body struct {
			Private     bool `json:"private"`
			Permissions struct {
				Pull  bool `json:"pull"`
				Push  bool `json:"push"`
				Admin bool `json:"admin"`
			} `json:"permissions"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			log.Printf("[BRAIN_REPO] event=access_refused repo=%s person=%s reason=decode_failed", slug, userID)
			return AccessResult{Repo: slug, Reason: "decode_failed"}
		}
		pull := body.Permissions.Pull || body.Permissions.Push || body.Permissions.Admin || !body.Private
		push := body.Permissions.Push || body.Permissions.Admin
		if !pull {
			log.Printf("[BRAIN_REPO] event=access_refused repo=%s person=%s reason=github_no_pull", slug, userID)
			return AccessResult{Repo: slug, Reason: "github_no_pull"}
		}
		return AccessResult{Repo: slug, Pull: true, Push: push}
	case http.StatusUnauthorized:
		log.Printf("[BRAIN_REPO] event=access_refused repo=%s person=%s reason=github_unauthorized", slug, userID)
		return AccessResult{Repo: slug, Reason: "github_unauthorized"}
	case http.StatusForbidden:
		reason := "github_forbidden"
		if strings.Contains(strings.ToLower(resp.Header.Get("X-GitHub-SSO")), "required") {
			reason = "github_sso_required"
		}
		log.Printf("[BRAIN_REPO] event=access_refused repo=%s person=%s reason=%s", slug, userID, reason)
		return AccessResult{Repo: slug, Reason: reason}
	case http.StatusNotFound:
		log.Printf("[BRAIN_REPO] event=access_refused repo=%s person=%s reason=github_404", slug, userID)
		return AccessResult{Repo: slug, Reason: "github_404"}
	default:
		reason := fmt.Sprintf("github_http_%d", resp.StatusCode)
		log.Printf("[BRAIN_REPO] event=access_refused repo=%s person=%s reason=%s", slug, userID, reason)
		return AccessResult{Repo: slug, Reason: reason}
	}
}
