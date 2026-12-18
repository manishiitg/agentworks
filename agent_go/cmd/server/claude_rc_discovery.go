package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

const rcSourceClaudeCode = "claude_code"

// The Claude adapter supplies account-bound reads. No login, endpoint or
// request headers in row data, the Team registry or the desktop relay.
type rcPageReader func(ctx context.Context, path string, out any) error

type rcCheckout struct {
	Dir    string `json:"dir"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

type rcSessionSource struct {
	Type       string `json:"type"`
	URL        string `json:"url"`
	Repo       string `json:"repo"`
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Ref        string `json:"ref"`
}

type rcSessionOutcome struct {
	Type    string `json:"type"`
	GitInfo struct {
		Repo     string   `json:"repo"`
		Branches []string `json:"branches"`
	} `json:"git_info"`
}

type rcSessionContext struct {
	Sources  []rcSessionSource  `json:"sources"`
	Outcomes []rcSessionOutcome `json:"outcomes"`
}

type rcSessionConfig struct {
	Origin string `json:"origin"`
}

type rcSession struct {
	ID              string           `json:"id"`
	Title           string           `json:"title"`
	Status          string           `json:"status"`
	Worker          string           `json:"worker_status"`
	Connection      string           `json:"connection_status"`
	UpdatedAt       string           `json:"updated_at"`
	EnvironmentKind string           `json:"environment_kind"`
	EnvironmentID   string           `json:"environment_id"`
	Config          rcSessionConfig  `json:"config"`
	Tags            []string         `json:"tags"`
	Checkout        rcCheckout       `json:"external_metadata"`
	Context         rcSessionContext `json:"session_context"`
	// RepoFrom is rcMatchedBySessionSources when Checkout.Repo came from session_context, not external_metadata.
	RepoFrom string `json:"-"`
}

// rcSessionSurface derives a canonical runtime/surface tag from /v1/code/sessions'
// environment_kind ("anthropic_cloud" vs "bridge") and config.origin (#8825):
// "cloud", "vscode", "terminal", "desktop", or "".
func rcSessionSurface(s rcSession) string {
	envKind := strings.ToLower(strings.TrimSpace(s.EnvironmentKind))
	if envKind == "anthropic_cloud" || (envKind == "" && strings.TrimSpace(s.EnvironmentID) != "") {
		return "cloud"
	}
	switch strings.ToLower(strings.TrimSpace(s.Config.Origin)) {
	case "claude_code_vscode":
		return "vscode"
	case "claude_code_cli":
		return "terminal"
	case "desktop_app":
		return "desktop"
	case "web_claude_ai":
		if envKind == "bridge" {
			return "web"
		}
		return "cloud"
	}
	return ""
}

// rcMatchedBySessionSources: a session started on claude.ai/code has no external_metadata.repo; its repository
// came from session_context.sources (or outcomes) and placed it in the local project with that repository.
const rcMatchedBySessionSources = "session_sources"

// rcMatchedByManual: the person picked the project (Add to project). Discovery never re-places it.
const rcMatchedByManual = "manual"

// rcGitSource: a source that names a git repository. Other source kinds (files, uploads) are not repositories.
func rcGitSource(src rcSessionSource) bool {
	kind := strings.ToLower(strings.TrimSpace(src.Type))
	return kind == "" || strings.Contains(kind, "git") || strings.Contains(kind, "repo")
}

// enrichRCSessionCheckout fills missing repo/branch from session_context.sources (and outcomes)
// so cloud-started claude.ai/code sessions match local projects by repo instead of falling to no_match.
func enrichRCSessionCheckout(s *rcSession) {
	if s == nil {
		return
	}
	if strings.TrimSpace(s.Checkout.Repo) == "" {
		for _, src := range s.Context.Sources {
			if !rcGitSource(src) {
				continue
			}
			if candidate := firstNonEmptyTrimmed(src.Repo, src.Repository, src.URL); candidate != "" {
				s.Checkout.Repo, s.RepoFrom = candidate, rcMatchedBySessionSources
				if strings.TrimSpace(s.Checkout.Branch) == "" {
					s.Checkout.Branch = firstNonEmptyTrimmed(src.Branch, src.Ref)
				}
				break
			}
		}
	}
	if strings.TrimSpace(s.Checkout.Repo) == "" {
		for _, out := range s.Context.Outcomes {
			if candidate := strings.TrimSpace(out.GitInfo.Repo); candidate != "" {
				s.Checkout.Repo, s.RepoFrom = candidate, rcMatchedBySessionSources
				if strings.TrimSpace(s.Checkout.Branch) == "" && len(out.GitInfo.Branches) > 0 {
					s.Checkout.Branch = strings.TrimSpace(out.GitInfo.Branches[0])
				}
				break
			}
		}
	}
}

// RCReconciledRow is the server accessor view of one reconciled claude.ai
// session for a person (#8241). Rows stay Private by default and preserve
// archived entries so onboarding can apply the 14-day / 20-row window and
// archived count without duplicating discovery.
type RCReconciledRow struct {
	SessionID        string     `json:"session_id"`
	Title            string     `json:"title"`
	Status           string     `json:"status"`
	WorkerStatus     string     `json:"worker_status"`
	ConnectionStatus string     `json:"connection_status"`
	UpdatedAt        time.Time  `json:"updated_at"`
	Checkout         rcCheckout `json:"checkout"`
	TabKey           string     `json:"tab_key"`
	MatchedBy        string     `json:"matched_by"`
	ProjectID        string     `json:"project_id,omitempty"`
	ConnectionID     string     `json:"connection_id,omitempty"`
	MachineName      string     `json:"machine_name,omitempty"`
	HostName         string     `json:"host_name,omitempty"`
	HostConnectionID string     `json:"host_connection_id,omitempty"`
	EnvironmentKind  string     `json:"environment_kind,omitempty"`
	Origin           string     `json:"origin,omitempty"`
	Surface          string     `json:"surface,omitempty"`
	Source           string     `json:"source"`
}

func parseRCSessionTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func readRCInventory(ctx context.Context, read rcPageReader) ([]rcSession, error) {
	var sessions []rcSession
	cursors := map[string]bool{}
	for cursor := ""; ; {
		if cursors[cursor] {
			return nil, errors.New("repeated_session_cursor")
		}
		cursors[cursor] = true
		path := "/v1/code/sessions"
		if cursor != "" {
			path += "?cursor=" + url.QueryEscape(cursor)
		}
		var page struct {
			Data []rcSession `json:"data"`
			Next string      `json:"next_cursor"`
		}
		if err := read(ctx, path, &page); err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, errors.New("missing_sessions")
		}
		for i := range page.Data {
			enrichRCSessionCheckout(&page.Data[i])
		}
		sessions = append(sessions, page.Data...)
		if page.Next == "" {
			return sessions, nil
		}
		cursor = page.Next
	}
}

// Only the Mac owner's own Claude rows from this account are candidates.
// Directory matches are hints for unbound private terminal rows only. Never
// infer a Pair or Share grant from a checkout or collapse parallel terminals.
type rcCandidate struct {
	Account, Session, Key string
	PrivateTerminal       bool
	Checkout              rcCheckout
}

type rcMatch struct {
	Session        rcSession
	Key, MatchedBy string
	State          apicontract.SidebarMacStateValue
}

func rcPresence(s rcSession) apicontract.SidebarMacStateValue {
	if s.Connection == "disconnected" || s.Connection == "offline" {
		return ""
	}
	switch s.Worker {
	case "running":
		return apicontract.SidebarMacStateWorking
	case "requires_action":
		return apicontract.SidebarMacStateWaiting
	case "idle":
		return apicontract.SidebarMacStateIdle
	}
	return ""
}

func reconcileRCSessions(account string, sessions []rcSession, candidates []rcCandidate) []rcMatch {
	if strings.TrimSpace(account) == "" {
		return nil
	}
	exact := map[string]string{}
	terminals := map[rcCheckout][]string{}
	for _, c := range candidates {
		if c.Account != account || c.Key == "" {
			continue
		}
		if c.Session != "" {
			if exact[c.Session] == "" {
				exact[c.Session] = c.Key
			}
		} else if c.PrivateTerminal {
			terminals[c.Checkout] = append(terminals[c.Checkout], c.Key)
		}
	}
	var ids []string
	unique := map[string]rcSession{}
	counts := map[rcCheckout]int{}
	for _, s := range sessions {
		if !crewMacTabID(s.ID) || s.Status == "archived" || s.Status == "deleted" {
			continue
		}
		if _, ok := unique[s.ID]; !ok {
			ids = append(ids, s.ID)
		}
		unique[s.ID] = s
	}
	for _, s := range unique {
		counts[s.Checkout]++
	}
	rows := make([]rcMatch, 0, len(ids))
	for _, id := range ids {
		s := unique[id]
		row := rcMatch{Session: s, State: rcPresence(s), Key: exact[id], MatchedBy: "session_id"}
		if row.Key == "" {
			d := s.Checkout
			if d.Dir != "" && d.Repo != "" && d.Branch != "" && counts[d] == 1 && len(terminals[d]) == 1 {
				row.Key = terminals[d][0]
				row.MatchedBy = "dir_repo_branch"
			} else {
				digest := sha256.Sum256([]byte(account + "\x00" + id))
				row.Key = fmt.Sprintf("rc-%x", digest[:16])
				row.MatchedBy = "new"
			}
		}
		logOnChange("rc_link|"+row.Key, "[CREW_TEAM] event=rc_session_linked session=%s tab=%q matched_by=%s", id, row.Key, row.MatchedBy)
		logOnChangeEvery("rc_status|"+row.Key, logOnChangeSteady, "[CREW_TEAM] event=rc_status session=%s state=%s", id, firstNonEmptyTrimmed(string(row.State), "offline"))
		rows = append(rows, row)
	}
	return rows
}
