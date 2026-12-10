package server

import (
	"testing"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/musecli"
)

// Muse lists its models live (#6808): a new model shows, Ember 1.0 maps to
// 1.1, and AgentWorks' default stays preselected even when Muse omits it.
func TestMuseAccountModelsFromMSP(t *testing.T) {
	if !hasAccountModelLister("muse-cli") || accountModelListers["muse-cli"].list == nil {
		t.Fatal("muse-cli has no live model lister")
	}
	listed := []musecli.MuseListedModel{{ID: "muse-wonder-1.0", Name: "Muse Wonder"}, {ID: "muse-ember-1.0"}, {ID: "muse-ember-1.1"}, {ID: "muse-nova-2.0", ContextWindow: 2000000}}
	entries, added := museAccountModelEntries(listed)
	if !added || entries[0].ModelID != musecli.DefaultModelID || !entries[0].IsDefault {
		t.Fatalf("default not first: %+v", entries)
	}
	got := enrichDynamicModelsFromCatalog("muse-cli", "Muse", entries)
	ids := map[string]dynamicModelEntry{}
	for _, m := range got {
		ids[m.ModelID] = m
	}
	if _, ok := ids["muse-ember-1.0"]; ok {
		t.Fatal("retired Ember 1.0 still offered")
	}
	if ids["muse-nova-2.0"].ContextWindow != 2000000 || ids["muse-nova-2.0"].ModelName == "" {
		t.Fatalf("new model = %+v", ids["muse-nova-2.0"])
	}
	if ids["muse-ember-1.1"].CostInput == 0 || ids[musecli.DefaultModelID].ModelName == musecli.DefaultModelID {
		t.Fatalf("catalog enrichment missing: %+v", got)
	}
	if fallback := accountModelListers["muse-cli"].fallbackModels("muse-cli"); len(fallback) == 0 {
		t.Fatal("no catalog fallback when Muse cannot answer")
	}
}
