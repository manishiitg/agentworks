package server

import (
	"html"
	"log"
	"net/http"
	"strconv"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// Only this isolated copy is reachable. The signed-in route also provides a
// discussion for signed-in viewers of a public link, not anonymous writes.
func serveArtifactGrant(w http.ResponseWriter, r *http.Request, id string, public, comments bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	deny := func() {
		logOnChange("artifact_refused:"+(artifactGrant{ID: id}).key(), "[ARTIFACT_SHARE] event=refused public=%t comments=%t reason=unavailable", public, comments)
		http.NotFound(w, r)
	}
	if IsLocalMode() || isDirectTunnelRequest(r) {
		deny()
		return
	}
	actor := ""
	if !public {
		c := GetUserFromContext(r.Context())
		if !dashboardReadPurposeAllowed(c) || c.AccessToken != nil || c.Provider == "bot_route" || !crewTeamAccountActive(c.UserID) {
			deny()
			return
		}
		actor = c.UserID
	}
	var change artifactCommentChange
	if comments && r.Method == http.MethodPost {
		var ok bool
		change, ok = decodeArtifactCommentChange(w, r)
		if !ok {
			return
		}
	}
	dir, err := artifactGrantDir()
	if err != nil {
		deny()
		return
	}
	artifactGrantMu.RLock()
	g, err := readArtifactGrant(dir, id)
	if err != nil || !g.visibleTo(actor, public) || !crewTeamAccountActive(g.Owner) {
		artifactGrantMu.RUnlock()
		deny()
		return
	}
	if comments {
		// Bind discussion to the share, never the source slug or Team folder.
		root, key := "artifact-share:"+g.key(), "page"
		made := actor == g.Owner
		if r.Method == http.MethodPost {
			// The maker's Mac also marks comments sent to its agent and posts the agent's answers (#8943).
			_, err = changeArtifactTeamComments(r.Context(), root, key, actor, made, change)
			if err != nil {
				artifactGrantMu.RUnlock()
				dashboardError(w, err)
				return
			}
			log.Printf("[ARTIFACT_SHARE] event=comment actor=%q item=%.12s action=%q", actor, g.key(), change.Action)
		}
		rows, err := listArtifactComments(r.Context(), root, key)
		artifactGrantMu.RUnlock()
		if err != nil {
			dashboardError(w, err)
			return
		}
		for i := range rows {
			omitPinPreview(&rows[i])
			rows[i].CanResolve = made || rows[i].By == actor
		}
		externalJSON(w, artifactCommentsPage{Comments: rows, Me: actor, Builder: made})
		return
	}
	artifactGrantMu.RUnlock()
	if r.URL.Query().Get("check") == "1" {
		// The open page's "This page was updated" check (#8935): polled, so quiet.
		externalJSON(w, map[string]any{"version": g.Revision})
		return
	}
	const policy = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src data:; media-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'"
	if public {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Links in the page work (#9000): a click opens its target in this tab, or a new one for target=_blank. The page can
		// itself be framed by nobody (frame-ancestors), so a link opening inside the frame would only show an error.
		const sandbox = "allow-scripts allow-top-navigation-by-user-activation allow-popups allow-popups-to-escape-sandbox"
		w.Header().Set("Content-Security-Policy", "sandbox "+sandbox+"; frame-src "+publicVersionFrameSrc(id)+"; frame-ancestors 'none'; "+policy)
		_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>` + html.EscapeString(g.Title) + `</title>` + grantHead(g) + `<iframe style="position:fixed;inset:0;width:100%;height:100%;border:none" sandbox="` + sandbox + `" title="Artifact" srcdoc="` + html.EscapeString(`<base target="_top">`+g.HTML) + `"></iframe><a style="position:fixed;bottom:12px;right:12px;background:white;color:black;padding:8px" href="/d/` + id + `">Sign in to comment</a>` + publicUpdateWatch(id, g.Revision)))
		return
	}
	externalJSON(w, map[string]any{"team_copy": true, "snapshot": true, "title": g.Title, "version": g.Revision, "html": `<meta http-equiv="Content-Security-Policy" content="` + policy + `">` + g.HTML})
}

// grantHead is the public page's description, link preview and tab icon (#8954).
func grantHead(g artifactGrant) string {
	out := `<meta property="og:title" content="` + html.EscapeString(g.Title) + `">`
	if g.Desc != "" {
		d := html.EscapeString(g.Desc)
		out += `<meta name="description" content="` + d + `"><meta property="og:description" content="` + d + `">`
	}
	if g.Icon != "" {
		out += `<link rel="icon" href="` + html.EscapeString(g.Icon) + `">`
	}
	// Always: a preview without a picture is drawn as an empty box (#9205).
	return out + dashboards.PreviewImageTag(publicImageURL(g.ID, strconv.Itoa(g.Version)))
}
