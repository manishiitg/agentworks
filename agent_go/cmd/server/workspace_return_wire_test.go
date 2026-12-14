package server

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

func schemaEnumValues(t *testing.T, typ reflect.Type, field string) []string {
	t.Helper()
	f, ok := typ.FieldByName(field)
	if !ok {
		t.Fatalf("%s has no field %s", typ.Name(), field)
	}
	var values []string
	for _, part := range strings.Split(f.Tag.Get("jsonschema"), ",") {
		if v, ok := strings.CutPrefix(part, "enum="); ok {
			values = append(values, v)
		}
	}
	if len(values) == 0 {
		t.Fatalf("%s.%s has no schema enum", typ.Name(), field)
	}
	return values
}

// TestWorkspaceReturnWireContractsMatch pins /api/workspace-state to
// pkg/apicontract: the schema enums are exactly what the server accepts, the
// strict PUT decoder takes the body the browser sends, and an empty state
// still sends "last":null and "recent":[].
func TestWorkspaceReturnWireContractsMatch(t *testing.T) {
	layout := func() *workspaceLayout {
		return &workspaceLayout{ChatOpen: true, PanelOpen: true, SplitRatio: 0.5, NavigationMode: "fixed"}
	}
	accepts := func(name string, d workspaceDestination) {
		t.Helper()
		if !validWorkspaceDestination(&d) {
			t.Errorf("server refuses schema value %s: %+v", name, d)
		}
	}
	destType := reflect.TypeOf(apicontract.WorkspaceDestination{})
	layoutType := reflect.TypeOf(apicontract.WorkspaceLayout{})
	chatType := reflect.TypeOf(apicontract.WorkspaceChat{})
	for _, v := range schemaEnumValues(t, destType, "Surface") {
		accepts("surface="+v, workspaceDestination{Surface: v})
	}
	for _, v := range schemaEnumValues(t, layoutType, "NavigationMode") {
		l := layout()
		l.NavigationMode = v
		accepts("navigation_mode="+v, workspaceDestination{Surface: "work", Layout: l})
	}
	for _, v := range schemaEnumValues(t, layoutType, "PreviewDevice") {
		l := layout()
		l.PreviewDevice = v
		accepts("preview_device="+v, workspaceDestination{Surface: "work", Layout: l})
	}
	for _, v := range schemaEnumValues(t, layoutType, "FocusedPane") {
		l := layout()
		l.FocusedPane = v
		accepts("focused_pane="+v, workspaceDestination{Surface: "work", Layout: l})
	}
	for _, v := range schemaEnumValues(t, chatType, "ViewMode") {
		accepts("view_mode="+v, workspaceDestination{Surface: "work", Chat: &workspaceChat{ViewMode: v}})
	}
	for _, v := range schemaEnumValues(t, chatType, "WorkshopMode") {
		accepts("workshop_mode="+v, workspaceDestination{Surface: "work", Chat: &workspaceChat{WorkshopMode: v}})
	}
	if validWorkspaceDestination(&workspaceDestination{Surface: "not-a-product"}) {
		t.Error("server accepts a surface outside the schema enum")
	}

	// Same body shape the browser's workspaceStateApi.save sends.
	body := `{"version":1,"revision":3,"last":{"surface":"work","id":"project-1","view":"files","session_id":"chat-1","chat":{"name":"Chat","view_mode":"tree"},"layout":{"chat_open":true,"panel_open":false,"split_ratio":0.4,"navigation_mode":"auto-hide","focused_pane":"chat"}}}`
	decoder := json.NewDecoder(bytes.NewBufferString(body))
	decoder.DisallowUnknownFields()
	var incoming apicontract.WorkspaceReturnSaveRequest
	if err := decoder.Decode(&incoming); err != nil {
		t.Fatalf("strict decode of save body: %v", err)
	}
	if incoming.Version != 1 || incoming.Revision != 3 || incoming.Last == nil || !validWorkspaceDestination(incoming.Last) {
		t.Fatalf("save body round-trip mismatch: %+v", incoming)
	}

	raw, err := json.Marshal(workspaceReturnState{Version: 1, Recent: []workspaceDestination{}})
	if err != nil {
		t.Fatalf("marshal empty state: %v", err)
	}
	if got := string(raw); !strings.Contains(got, `"last":null`) || !strings.Contains(got, `"recent":[]`) {
		t.Fatalf("empty state lost nullable last or recent list: %s", got)
	}
}
