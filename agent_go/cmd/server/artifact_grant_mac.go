package server

import (
	"context"
	"encoding/json"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"net/http"
)

// Remember the exact account and deployment before uploading anything, so
// retries after reconnect or after a lost response never switch destinations.
func (api *StreamingAPI) grantConnection(ctx context.Context, user, project, page string, receipt *appReceipt) (desktopConnection, error) {
	var zero desktopConnection
	unavailable := dashboardFailure(409, "Reconnect the original server account or manage the copy from that account online.")
	if id := receipt.IDs["connection"]; id != "" {
		c, err := desktopConnectionFor(user, id)
		if err != nil || c.Server != receipt.IDs["server"] || c.User.ID != receipt.IDs["account"] {
			return zero, unavailable
		}
		return c, nil
	}
	binding, err := crewroot.ReadSync(project)
	if err != nil {
		return zero, unavailable
	}
	if binding != nil {
		_, _, conn, err := api.desktopCrewChatBinding(ctx, project)
		if err != nil {
			return zero, unavailable
		}
		return conn, nil
	}
	desktopConnectionsMu.Lock()
	records, err := readDesktopConnections(user)
	desktopConnectionsMu.Unlock()
	if err != nil {
		return zero, unavailable
	}
	var id string
	for _, c := range records {
		if c.Kind == "ssh" || grantBase(c.Server) == "" || c.User.ID == "" {
			continue
		}
		if id != "" {
			return zero, dashboardFailure(409, "More than one signed-in server. Link the project to the intended server first.")
		}
		id = c.ID
	}
	if id == "" {
		return zero, unavailable
	}
	return desktopConnectionFor(user, id)
}

func artifactReceipt(user, project, page string) (*appReceipt, error) {
	key, _ := json.Marshal([]string{user, project, page})
	return openAppReceipt("artifact-share:" + string(key))
}

type grantResponse struct {
	Shares  []artifactGrant `json:"shares"`
	Revoked bool            `json:"revoked"`
}

func remoteGrant(ctx context.Context, user string, conn desktopConnection, q artifactGrantRequest) (grantResponse, error) {
	var result grantResponse
	err := crewTeamRemoteJSON(ctx, user, conn, http.MethodPost, "/api/dashboards/artifact-share", q, &result)
	if failure, ok := err.(*crewRemoteHTTPError); ok && failure.Status >= 400 && failure.Status < 500 {
		return result, dashboardFailure(failure.Status, "Share refused. Check the share ID, version, audience and owner account.")
	}
	if err != nil || result.Shares == nil || result.Revoked != (q.Mode == "revoke") {
		return result, dashboardFailure(503, "Change unconfirmed. List online shares before retrying.")
	}
	for _, g := range result.Shares {
		if g.Owner != q.Account || g.Project != q.Project || g.Page != q.Page || !artifactShareCode.MatchString(g.ID) || g.URL != g.info(grantBase(conn.Server)).URL {
			return result, dashboardFailure(409, "Server identity or address mismatch. Inspect on the server.")
		}
	}
	return result, nil
}

// Called with the local publication lock through definition deletion. A
// disconnected Mac must not claim deletion silently disabled a remote URL.
func (api *StreamingAPI) retireArtifactGrants(ctx context.Context, c *UserClaims, t dashboardTarget, page string) error {
	if c == nil {
		return missingArtifactGrant
	}
	receipt, err := artifactReceipt(c.UserID, t.ID, page)
	unavailable := dashboardFailure(409, "Verify or revoke the hosted Artifact copies from the original server account before deletion.")
	if err != nil {
		return unavailable
	}
	if receipt.IDs["connection"] == "" || receipt.IDs["pending"] == "" && receipt.IDs["people"] == "" && receipt.IDs["public"] == "" {
		return nil
	}
	if !grantManager(c) || !dashboardPublicMainOwner(ctx, c, t) {
		return unavailable
	}
	conn, err := api.grantConnection(ctx, c.UserID, t.ID, page, receipt)
	if err != nil {
		return unavailable
	}
	q := artifactGrantRequest{Project: t.ID, Page: page, Account: conn.User.ID, Mode: "list"}
	result, err := remoteGrant(ctx, c.UserID, conn, q)
	if err != nil {
		return unavailable
	}
	for _, g := range result.Shares {
		q.Mode = "revoke"
		q.ID = g.ID
		if _, err := remoteGrant(ctx, c.UserID, conn, q); err != nil {
			return unavailable
		}
	}
	receipt.IDs = map[string]string{}
	if receipt.save() != nil {
		return unavailable
	}
	return nil
}
