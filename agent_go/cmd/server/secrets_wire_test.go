package server

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// TestSecretsWireContractsMatch pins the secrets and company-keys endpoints to
// pkg/apicontract. Listing shapes carry names only, never a value; nullable
// fields still go out as null; and the body the browser sends to save a
// project key decodes into the server's request type.
func TestSecretsWireContractsMatch(t *testing.T) {
	// Secret rule: list and status shapes never carry a value or ciphertext.
	for _, typ := range []reflect.Type{
		reflect.TypeOf(apicontract.GlobalSecretEntry{}),
		reflect.TypeOf(apicontract.SecretSourceRow{}),
		reflect.TypeOf(apicontract.SecretSources{}),
		reflect.TypeOf(apicontract.CompanyKeys{}),
		reflect.TypeOf(apicontract.CompanyKeyItem{}),
		reflect.TypeOf(apicontract.CompanyKeyTarget{}),
		reflect.TypeOf(apicontract.CompanyKeyNotice{}),
		reflect.TypeOf(apicontract.CompanyKeyMoveRow{}),
	} {
		for i := 0; i < typ.NumField(); i++ {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			if name == "value" || name == "encrypted" || name == "encrypted_value" {
				t.Errorf("%s.%s exposes a secret value on a listing", typ.Name(), typ.Field(i).Name)
			}
		}
	}

	raw, err := json.Marshal(unavailableSecretSources())
	if err != nil {
		t.Fatalf("marshal secret sources: %v", err)
	}
	var sources apicontract.SecretSources
	if err := json.Unmarshal(raw, &sources); err != nil {
		t.Fatalf("unmarshal secret sources: %v", err)
	}
	if !slices.Contains([]string{"available", "partial", "unavailable"}, sources.Status) || sources.Warnings == nil || sources.Secrets == nil {
		t.Fatalf("secret sources lost status or lists: %s", raw)
	}

	row, _ := json.Marshal(secretSourceRow{Name: "VLT_x_TOKEN", DisplayName: "TOKEN", ConfiguredSource: "vault"})
	if !strings.Contains(string(row), `"vault_available":null`) || !strings.Contains(string(row), `"configured_source":"vault"`) {
		t.Fatalf("secret source row lost nullable vault_available or configured_source: %s", row)
	}
	move, _ := json.Marshal(companyKeyMoveRow{Name: "API_KEY"})
	if !strings.Contains(string(move), `"groups":null`) {
		t.Fatalf("company key move row lost nullable groups: %s", move)
	}

	// Same body the browser's storeWorkflowSecret sends.
	var store storeSecretRequest
	if err := json.Unmarshal([]byte(`{"workspace_path":"Chats/project","name":"TOKEN","encrypted_value":"abc"}`), &store); err != nil {
		t.Fatalf("decode store body: %v", err)
	}
	if store.WorkspacePath != "Chats/project" || store.Name != "TOKEN" || store.EncryptedValue != "abc" {
		t.Fatalf("store body round-trip mismatch: %+v", store)
	}
	moved, _ := json.Marshal(apicontract.CompanyKeysMoveResponse{Moved: 2, LeftOut: 1})
	if string(moved) != `{"moved":2,"left_out":1}` {
		t.Fatalf("company keys move response changed shape: %s", moved)
	}
}
