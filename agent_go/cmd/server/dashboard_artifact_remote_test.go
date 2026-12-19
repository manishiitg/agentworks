package server

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A local link never goes out in silence (#9181 follow-up): each reason there is no Team link is logged, and in a
// project with a Team the reply says why.
func TestTeamPageLinkSaysWhyThereIsNone(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	var lines bytes.Buffer
	before := log.Writer()
	log.SetOutput(&lines)
	t.Cleanup(func() { log.SetOutput(before) })
	const local, short = "http://127.0.0.1/d/23456789ab", "http://127.0.0.1/d/23456789ab"
	me := &UserClaims{UserID: GetDefaultUserID()}
	ask := func(c *UserClaims, project, short, reason string, warned bool) {
		t.Helper()
		lines.Reset()
		out := map[string]any{"url": local}
		(&StreamingAPI{}).addTeamPageURL(t.Context(), c, dashboardTarget{Kind: "crew", ID: project, Root: "x"}, "page", short, out)
		warning, _ := out["warning"].(string)
		if out["url"] != local || !strings.Contains(lines.String(), "event=team_lookup") || !strings.Contains(lines.String(), "reason="+reason+" ") || strings.Contains(warning, "only on this computer") != warned {
			t.Fatalf("want %s: %v\n%s", reason, out, lines.String())
		}
	}
	ask(me, "alone", short, "no_team", false)
	if err := crewroot.WriteSync("paired", crewroot.SyncBinding{Mode: "relay", PairID: "pair", Side: "local", Editing: "local", ConnectionID: "gone", PeerProjectID: "peer", PeerServer: "https://example.com"}); err != nil {
		t.Fatal(err)
	}
	ask(nil, "paired", short, "other_caller", false)
	ask(me, "paired", "", "no_short_link", true)
	ask(me, "paired", short, "not_connected", true)

	if got := teamCopyStopped("paired", "page", strings.Repeat("x", dashboardTeamMaxBytes+1)); got != "too_large" {
		t.Fatal(got)
	}
	if err := setDashboardTeamChoice("paired", "page", dashboardTeamStopped); err != nil {
		t.Fatal(err)
	}
	if got := teamCopyStopped("paired", "page", "x"); got != "stopped_sharing" {
		t.Fatal(got)
	}
	if teamPageWarning("verified", true) != "" || teamPageWarning("updating", true) != "" || !strings.Contains(teamPageWarning("too_large", true), "earlier version") {
		t.Fatal("a working Team link needs no warning; one that can't be refreshed does")
	}
}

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
