package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func setupAdviceInventory() *continueOnlinePlan {
	p := &continueOnlinePlan{Space: onlineSpaceMine, ProjectID: "destination", sourceKey: "chat", macProject: "source"}
	p.option(transferApps, "app", "private-ref", "Slack", "Personal")
	p.option(transferApps, "google", "account-ref", "Google Apps", "Personal")
	p.option(transferSecrets, "key", onlineKeyGitHub, "GitHub", "Project Vault")
	p.option(transferSchedules, "timer", "job", "Daily", "")
	p.option(transferPlugins, "plugin", "broken", "Unavailable", "").Unavailable = true
	p.option(transferSecrets, "key", "BUILD_KEY", "BUILD_KEY", "Project Vault")
	return p
}

func TestContinuationSetupAdvice(t *testing.T) {
	src := setupAdviceInventory()
	rows := src.setupSuggestions()
	if rows[0].OmitID == "" || rows[2].OmitID != "" || rows[3].OmitID != "" || rows[4].OmitID != "" {
		t.Fatal("wrong optional rows")
	}
	view, err := json.Marshal(continueOnlineAgentView(src))
	if err != nil || strings.Contains(string(view), "private-ref") || !strings.Contains(string(view), rows[0].OmitID) {
		t.Fatal("agent needs only the opaque handle and public label")
	}
	p := setupAdviceInventory()
	p.Review[0], p.Review[1] = p.Review[1], p.Review[0]
	if err := p.applySetupAdvice([]any{rows[0].OmitID}, []any{"MCP", "MCP"}); err != nil {
		t.Fatal(err)
	}
	if !p.Review[1].AgentSkipped || p.wants("app", "private-ref") || !p.wants("google", "account-ref") || !p.wants("key", onlineKeyGitHub) || p.wants("timer", "job") || len(p.agentChecks) != 1 || len(p.Notices) != 1 || p.shouldAutoStart() {
		t.Fatal("incorrect setup defaults")
	}
	choices := map[string]bool{}
	for _, r := range p.Review {
		choices[r.ID] = r.Selected && !r.Unavailable
	}
	choices[p.Review[1].ID] = true
	if !p.chooseReview(choices) || !p.wants("app", "private-ref") {
		t.Fatal("person could not restore the omitted app")
	}
	plain := setupAdviceInventory()
	if plain.applySetupAdvice(nil, nil) != nil || !plain.wants("app", "private-ref") {
		t.Fatal("legacy plan changed")
	}
}

func TestContinuationSetupScope(t *testing.T) {
	src := setupAdviceInventory()
	rows := src.setupSuggestions()
	for _, mutate := range []func(*continueOnlinePlan){
		func(p *continueOnlinePlan) { p.sourceKey = "other" },
		func(p *continueOnlinePlan) { p.ProjectID = "other" },
		func(p *continueOnlinePlan) { p.Space = onlineSpaceTeam },
		func(p *continueOnlinePlan) { p.conn.ID = "other" },
		func(p *continueOnlinePlan) { p.Machine = true },
		func(p *continueOnlinePlan) { p.Review[1].ref = "replacement" },
		func(p *continueOnlinePlan) { p.Review[1].Unavailable = true },
	} {
		p := setupAdviceInventory()
		mutate(p)
		if p.applySetupAdvice([]any{rows[0].OmitID}, nil) == nil || !p.Review[0].Selected {
			t.Fatal("accepted a stale suggestion")
		}
	}
	p := setupAdviceInventory()
	p.Also = []continueOnlineAlso{{Names: []string{"BUILD_KEY"}}}
	for _, id := range []string{"", rows[0].OmitID, rows[3].ID, rows[5].OmitID} {
		if p.applySetupAdvice([]any{rows[0].OmitID, id}, nil) == nil || !p.Review[0].Selected {
			t.Fatal("partial or invalid selection")
		}
	}
	if p.applySetupAdvice([]any{rows[0].OmitID}, []any{"arbitrary text"}) == nil || !p.Review[0].Selected {
		t.Fatal("accepted free text")
	}
}

func TestContinuationSetupReuse(t *testing.T) {
	p := &continueOnlinePlan{Space: onlineSpaceMine, Carry: &continueOnlineCarry{Apps: 1}}
	r := p.option(transferApps, "app", "one", "Example", "Personal")
	if p.shouldAutoStart() {
		t.Fatal("unverified connection")
	}
	r.reuseOnly = true
	if !p.shouldAutoStart() {
		t.Fatal("reuse requires no credential transfer")
	}
	p.Space = onlineSpaceTeam
	if p.shouldAutoStart() {
		t.Fatal("shared destination")
	}
	p.Space = onlineSpaceMine
	p.Repos = []continueOnlineRepo{{Changed: 1, Fetch: "ok"}}
	if p.shouldAutoStart() {
		t.Fatal("new push")
	}
	p.Repos = nil
	p.option(transferSchedules, "timer", "job", "Daily", "")
	if p.shouldAutoStart() {
		t.Fatal("review jobs first")
	}
}
