package server

import (
	"testing"
	"time"
)

// #8241 day-1 placement: a session goes to the project holding its folder (deepest wins), else the one project
// with its repository in any spelling, else "From Claude Code" (also when two projects share the repository).
func TestPlaceClaudeSession(t *testing.T) {
	projects := []claudePlaceProject{
		{ID: "mono", Folder: "/Users/dev/work", Repo: "https://github.com/example/mono.git"},
		{ID: "api", Folder: "/Users/dev/work/api"},
		{ID: "site-a", Folder: "/Users/dev/site-a", Repo: "git@github.com:example/site.git"},
		{ID: "site-b", Folder: "/Users/dev/site-b", Repo: "example/site"},
		{ID: "app", Folder: "/Users/dev/app", Repo: "ssh://git@github.com/example/app"},
	}
	for _, c := range []struct {
		name string
		row  claudeSessionRow
		want string
	}{
		{"deepest folder", claudeSessionRow{Dir: "/Users/dev/work/api/src"}, "api"},
		{"folder prefix is not a parent", claudeSessionRow{Dir: "/Users/dev/workshop"}, claudeSessionsFromClaudeCode},
		{"repo when the folder is elsewhere", claudeSessionRow{Dir: "/tmp/clone", Repo: "github.com/Example/App"}, "app"},
		{"repo shared by two projects", claudeSessionRow{Repo: "https://github.com/example/site"}, claudeSessionsFromClaudeCode},
		{"cloud session with nothing to match", claudeSessionRow{}, claudeSessionsFromClaudeCode},
	} {
		c.row.SessionID = c.name
		if got := placeClaudeSession("owner", c.row, projects); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// #8241 decision A: active or last 14 days, archived counted apart, at most 20, active and unread first.
func TestClaudeSessionsWindow(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	rows := []claudeSessionRow{
		{SessionID: "old", UpdatedAt: now.AddDate(0, 0, -30)},
		{SessionID: "old-but-running", Active: true, UpdatedAt: now.AddDate(0, 0, -30)},
		{SessionID: "archived", Status: "archived", UpdatedAt: now},
		{SessionID: "recent", UpdatedAt: now.Add(-time.Hour)},
		{SessionID: "unread", Unread: true, UpdatedAt: now.AddDate(0, 0, -3)},
	}
	for i := 0; i < 25; i++ {
		rows = append(rows, claudeSessionRow{SessionID: "filler", UpdatedAt: now.AddDate(0, 0, -10)})
	}
	shown, archived := claudeSessionsWindow("owner", rows, now)
	if archived != 1 || len(shown) != claudeSessionsWindowMax {
		t.Fatalf("archived=%d shown=%d", archived, len(shown))
	}
	if shown[0].SessionID != "old-but-running" || shown[1].SessionID != "unread" || shown[2].SessionID != "recent" {
		t.Fatalf("order: %s %s %s", shown[0].SessionID, shown[1].SessionID, shown[2].SessionID)
	}
	for _, r := range shown {
		if r.SessionID == "old" || r.SessionID == "archived" {
			t.Fatalf("%s should not show", r.SessionID)
		}
	}
}
