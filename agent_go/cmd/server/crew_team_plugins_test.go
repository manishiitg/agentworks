package server

import (
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"testing"
)

// #7642: two devices share a recipient's dismissals, not the publisher's.
func TestTeamPluginRecipientNotices(t *testing.T) {
	items := []companyskills.SkillSummary{
		{Slug: "guide", Name: "Guide", Version: "v1", AllowedTeams: []string{"one"}, PublishedBy: "author"},
		{Slug: "other", Version: "v1", AllowedTeams: []string{"two"}},
		{Slug: "direct", Version: "v1", AllowedUsers: []string{"member"}},
	}
	check := func(user, notice string, prior map[string]string) ([]teamPluginRow, map[string]string) {
		return teamPluginSnapshot(items, user, "one", notice, []string{"one", "two"}, prior)
	}
	baseline, _ := check("member", "", nil)
	if len(baseline) != 1 || baseline[0].Notice != "" {
		t.Fatal("historical or unrelated notice")
	}
	own, _ := check("author", "", map[string]string{})
	if len(own) != 1 || own[0].Notice != "" {
		t.Fatal("publisher notified")
	}
	first, ledger := check("member", "", map[string]string{})
	event := first[0].Notice
	items[0].Version = "v2"
	second, ledger := check("member", "", ledger)
	if event == "" || second[0].Notice != event {
		t.Fatal("missing or duplicate notice")
	}
	_, ledger = check("member", event, ledger)
	second, ledger = check("member", "", ledger)
	if second[0].Notice != "" {
		t.Fatal("dismissal lost")
	}
	items[0].AllowedTeams = nil
	revoked, _ := check("member", "", ledger)
	if len(revoked) != 0 {
		t.Fatal("revoked item still shown")
	}
}
