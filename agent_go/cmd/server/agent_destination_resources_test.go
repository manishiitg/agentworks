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

func TestMachineSelectionsDoNotGrantInactiveOrUnselectedItems(t *testing.T) {
	inv := projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{
		{Kind: "mcp", Provider: "GitHub", Status: "connected", Selected: true, AccountEmail: "private"},
		{Kind: "shared_secret", Name: "BUILD", Status: "stored", Selected: true},
		{Kind: "shared_secret", Name: "private", Status: "stored"},
		{Kind: "mcp", Provider: "private", Status: "connected", Selected: true, OverriddenByProject: true},
		{Kind: "mcp", Provider: "tickets", Status: "needs_attention", Selected: true},
	}}}}
	target, _ := selectedVaultNames(inv, true)
	data, _ := json.Marshal(target)
	if strings.Contains(string(data), "private") || len(target.Keys) != 1 || target.Keys[0] != "BUILD" || len(target.Providers) != 1 || target.Providers[0] != "github" {
		t.Fatal("machine check returned an unrelated selection or personal detail")
	}
	gaps := compareDestinationResources(inv, nil, target)
	if !gaps.VaultCompared || len(gaps.Providers) != 1 || gaps.Providers[0] != "tickets" {
		t.Fatal("disconnected app counted as available")
	}
	inv.Incomplete = true
	partial, _ := selectedVaultNames(inv, true)
	if partial.VaultKnown || len(partial.Keys) != 0 {
		t.Fatal("incomplete machine exposed inventory")
	}
}
