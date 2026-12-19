package server

import (
	"encoding/json"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

func grantBase(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	m := map[string]any{}
	addShareabilityMetadata(m, raw)
	if m["shareable"] != true {
		return ""
	}
	return strings.TrimRight(raw, "/")
}
func grantManager(c *UserClaims) bool {
	return c != nil && c.UserID != "" && c.Provider != "bot_route" && dashboardReadPurposeAllowed(c) && dashboardAuthoringAllowed(c, nil)
}
func grantResult(w http.ResponseWriter, c *UserClaims, q artifactGrantRequest, shares []artifactGrant, err error) {
	w.Header().Set("Cache-Control", "no-store")
	actor := ""
	if c != nil {
		actor = c.UserID
	}
	if err != nil {
		log.Printf("[ARTIFACT_SHARE] event=refused actor=%q mode=%q reason=%q status=%d", actor, q.Mode, err.Error(), wf.StatusCode(err))
		dashboardError(w, err)
		return
	}
	logOnChange("artifact_grant:"+actor+":"+q.Mode, "[ARTIFACT_SHARE] event=managed actor=%q mode=%q project=%q page=%q access=%q count=%d", actor, q.Mode, q.Project, q.Page, q.Access, len(shares))
	out := map[string]any{"shares": shares, "revoked": q.Mode == "revoke"}
	if _, team := crewTeamCopyHere(q.Project); team && len(shares) > 0 && q.Mode != "revoke" {
		out["note"] = "These are separate fixed copies, not the Team's link. When giving links, call dashboard action=link and put its Team link first; name a public one as public."
	}
	externalJSON(w, out)
}
func (api *StreamingAPI) receiveArtifactGrant(w http.ResponseWriter, r *http.Request) {
	c := GetUserFromContext(r.Context())
	var q artifactGrantRequest
	if IsLocalMode() || !grantManager(c) || c.AccessToken != nil || isDirectTunnelRequest(r) {
		grantResult(w, c, q, nil, missingArtifactGrant)
		return
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6*artifactGrantLimit+(1<<20)))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || q.Account != c.UserID || q.Project == "" || q.Page == "" {
		grantResult(w, c, artifactGrantRequest{}, nil, missingArtifactGrant)
		return
	}
	if q.Access == "public" && (q.Mode == "publish" || q.Mode == "update") {
		q.Image = grantPreviewImage(r.Context(), c, q)
	}
	shares, err := manageHostedArtifact(c, q)
	grantResult(w, c, q, shares, err)
}
func manageHostedArtifact(c *UserClaims, q artifactGrantRequest) ([]artifactGrant, error) {
	base := grantBase(publicBaseURL())
	dir, err := artifactGrantDir()
	if err != nil || base == "" || !crewTeamAccountActive(c.UserID) {
		return nil, dashboardFailure(503, "Online sharing is unavailable.")
	}
	var ids []string
	if q.Mode == "recipients" || q.Mode == "publish" && q.Access == "people" {
		if len(q.Emails) == 0 || len(q.Emails) > 200 {
			return nil, dashboardFailure(400, "Provide the selected accounts.")
		}
		directory, err := loadUserDirectory()
		if err != nil || directory == nil {
			return nil, dashboardFailure(503, "Account lookup unavailable.")
		}
		people, unknown := resolveShareEmails(directory, q.Emails)
		if len(unknown) > 0 || len(people) == 0 {
			return nil, dashboardFailure(400, "Not all recipients are active accounts.")
		}
		for _, p := range people {
			if p.ID == c.UserID || !userAllowedProduct(&UserClaims{UserID: p.ID}, crewProfileID) {
				return nil, dashboardFailure(400, "Choose eligible recipients other than the owner.")
			}
			ids = append(ids, p.ID)
		}
		slices.Sort(ids)
	} else if len(q.Emails) > 0 {
		return nil, dashboardFailure(400, "Use recipients to change the named audience.")
	}
	out, err := artifactGrants(dir, base, c.UserID, q, ids)
	if err == nil && len(out) > 0 {
		dir, _ := loadUserDirectory()
		for i := range out {
			out[i].People = peopleForIDs(dir, out[i].Readers)
		}
	}
	return out, err
}
func (api *StreamingAPI) artifactShareCall(w http.ResponseWriter, r *http.Request, c *UserClaims, workspace string, q artifactGrantRequest) {
	deny := func(err error) { grantResult(w, c, q, nil, err) }
	if !grantManager(c) || isDirectTunnelRequest(r) {
		deny(missingArtifactGrant)
		return
	}
	if !IsLocalMode() {
		// Account recovery does not confer project access, or allow uploading arbitrary content.
		if c.AccessToken != nil && (c.AccessToken.ProjectID != "" || c.AccessToken.FileGuard != nil || !c.AccessToken.AllCrews || !c.AccessToken.Allows("crews:write")) || q.Mode == "publish" || q.Mode == "update" {
			deny(missingArtifactGrant)
			return
		}
		shares, err := manageHostedArtifact(c, q)
		grantResult(w, c, q, shares, err)
		return
	}
	t, err := api.dashboardTarget(r.Context(), c, workspace)
	if err != nil || c.UserID != GetDefaultUserID() || t.Kind != "crew" || dashboardFileGuard(c) != nil && !dashboardFileGuard(c).Allows(dashboards.StatePath(q.Page), false) || !dashboardAuthoringAllowed(c, &t) || !dashboardPublicMainOwner(r.Context(), c, t) || q.Page == "" {
		deny(missingArtifactGrant)
		return
	}
	artifactGrantMu.Lock()
	defer artifactGrantMu.Unlock()
	receipt, err := artifactReceipt(c.UserID, t.ID, q.Page)
	if err != nil {
		deny(dashboardFailure(503, "Cannot read the saved share destination."))
		return
	}
	conn, err := api.grantConnection(r.Context(), c.UserID, t.ID, q.Page, receipt)
	if err != nil || grantBase(conn.Server) == "" || conn.Kind == "ssh" || conn.User.ID == "" {
		deny(dashboardFailure(409, "Connected server unavailable. No change confirmed."))
		return
	}
	q.Account = conn.User.ID
	q.Project = t.ID
	if q.Mode == "publish" || q.Mode == "update" {
		if q.Access != "people" && q.Access != "public" {
			deny(dashboardFailure(400, "Specify people or public."))
			return
		}
		res, err := dashboardWorkspaceRequest(r.Context(), dashboards.Request{Root: t.Root, Action: "get", ID: q.Page, Guard: dashboardFileGuard(c)})
		if err != nil || res.Snapshot == nil || res.Dashboard == nil || !res.Dashboard.Managed || res.Dashboard.ID != q.Page || !res.Snapshot.Artifact || res.Snapshot.Motion {
			deny(missingArtifactGrant)
			return
		}
		if res.Dashboard.Revision != q.Revision || q.Revision == "" {
			deny(dashboardFailure(409, "Read the current Artifact revision before sharing."))
			return
		}
		q.Title, q.Description, q.Icon, q.Image = res.Snapshot.Title, res.Snapshot.Description, dashboards.IconURL(res.Snapshot.Icon), imageDataURL(t.ID, q.Page, res.Snapshot)
		q.HTML, err = dashboards.SelfContained(res.Snapshot.Files)
		q.HTML = dashboards.WithHead(q.HTML, *res.Snapshot)
		if err != nil || len(q.HTML) > artifactGrantLimit {
			deny(dashboardFailure(422, "Use a self-contained Artifact smaller than 1.5 MB for the signed-in viewer."))
			return
		}
		if secret, checked := api.dashboardPublicSecretIn(r.Context(), t, c.UserID, q.Title+"\n"+q.HTML); !checked || secret != "" {
			deny(dashboardFailure(422, "Cannot confirm the page is free of credentials."))
			return
		}
	}
	if q.Mode == "publish" {
		receipt.IDs["connection"] = conn.ID
		receipt.IDs["account"] = conn.User.ID
		receipt.IDs["server"] = conn.Server
		receipt.IDs["pending"] = "true"
		if receipt.save() != nil {
			deny(dashboardFailure(503, "Could not save the share destination."))
			return
		}
	}
	result, err := remoteGrant(r.Context(), c.UserID, conn, q)
	if err != nil {
		deny(err)
		return
	}
	if receipt.IDs["connection"] != "" {
		if q.Mode == "list" {
			delete(receipt.IDs, "people")
			delete(receipt.IDs, "public")
		}
		if q.Mode == "revoke" {
			for _, key := range []string{"people", "public"} {
				if receipt.IDs[key] == q.ID {
					delete(receipt.IDs, key)
				}
			}
		}
		for _, g := range result.Shares {
			receipt.IDs[g.Access] = g.ID
			receipt.Revision = g.Revision
		}
		if q.Mode == "list" || q.Mode == "publish" {
			delete(receipt.IDs, "pending")
		}
		if receipt.save() != nil {
			log.Printf("[ARTIFACT_SHARE] event=receipt_failed actor=%q reason=write", c.UserID)
		}
	}
	grantResult(w, c, q, result.Shares, nil)
}
