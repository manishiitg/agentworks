package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewsync"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// #6920: targeted clashes/events ledger queries must match full-state behavior
// (including 0 open clashes, open clashes with_text=1, removed losing side,
// on_purpose filtering, and reverse-chronological events) while avoiding full
// versions/chunks decoding.
func TestCrewTeamHistoryTargetedClashesAndEventsParityAndAllocs(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	project := "history-perf"
	crewTeamTestDocs(t, project, project)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]},{"id":"member","username":"member","can_create":true,"products":["work"]},{"id":"outsider","username":"outsider","can_create":true,"products":["work"]}]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project, Users: []string{"member"}}); err != nil {
		t.Fatal(err)
	}
	folder := crewTeamFolder{ID: "f1", Folders: []string{"team"}}
	if err := writeCrewTeam(crewTeam{
		ProjectID: project,
		OwnerID:   "owner",
		On:        true,
		Folder:    folder,
		People:    []crewTeamPerson{{UserID: "member"}},
	}); err != nil {
		t.Fatal(err)
	}

	store, err := crewTeamChunkStore(project)
	if err != nil {
		t.Fatal(err)
	}
	writeChunked := func(body string) (*crewsync.File, []transferChunk) {
		cf, err := chunkReader(strings.NewReader(body), int64(len(body)), false, func(id string, data []byte) error {
			return putChunk(store, id, data)
		})
		if err != nil {
			t.Fatal(err)
		}
		return &crewsync.File{Hash: cf.Hash, Size: cf.Size}, cf.Chunks
	}

	v1File, v1Chunks := writeChunked("hello old version\n")
	v2File, v2Chunks := writeChunked("hello new version\n")
	dummyFile, dummyChunks := writeChunked("filler content for realistic ledger\n")

	// Seed a realistically populated ledger (250 versions, 500 events with chunks, 0 open clashes first).
	state := crewTeamFileState{
		Revision:  502,
		Versions:  map[string]crewTeamVersion{},
		Events:    make([]crewTeamEvent, 0, 504),
		Clashes:   []crewTeamClash{{Source: "copy", Path: "team/old.md", WinningRevision: 10, LosingRevision: 9, WinningAuthor: "owner", LosingAuthor: "member", Resolved: true}},
		OnPurpose: map[string]string{"team/.npmrc": "owner"},
	}
	for i := 0; i < 250; i++ {
		p := fmt.Sprintf("team/file-%03d.md", i)
		state.Versions[p] = crewTeamVersion{
			File:       dummyFile,
			Chunks:     dummyChunks,
			Revision:   uint64(i + 1),
			Author:     "owner",
			ModifiedAt: "2026-12-10T00:00:00Z",
		}
	}
	for i := 0; i < 500; i++ {
		p := fmt.Sprintf("team/file-%03d.md", i%250)
		state.Events = append(state.Events, crewTeamEvent{
			Source:   "copy",
			Path:     p,
			Kind:     "write",
			Revision: uint64(i + 1),
			Actor:    "owner",
			Author:   "owner",
			At:       "2026-12-10T00:00:00Z",
			File:     dummyFile,
			Chunks:   dummyChunks,
		})
	}
	state.Versions["team/conflict.md"] = crewTeamVersion{
		File:       v2File,
		Chunks:     v2Chunks,
		Revision:   502,
		Author:     "owner",
		ModifiedAt: "2026-12-10T01:00:00Z",
	}
	state.Events = append(state.Events,
		crewTeamEvent{Source: "copy", Path: "team/conflict.md", Kind: "write", Revision: 501, Actor: "member", Author: "member", At: "2026-12-10T00:59:00Z", File: v1File, Chunks: v1Chunks},
		crewTeamEvent{Source: "copy", Path: "team/conflict.md", Kind: "write", Revision: 502, Actor: "owner", Author: "owner", At: "2026-12-10T01:00:00Z", File: v2File, Chunks: v2Chunks},
	)

	dir, err := crewTeamDir(project)
	if err != nil {
		t.Fatal(err)
	}
	save := func(s crewTeamFileState) {
		unlock, err := wf.LockWorkspace(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if err := saveCrewTeamFileState(project, s); err != nil {
			t.Fatal(err)
		}
	}
	save(state)

	// Measure before (full load) vs after (targeted 0-clash query) allocations.
	measureAllocBytes := func(fn func()) uint64 {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		const iters = 10
		for i := 0; i < iters; i++ {
			fn()
		}
		runtime.ReadMemStats(&after)
		return (after.TotalAlloc - before.TotalAlloc) / iters
	}
	fullBytes := measureAllocBytes(func() {
		if _, err := readCrewTeamFileState(project); err != nil {
			t.Fatal(err)
		}
	})
	clashesZeroBytes := measureAllocBytes(func() {
		s, err := readCrewTeamLedgerOpenClashes(project, false)
		if err != nil || len(s.Clashes) != 0 || s.Revision != 502 {
			t.Fatalf("unexpected 0-clash result: %+v err=%v", s, err)
		}
	})
	eventsBytes := measureAllocBytes(func() {
		s, err := readCrewTeamLedgerEvents(project)
		if err != nil || len(s.Events) != 502 || s.Revision != 502 {
			t.Fatalf("unexpected events result: len=%d rev=%d err=%v", len(s.Events), s.Revision, err)
		}
	})
	t.Logf("[ALLOC_PROOF] ledger=250v/502e full_state=%dB clashes_zero=%dB (%.1fx less) events_targeted=%dB (%.1fx less)",
		fullBytes, clashesZeroBytes, float64(fullBytes)/float64(max(clashesZeroBytes, 1)),
		eventsBytes, float64(fullBytes)/float64(max(eventsBytes, 1)))
	if clashesZeroBytes >= fullBytes/4 {
		t.Fatalf("expected targeted 0-clash query to allocate <25%% of full load: full=%dB targeted=%dB", fullBytes, clashesZeroBytes)
	}
	if eventsBytes >= fullBytes {
		t.Fatalf("expected targeted events query to allocate less than full load: full=%dB events=%dB", fullBytes, eventsBytes)
	}

	// Add an open clash and verify with_text=1 parity with full-state view.
	state.Clashes = append(state.Clashes, crewTeamClash{
		Source:          "copy",
		Path:            "team/conflict.md",
		WinningRevision: 502,
		LosingRevision:  501,
		WinningAuthor:   "owner",
		LosingAuthor:    "member",
		Resolved:        false,
		Hunks:           1,
	})
	save(state)

	fullState, err := readCrewTeamFileState(project)
	if err != nil {
		t.Fatal(err)
	}
	targetedState, err := readCrewTeamLedgerOpenClashes(project, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(targetedState.Clashes) != 1 || len(targetedState.Versions) != 1 {
		t.Fatalf("expected 1 open clash and 1 loaded version, got clashes=%d versions=%d", len(targetedState.Clashes), len(targetedState.Versions))
	}
	wantView := crewTeamClashViewOf(store, fullState, fullState.Clashes[1], true)
	gotView := crewTeamClashViewOf(store, targetedState, targetedState.Clashes[0], true)
	if gotView.When != wantView.When || gotView.Current == nil || gotView.Other == nil ||
		gotView.Current.Text != wantView.Current.Text || gotView.Other.Text != wantView.Other.Text {
		t.Fatalf("with_text clash view mismatch:\ngot:  %+v (cur=%+v other=%+v)\nwant: %+v (cur=%+v other=%+v)",
			gotView, gotView.Current, gotView.Other, wantView, wantView.Current, wantView.Other)
	}

	// Verify HTTP handler for GET /clashes?with_text=1, GET /events (newest first, no chunks), and outsider 403.
	api := &StreamingAPI{}
	callHistory := func(userID, op, query string) *httptest.ResponseRecorder {
		u := "/api/crew-teams/" + project + "/" + op
		if query != "" {
			u += "?" + query
		}
		r := httptest.NewRequest(http.MethodGet, u, nil)
		r = mux.SetURLVars(r, map[string]string{"project": project, "op": op})
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: userID, Username: userID}))
		rec := httptest.NewRecorder()
		api.handleCrewTeamHistory(rec, r)
		return rec
	}

	if rec := callHistory("outsider", "clashes", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider /clashes, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := callHistory("outsider", "events", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider /events, got %d %s", rec.Code, rec.Body.String())
	}

	clashesRec := callHistory("member", "clashes", "with_text=1")
	if clashesRec.Code != http.StatusOK {
		t.Fatalf("GET /clashes?with_text=1 failed: %d %s", clashesRec.Code, clashesRec.Body.String())
	}
	var clashesResp struct {
		Clashes  []crewTeamClashView `json:"clashes"`
		Revision uint64              `json:"revision"`
	}
	if err := json.Unmarshal(clashesRec.Body.Bytes(), &clashesResp); err != nil {
		t.Fatal(err)
	}
	if clashesResp.Revision != 502 || len(clashesResp.Clashes) != 1 || clashesResp.Clashes[0].Path != "team/conflict.md" ||
		clashesResp.Clashes[0].Current == nil || clashesResp.Clashes[0].Other == nil ||
		clashesResp.Clashes[0].Current.Text != "hello new version\n" || clashesResp.Clashes[0].Other.Text != "hello old version\n" {
		t.Fatalf("unexpected /clashes?with_text=1 payload: %+v", clashesResp)
	}

	eventsRec := callHistory("member", "events", "")
	if eventsRec.Code != http.StatusOK {
		t.Fatalf("GET /events failed: %d %s", eventsRec.Code, eventsRec.Body.String())
	}
	var eventsResp struct {
		Events   []crewTeamEvent `json:"events"`
		Revision uint64          `json:"revision"`
	}
	if err := json.Unmarshal(eventsRec.Body.Bytes(), &eventsResp); err != nil {
		t.Fatal(err)
	}
	if eventsResp.Revision != 502 || len(eventsResp.Events) != 502 || eventsResp.Events[0].Revision != 502 || eventsResp.Events[0].Path != "team/conflict.md" || len(eventsResp.Events[0].Chunks) != 0 {
		t.Fatalf("unexpected /events payload (newest-first, no chunks): rev=%d len=%d first=%+v", eventsResp.Revision, len(eventsResp.Events), eventsResp.Events[0])
	}
}
