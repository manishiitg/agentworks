package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// #7142 Item 1: crewTeamContentDirFor / crewTeamFilesRootFor must resolve the
// exact same paths and errors as crewTeamContentDir / crewTeamFilesRoot (both
// directly and through a symlinked state root), and crewTeamTracker must read
// release-process.json without triggering any extra team.json header read.
func TestCrewTeamContentDirForParityAndTrackerZeroHeaderReread(t *testing.T) {
	realState := t.TempDir()
	linkParent := t.TempDir()
	symlinkState := filepath.Join(linkParent, "state-link")
	if err := os.Symlink(realState, symlinkState); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		stateRoot string
	}{
		{"direct_state_root", realState},
		{"symlink_state_root", symlinkState},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AGENTWORKS_STATE_ROOT", tc.stateRoot)
			t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

			teamShared := crewTeam{
				RegistryVersion: 1,
				ProjectID:       "team-shared",
				Name:            "Shared Team",
				OwnerID:         "owner",
				On:              true,
				People:          []crewTeamPerson{},
				Folder:          crewTeamFolder{ID: "fld-123", Folders: []string{"team", "docs"}},
				Agents:          map[string]crewTeamRegisteredAgent{},
			}
			dirShared, err := crewTeamDir(teamShared.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeCrewTeamFileAtomic(dirShared, teamShared); err != nil {
				t.Fatal(err)
			}

			gotDir, gotErr := crewTeamContentDirFor(teamShared)
			wantDir, wantErr := crewTeamContentDir(teamShared.ProjectID)
			if (gotErr != nil) != (wantErr != nil) || gotDir != wantDir {
				t.Fatalf("crewTeamContentDirFor mismatch: got=(%q, %v) want=(%q, %v)", gotDir, gotErr, wantDir, wantErr)
			}
			gotFiles, gotFilesErr := crewTeamFilesRootFor(teamShared)
			wantFiles, wantFilesErr := crewTeamFilesRoot(teamShared.ProjectID)
			if (gotFilesErr != nil) != (wantFilesErr != nil) || gotFiles != wantFiles {
				t.Fatalf("crewTeamFilesRootFor mismatch: got=(%q, %v) want=(%q, %v)", gotFiles, gotFilesErr, wantFiles, wantFilesErr)
			}

			// Unshared folder (empty ID or empty Folders) must return the same error.
			teamUnshared := teamShared
			teamUnshared.ProjectID = "team-unshared"
			teamUnshared.Folder = crewTeamFolder{ID: "", Folders: nil}
			dirUnshared, err := crewTeamDir(teamUnshared.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeCrewTeamFileAtomic(dirUnshared, teamUnshared); err != nil {
				t.Fatal(err)
			}
			if _, errA := crewTeamContentDirFor(teamUnshared); errA == nil {
				t.Fatal("expected crewTeamContentDirFor to reject unshared folder")
			} else if _, errB := crewTeamContentDir(teamUnshared.ProjectID); errB == nil || errA.Error() != errB.Error() {
				t.Fatalf("unshared folder error mismatch: for=%v legacy=%v", errA, errB)
			}

			// Invalid / traversal ProjectID must fail identically.
			badTeam := teamShared
			badTeam.ProjectID = "../escape"
			if _, errA := crewTeamContentDirFor(badTeam); errA == nil {
				t.Fatal("expected crewTeamContentDirFor to reject invalid project ID")
			} else if _, errB := crewTeamContentDir(badTeam.ProjectID); errB == nil || errA.Error() != errB.Error() {
				t.Fatalf("invalid project error mismatch: for=%v legacy=%v", errA, errB)
			}

			// Place release-process.json under team/ and prove crewTeamTracker reads it
			// with ZERO additional team.json header reads.
			if err := os.MkdirAll(filepath.Join(gotFiles, "team"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(gotFiles, "team", "release-process.json"), []byte(`{"tracker":"https://github.com/acme/app/issues"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			beforeBytes := crewTeamHeaderBytesRead.Load()
			beforeEarly := crewTeamHeaderEarlyStops.Load()
			beforeOld := crewTeamHeaderOldOrder.Load()
			tracker := crewTeamTracker(teamShared)
			if tracker != "https://github.com/acme/app/issues" {
				t.Fatalf("crewTeamTracker = %q, want https://github.com/acme/app/issues", tracker)
			}
			if crewTeamHeaderBytesRead.Load() != beforeBytes ||
				crewTeamHeaderEarlyStops.Load() != beforeEarly ||
				crewTeamHeaderOldOrder.Load() != beforeOld {
				t.Fatalf("crewTeamTracker unexpectedly re-read team.json: bytes=%d->%d early=%d->%d old=%d->%d",
					beforeBytes, crewTeamHeaderBytesRead.Load(),
					beforeEarly, crewTeamHeaderEarlyStops.Load(),
					beforeOld, crewTeamHeaderOldOrder.Load())
			}
		})
	}
}

// #7142 Item 2: crewTeamPanelRuntimeForTeam skips teamTask (0 extra activity
// reads) and reuses the request scope's termLookup and registry docs, while
// ordinary directory callers (annotateAgentRuntimeInfoFromReachWithTeam) still
// populate current_task.
func TestCrewTeamPanelRuntimeLabelsOnlySkipsTeamTaskAndReusesScope(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	ctx := crewroot.EnsureReadResolver(context.Background(), fsutil.WorkspaceDocsRoot())

	prevAPI := runningServerAPI
	runningServerAPI = f.api
	t.Cleanup(func() { runningServerAPI = prevAPI })

	// Clear the 30s panel runtime label cache so our test always exercises the miss path.
	crewTeamPanelRuntimeCache.Lock()
	crewTeamPanelRuntimeCache.entries = map[crewTeamPanelRuntimeKey]crewTeamPanelRuntimeEntry{}
	crewTeamPanelRuntimeCache.Unlock()

	otherKey := "team:chat:helper-1"
	store := defaultProductConversationRegistryStore()
	if err := store.writeDocument(ctx, productConversationRegistryPath("other"), productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, otherKey): {
				ProfileID:       crewProfileID,
				ResourceID:      "team",
				ConversationKey: otherKey,
				WorkspacePath:   externalCommandCrewRoot,
				SessionID:       "sess-helper-1",
				Provider:        "anthropic",
				ModelID:         "claude-sonnet-4-5",
				ReasoningEffort: "medium",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.writeDocument(ctx, productConversationRegistryPath("owner"), productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{},
	}); err != nil {
		t.Fatal(err)
	}

	helperID := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111111"
	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team",
		Name:            "Test Team",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "other"}},
		Agents: map[string]crewTeamRegisteredAgent{
			helperID: {
				ID:      helperID,
				OwnerID: "other",
				Tab:     "helper-1",
				ChatKey: otherKey,
				Name:    "Helper One",
				Place:   "server",
				InTeam:  true,
				Rule:    crewTeamDefaultRule(),
			},
		},
	}
	dir, err := crewTeamDir("team")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(dir, team); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "activity.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	reachRow := crewTeamReachableAgent{
		ID:       helperID,
		Kind:     "agent",
		PersonID: "other",
		Team:     "team",
		TeamName: "Test Team",
		Address:  crewTeamAgentBridgeAddress("other", helperID),
		Online:   true,
		Place:    "server",
	}

	// 1. Labels-only path (crewTeamPanelRuntimeForTeam): populates CLI/Engine/ModelID/ReasoningEffort
	//    with ZERO activityReads, and shares scope registryDoc reads.
	scope := newCrewTeamRequestScope("owner")
	scopedCtx := withCrewTeamRequestScope(ctx, scope)
	tabReply := crewTeamTabReply{
		Team:      team,
		Reachable: []crewTeamPanelReach{{TeamReachableAgent: reachRow}},
	}
	crewTeamPanelRuntimeForTeam(scopedCtx, team, "owner", &tabReply)
	gotLabels := tabReply.Reachable[0].TeamPanelRuntime
	if gotLabels.CLI == "" || gotLabels.Engine == "" || gotLabels.ModelID == "" {
		t.Fatalf("expected populated runtime labels from crewTeamPanelRuntimeForTeam, got: %+v", gotLabels)
	}
	if scope.activityReads.Load() != 0 {
		t.Fatalf("labels-only runtime lookup triggered %d activityReads, want 0", scope.activityReads.Load())
	}
	if scope.registryDocReads.Load() != 2 { // once for owner (caller), once for other (reachable owner)
		t.Fatalf("scope.registryDocReads = %d, want 2 (1 caller + 1 reachable owner)", scope.registryDocReads.Load())
	}

	// Calling again within the SAME request scope (even after clearing the 30s label cache)
	// must NOT re-read owner/other registry docs.
	crewTeamPanelRuntimeCache.Lock()
	crewTeamPanelRuntimeCache.entries = map[crewTeamPanelRuntimeKey]crewTeamPanelRuntimeEntry{}
	crewTeamPanelRuntimeCache.Unlock()
	tabReply2 := crewTeamTabReply{
		Team:      team,
		Reachable: []crewTeamPanelReach{{TeamReachableAgent: reachRow}},
	}
	crewTeamPanelRuntimeForTeam(scopedCtx, team, "owner", &tabReply2)
	if scope.registryDocReads.Load() != 2 {
		t.Fatalf("second labels-only call in same request re-read registry docs: %d, want 2", scope.registryDocReads.Load())
	}

	// 2. Non-labels-only path (annotateAgentRuntimeInfoFromReachWithTeam, used by directory)
	//    still invokes teamTask (incrementing activityReads) and matches all runtime label fields.
	dirRows := []map[string]interface{}{{"id": reachRow.Address}}
	f.api.annotateAgentRuntimeInfoFromReachWithTeam(scopedCtx, "owner", dirRows, []crewTeamReachableAgent{reachRow}, &team)
	if dirRows[0]["cli"] != gotLabels.CLI || dirRows[0]["engine"] != gotLabels.Engine || dirRows[0]["model_id"] != gotLabels.ModelID || dirRows[0]["reasoning_effort"] != gotLabels.ReasoningEffort {
		t.Fatalf("label parity mismatch vs directory path: labels=%+v dir=%+v", gotLabels, dirRows[0])
	}
	if scope.activityReads.Load() != 1 {
		t.Fatalf("directory caller activityReads = %d, want 1", scope.activityReads.Load())
	}
}

// #7142 Item 3: threading ctx (with crewroot.EnsureReadResolver + crewTeamRequestScope)
// into crewOwnerDefaultAgentKeyCtx must give identical keys and identical refusals
// to the Background() path across valid manifests, missing/invalid product.json,
// symlink escapes outside WorkspaceDocsRoot, cross-user symlinks, and missing
// registry entries, while sharing reads only within a single request scope.
func TestCrewOwnerDefaultAgentKeyCtxResolverAndSymlinkParity(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	f, _ := newExternalCrewCommandFixture(t)
	docs := fsutil.WorkspaceDocsRoot()
	resolverCtx := crewroot.EnsureReadResolver(context.Background(), docs)

	owners := defaultProjectOwners()
	store := defaultProductConversationRegistryStore()

	registerCrew := func(projectID, folder, ownerID string) {
		t.Helper()
		if err := owners.Register(projectOwnerRecord{
			Product:   "work",
			Folder:    folder,
			ProjectID: projectID,
			OwnerID:   ownerID,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Valid project + valid owner registry entry.
	validKey := "team:chat:root-valid"
	f.write(t, externalCommandCrewSettings+"/product.json", `{"schema_version":1,"product":"work","id":"team","default_agent_key":"`+validKey+`"}`)
	if err := store.writeDocument(resolverCtx, productConversationRegistryPath("owner"), productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, validKey): {
				ProfileID:       crewProfileID,
				ResourceID:      "team",
				ConversationKey: validKey,
				WorkspacePath:   externalCommandCrewRoot,
				SessionID:       "sess-valid",
			},
			// Also register keys for the refusal cases below so only path/manifest checks decide refusal.
			productConversationRegistryEntryKey(crewProfileID, "team-symfile:chat:main"): {
				ProfileID:       crewProfileID,
				ResourceID:      "team-symfile",
				ConversationKey: "team-symfile:chat:main",
				WorkspacePath:   "Crew/symfile-crew",
				SessionID:       "sess-symfile",
			},
			productConversationRegistryEntryKey(crewProfileID, "team-symdir:chat:main"): {
				ProfileID:       crewProfileID,
				ResourceID:      "team-symdir",
				ConversationKey: "team-symdir:chat:main",
				WorkspacePath:   "Crew/symdir-crew",
				SessionID:       "sess-symdir",
			},
			productConversationRegistryEntryKey(crewProfileID, "team-crossuser:chat:main"): {
				ProfileID:       crewProfileID,
				ResourceID:      "team-crossuser",
				ConversationKey: "team-crossuser:chat:main",
				WorkspacePath:   "_users/owner/Crew/crossuser-crew",
				SessionID:       "sess-crossuser",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Missing product.json.
	registerCrew("team-missing", "missing-crew", "owner")
	if err := os.MkdirAll(filepath.Join(docs, "Crew", "missing-crew"), 0o700); err != nil {
		t.Fatal(err)
	}

	// 3. Invalid/malformed product.json.
	registerCrew("team-malformed", "malformed-crew", "owner")
	f.write(t, "Crew/malformed-crew/.agentworks/settings/product.json", `{not valid json`)

	// 4. Symlink product.json pointing OUTSIDE WorkspaceDocsRoot.
	outsideDir := t.TempDir()
	outsideManifest := filepath.Join(outsideDir, "product.json")
	if err := os.WriteFile(outsideManifest, []byte(`{"schema_version":1,"product":"work","id":"team-symfile","default_agent_key":"team-symfile:chat:main"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	registerCrew("team-symfile", "symfile-crew", "owner")
	symfileSettingsDir := filepath.Join(docs, "Crew", "symfile-crew", ".agentworks", "settings")
	if err := os.MkdirAll(symfileSettingsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideManifest, filepath.Join(symfileSettingsDir, "product.json")); err != nil {
		t.Fatal(err)
	}

	// 5. Symlink project folder pointing OUTSIDE WorkspaceDocsRoot.
	outsideCrewDir := t.TempDir()
	outsideCrewSettings := filepath.Join(outsideCrewDir, ".agentworks", "settings")
	if err := os.MkdirAll(outsideCrewSettings, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideCrewSettings, "product.json"), []byte(`{"schema_version":1,"product":"work","id":"team-symdir","default_agent_key":"team-symdir:chat:main"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	registerCrew("team-symdir", "symdir-crew", "owner")
	if err := os.Symlink(outsideCrewDir, filepath.Join(docs, "Crew", "symdir-crew")); err != nil {
		t.Fatal(err)
	}

	// 6. Cross-user symlink: file inside _users/owner/ pointing to _users/other/.
	otherSecretDir := filepath.Join(docs, "_users", "other", "Crew", "secret-crew")
	if err := os.MkdirAll(otherSecretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	otherSecretManifest := filepath.Join(otherSecretDir, "product.json")
	if err := os.WriteFile(otherSecretManifest, []byte(`{"schema_version":1,"product":"work","id":"team-crossuser","default_agent_key":"team-crossuser:chat:main"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ownerCrossDir := filepath.Join(docs, "_users", "owner", "Crew", "crossuser-crew")
	if err := os.MkdirAll(ownerCrossDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherSecretManifest, filepath.Join(ownerCrossDir, "product.json")); err != nil {
		t.Fatal(err)
	}
	if _, errBg := readCrewProjectMetadata(context.Background(), crewProfileID, "_users/owner/Crew/crossuser-crew"); errBg == nil {
		t.Fatal("expected Background() readCrewProjectMetadata to refuse cross-user symlink")
	}
	if _, errRes := readCrewProjectMetadata(resolverCtx, crewProfileID, "_users/owner/Crew/crossuser-crew"); errRes == nil {
		t.Fatal("expected EnsureReadResolver readCrewProjectMetadata to refuse cross-user symlink")
	}

	// 7. Mismatched manifest.ID.
	registerCrew("team-mismatch", "mismatch-crew", "owner")
	f.write(t, "Crew/mismatch-crew/.agentworks/settings/product.json", `{"schema_version":1,"product":"work","id":"other-project","default_agent_key":"team-mismatch:chat:main"}`)

	cases := []struct {
		name      string
		projectID string
		want      string
	}{
		{"valid_project", "team", validKey},
		{"missing_product_json", "team-missing", ""},
		{"malformed_product_json", "team-malformed", ""},
		{"symlink_product_json_escape", "team-symfile", ""},
		{"symlink_project_dir_escape", "team-symdir", ""},
		{"mismatched_manifest_id", "team-mismatch", ""},
	}

	scope := newCrewTeamRequestScope("owner")
	scopedCtx := withCrewTeamRequestScope(resolverCtx, scope)
	for _, tc := range cases {
		bgGot := crewOwnerDefaultAgentKey(tc.projectID)
		ctxGot := crewOwnerDefaultAgentKeyCtx(resolverCtx, tc.projectID)
		scopedGot := crewOwnerDefaultAgentKeyCtx(scopedCtx, tc.projectID)
		if bgGot != tc.want || ctxGot != bgGot || scopedGot != bgGot {
			t.Fatalf("%s: parity mismatch: want=%q background=%q resolverCtx=%q scopedCtx=%q", tc.name, tc.want, bgGot, ctxGot, scopedGot)
		}
	}

	// 8. Request-scope sharing + zero cross-request caching:
	//    Calling 5x inside one scope performs 1 defaultKeyRead and 1 registryDocRead;
	//    mutating product.json is immediately visible to the next fresh scope.
	freshScope := newCrewTeamRequestScope("owner")
	freshCtx := withCrewTeamRequestScope(resolverCtx, freshScope)
	for i := 0; i < 5; i++ {
		if got := crewOwnerDefaultAgentKeyCtx(freshCtx, "team"); got != validKey {
			t.Fatalf("call %d: got %q, want %q", i, got, validKey)
		}
	}
	if freshScope.defaultKeyReads.Load() != 1 || freshScope.registryDocReads.Load() != 1 {
		t.Fatalf("expected 1 defaultKeyRead and 1 registryDocRead across 5 calls in one scope, got %d / %d",
			freshScope.defaultKeyReads.Load(), freshScope.registryDocReads.Load())
	}

	// Delete product.json and confirm a new request scope immediately refuses (no cross-request cache).
	if err := os.Remove(filepath.Join(docs, externalCommandCrewSettings, "product.json")); err != nil {
		t.Fatal(err)
	}
	nextScope := newCrewTeamRequestScope("owner")
	nextCtx := withCrewTeamRequestScope(resolverCtx, nextScope)
	if got := crewOwnerDefaultAgentKeyCtx(nextCtx, "team"); got != "" {
		t.Fatalf("next request after product.json removal returned stale key %q, want empty", got)
	}
}
