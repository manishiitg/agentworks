package server

import (
	"context"
	"reflect"
	"testing"
)

func TestAutoSelectInstalledWorkspaceSkillsAndDeselect(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	_ = f
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	workspace := externalCommandCrewRoot

	autoSelectInstalledWorkspaceSkills(ctx, workspace, "release-check", "deploy-guide", "release-check")
	got, err := productSelectedSkills(ctx, crewProfileID, workspace)
	if err != nil {
		t.Fatalf("productSelectedSkills after install: %v", err)
	}
	want := []string{"deploy-guide", "release-check"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("selected_skills after install = %v, want %v", got, want)
	}

	autoDeselectUninstalledWorkspaceSkill(ctx, workspace, "deploy-guide")
	got, err = productSelectedSkills(ctx, crewProfileID, workspace)
	if err != nil {
		t.Fatalf("productSelectedSkills after uninstall: %v", err)
	}
	want = []string{"release-check"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("selected_skills after uninstall = %v, want %v", got, want)
	}

	// Non-project paths are safely ignored.
	autoSelectInstalledWorkspaceSkills(ctx, "Chats", "ignored-skill")
	autoDeselectUninstalledWorkspaceSkill(ctx, "Chats", "ignored-skill")
}
