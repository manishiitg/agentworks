package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sync"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

const noPersonalServer = "Connect your company account or link an SSH machine."

func (p *continueOnlinePlan) macMine() bool {
	return !p.Machine && p.Space == onlineSpaceMine && p.team == ""
}

func macMineRoute(source string, c desktopConnection) string {
	return "/api/online-spaces/mine/" + url.PathEscape(source) + "?via=mac&account=" + url.QueryEscape(c.User.ID)
}

func macContinuationRoute(source string, c desktopConnection) string {
	return "/api/online-spaces/mine/" + url.PathEscape(source) + "/continue-from-mac?account=" + url.QueryEscape(c.User.ID)
}

// Never turn a failed binding lookup into a different destination. Only a
// local, owner-edited project with no sync record can use the Mac identity.
func (api *StreamingAPI) unboundSource(ctx context.Context, user, project string) bool {
	if !IsLocalMode() || user != GetDefaultUserID() || !validDirectRemoteProjectID(project) {
		return false
	}
	if _, err := api.crewSyncRoots(ctx, &UserClaims{UserID: user, Username: user}, project); err != nil {
		return false
	}
	b, err := crewroot.ReadSync(project)
	return err == nil && b == nil
}

func (api *StreamingAPI) personalPlaces(ctx context.Context, p *continueOnlinePlan) []continuePlace {
	user := GetDefaultUserID()
	if !api.unboundSource(ctx, user, p.macProject) {
		p.Problem = firstNonEmptyTrimmed(p.Problem, "Check this project’s server connection and try again.")
		logOnChange("continue_binding|"+p.macProject, "[CONTINUE_ONLINE] event=destination project=%s reason=invalid_binding", p.macProject)
		return nil
	}
	conns, err := teamServerConnections(user)
	if err != nil || len(conns) == 0 {
		p.Problem = firstNonEmptyTrimmed(p.Problem, noPersonalServer)
		return nil
	}
	rows := make([]continuePlace, len(conns))
	names, ids := map[string]int{}, map[string]int{}
	for _, c := range conns {
		names[c.Name]++
		ids[c.ID]++
	}
	var wg sync.WaitGroup
	for i, c := range conns {
		name := firstNonEmptyTrimmed(c.Name, "Company server")
		if names[c.Name] > 1 || c.Name == "" {
			u, _ := url.Parse(c.Server)
			if u != nil {
				name += " · " + u.Host
			}
			name += fmt.Sprintf(" (%d)", i+1)
		}
		rows[i] = continuePlace{Kind: "server", Space: onlineSpaceMine, Name: name, Connection: c.ID, Problem: "Check your server sign-in and try again."}
		if ids[c.ID] != 1 || c.ID == "" || c.Server == "" || c.User.ID == "" || c.Token == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var v mineSpaceView
			if crewTeamRemoteJSON(ctx, user, c, http.MethodGet, macMineRoute(p.macProject, c), nil, &v) != nil || v.Account != c.User.ID {
				logOnChange("continue_mine|"+p.macProject+c.ID, "[CONTINUE_ONLINE] event=destination project=%s connection=%s reason=account_unavailable", p.macProject, c.ID)
				return
			}
			rows[i].account, rows[i].server = c.User.ID, c.Server
			title := "Just me"
			if p.macName != "" {
				title = mineSpaceName(p.macName)
			}
			rows[i].Project, rows[i].ProjectName, rows[i].Problem = v.Project, firstNonEmptyTrimmed(v.Name, title), ""
		}()
	}
	wg.Wait()
	return rows
}

// A connection id includes the server and account. Re-read it on every retry,
// including when the first attempt already created the workspace.
func (p *continueOnlinePlan) personalConnection(user string) (desktopConnection, error) {
	b, err := crewroot.ReadSync(p.macProject)
	if IsLocalMode() && user == GetDefaultUserID() && err == nil && b == nil && p.conn.ID != "" && p.conn.User.ID != "" && p.access == nil {
		records, e := teamServerConnections(user)
		if e == nil {
			var match desktopConnection
			for _, c := range records {
				if c.ID != p.conn.ID {
					continue
				}
				if match.ID != "" || c.Server != p.conn.Server || c.User.ID != p.conn.User.ID || c.Token == "" {
					return desktopConnection{}, fmt.Errorf("check the selected account and choose again")
				}
				match = c
			}
			if match.ID != "" {
				return resumeDesktopSession(user, match)
			}
		}
	}
	log.Printf("[CONTINUE_ONLINE] event=destination_refused project=%s reason=account_or_binding_changed", p.macProject)
	return desktopConnection{}, fmt.Errorf("the server sign-in or project changed; choose your destination again")
}

// The server derives the audience and source, never from the proposed chat.
// Include dormant links and refuse incomplete directory reads.
func macMineTarget(actor, source, project string) bool {
	rec, ok := crewOwnerRecord(project)
	if !ok || !validDirectRemoteProjectID(source) || !validDirectRemoteProjectID(project) || actor == "" || rec.OwnerID != actor || rec.ProjectID != project || rec.Product != crewProfileID || rec.MineFor != "mac:"+source || !rec.Private || len(rec.CoOwners)+len(rec.Users)+len(rec.RunPeople)+len(rec.SharedAgents)+len(rec.CompanyTeams)+len(rec.TeamSelections) != 0 || !crewLivesOnServer(project) {
		return false
	}
	links, complete := scanProjectTeamLinks(project, true)
	return complete && len(links) == 0
}

func macMineAdmitted(r *http.Request, c *UserClaims, project string) bool {
	source := mux.Vars(r)["source"]
	return websiteDeviceClaims(c) && c.UserID == r.URL.Query().Get("account") && crewTeamClaims(c, source, r.Method == http.MethodPost) && macMineTarget(c.UserID, source, project)
}

func refuseMacMine(w http.ResponseWriter) {
	log.Printf("[CONTINUE_ONLINE] event=handoff_refused reason=private_destination_changed")
	externalError(w, 409, "private_destination_changed", "Could not confirm your private online project. Check your sign-in and try again.")
}

func (p *continueOnlinePlan) checkPersonal(ctx context.Context, user string) (onlineProjectCheck, error) {
	c, err := p.personalConnection(user)
	if err != nil {
		return onlineProjectCheck{}, err
	}
	var check onlineProjectCheck
	err = crewTeamRemoteJSON(ctx, user, c, http.MethodGet, macContinuationRoute(p.macProject, c)+"&project="+url.QueryEscape(p.ProjectID), nil, &check)
	if err != nil || p.ProjectID == "" || check.PrivateProject != p.ProjectID {
		return onlineProjectCheck{}, fmt.Errorf("could not verify your private online project")
	}
	return check, nil
}
