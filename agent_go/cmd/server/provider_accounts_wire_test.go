package server

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	llmproviders "github.com/manishiitg/multi-llm-provider-go"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// TestProviderAccountsWireContractsMatch verifies that non-aliased server DTOs
// (structs carrying custom JSON marshalers, unexported process handles, or
// external llmtypes/llmproviders fields) remain field-and-tag-identical to apicontract.
func TestProviderAccountsWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "providerAccountView", reflect.TypeOf(providerAccountView{}), "apicontract.ProviderAccountView", reflect.TypeOf(apicontract.ProviderAccountView{}))
	assertWireStructFieldParity(t, "serverAccountAvailability", reflect.TypeOf(serverAccountAvailability{}), "apicontract.ServerAccountAvailability", reflect.TypeOf(apicontract.ServerAccountAvailability{}))
	assertWireStructFieldParity(t, "UserTokenLimits", reflect.TypeOf(UserTokenLimits{}), "apicontract.UserTokenLimits", reflect.TypeOf(apicontract.UserTokenLimits{}))
	assertWireStructFieldParity(t, "modelProxySignIn", reflect.TypeOf(modelProxySignIn{}), "apicontract.ModelProxySignIn", reflect.TypeOf(apicontract.ModelProxySignIn{}))
	assertWireStructFieldParity(t, "modelProxyProgramStatus", reflect.TypeOf(modelProxyProgramStatus{}), "apicontract.MacAppLending", reflect.TypeOf(apicontract.MacAppLending{}))
	assertWireStructFieldParity(t, "serverLoginState", reflect.TypeOf(serverLoginState{}), "apicontract.ServerLoginState", reflect.TypeOf(apicontract.ServerLoginState{}))
	assertWireStructFieldParity(t, "llmtypes.AccountUsageWindow", reflect.TypeOf(llmtypes.AccountUsageWindow{}), "apicontract.AccountLimitWindow", reflect.TypeOf(apicontract.AccountLimitWindow{}))
	assertWireStructFieldParity(t, "accountLimitSnapshot", reflect.TypeOf(accountLimitSnapshot{}), "apicontract.AccountLimitSnapshot", reflect.TypeOf(apicontract.AccountLimitSnapshot{}))
	assertWireStructFieldParity(t, "accountLimitsView", reflect.TypeOf(accountLimitsView{}), "apicontract.AccountLimitsView", reflect.TypeOf(apicontract.AccountLimitsView{}))
	assertWireStructFieldParity(t, "llmtypes.ModelMetadata", reflect.TypeOf(llmtypes.ModelMetadata{}), "apicontract.ModelMetadata", reflect.TypeOf(apicontract.ModelMetadata{}))
	assertWireStructFieldParity(t, "llmproviders.CodingAgentTierModelRef", reflect.TypeOf(llmproviders.CodingAgentTierModelRef{}), "apicontract.ProviderTierModelRef", reflect.TypeOf(apicontract.ProviderTierModelRef{}))
	assertWireStructFieldParity(t, "llmproviders.CodingAgentDefaultTierModels", reflect.TypeOf(llmproviders.CodingAgentDefaultTierModels{}), "apicontract.ProviderDefaultTierModels", reflect.TypeOf(apicontract.ProviderDefaultTierModels{}))
	assertWireStructFieldParity(t, "providerManifestEntry", reflect.TypeOf(providerManifestEntry{}), "apicontract.ProviderManifestEntry", reflect.TypeOf(apicontract.ProviderManifestEntry{}))
	assertWireStructFieldParity(t, "providerManifestResponse", reflect.TypeOf(providerManifestResponse{}), "apicontract.ProviderManifestResponse", reflect.TypeOf(apicontract.ProviderManifestResponse{}))
	assertWireStructFieldParity(t, "getModelMetadataResponse", reflect.TypeOf(getModelMetadataResponse{}), "apicontract.GetModelMetadataResponse", reflect.TypeOf(apicontract.GetModelMetadataResponse{}))
	assertWireStructFieldParity(t, "byokRequestBody", reflect.TypeOf(byokRequestBody{}), "apicontract.ByokRequest", reflect.TypeOf(apicontract.ByokRequest{}))

	available := true
	manifest := providerManifestResponse{
		Providers: []providerManifestEntry{{
			ID:                 "claude-code",
			DisplayName:        "Claude Code",
			Description:        "CLI coding agent",
			Kind:               "local_cli",
			IntegrationKind:    "coding_agent",
			ModelSelectionMode: "fixed_tier",
			AuthDescription:    "Sign in",
			RuntimeAvailable:   &available,
			UpdateStatus:       "supported",
			AuthConfigured:     true,
			Usable:             true,
			DefaultModelID:     "claude-sonnet-4-6",
			DefaultTierModels: &llmproviders.CodingAgentDefaultTierModels{
				Main:   llmproviders.CodingAgentTierModelRef{Provider: "claude-code", ModelID: "claude-sonnet-4-6"},
				High:   llmproviders.CodingAgentTierModelRef{Provider: "claude-code", ModelID: "claude-opus-4-6"},
				Medium: llmproviders.CodingAgentTierModelRef{Provider: "claude-code", ModelID: "claude-sonnet-4-6"},
				Low:    llmproviders.CodingAgentTierModelRef{Provider: "claude-code", ModelID: "claude-haiku-4-5"},
			},
			Models: []*llmtypes.ModelMetadata{{
				ModelID:            "claude-sonnet-4-6",
				ModelName:          "Sonnet 4.6",
				ContextWindow:      200000,
				Provider:           "claude-code",
				ThinkingLevels:     []string{},
				ModelSelectionMode: "fixed_tier",
			}},
			Capabilities: []string{"streaming"},
		}},
		IntegrationKinds: map[string]integrationKindInfo{
			"coding_agent": {Label: "Coding Agent", Description: "CLI agent"},
		},
		ProviderOrder:     []string{"claude-code"},
		RuntimeSearchDirs: []string{"/usr/local/bin"},
	}

	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal providerManifestResponse: %v", err)
	}
	var decoded apicontract.ProviderManifestResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal ProviderManifestResponse: %v", err)
	}
	if len(decoded.Providers) != 1 || decoded.Providers[0].Kind != apicontract.ProviderKindLocalCLI || decoded.Providers[0].UpdateStatus != apicontract.CLIUpdateStatusSupported || len(decoded.Providers[0].Models) != 1 || decoded.Providers[0].DefaultTierModels == nil || decoded.Providers[0].DefaultTierModels.High.ModelID != "claude-opus-4-6" || len(decoded.RuntimeSearchDirs) != 1 || decoded.RuntimeSearchDirs[0] != "/usr/local/bin" {
		t.Fatalf("round-trip mismatch: %+v", decoded)
	}
}

// Protects last_worked_at persistence and health derivation for local and synced company accounts (#6410).
func TestFillProviderAccountHealthAndLastWorked(t *testing.T) {
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	accountSignIns.Lock()
	accountSignIns.loadedFrom = ""
	accountSignIns.Unlock()
	t.Cleanup(func() {
		accountSignIns.Lock()
		accountSignIns.loadedFrom = ""
		accountSignIns.Unlock()
	})

	workedAt := time.Now().UTC().Add(-5 * time.Minute).Truncate(time.Second)
	accountSignIns.record("claude-code", "global:claude-code", false, "", workedAt)
	accountSignIns.record("codex-cli", "global:codex-cli", true, "expired", workedAt)

	remoteWorked := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	setSyncedAccountHealth("srv-1", "claude-code", false, "ready", &remoteWorked)

	yes := true
	views := []providerAccountView{
		{ProviderConnection: ProviderConnection{ID: "global:claude-code", Provider: "claude-code"}, Configured: &yes},
		{ProviderConnection: ProviderConnection{ID: "global:codex-cli", Provider: "codex-cli"}, Configured: &yes},
		{ProviderConnection: ProviderConnection{ID: "mirror-1", Provider: "claude-code", ViaConnection: "srv-1"}, Configured: &yes},
	}
	fillProviderAccountHealth(views)

	if views[0].Health != "ready" || views[0].LastWorkedAt == nil || !views[0].LastWorkedAt.Equal(workedAt) {
		t.Fatalf("local working account: health=%q last_worked_at=%v", views[0].Health, views[0].LastWorkedAt)
	}
	if views[1].Health != "sign_in_needed" {
		t.Fatalf("broken account: health=%q, want sign_in_needed", views[1].Health)
	}
	if views[2].Health != "ready" || views[2].LastWorkedAt == nil || !views[2].LastWorkedAt.Equal(remoteWorked) {
		t.Fatalf("synced company account: health=%q last_worked_at=%v", views[2].Health, views[2].LastWorkedAt)
	}
}
