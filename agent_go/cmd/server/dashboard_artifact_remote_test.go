package server

import "testing"

func TestVerifiedTeamPageURL(t *testing.T) {
	const code = "23456789ab"
	const host = "https://example.com"
	m := dashboardTeamMark{ID: "doc", Project: "local", Code: code, By: "A & B", Title: "Title"}
	page := "<head></head><p>v1</p>"
	copy := remoteTeamPage{TeamCopy: true, Team: "team", By: m.By, HTML: dashboardTeamStamp(page, m)}
	lookup := func(server string, c remoteTeamPage) string {
		return verifiedTeamPageURL(server, "team", "local", "doc", code, m.Title, page, c)
	}
	if lookup(host+"/", copy) != host+"/d/"+code {
		t.Fatal("current copy not resolved")
	}
	for _, h := range []string{"https://localhost", "http://example.com", "https://example.com?x=1", "https://user@example.com"} {
		if lookup(h, copy) != "" {
			t.Fatal("invalid host")
		}
	}
	for _, f := range []func(*remoteTeamPage){
		func(c *remoteTeamPage) { c.TeamCopy = false },
		func(c *remoteTeamPage) { c.Team = "other" },
		func(c *remoteTeamPage) { c.HTML = dashboardTeamStamp("stale", m) },
		func(c *remoteTeamPage) { m.Project = "other"; c.HTML = dashboardTeamStamp(page, m) },
	} {
		c := copy
		f(&c)
		if lookup(host, c) != "" {
			t.Fatal("unverified copy")
		}
	}
}
