package admin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/access"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/catalog"
	"github.com/manishiitg/coding-agent-loop/mcp-gateway/internal/store"
)

type jsonSchemaDef struct {
	Properties map[string]json.RawMessage `json:"properties"`
	Required   []string                   `json:"required"`
}

type jsonSchemaDoc struct {
	Defs map[string]jsonSchemaDef `json:"$defs"`
}

func reflectJSONFields(t reflect.Type) (fields map[string]bool) {
	fields = map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		parts := strings.Split(tag, ",")
		name := parts[0]
		if name == "" {
			name = f.Name
		}
		omitempty := false
		for _, opt := range parts[1:] {
			if opt == "omitempty" {
				omitempty = true
			}
		}
		fields[name] = !omitempty // true => required
	}
	return fields
}

func assertStructMatchesSchemaDef(t *testing.T, doc jsonSchemaDoc, goName string, goType reflect.Type, defName string) {
	t.Helper()
	def, ok := doc.Defs[defName]
	if !ok {
		t.Fatalf("missing $defs.%s in mcp-gateway-admin.schema.json", defName)
	}
	goFields := reflectJSONFields(goType)
	schemaReq := map[string]bool{}
	for _, r := range def.Required {
		schemaReq[r] = true
	}
	for name, req := range goFields {
		if _, exists := def.Properties[name]; !exists {
			t.Errorf("%s.%s missing from schema $defs.%s.properties — update apicontract/mcp_gateway_admin.go and regenerate schemas", goName, name, defName)
			continue
		}
		if req != schemaReq[name] {
			t.Errorf("%s.%s required=%v != schema $defs.%s required=%v", goName, name, req, defName, schemaReq[name])
		}
	}
	for name := range def.Properties {
		if _, exists := goFields[name]; !exists {
			t.Errorf("schema $defs.%s.%s does not exist on Go struct %s", defName, name, goName)
		}
	}
}

// TestMCPGatewayAdminWireContractsMatch verifies that mcp-gateway's admin HTTP
// structs stay 1:1 on JSON property names and required/optional semantics with
// agent_go/schemas/mcp-gateway-admin.schema.json.
func TestMCPGatewayAdminWireContractsMatch(t *testing.T) {
	schemaPath := filepath.Join("..", "..", "..", "agent_go", "schemas", "mcp-gateway-admin.schema.json")
	raw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("read %s: %v", schemaPath, err)
	}
	var doc jsonSchemaDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", schemaPath, err)
	}

	assertStructMatchesSchemaDef(t, doc, "store.User", reflect.TypeOf(store.User{}), "GatewayUser")
	assertStructMatchesSchemaDef(t, doc, "store.Group", reflect.TypeOf(store.Group{}), "GatewayGroup")
	assertStructMatchesSchemaDef(t, doc, "store.Connector", reflect.TypeOf(store.Connector{}), "GatewayConnector")
	assertStructMatchesSchemaDef(t, doc, "store.ToolSnapshot", reflect.TypeOf(store.ToolSnapshot{}), "GatewayTool")
	assertStructMatchesSchemaDef(t, doc, "store.AuditInfo", reflect.TypeOf(store.AuditInfo{}), "GatewayAuditSettings")
	assertStructMatchesSchemaDef(t, doc, "store.AuditEvent", reflect.TypeOf(store.AuditEvent{}), "GatewayAuditEvent")
	assertStructMatchesSchemaDef(t, doc, "store.UsageBucket", reflect.TypeOf(store.UsageBucket{}), "GatewayUsageBucket")
	assertStructMatchesSchemaDef(t, doc, "store.AuditSummary", reflect.TypeOf(store.AuditSummary{}), "GatewayUsageSummary")
	assertStructMatchesSchemaDef(t, doc, "catalog.Provider", reflect.TypeOf(catalog.Provider{}), "GatewayProvider")
	assertStructMatchesSchemaDef(t, doc, "store.APIKey", reflect.TypeOf(store.APIKey{}), "GatewayAPIKey")
	assertStructMatchesSchemaDef(t, doc, "access.Condition", reflect.TypeOf(access.Condition{}), "GatewayAccessCondition")
	assertStructMatchesSchemaDef(t, doc, "access.ToolRule", reflect.TypeOf(access.ToolRule{}), "GatewayAccessToolRule")
	assertStructMatchesSchemaDef(t, doc, "access.Package", reflect.TypeOf(access.Package{}), "GatewayAccessPackage")
	assertStructMatchesSchemaDef(t, doc, "admin.groupPermission", reflect.TypeOf(groupPermission{}), "GatewayGroupPermission")

	// Spot-check wire JSON encoding of nullable []byte schemas and RFC3339 timestamps.
	now := time.Date(2026, 12, 9, 5, 0, 0, 0, time.UTC)
	toolBytes, err := json.Marshal(store.ToolSnapshot{
		ConnectorID:  "conn-1",
		WorkspaceID:  "ws-1",
		UpstreamName: "list_issues",
		PublicName:   "linear__list_issues",
		InputSchema:  []byte(`{"type":"object"}`),
		OutputSchema: nil,
		Status:       "approved",
		DiscoveredAt: now,
		Version:      1,
	})
	if err != nil {
		t.Fatalf("marshal store.ToolSnapshot: %v", err)
	}
	toolJSON := string(toolBytes)
	for _, want := range []string{`"InputSchema":"eyJ0eXBlIjoib2JqZWN0In0="`, `"OutputSchema":null`, `"Annotations":null`, `"DiscoveredAt":"2026-12-09T05:00:00Z"`} {
		if !strings.Contains(toolJSON, want) {
			t.Fatalf("expected %s in ToolSnapshot JSON, got %s", want, toolJSON)
		}
	}
}
