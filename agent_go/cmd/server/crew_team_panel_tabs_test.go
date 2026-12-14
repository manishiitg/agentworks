package server

import (
	"strings"
	"testing"
)

// Owner, 14 Dec (#7830): one slot after Catch up, People and More, for Requests > Onboarding > Context; the panel opens
// on Requests > Onboarding > Catch up; what loses the slot stays reachable under More.
func TestTeamPanelTabsOneSlotByPriority(t *testing.T) {
	keys := func(items []string) string { return strings.Join(items, ",") }
	for _, c := range []struct {
		name                    string
		mac                     bool
		requests, todo          int
		brain                   bool
		tabs, open, inMore, out string
	}{
		{"pair request wins", true, 1, 2, true, "requests,today,people,more", "requests", "onboarding", "requests"},
		{"new member", true, 0, 2, true, "onboarding,today,people,more", "onboarding", "context", "requests"},
		{"settled with Team brain", true, 0, 0, true, "context,today,people,more", "today", "onboarding", "requests"},
		{"no Team brain yet", true, 0, 0, false, "today,people,more", "today", "context", "requests"},
		{"online team has no Mac onboarding", false, 0, 3, true, "today,people,more", "today", "agents", "onboarding"},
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
	// Flag off (customer installations, #8043): the fixed tabs, no Requests, Onboarding stays a tab.
	if p := crewTeamPanelTabs(true, false, 1, 0, true); len(p.Tabs) != 4 || p.Tabs[2].Key != "onboarding" || p.Open != "today" {
		t.Errorf("flag off: %+v", p)
	}
}
