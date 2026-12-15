package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Move online's "New online project…" (#8041, owner 15 Dec 2026): the picker always offers a new online project, so
// an app always has somewhere to go even when no Team project takes apps from this person. It checks the Team first
// (the same Team view Continue online reads) and makes nothing when the Team is off or the person is not in it.
func (api *StreamingAPI) newAppProject(ctx context.Context, user, source, name string) (appChoice, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return appChoice{}, &appDestinationFailure{reason: "name_invalid", message: "Give the new online project a name of up to 80 characters."}
	}
	_, binding, conn, err := api.desktopCrewChatBinding(ctx, source)
	if err != nil {
		log.Printf("[APP_GROUPS] event=new_project project=%q created=false reason=no_team", source)
		return appChoice{}, &appDestinationFailure{reason: "no_team", message: "Turn on this project's Team in the Team panel, then move the app."}
	}
	var view continueTeamView
	if err := crewTeamRemoteJSON(ctx, user, conn, http.MethodGet, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/tab", nil, &view); err != nil {
		reason, status := appRefusal(err)
		log.Printf("[APP_GROUPS] event=new_project project=%q created=false reason=%s status=%d", source, reason, status)
		return appChoice{}, &appDestinationFailure{reason: reason, status: status, message: conn.Name + " could not be reached. Check your sign-in and try again."}
	}
	if !view.Team.On || !(view.CanSwitch || view.CanLeave) {
		log.Printf("[APP_GROUPS] event=new_project project=%q created=false team_on=%t member=%t reason=team_unavailable", source, view.Team.On, view.CanSwitch || view.CanLeave)
		return appChoice{}, &appDestinationFailure{reason: "team_unavailable", message: "This project's Team is off or you are not in it. Turn it on in the Team panel, then try again."}
	}
	raw, err := api.createOnlineProjectFromMac(ctx, user, source, conn, name)
	if err != nil {
		reason, status := appRefusal(err)
		log.Printf("[APP_GROUPS] event=new_project project=%q created=false reason=%s status=%d", source, reason, status)
		return appChoice{}, &appDestinationFailure{reason: "create_failed", status: status, message: "Could not make the online project. Try again."}
	}
	var made struct {
		Project string `json:"project"`
		Name    string `json:"name"`
		Team    string `json:"team"`
	}
	_ = json.Unmarshal([]byte(raw), &made)
	if made.Project == "" || made.Team != "in its Users" {
		log.Printf("[APP_GROUPS] event=new_project project=%q target=%q created=%t team_added=false reason=team_not_added", source, made.Project, made.Project != "")
		return appChoice{}, &appDestinationFailure{reason: "team_not_added", message: "The online project was made, but this project's Team could not be added to it. Add the Team from that project's People list, then try again."}
	}
	log.Printf("[APP_GROUPS] event=new_project project=%q target=%q created=true team_added=true", source, made.Project)
	return appChoice{made.Project, made.Name}, nil
}

// appMoveAllowed: Move online is offered only when this Mac project's Team is on (owner, 15 Dec 2026). A project
// without a Team has nowhere online to take its apps, so the button is not shown at all.
func (api *StreamingAPI) appMoveAllowed(ctx context.Context, project string) bool {
	_, _, _, err := api.desktopCrewChatBinding(ctx, project)
	allowed := err == nil
	reason := "team_on"
	if !allowed {
		reason = "no_team"
	}
	logOnChange("app_move_allowed:"+project, "[APP_GROUPS] event=move_online_offered project=%s offered=%t reason=%s", project, allowed, reason)
	return allowed
}
