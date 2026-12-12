package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestAppAgentGrantBoundDeviceIDAndRevocation(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENT_PRODUCTS", "bullpen")
	t.Setenv("AGENTWORKS_ENABLED_PRODUCT_SURFACES", "bullpen")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true}]}`)
	resetUnifiedDirectoryVersionForTest()
	t.Cleanup(resetUnifiedDirectoryVersionForTest)

	api := &StreamingAPI{}
	claims := &UserClaims{
		UserID:   "owner",
		Username: "owner",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "grant-sess-a",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	postApp := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/external/v1/agents/app", bytes.NewReader(raw))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, claims))
		rec := httptest.NewRecorder()
		api.handleAppAgentRegistration(rec, req)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// 1. First registration binds grant-sess-a -> device-a.
	code, row := postApp(map[string]any{
		"action":          "register",
		"agent_name":      "app-dev-a-chat-1",
		"device_id":       "device-a",
		"conversation_id": "chat-1",
		"label":           "Worker A",
		"chat_open":       true,
		"runtime_info":    map[string]any{"crew_id": "proj-a", "crew_name": "Project A"},
	})
	if code != 200 || stringField(row["agent_id"]) == "" {
		t.Fatalf("expected initial registration 200, got %d %+v", code, row)
	}

	// 2. Spoofing another device_id with the same grant is refused on register, registrations, and remove.
	if code, _ := postApp(map[string]any{
		"action":          "register",
		"agent_name":      "app-dev-b-chat-2",
		"device_id":       "device-b",
		"conversation_id": "chat-2",
		"label":           "Spoofed",
		"chat_open":       true,
	}); code != 409 {
		t.Fatalf("expected device_id_mismatch 409 on register, got %d", code)
	}
	if code, _ := postApp(map[string]any{"action": "registrations", "device_id": "device-b"}); code != 403 {
		t.Fatalf("expected device_id_mismatch 403 on registrations, got %d", code)
	}
	if code, _ := postApp(map[string]any{"action": "remove", "device_id": "device-b", "agent_id": row["agent_id"], "conversation_id": "chat-1"}); code != 403 {
		t.Fatalf("expected device_id_mismatch 403 on remove, got %d", code)
	}

	// 3. Revoking the session immediately hides the device's agent from directory listing and refuses further calls.
	revokeSession("grant-sess-a")
	snap, err := readAgentMessageSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range snap.Agents {
		if a.ID == stringField(row["agent_id"]) && appAgentListed(a) {
			t.Fatal("expected revoked-session app agent to be hidden by appAgentListed")
		}
	}
	if code, _ := postApp(map[string]any{"action": "registrations", "device_id": "device-a"}); code != 403 {
		t.Fatalf("expected revoked session to be refused 403, got %d", code)
	}
}

func TestUnifiedLinksCRUDAndDirectoryVersionSync(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	t.Setenv("AGENTWORKS_STATE_ROOT", f.State)
	resetUnifiedDirectoryVersionForTest()
	t.Cleanup(resetUnifiedDirectoryVersionForTest)

	ownerA := fixtureUserA
	ownerB := fixtureUserB
	projAPath := f.Layout.CrewPhysical(ownerA, "server-proj-a")
	f.put(projAPath+"/product.json", `{"schema_version":1,"product":"work","id":"server-proj-a","title":"Server A","session_id":"work:project:server-proj-a","owner_id":"`+ownerA+`"}`)
	f.put(projAPath+"/workflow.json", `{"schema_version":1,"id":"server-proj-a","label":"Server A","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "server-proj-a", OwnerID: ownerA, ProjectID: "server-proj-a"}); err != nil {
		t.Fatal(err)
	}

	// Register one active app_chat agent for ownerA on device-a.
	if err := saveAgentRegistration(t.Context(), namedMessageAgent{
		ID:           "agent-a-1",
		UserID:       ownerA,
		Name:         "app-device-a-c1",
		Label:        "Worker A",
		EverAttached: true,
		Attachment: &namedAgentAttachment{
			ID:            "attach-1",
			DeliveryRoute: appAgentDeliveryRoute,
			Provider:      "agentworks",
			DeviceID:      "device-a",
			SessionID:     "c1",
			ConnectionID:  "website:live-sess-a",
			RuntimeInfo:   &agentRuntimeInfo{CrewID: "dev-proj-a", CrewName: "Dev Proj A", ChatOpen: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	doReq := func(user, method, target string, body any, ifNoneMatch string) *httptest.ResponseRecorder {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, target, rdr)
		req.Host = "acme.example.com"
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		req = req.WithContext(f.Ctx(user))
		rec := httptest.NewRecorder()
		if target == "/api/unified-directory" || len(target) >= len("/api/unified-directory?") && target[:len("/api/unified-directory?")] == "/api/unified-directory?" {
			f.API.handleUnifiedDirectory(rec, req)
		} else {
			f.API.handleUnifiedLinks(rec, req)
		}
		return rec
	}

	// 1. Initial GET /api/unified-directory returns ETag and ownerA's device + server project.
	rec1 := doReq(ownerA, http.MethodGet, "/api/unified-directory", nil, "")
	if rec1.Code != 200 {
		t.Fatalf("GET /api/unified-directory: %d %s", rec1.Code, rec1.Body.String())
	}
	etag1 := rec1.Header().Get("ETag")
	if etag1 == "" {
		t.Fatal("expected ETag header on /api/unified-directory")
	}
	var dir1 unifiedDirectoryResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &dir1); err != nil {
		t.Fatal(err)
	}
	if dir1.CompanyServer != "acme.example.com" || len(dir1.Devices) != 1 || len(dir1.Projects) < 2 {
		t.Fatalf("unexpected initial unified directory: %+v", dir1)
	}

	// 2. Conditional GET with matching ETag or since_version returns 304 Not Modified.
	if rec304 := doReq(ownerA, http.MethodGet, "/api/unified-directory", nil, etag1); rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching ETag, got %d", rec304.Code)
	}
	if recSince := doReq(ownerA, http.MethodGet, "/api/unified-directory?since_version=1", nil, ""); recSince.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on since_version=1, got %d", recSince.Code)
	}

	// 3. Refusal checks on POST /api/unified-links: self-link, different_company_server, non-owner.
	if r := doReq(ownerA, http.MethodPost, "/api/unified-links", map[string]any{
		"from": map[string]any{"host_kind": "device", "device_id": "device-a", "project_id": "dev-proj-a"},
		"to":   map[string]any{"host_kind": "device", "device_id": "device-a", "project_id": "dev-proj-a"},
	}, ""); r.Code != 400 {
		t.Fatalf("expected self-link 400, got %d", r.Code)
	}
	if r := doReq(ownerA, http.MethodPost, "/api/unified-links", map[string]any{
		"from":           map[string]any{"host_kind": "device", "device_id": "device-a", "project_id": "dev-proj-a"},
		"to":             map[string]any{"host_kind": "device", "device_id": "device-b", "project_id": "dev-proj-b"},
		"company_server": "other.example.com",
	}, ""); r.Code != 403 {
		t.Fatalf("expected different_company_server 403, got %d", r.Code)
	}
	if r := doReq(ownerB, http.MethodPost, "/api/unified-links", map[string]any{
		"from": map[string]any{"host_kind": "server", "project_id": "server-proj-a"},
		"to":   map[string]any{"host_kind": "device", "device_id": "device-b", "project_id": "dev-proj-b"},
	}, ""); r.Code != 403 {
		t.Fatalf("expected non-owner server project link 403, got %d", r.Code)
	}

	// 4. Valid POST /api/unified-links saves canonical link and bumps directory_version.
	saveRec := doReq(ownerA, http.MethodPost, "/api/unified-links", map[string]any{
		"from":   map[string]any{"host_kind": "device", "device_id": "device-a", "project_id": "dev-proj-a"},
		"to":     map[string]any{"host_kind": "device", "device_id": "device-b", "project_id": "dev-proj-b"},
		"agents": []string{"worker-b"},
	}, "")
	if saveRec.Code != 200 {
		t.Fatalf("POST /api/unified-links: %d %s", saveRec.Code, saveRec.Body.String())
	}
	rec2 := doReq(ownerA, http.MethodGet, "/api/unified-directory", nil, etag1)
	if rec2.Code != 200 {
		t.Fatalf("expected 200 after link mutation, got %d", rec2.Code)
	}
	var dir2 unifiedDirectoryResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &dir2); err != nil {
		t.Fatal(err)
	}
	if dir2.DirectoryVersion <= dir1.DirectoryVersion || len(dir2.Links) != 1 {
		t.Fatalf("expected bumped version and 1 link, got %+v", dir2)
	}

	// 5. No transitive Team escalation: ownerB never sees ownerA's devices, agents, or links.
	recB := doReq(ownerB, http.MethodGet, "/api/unified-directory", nil, "")
	if recB.Code != 200 {
		t.Fatalf("ownerB GET /api/unified-directory: %d", recB.Code)
	}
	var dirB unifiedDirectoryResponse
	_ = json.Unmarshal(recB.Body.Bytes(), &dirB)
	if len(dirB.Devices) != 0 || len(dirB.Agents) != 0 || len(dirB.Links) != 0 {
		t.Fatalf("ownerB must not see ownerA's cross-device directory or links, got %+v", dirB)
	}

	// 6. DELETE /api/unified-links removes the edge and bumps version.
	delRec := doReq(ownerA, http.MethodDelete, "/api/unified-links", map[string]any{
		"from": map[string]any{"host_kind": "device", "device_id": "device-b", "project_id": "dev-proj-b"},
		"to":   map[string]any{"host_kind": "device", "device_id": "device-a", "project_id": "dev-proj-a"},
	}, "")
	if delRec.Code != 200 {
		t.Fatalf("DELETE /api/unified-links: %d %s", delRec.Code, delRec.Body.String())
	}
	rec3 := doReq(ownerA, http.MethodGet, "/api/unified-directory", nil, rec2.Header().Get("ETag"))
	if rec3.Code != 200 {
		t.Fatalf("expected 200 after unlink, got %d", rec3.Code)
	}
	var dir3 unifiedDirectoryResponse
	_ = json.Unmarshal(rec3.Body.Bytes(), &dir3)
	if len(dir3.Links) != 0 {
		t.Fatalf("expected 0 links after delete, got %+v", dir3.Links)
	}
}

func TestUnifiedLinksLocalDeviceMirrorIntoCrewReach(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	t.Setenv("AGENTWORKS_STATE_ROOT", f.State)
	resetUnifiedDirectoryVersionForTest()
	t.Cleanup(resetUnifiedDirectoryVersionForTest)

	owner := fixtureUserA
	projAPath := f.Layout.CrewPhysical(owner, "ssh-proj-a")
	f.put(projAPath+"/product.json", `{"schema_version":1,"product":"work","id":"ssh-proj-a","title":"Service A","session_id":"work:project:ssh-proj-a","owner_id":"`+owner+`"}`)
	f.put(projAPath+"/workflow.json", `{"schema_version":1,"id":"ssh-proj-a","label":"Service A","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "ssh-proj-a", OwnerID: owner, ProjectID: "ssh-proj-a"}); err != nil {
		t.Fatal(err)
	}

	localDev := desktopMachineID()
	if localDev == "" {
		t.Fatal("expected non-empty desktopMachineID")
	}

	var (
		mu       sync.Mutex
		curETag  = `"v1"`
		curLinks = []unifiedLinkEdge{
			{
				ID:   "edge-1",
				From: unifiedLinkNode{HostKind: unifiedHostKindDevice, DeviceID: localDev, ProjectID: "ssh-proj-a"},
				To:   unifiedLinkNode{HostKind: unifiedHostKindDevice, DeviceID: "ssh-device-b", ProjectID: "proj-b"},
			},
		}
		hits atomic.Int32
	)
	companyMux := http.NewServeMux()
	companyMux.HandleFunc("/api/unified-links", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		etag := curETag
		links := curLinks
		mu.Unlock()
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		_ = json.NewEncoder(w).Encode(map[string]any{"links": links})
	})
	companySrv := httptest.NewServer(companyMux)
	defer companySrv.Close()

	srvConnID := "srvmirror11223344556677889900"
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: srvConnID, Name: "Company Server", Server: companySrv.URL, User: UserInfo{ID: owner, Username: "dev"}},
	}); err != nil {
		t.Fatal(err)
	}

	ctx := f.Ctx(owner)
	// Machine A has zero local linked_machine_projects on disk; crewReachFrom mirrors the server link!
	reach, err := crewReachFrom(ctx, projAPath)
	if err != nil {
		t.Fatalf("crewReachFrom: %v", err)
	}
	if !reach.allowsMachineAgent(linkedMachineSideDevice, "ssh-device-b", "proj-b") {
		t.Fatal("expected mirrored server link to admit ssh-device-b:proj-b")
	}
	if reach.allowsMachineAgent(linkedMachineSideDevice, "ssh-device-b", "proj-other") {
		t.Fatal("expected unlinked project on ssh-device-b to remain refused")
	}

	// Second call within TTL uses cache (no extra HTTP hit).
	beforeHits := hits.Load()
	if _, err := crewReachFrom(ctx, projAPath); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != beforeHits {
		t.Fatalf("expected cached mirror hit without HTTP request, got %d -> %d", beforeHits, hits.Load())
	}

	// Deleting the link on the server and expiring mirror TTL revokes reach immediately.
	mu.Lock()
	curETag = `"v2"`
	curLinks = nil
	mu.Unlock()
	resetUnifiedDirectoryVersionForTest()
	reachAfter, err := crewReachFrom(ctx, projAPath)
	if err != nil {
		t.Fatal(err)
	}
	if reachAfter.allowsMachineAgent(linkedMachineSideDevice, "ssh-device-b", "proj-b") {
		t.Fatal("expected deleted server link to revoke reach on Machine A")
	}
}
