package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Resolve only links of this source project. A posted machine ID alone is not a grant.
func (api *StreamingAPI) appDestination(ctx context.Context, user, source, pick, placement string, out *appPublishResult) (desktopConnection, string, string, error) {
	var zero desktopConnection
	if placement != "" && placement != "team" && placement != "machine" {
		return zero, "", "", fmt.Errorf("Choose Team sharing or a personal dev box")
	}
	machine := strings.HasPrefix(pick, "ssh:")
	if pick != "" && ((placement == "team" && machine) || (placement == "machine" && !machine)) {
		log.Printf("[APP_PUBLISH] event=destination_refused project=%q placement=%s reason=placement_mismatch", source, placement)
		return zero, "", "", fmt.Errorf("Choose a destination matching the selected placement")
	}
	log.Printf("[APP_PUBLISH] event=destination_review project=%q placement=%q selected=%t", source, placement, pick != "")
	var machines []machineChatTarget
	if placement != "team" && (pick == "" || machine) {
		machines, _ = machineChatTargets(ctx, user, source)
	}
	for _, m := range machines {
		key := "ssh:" + m.connection.ID + ":" + m.link.ProjectID
		label := fmt.Sprintf("Dev box · %s · %s · %s", sshConnectionDisplayName(m.connection), m.link.ProjectName, firstNonEmptyTrimmed(m.link.Folder, m.link.Workspace, m.link.ProjectID))
		if reason, _ := desktopAgentNetworkConnSkipReason(user, m.connection); reason != "" {
			label += " · Offline"
			out.Blocked = append(out.Blocked, key)
		}
		out.Projects = append(out.Projects, appChoice{key, label})
		if pick == key {
			conn, e := handoffMachine(ctx, user, source, m.connection.ID, m.link.ProjectID)
			return conn, "", m.link.ProjectID, e
		}
	}
	if placement == "machine" && pick == "" && len(out.Projects) > 0 {
		return zero, "", "", nil
	}
	if machine || placement == "machine" {
		return zero, "", "", fmt.Errorf("Reconnect the linked dev box and review its project again")
	}
	local, binding, conn, e := api.desktopCrewChatBinding(ctx, source)
	if e == nil && local.UserID == user {
		var view appTeamDestinations
		team := binding.PeerProjectID
		route := "/api/crew-teams/" + url.PathEscape(team) + "/tab"
		if pick == "" {
			route += "?share_destinations=1"
		}
		e = crewTeamRemoteJSON(ctx, user, conn, "GET", route, nil, &view)
		e = view.resolve(source, pick, crewTeamNetworkName(conn), out, e)
		if e == nil && pick != "" {
			return conn, team, pick, nil
		}
		if e == nil && pick == "" {
			// No pick yet: the picker shows the projects found, plus a new online project (#8041).
			return zero, "", "", nil
		}
	} else if placement == "team" {
		b, err := crewroot.ReadSync(source)
		if err == nil && b == nil {
			return zero, "", "", &appDestinationFailure{reason: "no_team", message: "Start Team in this project before sharing."}
		}
		return zero, "", "", &appDestinationFailure{reason: "binding_unavailable", message: "Reconnect this project's Team server and check your sign-in, then retry."}
	}
	if pick == "" && len(out.Projects) > 0 {
		return zero, "", "", nil
	}
	if placement == "team" && e != nil {
		return zero, "", "", e
	}
	return zero, "", "", fmt.Errorf("Choose a connected Team project or a linked dev box you own")
}

type appTeamDestinations struct {
	Unavailable int `json:"unavailable,omitempty"`
	Team        struct {
		On bool `json:"on"`
	} `json:"team"`
	Projects []crewTeamTabOnlineProject `json:"online_projects"`
}

type appDestinationFailure struct {
	reason, message string
	status          int
}

func (e *appDestinationFailure) Error() string { return e.message }

// Only local reason codes and numeric upstream statuses are safe for logs.
// Remote messages can contain user data.
func appRefusal(err error) (string, int) {
	var dest *appDestinationFailure
	var httpErr *crewRemoteHTTPError
	var transport *crewRemoteTransportError
	switch {
	case errors.As(err, &dest):
		return dest.reason, dest.status
	case errors.As(err, &httpErr):
		return "remote_refusal", httpErr.Status
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", 0
	case errors.Is(err, context.Canceled):
		return "canceled", 0
	case errors.As(err, &transport):
		return "server_unavailable", 0
	default:
		return "check_failed", 0
	}
}

// A link is not a grant. The chosen project checks ownership and the
// current Team again on review and on installation.
func (v appTeamDestinations) resolve(source, pick, network string, out *appPublishResult, err error) error {
	if err != nil {
		var h *crewRemoteHTTPError
		if errors.As(err, &h) {
			switch h.Status {
			case 401:
				return &appDestinationFailure{status: h.Status, reason: "sign_in", message: "Sign in to your Team server again, then retry."}
			case 403:
				return &appDestinationFailure{status: h.Status, reason: "team_access", message: "You do not have access to this Team. Ask its owner for access."}
			}
			return &appDestinationFailure{reason: "team_response", status: h.Status, message: "The Team server could not load the project list. Retry."}
		}
		reason, _ := appRefusal(err)
		if reason == "check_failed" {
			reason = "invalid_team_response"
		}
		return &appDestinationFailure{reason: reason, message: "Could not load the Team server’s project list. Check the connection and retry."}
	}
	if !v.Team.On {
		return &appDestinationFailure{reason: "team_off", message: "Start Team in this project before sharing."}
	}
	seen := map[string]bool{}
	names := map[string]string{}
	for _, p := range v.Projects {
		if p.ProjectID != "" {
			names[p.ProjectID] = p.Name
		}
	}
	counts := map[string]int{}
	for _, name := range names {
		counts[name]++
	}
	for _, p := range v.Projects {
		if p.ProjectID == "" || seen[p.ProjectID] {
			continue
		}
		seen[p.ProjectID] = true
		label := fmt.Sprintf("%s · %s", p.Name, network)
		if counts[p.Name] > 1 || p.Name == "" {
			label += " · " + p.ProjectID
		}
		out.Projects = append(out.Projects, appChoice{p.ProjectID, label})
	}
	out.Unavailable = v.Unavailable
	if len(seen) == 0 && pick == "" && featureflags.On("app_groups") {
		// Move online always offers a new online project, so no usable Team project is not a dead end (#8041).
		log.Printf("[APP_GROUPS] event=destinations project=%q choices=0 unavailable=%d offer=new_project", source, v.Unavailable)
		return nil
	}
	if len(seen) == 0 && v.Unavailable > 0 {
		return &appDestinationFailure{reason: "no_eligible_destination", message: "No linked project is available for sharing. Ask the project owner to check the Team link and sharing settings."}
	}
	if len(seen) == 0 {
		return &appDestinationFailure{reason: "no_link", message: "Link an online project. In its Access → Users, add this Team, or ask the project owner to do it."}
	}
	if pick != "" && !seen[pick] {
		return &appDestinationFailure{reason: "link_removed", message: "This project is no longer linked. Reopen Share to choose an online project."}
	}
	log.Printf("[APP_PUBLISH] event=team_destinations project=%q choices=%d selected=%q", source, len(seen), pick)
	return nil
}

func appDigest(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func appAudience(t dashboardTarget, owner string) (string, string) {
	ids := []string{owner}
	if !IsLocalMode() {
		// The sender may be a member. Bind review to the actual audience, including the main owner once.
		ids = projectAgentAudience(t.ID)
	}
	sort.Strings(ids)
	audience := fmt.Sprintf("%s · All %d people with project access, including linked Teams", t.Title, len(ids))
	if IsLocalMode() {
		audience = t.Title + " · Personal dev box · Only you. No Team access granted"
	}
	return audience, appDigest([]any{t.ID, ids})
}

// Only a Share review needs these checks. Do not change the ordinary Team
// directory or use permission to make agents as permission to publish an app.
func (api *StreamingAPI) shareDestinations(ctx context.Context, c *UserClaims, team crewTeam, projects []crewTeamTabOnlineProject) appTeamDestinations {
	var out appTeamDestinations
	out.Team.On = team.On
	for _, p := range projects {
		id := p.ProjectID
		reason := "team_access"
		if team.On && !IsLocalMode() {
			_, stage, err := api.checkShareDestination(ctx, c, team, id)
			if err == nil {
				out.Projects = append(out.Projects, p)
				continue
			}
			reason = stage
		}
		out.Unavailable++
		logOnChange("share_choice|"+team.ProjectID+"|"+c.UserID+"|"+id, "[APP_PUBLISH] event=destination_skipped project=%q target=%q actor=%q reason=%s", team.ProjectID, id, c.UserID, reason)
	}
	return out
}

// Shared by discovery, destination review and final publication. The review key
// still binds publication to the current audience and the reviewed revision.
func (api *StreamingAPI) checkShareDestination(ctx context.Context, c *UserClaims, team crewTeam, id string) (dashboardTarget, string, error) {
	var t dashboardTarget
	var e error
	if IsLocalMode() {
		crew, _, _, ok := api.externalCrewResolve(ctx, c, id)
		if !ok || !crew.OwnedByCaller || crew.OwnerID != c.UserID {
			return dashboardTarget{}, "project_owner", fmt.Errorf("Choose an online project you own")
		}
		t, e = api.dashboardTarget(ctx, c, crew.Binding.WorkspacePath)
	} else {
		if reason := teamSpaceRefusal(team, c, id); reason != "" {
			return dashboardTarget{}, reason, fmt.Errorf("Choose a server project belonging to this Team")
		}
		t, e = api.dashboardTarget(ctx, c, crewProjectRootByID(id))

	}
	if e != nil || t.ID != id || !dashboardAuthoringAllowed(c, &t) {
		return dashboardTarget{}, "author_access", fmt.Errorf("App editing access is required")
	}
	if p, e := readPublishedProject(ctx, t.Root); e != nil || p != nil {
		return dashboardTarget{}, "project_owner", fmt.Errorf("Choose an editable online project")
	}
	state, e := api.readRunShare(ctx, c, t)
	if e != nil || state.Mode != runSharePrivate {
		return dashboardTarget{}, "audience_check", fmt.Errorf("This project shares pages beyond its Team. Choose a Team-only project")
	}
	return t, "audience_check", nil
}
