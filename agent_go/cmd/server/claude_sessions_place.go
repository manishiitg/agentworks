package server

import (
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Day-1 onboarding for Claude Code sessions (#8241, owner decision 15 Dec): a person's claude.ai sessions show
// in AgentWorks without an import step. remote control chats owns discovery and the rows; onboarding owns
// which project a row sits in and which rows show by default. Placing a row never shares it: rows stay
// Private until Pair or Share (D2/#8197).

// claudeSessionsFromClaudeCode is the placement for a session whose folder and repository match no project.
const claudeSessionsFromClaudeCode = "from_claude_code"

// Default window (owner decision A): active sessions and the last 14 days, unread first, at most 20.
const (
	claudeSessionsWindowDays = 14
	claudeSessionsWindowMax  = 20
)

// claudeSessionRow is the onboarding view of one reconciled claude.ai session row.
type claudeSessionRow struct {
	SessionID string
	Title     string
	Status    string // active, idle, archived, ...
	Active    bool   // a worker is running it or waiting on it
	Unread    bool
	UpdatedAt time.Time
	Dir       string
	Repo      string
	// HostConnectionID is set when the session's native ID was confirmed on a specific host ("local" for this Mac, or
	// an SSH machine's connection ID), disambiguating identical paths across machines (#8767).
	HostConnectionID string
}

// claudePlaceProject is one of the person's projects that a session can be placed in.
type claudePlaceProject struct {
	ID           string
	Folder       string // absolute folder on this machine (or on the connected SSH machine)
	Repo         string // git remote of the folder, when known
	ConnectionID string // empty for this Mac; SSH connection ID for a connected SSH machine (#8767)
	MachineName  string
}

// normalizeClaudeRepo turns the forms a repository is written in (https URL, ssh URL, owner/name) into one key.
func normalizeClaudeRepo(repo string) string {
	r := strings.ToLower(strings.TrimSpace(repo))
	r = strings.TrimSuffix(strings.TrimSuffix(r, "/"), ".git")
	if i := strings.Index(r, "://"); i >= 0 {
		r = r[i+3:]
		if at := strings.LastIndex(r, "@"); at >= 0 {
			r = r[at+1:]
		}
		if slash := strings.Index(r, "/"); slash >= 0 {
			r = r[slash+1:]
		}
	} else if at := strings.Index(r, "@"); at >= 0 {
		if colon := strings.Index(r[at:], ":"); colon >= 0 {
			r = r[at+colon+1:]
		}
	}
	r = strings.Trim(r, "/")
	// "github.com/owner/name" written without a scheme: drop the host.
	if parts := strings.Split(r, "/"); len(parts) >= 3 && strings.Contains(parts[0], ".") {
		r = strings.Join(parts[1:], "/")
	}
	return r
}

// placeClaudeSession decides which project a session sits in: the project whose folder holds the session's
// folder (the deepest one wins), else the only project with the same repository, else "From Claude Code".
func placeClaudeSession(user string, row claudeSessionRow, projects []claudePlaceProject) string {
	target, _ := placeClaudeSessionTarget(user, row, projects)
	return target.ID
}

// placeClaudeSessionTarget matches a session to a project on this Mac or a connected SSH machine (#8767).
// When multiple machines share the same folder path (e.g. /workspace/app), HostConnectionID (from on-disk session IDs)
// or git repo disambiguates; if still ambiguous across hosts, it returns from_claude_code rather than guessing.
func placeClaudeSessionTarget(user string, row claudeSessionRow, projects []claudePlaceProject) (claudePlaceProject, string) {
	candidates := projects
	if host := strings.TrimSpace(row.HostConnectionID); host != "" {
		wantConn := host
		if host == "local" {
			wantConn = ""
		}
		filtered := make([]claudePlaceProject, 0, len(projects))
		for _, p := range projects {
			if strings.TrimSpace(p.ConnectionID) == wantConn {
				filtered = append(filtered, p)
			}
		}
		candidates = filtered
	}

	matched := claudePlaceProject{ID: claudeSessionsFromClaudeCode}
	reason := "no_match"
	if dir := filepath.Clean(strings.TrimSpace(row.Dir)); row.Dir != "" && filepath.IsAbs(dir) {
		best := -1
		var bestMatches []claudePlaceProject
		for _, p := range candidates {
			folder := filepath.Clean(strings.TrimSpace(p.Folder))
			if p.Folder == "" || !filepath.IsAbs(folder) {
				continue
			}
			if dir == folder || strings.HasPrefix(dir, folder+string(filepath.Separator)) {
				if len(folder) > best {
					best = len(folder)
					bestMatches = []claudePlaceProject{p}
				} else if len(folder) == best {
					bestMatches = append(bestMatches, p)
				}
			}
		}
		if len(bestMatches) == 1 {
			matched, reason = bestMatches[0], "folder"
		} else if len(bestMatches) > 1 {
			// Check if all ties are on the same host (take first) vs across different machines (disambiguate by repo).
			sameHost := true
			firstConn := strings.TrimSpace(bestMatches[0].ConnectionID)
			for _, m := range bestMatches[1:] {
				if strings.TrimSpace(m.ConnectionID) != firstConn {
					sameHost = false
					break
				}
			}
			if sameHost {
				matched, reason = bestMatches[0], "folder"
			} else if repo := normalizeClaudeRepo(row.Repo); repo != "" {
				var narrowed []claudePlaceProject
				for _, m := range bestMatches {
					if normalizeClaudeRepo(m.Repo) == repo {
						narrowed = append(narrowed, m)
					}
				}
				if len(narrowed) == 1 {
					matched, reason = narrowed[0], "folder"
				} else {
					reason = "folder_ambiguous"
				}
			} else {
				reason = "folder_ambiguous"
			}
		}
	}
	if reason == "no_match" {
		if repo := normalizeClaudeRepo(row.Repo); repo != "" {
			var matches []claudePlaceProject
			for _, p := range candidates {
				if normalizeClaudeRepo(p.Repo) == repo {
					matches = append(matches, p)
				}
			}
			switch len(matches) {
			case 1:
				matched, reason = matches[0], "repo"
			case 0:
			default:
				reason = "repo_ambiguous"
			}
		}
	}
	// Archived sessions sit behind "Show archived": placing them is quiet (a first boot logged ~400 lines).
	if row.Status == "archived" {
		return matched, reason
	}
	logOnChange("claude_sync_place|"+user+"|"+row.SessionID, "[CLAUDE_SYNC] event=place user=%s session=%s project=%s machine=%s reason=%s projects=%d", user, row.SessionID, matched.ID, firstNonEmptyTrimmed(matched.ConnectionID, "local"), reason, len(projects))
	if matched.ConnectionID != "" && matched.ID != claudeSessionsFromClaudeCode {
		matchedBy := reason
		if matchedBy == "folder" {
			matchedBy = "dir"
		}
		if strings.TrimSpace(row.HostConnectionID) == matched.ConnectionID {
			matchedBy = "session_id"
		}
		logOnChange("claude_sync_place_machine|"+user+"|"+row.SessionID, "[CLAUDE_SYNC] event=place_machine session=%s machine=%s project=%s matched_by=%s", row.SessionID, matched.ConnectionID, matched.ID, matchedBy)
	}
	return matched, reason
}

// claudeSessionsWindow returns the rows shown by default (active or updated in the last 14 days, unread first,
// then newest, at most 20) and how many archived rows sit behind "Show archived (N)".
func claudeSessionsWindow(user string, rows []claudeSessionRow, now time.Time) (shown []claudeSessionRow, archived int) {
	cutoff := now.AddDate(0, 0, -claudeSessionsWindowDays)
	older := 0
	for _, r := range rows {
		switch {
		case r.Status == "archived":
			archived++
		case r.Active || r.UpdatedAt.After(cutoff):
			shown = append(shown, r)
		default:
			older++
		}
	}
	sort.SliceStable(shown, func(i, j int) bool {
		if shown[i].Active != shown[j].Active {
			return shown[i].Active
		}
		if shown[i].Unread != shown[j].Unread {
			return shown[i].Unread
		}
		return shown[i].UpdatedAt.After(shown[j].UpdatedAt)
	})
	cut := 0
	if len(shown) > claudeSessionsWindowMax {
		cut = len(shown) - claudeSessionsWindowMax
		shown = shown[:claudeSessionsWindowMax]
	}
	logOnChange("claude_sync_window|"+user, "[CLAUDE_SYNC] event=window user=%s rows=%d shown=%d archived=%d older=%d over_limit=%d", user, len(rows), len(shown), archived, older, cut)
	return shown, archived
}
