package skills

import (
	"reflect"
	"testing"
)

func TestActiveProjectSkillNames(t *testing.T) {
	if got := ActiveProjectSkillNames(nil); len(got) != 0 {
		t.Fatalf("nil inventory = %v, want empty", got)
	}
	inv := &WorkspaceInventory{
		Skills: []Skill{
			{FolderName: "zebra-skill"},
			{FolderName: "alpha-skill"},
			{FolderName: "alpha-skill"},
			{FolderName: "panel-data", Builtin: true},
			{FolderName: "managed-skill", Managed: true},
			{FolderName: "broken-skill", ValidationError: "missing frontmatter"},
			{FolderName: "  "},
		},
	}
	got := ActiveProjectSkillNames(inv)
	want := []string{"alpha-skill", "zebra-skill"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ActiveProjectSkillNames = %v, want %v", got, want)
	}
}
