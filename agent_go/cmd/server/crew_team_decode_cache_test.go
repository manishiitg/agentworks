package server

import (
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"testing"
)

func decodeCacheRecord(agents int) crewTeam {
	t := crewTeam{RegistryVersion: 1, ProjectID: "team", OwnerID: "owner", On: true,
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
