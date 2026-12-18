package server

import (
	"slices"
	"testing"
)

// Online Agents v1 §12: pins live on the server, per viewer, so they follow the person to every device. A pin for an
// agent the viewer can no longer ask is dropped on read.
func TestAgentPinsPerViewerAndDroppedWhenAccessGoes(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	for _, p := range []agentPin{{"p1", "p1::a"}, {"p2", "p2::b"}} {
		if err := saveAgentPin("ana", p.ProjectID, p.ChatKey, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveAgentPin("ben", "p1", "p1::a", true); err != nil {
		t.Fatal(err)
	}
	if err := saveAgentPin("ana", "p1", "p1::a", true); err != nil { // pinning twice keeps one
		t.Fatal(err)
	}
	allowed := func(viewer, project, chat string) bool { return !(viewer == "ana" && project == "p2") }
	if got := visibleAgentPins("ana", allowed); !slices.Equal(got, []agentPin{{"p1", "p1::a"}}) {
		t.Fatalf("ana pins = %v, want only p1 (p2 access gone)", got)
	}
	if stored := readAgentPins("ana"); len(stored) != 1 {
		t.Fatalf("dropped pin still stored: %v", stored)
	}
	if got := visibleAgentPins("ben", allowed); len(got) != 1 {
		t.Fatalf("ben pins = %v", got)
	}
	if err := saveAgentPin("ana", "p1", "p1::a", false); err != nil {
		t.Fatal(err)
	}
	if got := visibleAgentPins("ana", allowed); len(got) != 0 {
		t.Fatalf("unpinned still listed: %v", got)
	}
}
