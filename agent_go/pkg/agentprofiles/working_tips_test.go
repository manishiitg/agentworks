package agentprofiles

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const maxWorkingTipRunes = 120

func TestSharedWorkingTipsCatalogValid(t *testing.T) {
	var shared []WorkingTip
	dec := yaml.NewDecoder(bytes.NewReader(sharedWorkingTipsYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&shared); err != nil {
		t.Fatalf("decode working_tips.yaml: %v", err)
	}
	if len(shared) == 0 {
		t.Fatal("working_tips.yaml must define at least one tip")
	}

	refs := make([]WorkingTip, 0, len(shared))
	seen := make(map[string]bool, len(shared))
	for _, tip := range shared {
		if tip.ID == "" || strings.TrimSpace(tip.ID) != tip.ID {
			t.Fatalf("invalid tip id %q", tip.ID)
		}
		if seen[tip.ID] {
			t.Fatalf("duplicate tip id %q", tip.ID)
		}
		seen[tip.ID] = true
		if strings.TrimSpace(tip.Text) == "" {
			t.Fatalf("tip %q has empty text", tip.ID)
		}
		if n := utf8.RuneCountInString(tip.Text); n > maxWorkingTipRunes {
			t.Errorf("tip %q is %d runes (> %d); keep tips to one short line: %q", tip.ID, n, maxWorkingTipRunes, tip.Text)
		}
		refs = append(refs, WorkingTip{ID: tip.ID})
	}

	resolved, err := resolveWorkingTips(refs)
	if err != nil {
		t.Fatalf("resolveWorkingTips: %v", err)
	}
	if len(resolved) != len(shared) {
		t.Fatalf("resolved %d tips, want %d", len(resolved), len(shared))
	}
}
