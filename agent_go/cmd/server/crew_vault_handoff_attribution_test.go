package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestServerCrewVaultHandoffWhenOwnerDisabledOrDeleted verifies #9151 item 4:
// - When a Space's main owner is disabled or deleted and an active co-owner exists,
//   the Space's Vault grants keep working via the co-owner (disabled owner removed from
//   crewVaultOwners; neither disabled owner's nor co-owner's personal items leak).
// - When no active co-owner exists, Space Vault continuity hands over to an active Org
//   admin without adding them to project co-owners or leaking personal apps/secrets.
// - Strangers and removed Users remain strictly refused.
func TestServerCrewVaultHandoffWhenOwnerDisabledOrDeleted(t *testing.T) {
	t.Run("co_owner_takes_over_when_main_owner_disabled", func(t *testing.T) {
		f := newServerCrewVaultTestFixture(t)
		t.Cleanup(func() { crewVaultCustodianOverrides.Delete(f.projectID) })
		dirJSON := withMemoryUserDirectory(t, `{"users":[
			{"id":"owner","username":"owner","role":"member","products":["work","mcp-gateway"]},
			{"id":"ann","username":"ann","role":"member","products":["work","mcp-gateway"]},
			{"id":"cara","username":"cara","role":"member","products":["work","mcp-gateway"]},
			{"id":"admin1","username":"admin1","role":"admin","products":["work","mcp-gateway"]},
			{"id":"zed","username":"zed","role":"member","products":["work","mcp-gateway"]}
		]}`)
		if _, err := f.registry.AddCoOwner("work", f.crewFolder, "ann"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.registry.AddUser("work", f.crewFolder, "cara"); err != nil {
			t.Fatal(err)
		}
		f.crewVaultApps = []map[string]any{
			{"id": "c-crew-linear", "label": "Space Linear", "provider": "linear", "status": "active"},
		}
		crewLinear := vaultRuntimeServer{
			ID: "c-crew-linear", Label: "Space Linear", Provider: "linear",
			Tools: []vaultRuntimeTool{{Name: "linear__list", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		}
		coOwnerPersonal := vaultRuntimeServer{
			ID: "c-ann-personal", Label: "Ann Personal Slack", Provider: "slack",
			Tools: []vaultRuntimeTool{{Name: "slack__read", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		}
		f.runtimeServers["ann|"+f.crewVault] = []vaultRuntimeServer{crewLinear, coOwnerPersonal}
		crewSecret, err := vaultSecretName(f.crewVault, "DEPLOY_KEY")
		if err != nil {
			t.Fatal(err)
		}
		annPersonalSecret, err := vaultSecretName("v-ann-personal", "ANN_PRIVATE")
		if err != nil {
			t.Fatal(err)
		}
		f.crewVaultSecrets = []string{crewSecret}
		f.runtimeSecrets["ann|"+f.crewVault] = []string{crewSecret, annPersonalSecret}
		managedGlobalsMu.Lock()
		managedGlobals[crewSecret] = "space-secret-value"
		managedGlobals[annPersonalSecret] = "ann-personal-secret"
		managedGlobalsMu.Unlock()

		// Disable main owner in directory and trigger handoff.
		*dirJSON = `{"users":[
			{"id":"owner","username":"owner","role":"member","products":["work","mcp-gateway"],"disabled":true},
			{"id":"ann","username":"ann","role":"member","products":["work","mcp-gateway"]},
			{"id":"cara","username":"cara","role":"member","products":["work","mcp-gateway"]},
			{"id":"admin1","username":"admin1","role":"admin","products":["work","mcp-gateway"]},
			{"id":"zed","username":"zed","role":"member","products":["work","mcp-gateway"]}
		]}`
		invalidateUserDirectoryCache()
		var logs bytes.Buffer
		log.SetOutput(&logs)
		defer log.SetOutput(os.Stderr)

		f.api.handoffDisabledOwnerCrewVaults(context.Background(), "owner", "admin1")

		custodian, role := crewVaultActiveCustodian(f.projectID)
		if custodian != "ann" || role != crewRoleCoOwner {
			t.Fatalf("custodian = (%q, %q), want (ann, co_owner)", custodian, role)
		}
		if owners := crewVaultOwners(f.projectID); !slices.Equal(owners, []string{"ann"}) {
			t.Fatalf("crewVaultOwners = %v, want [ann] (disabled owner excluded)", owners)
		}
		if len(f.crewVaultSyncs) == 0 || !slices.Equal(f.crewVaultSyncs[len(f.crewVaultSyncs)-1], []string{"ann"}) {
			t.Fatalf("expected /api/admin/crew-vaults sync with [ann], got %v", f.crewVaultSyncs)
		}
		if !strings.Contains(logs.String(), "event=owner_handoff") || !strings.Contains(logs.String(), "role=co_owner") {
			t.Fatalf("missing owner_handoff log:\n%s", logs.String())
		}

		// Space User (cara) and Space function turn (running under disabled owner's workspace ID)
		// both keep calling Space Vault MCP and secrets through co-owner ann without leaking ann's personal items.
		f.setSession(t, "cara-chat", "cara", f.crewRoot)
		f.setSession(t, "fn-turn", "owner", f.crewRoot)
		f.setSession(t, "zed-chat", "zed", f.crewRoot)

		for _, tc := range []struct{ session, caller string }{
			{"cara-chat", "cara"},
			{"fn-turn", "owner"},
		} {
			names, overrides, _, err := f.api.scopeAgentMCP(personContext(tc.caller), tc.session, []string{"none"}, nil)
			if err != nil {
				t.Fatalf("scopeAgentMCP(%s) failed after owner disable: %v", tc.session, err)
			}
			if len(names) != 1 || vaultSelectionName(names[0]) != "vault_c-crew-linear" {
				t.Fatalf("%s got unexpected servers (must exclude co-owner personal app): %v", tc.session, names)
			}
			rawToken := strings.TrimPrefix(overrides[names[0]].Server.Headers["Authorization"], "Bearer ")
			del, err := verifyVaultDelegation(f.secretToken, rawToken)
			if err != nil || del.Person != "ann" || del.CrewVault != f.crewVault {
				t.Fatalf("%s unexpected delegation: %+v err=%v", tc.session, del, err)
			}
			if rec := f.callRuntimeMCP(rawToken); rec.Code != http.StatusOK {
				t.Fatalf("%s call to Space Vault MCP failed: %d %q", tc.session, rec.Code, rec.Body.String())
			}
		}

		// Space secrets resolve only Space secret via ann; never ann's personal secret.
		resolved, err := f.api.projectRunSecrets(context.Background(), "cara", f.crewRoot, nil)
		if err != nil {
			t.Fatalf("projectRunSecrets(cara) failed: %v", err)
		}
		if len(resolved) != 1 || resolved[0].Name != "DEPLOY_KEY" || resolved[0].Value != "space-secret-value" {
			t.Fatalf("unexpected resolved secrets: %+v", resolved)
		}

		// Stranger remains strictly refused even with custodian token.
		strangerTok := signVaultDelegation(f.secretToken, vaultDelegation{
			Person: "ann", Connector: "c-crew-linear", Session: "zed-chat", CrewVault: f.crewVault,
			Expires: time.Now().Add(time.Hour).Unix(),
		})
		if rec := f.callRuntimeMCP(strangerTok); rec.Code != http.StatusForbidden {
			t.Fatalf("stranger session allowed via custodian: %d", rec.Code)
		}
	})

	t.Run("org_admin_takes_over_when_no_co_owners_and_owner_deleted", func(t *testing.T) {
		f := newServerCrewVaultTestFixture(t)
		t.Cleanup(func() { crewVaultCustodianOverrides.Delete(f.projectID) })
		dirJSON := withMemoryUserDirectory(t, `{"users":[
			{"id":"owner","username":"owner","role":"member","products":["work","mcp-gateway"]},
			{"id":"cara","username":"cara","role":"member","products":["work","mcp-gateway"]},
			{"id":"admin1","username":"admin1","role":"admin","products":["work","mcp-gateway"]}
		]}`)
		if _, err := f.registry.AddUser("work", f.crewFolder, "cara"); err != nil {
			t.Fatal(err)
		}
		f.crewVaultApps = []map[string]any{
			{"id": "c-crew-linear", "label": "Space Linear", "provider": "linear", "status": "active"},
		}
		crewLinear := vaultRuntimeServer{
			ID: "c-crew-linear", Label: "Space Linear", Provider: "linear",
			Tools: []vaultRuntimeTool{{Name: "linear__list", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		}
		adminPersonal := vaultRuntimeServer{
			ID: "c-admin-personal", Label: "Admin Personal Gmail", Provider: "gmail",
			Tools: []vaultRuntimeTool{{Name: "gmail__list", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		}
		f.runtimeServers["admin1|"+f.crewVault] = []vaultRuntimeServer{crewLinear, adminPersonal}

		// Delete main owner from directory.
		*dirJSON = `{"users":[
			{"id":"cara","username":"cara","role":"member","products":["work","mcp-gateway"]},
			{"id":"admin1","username":"admin1","role":"admin","products":["work","mcp-gateway"]}
		]}`
		invalidateUserDirectoryCache()
		f.api.handoffDisabledOwnerCrewVaults(context.Background(), "owner", "admin1")

		custodian, role := crewVaultActiveCustodian(f.projectID)
		if custodian != "admin1" || role != "org_admin" {
			t.Fatalf("custodian = (%q, %q), want (admin1, org_admin)", custodian, role)
		}
		if owners := crewVaultOwners(f.projectID); !slices.Equal(owners, []string{"admin1"}) {
			t.Fatalf("crewVaultOwners = %v, want [admin1]", owners)
		}
		if len(f.crewVaultSyncs) == 0 || !slices.Equal(f.crewVaultSyncs[len(f.crewVaultSyncs)-1], []string{"admin1"}) {
			t.Fatalf("expected /api/admin/crew-vaults sync with [admin1], got %v", f.crewVaultSyncs)
		}
		// Org admin must NOT be silently promoted to Space co-owner.
		if coOwners := crewCoOwnersOnly(f.crewRoot); slices.Contains(coOwners, "admin1") {
			t.Fatalf("org admin was unexpectedly added to Space co-owners: %v", coOwners)
		}

		// Space User (cara) keeps calling Space Vault MCP via admin1 custodian without seeing admin1's personal app.
		f.setSession(t, "cara-chat", "cara", f.crewRoot)
		names, overrides, _, err := f.api.scopeAgentMCP(personContext("cara"), "cara-chat", []string{"none"}, nil)
		if err != nil {
			t.Fatalf("scopeAgentMCP(cara) failed after owner delete: %v", err)
		}
		if len(names) != 1 || vaultSelectionName(names[0]) != "vault_c-crew-linear" {
			t.Fatalf("cara got unexpected servers: %v", names)
		}
		rawToken := strings.TrimPrefix(overrides[names[0]].Server.Headers["Authorization"], "Bearer ")
		if rec := f.callRuntimeMCP(rawToken); rec.Code != http.StatusOK {
			t.Fatalf("cara call to Space Vault MCP via admin1 failed: %d %q", rec.Code, rec.Body.String())
		}
		// Admin personal app must be refused even with CrewVault header.
		adminPersonalTok := signVaultDelegation(f.secretToken, vaultDelegation{
			Person: "admin1", Connector: "c-admin-personal", Session: "cara-chat", CrewVault: f.crewVault,
			Expires: time.Now().Add(time.Hour).Unix(),
		})
		if rec := f.callRuntimeMCP(adminPersonalTok); rec.Code != http.StatusForbidden {
			t.Fatalf("admin personal app reached Space session: %d", rec.Code)
		}
	})
}

// TestFunctionRunAndOutwardActionAttributionLogging verifies #9151 item 3:
// Function runs and outward Vault MCP calls log actor, requested_by, and approved_by
// without leaking inputs, secret values, or chat text.
func TestFunctionRunAndOutwardActionAttributionLogging(t *testing.T) {
	f := newServerCrewVaultTestFixture(t)
	f.crewVaultApps = []map[string]any{
		{"id": "c-crew-linear", "label": "Space Linear", "provider": "linear", "status": "active"},
	}
	f.runtimeServers["owner|"+f.crewVault] = []vaultRuntimeServer{{
		ID: "c-crew-linear", Label: "Space Linear", Provider: "linear",
		Tools: []vaultRuntimeTool{{Name: "linear__list", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}}
	f.setSession(t, "fn-session-1", "owner", f.crewRoot)

	call := &crewFunctionCall{
		ID:          "fn-attr-1",
		Function:    "restart_staging",
		UserID:      "asker1",
		TargetID:    f.projectID,
		Actor:       crewFunctionActorLabel(f.projectID, "restart_staging"),
		RequestedBy: "asker1",
		ApprovedBy:  "maintainer1",
		done:        make(chan struct{}),
	}
	registerFunctionSessionAttribution("fn-session-1", call)
	t.Cleanup(func() { clearFunctionSessionAttribution("fn-session-1", call.ID) })

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	logFunctionRunEvent(call, "started", "")
	names, overrides, _, err := f.api.scopeAgentMCP(personContext("owner"), "fn-session-1", []string{"none"}, nil)
	if err != nil || len(names) != 1 {
		t.Fatalf("scopeAgentMCP(fn-session-1) = %v, %v", names, err)
	}
	rawToken := strings.TrimPrefix(overrides[names[0]].Server.Headers["Authorization"], "Bearer ")
	del, err := verifyVaultDelegation(f.secretToken, rawToken)
	if err != nil {
		t.Fatalf("verifyVaultDelegation: %v", err)
	}
	if del.Actor != call.Actor || del.RequestedBy != "asker1" || del.ApprovedBy != "maintainer1" || del.FunctionCallID != call.ID {
		t.Fatalf("delegation missing attribution: %+v", del)
	}
	if rec := f.callRuntimeMCP(rawToken); rec.Code != http.StatusOK {
		t.Fatalf("callRuntimeMCP failed: %d %q", rec.Code, rec.Body.String())
	}
	call.finish("completed", map[string]any{"secret_output": "TOP_SECRET_VALUE"}, "")

	logged := logs.String()
	for _, want := range []string{
		"[ONLINE_AGENT] event=function_run outcome=started",
		"[ONLINE_AGENT] event=function_run outcome=completed",
		"[ONLINE_AGENT] event=outward_action kind=vault_mcp",
		"actor=" + call.Actor,
		"requested_by=asker1",
		"approved_by=maintainer1",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("log missing %q:\n%s", want, logged)
		}
	}
	if strings.Contains(logged, "TOP_SECRET_VALUE") {
		t.Fatalf("log leaked function output:\n%s", logged)
	}
}
