package server

import (
	"reflect"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestChatEnvelopeWireContractsMatch ensures the server's SSE and event-polling
// envelope structs stay 1:1 in JSON tags and omitempty semantics with their
// pure apicontract schema envelopes.
func TestChatEnvelopeWireContractsMatch(t *testing.T) {
	assertJSONFieldParity(t, "sseEventMessage", reflect.TypeOf(sseEventMessage{}), "apicontract.SSEEventEnvelope", reflect.TypeOf(apicontract.SSEEventEnvelope{}))
	assertJSONFieldParity(t, "GetEventsResponse", reflect.TypeOf(GetEventsResponse{}), "apicontract.GetEventsEnvelope", reflect.TypeOf(apicontract.GetEventsEnvelope{}))
}

func assertJSONFieldParity(t *testing.T, serverName string, serverType reflect.Type, wireName string, wireType reflect.Type) {
	t.Helper()
	serverFields := jsonFieldTags(serverType)
	wireFields := jsonFieldTags(wireType)
	for name, serverTag := range serverFields {
		wireTag, ok := wireFields[name]
		if !ok {
			t.Errorf("%s.%s (json:%q) missing from %s — add it and regenerate schemas", serverName, name, serverTag, wireName)
			continue
		}
		if serverTag != wireTag {
			t.Errorf("%s.%s json tag %q != %s json tag %q", serverName, name, serverTag, wireName, wireTag)
		}
	}
	for name, wireTag := range wireFields {
		if _, ok := serverFields[name]; !ok {
			t.Errorf("%s.%s (json:%q) not present on %s", wireName, name, wireTag, serverName)
		}
	}
}
