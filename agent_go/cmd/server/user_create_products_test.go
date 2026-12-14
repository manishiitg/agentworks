package server

import "testing"

// PLAT-767: each product has its own create permission. A member creates in every product unless an admin narrowed
// it with a create list; an admin always may (#7974: members create their own projects).
func TestCreatePermissionIsPerProduct(t *testing.T) {
	list := func(products ...string) *[]string { return &products }
	cases := []struct {
		name    string
		rec     UserRecord
		product string
		want    bool
	}{
		{"member, no list: every product", UserRecord{Role: UserRoleMember}, "work", true},
		{"member narrowed to workflows: no Crews", UserRecord{Role: UserRoleMember, CreateProducts: list("agentworks")}, "work", false},
		{"member narrowed to workflows: workflows", UserRecord{Role: UserRoleMember, CreateProducts: list("agentworks")}, "agentworks", true},
		{"member with an empty list: nothing", UserRecord{Role: UserRoleMember, CreateProducts: list()}, "agentworks", false},
		{"admin with an empty list: everything", UserRecord{Role: UserRoleAdmin, CreateProducts: list()}, "code", true},
		{"disabled member: nothing", UserRecord{Role: UserRoleMember, Disabled: true}, "agentworks", false},
	}
	for _, tc := range cases {
		rec := tc.rec
		if got := accessForRecord(&rec).CanCreateIn(tc.product); got != tc.want {
			t.Errorf("%s: CanCreateIn(%q) = %v, want %v", tc.name, tc.product, got, tc.want)
		}
	}
}
