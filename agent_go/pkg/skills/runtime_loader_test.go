package skills

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// PLAT-746-1026: a large skill read from a parent Crew (the Team Crew) must
// point the agent at read_skill, not at a folder it cannot open.
func TestLazySkillBodyPointsParentSkillsAtReadSkill(t *testing.T) {
	body := strings.Repeat("line\n", 200)
	own := lazySkillBody("skills/ship/SKILL.md", "ship", body)
	if !strings.Contains(own, "`skills/ship/SKILL.md`") {
		t.Fatalf("own skill should keep its file pointer: %q", own[len(own)-200:])
	}
	parent := lazySkillBody("Crew/team-source/skills/ship/SKILL.md", "ship", body)
	if !strings.Contains(parent, "read_skill") || strings.Contains(parent, "Crew/team-source") {
		t.Fatalf("parent skill should point at read_skill, not the source path: %q", parent[len(parent)-300:])
	}
}

// #8734: attaching multiple non-builtin skills batches workspace discovery into
// one /list request and classifies missing installs as reason=not_installed.
func TestLoadAttachableInBatchesWorkspaceLookupAndReportsNotInstalled(t *testing.T) {
	var listCalls atomic.Int32
	var installed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/list"):
			listCalls.Add(1)
			docs := []any{}
			if installed.Load() {
				docs = append(docs, map[string]any{
					"folder_name": "missing-one",
					"file_path":   "skills/missing-one/SKILL.md",
					"document":    "---\nname: missing-one\ndescription: demo\n---\nBody",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"documents": docs})
		case strings.HasSuffix(r.URL.Path, "/files"):
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	var events []AttachLogEvent
	prev := SetAttachEventReporter(func(ev AttachLogEvent) { events = append(events, ev) })
	t.Cleanup(func() { SetAttachEventReporter(prev) })

	selected := []string{"missing-one", "missing-two", "missing-three"}
	if got := LoadAttachableIn(server.URL, "Crew/example", selected); len(got) != 0 {
		t.Fatalf("expected 0 attached skills, got %d", len(got))
	}
	if calls := listCalls.Load(); calls != 1 {
		t.Fatalf("expected 1 batched /list request for 3 skills, got %d", calls)
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 attach events, got %d: %+v", len(events), events)
	}
	for i, name := range selected {
		if events[i].Loaded || events[i].Reason != "not_installed" || events[i].Skill != name || events[i].WorkspacePath != "Crew/example" {
			t.Fatalf("event[%d] = %+v, want not_installed for %s", i, events[i], name)
		}
	}

	// Installing missing-one later attaches it and emits Loaded=true for recovery.
	events = nil
	installed.Store(true)
	got := LoadAttachableIn(server.URL, "Crew/example", selected)
	if len(got) != 1 || got[0].Name != "missing-one" {
		t.Fatalf("expected missing-one attached after install, got %+v", got)
	}
	if calls := listCalls.Load(); calls != 2 {
		t.Fatalf("expected 2 total /list requests across 2 turns, got %d", calls)
	}
	if len(events) != 3 || !events[0].Loaded || events[0].Skill != "missing-one" || events[1].Loaded || events[1].Reason != "not_installed" {
		t.Fatalf("unexpected recovery events: %+v", events)
	}
}
