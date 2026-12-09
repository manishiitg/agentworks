package catalog

import (
	"os"
	"strings"
	"testing"
)

// The embedded snapshot drifted from the product catalog, so Vault refused apps
// people were offered (Jam: "is not an app Vault can connect"). Every remote app in
// the product catalog must be here with the same address and sign-in need; Google
// apps are connected through Integrations, not Vault.
func TestEmbeddedCatalogMatchesProductCatalog(t *testing.T) {
	data, err := os.ReadFile("../../../agent_go/configs/mcp_servers_clean.json")
	if err != nil {
		t.Skipf("product catalog not in this checkout: %v", err)
	}
	product, err := parse(data)
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range product.Providers {
		if strings.HasPrefix(p.Name, "Google") {
			continue
		}
		got, ok := embedded.byName[p.Name]
		if !ok || got.URL != p.URL || got.OAuth != p.OAuth {
			t.Errorf("%s: embedded %+v (found %t), product %+v; copy it from agent_go/configs/mcp_servers_clean.json", p.Name, got, ok, p)
		}
	}
}
