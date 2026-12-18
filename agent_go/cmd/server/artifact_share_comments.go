package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Comments on an Artifact's online shares (named people and public links, #8892/#8893) live on the server, one
// discussion per share. The page's maker sees them on their own page next to the Team's and sends them to the page's
// agent with Ask agent, like the Team's (#8943, #8970). On this Mac a share comment's ID is artifactShareCommentID, the
// share's ID, "." and the server's comment ID, so an answer or a change goes back to the right share.
const artifactShareCommentID = "s-"

// artifactSharePages is one of this Mac's pages as its online shares hold it: the server account it was shared from and
// the shares' IDs.
type artifactSharePages struct {
	user string
	conn desktopConnection
	ids  []string
}

// artifactSharePagesOf is the online shares of one of this Mac's own pages, for the person who builds the project. Tests
// replace it.
var artifactSharePagesOf = func(claims *UserClaims, target dashboardTarget, id string) (artifactSharePages, bool) {
	if !IsLocalMode() || target.Kind != "crew" || claims == nil || claims.UserID != GetDefaultUserID() || !dashboardAuthoringAllowed(claims, &target) {
		return artifactSharePages{}, false
	}
	receipt, err := artifactReceipt(claims.UserID, target.ID, id)
	if err != nil || receipt.IDs["connection"] == "" {
		return artifactSharePages{}, false
	}
	var ids []string
	for _, access := range []string{"people", "public"} {
		if sid := receipt.IDs[access]; artifactShareCode.MatchString(sid) {
			ids = append(ids, sid)
		}
	}
	if len(ids) == 0 {
		return artifactSharePages{}, false
	}
	conn, err := desktopConnectionFor(claims.UserID, receipt.IDs["connection"])
	if err != nil || conn.Server != receipt.IDs["server"] || conn.User.ID != receipt.IDs["account"] {
		logOnChange("artifact_share_comments|"+target.ID+"|"+id, "[ARTIFACT_COMMENTS] event=share_refused project=%s dashboard=%s reason=connection_changed", target.ID, id)
		return artifactSharePages{}, false
	}
	return artifactSharePages{user: claims.UserID, conn: conn, ids: ids}, true
}

// splitShareCommentID is a share comment's share and server comment ID; ok is false for any other comment.
func splitShareCommentID(id string) (share, comment string, ok bool) {
	rest, found := strings.CutPrefix(id, artifactShareCommentID)
	if !found {
		return "", "", false
	}
	share, comment, ok = strings.Cut(rest, ".")
	return share, comment, ok && artifactShareCode.MatchString(share) && comment != ""
}

// ask reads one share's comments from the server, after making change there when there is one. Comment IDs come back
// as this Mac knows them.
func (p artifactSharePages) ask(ctx context.Context, share string, change *artifactCommentChange) (artifactCommentsPage, error) {
	var page artifactCommentsPage
	if !slices.Contains(p.ids, share) {
		return page, dashboardFailure(404, "This share no longer exists. List the page's shares to check.")
	}
	ctx, cancel := context.WithTimeout(withCrewTeamCaller(ctx, "artifact_share_comments"), 6*time.Second)
	defer cancel()
	method, input := http.MethodGet, any(nil)
	if change != nil {
		method, input = http.MethodPost, change
	}
	err := crewTeamRemoteJSON(ctx, p.user, p.conn, method, "/api/dashboards/by-code/"+url.PathEscape(share)+"/comments", input, &page)
	var refused *crewRemoteHTTPError
	switch {
	case err == nil:
		for i := range page.Comments {
			page.Comments[i].ID = artifactShareCommentID + share + "." + page.Comments[i].ID
		}
		return page, nil
	case errors.As(err, &refused) && refused.Status != 401 && refused.Status < 500:
		err = dashboardFailure(refused.Status, firstNonEmptyTrimmed(refused.Message, "The share refused this change."))
	default:
		err = dashboardFailure(409, "The shared copy's comments can't be reached right now. Try again in a moment.")
	}
	action := "list"
	if change != nil {
		action = change.Action
	}
	logOnChange("artifact_share_ask|"+share+"|"+action, "[ARTIFACT_COMMENTS] event=share_refused action=%s share=%.12s reason=%q", action, share, err)
	return page, err
}

// withShares adds every share's comments to this page's own, as the person who builds it sees them. A share that can't
// be reached is left out until the next read.
func (p artifactSharePages) withShares(ctx context.Context, view artifactCommentsPage) artifactCommentsPage {
	for _, share := range p.ids {
		theirs, err := p.ask(ctx, share, nil)
		if err != nil {
			continue
		}
		for _, c := range theirs.Comments {
			if c.By == theirs.Me {
				c.By = view.Me
			}
			for i := range c.Replies {
				if c.Replies[i].By == theirs.Me {
					c.Replies[i].By = view.Me
				}
			}
			c.CanResolve = true
			view.Comments = append(view.Comments, c)
		}
	}
	slices.SortStableFunc(view.Comments, func(a, b artifactComment) int { return int(a.CreatedAt - b.CreatedAt) })
	return view
}

// newComments is every share's comments the maker may send: notes and those handed to the agent.
func (p artifactSharePages) newComments(ctx context.Context) []artifactComment {
	var out []artifactComment
	for _, share := range p.ids {
		if theirs, err := p.ask(ctx, share, nil); err == nil {
			for _, c := range theirs.Comments {
				if c.Status == artifactCommentNew || c.Status == artifactCommentAsked {
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// move marks share comments sent or new again on their shares, grouped by share.
func (p artifactSharePages) move(ctx context.Context, ids []string, action string) error {
	byShare := map[string][]string{}
	for _, id := range ids {
		if share, comment, ok := splitShareCommentID(id); ok {
			byShare[share] = append(byShare[share], comment)
		}
	}
	for share, comments := range byShare {
		if _, err := p.ask(ctx, share, &artifactCommentChange{Action: action, IDs: comments}); err != nil {
			return err
		}
	}
	return nil
}

// change makes one person's change (reply, resolve, reopen, answer) to a share comment on its share.
func (p artifactSharePages) change(ctx context.Context, change artifactCommentChange) (artifactComment, error) {
	share, comment, ok := splitShareCommentID(change.Comment)
	if !ok {
		return artifactComment{}, dashboardFailure(404, "comment not found")
	}
	full := change.Comment
	change.Comment = comment
	view, err := p.ask(ctx, share, &change)
	for _, c := range view.Comments {
		if c.ID == full {
			return c, err
		}
	}
	if err == nil {
		log.Printf("[ARTIFACT_COMMENTS] event=share_changed action=%s share=%.12s comment=%s found=false", change.Action, share, comment)
	}
	return artifactComment{ID: full}, err
}
