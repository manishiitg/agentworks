package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Online Agents v1 §8: an agent's apps move with it — the apps that list the agent, and the apps whose workflows the
// agent runs. Apps that use other agents stay.
func TestMoveCarriesAgentApps(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	save := func(app string, links appLinks) {
		t.Helper()
		receipt, err := openAppReceipt("links:proj:" + app)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(links)
		if err := os.MkdirAll(filepath.Dir(receipt.file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(receipt.file, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save("orders", appLinks{Agents: []string{"helper"}})
	save("pricing", appLinks{Agents: []string{"other", "helper"}})
	save("refunds", appLinks{Workflows: []string{"wf-refunds"}})
	save("hr", appLinks{Agents: []string{"other"}, Workflows: []string{"wf-hr"}})
	workflows := []crewExecutableBinding{{ID: "wf-refunds", LinkedAgent: "proj" + codeChatSideMarker + "helper"}, {ID: "wf-hr", LinkedAgent: "proj" + codeChatSideMarker + "other"}}
	got := appsUsedByAgent("proj", "proj"+codeChatSideMarker+"helper", []string{"hr", "orders", "pricing", "refunds"}, workflows)
	if !slices.Equal(got, []string{"orders", "pricing", "refunds"}) {
		t.Fatalf("apps = %v, want orders, pricing and refunds", got)
	}
	plan := &continueOnlinePlan{App: "orders", apps: got}
	if moving := plan.movingApps(); !slices.Equal(moving, []string{"orders", "pricing", "refunds"}) {
		t.Fatalf("moving apps = %v, want the started-from app once", moving)
	}
}
