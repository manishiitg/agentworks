package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// #7072: kind=motion and kind=sidebar must skip crewDashboardsTabWho and
// crewTeamArtifacts (read_shared=false), and kind=sidebar must return both
// dashboard and motion items in a single request while kind=all still reads
// shared Team artifacts.
func TestCrewDashboardsTabMotionAndSidebarSkipSharedArtifacts(t *testing.T) {
	logs := captureLogs(t)
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","products":["work"]},{"id":"member","role":"member","products":["work"]}]}`)
	if err := writeCrewTeam(crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member"}},
		Folder:    crewTeamFolder{ID: "f1", Folders: []string{"team"}},
	}); err != nil {
		t.Fatal(err)
	}
	owner := &UserClaims{UserID: "owner", Username: "owner"}
	ctx := context.WithValue(context.Background(), UserContextKey, owner)
	artifact, plain := true, false
	for id, page := range map[string]struct {
		artifact *bool
		files    map[string]string
	}{
		"plan":  {&artifact, map[string]string{"index.html": "<p>Plan</p>"}},
		"sales": {&plain, map[string]string{"index.html": "<p>Sales</p>"}},
		"promo": {&plain, map[string]string{"index.html": "<script>report.motion.create({id:'promo',duration:5,render:()=>{}})</script>"}},
	} {
		if _, err := dashboardWorkspaceRequest(ctx, dashboards.Request{
			Root:     externalCommandCrewRoot,
			Action:   "create",
			ID:       id,
			Title:    "Page " + id,
			Artifact: page.artifact,
			Edit:     true,
			Files:    page.files,
		}); err != nil {
			t.Fatal(err)
		}
	}
	roots, found, err := crewStorageRoots(externalCommandCrewRoot)
	if err != nil || !found {
		t.Fatalf("project roots: %v %v", found, err)
	}
	if err := os.MkdirAll(filepath.Join(roots.Files, "team", "artifacts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(roots.Files, "team", "artifacts", "roadmap.html"),
		[]byte(dashboardTeamStamp("<html><head><title>Roadmap</title></head><body>Q1</body></html>", dashboardTeamMark{ID: "roadmap", Title: "Roadmap", By: "teammate", Code: "23456789ab", Project: "elsewhere"})),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	getTab := func(kind string) crewDashboardsTab {
		t.Helper()
		w := httptest.NewRecorder()
		f.api.handleCrewTeamDashboardsTab(w, adminRequest(http.MethodGet, "/api/crew-teams/team/dashboards-tab?kind="+kind, "", owner, map[string]string{"project": "team"}))
		var tab crewDashboardsTab
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &tab) != nil {
			t.Fatalf("kind=%s: %d %s", kind, w.Code, w.Body.String())
		}
		return tab
	}

	// 1. kind=motion skips shared artifacts and returns only the motion page.
	motionTab := getTab("motion")
	if motionTab.Filter != "motion" || len(motionTab.Items) != 1 || motionTab.Items[0].ID != "promo" || motionTab.Items[0].Kind != "motion" {
		t.Fatalf("unexpected kind=motion response: %+v", motionTab)
	}

	// 2. kind=sidebar skips shared artifacts and returns both dashboard + motion in one call.
	sidebarTab := getTab("sidebar")
	if sidebarTab.Filter != "sidebar" || len(sidebarTab.Items) != 2 {
		t.Fatalf("unexpected kind=sidebar response: %+v", sidebarTab)
	}
	gotKinds := map[string]string{}
	for _, it := range sidebarTab.Items {
		gotKinds[it.ID] = it.Kind
	}
	if gotKinds["sales"] != "dashboard" || gotKinds["promo"] != "motion" {
		t.Fatalf("expected sales=dashboard and promo=motion in sidebar tab, got %+v", gotKinds)
	}

	// 3. kind=all still reads shared Team artifacts.
	allTab := getTab("all")
	if allTab.Filter != "all" {
		t.Fatalf("expected filter=all, got %q", allTab.Filter)
	}
	foundOwnArtifact, foundTeamArtifact := false, false
	for _, it := range allTab.Items {
		if it.ID == "plan" && !it.FromTeam {
			foundOwnArtifact = true
		}
		if it.ID == "roadmap" && it.FromTeam {
			foundTeamArtifact = true
		}
	}
	if !foundOwnArtifact || !foundTeamArtifact {
		t.Fatalf("expected kind=all to include own artifact + shared Team artifact, got %+v", allTab.Items)
	}

	// 4. Verify [CREW_DASHBOARDS] event=tab_read logged read_shared=false for motion/sidebar and true for all.
	logText := logs.String()
	for _, want := range []string{
		"kind=motion read_shared=false",
		"kind=sidebar read_shared=false rows=2 items=2", // the artifact is left out of the list, not filtered afterwards
		"kind=all read_shared=true",
	} {
		found := false
		for _, line := range strings.Split(logText, "\n") {
			found = found || (strings.Contains(line, "[CREW_DASHBOARDS] project=team event=tab_read ") && strings.Contains(line, want))
		}
		if !found {
			t.Fatalf("expected a tab_read log line with %q, got:\n%s", want, logText)
		}
	}
}
