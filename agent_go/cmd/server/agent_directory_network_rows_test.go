package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// #6845: fetchDesktopAgentNetworkRowsForConnection passes scope=local and
// network_rows=1 so remote SSH boxes do not perform a recursive network double-hop.
func TestFetchDesktopAgentNetworkRowsRequestsLocalNetworkRows(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agents": []map[string]any{
				{
					"kind": "connected_agent", "target": "agent:dev/worker-1",
					"agent_id": "a1", "name": "Worker 1", "yours": true,
				},
			},
		})
	}))
	defer srv.Close()

	conn := desktopConnection{
		ID:     "conn-local-scope",
		Name:   "remote-box",
		Server: srv.URL,
		Token:  "tok",
		User:   UserInfo{ID: "u1"},
	}
	rows, err := fetchDesktopAgentNetworkRowsForConnection(context.Background(), "u1", conn)
	if err != nil {
		t.Fatalf("fetchDesktopAgentNetworkRowsForConnection: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if gotQuery != "view=message&scope=local&network_rows=1" {
		t.Fatalf("query = %q, want %q", gotQuery, "view=message&scope=local&network_rows=1")
	}
}

// #6845: GET /api/agent-directory?view=message&scope=local&network_rows=1 omits
// crew/crew_agent rows while keeping agent: connected_agent rows intact.
func TestAgentDirectoryNetworkRowsOmitsCrewRows(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)

	owner := fixtureUserA
	projPath := f.Layout.CrewPhysical(owner, "demo-crew")
	f.put(projPath+"/product.json", `{"schema_version":1,"product":"work","id":"demo-crew-id","title":"Demo Crew","session_id":"work:project:demo-crew-id","owner_id":"`+owner+`"}`)
	f.put(projPath+"/workflow.json", `{"schema_version":1,"id":"demo-crew-id","label":"Demo Crew","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "demo-crew", OwnerID: owner, ProjectID: "demo-crew-id"}); err != nil {
		t.Fatal(err)
	}

	// Default full local directory includes the crew row.
	reqFull := httptest.NewRequest(http.MethodGet, "/api/agent-directory?view=message&scope=local", nil).WithContext(f.Ctx(owner))
	recFull := httptest.NewRecorder()
	f.API.handleAgentDirectory(recFull, reqFull)
	if recFull.Code != http.StatusOK {
		t.Fatalf("full status = %d body=%s", recFull.Code, recFull.Body.String())
	}
	var fullResp struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(recFull.Body.Bytes(), &fullResp); err != nil {
		t.Fatal(err)
	}
	hasCrewFull := false
	for _, row := range fullResp.Agents {
		if row["kind"] == "crew" {
			hasCrewFull = true
		}
	}
	if !hasCrewFull {
		t.Fatalf("expected full directory to include crew row, got %+v", fullResp.Agents)
	}

	// network_rows=1 omits crew/crew_agent rows completely.
	reqNet := httptest.NewRequest(http.MethodGet, "/api/agent-directory?view=message&scope=local&network_rows=1", nil).WithContext(f.Ctx(owner))
	recNet := httptest.NewRecorder()
	f.API.handleAgentDirectory(recNet, reqNet)
	if recNet.Code != http.StatusOK {
		t.Fatalf("network_rows status = %d body=%s", recNet.Code, recNet.Body.String())
	}
	var netResp struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(recNet.Body.Bytes(), &netResp); err != nil {
		t.Fatal(err)
	}
	for _, row := range netResp.Agents {
		if row["kind"] == "crew" || row["kind"] == "crew_agent" {
			t.Fatalf("network_rows=1 must omit crew/crew_agent rows, got %+v", row)
		}
	}
}
