package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/schedulerstate"
)

// TestCrewTeamOnlineSchedulesAccessAndRun (#6041) verifies Team-scoped listing
// and triggering of linked online-project schedules:
// (a) non-member 403 refusal,
// (b) non-linked project 403 refusal (and never listed),
// (c) Team member listing linked online-project schedules & triggering Run now,
// (d) disabled schedule and globally paused scheduler refusals.
func TestCrewTeamOnlineSchedulesAccessAndRun(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"editor","products":["work"]},{"id":"teammate","username":"teammate","role":"editor","products":["work"]},{"id":"outsider","username":"outsider","role":"editor","products":["work"]}]}`)

	// Register two server-side online projects owned by "owner":
	// online-ops is linked to the Team; unlinked-ops is NOT linked.
	registerOnline := func(folder, projectID, title string) {
		t.Helper()
		if err := defaultProjectOwners().Register(projectOwnerRecord{
			Product:   "work",
			Folder:    folder,
			OwnerID:   "owner",
			ProjectID: projectID,
			Shared:    true,
		}); err != nil {
			t.Fatal(err)
		}
		root := "Crew/" + folder
		if err := os.MkdirAll(filepath.Join(f.docs, root), 0o700); err != nil {
			t.Fatal(err)
		}
		settings := root + "/.agentworks/settings"
		f.write(t, settings+"/product.json", `{"schema_version":1,"product":"work","id":"`+projectID+`","title":"`+title+`","session_id":"sess-`+projectID+`"}`)
		f.write(t, settings+"/workflow.json", `{"id":"`+projectID+`","label":"`+title+`","created_by":"owner"}`)
	}
	registerOnline("online-ops", "online-ops", "Staging Ops")
	registerOnline("unlinked-ops", "unlinked-ops", "Private Ops")

	state, err := schedulerstate.Open(filepath.Join(t.TempDir(), "scheduler.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = state.Close() })
	f.api.scheduler = &SchedulerService{api: f.api, stateStore: state, runtimeStates: map[string]*ScheduleRuntimeState{}}
	f.api.projectActions = NewProjectActionDispatcher(f.api, f.api.agentProfiles)
	ranUser := make(chan string, 4)
	f.api.projectActions.automationTurnRunner = func(_ context.Context, _ map[string]interface{}, _ string, userID string) (internalSessionTurnResult, error) {
		ranUser <- userID
		return internalSessionTurnResult{FinalResponse: "Smoke check complete"}, nil
	}

	ownerCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	enabledJob, err := f.api.projectActions.CreateProjectSchedule(ownerCtx, "owner", crewProfileID, "online-ops", productschedule.Schedule{
		Name:           "Staging smoke suite",
		Description:    "Run staging checks",
		Enabled:        true,
		CronExpression: "0 */6 * * *",
		Timezone:       "UTC",
		Messages:       []string{"Run the staging smoke suite."},
		Isolated:       true,
	})
	if err != nil {
		t.Fatalf("create enabled schedule: %v", err)
	}
	disabledJob, err := f.api.projectActions.CreateProjectSchedule(ownerCtx, "owner", crewProfileID, "online-ops", productschedule.Schedule{
		Name:           "Paused audit",
		Enabled:        false,
		CronExpression: "0 9 * * *",
		Timezone:       "UTC",
		Messages:       []string{"Run audit."},
		Isolated:       true,
	})
	if err != nil {
		t.Fatalf("create disabled schedule: %v", err)
	}
	// A workflow schedule runs with the owner's own keys, so a teammate may see it but never run it.
	if err := registerCrewExecutable(crewExecutableBinding{ID: "report", CrewID: "online-ops", CrewRoot: "Crew/online-ops", Root: "Workflow/report", Kind: "script", RuntimeRoot: "scripts/report"}); err != nil {
		t.Fatal(err)
	}
	f.write(t, "Crew/online-ops/.agentworks/code/report/script.json", `{"id":"report","name":"Nightly report"}`)
	f.write(t, "Crew/online-ops/.agentworks/code/report/main.py", "print('ok')\n")
	workflowJob, err := f.api.projectActions.CreateProjectSchedule(ownerCtx, "owner", crewProfileID, "online-ops", productschedule.Schedule{
		Name:           "Nightly report",
		Enabled:        true,
		CronExpression: "0 3 * * *",
		Timezone:       "UTC",
		WorkflowID:     "report",
	})
	if err != nil {
		t.Fatalf("create workflow schedule: %v", err)
	}
	unlinkedJob, err := f.api.projectActions.CreateProjectSchedule(ownerCtx, "owner", crewProfileID, "unlinked-ops", productschedule.Schedule{
		Name:           "Unlinked secret job",
		Enabled:        true,
		CronExpression: "0 2 * * *",
		Timezone:       "UTC",
		Messages:       []string{"Private task."},
		Isolated:       true,
	})
	if err != nil {
		t.Fatalf("create unlinked schedule: %v", err)
	}

	// Review of #6041: a schedule in the owner's Only-me chat is not listed for or runnable by a teammate. The main
	// chat is shared with the Team on the project's own record; the "secret" chat is not.
	privateJob, err := f.api.projectActions.CreateProjectSchedule(ownerCtx, "owner", crewProfileID, "online-ops", productschedule.Schedule{
		Name:           "Private notes sweep",
		Enabled:        true,
		CronExpression: "0 4 * * *",
		Timezone:       "UTC",
		Messages:       []string{"Sweep my notes."},
		Isolated:       true,
		ChatKey:        "online-ops:chat:secret",
	})
	if err != nil {
		t.Fatalf("create private-chat schedule: %v", err)
	}
	if err := writeCrewTeam(crewTeam{
		ProjectID: "online-ops",
		OwnerID:   "owner",
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-main":   {ID: "team-agent-main", OwnerID: "owner", Tab: "main", ChatKey: "online-ops:chat:main", Name: "Main", Place: "server", InTeam: true},
			"team-agent-secret": {ID: "team-agent-secret", OwnerID: "owner", Tab: "secret", ChatKey: "online-ops:chat:secret", Name: "Secret", Place: "server", InTeam: false},
		},
	}); err != nil {
		t.Fatalf("write online project record: %v", err)
	}
	if err := writeCrewTeam(crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		Name:      "Example Team",
		On:        true,
		People:    []crewTeamPerson{{UserID: "teammate"}},
		Projects:  []crewTeamProject{{ProjectID: "online-ops", Name: "Staging Ops"}},
	}); err != nil {
		t.Fatalf("write team: %v", err)
	}

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	router := mux.NewRouter()
	f.api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())

	doReq := func(method, path string, claims *UserClaims) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if claims != nil {
			req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	teammate := &UserClaims{UserID: "teammate", Username: "teammate"}
	outsider := &UserClaims{UserID: "outsider", Username: "outsider"}

	// (a) Non-member is refused with 403 on both list and run.
	t.Run("non-member refused 403", func(t *testing.T) {
		rec := doReq(http.MethodGet, "/api/crew-teams/team/online-schedules", outsider)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET status=%d want 403 body=%s", rec.Code, rec.Body.String())
		}
		recRun := doReq(http.MethodPost, "/api/crew-teams/team/online-schedules/online-ops/"+enabledJob.Schedule.ID+"/run", outsider)
		if recRun.Code != http.StatusForbidden {
			t.Fatalf("POST status=%d want 403 body=%s", recRun.Code, recRun.Body.String())
		}
	})

	// (b) Non-linked project is refused with 403 and never appears in list.
	t.Run("non-linked project refused", func(t *testing.T) {
		recRun := doReq(http.MethodPost, "/api/crew-teams/team/online-schedules/unlinked-ops/"+unlinkedJob.Schedule.ID+"/run", teammate)
		if recRun.Code != http.StatusForbidden {
			t.Fatalf("POST unlinked status=%d want 403 body=%s", recRun.Code, recRun.Body.String())
		}
		if !strings.Contains(recRun.Body.String(), "project_not_in_team") {
			t.Fatalf("expected project_not_in_team refusal, got %s", recRun.Body.String())
		}
	})

	// (c) Team member lists linked online schedules and triggers Run now.
	t.Run("team member lists and triggers run now", func(t *testing.T) {
		rec := doReq(http.MethodGet, "/api/crew-teams/team/online-schedules", teammate)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET status=%d body=%s", rec.Code, rec.Body.String())
		}
		var view apicontract.TeamOnlineSchedulesView
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
			t.Fatalf("decode view: %v body=%s", err, rec.Body.String())
		}
		if view.SchedulerPaused {
			t.Fatalf("expected scheduler_paused=false")
		}
		if len(view.Schedules) != 3 {
			t.Fatalf("got %d schedules want 3: %+v", len(view.Schedules), view.Schedules)
		}
		var foundEnabled, foundDisabled, foundWorkflow *apicontract.TeamOnlineSchedule
		for i := range view.Schedules {
			s := &view.Schedules[i]
			if s.OnlineProjectID == "unlinked-ops" {
				t.Fatalf("unlinked project schedule leaked: %+v", s)
			}
			switch s.ID {
			case enabledJob.Schedule.ID:
				foundEnabled = s
			case disabledJob.Schedule.ID:
				foundDisabled = s
			case workflowJob.Schedule.ID:
				foundWorkflow = s
			}
		}
		if foundEnabled == nil || !foundEnabled.CanRun || foundEnabled.Cadence != "Every 6h" || foundEnabled.OnlineProject != "Staging Ops" {
			t.Fatalf("unexpected enabled schedule: %+v", foundEnabled)
		}
		if foundDisabled == nil || foundDisabled.CanRun || foundDisabled.RefusalReason == "" || foundDisabled.LastStatus != "paused" {
			t.Fatalf("unexpected disabled schedule: %+v", foundDisabled)
		}

		if foundWorkflow == nil || foundWorkflow.CanRun || foundWorkflow.RefusalReason != crewWorkflowScheduleOwnerOnly {
			t.Fatalf("teammate must not be offered the owner's workflow schedule: %+v", foundWorkflow)
		}
		recWorkflow := doReq(http.MethodPost, "/api/crew-teams/team/online-schedules/online-ops/"+workflowJob.Schedule.ID+"/run", teammate)
		if recWorkflow.Code != http.StatusForbidden || !strings.Contains(recWorkflow.Body.String(), "workflow_owner_only") {
			t.Fatalf("teammate ran the owner's workflow schedule: status=%d body=%s", recWorkflow.Code, recWorkflow.Body.String())
		}

		// Trigger enabled schedule as teammate.
		recRun := doReq(http.MethodPost, "/api/crew-teams/team/online-schedules/online-ops/"+enabledJob.Schedule.ID+"/run", teammate)
		if recRun.Code != http.StatusOK {
			t.Fatalf("POST run status=%d body=%s", recRun.Code, recRun.Body.String())
		}
		var reply apicontract.TeamOnlineScheduleRunReply
		if err := json.Unmarshal(recRun.Body.Bytes(), &reply); err != nil {
			t.Fatalf("decode run reply: %v", err)
		}
		if !reply.OK || reply.OnlineProjectID != "online-ops" || reply.ScheduleID != enabledJob.Schedule.ID || reply.SessionID == "" {
			t.Fatalf("unexpected run reply: %+v", reply)
		}
		select {
		case gotUser := <-ranUser:
			if gotUser != "owner" {
				t.Fatalf("expected run under online project owner context, got %q", gotUser)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for automationTurnRunner to execute")
		}
	})

	// (c2) The owner's Only-me chat schedule is hidden from the teammate and refused if run by ID; the owner sees it.
	t.Run("only-me chat schedule hidden from teammate", func(t *testing.T) {
		rec := doReq(http.MethodGet, "/api/crew-teams/team/online-schedules", teammate)
		if strings.Contains(rec.Body.String(), privateJob.Schedule.ID) || strings.Contains(rec.Body.String(), "Private notes sweep") {
			t.Fatalf("teammate saw a schedule in a chat not shared with them: %s", rec.Body.String())
		}
		recRun := doReq(http.MethodPost, "/api/crew-teams/team/online-schedules/online-ops/"+privateJob.Schedule.ID+"/run", teammate)
		if recRun.Code != http.StatusNotFound || !strings.Contains(recRun.Body.String(), "chat_not_shared") {
			t.Fatalf("teammate ran a schedule in a chat not shared with them: status=%d body=%s", recRun.Code, recRun.Body.String())
		}
		recOwner := doReq(http.MethodGet, "/api/crew-teams/team/online-schedules", &UserClaims{UserID: "owner", Username: "owner"})
		if !strings.Contains(recOwner.Body.String(), privateJob.Schedule.ID) {
			t.Fatalf("owner must see their own chat schedule: %s", recOwner.Body.String())
		}
	})

	// (c3) #6979: only whoever may change a schedule in its online project can change it from the Team, and only they
	// read what it does. The Team's own summary schedule is changed through its digest settings instead.
	t.Run("only the schedule's person changes it", func(t *testing.T) {
		change := func(id, body string, claims *UserClaims) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/team/online-schedules/online-ops/"+id, strings.NewReader(body))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), UserContextKey, claims)))
			return rec
		}
		row := func(claims *UserClaims, id string) apicontract.TeamOnlineSchedule {
			t.Helper()
			var view apicontract.TeamOnlineSchedulesView
			if err := json.Unmarshal(doReq(http.MethodGet, "/api/crew-teams/team/online-schedules", claims).Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
			for _, s := range view.Schedules {
				if s.ID == id {
					return s
				}
			}
			t.Fatalf("schedule %s not listed", id)
			return apicontract.TeamOnlineSchedule{}
		}
		owner := &UserClaims{UserID: "owner", Username: "owner"}
		id := enabledJob.Schedule.ID
		if s := row(teammate, id); s.CanEdit || s.Message != "" {
			t.Fatalf("a teammate must not change or read the owner's schedule: %+v", s)
		}
		if rec := change(id, `{"enabled":false}`, teammate); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "schedule_not_yours") {
			t.Fatalf("teammate changed the owner's schedule: status=%d body=%s", rec.Code, rec.Body.String())
		}
		if s := row(owner, id); !s.CanEdit || s.Message != "Run the staging smoke suite." {
			t.Fatalf("the owner must be able to change their schedule: %+v", s)
		}
		if rec := change(id, `{"enabled":false,"cron_expression":"15 7 * * 1-5","timezone":"Asia/Kolkata","message":"Check sign-up."}`, owner); rec.Code != http.StatusOK {
			t.Fatalf("owner change status=%d body=%s", rec.Code, rec.Body.String())
		}
		if s := row(owner, id); s.Enabled || s.CronExpression != "15 7 * * 1-5" || s.Timezone != "Asia/Kolkata" || s.Message != "Check sign-up." {
			t.Fatalf("change not saved: %+v", s)
		}
		if rec := change(id, `{"enabled":true}`, owner); rec.Code != http.StatusOK {
			t.Fatalf("turn back on status=%d body=%s", rec.Code, rec.Body.String())
		}
		digest, err := f.api.projectActions.CreateProjectSchedule(ownerCtx, "owner", crewProfileID, "online-ops", productschedule.Schedule{
			Name: crewTeamDigestScheduleName, Enabled: true, CronExpression: "0 8 * * *", Timezone: "UTC", Isolated: true,
			Messages: []string{crewTeamDigestSchedulePrompt("Example Team", "team")},
		})
		if err != nil {
			t.Fatal(err)
		}
		if s := row(owner, digest.Schedule.ID); !s.TeamSummary || s.CanEdit {
			t.Fatalf("the Team summary is changed through its digest settings: %+v", s)
		}
		if rec := change(digest.Schedule.ID, `{"enabled":false}`, owner); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "team_summary") {
			t.Fatalf("Team summary changed around its settings: status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	// (d) Disabled schedule and globally paused scheduler are refused cleanly.
	t.Run("disabled schedule and global pause refused", func(t *testing.T) {
		recDisabled := doReq(http.MethodPost, "/api/crew-teams/team/online-schedules/online-ops/"+disabledJob.Schedule.ID+"/run", teammate)
		if recDisabled.Code != http.StatusConflict {
			t.Fatalf("POST disabled status=%d want 409 body=%s", recDisabled.Code, recDisabled.Body.String())
		}
		if !strings.Contains(recDisabled.Body.String(), "schedule_disabled") {
			t.Fatalf("expected schedule_disabled error, got %s", recDisabled.Body.String())
		}

		if err := SaveSchedulerConfig(ownerCtx, &SchedulerConfig{GloballyPaused: true, PausedBy: "admin"}); err != nil {
			t.Fatalf("save paused scheduler config: %v", err)
		}
		t.Cleanup(func() {
			_ = SaveSchedulerConfig(ownerCtx, &SchedulerConfig{GloballyPaused: false})
		})

		recList := doReq(http.MethodGet, "/api/crew-teams/team/online-schedules", teammate)
		if recList.Code != http.StatusOK {
			t.Fatalf("GET paused status=%d body=%s", recList.Code, recList.Body.String())
		}
		var pausedView apicontract.TeamOnlineSchedulesView
		if err := json.Unmarshal(recList.Body.Bytes(), &pausedView); err != nil {
			t.Fatalf("decode paused view: %v", err)
		}
		if !pausedView.SchedulerPaused || pausedView.PausedReason == "" {
			t.Fatalf("expected scheduler_paused=true with reason, got %+v", pausedView)
		}
		for _, s := range pausedView.Schedules {
			if s.CanRun || s.RefusalReason == "" {
				t.Fatalf("expected schedule %s can_run=false with refusal while globally paused: %+v", s.ID, s)
			}
		}

		recPaused := doReq(http.MethodPost, "/api/crew-teams/team/online-schedules/online-ops/"+enabledJob.Schedule.ID+"/run", teammate)
		if recPaused.Code != http.StatusConflict {
			t.Fatalf("POST paused status=%d want 409 body=%s", recPaused.Code, recPaused.Body.String())
		}
		if !strings.Contains(recPaused.Body.String(), "scheduler_paused") {
			t.Fatalf("expected scheduler_paused error, got %s", recPaused.Body.String())
		}
	})

	logs := logBuf.String()
	for _, want := range []string{
		"[TEAM_SCHEDULES] project=team online_project=- schedule=- viewer=outsider event=list_refused reason=not_team_member",
		"[TEAM_SCHEDULES] project=team online_project=unlinked-ops schedule=" + unlinkedJob.Schedule.ID + " viewer=teammate event=run_refused reason=project_not_in_team",
		"[TEAM_SCHEDULES] project=team online_project=online-ops schedule=" + enabledJob.Schedule.ID + " viewer=teammate event=run_started reason=ok",
		"[TEAM_SCHEDULES] project=team online_project=online-ops schedule=" + disabledJob.Schedule.ID + " viewer=teammate event=run_refused reason=schedule_disabled",
		"[TEAM_SCHEDULES] project=team online_project=online-ops schedule=" + workflowJob.Schedule.ID + " viewer=teammate event=run_refused reason=workflow_owner_only",
		"[TEAM_SCHEDULES] project=team online_project=online-ops schedule=" + enabledJob.Schedule.ID + " viewer=teammate event=run_refused reason=scheduler_paused",
		"[CREW_TEAM] project=team event=online_schedules_filtered online_project=online-ops viewer=teammate hidden=1 reason=chat_not_shared",
		"[TEAM_SCHEDULES] project=team online_project=online-ops schedule=" + privateJob.Schedule.ID + " viewer=teammate event=run_refused reason=chat_not_shared",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("expected log line containing %q, got:\n%s", want, logs)
		}
	}
}
