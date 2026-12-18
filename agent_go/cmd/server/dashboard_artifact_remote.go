package server

import (
	"context"
	"net/http"
	"net/url"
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

// Never infer a remote URL from a local code alone. Verify the actual signed-in
// reader route, including its Team and the full current self-contained document.
func verifiedTeamPageURL(server, team, project, id, code, title, page string, got remoteTeamPage) string {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !validDashboardShortCode(code) || !got.TeamCopy || team == "" || got.Team != team {
		return ""
	}
	meta := map[string]any{}
	addShareabilityMetadata(meta, server)
	if meta["shareable"] != true {
		return ""
	}
	if got.HTML != dashboardTeamStamp(page, dashboardTeamMark{ID: id, Project: project, Code: code, By: got.By, Title: title}) {
		return ""
	}
	return strings.TrimRight(server, "/") + "/d/" + code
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
	page, err := dashboards.SelfContained(source.Snapshot.Files)
	if err != nil {
		return
	}
	var copy remoteTeamPage
	reason := "unavailable"
	if crewTeamRemoteJSON(ctx, c.UserID, conn, http.MethodGet, "/api/dashboards/by-code/"+code, nil, &copy) == nil {
		reason = "copy_mismatch"
		if link := verifiedTeamPageURL(conn.Server, b.PeerProjectID, t.ID, id, code, source.Snapshot.Title, page, copy); link != "" {
			// The Team's server copy is the link people get (owner, 18 Dec, #8988); the Mac's own stays as local_url.
			out["local_url"], out["url"] = out["url"], link
			out["shareable"], out["scope"] = true, "team"
			delete(out, "warning")
			out["authentication"] = "Opens for signed-in people in this project's Team. This URL grants no access."
			reason = "verified"
		}
	}
	out["online_status"] = reason
	logOnChange("artifact_link:"+t.ID+":"+id+":"+c.UserID, "[DASHBOARD_LINK] event=team_lookup project=%q artifact=%q actor=%q reason=%s", t.ID, id, c.UserID, reason)
}
