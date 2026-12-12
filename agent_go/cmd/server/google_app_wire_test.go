package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestGoogleAppWireContractsMatch verifies that Platform Google App Go DTOs
// stay 1:1 on JSON tags with pkg/apicontract and round-trip cleanly.
func TestGoogleAppWireContractsMatch(t *testing.T) {
	assertWireStructFieldParity(t, "services.GoogleServiceGrant", reflect.TypeOf(services.GoogleServiceGrant{}), "apicontract.GoogleServiceGrant", reflect.TypeOf(apicontract.GoogleServiceGrant{}))
	assertWireStructFieldParity(t, "GoogleAppConnectRequest", reflect.TypeOf(GoogleAppConnectRequest{}), "apicontract.GoogleAppConnectRequest", reflect.TypeOf(apicontract.GoogleAppConnectRequest{}))

	allowRead := true
	allowWrite := false
	req := apicontract.GoogleAppConnectRequest{
		WorkspacePath: "Crew/example",
		DisplayName:   "Work Google",
		Services: []apicontract.GoogleServiceGrant{
			{Service: "drive"},
			{Service: "docs", Write: true},
		},
		AllowReadAccess:       &allowRead,
		AllowAgentWriteAccess: &allowWrite,
	}
	rawReq, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal apicontract.GoogleAppConnectRequest: %v", err)
	}
	var decodedReq GoogleAppConnectRequest
	if err := json.Unmarshal(rawReq, &decodedReq); err != nil {
		t.Fatalf("unmarshal into GoogleAppConnectRequest: %v", err)
	}
	if decodedReq.WorkspacePath != "Crew/example" || len(decodedReq.Services) != 2 || decodedReq.Services[0].Write || !decodedReq.Services[1].Write || decodedReq.AllowReadAccess == nil || !*decodedReq.AllowReadAccess || decodedReq.AllowAgentWriteAccess == nil || *decodedReq.AllowAgentWriteAccess {
		t.Fatalf("GoogleAppConnectRequest round-trip mismatch: %+v", decodedReq)
	}

	rawStatus, err := json.Marshal(apicontract.GoogleAppStatus{
		Configured:  true,
		RedirectURI: "https://example.com/api/oauth/callback",
	})
	if err != nil {
		t.Fatalf("marshal apicontract.GoogleAppStatus: %v", err)
	}
	if !strings.Contains(string(rawStatus), `"configured":true`) || !strings.Contains(string(rawStatus), `"redirect_uri":"https://example.com/api/oauth/callback"`) {
		t.Fatalf("unexpected GoogleAppStatus JSON: %s", string(rawStatus))
	}
}
