package server

// teamSpaceRefusal checks the current server-side link, not a project ID supplied
// by a Mac. Discovery and receive must agree even after a membership change.
func teamSpaceRefusal(team crewTeam, c *UserClaims, id string) string {
	reason := ""
	switch {
	case IsLocalMode() || c == nil || c.Scope != "" || c.AccessToken != nil:
		return "signed_in_server_required"
	case !team.On || !team.member(c.UserID) || !crewTeamAccountActive(c.UserID):
		reason = "not_team_member"
	case !team.hasProject(id):
		reason = "unlinked_project"
	case !crewLivesOnServer(id) || crewRelayTwin(id):
		reason = "not_online"
	}
	event := "linked"
	if reason != "" {
		event = "refused"
	}
	logOnChange("online_space|"+team.ProjectID+"|"+id+"|"+c.UserID, "[ONLINE_SPACE] event=%s team=%q project=%q actor=%q space=team reason=%s", event, team.ProjectID, id, c.UserID, firstNonEmptyTrimmed(reason, "joined_member"))
	return reason
}
