package server

import (
	"encoding/json"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// #7642: two sessions share an account's dismissal, not the publisher's.
// Exercise committed publication and access changes, not mocked discovery.
func TestTeamPluginRecipientNotices(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // The organization catalog lives outside the Team state root.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","products":["work"]},{"id":"other","products":["work"]},{"id":"invited","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}, {UserID: "invited", Invited: true}}, Folder: crewTeamFolder{ID: "shared", Folders: []string{"team"}}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	store, err := companySkillsStore()
	if err != nil {
		t.Fatal(err)
	}
	author := companyskills.Actor{UserID: "owner"}
	rows := func(user, dismiss string, want int) []teamPluginRow {
		t.Helper()
		args := map[string]string{"action": "setup_plugins"}
		if dismiss != "" {
			args["action"] = "setup_plugin_dismiss"
			args["plugin_notice"] = dismiss
		}
		raw, _ := json.Marshal(args)
		w := httptest.NewRecorder()
		f.api.handleCrewTeamChecklists(w, adminRequest("POST", "/api/crew-teams/team/checklists", string(raw), &UserClaims{UserID: user, Username: user}, map[string]string{"project": "team"}))
		if w.Code != want {
			t.Fatalf("want %d, got %d: %s", want, w.Code, w.Body.String())
		}
		if want != 200 {
			return nil
		}
		var response struct{ Plugins []teamPluginRow }
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Plugins
	}
	files := []companyskills.SkillFileInput{
		{Path: "plugin.json", Content: `{"name":"guide","description":"two guides"}`},
		{Path: "skills/first/SKILL.md", Content: "---\nname: first\ndescription: sample\n---\nprivate guide"},
		{Path: "skills/second/SKILL.md", Content: "---\nname: second\ndescription: sample\n---\nsample"},
	}
	opts := companyskills.PublishOptions{Access: "users", AllowedTeams: []string{"team"}, AllowPlugin: true}
	preview, err := store.PublishWithOptions(author, "", files, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.PreviewOnly || len(rows("other", "", 200)) != 0 {
		t.Fatal("preview leaked before publish")
	}
	opts.PluginPreview = preview.PluginPreview
	_, err = store.PublishWithOptions(author, "", files, opts)
	if err != nil {
		t.Fatal(err)
	}
	rows("invited", "", 403)
	own := rows("owner", "", 200)
	if len(own) != 1 || own[0].Notice != "" {
		t.Fatal("publisher should see a quiet listing")
	}
	first := rows("other", "", 200)
	if len(first) != 1 || first[0].ID != "company-plugin:guide" || first[0].Notice == "" {
		t.Fatal("missing first share")
	}
	event := first[0].Notice
	chat := func(person, project, dismiss string) []chatPluginNotice {
		t.Helper()
		w := httptest.NewRecorder()
		raw, _ := json.Marshal(pluginNoticeRequest{Project: project, Dismiss: dismiss})
		f.api.handlePluginNotices(w, adminRequest("POST", "/api/company-skills/notices", string(raw), &UserClaims{UserID: person, Username: person}, nil))
		var result struct{ Notices []chatPluginNotice }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("chat notice status %d %s", w.Code, w.Body.String())
		}
		return result.Notices
	}
	if len(chat("owner", "team", "")) != 0 || len(chat("other", "unrelated", "")) != 0 || len(chat("invited", "team", "")) != 0 {
		t.Fatal("unexpected Team announcement")
	}
	if got := chat("other", "team", ""); len(got) != 1 || got[0].Notice != event || got[0].Audience != "Team" {
		t.Fatalf("missing Team event: %#v", got)
	}
	// #7789: accept an invitation after publication, without a new share.
	shareCrewUsersForTest(t, externalCommandCrewRoot, "invited")
	team.People[1].Invited = false
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	earlier := chat("invited", "team", "")
	if len(earlier) != 1 || earlier[0].Notice == "" || earlier[0].Notice == event || len(chat("invited", "unrelated", "")) != 0 {
		t.Fatal("earlier share not scoped to the new member and project")
	}
	if len(chat("invited", "team", earlier[0].Notice)) != 0 || len(chat("invited", "team", "")) != 0 || len(chat("other", "team", "")) != 1 {
		t.Fatal("earlier share dismissal must persist for only the new member")
	}
	withdrawals := func(user string) []pluginWithdrawal {
		t.Helper()
		w := httptest.NewRecorder()
		f.api.handleListCompanySkills(w, adminRequest("GET", "/api/company-skills?withdrawals=1", "", &UserClaims{UserID: user, Username: user}, nil))
		var out remoteCompanySkillsListResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.PluginCatalogComplete {
			t.Fatalf("catalog status %d", w.Code)
		}
		return out.Withdrawals
	}
	change := func(teams ...string) {
		t.Helper()
		if _, err := store.UpdateAccess(author, "guide", "users", []string{"other"}, teams); err != nil {
			t.Fatal(err)
		}
	}
	change("team")
	if rows("other", "", 200)[0].Notice != event {
		t.Fatal("repeated access edit created a second alert")
	}
	chat("other", "team", event)
	if rows("other", "", 200)[0].Notice != "" {
		t.Fatal("dismissal lost across sessions")
	}
	change()
	lost := withdrawals("invited")
	if len(lost) != 1 || lost[0].Event == "" || len(withdrawals("other")) != 0 || len(withdrawals("owner")) != 0 || len(withdrawals("stranger")) != 0 {
		t.Fatal("withdrawal should only reach the recipient who lost access, even if they dismissed the share")
	}
	policy := pluginSharePolicy{complete: true, withdrawals: lost}
	if len(policy.uninstalledNotices(nil)) != 1 || len(policy.uninstalledNotices([]string{"company-plugin:guide"})) != 0 {
		t.Fatal("an installed copy needs its own review instead of a no-install notice")
	}
	policy.complete = false
	if len(policy.uninstalledNotices(nil)) != 0 {
		t.Fatal("incomplete catalog produced a withdrawal")
	}
	if len(rows("other", "", 200)) != 0 {
		t.Fatal("direct permission leaked into Team list")
	}
	change("team")
	if len(withdrawals("invited")) != 0 {
		t.Fatal("restored access retained a withdrawal")
	}
	change()
	if again := withdrawals("invited"); len(again) != 1 || again[0].Event == lost[0].Event {
		t.Fatal("new withdrawal reused a dismissed event")
	}
	change("team")
	if fresh := rows("other", event, 200)[0].Notice; fresh == "" || fresh == event {
		t.Fatal("stale dismissal hid new share")
	} else if len(chat("other", "team", fresh)) != 0 {
		t.Fatal("fresh dismissal lost")
	}
	// Membership changes do not trigger a catalog mutation. The direct grant
	// survives, but a member who joined after publication loses access.
	if len(withdrawals("invited")) != 0 || len(withdrawals("other")) != 0 {
		t.Fatal("unexpected withdrawal while both are members")
	}
	people := team.People
	stopCrewUsersForTest(t, externalCommandCrewRoot)
	team.People = nil
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	removed := withdrawals("invited")
	if len(removed) != 1 || removed[0].Event == lost[0].Event || len(withdrawals("other")) != 0 {
		t.Fatal("membership removal must respect overlapping grants")
	}
	if repeat := withdrawals("invited"); len(repeat) != 1 || repeat[0] != removed[0] {
		t.Fatal("reopening generated a duplicate membership withdrawal")
	}
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other", "invited")
	team.People = people
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if len(withdrawals("invited")) != 0 {
		t.Fatal("membership restored but withdrawal remained")
	}
	if _, err = store.PublishFor(author, "tips", []companyskills.SkillFileInput{{Path: "SKILL.md", Content: "---\nname: tips\ndescription: sample\n---\nexample"}}, "company", nil); err != nil {
		t.Fatal(err)
	}
	if len(chat("other", "unrelated", "")) != 0 || len(chat("other", "", "")) != 0 {
		t.Fatal("company catalog entry leaked into unrelated chat")
	}
	got := chat("other", "team", "")
	if len(got) != 1 || got[0].Audience != "Company" || got[0].ID != "company:tips" {
		t.Fatalf("wrong company notice: %#v", got)
	}
	if len(chat("other", "team", got[0].Notice)) != 0 || len(chat("owner", "team", "")) != 0 {
		t.Fatal("dismissed or self notice")
	}

	// Failure to read membership must not be reported as loss of access.
	dir, err := crewTeamDir("team")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "team.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.api.handleListCompanySkills(w, adminRequest("GET", "/api/company-skills?withdrawals=1", "", &UserClaims{UserID: "invited", Username: "invited"}, nil))
	var partial remoteCompanySkillsListResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &partial) != nil || partial.PluginCatalogComplete || len(partial.Withdrawals) != 0 {
		t.Fatal("partial membership lookup inferred a withdrawal")
	}
}
