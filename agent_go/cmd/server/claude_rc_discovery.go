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

type rcSession struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Status     string     `json:"status"`
	Worker     string     `json:"worker_status"`
	Connection string     `json:"connection_status"`
	UpdatedAt  string     `json:"updated_at"`
	Checkout   rcCheckout `json:"external_metadata"`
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
		logOnChange("rc_status|"+row.Key, "[CREW_TEAM] event=rc_status session=%s state=%s", id, firstNonEmptyTrimmed(string(row.State), "offline"))
		rows = append(rows, row)
	}
	return rows
}
