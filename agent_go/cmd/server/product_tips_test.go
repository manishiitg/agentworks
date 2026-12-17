package server

import (
	"testing"
	"unicode/utf8"
)

func TestProductWorkingTipsAllManifestsLoad(t *testing.T) {
	catalog, err := productWorkingTips()
	if err != nil {
		t.Fatalf("productWorkingTips: %v", err)
	}
	workTips := catalog["work"]
	if len(workTips) < 20 {
		t.Fatalf("work surface has %d tips, want at least 20", len(workTips))
	}
	for surface, tips := range catalog {
		if len(tips) == 0 {
			t.Errorf("surface %q has no tips", surface)
		}
		for _, tip := range tips {
			if n := utf8.RuneCountInString(tip.Text); n > 120 {
				t.Errorf("surface %q tip %q is %d runes (> 120): %q", surface, tip.ID, n, tip.Text)
			}
		}
	}
}
