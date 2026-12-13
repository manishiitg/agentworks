package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strings"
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
		var view struct {
			Projects []crewTeamTabOnlineProject `json:"online_projects"`
		}
		team := binding.PeerProjectID
		e = crewTeamRemoteJSON(ctx, user, conn, "GET", "/api/crew-teams/"+url.PathEscape(team)+"/tab", nil, &view)
		if e == nil {
			for _, p := range view.Projects {
				if p.ProjectID == "" {
					continue
				}
				out.Projects = append(out.Projects, appChoice{p.ProjectID, fmt.Sprintf("Online · %s · %s · %s", p.Name, crewTeamNetworkName(conn), p.ProjectID)})
			}
			if pick != "" && appSelected(appChoiceIDs(out.Projects), pick) {
				return conn, team, pick, nil
			}
		}
	}
	if pick == "" && len(out.Projects) > 0 {
		return zero, "", "", nil
	}
	if placement == "team" {
		return zero, "", "", fmt.Errorf("Connect this project to a Team and choose its online project")
	}
	return zero, "", "", fmt.Errorf("Choose a connected Team project or a linked dev box you own")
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
