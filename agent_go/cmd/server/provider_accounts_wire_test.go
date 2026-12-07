package server

import (
	"encoding/json"
	"reflect"
	"testing"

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
