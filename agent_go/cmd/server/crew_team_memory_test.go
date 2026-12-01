package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

// Protects #5116: team/MEMORY.md is always shared with a Team (even when non-team
// folders are selected) and read from the committed store on the server, while root
// MEMORY.md and memory/ stay strictly personal.
func TestCrewTeamMemorySharingAndCommittedRead(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	for _, folder := range []crewTeamFolder{{Folders: []string{"team"}}, {Folders: []string{"docs"}}} {
		if !folder.holds(crewTeamMemoryFile) || !crewTeamAllowed(crewTeamMemoryFile) {
			t.Fatalf("expected %s to be held and allowed for %+v", crewTeamMemoryFile, folder)
		}
		for _, personal := range []string{"MEMORY.md", "memory", "memory/notes.md"} {
			if folder.holds(personal) {
				t.Fatalf("personal path %s must never be shared for %+v", personal, folder)
			}
		}
	}

	if err := writeCrewTeam(crewTeam{
		ProjectID: "mem-test",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member"}},
		Folder:    crewTeamFolder{ID: "f1", Folders: []string{"docs"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, found := committedTeamMemory("mem-test"); found {
		t.Fatal("expected committedTeamMemory false before any commit")
	}

	store, err := crewTeamChunkStore("mem-test")
	if err != nil {
		t.Fatal(err)
	}
	content := "# Team Memory\n\n## 2026-12-01 — API cursor\n- **Summary:** Use opaque cursor pagination.\n"
	meta, err := chunkReader(strings.NewReader(content), int64(len(content)), false, func(id string, chunk []byte) error { return putChunk(store, id, chunk) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commitCrewTeamChanges(t.Context(), "mem-test", "member", "save-mem-1", crewTransferDigest("save-mem-1"), []crewTeamChange{
		{Path: crewTeamMemoryFile, After: &meta},
	}); err != nil {
		t.Fatalf("commit team/MEMORY.md failed: %v", err)
	}

	got, found := committedTeamMemory("mem-test")
	if !found || got != content {
		t.Fatalf("committedTeamMemory mismatch: found=%v got=%q", found, got)
	}
}

// Protects #5116 distill brief admission (Only-me excluded, Agent-only chat text
// redacted, current team/MEMORY.md + truncation status included) and auto-distill
// config persistence + non-member refusal.
func TestTeamMemoryDistillAdmissionAndConfig(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-maya","username":"maya","role":"creator","products":["work"]},
		{"id":"u-devon","username":"devon","role":"creator","products":["work"]},
		{"id":"u-outsider","username":"outsider","role":"creator","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "proj-mem", OwnerID: "owner", ProjectID: "proj-mem"}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	team := crewTeam{
		On:        true,
		ProjectID: "proj-mem",
		Name:      "Core Team",
		OwnerID:   "owner",
		Folder:    crewTeamFolder{ID: "f1", Folders: []string{"team"}},
		People:    []crewTeamPerson{{UserID: "u-maya"}, {UserID: "u-devon"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"own-main":     {ID: "own-main", OwnerID: "owner", ChatKey: "proj-mem:side:main", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"maya-api":     {ID: "maya-api", OwnerID: "u-maya", ChatKey: "proj-mem:side:api", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"maya-private": {ID: "maya-private", OwnerID: "u-maya", ChatKey: "proj-mem:side:priv", InTeam: false, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
			"devon-meta":   {ID: "devon-meta", OwnerID: "u-devon", ChatKey: "proj-mem:side:meta", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
		},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	store, err := crewTeamChunkStore("proj-mem")
	if err != nil {
		t.Fatal(err)
	}
	existingMem := "# Team Memory\n\n## 2026-11-30 — Staging reset\n- **Summary:** Resets Sunday 03:00 UTC.\n"
	meta, err := chunkReader(strings.NewReader(existingMem), int64(len(existingMem)), false, func(id string, chunk []byte) error { return putChunk(store, id, chunk) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commitCrewTeamChanges(t.Context(), "proj-mem", "u-maya", "seed-mem", crewTransferDigest("seed-mem"), []crewTeamChange{
		{Path: crewTeamMemoryFile, After: &meta},
	}); err != nil {
		t.Fatal(err)
	}

	people := []crewTeamAgentsPerson{
		{
			UserID: "owner", Name: "You", Owner: true, MacOn: true,
			Agents: []crewTeamAgent{
				{ID: "own-main", Name: "My Agent", ChatKey: "proj-mem:side:main", Place: "mac", InTeam: true, Address: "agent:owner/main"},
			},
		},
		{
			UserID: "u-maya", Name: "Maya", MacOn: true,
			Agents: []crewTeamAgent{
				{
					ID: "maya-api", Name: "API Agent", ChatKey: "proj-mem:side:api", Place: "mac", InTeam: true, Address: "agent:maya/api",
					lastMessage: crewTeamMessagePreview{LastMessage: "Webhook skew is 5 minutes"},
					WorkContext: &crewTeamWorkContext{Repo: "example/core", Branch: "fix/webhook", PRNumber: 432, PRState: "merged", UpdatedAt: now},
				},
				{
					ID: "maya-private", Name: "Private Draft", ChatKey: "proj-mem:side:priv", Place: "mac", InTeam: false,
					lastMessage: crewTeamMessagePreview{LastMessage: "SECRET_PRIVATE_CHAT"},
					WorkContext: &crewTeamWorkContext{Repo: "example/core", Branch: "feat/secret", UpdatedAt: now},
				},
			},
		},
		{
			UserID: "u-devon", Name: "Devon", MacOn: false,
			Agents: []crewTeamAgent{
				{
					ID: "devon-meta", Name: "Billing Agent", ChatKey: "proj-mem:side:meta", Place: "mac", InTeam: true, Address: "agent:devon/meta",
					lastMessage: crewTeamMessagePreview{LastMessage: "AGENT_ONLY_HIDDEN_TEXT"},
					WorkContext: &crewTeamWorkContext{Repo: "example/billing", Branch: "fix/cursor", PRNumber: 418, PRState: "open", UpdatedAt: now},
				},
			},
		},
	}

	brief := crewTeamMemoryDistillOf(context.Background(), team, people, "owner", "day")
	if !brief.Memory.Exists || brief.Memory.Content != existingMem || brief.Memory.Truncated {
		t.Fatalf("unexpected memory view: %+v", brief.Memory)
	}
	if brief.Sources.PRs != 2 || brief.Sources.ReadableChats != 2 || brief.Sources.MetaOnlyPeople != 1 {
		t.Fatalf("unexpected source counts: %+v", brief.Sources)
	}
	if strings.Contains(brief.Prompt, "SECRET_PRIVATE_CHAT") || strings.Contains(brief.Prompt, "Private Draft") || strings.Contains(brief.Prompt, "AGENT_ONLY_HIDDEN_TEXT") {
		t.Fatalf("private or agent-only text leaked into distill prompt: %s", brief.Prompt)
	}
	if !strings.Contains(brief.Prompt, "Staging reset") || !strings.Contains(brief.Prompt, "PR #432") {
		t.Fatalf("expected existing memory and PR #432 in distill prompt: %s", brief.Prompt)
	}

	// HTTP config PUT/GET by member and refusal for outsider.
	api := &StreamingAPI{}
	putReq := httptest.NewRequest(http.MethodPut, "/api/crew-teams/proj-mem/memory/config", bytes.NewBufferString(`{"enabled":true,"cadence":"weekdays","time":"20:30","timezone":"Asia/Kolkata","schedule_job_id":"job-123"}`))
	putReq = mux.SetURLVars(putReq.WithContext(context.WithValue(putReq.Context(), UserContextKey, &UserClaims{UserID: "u-maya", Username: "maya"})), map[string]string{"project": "proj-mem"})
	putW := httptest.NewRecorder()
	api.handleCrewTeamMemoryConfig(putW, putReq)
	if putW.Code != http.StatusOK {
		t.Fatalf("expected 200 on config PUT, got %d: %s", putW.Code, putW.Body.String())
	}
	var saved crewTeamMemoryConfigView
	if err := json.Unmarshal(putW.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Enabled || saved.Cadence != "weekdays" || saved.CronExpression != "30 20 * * 1-5" || saved.Period != "day" || !saved.RunnerYou || saved.ScheduleJobID != "job-123" {
		t.Fatalf("unexpected saved config: %+v", saved)
	}

	// Owner reads config and sees Maya as runner (RunnerYou=false).
	getReq := httptest.NewRequest(http.MethodGet, "/api/crew-teams/proj-mem/memory/config", nil)
	getReq = mux.SetURLVars(getReq.WithContext(context.WithValue(getReq.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})), map[string]string{"project": "proj-mem"})
	getW := httptest.NewRecorder()
	api.handleCrewTeamMemoryConfig(getW, getReq)
	if getW.Code != http.StatusOK {
		t.Fatalf("expected 200 on config GET, got %d", getW.Code)
	}
	var ownerView crewTeamMemoryConfigView
	if err := json.Unmarshal(getW.Body.Bytes(), &ownerView); err != nil {
		t.Fatal(err)
	}
	if ownerView.RunnerYou || ownerView.RunnerUserID != "u-maya" || !strings.Contains(ownerView.ScheduleMessage, `action="memory_distill"`) {
		t.Fatalf("unexpected owner config view: %+v", ownerView)
	}

	// Outsider is refused on both config and distill.
	outReq := httptest.NewRequest(http.MethodGet, "/api/crew-teams/proj-mem/memory/config", nil)
	outReq = mux.SetURLVars(outReq.WithContext(context.WithValue(outReq.Context(), UserContextKey, &UserClaims{UserID: "u-outsider", Username: "outsider"})), map[string]string{"project": "proj-mem"})
	outW := httptest.NewRecorder()
	api.handleCrewTeamMemoryConfig(outW, outReq)
	if outW.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for outsider, got %d", outW.Code)
	}
}
