package server

import "testing"

func TestVerifiedTeamPageURL(t *testing.T) {
	const code = "23456789ab"
	const host = "https://example.com"
	m := dashboardTeamMark{ID: "doc", Project: "local", Code: code, By: "A & B", Title: "Title"}
	page := "<head></head><p>v1</p>"
	copy := remoteTeamPage{TeamCopy: true, Team: "team", By: m.By, HTML: dashboardTeamStamp(page, m)}
	current := false
	lookup := func(server string, c remoteTeamPage) (link string) {
		link, current = verifiedTeamPageURL(server, "team", "local", "doc", code, m.Title, []string{page, "<p>v1</p>"}, c)
		return link
	}
	if lookup(host+"/", copy) != host+"/d/"+code || !current {
		t.Fatal("current copy not resolved")
	}
	older := copy
	older.HTML = dashboardTeamStamp("<p>v1</p>", m)
	if lookup(host, older) == "" || !current {
		t.Fatal("a copy written before copies had a page head is current")
	}
	// An earlier version of the same page is the same link, still updating, not a mismatch (#9181).
	behind := copy
	behind.HTML = dashboardTeamStamp("stale", m)
	if lookup(host, behind) != host+"/d/"+code || current {
		t.Fatal("a copy one version behind must still give its link")
	}
	for _, h := range []string{"https://localhost", "http://example.com", "https://example.com?x=1", "https://user@example.com"} {
		if lookup(h, copy) != "" {
			t.Fatal("invalid host")
		}
	}
	for _, f := range []func(*remoteTeamPage){
		func(c *remoteTeamPage) { c.TeamCopy = false },
		func(c *remoteTeamPage) { c.Team = "other" },
		func(c *remoteTeamPage) { c.HTML = page },
		func(c *remoteTeamPage) { m.Project = "other"; c.HTML = dashboardTeamStamp(page, m) },
	} {
		c := copy
		f(&c)
		if lookup(host, c) != "" {
			t.Fatal("unverified copy")
		}
	}
}
