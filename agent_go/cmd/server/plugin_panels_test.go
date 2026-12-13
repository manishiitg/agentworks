package server

import (
	"strings"
	"testing"
)

func TestPluginPanelContract(t *testing.T) {
	a := discussModelSpec{Engine: "one", ConnectionID: "a"}
	b := discussModelSpec{Engine: "two", ConnectionID: "b"}
	for _, cmd := range []string{"grill-me", "simplify"} {
		p := panelFor(cmd)
		if p == nil || p.Context != "task_project_read" || len(p.Roles) != 2 {
			t.Fatal(cmd)
		}
		for _, models := range [][]discussModelSpec{{a}, {a, b}} {
			input := startDiscussRequest{Plugin: cmd, Question: "sample task", Models: models}
			if err := p.validate(input); err != nil {
				t.Fatal(err)
			}
			for i := range models {
				prompt := p.prompt(p.Roles[i], input.Question)
				if !strings.Contains(prompt, "read-only") || !strings.Contains(prompt, p.Roles[i]) || !strings.Contains(prompt, input.Question) {
					t.Fatal("missing role or task")
				}
			}
		}
		for _, bad := range []startDiscussRequest{{Models: []discussModelSpec{a}}, {Question: "x"}, {Question: "x", Models: []discussModelSpec{a, a}}, {Question: "x", Models: []discussModelSpec{a, b, a}}, {Question: "x", Models: []discussModelSpec{a}, LastAnswer: "history"}, {Question: "x", Models: []discussModelSpec{a}, Mode: "review"}} {
			if p.validate(bad) == nil {
				t.Fatal("accepted invalid role request")
			}
		}
	}
	if panelFor("review").validate(startDiscussRequest{}) == nil {
		t.Fatal("accepted unrelated command")
	}
}
