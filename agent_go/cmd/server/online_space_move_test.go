package server

import (
	"context"
	"testing"
)

func TestMoveDoesNotGrantVaultAccess(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	r := defaultProjectOwners()
	if _, err := r.AddUser(crewProfileID, "test-team", "other"); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(projectOwnerRecord{Product: crewProfileID, Folder: "sample", OwnerID: "other", ProjectID: "personal", Private: true, Shared: true, MineFor: "team"}); err != nil {
		t.Fatal(err)
	}
	if id, err := moveTeamProject("personal", "other"); err != nil || id != "team" {
		t.Fatalf("member move: %q %v", id, err)
	}
	if _, err := moveTeamProject("personal", "owner"); err == nil {
		t.Fatal("Team owner cannot move a member's personal chat")
	}
	review := onlineMoveReview{Project: "team", Items: []onlineMoveItem{{ID: "item"}}}
	if why := f.api.addMoveItems(context.Background(), "other", &review, []string{"item"}); why != "not_project_owner" {
		t.Fatal(why)
	}
	if why := f.api.addMoveItems(context.Background(), "other", &review, nil); why != "" {
		t.Fatal(why)
	}
}
