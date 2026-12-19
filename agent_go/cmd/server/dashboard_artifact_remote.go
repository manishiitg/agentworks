package server

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

type remoteTeamPage struct {
	TeamCopy bool   `json:"team_copy"`
	Team     string `json:"team_project_id"`
	HTML     string `json:"html"`
	By       string `json:"shared_by"`
}

// Never infer a remote URL from a local code alone. Verify the actual signed-in reader route, its Team and the copy's
// stamp: which project, page and code it is. current is false while the server still has an earlier version; the link
// is the same page and shows the new version once the Team's folder has synced. pages are the forms a current copy may have.
func verifiedTeamPageURL(server, team, project, id, code, title string, pages []string, got remoteTeamPage) (link string, current bool) {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !validDashboardShortCode(code) || !got.TeamCopy || team == "" || got.Team != team {
		return "", false
	}
	meta := map[string]any{}
	addShareabilityMetadata(meta, server)
	if meta["shareable"] != true {
		return "", false
	}
	var copied crewTeamArtifact
	copied.readStamp([]byte(got.HTML[:min(len(got.HTML), 8<<10)]))
	if !copied.ownedBy(project, id) || copied.Code != code {
		return "", false
	}
	mark := dashboardTeamMark{ID: id, Project: project, Code: code, By: got.By, Title: title}
	current = slices.ContainsFunc(pages, func(page string) bool { return got.HTML == dashboardTeamStamp(page, mark) })
	return strings.TrimRight(server, "/") + "/d/" + code, current
}

func (api *StreamingAPI) addTeamPageURL(ctx context.Context, c *UserClaims, t dashboardTarget, id, short string, out map[string]any) {
	if !IsLocalMode() || t.Kind != "crew" || id == "" || short == "" || c == nil || c.UserID != GetDefaultUserID() || c.Provider == "bot_route" {
		return
	}
	code := short[strings.LastIndex(short, "/")+1:]
	if !validDashboardShortCode(code) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	local, b, conn, err := api.desktopCrewChatBinding(ctx, t.ID)
	if err != nil || local.UserID != c.UserID || conn.Kind == "ssh" || !strings.HasPrefix(conn.Server, "https://") {
		return
	}
	source, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: t.Root, Action: "get", ID: id})
	if err != nil || source.Snapshot == nil || !source.Snapshot.Artifact {
		return
	}
	page, err := dashboardTeamPage(*source.Snapshot)
	if err != nil {
		return
	}
	// A copy from before copies carried the title, description and icon (#8959) is current too.
	bare, _ := dashboards.SelfContained(source.Snapshot.Files)
	var copy remoteTeamPage
	reason := "unavailable"
	if crewTeamRemoteJSON(ctx, c.UserID, conn, http.MethodGet, "/api/dashboards/by-code/"+code, nil, &copy) == nil {
		reason = "copy_mismatch"
		if link, current := verifiedTeamPageURL(conn.Server, b.PeerProjectID, t.ID, id, code, source.Snapshot.Title, []string{page, bare}, copy); link != "" {
			// The Team's server copy is the link people get (owner, 18 Dec, #8988); the Mac's own stays as local_url.
			out["local_url"], out["url"] = out["url"], link
			out["shareable"], out["scope"] = true, "team"
			delete(out, "warning")
			out["authentication"] = "Opens for signed-in people in this project's Team. This URL grants no access."
			if reason = "verified"; !current {
				reason = "updating" // the copy there is this page, one version behind until the next sync
			}
		}
	}
	out["online_status"] = reason
	logOnChange("artifact_link:"+t.ID+":"+id+":"+c.UserID, "[DASHBOARD_LINK] event=team_lookup project=%q artifact=%q actor=%q reason=%s", t.ID, id, c.UserID, reason)
}
