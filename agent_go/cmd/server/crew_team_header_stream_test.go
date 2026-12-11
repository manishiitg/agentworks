package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// #7141: Streaming prefix header reader + header-first field order in team.json.
// Verifies:
//  1. Parity with full decode across new-order, old-order (with & without projects),
//     all-header-fields-after-agents, and projects-after-agents layouts.
//  2. Early stop ONLY when every returned header field is seen before body maps
//     (bytesRead <= 4 KB on a ~60 KB new-order team.json; full read on old-order).
//  3. Fail-closed on malformed headers (corrupt, truncated, bad types, wrong identity,
//     non-object, corrupt body before header in old-order).
//  4. No one-shot rewrite on read; [CREW_TEAM_LIST] logs early_stops, old_order,
//     and header_bytes accurately before and after a normal write flips a file's order.
func TestCrewTeamHeaderStreamParityAndEarlyStop(t *testing.T) {
	_ = newTriggerLinkEnv(t)

	// Build a realistic ~60 KB Agents map mirroring a large active Team.
	largeAgents := map[string]crewTeamRegisteredAgent{}
	for i := 0; i < 85; i++ {
		id := fmt.Sprintf("%s00000000-0000-4000-8000-%012d", crewTeamAgentIDPrefix, i+1)
		largeAgents[id] = crewTeamRegisteredAgent{
			ID:      id,
			OwnerID: "owner-1",
			Tab:     fmt.Sprintf("tab-%03d", i),
			ChatKey: fmt.Sprintf("chat-key-long-identifier-%03d-%s", i, strings.Repeat("x", 48)),
			Name:    fmt.Sprintf("Agent Name %03d", i),
			Place:   "mac",
			InTeam:  i%2 == 0,
			Rule: crewTeamAgentRule{
				ChatShare:     crewChatShareSummaries,
				WhenOthersAsk: "Summarize recent changes and cite exact files and commit SHAs.",
			},
		}
	}
	agentsJSON, err := json.MarshalIndent(largeAgents, "  ", "  ")
	if err != nil {
		t.Fatal(err)
	}
	pairsJSON := []byte(`{"pair-1":{"id":"pair-1","owner_id":"owner-1"}}`)
	people := []crewTeamPerson{
		{UserID: "member-a"},
		{UserID: "member-b", Invited: true},
	}
	projects := []crewTeamProject{
		{ProjectID: "proj-online-1", Name: "Online One"},
		{ProjectID: "proj-online-2", Name: "Online Two"},
	}
	folder := crewTeamFolder{
		ID:      "folder-123",
		Folders: []string{"team", "docs"},
	}
	peopleJSON, _ := json.Marshal(people)
	projectsJSON, _ := json.Marshal(projects)
	folderJSON, _ := json.Marshal(folder)

	assertHeaderParity := func(t *testing.T, project string, wantEarlyStop bool) (int64, int64) {
		t.Helper()
		dir, err := crewTeamDir(project)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(dir, "team.json"))
		if err != nil {
			t.Fatal(err)
		}
		hdr, _, earlyStop, bytesRead, err := readCrewTeamHeaderStats(project)
		if err != nil {
			t.Fatalf("readCrewTeamHeaderStats(%s): %v", project, err)
		}
		if earlyStop != wantEarlyStop {
			t.Fatalf("%s: earlyStop=%t, want %t (bytesRead=%d fileSize=%d)", project, earlyStop, wantEarlyStop, bytesRead, info.Size())
		}
		full, err := readCrewTeamRecord(project)
		if err != nil {
			t.Fatalf("readCrewTeamRecord(%s): %v", project, err)
		}
		if hdr.RegistryVersion != full.RegistryVersion ||
			hdr.ProjectID != full.ProjectID ||
			hdr.Name != full.Name ||
			hdr.OwnerID != full.OwnerID ||
			hdr.On != full.On ||
			!reflect.DeepEqual(hdr.Folder, full.Folder) ||
			!reflect.DeepEqual(hdr.People, full.People) ||
			!reflect.DeepEqual(hdr.Projects, full.Projects) {
			t.Fatalf("%s: header mismatch vs full decode:\nhdr:  %+v\nfull: %+v", project, hdr, full)
		}
		return bytesRead, info.Size()
	}

	writeRaw := func(project string, raw []byte) string {
		t.Helper()
		dir, err := crewTeamDir(project)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "team.json")
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		evictCrewTeamParsed(p)
		return p
	}

	// 1. New-order file written by writeCrewTeamFileAtomic (with Projects populated).
	newDir, err := crewTeamDir("team-new-order")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(newDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(newDir, crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-new-order",
		Name:            "New Order Team",
		OwnerID:         "owner-1",
		On:              true,
		People:          people,
		Projects:        projects,
		Folder:          folder,
		Revision:        7,
		Agents:          largeAgents,
	}); err != nil {
		t.Fatal(err)
	}
	bytesRead, fileSize := assertHeaderParity(t, "team-new-order", true)
	if fileSize < 25000 {
		t.Fatalf("expected large fixture file >= 25 KB, got %d B", fileSize)
	}
	if bytesRead > 4096 {
		t.Fatalf("new-order streaming header read %d B of %d B file, want <= 4096 B", bytesRead, fileSize)
	}

	// 2. New-order file with nil Projects passed to writeCrewTeamFileAtomic -> emits "projects": [] and still stops early.
	emptyProjDir, err := crewTeamDir("team-new-empty-projects")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptyProjDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(emptyProjDir, crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team-new-empty-projects",
		Name:            "Empty Projects Team",
		OwnerID:         "owner-1",
		On:              true,
		People:          people,
		Projects:        nil,
		Folder:          folder,
		Agents:          largeAgents,
	}); err != nil {
		t.Fatal(err)
	}
	bytesReadEmpty, _ := assertHeaderParity(t, "team-new-empty-projects", true)
	if bytesReadEmpty > 4096 {
		t.Fatalf("new-order empty-projects streaming header read %d B, want <= 4096 B", bytesReadEmpty)
	}

	// 3a. Old-order file (exact legacy key order with agents before people/projects/folder).
	oldOrderWithProj := fmt.Sprintf(`{
  "registry_version": 1,
  "project_id": "team-old-with-proj",
  "name": "Old Order With Proj",
  "owner_id": "owner-1",
  "on": true,
  "agents": %s,
  "pairs": %s,
  "people": %s,
  "projects": %s,
  "folder": %s,
  "revision": 3,
  "can_manage": false,
  "folder_access": false
}`, agentsJSON, pairsJSON, peopleJSON, projectsJSON, folderJSON)
	writeRaw("team-old-with-proj", []byte(oldOrderWithProj))
	assertHeaderParity(t, "team-old-with-proj", false)

	// 3b. Old-order file with projects omitted (legacy omitempty).
	oldOrderNoProj := fmt.Sprintf(`{
  "registry_version": 1,
  "project_id": "team-old-no-proj",
  "name": "Old Order No Proj",
  "owner_id": "owner-1",
  "on": false,
  "agents": %s,
  "people": %s,
  "folder": %s,
  "revision": 2,
  "can_manage": false,
  "folder_access": false
}`, agentsJSON, peopleJSON, folderJSON)
	writeRaw("team-old-no-proj", []byte(oldOrderNoProj))
	assertHeaderParity(t, "team-old-no-proj", false)

	// 4a. All header fields after agents.
	allAfterAgents := fmt.Sprintf(`{
  "agents": %s,
  "registry_version": 1,
  "project_id": "team-all-after",
  "name": "All After Agents",
  "owner_id": "owner-1",
  "on": true,
  "people": %s,
  "projects": %s,
  "folder": %s
}`, agentsJSON, peopleJSON, projectsJSON, folderJSON)
	writeRaw("team-all-after", []byte(allAfterAgents))
	assertHeaderParity(t, "team-all-after", false)

	// 4b. 7 header fields before agents, ONLY projects after agents — decoder MUST NOT stop early before seeing projects.
	projectsAfterAgents := fmt.Sprintf(`{
  "registry_version": 1,
  "project_id": "team-proj-after",
  "name": "Projects After Agents",
  "owner_id": "owner-1",
  "on": true,
  "people": %s,
  "folder": %s,
  "agents": %s,
  "projects": %s
}`, peopleJSON, folderJSON, agentsJSON, projectsJSON)
	writeRaw("team-proj-after", []byte(projectsAfterAgents))
	assertHeaderParity(t, "team-proj-after", false)

	// 5. Malformed headers MUST fail closed.
	malformedCases := []struct {
		name string
		raw  string
	}{
		{"corrupt_syntax", `{corrupt`},
		{"empty_file", ``},
		{"non_object", `[]`},
		{"null_literal", `null`},
		{"trailing_garbage", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o","on":true,"people":[],"projects":[],"folder":{}} trailing`},
		{"truncated_mid_header", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o"`},
		{"wrong_type_on", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o","on":"yes","people":[],"projects":[],"folder":{}}`},
		{"wrong_type_people", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o","on":true,"people":"bad","projects":[],"folder":{}}`},
		{"wrong_registry_version", `{"registry_version":2,"project_id":"team-bad","name":"T","owner_id":"o","on":true,"people":[],"projects":[],"folder":{}}`},
		{"mismatched_project_id", `{"registry_version":1,"project_id":"other-id","name":"T","owner_id":"o","on":true,"people":[],"projects":[],"folder":{}}`},
		{"empty_owner_id", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"","on":true,"people":[],"projects":[],"folder":{}}`},
		{"old_order_corrupt_agents_before_header", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o","on":true,"agents":{bad},"people":[],"projects":[],"folder":{}}`},
		{"truncated_mid_old_order_agents", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o","on":true,"agents":{"a":{"id":"1"`},
		{"truncated_mid_old_order_array", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o","on":true,"unknown":[1,{"x":2`},
		{"mismatched_delim_in_skipped_body", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o","on":true,"agents":{]},"people":[],"projects":[],"folder":{}}`},
		{"truncated_after_body_before_close", `{"registry_version":1,"project_id":"team-bad","name":"T","owner_id":"o","on":true,"agents":{"a":{"id":"1"}},"people":[],"projects":[],"folder":{}`},
	}
	for _, tc := range malformedCases {
		writeRaw("team-bad", []byte(tc.raw))
		if _, _, _, _, err := readCrewTeamHeaderStats("team-bad"); err == nil {
			t.Fatalf("malformed case %s unexpectedly succeeded", tc.name)
		}
	}

	// 5b. Explicit old-order vs new-order identical-header check on the exact same Team.
	oldSameTeam := fmt.Sprintf(`{
  "registry_version": 1,
  "project_id": "team-new-order",
  "name": "New Order Team",
  "owner_id": "owner-1",
  "on": true,
  "agents": %s,
  "pairs": %s,
  "people": %s,
  "projects": %s,
  "folder": %s,
  "revision": 7
}`, agentsJSON, pairsJSON, peopleJSON, projectsJSON, folderJSON)
	newHdr, _, newEarly, _, err := readCrewTeamHeaderStats("team-new-order")
	if err != nil {
		t.Fatal(err)
	}
	oldHdr, oldEarly, err := decodeCrewTeamHeaderStream(strings.NewReader(oldSameTeam), "team-new-order")
	if err != nil {
		t.Fatalf("old-order decodeCrewTeamHeaderStream failed: %v", err)
	}
	if !newEarly || oldEarly {
		t.Fatalf("expected newEarly=true oldEarly=false, got newEarly=%t oldEarly=%t", newEarly, oldEarly)
	}
	if !reflect.DeepEqual(oldHdr, newHdr) {
		t.Fatalf("old-order vs new-order header mismatch:\nold: %+v\nnew: %+v", oldHdr, newHdr)
	}

	// 6. Allocation & bytes check: compare streaming prefix header read against both
	//    the previous full-file header read (os.ReadFile + json.Unmarshal(&crewTeamHeader{}))
	//    and an uncached full decode (os.ReadFile + json.Unmarshal(&crewTeam{})).
	newPath := filepath.Join(newDir, "team.json")
	measureBytesPerOp := func(iters int, fn func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := 0; i < iters; i++ {
			fn()
		}
		runtime.ReadMemStats(&after)
		return (after.TotalAlloc - before.TotalAlloc) / uint64(iters)
	}
	streamBytesPerOp := measureBytesPerOp(50, func() {
		if _, _, _, _, err := readCrewTeamHeaderStats("team-new-order"); err != nil {
			t.Fatal(err)
		}
	})
	oldHeaderBytesPerOp := measureBytesPerOp(50, func() {
		raw, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatal(err)
		}
		var h crewTeamHeader
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatal(err)
		}
	})
	streamAllocs := testing.AllocsPerRun(50, func() {
		if _, _, _, _, err := readCrewTeamHeaderStats("team-new-order"); err != nil {
			t.Fatal(err)
		}
	})
	uncachedFullAllocs := testing.AllocsPerRun(50, func() {
		raw, err := os.ReadFile(newPath)
		if err != nil {
			t.Fatal(err)
		}
		var full crewTeam
		if err := json.Unmarshal(raw, &full); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("team.json perf: stream_header=%d B/op %.0f allocs/op (disk=%d B) vs old_header=%d B/op (disk=%d B), uncached_full=%.0f allocs/op",
		streamBytesPerOp, streamAllocs, bytesRead, oldHeaderBytesPerOp, fileSize, uncachedFullAllocs)
	if streamBytesPerOp >= oldHeaderBytesPerOp/3 {
		t.Fatalf("expected streaming header bytes/op (%d) < 1/3 of old full-file header read (%d)", streamBytesPerOp, oldHeaderBytesPerOp)
	}
	if streamAllocs >= uncachedFullAllocs/3 {
		t.Fatalf("expected streaming header allocs (%.0f) < 1/3 of uncached full decode (%.0f)", streamAllocs, uncachedFullAllocs)
	}

	// 7. Old-order token-skipper vs prior json.RawMessage discard vs new-order early-stop
	//    on both the ~40 KB active-Team fixture and a ~2.2 KB typical-Team fixture (#7141).
	decodeWithRawMessage := func(r io.Reader, project string) (crewTeam, error) {
		dec := json.NewDecoder(r)
		if _, err := dec.Token(); err != nil {
			return crewTeam{}, err
		}
		var h crewTeamHeader
		for dec.More() {
			kTok, err := dec.Token()
			if err != nil {
				return crewTeam{}, err
			}
			switch kTok.(string) {
			case "registry_version":
				err = dec.Decode(&h.RegistryVersion)
			case "project_id":
				err = dec.Decode(&h.ProjectID)
			case "name":
				err = dec.Decode(&h.Name)
			case "owner_id":
				err = dec.Decode(&h.OwnerID)
			case "on":
				err = dec.Decode(&h.On)
			case "folder":
				err = dec.Decode(&h.Folder)
			case "people":
				err = dec.Decode(&h.People)
			case "projects":
				err = dec.Decode(&h.Projects)
			default:
				var discard json.RawMessage
				err = dec.Decode(&discard)
			}
			if err != nil {
				return crewTeam{}, err
			}
		}
		_, err := dec.Token()
		return crewTeam{RegistryVersion: h.RegistryVersion, ProjectID: h.ProjectID, Name: h.Name, OwnerID: h.OwnerID, On: h.On, Folder: h.Folder, People: h.People, Projects: h.Projects}, err
	}
	benchMode := func(iters int, fn func()) (uint64, float64, int64) {
		fn() // warm
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		for i := 0; i < iters; i++ {
			fn()
		}
		nsPerOp := time.Since(start).Nanoseconds() / int64(iters)
		runtime.ReadMemStats(&after)
		bytesPerOp := (after.TotalAlloc - before.TotalAlloc) / uint64(iters)
		allocsPerOp := testing.AllocsPerRun(iters, fn)
		return bytesPerOp, allocsPerOp, nsPerOp
	}

	oldPath := filepath.Join(filepath.Dir(newPath), "..", "team-old-with-proj", "team.json")
	oldBytesSkip, oldAllocsSkip, oldNsSkip := benchMode(50, func() {
		if _, _, _, _, err := readCrewTeamHeaderStats("team-old-with-proj"); err != nil {
			t.Fatal(err)
		}
	})
	oldBytesRaw, oldAllocsRaw, oldNsRaw := benchMode(50, func() {
		f, err := os.Open(oldPath)
		if err != nil {
			t.Fatal(err)
		}
		_, decErr := decodeWithRawMessage(bufio.NewReaderSize(f, 4096), "team-old-with-proj")
		_ = f.Close()
		if decErr != nil {
			t.Fatal(decErr)
		}
	})
	newBytesStream, newAllocsStream, newNsStream := benchMode(50, func() {
		if _, _, _, _, err := readCrewTeamHeaderStats("team-new-order"); err != nil {
			t.Fatal(err)
		}
	})
	oldBytesUnmarshal, oldAllocsUnmarshal, oldNsUnmarshal := benchMode(50, func() {
		raw, err := os.ReadFile(oldPath)
		if err != nil {
			t.Fatal(err)
		}
		var h crewTeamHeader
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("[#7141 LARGE %d B] new_order_stream: %d B/op %.0f allocs/op %d ns/op | old_order_hybrid: %d B/op %.0f allocs/op %d ns/op | old_order_raw_message: %d B/op %.0f allocs/op %d ns/op | old_order_readfile_unmarshal: %d B/op %.0f allocs/op %d ns/op",
		fileSize, newBytesStream, newAllocsStream, newNsStream, oldBytesSkip, oldAllocsSkip, oldNsSkip, oldBytesRaw, oldAllocsRaw, oldNsRaw, oldBytesUnmarshal, oldAllocsUnmarshal, oldNsUnmarshal)
	// Under -race, sync.Pool intentionally drops pooled scratch slices frequently,
	// so assert against json.RawMessage (which allocated ~203 KB/op vs ~25-38 KB/op
	// even under -race, and ~1-3 KB/op in non-race production) and fewer allocs.
	if oldBytesSkip >= oldBytesRaw/4 {
		t.Fatalf("expected old-order hybrid bytes/op (%d) < 1/4 of prior json.RawMessage (%d)", oldBytesSkip, oldBytesRaw)
	}
	if oldAllocsSkip >= oldAllocsRaw/2 {
		t.Fatalf("expected old-order hybrid allocs/op (%.0f) < 1/2 of prior json.RawMessage (%.0f)", oldAllocsSkip, oldAllocsRaw)
	}

	// Typical ~2.2 KB Team fixture (matches 97 files / 217 KB mean).
	smallAgents := map[string]crewTeamRegisteredAgent{}
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("%s00000000-0000-4000-8000-%012d", crewTeamAgentIDPrefix, i+1)
		smallAgents[id] = crewTeamRegisteredAgent{
			ID: id, OwnerID: "owner-1", Tab: fmt.Sprintf("tab-%d", i), ChatKey: fmt.Sprintf("chat-%d", i), Name: fmt.Sprintf("Agent %d", i), Place: "mac", InTeam: true,
		}
	}
	smallAgentsJSON, _ := json.MarshalIndent(smallAgents, "  ", "  ")
	smallNewDir, _ := crewTeamDir("team-small-new")
	_ = os.MkdirAll(smallNewDir, 0o700)
	_ = writeCrewTeamFileAtomic(smallNewDir, crewTeam{
		RegistryVersion: 1, ProjectID: "team-small-new", Name: "Small", OwnerID: "owner-1", On: true, People: people, Projects: projects, Folder: folder, Agents: smallAgents,
	})
	smallOldRaw := []byte(fmt.Sprintf(`{"registry_version":1,"project_id":"team-small-old","name":"Small","owner_id":"owner-1","on":true,"agents":%s,"people":%s,"projects":%s,"folder":%s}`, smallAgentsJSON, peopleJSON, projectsJSON, folderJSON))
	smallOldPath := writeRaw("team-small-old", smallOldRaw)
	sNewB, sNewA, sNewNs := benchMode(100, func() {
		if _, _, _, _, err := readCrewTeamHeaderStats("team-small-new"); err != nil {
			t.Fatal(err)
		}
	})
	sSkipB, sSkipA, sSkipNs := benchMode(100, func() {
		if _, _, _, _, err := readCrewTeamHeaderStats("team-small-old"); err != nil {
			t.Fatal(err)
		}
	})
	sRawB, sRawA, sRawNs := benchMode(100, func() {
		f, err := os.Open(smallOldPath)
		if err != nil {
			t.Fatal(err)
		}
		_, decErr := decodeWithRawMessage(bufio.NewReaderSize(f, 4096), "team-small-old")
		_ = f.Close()
		if decErr != nil {
			t.Fatal(decErr)
		}
	})
	sUnmB, sUnmA, sUnmNs := benchMode(100, func() {
		raw, err := os.ReadFile(smallOldPath)
		if err != nil {
			t.Fatal(err)
		}
		var h crewTeamHeader
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("[#7141 TYPICAL %d B] new_order_hybrid: %d B/op %.0f allocs/op %d ns/op | old_order_hybrid: %d B/op %.0f allocs/op %d ns/op | old_order_raw_message: %d B/op %.0f allocs/op %d ns/op | old_order_readfile_unmarshal: %d B/op %.0f allocs/op %d ns/op",
		len(smallOldRaw), sNewB, sNewA, sNewNs, sSkipB, sSkipA, sSkipNs, sRawB, sRawA, sRawNs, sUnmB, sUnmA, sUnmNs)
	if sSkipB >= sRawB/2 {
		t.Fatalf("expected typical old-order hybrid bytes/op (%d) < 1/2 of prior json.RawMessage (%d)", sSkipB, sRawB)
	}
}

// #7141: Verify no one-shot rewrite happens on reads, and [CREW_TEAM_LIST] logs
// exact early_stops, old_order, and header_bytes before and after a normal write.
func TestCrewTeamListLogsOldOrderCountWithoutRewritingFiles(t *testing.T) {
	logs := captureLogs(t)
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","can_create":true,"products":["work"]},
		{"id":"viewer","username":"viewer","can_create":true,"products":["work"]}
	]}`)

	prevAPI := runningServerAPI
	runningServerAPI = f.api
	t.Cleanup(func() { runningServerAPI = prevAPI })

	regOwner := func(project string) {
		t.Helper()
		if err := defaultProjectOwners().Register(projectOwnerRecord{
			Product:   "work",
			Folder:    project,
			OwnerID:   "owner",
			ProjectID: project,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Write 1 new-order team and 1 old-order team with a ~30 KB agents block.
	largeAgents := map[string]crewTeamRegisteredAgent{}
	for i := 0; i < 60; i++ {
		id := fmt.Sprintf("%s10000000-0000-4000-8000-%012d", crewTeamAgentIDPrefix, i+1)
		largeAgents[id] = crewTeamRegisteredAgent{
			ID: id, OwnerID: "owner", Tab: fmt.Sprintf("t-%d", i), ChatKey: fmt.Sprintf("ck-%d-%s", i, strings.Repeat("a", 40)),
			Name: fmt.Sprintf("A%d", i), Place: "mac", InTeam: true,
		}
	}
	agentsJSON, _ := json.MarshalIndent(largeAgents, "  ", "  ")

	regOwner("list-new")
	newDir, _ := crewTeamDir("list-new")
	_ = os.MkdirAll(newDir, 0o700)
	if err := writeCrewTeamFileAtomic(newDir, crewTeam{
		RegistryVersion: 1, ProjectID: "list-new", Name: "New", OwnerID: "owner", On: true,
		People: []crewTeamPerson{}, Folder: crewTeamFolder{ID: "f1"}, Agents: largeAgents,
	}); err != nil {
		t.Fatal(err)
	}

	regOwner("list-old")
	oldDir, _ := crewTeamDir("list-old")
	_ = os.MkdirAll(oldDir, 0o700)
	oldRaw := []byte(fmt.Sprintf(`{
  "registry_version": 1,
  "project_id": "list-old",
  "name": "Old",
  "owner_id": "owner",
  "on": true,
  "agents": %s,
  "people": [],
  "folder": {"id": "f2"},
  "revision": 1,
  "can_manage": false,
  "folder_access": false
}`, agentsJSON))
	oldPath := filepath.Join(oldDir, "team.json")
	if err := os.WriteFile(oldPath, oldRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	callList := func(user string) {
		logOnChangeLast.Delete("crew_team_list|" + user)
		claims := &UserClaims{UserID: user, Username: user}
		req := adminRequest(http.MethodGet, "/api/crew-teams", "", claims, nil)
		rec := httptest.NewRecorder()
		f.api.listCrewTeams(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("listCrewTeams status = %d: %s", rec.Code, rec.Body.String())
		}
	}

	callList("viewer")
	if !strings.Contains(logs.String(), "early_stops=1 old_order=1") {
		t.Fatalf("expected early_stops=1 old_order=1 in [CREW_TEAM_LIST], got:\n%s", logs.String())
	}

	// Verify old-order file on disk was NOT rewritten by reading it.
	afterRead, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterRead, oldRaw) {
		t.Fatal("read must NOT rewrite old-order team.json on disk")
	}

	// After a normal write to list-old, it flips to new-order and old_order drops to 0.
	savedOld, err := readCrewTeamRecord("list-old")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCrewTeamFileAtomic(oldDir, savedOld); err != nil {
		t.Fatal(err)
	}

	// Use a different actor key so logAtMostEvery emits immediately without waiting for throttle window.
	logOffset := len(logs.String())
	callList("owner")
	if !strings.Contains(logs.String()[logOffset:], "early_stops=2 old_order=0") {
		t.Fatalf("expected early_stops=2 old_order=0 after normal write, got:\n%s", logs.String()[logOffset:])
	}
}
