package server

import (
	"strings"
	"testing"
)

// Owner, 14 Dec (#7830; no More tab since 17:28): one slot before Catch up and People, for Requests > Onboarding >
// Context; the panel opens on Requests > Onboarding > Catch up; what loses the slot stays a row at the bottom.
func TestTeamPanelTabsOneSlotByPriority(t *testing.T) {
	keys := func(items []string) string { return strings.Join(items, ",") }
	for _, c := range []struct {
		name                    string
		mac                     bool
		requests, todo          int
		brain                   bool
		tabs, open, inMore, out string
	}{
		{"pair request wins", true, 1, 2, true, "requests,today,people", "requests", "onboarding", "requests"},
		{"new member", true, 0, 2, true, "onboarding,today,people", "onboarding", "context", "requests"},
		{"settled with Team brain", true, 0, 0, true, "context,today,people", "today", "onboarding", "requests"},
		{"no Team brain yet", true, 0, 0, false, "today,people", "today", "context", "requests"},
		{"online team has no Mac onboarding", false, 0, 3, true, "today,people", "today", "agents", "onboarding"},
	} {
		p := crewTeamPanelTabs(c.mac, true, c.requests, c.todo, c.brain)
		tabs, more := []string{}, []string{}
		for _, item := range p.Tabs {
			tabs = append(tabs, item.Key)
		}
		for _, item := range p.More {
			more = append(more, item.Key)
		}
		if keys(tabs) != c.tabs || p.Open != c.open || len(p.Tabs) > 4 {
			t.Errorf("%s: tabs=%s open=%s, want %s open=%s", c.name, keys(tabs), p.Open, c.tabs, c.open)
		}
		if !strings.Contains(","+keys(more)+",", ","+c.inMore+",") || strings.Contains(","+keys(more)+",", ","+c.out+",") {
			t.Errorf("%s: more=%s, want %s and not %s", c.name, keys(more), c.inMore, c.out)
		}
	}
	// Flag off (customer installations, #8043): no Requests or Team brain, so only Onboarding can take the slot.
	if p := crewTeamPanelTabs(true, false, 1, 0, true); len(p.Tabs) != 2 || p.Open != "today" {
		t.Errorf("flag off, nothing to do: %+v", p)
	}
	if p := crewTeamPanelTabs(true, false, 1, 2, true); len(p.Tabs) != 3 || p.Tabs[0].Key != "onboarding" || p.Open != "onboarding" {
		t.Errorf("flag off, steps left: %+v", p)
	}
}
