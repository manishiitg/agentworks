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
		e = crewTeamRemoteJSON(ctx, user, conn, "GET", "/api/crew-teams/"+url.PathEscape(team)+"/tab", nil, &view)
		e = view.resolve(source, pick, crewTeamNetworkName(conn), out, e)
		if e == nil && pick != "" {
			return conn, team, pick, nil
		}
	} else if placement == "team" {
		b, err := crewroot.ReadSync(source)
		if err == nil && b == nil {
			return zero, "", "", appDestinationError(source, "no_team", "Start Team in this project before sharing.")
		}
		return zero, "", "", appDestinationError(source, "binding_unavailable", "Reconnect this project's Team server and check your sign-in, then retry.")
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
	Team struct {
		On bool `json:"on"`
	} `json:"team"`
	Projects []crewTeamTabOnlineProject `json:"online_projects"`
}

func appDestinationError(source, reason, message string) error {
	log.Printf("[APP_PUBLISH] event=destination_refused project=%q placement=team reason=%s", source, reason)
	return errors.New(message)
}

// A link is not a grant. The chosen project checks ownership and the
// current Team again on review and on installation.
func (v appTeamDestinations) resolve(source, pick, network string, out *appPublishResult, err error) error {
	if err != nil {
		var h *crewRemoteHTTPError
		if errors.As(err, &h) {
			switch h.Status {
			case 401:
				return appDestinationError(source, "sign_in", "Sign in to your Team server again, then retry.")
			case 403:
				return appDestinationError(source, "team_access", "You do not have access to this Team. Ask its owner for access.")
			}
		}
		return appDestinationError(source, "server_unavailable", "Could not reach the Team server. Check the connection and retry.")
	}
	if !v.Team.On {
		return appDestinationError(source, "team_off", "Start Team in this project before sharing.")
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
	if len(seen) == 0 {
		return appDestinationError(source, "no_link", "Link an online project. In its Access → Users, add this Team, or ask the project owner to do it.")
	}
	if pick != "" && !seen[pick] {
		return appDestinationError(source, "link_removed", "This project is no longer linked. Reopen Share to choose an online project.")
	}
	log.Printf("[APP_PUBLISH] event=team_destinations project=%q choices=%d selected=%q", source, len(seen), pick)
	return nil
}

func appDigest(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func appAudience(t dashboardTarget, owner string) (string, string) {
	ids := append(crewCoOwnerIDs(t.Root), owner)
	sort.Strings(ids)
	audience := fmt.Sprintf("%s · All %d people with project access, including linked Teams", t.Title, len(ids))
	if IsLocalMode() {
		audience = t.Title + " · Personal dev box · Only you. No Team access granted"
	}
	return audience, appDigest([]any{t.ID, ids})
}
