package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
)

func TestCrewLinkedMachinesParseTarget(t *testing.T) {
	side, scope, proj, ok := parseLinkedMachineTarget("machine:ssh:conn123:proj456")
	if !ok || side != "ssh" || scope != "conn123" || proj != "proj456" {
		t.Fatalf("valid ssh target failed: side=%q scope=%q proj=%q ok=%v", side, scope, proj, ok)
	}
	side, scope, proj, ok = parseLinkedMachineTarget("machine:device:dev-abc:mac-proj")
	if !ok || side != "device" || scope != "dev-abc" || proj != "mac-proj" {
		t.Fatalf("valid device target failed: side=%q scope=%q proj=%q ok=%v", side, scope, proj, ok)
	}
	for _, bad := range []string{
		"",
		"Crew/alpha",
		"machine:other:a:b",
		"machine:ssh::proj",
		"machine:ssh:conn:",
		"machine:ssh:conn:a:b",
		"machine:ssh:conn:../etc",
		"machine:device:dev with space:proj",
	} {
		if _, _, _, ok := parseLinkedMachineTarget(bad); ok {
			t.Fatalf("expected invalid machine target %q to be rejected", bad)
		}
	}
}

func TestCrewLinkedMachinesSSHReachAndBidirectionalLink(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	resetDesktopAgentNetworkCacheForTest()

	owner := fixtureUserA
	macProjPath := f.Layout.CrewPhysical(owner, "mac-main")
	f.put(macProjPath+"/product.json", `{"schema_version":1,"product":"work","id":"mac-proj-1","title":"Mac Main","session_id":"work:project:mac-proj-1","owner_id":"`+owner+`"}`)
	f.put(macProjPath+"/workflow.json", `{"schema_version":1,"id":"mac-proj-1","label":"Mac Main","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "mac-main", OwnerID: owner, ProjectID: "mac-proj-1"}); err != nil {
		t.Fatal(err)
	}

	sockDir, err := os.MkdirTemp("", "aw-linked-ssh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "agent.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		mu             sync.Mutex
		linkBackCalls  []map[string]any
		unlinkBackPath string
	)
	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ssh-link-jwt" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"workspaces": []map[string]any{
				{"id": "remote-demo", "name": "Demo App", "workspace_path": "Crew/demo-app", "owner_name": "dev"},
				{"id": "remote-other", "name": "Other App", "workspace_path": "Crew/other-app", "owner_name": "dev"},
			},
		})
	})
	remoteMux.HandleFunc("/api/agent-directory", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ssh-link-jwt" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agents": []map[string]any{
				{
					"kind": "connected_agent", "target": "agent:dev/chat-11111111111111111111111111111111",
					"agent_id": "", "yours": true, "crew_id": "remote-demo", "crew_name": "Demo App",
					"chat_id": "remote-demo:chat:worker-a", "name": "Worker A",
				},
				{
					"kind": "connected_agent", "target": "agent:dev/chat-22222222222222222222222222222222",
					"agent_id": "", "yours": true, "crew_id": "remote-demo", "crew_name": "Demo App",
					"chat_id": "remote-demo:chat:worker-b", "name": "Worker B",
				},
				{
					"kind": "connected_agent", "target": "agent:dev/chat-33333333333333333333333333333333",
					"agent_id": "", "yours": true, "crew_id": "remote-other", "crew_name": "Other App",
					"chat_id": "remote-other:chat:secret", "name": "Unlinked Worker",
				},
			},
		})
	})
	remoteMux.HandleFunc("/api/crews/remote-demo/linked-projects", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ssh-link-jwt" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			linkBackCalls = append(linkBackCalls, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return
		}
		if r.Method == http.MethodDelete {
			unlinkBackPath = r.URL.Query().Get("workspace_path")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	srv := &http.Server{Handler: remoteMux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	connID := "aabbccdd11223344aabbccdd11223344"
	conn := desktopConnection{
		ID:     connID,
		Name:   "devbox",
		Server: "ssh://dev@example.com",
		Kind:   desktopConnectionKindSSH,
		SSH:    &desktopSSHConfig{Target: "dev@example.com"},
		User:   UserInfo{ID: owner, Username: "dev"},
	}
	if err := writeDesktopConnections(owner, []desktopConnection{conn}); err != nil {
		t.Fatal(err)
	}
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		localSock:    sockPath,
		sessionToken: "ssh-link-jwt",
		state:        "online",
		readyCh:      make(chan struct{}),
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
		resetDesktopAgentNetworkCacheForTest()
	})

	ctx := f.Ctx(owner)

	// 1. Network rows use friendly machine name (never raw ssh://...) and preserve unregistered SSH Crew tabs.
	netRows, err := fetchDesktopAgentNetworkRowsForConnection(ctx, owner, conn)
	if err != nil {
		t.Fatalf("fetchDesktopAgentNetworkRowsForConnection: %v", err)
	}
	if len(netRows) != 3 {
		t.Fatalf("got %d network rows, want 3", len(netRows))
	}
	if got := stringField(netRows[0]["network"]); got != "devbox" {
		t.Fatalf("network label = %q, want devbox", got)
	}
	if got := stringField(netRows[0]["connection_kind"]); got != desktopConnectionKindSSH {
		t.Fatalf("connection_kind = %q, want ssh", got)
	}

	// 2. Before linking, crewReach drops all SSH agents (even if an SSH row shares the local project's crew_id).
	reach, err := crewReachFrom(ctx, macProjPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range netRows {
		if reach.keepsRow(row, nil, nil, nil) {
			t.Fatalf("unlinked SSH row %v should be hidden by crewReach", row["target"])
		}
	}
	collidingRow := map[string]any{
		"kind": "connected_agent", "target": "network:" + connID + ":agent:dev/chat-99999999999999999999999999999999",
		"yours": true, "crew_id": "mac-proj-1", "connection_kind": desktopConnectionKindSSH,
	}
	if reach.keepsRow(collidingRow, nil, nil, nil) {
		t.Fatal("unlinked SSH row with colliding project ID must stay hidden")
	}

	// 3. Link remote-demo with specific agent Worker A; verify automatic link-back to SSH machine.
	targetRef := formatLinkedMachineTarget(linkedMachineSideSSH, connID, "remote-demo")
	item, already, err := saveLinkedMachineProject(ctx, owner, "mac-proj-1", macProjPath, targetRef, linkedMachineSaveMeta{}, []string{"remote-demo:chat:worker-a"}, false)
	if err != nil || already {
		t.Fatalf("saveLinkedMachineProject: item=%+v already=%v err=%v", item, already, err)
	}
	if !item.LinkedBack {
		t.Fatal("expected LinkedBack=true after SSH link-back succeeded")
	}
	mu.Lock()
	if len(linkBackCalls) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 link-back call on SSH machine, got %d", len(linkBackCalls))
	}
	expectedBackTarget := formatLinkedMachineTarget(linkedMachineSideDevice, desktopMachineID(), "mac-proj-1")
	if got := stringField(linkBackCalls[0]["workspace_path"]); got != expectedBackTarget {
		mu.Unlock()
		t.Fatalf("link-back workspace_path = %q, want %q", got, expectedBackTarget)
	}
	mu.Unlock()

	// 4. Scoped reach admits ONLY Worker A, not Worker B or Unlinked Worker.
	reach, err = crewReachFrom(ctx, macProjPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reach.keepsRow(netRows[0], nil, nil, nil) {
		t.Fatal("linked SSH Worker A should be admitted")
	}
	if reach.keepsRow(netRows[1], nil, nil, nil) {
		t.Fatal("unselected SSH Worker B must stay hidden")
	}
	if reach.keepsRow(netRows[2], nil, nil, nil) {
		t.Fatal("unlinked SSH project remote-other must stay hidden")
	}

	// 5. buildLinkedProjectsResponse includes Demo App in linked_projects and Other App in available_projects.
	resp, err := buildLinkedProjectsResponse(ctx, f.API, owner, "mac-proj-1", macProjPath, true)
	if err != nil {
		t.Fatal(err)
	}
	foundLinked, foundAvail := false, false
	for _, lp := range resp.LinkedProjects {
		if lp.WorkspacePath == targetRef {
			foundLinked = true
			if lp.MachineName != "devbox" || lp.AgentMode != "specific" || lp.AgentCount != 2 || len(lp.SelectedAgentNames) != 1 || lp.SelectedAgentNames[0] != "Worker A" {
				t.Fatalf("unexpected linked SSH item: %+v", lp)
			}
		}
	}
	for _, ap := range resp.AvailableProjects {
		if ap.WorkspacePath == formatLinkedMachineTarget(linkedMachineSideSSH, connID, "remote-other") {
			foundAvail = true
			if ap.MachineName != "devbox" {
				t.Fatalf("unexpected available SSH item: %+v", ap)
			}
		}
	}
	if !foundLinked || !foundAvail {
		t.Fatalf("expected linked=%v avail=%v in response: %+v", foundLinked, foundAvail, resp)
	}

	// 6. Switching to All agents admits both Worker A and Worker B, still blocking remote-other.
	if _, _, err := saveLinkedMachineProject(ctx, owner, "mac-proj-1", macProjPath, targetRef, linkedMachineSaveMeta{}, nil, false); err != nil {
		t.Fatal(err)
	}
	reach, err = crewReachFrom(ctx, macProjPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reach.keepsRow(netRows[0], nil, nil, nil) || !reach.keepsRow(netRows[1], nil, nil, nil) {
		t.Fatal("all-agents link should admit both Worker A and Worker B")
	}
	if reach.keepsRow(netRows[2], nil, nil, nil) {
		t.Fatal("unlinked SSH project remote-other must stay hidden")
	}

	// 7. Disconnecting the SSH machine revokes reach fail-closed while keeping the link removable in UI.
	if err := writeDesktopConnections(owner, nil); err != nil {
		t.Fatal(err)
	}
	reach, err = crewReachFrom(ctx, macProjPath)
	if err != nil {
		t.Fatal(err)
	}
	if reach.keepsRow(netRows[0], nil, nil, nil) {
		t.Fatal("removed SSH connection must fail closed in crewReach")
	}
	offlineResp, err := buildLinkedProjectsResponse(ctx, f.API, owner, "mac-proj-1", macProjPath, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(offlineResp.LinkedProjects) != 1 || !offlineResp.LinkedProjects[0].MachineOffline {
		t.Fatalf("expected offline linked SSH project to remain visible for removal: %+v", offlineResp.LinkedProjects)
	}

	// 8. Re-add connection and unlink: removes from Mac and calls unlink-back on SSH machine.
	if err := writeDesktopConnections(owner, []desktopConnection{conn}); err != nil {
		t.Fatal(err)
	}
	removed, err := removeLinkedMachineProject(ctx, owner, "mac-proj-1", macProjPath, targetRef, false)
	if err != nil || !removed {
		t.Fatalf("removeLinkedMachineProject: removed=%v err=%v", removed, err)
	}
	mu.Lock()
	gotUnlink := unlinkBackPath
	mu.Unlock()
	if gotUnlink != expectedBackTarget {
		t.Fatalf("unlink-back workspace_path = %q, want %q", gotUnlink, expectedBackTarget)
	}
}

func TestCrewLinkedMachinesDeviceReachOnSSHHost(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)

	owner := fixtureUserA
	sshProjPath := f.Layout.CrewPhysical(owner, "ssh-demo")
	f.put(sshProjPath+"/product.json", `{"schema_version":1,"product":"work","id":"ssh-demo","title":"SSH Demo","session_id":"work:project:ssh-demo","owner_id":"`+owner+`"}`)
	f.put(sshProjPath+"/workflow.json", `{"schema_version":1,"id":"ssh-demo","label":"SSH Demo","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "ssh-demo", OwnerID: owner, ProjectID: "ssh-demo"}); err != nil {
		t.Fatal(err)
	}

	const macDevice = "mac-device-remote-1"
	agent1 := namedMessageAgent{
		ID: "agent-mac-1", UserID: owner, Name: "app-11111111", Label: "Mac Worker 1", CreatedAt: time.Now().UTC(),
		Attachment: &namedAgentAttachment{
			ID: "attach-1", DeliveryRoute: appAgentDeliveryRoute, Provider: "agentworks",
			DeviceID: macDevice, SessionID: "conv-1",
			RuntimeInfo: &agentRuntimeInfo{ChatOpen: true, CrewID: "mac-proj-1", CrewName: "Mac Project", TeamTab: "tab-1"},
		},
	}
	agent2 := namedMessageAgent{
		ID: "agent-mac-2", UserID: owner, Name: "app-22222222", Label: "Mac Worker 2", CreatedAt: time.Now().UTC(),
		Attachment: &namedAgentAttachment{
			ID: "attach-2", DeliveryRoute: appAgentDeliveryRoute, Provider: "agentworks",
			DeviceID: macDevice, SessionID: "conv-2",
			RuntimeInfo: &agentRuntimeInfo{ChatOpen: true, CrewID: "mac-proj-1", CrewName: "Mac Project", TeamTab: "tab-2"},
		},
	}
	agentOtherProj := namedMessageAgent{
		ID: "agent-mac-other", UserID: owner, Name: "app-33333333", Label: "Other Mac Project", CreatedAt: time.Now().UTC(),
		Attachment: &namedAgentAttachment{
			ID: "attach-3", DeliveryRoute: appAgentDeliveryRoute, Provider: "agentworks",
			DeviceID: macDevice, SessionID: "conv-3",
			RuntimeInfo: &agentRuntimeInfo{ChatOpen: true, CrewID: "ssh-demo", CrewName: "Colliding Name", TeamTab: macDefaultTab},
		},
	}
	agentMessageMu.Lock()
	store, err := readAgentMessageStore(t.Context())
	if err == nil {
		store.Agents = append(store.Agents, agent1, agent2, agentOtherProj)
		err = saveAgentMessageStore(t.Context(), store)
	}
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	ctx := f.Ctx(owner)
	namedMap := map[string]namedMessageAgent{
		agent1.ID:         agent1,
		agent2.ID:         agent2,
		agentOtherProj.ID: agentOtherProj,
	}
	row1 := map[string]any{"kind": "connected_agent", "yours": true, "agent_id": agent1.ID, "agent_name": agent1.Name, "target": "agent:" + agent1.Name, "device_id": macDevice, "crew_id": "mac-proj-1", "device_tab": "tab-1", "conversation_id": "conv-1"}
	row2 := map[string]any{"kind": "connected_agent", "yours": true, "agent_id": agent2.ID, "agent_name": agent2.Name, "target": "agent:" + agent2.Name, "device_id": macDevice, "crew_id": "mac-proj-1", "device_tab": "tab-2", "conversation_id": "conv-2"}
	rowColliding := map[string]any{"kind": "connected_agent", "yours": true, "agent_id": agentOtherProj.ID, "agent_name": agentOtherProj.Name, "target": "agent:" + agentOtherProj.Name, "device_id": macDevice, "crew_id": "ssh-demo", "device_tab": macDefaultTab, "conversation_id": "conv-3"}

	// Unlinked: all remote Mac chats (including colliding project ID) are refused in keepsRow and allowsTarget.
	reach, err := crewReachFrom(ctx, sshProjPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, row := range map[string]map[string]any{"row1": row1, "row2": row2, "colliding": rowColliding} {
		if reach.keepsRow(row, namedMap, nil, nil) {
			t.Fatalf("unlinked %s must be hidden", name)
		}
	}
	if reach.allowsTarget(ctx, owner, triggerTarget{NamedAgentID: agent1.ID}, "") {
		t.Fatal("unlinked Mac agent1 must be refused by allowsTarget")
	}
	if reach.allowsTarget(ctx, owner, triggerTarget{NamedAgentID: agentOtherProj.ID}, "") {
		t.Fatal("unlinked colliding Mac agent must be refused by allowsTarget")
	}

	// Link mac-proj-1 with specific Mac tab key "mac-proj-1:chat:tab-1".
	targetRef := formatLinkedMachineTarget(linkedMachineSideDevice, macDevice, "mac-proj-1")
	if _, _, err := saveLinkedMachineProject(ctx, owner, "ssh-demo", sshProjPath, targetRef, linkedMachineSaveMeta{MachineName: "My Mac", ProjectName: "Mac Project"}, []string{"mac-proj-1:chat:tab-1"}, false); err != nil {
		t.Fatal(err)
	}
	reach, err = crewReachFrom(ctx, sshProjPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reach.keepsRow(row1, namedMap, nil, nil) || !reach.allowsTarget(ctx, owner, triggerTarget{NamedAgentID: agent1.ID}, "") {
		t.Fatal("selected Mac Worker 1 should be admitted in keepsRow and allowsTarget")
	}
	if reach.keepsRow(row2, namedMap, nil, nil) || reach.allowsTarget(ctx, owner, triggerTarget{NamedAgentID: agent2.ID}, "") {
		t.Fatal("unselected Mac Worker 2 must be refused")
	}
	if reach.keepsRow(rowColliding, namedMap, nil, nil) {
		t.Fatal("unlinked colliding Mac project must stay refused")
	}

	// Verify linked_projects HTTP handler round-trip shows the linked Mac project with agent summary.
	router := mux.NewRouter()
	router.HandleFunc("/api/crews/{project}/linked-projects", f.API.handleCrewLinkedProjects).Methods("GET", "POST", "DELETE")
	req := httptest.NewRequest(http.MethodGet, "/api/crews/ssh-demo/linked-projects", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET linked-projects status = %d body=%s", rec.Code, rec.Body.String())
	}
	var gotResp crewLinkedProjectsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &gotResp); err != nil {
		t.Fatal(err)
	}
	if len(gotResp.LinkedProjects) != 1 || gotResp.LinkedProjects[0].DeviceID != macDevice || gotResp.LinkedProjects[0].AgentCount != 2 || len(gotResp.LinkedProjects[0].SelectedAgentNames) != 1 || gotResp.LinkedProjects[0].SelectedAgentNames[0] != "Mac Worker 1" {
		t.Fatalf("unexpected SSH linked-projects response: %+v", gotResp.LinkedProjects)
	}

	// Switch to all agents via POST and verify both Mac workers are now admitted.
	body, _ := json.Marshal(map[string]any{"workspace_path": targetRef, "machine_name": "My Mac", "project_name": "Mac Project", "agents": []string{}})
	postReq := httptest.NewRequest(http.MethodPost, "/api/crews/ssh-demo/linked-projects", bytes.NewReader(body)).WithContext(ctx)
	postRec := httptest.NewRecorder()
	router.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST linked-projects status = %d body=%s", postRec.Code, postRec.Body.String())
	}
	reach, err = crewReachFrom(ctx, sshProjPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reach.allowsTarget(ctx, owner, triggerTarget{NamedAgentID: agent1.ID}, "") || !reach.allowsTarget(ctx, owner, triggerTarget{NamedAgentID: agent2.ID}, "") {
		t.Fatal("all-agents device link should admit both Mac workers")
	}

	// #7028: the machine's agents couldn't see the Team of the Mac project they belong to: it named itself as the Team,
	// and its teammates' agents were left out. The Mac's link now says which Team that is, and saying nothing keeps it.
	teammate := map[string]any{"kind": "connected_agent", "team_project_id": "team-1", "yours": false, "target": "agent:teammate/chat-1"}
	if reach.keepsRow(teammate, namedMap, nil, nil) {
		t.Fatal("a teammate's agent should need the link's Team")
	}
	team := &linkedMachineTeam{ID: "team-1", Server: "https://company.example.com"}
	for _, sent := range []*linkedMachineTeam{team, nil} {
		if _, _, err := saveLinkedMachineProject(ctx, owner, "ssh-demo", sshProjPath, targetRef, linkedMachineSaveMeta{MachineName: "My Mac", ProjectName: "Mac Project", Team: sent}, nil, true); err != nil {
			t.Fatal(err)
		}
		if reach, err = crewReachFrom(ctx, sshProjPath); err != nil || !reach.keepsRow(teammate, namedMap, nil, nil) {
			t.Fatalf("the Team's agents should be listed: %v", err)
		}
	}
	if _, _, err := machineProjectTeam(ctx, owner, "ssh-demo", sshProjPath); err == nil || !strings.Contains(err.Error(), "company.example.com") {
		t.Fatalf("a machine not signed in to the Team's server should say which one: %v", err)
	}
}

func TestDesktopAgentBridgeSessionSSHEventStream(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)

	owner := GetDefaultUserID()
	sockDir, err := os.MkdirTemp("", "aw-bridge-ssh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "agent.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	streamConnected := make(chan string, 1)
	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/external/v1/agents/app", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ssh-sse-jwt" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": []any{}})
	})
	remoteMux.HandleFunc("/api/external/v1/agents/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ssh-sse-jwt" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"connected\"}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case streamConnected <- r.URL.Query().Get("device_id"):
		default:
		}
		<-r.Context().Done()
	})
	srv := &http.Server{Handler: remoteMux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	connID := "55667788aabbccdd55667788aabbccdd"
	conn := desktopConnection{
		ID:     connID,
		Name:   "devbox",
		Server: "ssh://dev@example.com",
		Kind:   desktopConnectionKindSSH,
		SSH:    &desktopSSHConfig{Target: "dev@example.com"},
		User:   UserInfo{ID: owner, Username: "dev"},
	}
	if err := writeDesktopConnections(owner, []desktopConnection{conn}); err != nil {
		t.Fatal(err)
	}
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		localSock:    sockPath,
		sessionToken: "ssh-sse-jwt",
		state:        "online",
		readyCh:      make(chan struct{}),
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
	})

	sessionCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- f.API.desktopAgentBridgeSession(sessionCtx, connID)
	}()

	select {
	case gotDevice := <-streamConnected:
		if strings.TrimSpace(gotDevice) == "" {
			t.Fatal("expected non-empty device_id on SSH SSE stream")
		}
		cancel()
	case err := <-done:
		t.Fatalf("desktopAgentBridgeSession exited before SSE stream connected: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for SSH AgentBridge SSE stream to connect")
	}
	<-done
}

// Another company's SSH machine was offered for a project's new agent (#6730): it would run on that company's AI accounts.
func TestSSHMachineOfAnotherCompanyIsNotOffered(t *testing.T) {
	on := func(servers ...string) (out []desktopConnection) {
		for _, server := range servers {
			out = append(out, desktopConnection{Server: server})
		}
		return out
	}
	for name, c := range map[string]struct {
		project string
		machine []desktopConnection
		want    bool
	}{
		"same company":              {"https://one.example.com", on("https://One.example.com/"), true},
		"another company":           {"https://one.example.com", on("https://two.example.com"), false},
		"machine with no company":   {"https://one.example.com", nil, true},
		"project not on any server": {"", on("https://two.example.com"), true},
	} {
		if got := sameCompanyMachine(c.project, c.machine); got != c.want {
			t.Errorf("%s: offered=%t, want %t", name, got, c.want)
		}
	}
}

// #6834: GET /api/crews/{project}/linked-projects?saved_only=1 returns saved SSH
// machine links from disk without live SSH or agent-directory fan-out.
func TestCrewLinkedProjectsSavedOnlySkipsSSHFanout(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	resetDesktopAgentNetworkCacheForTest()

	owner := fixtureUserA
	macProjPath := f.Layout.CrewPhysical(owner, "mac-main")
	f.put(macProjPath+"/product.json", `{"schema_version":1,"product":"work","id":"mac-proj-1","title":"Mac Main","session_id":"work:project:mac-proj-1","owner_id":"`+owner+`"}`)
	f.put(macProjPath+"/workflow.json", `{"schema_version":1,"id":"mac-proj-1","label":"Mac Main","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "mac-main", OwnerID: owner, ProjectID: "mac-proj-1"}); err != nil {
		t.Fatal(err)
	}

	sockDir, err := os.MkdirTemp("", "aw-linked-saved-only-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "agent.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var remoteHits atomic.Int64
	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		remoteHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"workspaces": []map[string]any{
				{"id": "remote-demo", "name": "Demo App", "workspace_path": "Crew/demo-app", "owner_name": "dev"},
			},
		})
	})
	remoteMux.HandleFunc("/api/agent-directory", func(w http.ResponseWriter, r *http.Request) {
		remoteHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": []map[string]any{}})
	})
	remoteMux.HandleFunc("/api/crews/remote-demo/linked-projects", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	srv := &http.Server{Handler: remoteMux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	connID := "aabbccdd11223344aabbccdd11223355"
	conn := desktopConnection{
		ID:     connID,
		Name:   "gpu-box",
		Server: "ssh://dev@example.com",
		Kind:   desktopConnectionKindSSH,
		SSH:    &desktopSSHConfig{Target: "dev@example.com"},
		User:   UserInfo{ID: owner, Username: "dev"},
	}
	if err := writeDesktopConnections(owner, []desktopConnection{conn}); err != nil {
		t.Fatal(err)
	}
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		localSock:    sockPath,
		sessionToken: "ssh-link-jwt",
		state:        "online",
		readyCh:      make(chan struct{}),
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
		resetDesktopAgentNetworkCacheForTest()
	})

	ctx := f.Ctx(owner)
	targetRef := formatLinkedMachineTarget(linkedMachineSideSSH, connID, "remote-demo")
	if _, _, err := saveLinkedMachineProject(ctx, owner, "mac-proj-1", macProjPath, targetRef, linkedMachineSaveMeta{
		MachineName:         "gpu-box",
		ProjectName:         "Demo App",
		RemoteWorkspacePath: "Crew/demo-app",
		Folder:              "/srv/demo-app",
		SkipLinkBack:        true,
	}, nil, false); err != nil {
		t.Fatalf("saveLinkedMachineProject: %v", err)
	}
	remoteHits.Store(0)

	router := mux.NewRouter()
	router.HandleFunc("/api/crews/{project}/linked-projects", f.API.handleCrewLinkedProjects).Methods("GET")

	// 1. saved_only=1 returns the saved SSH link with zero remote SSH hits.
	req := httptest.NewRequest(http.MethodGet, "/api/crews/mac-proj-1/linked-projects?saved_only=1", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("saved_only status = %d body=%s", rec.Code, rec.Body.String())
	}
	if hits := remoteHits.Load(); hits != 0 {
		t.Fatalf("saved_only made %d remote SSH calls, want 0", hits)
	}
	var savedResp crewLinkedProjectsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &savedResp); err != nil {
		t.Fatal(err)
	}
	if len(savedResp.LinkedProjects) != 1 {
		t.Fatalf("saved_only linked_projects = %d, want 1: %+v", len(savedResp.LinkedProjects), savedResp.LinkedProjects)
	}
	got := savedResp.LinkedProjects[0]
	if got.ID != "remote-demo" || got.ConnectionID != connID || got.MachineName != "gpu-box" || got.RemoteWorkspacePath != "Crew/demo-app" || got.Folder != "/srv/demo-app" {
		t.Fatalf("unexpected saved_only SSH item: %+v", got)
	}
	if len(savedResp.AvailableProjects) != 0 {
		t.Fatalf("saved_only available_projects = %d, want 0", len(savedResp.AvailableProjects))
	}

	// 2. Full mode (without saved_only=1) still fetches live SSH projects.
	fullReq := httptest.NewRequest(http.MethodGet, "/api/crews/mac-proj-1/linked-projects", nil).WithContext(ctx)
	fullRec := httptest.NewRecorder()
	router.ServeHTTP(fullRec, fullReq)
	if fullRec.Code != http.StatusOK {
		t.Fatalf("full status = %d body=%s", fullRec.Code, fullRec.Body.String())
	}
	if hits := remoteHits.Load(); hits == 0 {
		t.Fatal("expected full mode to query remote SSH machine")
	}
}

// #7243: one-turn #project and #agent drill-down references to/from an SSH machine.
func TestSSHTurnReferencesAndMachineReach(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	resetDesktopAgentNetworkCacheForTest()

	owner := fixtureUserA
	macProjPath := f.Layout.CrewPhysical(owner, "mac-main")
	f.put(macProjPath+"/product.json", `{"schema_version":1,"product":"work","id":"mac-proj-1","title":"Mac Main","session_id":"work:project:mac-proj-1","owner_id":"`+owner+`"}`)
	f.put(macProjPath+"/workflow.json", `{"schema_version":1,"id":"mac-proj-1","label":"Mac Main","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "mac-main", OwnerID: owner, ProjectID: "mac-proj-1"}); err != nil {
		t.Fatal(err)
	}

	sockDir, err := os.MkdirTemp("", "aw-turn-ssh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "agent.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	remoteMux := http.NewServeMux()
	remoteMux.HandleFunc("/api/agent-directory", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agents": []map[string]any{
				{
					"kind": "connected_agent", "target": "agent:dev/chat-11111111111111111111111111111111",
					"agent_id": "", "yours": true, "crew_id": "remote-demo", "crew_name": "Demo App",
					"chat_id": "remote-demo:chat:worker-a", "name": "Worker A",
				},
			},
		})
	})
	srv := &http.Server{Handler: remoteMux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	connID := "ccdd11223344ccdd11223344ccdd1122"
	conn := desktopConnection{
		ID:     connID,
		Name:   "devbox",
		Server: "ssh://dev@example.com",
		Kind:   desktopConnectionKindSSH,
		SSH:    &desktopSSHConfig{Target: "dev@example.com"},
		User:   UserInfo{ID: owner, Username: "dev"},
	}
	if err := writeDesktopConnections(owner, []desktopConnection{conn}); err != nil {
		t.Fatal(err)
	}
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		localSock:    sockPath,
		sessionToken: "ssh-turn-jwt",
		state:        "online",
		readyCh:      make(chan struct{}),
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
		resetDesktopAgentNetworkCacheForTest()
	})

	ctx := f.Ctx(owner)
	machineRef := formatLinkedMachineTarget(linkedMachineSideSSH, connID, "remote-demo")

	// 1. authorizeContextPathsWithReadRoots admits an owned SSH machine target
	// and extractWorkflowContextFolders never exposes it as a local filesystem root.
	gotPaths, gotRoots, err := authorizeContextPathsWithReadRoots(ctx, []string{machineRef}, false)
	if err != nil {
		t.Fatalf("authorizeContextPathsWithReadRoots(%s): %v", machineRef, err)
	}
	if len(gotPaths) != 1 || gotPaths[0] != machineRef || len(gotRoots) != 1 || gotRoots[0] != machineRef {
		t.Fatalf("unexpected authorized machine ref: paths=%v roots=%v", gotPaths, gotRoots)
	}
	if fsFolders := extractWorkflowContextFolders(gotRoots); len(fsFolders) != 0 {
		t.Fatalf("machine ref must never enter filesystem read-only folders, got %v", fsFolders)
	}
	if _, _, err := authorizeContextPathsWithReadRoots(ctx, []string{formatLinkedMachineTarget(linkedMachineSideSSH, "unknown-conn", "remote-demo")}, false); err == nil {
		t.Fatal("expected unknown SSH connection ref to be refused")
	}

	// 2. crewReachFrom admits the tagged SSH project for this turn only.
	baseReach, err := crewReachFrom(ctx, macProjPath)
	if err != nil {
		t.Fatalf("crewReachFrom base: %v", err)
	}
	if baseReach.allowsMachineAgent(linkedMachineSideSSH, connID, "remote-demo") {
		t.Fatal("unlinked SSH project should not be in reach without # tag")
	}
	taggedReach, err := crewReachFrom(withTurnReachReferences(ctx, gotRoots), macProjPath)
	if err != nil {
		t.Fatalf("crewReachFrom tagged: %v", err)
	}
	if !taggedReach.allowsMachineAgent(linkedMachineSideSSH, connID, "remote-demo") {
		t.Fatal("expected # tagged SSH project to be in reach for this turn")
	}
	if taggedReach.allowsMachineAgent(linkedMachineSideSSH, connID, "remote-other") {
		t.Fatal("other SSH project on the same machine must stay out of reach")
	}

	// 3. admitTurnAgentRefs admits a remote SSH project drill-down target for the owner,
	// and refuses targets on an unknown/unowned connection.
	sshAgentTarget := "network:" + connID + ":agent:dev/chat-11111111111111111111111111111111"
	req := &QueryRequest{
		SelectedFolder: macProjPath,
		Query:          "ask #Worker A",
		AgentContextRefs: []agentContextRef{
			{Target: sshAgentTarget, Label: "Worker A", ProjectID: "remote-demo"},
			{Target: "network:unknown-conn:agent:dev/chat-11111111111111111111111111111111", Label: "Denied", ProjectID: "remote-demo"},
		},
	}
	f.API.admitTurnAgentRefs(ctx, req)
	if len(req.AgentContextRefs) != 1 || req.AgentContextRefs[0].Target != sshAgentTarget {
		t.Fatalf("expected SSH drill-down agent admitted, got %+v", req.AgentContextRefs)
	}
	if len(req.authorizedTurnAgentTargets) == 0 {
		t.Fatalf("expected authorizedTurnAgentTargets populated for SSH drill-down, got %v", req.authorizedTurnAgentTargets)
	}
}

func TestSSHToSSHCompanyServerLinkingAndTurnRefs(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	resetDesktopAgentNetworkCacheForTest()
	t.Cleanup(resetDesktopAgentNetworkCacheForTest)

	owner := fixtureUserA
	projAPath := f.Layout.CrewPhysical(owner, "ssh-proj-a")
	f.put(projAPath+"/product.json", `{"schema_version":1,"product":"work","id":"ssh-proj-a","title":"Service A","session_id":"work:project:ssh-proj-a","owner_id":"`+owner+`"}`)
	f.put(projAPath+"/workflow.json", `{"schema_version":1,"id":"ssh-proj-a","label":"Service A","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "ssh-proj-a", OwnerID: owner, ProjectID: "ssh-proj-a"}); err != nil {
		t.Fatal(err)
	}

	// Mock company server shared by SSH machine A (this host) and SSH machine B (ssh-device-b).
	companyMux := http.NewServeMux()
	companyMux.HandleFunc("/api/agent-directory", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agents": []map[string]any{
				{
					"kind":            "connected_agent",
					"agent_id":        "agent-b-1",
					"target":          "agent:app-ssh-device-b-conv1",
					"yours":           true,
					"device_id":       "ssh-device-b",
					"machine_name":    "GPU Box B",
					"crew_id":         "proj-b",
					"crew_name":       "Service B",
					"device_tab":      "worker-b",
					"conversation_id": "conv-b-1",
					"chat_id":         "proj-b:chat:worker-b",
					"name":            "Worker B",
				},
				{
					"kind":            "connected_agent",
					"agent_id":        "agent-b-other",
					"target":          "agent:app-ssh-device-b-conv2",
					"yours":           true,
					"device_id":       "ssh-device-b",
					"machine_name":    "GPU Box B",
					"crew_id":         "proj-b-other",
					"crew_name":       "Other B",
					"device_tab":      "main",
					"conversation_id": "conv-b-2",
					"name":            "Other Worker",
				},
			},
		})
	})
	companySrv := httptest.NewServer(companyMux)
	defer companySrv.Close()

	srvConnID := "srvconn11223344556677889900aabb"
	companyHost := normalizeCompanyServerHost(companySrv.URL)
	if err := writeDesktopConnections(owner, []desktopConnection{
		{
			ID:     srvConnID,
			Name:   "Company Server",
			Server: companySrv.URL,
			User:   UserInfo{ID: owner, Username: "dev"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	ctx := f.Ctx(owner)
	peerRef := formatLinkedMachineTarget(linkedMachineSideDevice, "ssh-device-b", "proj-b")

	// 1. Sibling SSH machine on the same company server is discovered in available_projects.
	linked, available := appendLinkedMachineProjects(ctx, owner, projAPath, nil, nil)
	if len(linked) != 0 {
		t.Fatalf("expected 0 linked projects initially, got %+v", linked)
	}
	foundPeer := false
	for _, item := range available {
		if item.WorkspacePath == peerRef && item.CompanyServer == companyHost && item.DeviceID == "ssh-device-b" {
			foundPeer = true
		}
	}
	if !foundPeer {
		t.Fatalf("expected sibling SSH project %s on %s in available, got %+v", peerRef, companyHost, available)
	}

	// 2. Linking with a different company server is refused (reason=different_company_server).
	if _, _, err := saveLinkedMachineProject(ctx, owner, "ssh-proj-a", projAPath, peerRef, linkedMachineSaveMeta{
		MachineName:   "GPU Box B",
		ProjectName:   "Service B",
		CompanyServer: "other-company.example.com",
	}, nil, false); err == nil {
		t.Fatal("expected different company server link to be refused")
	}

	// 2b. Spoofing the valid companyHost for a device/project NOT in the authenticated directory is refused.
	spoofedRef := formatLinkedMachineTarget(linkedMachineSideDevice, "other-company-device", "proj-secret")
	if _, _, err := saveLinkedMachineProject(ctx, owner, "ssh-proj-a", projAPath, spoofedRef, linkedMachineSaveMeta{
		MachineName:   "Spoofed Box",
		ProjectName:   "Secret",
		CompanyServer: companyHost,
	}, nil, false); err == nil {
		t.Fatal("expected unverified target not in company-server directory to be refused")
	}
	if _, _, err := saveLinkedMachineProject(ctx, owner, "ssh-proj-a", projAPath, spoofedRef, linkedMachineSaveMeta{
		MachineName: "Spoofed Box",
		ProjectName: "Secret",
	}, nil, false); err == nil {
		t.Fatal("expected omitting company_server for an unverified non-Mac device to be refused")
	}

	// 3. Linking on the same company server succeeds and grants agents-only reach.
	savedItem, _, err := saveLinkedMachineProject(ctx, owner, "ssh-proj-a", projAPath, peerRef, linkedMachineSaveMeta{
		MachineName:   "GPU Box B",
		ProjectName:   "Service B",
		CompanyServer: companyHost,
	}, nil, false)
	if err != nil {
		t.Fatalf("saveLinkedMachineProject same company server: %v", err)
	}
	if savedItem.CompanyServer != companyHost {
		t.Fatalf("expected CompanyServer=%s, got %+v", companyHost, savedItem)
	}

	reach, err := crewReachFrom(ctx, projAPath)
	if err != nil {
		t.Fatalf("crewReachFrom: %v", err)
	}
	companyRow := map[string]interface{}{
		"kind":            "connected_agent",
		"agent_id":        "agent-b-1",
		"target":          "network:" + srvConnID + ":agent:app-ssh-device-b-conv1",
		"yours":           true,
		"device_id":       "ssh-device-b",
		"crew_id":         "proj-b",
		"device_tab":      "worker-b",
		"conversation_id": "conv-b-1",
	}
	if !reach.keepsRow(companyRow, nil, nil, nil) {
		t.Fatal("expected linked sibling SSH machine row on shared company server to be admitted")
	}
	unlinkedSiblingRow := map[string]interface{}{
		"kind":      "connected_agent",
		"agent_id":  "agent-b-other",
		"target":    "network:" + srvConnID + ":agent:app-ssh-device-b-conv2",
		"yours":     true,
		"device_id": "ssh-device-b",
		"crew_id":   "proj-b-other",
	}
	if reach.keepsRow(unlinkedSiblingRow, nil, nil, nil) {
		t.Fatal("expected unlinked project on sibling SSH machine to stay out of reach")
	}

	// Verify agent count summarizes company-server rows for saved device links.
	linkedAfter, _ := appendLinkedMachineProjects(ctx, owner, projAPath, nil, nil)
	if len(linkedAfter) != 1 || linkedAfter[0].AgentCount != 1 {
		t.Fatalf("expected 1 linked sibling project with AgentCount=1, got %+v", linkedAfter)
	}

	// 4. Unlink and test one-turn #project reach + different-company refusal.
	if _, err := removeLinkedMachineProject(ctx, owner, "ssh-proj-a", projAPath, peerRef, true); err != nil {
		t.Fatalf("removeLinkedMachineProject: %v", err)
	}
	baseReach, err := crewReachFrom(ctx, projAPath)
	if err != nil {
		t.Fatalf("crewReachFrom after unlink: %v", err)
	}
	if baseReach.keepsRow(companyRow, nil, nil, nil) {
		t.Fatal("unlinked sibling SSH project must not be in reach without # tag")
	}

	gotPaths, gotRoots, err := authorizeContextPathsWithReadRoots(ctx, []string{peerRef}, false)
	if err != nil {
		t.Fatalf("authorizeContextPathsWithReadRoots(%s): %v", peerRef, err)
	}
	if len(gotPaths) != 1 || gotPaths[0] != peerRef {
		t.Fatalf("unexpected authorized peer ref: %v", gotPaths)
	}
	if fsFolders := extractWorkflowContextFolders(gotRoots); len(fsFolders) != 0 {
		t.Fatalf("device ref must never enter filesystem read-only folders, got %v", fsFolders)
	}
	otherCompanyRef := formatLinkedMachineTarget(linkedMachineSideDevice, "other-company-device", "proj-x")
	if _, _, err := authorizeContextPathsWithReadRoots(ctx, []string{otherCompanyRef}, false); err == nil {
		t.Fatal("expected device not on shared company server to be refused")
	}
	taggedReach, err := crewReachFrom(withTurnReachReferences(ctx, gotRoots), projAPath)
	if err != nil {
		t.Fatalf("crewReachFrom tagged: %v", err)
	}
	if !taggedReach.keepsRow(companyRow, nil, nil, nil) {
		t.Fatal("expected # tagged sibling SSH project to be in reach for this turn")
	}

	// 5. #project/agent drill-down rewrites machine:device:<dev>:<proj>:<selector>
	// to this machine's company-server connection target (network:<srvConn>:agent:...).
	wantRewritten := "network:" + srvConnID + ":agent:app-ssh-device-b-conv1"
	req := &QueryRequest{
		SelectedFolder: projAPath,
		Query:          "ask #Worker B",
		AgentContextRefs: []agentContextRef{
			{Target: peerRef + ":proj-b:chat:worker-b", Label: "Worker B", ProjectID: "proj-b"},
			{Target: otherCompanyRef + ":worker-x", Label: "Denied", ProjectID: "proj-x"},
		},
	}
	f.API.admitTurnAgentRefs(ctx, req)
	if len(req.AgentContextRefs) != 1 || req.AgentContextRefs[0].Target != wantRewritten {
		t.Fatalf("expected rewritten company-server target %s, got %+v", wantRewritten, req.AgentContextRefs)
	}
	if len(req.authorizedTurnAgentTargets) == 0 {
		t.Fatalf("expected authorizedTurnAgentTargets populated for sibling drill-down, got %v", req.authorizedTurnAgentTargets)
	}
}

// #7426: End-to-end two-machine integration test via shared company server with no Mac present:
// verifies saved-link delivery + reply, unlink revocation, and one-turn # reach expiry.
func TestSSHToSSHMacOffEndToEndMessaging(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	resetDesktopAgentNetworkCacheForTest()
	t.Cleanup(resetDesktopAgentNetworkCacheForTest)

	owner := fixtureUserA
	projAPath := f.Layout.CrewPhysical(owner, "ssh-proj-a")
	f.put(projAPath+"/product.json", `{"schema_version":1,"product":"work","id":"ssh-proj-a","title":"Service A","session_id":"work:project:ssh-proj-a","owner_id":"`+owner+`"}`)
	f.put(projAPath+"/workflow.json", `{"schema_version":1,"id":"ssh-proj-a","label":"Service A","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "ssh-proj-a", OwnerID: owner, ProjectID: "ssh-proj-a"}); err != nil {
		t.Fatal(err)
	}

	// Register an open local chat on Machine A (no Mac present).
	chatKeyA := crewAgentTabKey("ssh-proj-a", "worker-a")
	convIDA := "conv-a-1"
	sessIDA := "sess-a-1"
	regPath := productConversationRegistryPath(owner)
	if err := defaultProductConversationRegistryStore().writeDocument(t.Context(), regPath, productConversationRegistryDocument{
		Version: 1,
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, chatKeyA): {
				ProfileID:       crewProfileID,
				ResourceID:      "ssh-proj-a",
				WorkspacePath:   projAPath,
				ConversationKey: chatKeyA,
				ConversationID:  convIDA,
				SessionID:       sessIDA,
				Title:           "Worker A",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	f.API.lastQueryMu.Lock()
	if f.API.lastQueryRequests == nil {
		f.API.lastQueryRequests = map[string]QueryRequest{}
	}
	f.API.lastQueryRequests[sessIDA] = QueryRequest{SelectedFolder: projAPath}
	f.API.lastQueryMu.Unlock()

	// Shared company server hosting both Machine A and Machine B (no Mac connection exists).
	var (
		mu       sync.Mutex
		inboxes  = map[string][]map[string]any{}
		sentMsgs []string
	)
	companyMux := http.NewServeMux()
	companyMux.HandleFunc("/api/agent-directory", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agents": []map[string]any{
				{
					"kind":            "connected_agent",
					"agent_id":        "agent-b-1",
					"target":          "agent:app-ssh-device-b-conv1",
					"yours":           true,
					"device_id":       "ssh-device-b",
					"machine_name":    "GPU Box B",
					"crew_id":         "proj-b",
					"crew_name":       "Service B",
					"device_tab":      "worker-b",
					"conversation_id": "conv-b-1",
					"chat_id":         "proj-b:chat:worker-b",
					"name":            "Worker B",
				},
			},
		})
	})
	companyMux.HandleFunc("/api/external/v1/agents/app", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		action := stringField(body["action"])
		mu.Lock()
		defer mu.Unlock()
		switch action {
		case "register":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"agent_id":       "agent-a-reg",
				"agent_name":     stringField(body["agent_name"]),
				"attachment_id":  "attach-a-1",
				"delivery_route": appAgentDeliveryRoute,
			})
		case "send", "ask":
			msg := stringField(body["message"])
			sentMsgs = append(sentMsgs, msg)
			inboxID := "inbox-ab-1"
			// Simulate Machine B receiving the message over the company server and replying in the same inbox.
			inboxes[inboxID] = append(inboxes[inboxID],
				map[string]any{"sender": "Worker A", "message": msg},
				map[string]any{"sender": "Worker B", "message": "pong from machine B"},
			)
			_ = json.NewEncoder(w).Encode(map[string]any{"inbox_id": inboxID, "status": "delivered"})
		case "read":
			inboxID := stringField(body["inbox_id"])
			_ = json.NewEncoder(w).Encode(map[string]any{"inbox_id": inboxID, "messages": inboxes[inboxID]})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	companySrv := httptest.NewServer(companyMux)
	defer companySrv.Close()

	srvConnID := "srvconnmacoff1122334455667788"
	companyHost := normalizeCompanyServerHost(companySrv.URL)
	if err := writeDesktopConnections(owner, []desktopConnection{
		{
			ID:     srvConnID,
			Name:   "Company Server",
			Server: companySrv.URL,
			User:   UserInfo{ID: owner, Username: "dev"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	ctx := f.Ctx(owner)
	peerRef := formatLinkedMachineTarget(linkedMachineSideDevice, "ssh-device-b", "proj-b")
	targetAddr := "network:" + srvConnID + ":agent:app-ssh-device-b-conv1"
	caller := triggerLinkCaller{
		Stamp: triggerCaller{Type: triggerCallerCrew, ID: "ssh-proj-a", ProfileID: crewProfileID},
		Path:  projAPath,
		Chat: &codeChat{
			OwnerID:   owner,
			Key:       chatKeyA,
			ID:        "worker-a",
			Name:      "Worker A",
			SessionID: sessIDA,
		},
	}

	// 1. Before linking: sending to Machine B is refused.
	if _, err := f.API.desktopAgentNetworkMessage(ctx, owner, caller, targetAddr, desktopAgentNetworkRequest{Message: "blocked"}); err == nil {
		t.Fatal("expected unlinked send to Machine B to be refused")
	}

	// 2. Link on shared company server: send from Machine A -> company server -> Machine B reply -> read on Machine A.
	if _, _, err := saveLinkedMachineProject(ctx, owner, "ssh-proj-a", projAPath, peerRef, linkedMachineSaveMeta{
		MachineName:   "GPU Box B",
		ProjectName:   "Service B",
		CompanyServer: companyHost,
	}, nil, false); err != nil {
		t.Fatalf("saveLinkedMachineProject: %v", err)
	}
	sendResp, err := f.API.desktopAgentNetworkMessage(ctx, owner, caller, targetAddr, desktopAgentNetworkRequest{Message: "ping from machine A"})
	if err != nil {
		t.Fatalf("linked send to Machine B failed: %v", err)
	}
	inboxID := stringField(sendResp["inbox_id"])
	wantInbox := "network:" + srvConnID + ":inbox-ab-1"
	if inboxID != wantInbox {
		t.Fatalf("expected %s, got %+v", wantInbox, sendResp)
	}
	readResp, err := f.API.desktopAgentNetworkMessage(ctx, owner, caller, inboxID, desktopAgentNetworkRequest{Read: true, Limit: 10})
	if err != nil {
		t.Fatalf("read reply from Machine B failed: %v", err)
	}
	msgs, _ := readResp["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("expected request + Machine B reply in inbox, got %+v", readResp)
	}

	// 3. Unlinking revokes access immediately.
	if _, err := removeLinkedMachineProject(ctx, owner, "ssh-proj-a", projAPath, peerRef, true); err != nil {
		t.Fatalf("removeLinkedMachineProject: %v", err)
	}
	if _, err := f.API.desktopAgentNetworkMessage(ctx, owner, caller, targetAddr, desktopAgentNetworkRequest{Message: "after unlink"}); err == nil {
		t.Fatal("expected send after unlink to be refused")
	}

	// 4. One-turn # reach works on the tagged turn and expires on the next untagged turn.
	turnCtx := withTurnReachReferences(ctx, []string{peerRef})
	if _, err := f.API.desktopAgentNetworkMessage(turnCtx, owner, caller, targetAddr, desktopAgentNetworkRequest{Message: "one-turn ping"}); err != nil {
		t.Fatalf("expected one-turn # send to succeed, got %v", err)
	}
	if _, err := f.API.desktopAgentNetworkMessage(ctx, owner, caller, targetAddr, desktopAgentNetworkRequest{Message: "expired turn ping"}); err == nil {
		t.Fatal("expected next untagged turn to be refused after one-turn expiry")
	}
}
