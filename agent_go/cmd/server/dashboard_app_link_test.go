package server

import "testing"

// #8041: link_app takes names as well as IDs, so an agent can say "link GST Collection"; unlink by name removes only
// that item and keeps every other link.
func TestLinkAppMatchesNamesAndUnlinksOnlyThatItem(t *testing.T) {
	workflows := []appChoice{{"wf-1", "Orders sync"}, {"wf-2", "Returns check"}}
	if id, ok := appLinkPick(workflows, "orders SYNC"); !ok || id != "wf-1" {
		t.Fatalf("pick by name = %q %t", id, ok)
	}
	if id, ok := appLinkPick(workflows, "wf-2"); !ok || id != "wf-2" {
		t.Fatalf("pick by id = %q %t", id, ok)
	}
	if _, ok := appLinkPick(workflows, "Invoices"); ok {
		t.Fatal("an unknown name was linked")
	}
	if got := appLinkDrop([]string{"wf-1", "wf-2"}, workflows, []string{"Returns check"}); len(got) != 1 || got[0] != "wf-1" {
		t.Fatalf("unlink by name kept %v", got)
	}
}
