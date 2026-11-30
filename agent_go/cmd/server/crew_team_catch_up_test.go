package server

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Protects #5110 Team Catch me up admission, multi-person/entire-team scoping,
// Agent-only metadata-only redaction, Only-me exclusion, and quiet-person detection.
func TestTeamCatchUpScopeAndPrivacy(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"creator","products":["work"]},
		{"id":"u-maya","username":"maya","role":"creator","products":["work"]},
		{"id":"u-devon","username":"devon","role":"creator","products":["work"]},
		{"id":"u-alex","username":"alex","role":"creator","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "proj-catchup", OwnerID: "owner", ProjectID: "proj-catchup"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	team := crewTeam{
		On:        true,
		ProjectID: "proj-catchup",
		Name:      "Core Team",
		OwnerID:   "owner",
		People: []crewTeamPerson{
			{UserID: "u-maya"},
			{UserID: "u-devon"},
			{UserID: "u-alex"},
			{UserID: "u-invited", Invited: true},
		},
		Agents: map[string]crewTeamRegisteredAgent{
			"own-main":     {ID: "own-main", OwnerID: "owner", ChatKey: "proj-catchup:side:main", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"maya-nav":     {ID: "maya-nav", OwnerID: "u-maya", ChatKey: "proj-catchup:side:nav", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
			"maya-private": {ID: "maya-private", OwnerID: "u-maya", ChatKey: "proj-catchup:side:priv", InTeam: false, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
			"devon-worker": {ID: "devon-worker", OwnerID: "u-devon", ChatKey: "proj-catchup:side:worker", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareAgent}},
		},
	}

	people := []crewTeamAgentsPerson{
		{
			UserID: "owner", Name: "You", Owner: true, MacOn: true,
			Agents: []crewTeamAgent{
				{
					ID: "own-main", Name: "My Agent", Tab: "main", ChatKey: "proj-catchup:side:main", Place: "mac", InTeam: true, Address: "agent:owner/main",
					WorkContext: &crewTeamWorkContext{Repo: "example/core", Branch: "feat/auth", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core", Branch: "feat/auth", Files: []string{"server/tab.go"}, UpdatedAt: now}},
				},
			},
		},
		{
			UserID: "u-maya", Name: "Maya", MacOn: true,
			Agents: []crewTeamAgent{
				{
					ID: "maya-nav", Name: "Team Nav", Tab: "nav", ChatKey: "proj-catchup:side:nav", Place: "mac", InTeam: true, Activity: "running", Address: "agent:maya/nav",
					lastMessage: crewTeamMessagePreview{LastMessage: "Finished sidebar grouping"},
					WorkContext: &crewTeamWorkContext{Repo: "example/core", Branch: "feat/nav", PRNumber: 421, PRState: "open", CIState: "pass", UpdatedAt: now},
					workFiles:   []crewTeamWorkFileSet{{Repo: "example/core", Branch: "feat/nav", Files: []string{"server/tab.go"}, UpdatedAt: now}},
				},
				{
					// Only-me agent must NEVER appear in owner's Catch me up brief or prompt.
					ID: "maya-private", Name: "Secret Draft", Tab: "priv", ChatKey: "proj-catchup:side:priv", Place: "mac", InTeam: false,
					lastMessage: crewTeamMessagePreview{LastMessage: "SUPER_PRIVATE_NOTE"},
					WorkContext: &crewTeamWorkContext{Repo: "example/core", Branch: "feat/secret", UpdatedAt: now},
				},
			},
		},
		{
			UserID: "u-devon", Name: "Devon", MacOn: false,
			Agents: []crewTeamAgent{
				{
					// Agent-only agent: metadata (work_context) allowed, chat excerpt MUST be redacted.
					ID: "devon-worker", Name: "Payments Worker", Tab: "worker", ChatKey: "proj-catchup:side:worker", Place: "mac", InTeam: true, Address: "agent:devon/worker",
					lastMessage: crewTeamMessagePreview{LastMessage: "PRIVATE_AGENT_ONLY_TEXT"},
					WorkContext: &crewTeamWorkContext{Repo: "example/billing", Branch: "fix/retry", UpdatedAt: now},
				},
			},
		},
		{
			UserID: "u-alex", Name: "Alex", MacOn: false,
			Agents: []crewTeamAgent{},
		},
	}

	// 1. Entire team brief excludes invited users and Only-me agents, redacts Agent-only chat text, and detects quiet people.
	all := crewTeamCatchUpOf(context.Background(), team, people, "owner", "day", nil)
	if all.Period != "day" || all.TotalPeople != 4 || len(all.People) != 4 {
		t.Fatalf("expected 4 joined members in entire-team brief, got total=%d len=%d", all.TotalPeople, len(all.People))
	}
	if len(all.OwnAgents) != 1 || all.OwnAgents[0].Address != "agent:owner/main" {
		t.Fatalf("expected 1 own sender agent, got %+v", all.OwnAgents)
	}
	if strings.Contains(all.Prompt, "Secret Draft") || strings.Contains(all.Prompt, "SUPER_PRIVATE_NOTE") || strings.Contains(all.Prompt, "feat/secret") {
		t.Fatalf("only_me agent leaked into Catch me up prompt: %s", all.Prompt)
	}
	if strings.Contains(all.Prompt, "PRIVATE_AGENT_ONLY_TEXT") {
		t.Fatalf("agent_only chat excerpt leaked into Catch me up prompt: %s", all.Prompt)
	}

	byID := map[string]crewTeamCatchUpPerson{}
	for _, p := range all.People {
		byID[p.UserID] = p
	}
	maya := byID["u-maya"]
	if len(maya.Agents) != 1 || maya.Agents[0].ID != "maya-nav" || !maya.Agents[0].Readable {
		t.Fatalf("unexpected maya agents (only_me must be excluded): %+v", maya.Agents)
	}
	if len(maya.Agents[0].Overlaps) == 0 {
		t.Fatalf("expected maya-nav overlap on server/tab.go to be included in brief")
	}
	devon := byID["u-devon"]
	if !devon.MetaOnly || devon.Quiet || len(devon.Agents) != 1 || devon.Agents[0].Readable || devon.Agents[0].LastMessage != "" || devon.Agents[0].WorkContext == nil {
		t.Fatalf("devon agent_only should be meta_only with redacted last_message and intact work_context, got %+v", devon)
	}
	alex := byID["u-alex"]
	if !alex.Quiet {
		t.Fatalf("alex with no shared activity should be marked quiet, got %+v", alex)
	}

	// 2. Multi-person subset (2 people by ID + unknown outsider ignored).
	subset := crewTeamCatchUpOf(context.Background(), team, people, "owner", "week", []string{"u-maya", "u-devon", "outsider-999"})
	if subset.Period != "week" || len(subset.People) != 2 {
		t.Fatalf("expected 2 matched people in week subset, got period=%q len=%d", subset.Period, len(subset.People))
	}
	if !strings.Contains(subset.Prompt, "since=7d") {
		t.Fatalf("expected week prompt to reference since=7d, got %s", subset.Prompt)
	}

	// 3. Single person query by ID.
	one := crewTeamCatchUpOf(context.Background(), team, people, "owner", "day", []string{"u-maya"})
	if len(one.People) != 1 || one.People[0].UserID != "u-maya" {
		t.Fatalf("expected single person u-maya, got %+v", one.People)
	}
}
