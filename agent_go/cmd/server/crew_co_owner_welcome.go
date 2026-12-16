package server

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

type welcomeSchedule struct {
	Name   string     `json:"name"`
	MadeBy string     `json:"made_by,omitempty"`
	RunsAs string     `json:"runs_as"`
	Next   *time.Time `json:"next,omitempty"`
}

// Only summarize jobs the viewer can already list. Never serialize job prompts,
// destinations, integration records or credentials in the welcome.
func (api *StreamingAPI) welcomeSchedules(r *http.Request, viewer, project, workspace string) ([]welcomeSchedule, string) {
	if api.projectActions == nil || workspace == "" {
		return nil, "unavailable"
	}
	jobs, err := api.projectActions.JobsForBuilderWorkspace(r.Context(), viewer, workspace)
	if err != nil {
		return nil, "list_failed"
	}
	rows := []welcomeSchedule{}
	chats := scheduleProjectChatsCache{}
	for _, job := range jobs {
		if job.ProjectID != project || job.Profile.ID != crewProfileID || strings.TrimRight(job.WorkspacePath, "/") != workspace || job.WatcherSource != nil || job.Schedule.Condition != nil || !job.Effective().Enabled {
			continue
		}
		resp := api.projectActions.jobResponseWithChats(job, "", chats)
		rows = append(rows, welcomeSchedule{Name: resp.Name, MadeBy: automationMadeBy(job.Schedule.CreatedBy, viewer), RunsAs: crewPersonShortName(job.UserID), Next: resp.NextRunAt})
	}
	return rows, "ok"
}

func (api *StreamingAPI) handleCrewCoOwnerWelcome(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	project := mux.Vars(r)["project"]
	claims := GetUserFromContext(r.Context())
	if !crewTeamClaims(claims, project, false) {
		logOnChange("welcome_claims|"+project, "[TEAM_ONBOARDING] event=welcome_refused project=%q reason=account_mismatch", project)
		externalError(w, http.StatusForbidden, "account_mismatch", "This project is not available.")
		return
	}
	viewer := claims.UserID
	key := "co_owner_welcome|" + project + "|" + viewer
	// Same server-only, non-personal project and active builder checks as
	// reading the owner's chats. The owner's own peer list never includes self.
	rec, ok := crewOwnerRecord(project)
	if !ok || !slices.Contains(crewCoOwnerReadPeerIDs(project, viewer), rec.OwnerID) {
		logOnChange(key, "[TEAM_ONBOARDING] event=welcome_refused project=%q person=%q reason=not_co_owner", project, viewer)
		externalError(w, http.StatusForbidden, "not_co_owner", "This welcome is for project co-owners.")
		return
	}
	enabled := featureflags.On("team_onboarding")
	if !enabled || r.URL.Query().Get("compact") == "1" {
		externalJSON(w, map[string]bool{"enabled": enabled})
		return
	}
	workspace := crewProjectRootByID(project)
	author, _ := gitIdentity(claims)
	var login *string
	if workspace != "" {
		if gh, err := projectGitHubConnection(r.Context(), rec.OwnerID, workspace); err == nil {
			name := ""
			if gh != nil {
				name = gh.Login
			}
			login = &name
		}
	}
	schedules, status := api.welcomeSchedules(r, viewer, project, workspace)
	logOnChange(key, "[TEAM_ONBOARDING] event=co_owner_welcome project=%q person=%q schedules=%d schedule_status=%s github_known=%t", project, viewer, len(schedules), status, login != nil)
	externalJSON(w, map[string]any{"enabled": true, "owner": crewPersonShortName(rec.OwnerID), "author": author, "github": login, "schedules": schedules})
}
