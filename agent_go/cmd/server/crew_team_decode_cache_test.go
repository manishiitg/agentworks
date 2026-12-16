package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func decodeCacheRecord(agents int) crewTeam {
	t := crewTeam{RegistryVersion: 1, SharingModel: crewTeamSharingModel, ProjectID: "team", OwnerID: "owner", On: true,
		People:        []crewTeamPerson{{UserID: "ann"}},
		Projects:      []crewTeamProject{{ProjectID: "online"}},
		AgentDefaults: map[string]string{"project:online/ann": "whole_team"},
		ServerData:    &crewTeamServerData{Kind: "folder", Name: "data"},
		Folder:        crewTeamFolder{ID: "folder", Folders: []string{"team"}, Paths: []crewTeamSharedPath{{ID: "p1", Path: "team"}}},
		Agents:        map[string]crewTeamRegisteredAgent{},
	}
	for i := 0; i < agents; i++ {
		id := fmt.Sprintf("agent-%d", i)
		t.Agents[id] = crewTeamRegisteredAgent{ID: id, OwnerID: "ann", Name: id, Purpose: "Reviews changes", InTeam: true,
			Examples: []string{"check this"}, Terminal: &crewTeamTerminal{Provider: "cli"},
			Rule: crewTeamAgentRule{Audience: crewTeamAudienceChosen, People: []string{"ann"}}}
	}
	return t
}

// Access rule: a reused Team record must never carry another caller's edits,
// and a changed file (a removed person) must apply on the next read.
func TestCrewTeamDecodeCacheCopiesAndFollowsTheFile(t *testing.T) {
	raw, err := json.Marshal(decodeCacheRecord(3))
	if err != nil {
		t.Fatal(err)
	}
	var want crewTeam
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	first, err := decodeCrewTeamRecord(t.Name(), raw)
	if err != nil || !reflect.DeepEqual(first, want) {
		t.Fatalf("first read differs from a plain decode: %v", err)
	}
	first.People[0].UserID = "mallory"
	first.AgentDefaults["project:online/ann"] = "changed"
	first.ServerData.Name = "changed"
	first.Folder.Folders[0], first.Folder.Paths[0].Path = "changed", "changed"
	first.Projects[0].ProjectID = "changed"
	agent := first.Agents["agent-0"]
	agent.Rule.People[0], agent.Examples[0], agent.Terminal.Provider = "mallory", "changed", "changed"
	delete(first.Agents, "agent-1")
	second, err := decodeCrewTeamRecord(t.Name(), raw)
	if err != nil || !reflect.DeepEqual(second, want) {
		t.Fatalf("an earlier caller's edits reached a later read: %+v %v", second, err)
	}
	removed := decodeCacheRecord(3)
	removed.People = []crewTeamPerson{}
	changed, err := json.Marshal(removed)
	if err != nil {
		t.Fatal(err)
	}
	third, err := decodeCrewTeamRecord(t.Name(), changed)
	if err != nil || len(third.People) != 0 {
		t.Fatalf("a removed person is still on the Team: %+v %v", third.People, err)
	}
}

func BenchmarkCrewTeamRecordDecode(b *testing.B) {
	raw, err := json.Marshal(decodeCacheRecord(60))
	if err != nil {
		b.Fatal(err)
	}
	measure := func(name string, read func() error) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			for i := 0; i < b.N; i++ {
				if err := read(); err != nil {
					b.Fatal(err)
				}
			}
			runtime.ReadMemStats(&after)
			// The build host's verify shows only lines tagged like this on success.
			fmt.Printf("\nVERIFY-METRIC: team_record=%s n=%d ns_per_read=%d bytes_per_read=%d allocs_per_read=%d\n", name, b.N,
				b.Elapsed().Nanoseconds()/int64(b.N), (after.TotalAlloc-before.TotalAlloc)/uint64(b.N), (after.Mallocs-before.Mallocs)/uint64(b.N))
		})
	}
	measure("plain", func() error {
		var t crewTeam
		return json.Unmarshal(raw, &t)
	})
	measure("reused", func() error {
		_, err := decodeCrewTeamRecord("bench", raw)
		return err
	})
}

func TestCrewTeamSharingMoveSavedOnce(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	dir, err := crewTeamDir("team")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "team.json")
	raw := []byte(`{"registry_version":1,"project_id":"team","owner_id":"owner","revision":42,
 "agents":{"a":{"id":"a","owner_id":"owner","place":"mac","in_team":true,"shared":true,"chat_team":true},
 "b":{"id":"b","owner_id":"owner","place":"mac","in_team":true}},
 "pairs":{"a":{"agent_id":"a","owner_id":"owner","scope":"chosen","people":["peer"],"joined_by":["peer"],"started_at":"2026-01-01T00:00:00Z"}}}`)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(orig); crewTeamDecoded.Delete(path) })
	mu := crewTeamRecordMutex(dir)
	mu.Lock()
	_, err = readCrewTeamRecord("team")
	mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, raw) {
		t.Fatal("rewrote under a writer's lock")
	}
	var first os.FileInfo
	for i := range 6 {
		if i == 3 {
			crewTeamDecoded.Delete(path)
		} // cold read after restart
		got, err := readCrewTeamRecord("team")
		if err != nil || got.Revision != 42 || got.SharingModel != crewTeamSharingModel || !got.Agents["a"].Shared || !got.Agents["a"].canRead("peer") || got.Agents["a"].canRead("other") || !got.Agents["b"].private() {
			t.Fatalf("sharing changed, read %d: %v", i, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = info
		} else if !os.SameFile(first, info) {
			t.Fatal("repeat read rewrote file")
		}
	}
	data, err := os.ReadFile(path)
	var saved crewTeam
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.SharingModel != crewTeamSharingModel || !saved.Agents["a"].canRead("peer") {
		t.Fatal("conversion missing on disk")
	}
	if strings.Count(logs.String(), "event=sharing_model_moved ") != 1 || !strings.Contains(logs.String(), "saved=true") {
		t.Fatal("expected exactly one durable move")
	}
	// A late migration must not overwrite a concurrent edit, even at the same revision.
	saved.Agents = nil
	saveCrewSharingMove(dir, raw, saved)
	if current, _ := os.ReadFile(path); !bytes.Equal(data, current) {
		t.Fatal("overwrote newer file")
	}
	for _, extra := range []string{`"future_setting":true`, `"pairs":"broken"`} {
		unknown := []byte(`{"registry_version":1,"project_id":"team","owner_id":"owner",` + extra + `}`)
		if err := os.WriteFile(path, unknown, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readCrewTeamRecord("team"); err != nil {
			t.Fatal(err)
		}
		if current, _ := os.ReadFile(path); !bytes.Equal(unknown, current) {
			t.Fatal("rewrote unrecognized record")
		}
	}
}
