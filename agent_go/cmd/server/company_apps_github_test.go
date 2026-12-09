package server

import "testing"

// GitHub as a company app (owner, 9 Dec): its state comes from the person's GitHub connection for the project, it is
// offered only to the project's owner (who picks its GitHub account) and not on an unlinked Mac project (gh login),
// and it waits for the admin only when a new sign-in is needed.
func TestCompanyGitHubStateFollowsTheProjectsGitHubConnection(t *testing.T) {
	cases := []struct {
		name            string
		in              companyGitHubDecision
		state, id, skip string
	}{
		{"selected here", companyGitHubDecision{Selected: "a1", Saved: []string{"a1"}}, "connected", "a1", ""},
		{"saved, not used here", companyGitHubDecision{Saved: []string{"b2"}, AppReady: true}, "use_here", "b2", ""},
		{"saved works without the company app", companyGitHubDecision{Saved: []string{"b2"}}, "use_here", "b2", ""},
		{"none yet", companyGitHubDecision{AppReady: true}, "connect", "", ""},
		{"none yet, no company app", companyGitHubDecision{}, "waiting_for_admin", "", ""},
		{"selection broken", companyGitHubDecision{SelectionBad: true, AppReady: true}, "sign_in_again", "", ""},
		{"not the project's owner", companyGitHubDecision{NotOwner: true, AppReady: true}, "", "", "not_project_owner"},
		{"unlinked Mac project", companyGitHubDecision{MacUsesGH: true, AppReady: true}, "", "", "mac_uses_gh"},
		{"list without a project", companyGitHubDecision{NoProject: true, AppReady: true}, "connect", "", ""},
	}
	for _, c := range cases {
		state, id, skip := c.in.state()
		if state != c.state || id != c.id || skip != c.skip {
			t.Errorf("%s: got (%q, %q, %q), want (%q, %q, %q)", c.name, state, id, skip, c.state, c.id, c.skip)
		}
	}
}
