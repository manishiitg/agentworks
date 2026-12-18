package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
	workspacehandlers "github.com/manishiitg/coding-agent-loop/workspace/handlers"
)

func TestAppMoveFirstRequest(t *testing.T) {
	pick := &continuePick{app: "demo", ref: "pick:one"}
	rows := []storeevents.Event{nativeInputUserEvent("id", `Move this agent online and take the app "Demo" with it. Pass server="pick:one" on every continuation call.`)}
	if got := appFirstRequest(rows, pick); len(got) != 1 {
		t.Fatal("first in-flight request missing")
	}
	if appFirstRequest(nil, pick) != nil || appFirstRequest(rows, nil) != nil || appFirstRequest(rows, &continuePick{ref: pick.ref}) != nil || appFirstRequest(rows, &continuePick{app: "demo", ref: "pick:old"}) != nil || appFirstRequest(append(rows, rows...), pick) != nil {
		t.Fatal("accepted empty, ordinary, stale or ambiguous request")
	}
}

func TestAppMoveReviewAndReplay(t *testing.T) {
	s := appReviewSnapshot{"app", "project", "people", "version", ""}
	rows := []appSeed{{Name: "items", Rows: "[[1],[2],[3]]"}}
	key := s.key(rows)
	if err := s.check(key, "", "", rows); err != nil {
		t.Fatal(err)
	}
	update := s
	update.Target = "remote"
	if err := update.check(update.key(nil), "", "", nil); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []appReviewSnapshot{update, {"app", "other", "people", "version", ""}, {"app", "project", "changed", "version", ""}, {"app", "project", "people", "edit", ""}} {
		if bad.check(key, "", "", rows) == nil {
			t.Fatal("accepted changed snapshot")
		}
	}
	if s.check(key, "stale", "", rows) == nil || s.check(key, "", "stale", rows) == nil || s.check(key, "", "", nil) == nil || s.check("", "", "", rows) == nil {
		t.Fatal("accepted stale version, rows or missing key")
	}
	c := appPublishConfirmation{Snapshot: s, Request: "request", Installed: "remote"}
	dest := appPublishResult{Target: "remote", Agents: []appChoice{{ID: "agent"}}}
	out := appPublishResult{Routes: map[string]string{"local": "agent"}}
	if !c.replay(update, "request", "", "", dest, &out) || !out.Saved || !out.Replayed {
		t.Fatal("expected exact replay")
	}
	if c.replay(update, "other", "", "", dest, &out) || c.replay(update, "request", "", "", appPublishResult{Target: "remote"}, &out) || c.replay(s, "request", "", "", dest, &out) {
		t.Fatal("false confirmation")
	}
}

func TestAppMoveChoice(t *testing.T) {
	if !appMoveQuestion("Click Move online on the plan card?") || appMoveQuestion("Cancel access?") || appMoveQuestion("Move online tomorrow?") {
		t.Fatal("choice match")
	}
}

// Exercise the real destination handler and workspace DB in a disposable project.
// No provider turn: check the exact agent route gate separately from page install.
func TestAppMoveDestinationRows(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t, func(r *gin.Engine) {
		r.POST("/api/query", workspacehandlers.QueryWorkflowDB)
		r.POST("/api/mutate", workspacehandlers.MutateWorkflowDB)
	})
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("PUBLIC_URL", "https://example.com")
	if err := defaultProjectOwners().SetPrivate("work", "test-team", true); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "source", OwnerID: "owner", On: true, Projects: []crewTeamProject{{ProjectID: "team"}}}); err != nil {
		t.Fatal(err)
	}
	c := &UserClaims{UserID: "owner", Username: "owner"}
	id := appReleaseID("source", "local", "items")
	args := map[string]any{"action": "receive_app", "publish_team": "source", "online_project": "team", "dashboard_id": id}
	send := func(status int) appPublishResult {
		t.Helper()
		body, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		f.api.handleDashboards(w, adminRequest(http.MethodPost, "/api/dashboards", string(body), c, nil))
		if w.Code != status {
			t.Fatalf("status=%d %s", w.Code, w.Body)
		}
		var reply appPublishResult
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	r := adminRequest(http.MethodPost, "/api/dashboards", "", c, nil)
	target := dashboardTarget{Kind: "crew", ID: "team", Root: externalCommandCrewRoot}
	create := func(agents []appChoice) string {
		t.Helper()
		tab, err := f.api.appAgent(r, c, target, id, "local", "Items", "Check items", agents)
		if err != nil {
			t.Fatal(err)
		}
		return tab
	}
	tab := create(nil)
	review := send(200)
	if tab == "" || create(review.Agents) != tab || !appSelected(appChoiceIDs(review.Agents), tab) {
		t.Fatal("destination agent not reused")
	}
	args["review_key"] = review.ReviewKey
	rel := &appRelease{Page: dashboards.Snapshot{Title: "Items", Files: map[string]string{"index.html": "<!doctype html><html><head><title>Items</title></head><body><main>Items</main></body></html>"}}, Tables: []appSeed{{Name: "items", Schema: "CREATE TABLE items (n INTEGER)", Columns: []string{"n"}, Rows: "[[1],[2],[3]]"}}, AgentRoutes: map[string]string{"local": "unrelated"}}
	args["release"] = rel
	send(409)
	rel.AgentRoutes = nil
	result := send(200)
	if !result.Saved || result.Target == "" {
		t.Fatal("no install receipt")
	}
	send(409)
	args["expected_revision"] = result.Target
	send(409)
	ctx := context.WithValue(context.Background(), UserContextKey, c)
	client := f.api.reportPreviewWorkspaceClient(ctx, c, externalCommandCrewRoot)
	data, err := client.QueryAuthorizedWorkflowDB(ctx, workspace.QueryWorkflowDBParams{DBPath: externalCommandCrewRoot + "/db/db.sqlite", SQL: "SELECT n FROM items ORDER BY n"})
	if err != nil || len(data.Rows) != 3 || fmt.Sprint(data.Rows[0]["n"], data.Rows[1]["n"], data.Rows[2]["n"]) != "1 2 3" {
		t.Fatalf("expected three rows, got %d err=%v", len(data.Rows), err)
	}
}

func TestAppMoveForward(t *testing.T) {
	const session = "app-choice"
	key := continueOnlineCardKey("owner", session)
	plan := &continueOnlinePlan{App: "items", ID: "proposal", Status: "proposed"}
	continueOnlineCards.Lock()
	continueOnlineCards.plans[key] = plan
	continueOnlineCards.Unlock()
	defer func() {
		workerForwardsOut.Delete(session)
		continueOnlineCards.Lock()
		delete(continueOnlineCards.plans, key)
		continueOnlineCards.Unlock()
	}()
	card := &workerNextCard{Owner: "owner", Question: "Click Move online on the plan card?"}
	if !rememberForwardedCard(session, card) || clearAppForward(session, "other") || !clearAppForward(session, "proposal") || clearAppForward(session, "proposal") {
		t.Fatal("wrong forwarded choice")
	}
	plan.Status = "moved"
	if rememberForwardedCard(session, card) {
		t.Fatal("stale forward")
	}
	card.Question = "Which connection?"
	if !rememberForwardedCard(session, card) || clearAppForward(session, "proposal") {
		t.Fatal("unrelated choice lost")
	}
}
