package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func resetMacCompanyKeysCache() {
	macCompanyKeysCache.Range(func(k, _ any) bool {
		macCompanyKeysCache.Delete(k)
		return true
	})
}

// Regression test for #5601: a paired Mac project whose server sign-in is missing or
// mismatched must never fall back to an unrelated single server sign-in for company keys,
// while an unpaired project with a single server sign-in still receives company keys.
func TestMacCompanyKeysDoNotFallbackOnPairedLookupError(t *testing.T) {
	desktopTestEnvironment(t)
	docsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	resetMacCompanyKeysCache()
	t.Cleanup(resetMacCompanyKeysCache)

	var otherCalls atomic.Int32
	otherServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/vault/me/company-keys" {
			otherCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []resolvedSecret{{Name: "OTHER_CO_KEY", Value: "secret-from-other-company"}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer otherServer.Close()

	const owner = "alice"
	const pairedProj = "paired-broken-proj"
	const unpairedProj = "unpaired-proj"
	for _, id := range []string{pairedProj, unpairedProj} {
		if err := os.MkdirAll(filepath.Join(docsDir, "Crew", id), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: id, ProjectID: id, OwnerID: owner}); err != nil {
			t.Fatal(err)
		}
	}
	// User has exactly one saved server sign-in (otherServer), NOT the paired project's server.
	if err := writeDesktopConnections(owner, []desktopConnection{{ID: "conn-other", Name: "OtherCo", Server: otherServer.URL, Token: "tok"}}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(pairedProj, crewroot.SyncBinding{
		Mode:          "relay",
		PairID:        "pair-broken",
		Side:          "local",
		Editing:       "local",
		ConnectionID:  "conn-missing",
		PeerProjectID: "remote-proj",
		PeerServer:    "https://paired.example.com",
	}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	gotPaired := api.addServerCompanyKeys(context.Background(), owner, "Crew/"+pairedProj, nil)
	if len(gotPaired) != 0 {
		t.Fatalf("paired lookup error leaked keys from unrelated server: %+v", gotPaired)
	}
	if otherCalls.Load() != 0 {
		t.Fatalf("paired lookup error must not call unrelated server, got %d calls", otherCalls.Load())
	}

	// Allowed case: unpaired project still uses the user's single server sign-in.
	gotUnpaired := api.addServerCompanyKeys(context.Background(), owner, "Crew/"+unpairedProj, nil)
	if len(gotUnpaired) != 1 || gotUnpaired[0].Name != "OTHER_CO_KEY" {
		t.Fatalf("unpaired project did not receive single-server company key: %+v", gotUnpaired)
	}
}

// Regression test for #5601: Mac workflow runs (including Workflow/<id> Crew executables)
// receive remote selected secrets and company keys from the paired company server, and
// list_secrets (secretPlaces) reflects Mac company keys and Mac-accurate guidance.
func TestMacWorkflowRunSecretsAndSecretPlaces(t *testing.T) {
	desktopTestEnvironment(t)
	docsDir := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docsDir)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	resetMacCompanyKeysCache()
	resetServerVaultSecretCache()
	t.Cleanup(func() {
		resetMacCompanyKeysCache()
		resetServerVaultSecretCache()
	})

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/vault/me/secret/VLT_TEST1__API_KEY":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": "remote-api-val"})
		case "/api/vault/me/company-keys":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []resolvedSecret{{Name: "COMPANY_SHARED_KEY", Value: "company-val"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	const owner = "alice"
	const projectID = "mac-wf-proj"
	const wfID = "wf-mac-secrets-1"
	const connID = "conn-mac-wf"
	if err := os.MkdirAll(filepath.Join(docsDir, "Crew", projectID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(docsDir, "Workflow", wfID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: projectID, ProjectID: projectID, OwnerID: owner}); err != nil {
		t.Fatal(err)
	}
	if err := registerCrewExecutable(crewExecutableBinding{
		ID:       wfID,
		CrewID:   projectID,
		CrewRoot: "Crew/" + projectID,
		Root:     "Workflow/" + wfID,
		Kind:     "script",
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeDesktopConnections(owner, []desktopConnection{{ID: connID, Name: "Company", Server: remote.URL, Token: "tok"}}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(projectID, crewroot.SyncBinding{
		Mode:          "relay",
		PairID:        "pair-mac-wf",
		Side:          "local",
		Editing:       "local",
		ConnectionID:  connID,
		PeerProjectID: "remote-proj",
		PeerServer:    remote.URL,
	}); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	sel := []string{"VLT_TEST1__API_KEY"}
	rows, err := api.projectRunSecrets(context.Background(), owner, "Workflow/"+wfID, &sel)
	if err != nil {
		t.Fatalf("projectRunSecrets failed: %v", err)
	}
	byName := map[string]string{}
	for _, r := range rows {
		byName[r.Name] = r.Value
	}
	if byName["API_KEY"] != "remote-api-val" {
		t.Fatalf("expected remote selected secret API_KEY, got %+v", byName)
	}
	if byName["COMPANY_SHARED_KEY"] != "company-val" {
		t.Fatalf("expected company key COMPANY_SHARED_KEY, got %+v", byName)
	}

	view := api.secretPlaces(context.Background(), owner, "Crew/"+projectID)
	if !slices.Contains(view.Uses, "COMPANY_SHARED_KEY") {
		t.Fatalf("expected COMPANY_SHARED_KEY in Uses, got %+v", view.Uses)
	}
	foundCompanyPlace := false
	for _, p := range view.Places {
		if p.Place == secretPlaceCompany && slices.Contains(p.Keys, "COMPANY_SHARED_KEY") {
			foundCompanyPlace = true
		}
	}
	if !foundCompanyPlace {
		t.Fatalf("expected company place with COMPANY_SHARED_KEY, got %+v", view.Places)
	}
	if strings.Contains(view.Note, "way_add") {
		t.Fatalf("Mac secretPlaces note must not tell agents to use Team way_add: %q", view.Note)
	}
}
