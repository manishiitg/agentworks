package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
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

// addTeamPageURL makes an Artifact's link the one its Team can open. Every outcome is logged, so a local link in a reply
// is explained: no team_lookup line at all means the agent never asked for the link. When the Team can't open the page,
// the reply says why and what to do, instead of giving the Mac's own link in silence.
func (api *StreamingAPI) addTeamPageURL(ctx context.Context, c *UserClaims, t dashboardTarget, id, short string, out map[string]any) {
	if !IsLocalMode() || t.Kind != "crew" || id == "" {
		return
	}
	link, reason, err := api.teamPageLink(ctx, c, t, id, short)
	if link != "" {
		// The Team's server copy is the link people get (owner, 18 Dec, #8988); the Mac's own stays as local_url.
		out["local_url"], out["url"] = out["url"], link
		out["shareable"], out["scope"] = true, "team"
		delete(out, "warning")
		out["authentication"] = "Opens for signed-in people in this project's Team. This URL grants no access."
	}
	if reason != "no_team" && reason != "other_caller" {
		out["online_status"] = reason
		if warning := teamPageWarning(reason, link != ""); warning != "" {
			out["warning"] = warning
		}
	}
	actor, detail := "", ""
	if c != nil {
		actor = c.UserID
	}
	if err != nil {
		detail = dashboardFailureReason(err)
	}
	logOnChange("artifact_link:"+t.ID+":"+id+":"+actor, "[DASHBOARD_LINK] event=team_lookup project=%q artifact=%q actor=%q reason=%s detail=%q", t.ID, id, actor, reason, detail)
}

// teamPageLink is the Team server's link to an Artifact on this Mac, or why there is none.
func (api *StreamingAPI) teamPageLink(ctx context.Context, c *UserClaims, t dashboardTarget, id, short string) (link, reason string, err error) {
	if c == nil || c.UserID != GetDefaultUserID() || c.Provider == "bot_route" {
		return "", "other_caller", nil
	}
	if pair, err := crewroot.ReadSync(t.ID); err != nil || pair == nil || pair.PeerProjectID == "" {
		return "", "no_team", err
	}
	code := short[strings.LastIndex(short, "/")+1:]
	if !validDashboardShortCode(code) {
		return "", "no_short_link", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_, b, conn, err := api.desktopCrewChatBinding(ctx, t.ID)
	if err != nil {
		return "", "not_connected", err
	}
	if conn.Kind == "ssh" || !strings.HasPrefix(conn.Server, "https://") {
		return "", "no_https_server", nil
	}
	source, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: t.Root, Action: "get", ID: id})
	if err != nil || source.Snapshot == nil {
		return "", "page_unreadable", err
	}
	if !source.Snapshot.Artifact || source.Snapshot.Motion {
		return "", "not_artifact", nil
	}
	page, err := dashboardTeamPage(*source.Snapshot)
	if err != nil {
		return "", "page_unreadable", err
	}
	// A copy from before copies carried the title, description and icon (#8959) is current too.
	bare, _ := dashboards.SelfContained(source.Snapshot.Files)
	var copy remoteTeamPage
	if err = crewTeamRemoteJSON(ctx, c.UserID, conn, http.MethodGet, "/api/dashboards/by-code/"+code, nil, &copy); err != nil {
		return "", firstNonEmptyTrimmed(teamCopyStopped(t.ID, id, page), "unavailable"), err
	}
	link, current := verifiedTeamPageURL(conn.Server, b.PeerProjectID, t.ID, id, code, source.Snapshot.Title, []string{page, bare}, copy)
	switch {
	case link == "":
		return "", "copy_mismatch", nil
	case current:
		return link, "verified", nil
	}
	// The copy there is this page, one version behind until the next sync, unless this version can't be copied.
	return link, firstNonEmptyTrimmed(teamCopyStopped(t.ID, id, page), "updating"), nil
}

// teamCopyStopped is why this Mac holds no Team copy of the page as it is now, "" when it does.
func teamCopyStopped(project, id, page string) string {
	if dashboardTeamChoice(project, id) == dashboardTeamStopped {
		return "stopped_sharing"
	}
	if len(page) > dashboardTeamMaxBytes {
		return "too_large"
	}
	if place, err := crewTeamArtifactsPlaceFor(project, ""); err == nil {
		if _, ok := place.own(project, id); !ok {
			return "not_copied"
		}
	}
	return ""
}

// teamPageWarning tells the agent what to say when the Team can't open the page as it is now.
func teamPageWarning(reason string, linked bool) string {
	why := "The Team's copy could not be confirmed just now; ask for the link again in a moment."
	switch reason {
	case "verified", "updating":
		return ""
	case "too_large":
		why = fmt.Sprintf("With its images the page is over the %d MiB a Team copy may be; offer to use smaller images.", dashboardTeamMaxBytes>>20)
	case "stopped_sharing":
		why = "Sharing this page with the Team was stopped; offer to turn it on again (share_dashboard_with_team mode=on)."
	case "not_copied":
		why = "It has no Team copy yet. A copy is made right after a save, so ask for the link again; if there is still none, share_dashboard_with_team mode=on makes it."
	case "not_connected":
		why = "This Mac is not connected to the Team's server for this project right now."
	}
	if linked {
		return "The Team's link opens an earlier version of this page. " + why
	}
	return "This link opens only on this computer; nobody else in the Team can open it. Say that plainly with the reason, never hand it over as if it could be shared. " + why
}
