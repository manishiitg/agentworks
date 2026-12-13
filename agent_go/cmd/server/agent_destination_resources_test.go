package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
)

func TestDestinationGapsExcludeUnselectedAndTargetOnlyData(t *testing.T) {
	src := projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{
		{Name: "private", Kind: "shared_secret"},
		{Name: "BUILD", Kind: "shared_secret", Selected: true},
		{Name: "private", Provider: "Drive", Kind: "mcp", Selected: true},
		{Name: "private", Provider: "tickets", Kind: "mcp", Selected: true},
	}}}}
	target := &destinationResources{VaultKnown: true, SkillsKnown: true, Keys: []string{"private"}, Providers: []string{"drive", "private"}, CompanySkills: []string{"private", "review"}}
	result := compareDestinationResources(src, []string{"private", "company:review", "company:format"}, target)
	data, err := json.Marshal(result)
	if err != nil || strings.Contains(string(data), "private") || len(result.Keys) != 1 || result.Keys[0] != "BUILD" || len(result.Providers) != 1 || result.Providers[0] != "tickets" || len(result.Skills) != 1 || result.Skills[0] != "format" {
		t.Fatal("incorrect scope for dependency gaps")
	}
	src.Incomplete = true
	if gaps := compareDestinationResources(src, nil, target); gaps.VaultCompared || len(gaps.Keys) > 0 {
		t.Fatal("partial inventory reported as verified")
	}
	if gaps := compareDestinationResources(src, nil, nil); gaps.VaultCompared || gaps.SkillsCompared {
		t.Fatal("absent destination reported as checked")
	}
}

func TestDestinationScopeRequiresProjectAndWrite(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	registerTestCrew(t, "target", "owner", false)
	token := &accesstokens.Token{Scopes: []string{"crews:read"}, CrewIDs: []string{"crew-target"}}
	claims := &UserClaims{UserID: "owner", AccessToken: token}
	if !destinationAccess(claims, "crew-target", false) || destinationAccess(claims, "crew-target", true) {
		t.Fatal("read access must not install skills")
	}
	token.Scopes = append(token.Scopes, "crews:write")
	if !destinationAccess(claims, "crew-target", true) {
		t.Fatal("owner with project write should be able to prepare skills")
	}
	token.CrewIDs = []string{"crew-other"}
	if destinationAccess(claims, "crew-target", false) || destinationAccess(claims, "crew-target", true) {
		t.Fatal("access to a different project is not access to this destination")
	}
}

func TestDestinationPersonalOptionsExcludeProjectAndUnselected(t *testing.T) {
	local := projectVaultItem{Kind: "mcp", Location: "mac", Selected: true, CanMove: true, ID: "private-id"}
	remote := local
	remote.Location = "server"
	other := local
	other.Selected = false
	src := projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{local, remote, other}}, {Project: true, Items: []projectVaultItem{local}}}}
	got := personalSetupOptions(src, "home")
	data, _ := json.Marshal(got)
	if got == nil || got.Apps != 1 || got.Destination != "home" || strings.Contains(string(data), local.ID) {
		t.Fatal("expected a count only for the selected movable local app")
	}
	src.ProjectVaultMode = true
	if personalSetupOptions(src, "home") != nil {
		t.Fatal("do not propose personal moves from a project vault")
	}
}
