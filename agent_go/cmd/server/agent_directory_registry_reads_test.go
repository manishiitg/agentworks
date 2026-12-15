package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// #2980: repeated directory rows must decode a person's registry once, but
// still revalidate every read, observe changes, and never reuse another owner.
func TestDirectoryRegistryReadsKeepCurrentOwnerAndChatScope(t *testing.T) {
	store, files := memoryProductConversationStore()
	ctx, finish := startDirectoryRegistryReads(t.Context())
	defer finish()
	makeRaw := func(session string) string {
		raw, err := json.Marshal(productConversationRegistryDocument{
			Entries: map[string]ProductConversationRecord{
				"work/project:chat:one": {ProfileID: "work", ConversationKey: "project:chat:one", WorkspacePath: "Crew/example", SessionID: session, SelectedSkills: []string{"original"}, CurrentWorkflowRun: &productConversationWorkflowRun{WorkflowID: "workflow", Folder: "original"}},
				"work/other:chat:two":   {ProfileID: "work", ConversationKey: "other:chat:two", WorkspacePath: "Crew/other", SessionID: "other-project"},
			},
			Agents: map[string]ProductAgentIdentity{"work/project:chat:one": {Name: "Named", Examples: []string{"original"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	path := productConversationRegistryPath("owner")
	files[path] = makeRaw("owner-session")
	files[productConversationRegistryPath("other")] = makeRaw("other-owner-session")
	chats, err := store.projectChats(ctx, "owner", "work", "project")
	if err != nil || len(chats) != 1 {
		t.Fatalf("owner chats: %v %v", chats, err)
	}
	chats[0].SelectedSkills[0] = "changed-output"
	chats[0].CurrentWorkflowRun.Folder = "changed-output"
	identities, err := store.agentIdentities(ctx, "owner", "work", "project")
	if err != nil {
		t.Fatal(err)
	}
	identities["project:chat:one"].Examples[0] = "changed-output"
	chats, err = store.projectChats(ctx, "owner", "work", "project")
	if err != nil || chats[0].SessionID != "owner-session" || chats[0].SelectedSkills[0] != "original" || chats[0].CurrentWorkflowRun.Folder != "original" {
		t.Fatalf("snapshot changed: %v %v", chats, err)
	}
	identity, err := store.agentIdentity(ctx, "owner", "work", "project:chat:one")
	if err != nil || identity.Examples[0] != "original" {
		t.Fatalf("identity changed: %v %v", identity, err)
	}
	scope := ctx.Value(directoryRegistryReadsKey{}).(*directoryRegistryReads)
	if scope.decodes != 1 || scope.hits != 3 {
		t.Fatalf("unchanged registry decoded repeatedly: %d decodes / %d hits", scope.decodes, scope.hits)
	}
	other, err := store.projectChats(ctx, "other", "work", "project")
	if err != nil || other[0].SessionID != "other-owner-session" {
		t.Fatalf("owner boundary lost: %v %v", other, err)
	}
	otherProject, err := store.projectChats(ctx, "owner", "work", "other")
	if err != nil || len(otherProject) != 1 || otherProject[0].SessionID != "other-project" {
		t.Fatalf("project boundary lost: %v %v", otherProject, err)
	}
	wrongProfile, err := store.projectChats(ctx, "owner", "different", "project")
	if err != nil || len(wrongProfile) != 0 {
		t.Fatalf("profile boundary lost: %v %v", wrongProfile, err)
	}
	// An ordinary mutation loader must never receive the borrowed maps.
	mutable, err := store.loadDocument(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	delete(mutable.Entries, "work/project:chat:one")
	chats, err = store.projectChats(ctx, "owner", "work", "project")
	if err != nil || len(chats) != 1 {
		t.Fatal("mutation loader reused scoped map", err)
	}
	files[path] = makeRaw("replacement")
	chats, err = store.projectChats(ctx, "owner", "work", "project")
	if err != nil || chats[0].SessionID != "replacement" {
		t.Fatal("within-request change missed", err)
	}
	read := store.read
	store.read = func(context.Context, string) (string, bool, error) { return "", false, errors.New("read denied") }
	if _, err = store.projectChats(ctx, "owner", "work", "project"); err == nil {
		t.Fatal("cached data bypassed read refusal")
	}
	store.read = read
	files[path] = "invalid JSON"
	if _, err = store.projectChats(ctx, "owner", "work", "project"); err == nil {
		t.Fatal("cached data bypassed malformed registry")
	}
	delete(files, path)
	chats, err = store.projectChats(ctx, "owner", "work", "project")
	if err != nil || len(chats) != 0 {
		t.Fatal("deleted chat served", err)
	}
	files[path] = makeRaw("next-request")
	next, done := startDirectoryRegistryReads(t.Context())
	defer done()
	chats, err = store.projectChats(next, "owner", "work", "project")
	if err != nil || chats[0].SessionID != "next-request" {
		t.Fatal("new request reused old registry", err)
	}
}

func TestDirectoryRegistryReadOnlySingleEntryLookupsAndResolveFastPath(t *testing.T) {
	var filesMu sync.RWMutex
	baseStore, files := memoryProductConversationStore()
	writes := 0
	store := baseStore
	store.read = func(_ context.Context, path string) (string, bool, error) {
		filesMu.RLock()
		defer filesMu.RUnlock()
		value, ok := files[path]
		return value, ok, nil
	}
	store.write = func(_ context.Context, path, value string) error {
		filesMu.Lock()
		defer filesMu.Unlock()
		writes++
		files[path] = value
		return nil
	}

	userID := "readonly-lookup-owner"
	path := productConversationRegistryPath(userID)
	rawBytes, err := json.Marshal(productConversationRegistryDocument{
		Version: productConversationRegistryVersion,
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, "proj:chat:one"): {
				ConversationID:     "conv-1",
				ConversationKey:    "proj:chat:one",
				ProfileID:          crewProfileID,
				ProfileVersion:     1,
				SessionID:          "sess-1",
				WorkspacePath:      "Crew/proj",
				ResourceID:         "proj",
				Title:              "Proj",
				SelectedSkills:     []string{"skill-a"},
				CurrentWorkflowRun: &productConversationWorkflowRun{WorkflowID: "wf-1", Folder: "run-1"},
			},
			productConversationRegistryEntryKey(crewProfileID, "proj:chat:two"): {
				ConversationID:  "conv-2",
				ConversationKey: "proj:chat:two",
				ProfileID:       crewProfileID,
				ProfileVersion:  1,
				SessionID:       "sess-2",
				WorkspacePath:   "Crew/proj",
				ResourceID:      "proj",
				Title:           "Proj Two",
			},
		},
		Agents: map[string]ProductAgentIdentity{
			productConversationRegistryEntryKey(crewProfileID, "proj:chat:one"): {Name: "Alpha", Examples: []string{"ex-1"}, ForkNote: "fork-note-once"},
			productConversationRegistryEntryKey(crewProfileID, "proj:chat:two"): {Name: "Beta"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	files[path] = string(rawBytes)

	ctx := t.Context()
	// Warm the shared decode once.
	if _, ok, err := store.lookupEntry(ctx, userID, crewProfileID, "proj:chat:one"); err != nil || !ok {
		t.Fatalf("warm lookupEntry failed: ok=%v err=%v", ok, err)
	}

	clonesBefore := registryReadBatch.fullClones.Load()
	decodesBefore := registryReadBatch.decodes.Load()
	fastBefore := registryReadBatch.resolveFastHits.Load()

	// Single-entry lookups must not clone the whole registry or re-decode unchanged bytes,
	// and mutating returned slices/pointers must not mutate the shared snapshot.
	rec, ok, err := store.lookupEntry(ctx, userID, crewProfileID, "proj:chat:one")
	if err != nil || !ok || rec.SessionID != "sess-1" {
		t.Fatalf("lookupEntry: %+v ok=%v err=%v", rec, ok, err)
	}
	rec.SelectedSkills[0] = "mutated"
	rec.CurrentWorkflowRun.Folder = "mutated"

	rec2, ident, ok, err := store.lookupEntryWithIdentity(ctx, userID, crewProfileID, "proj:chat:one")
	if err != nil || !ok || rec2.SelectedSkills[0] != "skill-a" || rec2.CurrentWorkflowRun.Folder != "run-1" || ident.Name != "Alpha" || ident.Examples[0] != "ex-1" {
		t.Fatalf("lookupEntryWithIdentity leaked mutation: rec=%+v ident=%+v ok=%v err=%v", rec2, ident, ok, err)
	}
	ident.Examples[0] = "mutated-ex"

	rec3, ok, err := store.lookupSessionRecord(ctx, userID, crewProfileID, "sess-2")
	if err != nil || !ok || rec3.ConversationKey != "proj:chat:two" {
		t.Fatalf("lookupSessionRecord: %+v ok=%v err=%v", rec3, ok, err)
	}

	// Read-only workflowStepRun must not clone the registry.
	runFolder, err := store.workflowStepRun(ctx, userID, "sess-1", "Crew/proj", "wf-1", nil)
	if err != nil || runFolder != "run-1" {
		t.Fatalf("workflowStepRun(nil): folder=%q err=%v", runFolder, err)
	}

	// takeForkNote with no fork note must stay read-only (0 clones, 0 writes).
	if note := store.takeForkNote(ctx, userID, crewProfileID, "proj:chat:two"); note != "" {
		t.Fatalf("expected empty fork note, got %q", note)
	}

	// resolveOrCreate for an unchanged entry must take the read-only fast path (0 clones, 0 decodes, 0 writes).
	profile := singletonConversationProfile()
	profile.ID = crewProfileID
	profile.Version = 1
	binding := productConversationBinding{
		ConversationKey:       "proj:chat:one",
		WorkspacePath:         "Crew/proj",
		ResourceID:            "proj",
		Title:                 "Proj",
		ProjectSelectedSkills: []string{"transient-skill"},
	}
	resolved, err := store.resolveOrCreate(ctx, userID, profile, binding, "")
	if err != nil || resolved.SessionID != "sess-1" || len(resolved.ProjectSelectedSkills) != 1 || resolved.ProjectSelectedSkills[0] != "transient-skill" {
		t.Fatalf("resolveOrCreate fast path: %+v err=%v", resolved, err)
	}

	if got := registryReadBatch.fullClones.Load() - clonesBefore; got != 0 {
		t.Fatalf("expected 0 full clones on read-only lookups and unchanged resolveOrCreate, got %d", got)
	}
	if got := registryReadBatch.decodes.Load() - decodesBefore; got != 0 {
		t.Fatalf("expected 0 extra decodes on unchanged registry, got %d", got)
	}
	if got := registryReadBatch.resolveFastHits.Load() - fastBefore; got != 1 {
		t.Fatalf("expected 1 resolveFastHit, got %d", got)
	}
	if writes != 0 {
		t.Fatalf("expected 0 writes on read-only paths, got %d", writes)
	}

	// takeForkNote with a real note upgrades to write, clears it once, and subsequent calls stay read-only.
	if note := store.takeForkNote(ctx, userID, crewProfileID, "proj:chat:one"); note != "fork-note-once" {
		t.Fatalf("expected fork-note-once, got %q", note)
	}
	clonesAfterClear := registryReadBatch.fullClones.Load()
	if note := store.takeForkNote(ctx, userID, crewProfileID, "proj:chat:one"); note != "" {
		t.Fatalf("expected cleared fork note, got %q", note)
	}
	if got := registryReadBatch.fullClones.Load() - clonesAfterClear; got != 0 {
		t.Fatalf("expected 0 clones after fork note cleared, got %d", got)
	}

	// resolveOrCreate with a changed title must upgrade to write and be visible immediately.
	binding.Title = "Proj Updated"
	updated, err := store.resolveOrCreate(ctx, userID, profile, binding, "")
	if err != nil || updated.Title != "Proj Updated" {
		t.Fatalf("resolveOrCreate update: %+v err=%v", updated, err)
	}
	reloaded, ok, err := store.lookupEntry(ctx, userID, crewProfileID, "proj:chat:one")
	if err != nil || !ok || reloaded.Title != "Proj Updated" {
		t.Fatalf("updated title not immediately visible: %+v ok=%v err=%v", reloaded, ok, err)
	}

	// Concurrent readers + unchanged resolveOrCreate must stay race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if _, ok, err := store.lookupEntry(ctx, userID, crewProfileID, "proj:chat:one"); err != nil || !ok {
					t.Errorf("concurrent lookupEntry failed: ok=%v err=%v", ok, err)
					return
				}
				if _, err := store.resolveOrCreate(ctx, userID, profile, binding, ""); err != nil {
					t.Errorf("concurrent resolveOrCreate failed: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func BenchmarkDirectoryRegistryProjectReads(b *testing.B) {
	store, files := memoryProductConversationStore()
	doc := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{}}
	for project := 0; project < 20; project++ {
		for chat := 0; chat < 20; chat++ {
			key := fmt.Sprintf("project-%d:chat:chat-%d", project, chat)
			doc.Entries["work/"+key] = ProductConversationRecord{ProfileID: "work", ConversationKey: key, SessionID: key, WorkspacePath: fmt.Sprintf("Crew/project-%d", project)}
		}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		b.Fatal(err)
	}
	files[productConversationRegistryPath("owner")] = string(raw)
	for _, scoped := range []bool{false, true} {
		b.Run(fmt.Sprintf("scoped=%t", scoped), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ctx := context.Background()
				if scoped {
					ctx = context.WithValue(ctx, directoryRegistryReadsKey{}, &directoryRegistryReads{documents: map[string]directoryRegistryRead{}})
				}
				for project := 0; project < 20; project++ {
					if _, err := store.projectChats(ctx, "owner", "work", fmt.Sprintf("project-%d", project)); err != nil {
						b.Fatal(err)
					}
				}
			}
			b.Logf("VERIFY-METRIC: registry_20projects scoped=%t ns_per_list=%d", scoped, b.Elapsed().Nanoseconds()/int64(b.N))
		})
	}
}
