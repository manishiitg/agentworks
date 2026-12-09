package server

import (
	"reflect"
	"testing"
)

// "From the company Vault" (owner, 9 Dec): a person sees what their company groups give them, by name, and whether this
// project uses each; their own vaults and what is lent to one project are not company sharing.
func TestCompanyVaultSharedListShowsWhatGroupsGiveAndItsStateHere(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	access := vaultAccessInventory{Groups: []vaultAccessGroup{
		{ID: "g-eng", Name: "Engineering", Servers: []vaultRuntimeServer{{ID: "c-linear", Label: "Linear"}, {ID: "c-dd", Provider: "Datadog"}}, Secrets: []vaultSecretMetadata{{Name: "DATADOG_API_KEY"}}},
		{ID: "g-pay", Name: "Payments", Secrets: []vaultSecretMetadata{{Name: "STRIPE_TEST_KEY"}, {Name: "DATADOG_API_KEY"}}},
		{ID: "v-own", Name: "My vault", Kind: "vault", Servers: []vaultRuntimeServer{{ID: "c-mine", Label: "Mine"}}},
		{ID: "g-lent", Name: "Lent", ProjectRoot: "Crew/other", Secrets: []vaultSecretMetadata{{Name: "LENT_KEY"}}},
		{ID: "g-x", Name: "Mixed", Secrets: []vaultSecretMetadata{{Name: "PERSONAL", VaultID: "v-own"}}},
	}}
	mac := projectVaultInventory{Vaults: []projectVaultGroup{{Items: []projectVaultItem{
		{ID: "c-linear", Kind: "mcp", Selected: true},
		{ID: "c-dd", Kind: "mcp", CanSelect: true},
		{ID: "DATADOG_API_KEY", Kind: "shared_secret", Selected: true},
		{ID: "STRIPE_TEST_KEY", Kind: "shared_secret", CanSelect: true},
	}}}}
	got := companyVaultSharedList(access, mac)
	want := []companyVaultSharedItem{
		{Kind: "mcp", ID: "c-dd", Name: "Datadog", From: []string{"Engineering"}, State: "use_here"},
		{Kind: "mcp", ID: "c-linear", Name: "Linear", From: []string{"Engineering"}, State: "used_here"},
		{Kind: "shared_secret", ID: "DATADOG_API_KEY", Name: "DATADOG_API_KEY", From: []string{"Engineering", "Payments"}, State: "used_here"},
		{Kind: "shared_secret", ID: "STRIPE_TEST_KEY", Name: "STRIPE_TEST_KEY", From: []string{"Payments"}, State: "use_here"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("project on a Mac:\n got %+v\nwant %+v", got, want)
	}
	// An online project uses only its own Project vault: shared group items are not used there.
	for _, item := range companyVaultSharedList(access, projectVaultInventory{ProjectVaultMode: true}) {
		if item.State != "not_here" {
			t.Errorf("online project: %s state %s, want not_here", item.ID, item.State)
		}
	}
}

// Company › Apps lists each company Vault item with the groups that get it and how many people; company keys reach
// everyone, and items nobody gets are left out.
func TestAdminVaultSharedListJoinsItemsWithGroupGrants(t *testing.T) {
	options := []companyVaultOption{
		{Kind: "mcp", ID: "c-linear", Label: "Linear"},
		{Kind: "mcp", ID: "c-unused", Label: "Unused"},
		{Kind: "shared_secret", ID: "STRIPE_TEST_KEY", Label: "STRIPE_TEST_KEY"},
		{Kind: "shared_secret", ID: "OPENAI_API_KEY", Label: "OPENAI_API_KEY"},
	}
	groups := []adminVaultGroupGrants{
		{Name: "Engineering", Members: []string{"a", "b"}, Servers: []string{"c-linear"}},
		{Name: "Payments", Members: []string{"b", "c"}, Servers: []string{"c-linear"}, Secrets: []string{"STRIPE_TEST_KEY"}},
	}
	got := adminVaultSharedList(options, groups, []string{"OPENAI_API_KEY"})
	want := []adminVaultSharedItem{
		{Kind: "mcp", ID: "c-linear", Name: "Linear", Groups: []string{"Engineering", "Payments"}, People: 3},
		{Kind: "shared_secret", ID: "STRIPE_TEST_KEY", Name: "STRIPE_TEST_KEY", Groups: []string{"Payments"}, People: 2},
		{Kind: "shared_secret", ID: "OPENAI_API_KEY", Name: "OPENAI_API_KEY", Groups: []string{}, Everyone: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("admin list:\n got %+v\nwant %+v", got, want)
	}
}
