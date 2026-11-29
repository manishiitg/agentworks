package server

import "testing"

func TestPromptSectionsPlaceStableBeforeVolatile(t *testing.T) {
	indexOf := map[string]int{}
	for i, section := range promptSections {
		indexOf[section.Name] = i
	}
	for _, stable := range []string{"workspace-map", "project-memory", "product-features", "browser-pointer", "crew-agent-tabs"} {
		for _, volatile := range []string{"work-folders", "connected-tools", "authenticated-user"} {
			if indexOf[stable] >= indexOf[volatile] {
				t.Fatalf("stable section %q (idx %d) must precede volatile section %q (idx %d) for prompt cache reuse", stable, indexOf[stable], volatile, indexOf[volatile])
			}
		}
	}
	if indexOf["authenticated-user"] != len(promptSections)-1 {
		t.Fatalf("authenticated-user (idx %d) should be the last prompt section (len %d)", indexOf["authenticated-user"], len(promptSections))
	}
}
