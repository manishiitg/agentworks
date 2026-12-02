package server

import (
	"encoding/json"
	"testing"
)

// A renamed project kept its new name in identity.name while the title stayed "New project", so screens disagreed
// (owner, 2 Dec): the one-off moves the name into the title and drops the identity block.
func TestCrewManifestWithOneNameMovesIdentityNameToTitle(t *testing.T) {
	raw := `{"id":"p1","title":"New project","identity":{"name":"Example Books"},"owner_id":"owner"}`
	updated, id, changed, err := crewManifestWithOneName(raw)
	if err != nil || !changed || id != "p1" {
		t.Fatalf("changed=%v id=%q err=%v", changed, id, err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(updated), &got); err != nil {
		t.Fatal(err)
	}
	if got["title"] != "Example Books" || got["identity"] != nil || got["owner_id"] != "owner" {
		t.Fatalf("migrated manifest = %v", got)
	}
	if _, _, changed, _ := crewManifestWithOneName(updated); changed {
		t.Fatal("a migrated manifest must not change again")
	}
}
