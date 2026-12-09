package server

import (
	"context"
	"log"
	"net/http"
	"strings"
)

// GitHub as a company app (owner, 9 Dec 2026). "GitHub" on the company's list is each person's own GitHub connection
// for the project (github_vault_oauth.go): the one sign-in that clones, pushes and runs gh for issues, pull requests
// and Actions. Connect signs in through the company's GitHub sign-in app (Company › Apps) and uses the new connection
// in the project; Use here picks a connection the person already saved. It is never a second GitHub sign-in for the
// catalog's GitHub server. A project's GitHub account is chosen by its owner, so GitHub is listed only for them; on a
// Mac project that is not linked to a server, GitHub uses the Mac's gh login and is not listed either.

func companyAppIsGitHub(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "GitHub")
}

// companyGitHubDecision is everything that decides GitHub's state for one person in one project.
type companyGitHubDecision struct {
	NoProject    bool // a list without a project (names only)
	NotOwner     bool // the project's GitHub account is its owner's choice
	MacUsesGH    bool // an unlinked Mac project uses the Mac's gh login
	Selected     string
	SelectionBad bool // the project names a connection that no longer works
	Saved        []string
	AppReady     bool
}

// state returns the app's state and connection, or skip (with why) when GitHub is not offered to this person here.
func (d companyGitHubDecision) state() (state, connectionID, skip string) {
	switch {
	case d.NoProject:
		state = "connect"
	case d.MacUsesGH:
		return "", "", "mac_uses_gh"
	case d.NotOwner:
		return "", "", "not_project_owner"
	case d.Selected != "":
		return "connected", d.Selected, ""
	case d.SelectionBad:
		state = "sign_in_again"
	case len(d.Saved) > 0:
		return "use_here", d.Saved[0], ""
	default:
		state = "connect"
	}
	if !d.AppReady {
		state = "waiting_for_admin"
	}
	return state, "", ""
}

func companyGitHubDecide(ctx context.Context, person, workspace string) (companyGitHubDecision, context.Context) {
	_, _, ready := githubApp()
	d := companyGitHubDecision{AppReady: ready}
	if strings.TrimSpace(workspace) == "" {
		d.NoProject = true
		return d, ctx
	}
	if IsLocalMode() {
		d.MacUsesGH = true
		return d, ctx
	}
	projectCtx, err := githubProjectContext(ctx, person, workspace, false)
	if err != nil {
		d.NotOwner = true
		return d, ctx
	}
	rec, err := projectGitHubConnection(projectCtx, person, githubProjectRoot(projectCtx))
	if rec != nil {
		d.Selected = rec.ID
	}
	d.SelectionBad = rec == nil && err != nil
	for _, saved := range gitHubConnections(person) {
		d.Saved = append(d.Saved, saved.ID)
	}
	return d, projectCtx
}

// companyGitHubRow is GitHub's row for the list, or false when it is not offered here.
func companyGitHubRow(ctx context.Context, person, workspace string) (personCompanyApp, bool) {
	d, _ := companyGitHubDecide(ctx, person, workspace)
	state, id, skip := d.state()
	if skip != "" {
		logOnChange("company_apps_github|"+person+"|"+workspace, "[COMPANY_APPS] event=github_skipped person=%s workspace=%q reason=%s", logUsernameForUserID(person), workspace, skip)
		return personCompanyApp{}, false
	}
	return personCompanyApp{Name: "GitHub", State: state, ConnectionID: id}, true
}

// connectCompanyGitHub does GitHub's one-click Connect: start the GitHub sign-in for this project, or use a saved
// connection here. It answers what the general Connect answers.
func (api *StreamingAPI) connectCompanyGitHub(w http.ResponseWriter, r *http.Request, person, workspace string, app personCompanyApp) {
	who := logUsernameForUserID(person)
	refuse := func(status int, reason, message string) {
		log.Printf("[COMPANY_APPS] event=connect_refused name=GitHub person=%s workspace=%q reason=%s", who, workspace, reason)
		writeUsersError(w, status, message)
	}
	projectCtx, err := githubProjectContext(r.Context(), person, workspace, true)
	if err != nil {
		refuse(http.StatusForbidden, "not_project_owner", err.Error())
		return
	}
	reply := map[string]any{"name": app.Name}
	signInStarted := false
	switch app.State {
	case "connected":
		reply["connected"] = true
	case "waiting_for_admin":
		refuse(http.StatusConflict, "needs_company_app", "Your admin hasn't set up GitHub yet.")
		return
	case "use_here":
		if err := selectProjectGitHubConnection(projectCtx, person, app.ConnectionID); err != nil {
			refuse(http.StatusBadRequest, "select_failed", err.Error())
			return
		}
		publishCrewPanelForPerson(person)
		reply["connected"] = true
	default:
		result, err := api.connectGitHubAccount(projectCtx, person, "oauth", "", "", deriveOAuthRedirectURI(r))
		if err != nil {
			refuse(http.StatusBadRequest, "connect_failed", err.Error())
			return
		}
		link, _ := result["auth_url"].(string)
		signInStarted = link != ""
		reply["auth_url"] = link
	}
	log.Printf("[COMPANY_APPS] event=connect name=GitHub person=%s workspace=%q from_state=%s sign_in_started=%t via=github_connection", who, workspace, app.State, signInStarted)
	w.Header().Set("Cache-Control", "no-store")
	writeUsersJSON(w, http.StatusOK, reply)
}
