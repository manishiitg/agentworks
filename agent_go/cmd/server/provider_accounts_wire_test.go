package server

import (
	"reflect"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// TestProviderAccountsWireContractsMatch verifies that non-aliased server DTOs
// (structs carrying custom JSON marshalers, unexported process handles, or
// external llmtypes fields) remain field-and-tag-identical to apicontract.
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
}
