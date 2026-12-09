package server

import (
	"reflect"
	"testing"
)

// Ember 1.0 is retired (owner, 2026-12-10): a saved allowed list naming it
// offers Ember 1.1 instead, and Ember 1.0 is no longer auto-offered.
func TestMuseEmber10AllowedListShowsEmber11(t *testing.T) {
	account := []string{"muse-ember-1.0", "muse-spark-1.3-contributor"}
	if got, want := effectiveAllowedModels(account, nil), []string{"muse-ember-1.1", "muse-spark-1.3-contributor"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("account list = %v, want %v", got, want)
	}
	if got := effectiveAllowedModels(nil, []string{"muse-ember-1.0", "muse-ember-1.1"}); !reflect.DeepEqual(got, []string{"muse-ember-1.1"}) {
		t.Fatalf("override list = %v", got)
	}
	if got := effectiveAllowedModels(account, []string{allModelsMarker}); got != nil {
		t.Fatalf("all-models override = %v, want nil", got)
	}
	for _, id := range discoveryModelOptions("muse-cli") {
		if id == "muse-ember-1.0" {
			t.Fatal("muse-ember-1.0 still offered")
		}
	}
}
