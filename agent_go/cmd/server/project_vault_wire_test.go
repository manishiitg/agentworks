package server

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestProjectVaultWireContractsMatch ensures projectVaultItem, projectVaultGroup,
// and projectVaultInventory stay field-and-tag-identical to pkg/apicontract,
// server-only json:"-" fields never leak onto the wire, and every crewRole* value
// is represented in apicontract.ProjectVaultRole.
func TestProjectVaultWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "projectVaultItem", reflect.TypeOf(projectVaultItem{}), "apicontract.ProjectVaultItem", reflect.TypeOf(apicontract.ProjectVaultItem{}))
	assertWireStructFieldParity(t, "projectVaultGroup", reflect.TypeOf(projectVaultGroup{}), "apicontract.ProjectVaultGroup", reflect.TypeOf(apicontract.ProjectVaultGroup{}))
	assertWireStructFieldParity(t, "projectVaultInventory", reflect.TypeOf(projectVaultInventory{}), "apicontract.ProjectVaultInventory", reflect.TypeOf(apicontract.ProjectVaultInventory{}))

	allRoles := apicontract.AllProjectVaultRoles()
	for _, role := range []string{crewRoleOwner, crewRoleCoOwner, crewRoleUser, crewRoleReader, crewRoleNone} {
		if !slices.Contains(allRoles, apicontract.ProjectVaultRole(role)) {
			t.Errorf("crewRole %q missing from apicontract.AllProjectVaultRoles()", role)
		}
	}

	serverInv := projectVaultInventory{
		Vaults: []projectVaultGroup{{
			ID:        "project",
			Name:      "Project vault",
			Sharing:   "Shared with this project",
			Project:   true,
			Collapsed: false,
			Items: []projectVaultItem{{
				ID:                  "GITHUB_TOKEN",
				Name:                "GITHUB_TOKEN",
				Kind:                "shared_secret",
				Location:            "server",
				Status:              "stored",
				Selected:            true,
				CanSelect:           false,
				CanReveal:           true,
				CanRemove:           true,
				CanCopyToProject:    false,
				OverriddenByProject: false,
				UsedIn:              []string{"Alpha"},
			}},
		}},
		Notices:             []string{},
		Incomplete:          true,
		Servers:             []string{"github"},
		UseAllVaultApps:     true,
		Shared:              []string{"GITHUB_TOKEN"},
		Computer:            crewLaptopSettings{DeviceID: "mac-1"},
		ProjectPlace:        "server",
		CrewID:              "crew-1",
		ProjectVaultMode:    true,
		CanEditProjectVault: true,
		Role:                crewRoleOwner,
	}

	raw, err := json.Marshal(serverInv)
	if err != nil {
		t.Fatalf("marshal projectVaultInventory: %v", err)
	}
	wireJSON := string(raw)
	for _, unwanted := range []string{`"Incomplete"`, `"incomplete"`, `"Computer"`, `"computer"`, `"mac-1"`} {
		if strings.Contains(wireJSON, unwanted) {
			t.Fatalf("server-only field leaked into wire JSON (%s): %s", unwanted, wireJSON)
		}
	}

	var decoded apicontract.ProjectVaultInventory
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal into apicontract.ProjectVaultInventory: %v", err)
	}
	if decoded.CrewID != "crew-1" || !decoded.ProjectVaultMode || !decoded.CanEditProjectVault || decoded.Role != apicontract.ProjectVaultRoleOwner || decoded.ProjectPlace != apicontract.VaultItemLocationServer {
		t.Fatalf("unexpected decoded top-level fields: %+v", decoded)
	}
	if len(decoded.Vaults) != 1 || len(decoded.Vaults[0].Items) != 1 {
		t.Fatalf("unexpected decoded vaults: %+v", decoded.Vaults)
	}
	item := decoded.Vaults[0].Items[0]
	if item.Kind != apicontract.VaultItemKindSharedSecret || item.Status != apicontract.VaultItemStatusStored || item.Location != apicontract.VaultItemLocationServer || !item.CanReveal || !item.CanRemove {
		t.Fatalf("unexpected decoded item: %+v", item)
	}
}
