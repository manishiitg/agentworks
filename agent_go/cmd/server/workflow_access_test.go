package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkflowAccessResolution(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
	  {"id":"a1","username":"alice","admin":true,"can_create":true,"products":[]},
	  {"id":"b2","username":"bob","can_create":true,"products":[]},
	  {"id":"c3","username":"carol","role":"member","products":[]},
	  {"id":"d4","username":"dan","can_create":true,"products":[]}
	]}`)
	alice, bob, carol, dan := &UserClaims{UserID: "a1"}, &UserClaims{UserID: "b2"}, &UserClaims{UserID: "c3"}, &UserClaims{UserID: "d4"}

	owned := &WorkflowManifest{ID: "w1", CreatedBy: "b2", Access: &WorkflowAccess{Owners: []string{"b2"}, Readers: []string{"c3"}}}
	if got := workflowAccessForManifest(bob, owned); got != WorkflowAccessOwner {
		t.Fatalf("owner: %s", got)
	}
	if got := workflowAccessForManifest(carol, owned); got != WorkflowAccessRead {
		t.Fatalf("reader: %s", got)
	}
	if got := workflowAccessForManifest(dan, owned); got != WorkflowAccessNone {
		t.Fatalf("unrelated member must not see it: %s", got)
	}
	if got := workflowAccessForManifest(alice, owned); got != WorkflowAccessOwner {
		t.Fatalf("admin is owner of everything: %s", got)
	}

	// created_by alone names the owner on manifests written before the access block existed.
	legacyCreated := &WorkflowManifest{ID: "w2", CreatedBy: "d4"}
	if got := workflowAccessForManifest(dan, legacyCreated); got != WorkflowAccessOwner {
		t.Fatalf("created_by owner: %s", got)
	}
	if got := workflowAccessForManifest(bob, legacyCreated); got != WorkflowAccessNone {
		t.Fatalf("created_by excludes others: %s", got)
	}

	// No ownership record at all: the account tier applies, as before phase 3.
	unowned := &WorkflowManifest{ID: "w3"}
	if got := workflowAccessForManifest(bob, unowned); got != WorkflowAccessWrite {
		t.Fatalf("unowned for a member: %s", got)
	}
}

func TestFilterAnnotatesMyAccessAndHidesUnshared(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"b2","username":"bob","can_create":true,"products":[]},{"id":"d4","username":"dan","can_create":true,"products":[]}]}`)
	discovered := []DiscoveredWorkflow{
		{WorkspacePath: "Workflow/mine", Manifest: &WorkflowManifest{ID: "mine", Access: &WorkflowAccess{Owners: []string{"b2"}}}},
		{WorkspacePath: "Workflow/shared", Manifest: &WorkflowManifest{ID: "shared", Access: &WorkflowAccess{Owners: []string{"d4"}, Readers: []string{"b2"}}}},
		{WorkspacePath: "Workflow/theirs", Manifest: &WorkflowManifest{ID: "theirs", Access: &WorkflowAccess{Owners: []string{"d4"}}}},
		{WorkspacePath: "Workflow/legacy", Manifest: &WorkflowManifest{ID: "legacy"}},
	}
	got := filterWorkflowManifestsForUser(&UserClaims{UserID: "b2"}, discovered)
	want := map[string]WorkflowAccessLevel{"Workflow/mine": WorkflowAccessOwner, "Workflow/shared": WorkflowAccessRead, "Workflow/legacy": WorkflowAccessWrite}
	if len(got) != len(want) {
		t.Fatalf("got %d workflows, want %d: %+v", len(got), len(want), got)
	}
	for _, w := range got {
		if want[w.WorkspacePath] != w.MyAccess {
			t.Fatalf("%s: my_access=%s want %s", w.WorkspacePath, w.MyAccess, want[w.WorkspacePath])
		}
	}
}

// PLAT-767 with two roles (#7974): an admin may keep a member from creating workflows (create_products without
// agentworks); the member still builds a workflow they own.
func TestMemberKeptFromCreatingWorkflowsStillEditsOwnedOne(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"e5","username":"erin","role":"member","create_products":["work"],"products":["agentworks"]}]}`)
	claims := &UserClaims{UserID: "e5", Username: "erin"}

	owned := &WorkflowManifest{ID: "owned", Access: &WorkflowAccess{Owners: []string{"e5"}}}
	if got := workflowAccessForManifest(claims, owned); got != WorkflowAccessOwner {
		t.Fatalf("owned workflow access = %s, want owner", got)
	}

	createCalled := false
	handler := requireWorkflowCreateAccess(func(w http.ResponseWriter, _ *http.Request) {
		createCalled = true
		w.WriteHeader(http.StatusCreated)
	})
	rec := httptest.NewRecorder()
	handler(rec, adminRequest(http.MethodPost, "/api/workflows/manifest", `{}`, claims, nil))
	if createCalled || rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"required_access":"create"`) {
		t.Fatalf("narrowed member create gate = code %d body %s called=%v", rec.Code, rec.Body.String(), createCalled)
	}

	writeCalled := false
	writeHandler := requireWorkflowWriteAccess(func(w http.ResponseWriter, _ *http.Request) {
		writeCalled = true
		w.WriteHeader(http.StatusNoContent)
	})
	rec = httptest.NewRecorder()
	writeHandler(rec, adminRequest(http.MethodPut, "/api/workflows/manifest", `{}`, claims, nil))
	if !writeCalled || rec.Code != http.StatusNoContent {
		t.Fatalf("narrowed member write gate = code %d called=%v", rec.Code, writeCalled)
	}
}

func TestSessionVisibility(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"a1","username":"alice","admin":true,"can_create":true,"products":[]},{"id":"b2","username":"bob","can_create":true,"products":[]}]}`)
	bob, alice := &UserClaims{UserID: "b2"}, &UserClaims{UserID: "a1"}
	if !sessionVisibleTo("b2", bob) || sessionVisibleTo("a1", bob) {
		t.Fatal("own session visible, someone else's not")
	}
	if sessionVisibleTo("", bob) {
		t.Fatal("an unowned session must not be visible to every member")
	}
	if !sessionVisibleTo("", alice) {
		t.Fatal("an unowned session is visible to an admin")
	}
	t.Setenv("MULTI_USER_MODE", "false")
	if !sessionVisibleTo("", &UserClaims{UserID: "default"}) {
		t.Fatal("single-user mode keeps unowned sessions visible")
	}
}

func TestUserDirectoryPickerListsEnabledUsersOnly(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"b2","username":"bob","email":"bob@x.io","can_create":true,"products":[]},{"id":"c3","username":"carol","can_create":false,"products":[]},{"id":"d4","username":"dave","disabled":true,"products":[]}]}`)
	api := &StreamingAPI{}
	// Directory picker lists enabled users only, never hashes or roles. (Team accounts were retired with the Team agent.)
	rec := httptest.NewRecorder()
	api.handleUserDirectory(rec, adminRequest(http.MethodGet, "/api/users/directory", "", &UserClaims{UserID: "c3"}, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"bob"`) || strings.Contains(rec.Body.String(), "password") || strings.Contains(rec.Body.String(), "can_create") || strings.Contains(rec.Body.String(), "dave") {
		t.Fatalf("directory: %d %s", rec.Code, rec.Body.String())
	}
}

func TestRunBotRouteAccessForLegacyUnownedWorkflow(t *testing.T) {
	manifest := &WorkflowManifest{ID: "legacy-workflow"}
	claims := &UserClaims{UserID: "bot:slack:channel", Provider: "bot_route", BotRouteWorkflowID: manifest.ID, BotRouteGrant: "run"}
	if got := workflowAccessForManifest(claims, manifest); got != WorkflowAccessRead {
		t.Fatalf("explicit Run route rejected legacy workflow: %s", got)
	}
	claims.BotRouteWorkflowID = "other-workflow"
	if got := workflowAccessForManifest(claims, manifest); got != WorkflowAccessNone {
		t.Fatalf("route granted access to another workflow: %s", got)
	}
	claims.BotRouteWorkflowID = manifest.ID
	claims.BotRouteGrant = "owner"
	if got := workflowAccessForManifest(claims, manifest); got != WorkflowAccessNone {
		t.Fatalf("legacy workflow granted bot authoring access: %s", got)
	}
}

func TestWorkflowEditorsGrant(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
	  {"id":"b2","username":"bob","can_create":true,"products":[]},
	  {"id":"c3","username":"carol","role":"member","products":[]},
	  {"id":"e5","username":"erin","role":"member","products":["agentworks"]}
	]}`)
	bob, carol, erin := &UserClaims{UserID: "b2"}, &UserClaims{UserID: "c3"}, &UserClaims{UserID: "e5"}

	shared := &WorkflowManifest{ID: "w1", Access: &WorkflowAccess{
		Owners: []string{"b2", "e5"}, Readers: []string{"c3"},
	}}
	if got := workflowAccessForManifest(erin, shared); got != WorkflowAccessOwner {
		t.Fatalf("second owner: %s", got)
	}
	if got := workflowAccessForManifest(carol, shared); got != WorkflowAccessRead {
		t.Fatalf("person who can use it: %s", got)
	}
	if got := workflowAccessForManifest(bob, shared); got != WorkflowAccessOwner {
		t.Fatalf("owner: %s", got)
	}
}

// Every workflow owner builds it (owner, 2026-10-16); the main owner (the creator while still listed, else the first listed
// owner) is who it runs as. People who can use it run it. A Goal has the same two tiers.
func TestWorkflowOwnersBuildAndMainOwnerRunsIt(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
	  {"id":"a1","username":"alice","admin":true,"can_create":true,"products":[]},
	  {"id":"b2","username":"bob","can_create":true,"products":[]},
	  {"id":"c3","username":"carol","can_create":true,"products":[]},
	  {"id":"d4","username":"dan","can_create":true,"products":[]},
	  {"id":"e5","username":"erin","can_create":true,"products":[]}
	]}`)
	alice, bob, carol, dan, erin := &UserClaims{UserID: "a1"}, &UserClaims{UserID: "b2"}, &UserClaims{UserID: "c3"}, &UserClaims{UserID: "d4"}, &UserClaims{UserID: "e5"}
	access := &WorkflowAccess{Owners: []string{"c3", "b2"}, Readers: []string{"d4", "e5"}}
	relay := &WorkflowManifest{ID: "r1", CreatedBy: "b2", Access: access}
	for who, want := range map[*UserClaims]WorkflowAccessLevel{bob: WorkflowAccessOwner, carol: WorkflowAccessOwner, dan: WorkflowAccessRead, erin: WorkflowAccessRead, alice: WorkflowAccessOwner} {
		if got := workflowAccessForManifest(who, relay); got != want {
			t.Errorf("relay %s: got %s want %s", who.UserID, got, want)
		}
	}
	if relay.executionOwner() != "b2" {
		t.Errorf("the main owner is the creator: %s", relay.executionOwner())
	}
	// Creator no longer listed: the first listed owner is the main owner; the other still builds.
	moved := &WorkflowManifest{ID: "r2", CreatedBy: "x9", Access: &WorkflowAccess{Owners: []string{"c3", "b2"}}}
	if moved.executionOwner() != "c3" || workflowAccessForManifest(bob, moved) != WorkflowAccessOwner {
		t.Errorf("main owner %s; second owner access %s", moved.executionOwner(), workflowAccessForManifest(bob, moved))
	}
	workflow := &WorkflowManifest{ID: "w9", CreatedBy: "b2", Access: access}
	if got := workflowAccessForManifest(carol, workflow); got != WorkflowAccessOwner {
		t.Errorf("a workflow keeps several owners: %s", got)
	}
	if got := workflowAccessForManifest(dan, workflow); got != WorkflowAccessRead {
		t.Errorf("someone who can use a Goal runs it: %s", got)
	}
}
