package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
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

func TestAppAgentGrantBoundPresenceAndHeadlessJoin(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AUTH_SECRET", "slice2-presence-join-test-secret")
	t.Setenv("AGENT_PRODUCTS", "bullpen")
	t.Setenv("AGENTWORKS_ENABLED_PRODUCT_SURFACES", "bullpen")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true}]}`)
	resetUnifiedDirectoryVersionForTest()
	resetDesktopMachineIDCacheForTest()
	resetRemoteMachineIDCacheForTest()
	resetRemoteMachineRelayClientForTest()
	t.Cleanup(func() {
		resetUnifiedDirectoryVersionForTest()
		resetDesktopMachineIDCacheForTest()
		resetRemoteMachineIDCacheForTest()
		resetRemoteMachineRelayClientForTest()
	})

	// 1. Distinct minted per-device IDs survive restarts and never collide across isolated roots (cloned AMIs).
	rootA := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", rootA)
	resetDesktopMachineIDCacheForTest()
	devA, err := mintDesktopDeviceID()
	if err != nil || devA == "" {
		t.Fatalf("mintDesktopDeviceID rootA: id=%q err=%v", devA, err)
	}
	resetDesktopMachineIDCacheForTest()
	if got := desktopMachineID(); got != devA {
		t.Fatalf("expected persisted device_id %q after cache reset, got %q", devA, got)
	}
	rootB := t.TempDir()
	t.Setenv("AGENTWORKS_STATE_ROOT", rootB)
	resetDesktopMachineIDCacheForTest()
	devB, err := mintDesktopDeviceID()
	if err != nil || devB == "" || devB == devA {
		t.Fatalf("expected distinct minted device_id for second box, got devA=%q devB=%q err=%v", devA, devB, err)
	}

	// Restore server state root for join & presence checks.
	t.Setenv("AGENTWORKS_STATE_ROOT", stateRoot)
	t.Setenv("AGENTWORKS_STATE_DIR", stateRoot)
	resetDesktopMachineIDCacheForTest()

	api := &StreamingAPI{}
	router := mux.NewRouter()
	router.HandleFunc("/api/external/v1/agents/app", api.handleAppAgentRegistration).Methods("POST")
	router.HandleFunc("/api/external/v1/agents/events", api.handleAgentEvents).Methods("GET")
	router.HandleFunc("/api/remote-machines/join/start", api.handleRemoteMachineJoinStart).Methods("POST")
	router.HandleFunc("/api/remote-machines/join/approve", api.handleRemoteMachineJoinApprove).Methods("POST")
	router.HandleFunc("/api/remote-machines/join/poll", api.handleRemoteMachineJoinPoll).Methods("POST")
	router.HandleFunc("/api/remote-machines", api.handleListRemoteMachines).Methods("GET")
	router.HandleFunc("/api/remote-machines/{machine_id}", api.handleRevokeRemoteMachine).Methods("DELETE")

	srv := httptest.NewServer(AuthMiddleware(router))
	defer srv.Close()

	ownerTok, err := generateSessionJWT("owner", "owner", "", "", "owner-web-sess")
	if err != nil {
		t.Fatal(err)
	}
	// 2. Headless join sends machine_id + device_id; approval binds the minted login grant 1:1 to devA.
	machineID, err := generateRemoteMachineID()
	if err != nil {
		t.Fatal(err)
	}
	verifier := "slice2-test-pkce-verifier-value-1234567890"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	postJSON := func(path, tok string, body any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, started := postJSON("/api/remote-machines/join/start", "", map[string]any{
		"machine_id": machineID,
		"device_id":  devA,
		"name":       "headless-box",
		"kind":       "linux",
		"arch":       "amd64",
		"challenge":  challenge,
	})
	if code != 200 {
		t.Fatalf("join/start failed: %d %+v", code, started)
	}
	code, approved := postJSON("/api/remote-machines/join/approve", ownerTok, map[string]any{
		"user_code": started["user_code"],
	})
	if code != 200 {
		t.Fatalf("join/approve failed: %d %+v", code, approved)
	}
	code, polled := postJSON("/api/remote-machines/join/poll", "", map[string]any{
		"join_code": started["join_code"],
		"verifier":  verifier,
	})
	if code != 200 || stringField(polled["token"]) == "" {
		t.Fatalf("join/poll failed: %d %+v", code, polled)
	}
	machineTok := stringField(polled["token"])

	// 3. Minted machine grant is immediately bound to devA: spoofing devB on presence SSE stream or /agents/app is refused 403/409.
	spoofEvReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/external/v1/agents/events?device_id="+devB, nil)
	spoofEvReq.Header.Set("Authorization", "Bearer "+machineTok)
	spoofEvResp, err := srv.Client().Do(spoofEvReq)
	if err != nil {
		t.Fatal(err)
	}
	spoofEvResp.Body.Close()
	if spoofEvResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 device_id_mismatch on presence stream with spoofed device_id, got %d", spoofEvResp.StatusCode)
	}
	if code, _ := postJSON("/api/external/v1/agents/app", machineTok, map[string]any{
		"action":          "register",
		"agent_name":      "app-spoof-chat",
		"device_id":       devB,
		"conversation_id": "chat-spoof",
		"chat_open":       true,
	}); code != http.StatusConflict {
		t.Fatalf("expected 409 device_id_mismatch on register with spoofed device_id, got %d", code)
	}

	// Registering and opening presence stream with the bound devA succeeds and records DeviceName.
	if code, reg := postJSON("/api/external/v1/agents/app", machineTok, map[string]any{
		"action":          "register",
		"agent_name":      "app-headless-chat-1",
		"device_id":       devA,
		"device_name":     "headless-box",
		"conversation_id": "chat-1",
		"label":           "Builder",
		"chat_open":       true,
		"runtime_info":    map[string]any{"crew_id": "proj-h", "crew_name": "Headless Repo"},
	}); code != http.StatusOK || stringField(reg["agent_id"]) == "" {
		t.Fatalf("expected 200 register with bound device_id %s, got %d %+v", devA, code, reg)
	}

	evCtx, evCancel := context.WithTimeout(t.Context(), 5*time.Second)
	okEvReq, _ := http.NewRequestWithContext(evCtx, http.MethodGet, srv.URL+"/api/external/v1/agents/events?device_id="+devA, nil)
	okEvReq.Header.Set("Authorization", "Bearer "+machineTok)
	okEvResp, err := srv.Client().Do(okEvReq)
	if err != nil {
		evCancel()
		t.Fatal(err)
	}
	if okEvResp.StatusCode != http.StatusOK {
		evCancel()
		okEvResp.Body.Close()
		t.Fatalf("expected 200 presence stream for bound device_id, got %d", okEvResp.StatusCode)
	}
	evCancel()
	okEvResp.Body.Close()

	// 4. GET /api/remote-machines returns device_id so Mac discovery sets RelayDeviceID without SSH.
	listReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/remote-machines", nil)
	listReq.Header.Set("Authorization", "Bearer "+ownerTok)
	listResp, err := srv.Client().Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Machines []remoteMachineView `json:"machines"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listed)
	listResp.Body.Close()
	if len(listed.Machines) != 1 || listed.Machines[0].DeviceID != devA {
		t.Fatalf("expected remote machine view with device_id=%s, got %+v", devA, listed.Machines)
	}
	applyDiscoveredRemoteMachines("owner", "srv-conn-1", listed.Machines)
	macConns, err := readDesktopConnections("owner")
	if err != nil || len(macConns) != 1 || macConns[0].RelayDeviceID != devA {
		t.Fatalf("expected discovered remote machine connection to persist RelayDeviceID=%s, got %+v err=%v", devA, macConns, err)
	}

	// 5. Revoking the remote machine immediately revokes its grant and refuses subsequent presence/app calls.
	verBefore := unifiedDirectoryVersion("owner")
	delReq, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/remote-machines/"+machineID, nil)
	delReq.Header.Set("Authorization", "Bearer "+ownerTok)
	delResp, err := srv.Client().Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/remote-machines failed: %d", delResp.StatusCode)
	}
	if unifiedDirectoryVersion("owner") <= verBefore {
		t.Fatal("expected remote machine revoke to bump unified directory version")
	}
	revEvReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/external/v1/agents/events?device_id="+devA, nil)
	revEvReq.Header.Set("Authorization", "Bearer "+machineTok)
	revEvResp, err := srv.Client().Do(revEvReq)
	if err != nil {
		t.Fatal(err)
	}
	revEvResp.Body.Close()
	if revEvResp.StatusCode != http.StatusUnauthorized && revEvResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected revoked machine presence stream refused (401/403), got %d", revEvResp.StatusCode)
	}
}

func TestSSHLinkAutoMigrationToUnifiedDeviceIdempotent(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	t.Setenv("AGENTWORKS_STATE_ROOT", f.State)
	resetUnifiedDirectoryVersionForTest()
	resetDesktopMachineIDCacheForTest()
	invalidateDesktopAgentNetworkCache("", "")
	t.Cleanup(func() {
		resetUnifiedDirectoryVersionForTest()
		resetDesktopMachineIDCacheForTest()
		invalidateDesktopAgentNetworkCache("", "")
	})

	owner := fixtureUserA
	macProjPath := f.Layout.CrewPhysical(owner, "mac-proj-1")
	f.put(macProjPath+"/product.json", `{"schema_version":1,"product":"work","id":"mac-proj-1","title":"Mac Project","session_id":"work:project:mac-proj-1","owner_id":"`+owner+`"}`)
	f.put(macProjPath+"/workflow.json", `{"schema_version":1,"id":"mac-proj-1","label":"Mac Project","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "mac-proj-1", OwnerID: owner, ProjectID: "mac-proj-1"}); err != nil {
		t.Fatal(err)
	}

	localDev := desktopMachineID()
	remoteDev := "devbox-device-99"
	if localDev == "" || localDev == remoteDev {
		t.Fatalf("unexpected localDev=%q", localDev)
	}

	// Real company server hosting /api/unified-links and /api/agent-directory.
	var unifiedPosts atomic.Int32
	var unifiedDeletes atomic.Int32
	companyMux := http.NewServeMux()
	companyMux.HandleFunc("/api/unified-links", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			unifiedPosts.Add(1)
		case http.MethodDelete:
			unifiedDeletes.Add(1)
		}
		f.API.handleUnifiedLinks(w, r.WithContext(f.Ctx(owner)))
	})
	companyMux.HandleFunc("/api/agent-directory", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agents": []map[string]any{
				{
					"kind":            "connected_agent",
					"agent_id":        "agent-devbox-a",
					"target":          "agent:app-devbox-worker-a",
					"yours":           true,
					"device_id":       remoteDev,
					"device_name":     "devbox",
					"crew_id":         "remote-demo",
					"crew_name":       "Remote Demo",
					"device_tab":      "worker-a",
					"conversation_id": "conv-a",
					"chat_id":         "remote-demo:chat:worker-a",
					"name":            "Worker A",
				},
				{
					"kind":            "connected_agent",
					"agent_id":        "agent-devbox-b",
					"target":          "agent:app-devbox-worker-b",
					"yours":           true,
					"device_id":       remoteDev,
					"device_name":     "devbox",
					"crew_id":         "remote-demo",
					"crew_name":       "Remote Demo",
					"device_tab":      "worker-b",
					"conversation_id": "conv-b",
					"chat_id":         "remote-demo:chat:worker-b",
					"name":            "Worker B",
				},
			},
		})
	})
	companySrv := httptest.NewServer(companyMux)
	defer companySrv.Close()
	companyHost := normalizeCompanyServerHost(companySrv.URL)

	// SSH machine also signed in to the same company server.
	sshMux := http.NewServeMux()
	sshMux.HandleFunc("/api/desktop-connections", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_id": remoteDev,
			"connections": []map[string]any{
				{"id": "remote-srv-1", "name": "Company", "server": companySrv.URL},
			},
		})
	})
	sshMux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"workspaces": []map[string]any{
				{"id": "remote-demo", "name": "Remote Demo", "workspace_path": "Crew/remote-demo", "folder": "/home/dev/demo"},
				{"id": "remote-second", "name": "Remote Second", "workspace_path": "Crew/remote-second", "folder": "/home/dev/second"},
			},
		})
	})
	sshMux.HandleFunc("/api/agent-directory", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": []map[string]any{}})
	})
	sshMux.HandleFunc("/api/crews/", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	sshConnID := "sshconn11223344556677889900aa"
	srvConnID := "srvconn11223344556677889900bb"
	startFakeSSHTunnelServer(t, sshConnID, sshMux)
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: srvConnID, Name: "Company", Server: companySrv.URL, User: UserInfo{ID: owner, Username: "dev"}},
		{ID: sshConnID, Name: "devbox", Server: "ssh://dev@example.com", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}, User: UserInfo{ID: owner, Username: "dev"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Seed a legacy machine:ssh:<connID>:remote-demo link with scoped agents.
	if err := mutateProjectRuntimeManifest(t.Context(), crewProfileID, macProjPath, func(manifest, _ map[string]any) (bool, error) {
		manifest["linked_machine_projects"] = []savedLinkedMachineProject{
			{
				Side:         linkedMachineSideSSH,
				ConnectionID: sshConnID,
				MachineName:  "devbox",
				ProjectID:    "remote-demo",
				ProjectName:  "Remote Demo",
				Workspace:    "Crew/remote-demo",
				Folder:       "/home/dev/demo",
				Agents:       []string{"remote-demo:chat:worker-a"},
				LinkedBack:   true,
			},
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}

	ctx := f.Ctx(owner)

	// 1. crewReachFrom automatically upgrades machine:ssh: -> machine:device: and upserts to POST /api/unified-links preserving agent scope.
	reach, err := crewReachFrom(ctx, macProjPath)
	if err != nil {
		t.Fatalf("crewReachFrom: %v", err)
	}
	if unifiedPosts.Load() != 1 {
		t.Fatalf("expected 1 POST /api/unified-links upsert on migration, got %d", unifiedPosts.Load())
	}
	savedAfter, err := readSavedLinkedMachineProjects(ctx, macProjPath)
	if err != nil || len(savedAfter) != 1 {
		t.Fatalf("expected 1 migrated link on disk, got %+v err=%v", savedAfter, err)
	}
	if savedAfter[0].Side != linkedMachineSideDevice || savedAfter[0].DeviceID != remoteDev || savedAfter[0].CompanyServer != companyHost {
		t.Fatalf("expected migrated device link (device=%s server=%s), got %+v", remoteDev, companyHost, savedAfter[0])
	}
	if len(savedAfter[0].Agents) != 1 || savedAfter[0].Agents[0] != "remote-demo:chat:worker-a" {
		t.Fatalf("expected preserved agent scope [remote-demo:chat:worker-a], got %+v", savedAfter[0].Agents)
	}

	// Verify canonical graph on the company server has the exact edge + agent scope.
	unifiedLinksMu.Lock()
	graphDoc, err := readUnifiedLinkGraphLocked(owner)
	unifiedLinksMu.Unlock()
	if err != nil || len(graphDoc.Links) != 1 {
		t.Fatalf("expected 1 canonical link in server graph, got %+v err=%v", graphDoc, err)
	}
	if len(graphDoc.Links[0].Agents) != 1 || graphDoc.Links[0].Agents[0] != "remote-demo:chat:worker-a" {
		t.Fatalf("expected server graph edge to preserve agent scope, got %+v", graphDoc.Links[0])
	}

	// Scoped reach admits Worker A on company server and refuses unpermitted Worker B.
	rowWorkerA := map[string]any{
		"kind": "connected_agent", "yours": true, "agent_id": "agent-devbox-a",
		"target": "network:" + srvConnID + ":agent:app-devbox-worker-a",
		"device_id": remoteDev, "crew_id": "remote-demo", "device_tab": "worker-a", "conversation_id": "conv-a",
	}
	rowWorkerB := map[string]any{
		"kind": "connected_agent", "yours": true, "agent_id": "agent-devbox-b",
		"target": "network:" + srvConnID + ":agent:app-devbox-worker-b",
		"device_id": remoteDev, "crew_id": "remote-demo", "device_tab": "worker-b", "conversation_id": "conv-b",
	}
	if !reach.keepsRow(rowWorkerA, nil, nil, nil) {
		t.Fatal("expected migrated scoped link to admit worker-a")
	}
	if reach.keepsRow(rowWorkerB, nil, nil, nil) {
		t.Fatal("expected migrated scoped link to keep worker-b refused")
	}

	// 2. Idempotency: repeated crewReachFrom and appendLinkedMachineProjects perform zero extra POSTs and do not duplicate in available.
	if _, err := crewReachFrom(ctx, macProjPath); err != nil {
		t.Fatal(err)
	}
	linkedList, availList := appendLinkedMachineProjects(ctx, owner, macProjPath, nil, nil)
	if unifiedPosts.Load() != 1 {
		t.Fatalf("expected idempotent migration (still 1 POST), got %d", unifiedPosts.Load())
	}
	if len(linkedList) != 1 || linkedList[0].DeviceID != remoteDev || linkedList[0].ConnectionID != sshConnID {
		t.Fatalf("expected 1 linked device item enriched with ssh connection_id, got %+v", linkedList)
	}
	for _, ap := range availList {
		if ap.ID == "remote-demo" {
			t.Fatalf("migrated project remote-demo must not reappear in available: %+v", availList)
		}
	}

	// markLinkedMachineProjects still hides the migrated SSH project in the left menu.
	desktopProjs := []desktopProject{{ID: "remote-demo", Name: "Remote Demo"}}
	markLinkedMachineProjects(ctx, owner, sshConnID, desktopProjs)
	if desktopProjs[0].ListedIn != "mac-proj-1" {
		t.Fatalf("expected markLinkedMachineProjects to mark migrated link ListedIn=mac-proj-1, got %+v", desktopProjs)
	}

	// 3. Linking a second SSH project when both sides share a company server directly upgrades to machine:device: + upserts.
	secondRef := formatLinkedMachineTarget(linkedMachineSideSSH, sshConnID, "remote-second")
	savedSecond, _, err := saveLinkedMachineProject(ctx, owner, "mac-proj-1", macProjPath, secondRef, linkedMachineSaveMeta{}, nil, false)
	if err != nil {
		t.Fatalf("saveLinkedMachineProject second: %v", err)
	}
	if savedSecond.DeviceID != remoteDev || savedSecond.WorkspacePath != formatLinkedMachineTarget(linkedMachineSideDevice, remoteDev, "remote-second") {
		t.Fatalf("expected direct upgrade to machine:device: on save, got %+v", savedSecond)
	}
	if unifiedPosts.Load() != 2 {
		t.Fatalf("expected 2 total POST /api/unified-links upserts, got %d", unifiedPosts.Load())
	}

	// 4. Removing the migrated link deletes it both locally and from DELETE /api/unified-links.
	if _, err := removeLinkedMachineProject(ctx, owner, "mac-proj-1", macProjPath, savedAfter[0].targetRef(), false); err != nil {
		t.Fatalf("removeLinkedMachineProject: %v", err)
	}
	if unifiedDeletes.Load() != 1 {
		t.Fatalf("expected 1 DELETE /api/unified-links on unlink, got %d", unifiedDeletes.Load())
	}
	reachAfterDelete, err := crewReachFrom(ctx, macProjPath)
	if err != nil {
		t.Fatal(err)
	}
	if reachAfterDelete.keepsRow(rowWorkerA, nil, nil, nil) {
		t.Fatal("expected unlinked migrated project to lose reach (not resurrected by mirror)")
	}
}

func TestSSHLinkOfflineAndNoServerFallback(t *testing.T) {
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	t.Setenv("AGENTWORKS_STATE_ROOT", f.State)
	resetUnifiedDirectoryVersionForTest()
	resetDesktopMachineIDCacheForTest()
	invalidateDesktopAgentNetworkCache("", "")
	t.Cleanup(func() {
		resetUnifiedDirectoryVersionForTest()
		resetDesktopMachineIDCacheForTest()
		invalidateDesktopAgentNetworkCache("", "")
	})

	owner := fixtureUserA
	macProjPath := f.Layout.CrewPhysical(owner, "mac-offline-1")
	f.put(macProjPath+"/product.json", `{"schema_version":1,"product":"work","id":"mac-offline-1","title":"Mac Offline","session_id":"work:project:mac-offline-1","owner_id":"`+owner+`"}`)
	f.put(macProjPath+"/workflow.json", `{"schema_version":1,"id":"mac-offline-1","label":"Mac Offline","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "mac-offline-1", OwnerID: owner, ProjectID: "mac-offline-1"}); err != nil {
		t.Fatal(err)
	}

	var logMu sync.Mutex
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&lockedTestLogWriter{mu: &logMu, buf: &logBuf})
	t.Cleanup(func() { log.SetOutput(origOut) })

	var remoteCompanyMu sync.Mutex
	var remoteCompanyURL string
	sshMux := http.NewServeMux()
	sshMux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"workspaces": []map[string]any{
				{"id": "remote-only", "name": "Remote Only", "workspace_path": "Crew/remote-only"},
			},
		})
	})
	sshMux.HandleFunc("/api/desktop-connections", func(w http.ResponseWriter, r *http.Request) {
		remoteCompanyMu.Lock()
		u := remoteCompanyURL
		remoteCompanyMu.Unlock()
		conns := []map[string]any{}
		if u != "" {
			conns = append(conns, map[string]any{"id": "r-srv", "name": "Company", "server": u})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"device_id": "offline-devbox-1", "connections": conns})
	})
	sshMux.HandleFunc("/api/crews/", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	sshConnID := "sshoffline11223344556677889900"
	startFakeSSHTunnelServer(t, sshConnID, sshMux)
	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: sshConnID, Name: "offline-box", Server: "ssh://dev@example.com", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}, User: UserInfo{ID: owner, Username: "dev"}},
	}); err != nil {
		t.Fatal(err)
	}

	ctx := f.Ctx(owner)
	sshRef := formatLinkedMachineTarget(linkedMachineSideSSH, sshConnID, "remote-only")

	// Case A: No company server on Mac -> saves machine:ssh: fallback and logs reason=offline_fallback.
	item, _, err := saveLinkedMachineProject(ctx, owner, "mac-offline-1", macProjPath, sshRef, linkedMachineSaveMeta{SkipLinkBack: true}, nil, false)
	if err != nil {
		t.Fatalf("saveLinkedMachineProject offline: %v", err)
	}
	if item.WorkspacePath != sshRef {
		t.Fatalf("expected offline fallback target %s, got %s", sshRef, item.WorkspacePath)
	}
	reach, err := crewReachFrom(ctx, macProjPath)
	if err != nil {
		t.Fatal(err)
	}
	sshRow := map[string]any{
		"kind": "connected_agent", "yours": true, "connection_kind": "ssh",
		"target": "network:" + sshConnID + ":agent:worker-1", "crew_id": "remote-only",
	}
	if !reach.keepsRow(sshRow, nil, nil, nil) {
		t.Fatal("expected offline fallback machine:ssh: link to admit direct SSH row")
	}
	logMu.Lock()
	logs := logBuf.String()
	logMu.Unlock()
	if !strings.Contains(logs, "[CREW_LINK]") || !strings.Contains(logs, "[CREW_REACH]") || !strings.Contains(logs, "reason=offline_fallback") {
		t.Fatalf("expected [CREW_LINK] and [CREW_REACH] logs with reason=offline_fallback, got:\n%s", logs)
	}

	// Case B: Company server configured on both sides, but temporarily returning 503 -> defers migration safely without losing machine:ssh:.
	var serverUp atomic.Bool
	companyMux := http.NewServeMux()
	companyMux.HandleFunc("/api/unified-links", func(w http.ResponseWriter, r *http.Request) {
		if !serverUp.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		f.API.handleUnifiedLinks(w, r.WithContext(f.Ctx(owner)))
	})
	companyMux.HandleFunc("/api/agent-directory", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": []map[string]any{}})
	})
	companySrv := httptest.NewServer(companyMux)
	defer companySrv.Close()
	remoteCompanyMu.Lock()
	remoteCompanyURL = companySrv.URL
	remoteCompanyMu.Unlock()

	if err := writeDesktopConnections(owner, []desktopConnection{
		{ID: "srv-flaky-1", Name: "Company", Server: companySrv.URL, User: UserInfo{ID: owner, Username: "dev"}},
		{ID: sshConnID, Name: "offline-box", Server: "ssh://dev@example.com", Kind: desktopConnectionKindSSH, SSH: &desktopSSHConfig{Target: "dev@example.com"}, User: UserInfo{ID: owner, Username: "dev"}},
	}); err != nil {
		t.Fatal(err)
	}
	resetUnifiedDirectoryVersionForTest()
	if _, err := crewReachFrom(ctx, macProjPath); err != nil {
		t.Fatal(err)
	}
	savedWhileDown, err := readSavedLinkedMachineProjects(ctx, macProjPath)
	if err != nil || len(savedWhileDown) != 1 || savedWhileDown[0].Side != linkedMachineSideSSH {
		t.Fatalf("expected machine:ssh: preserved while company server 503, got %+v err=%v", savedWhileDown, err)
	}

	// Once company server recovers, migration succeeds automatically on next check!
	serverUp.Store(true)
	resetUnifiedDirectoryVersionForTest()
	if _, err := crewReachFrom(ctx, macProjPath); err != nil {
		t.Fatal(err)
	}
	savedRecovered, err := readSavedLinkedMachineProjects(ctx, macProjPath)
	if err != nil || len(savedRecovered) != 1 || savedRecovered[0].Side != linkedMachineSideDevice || savedRecovered[0].DeviceID != "offline-devbox-1" {
		t.Fatalf("expected machine:ssh: to upgrade once company server recovered, got %+v err=%v", savedRecovered, err)
	}
}

type lockedTestLogWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *lockedTestLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func startFakeSSHTunnelServer(t *testing.T, connID string, handler http.Handler) {
	t.Helper()
	sockDir, err := os.MkdirTemp("", "aw-unified-ssh-")
	if err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "agent.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = os.RemoveAll(sockDir)
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	readyCh := make(chan struct{})
	close(readyCh)
	sshTunnels.mu.Lock()
	sshTunnels.entries[connID] = &sshTunnelEntry{
		id:           connID,
		localSock:    sockPath,
		sessionToken: "ssh-unified-test-jwt",
		state:        "online",
		readyCh:      readyCh,
	}
	sshTunnels.mu.Unlock()
	t.Cleanup(func() {
		sshTunnels.mu.Lock()
		delete(sshTunnels.entries, connID)
		sshTunnels.mu.Unlock()
		_ = srv.Close()
		_ = ln.Close()
		_ = os.RemoveAll(sockDir)
		resetDesktopAgentNetworkCacheForTest()
	})
}

// saveUnifiedAppAgent registers one open app chat of user on device, in the device's project crewID. twin is the
// server project the Mac reported as that project's online copy ("" when the project is not paired).
func saveUnifiedAppAgent(t *testing.T, id, user, device, crewID, twin string) {
	t.Helper()
	info := &agentRuntimeInfo{CrewID: crewID, CrewName: crewID, ChatOpen: true, TeamProject: firstNonEmptyTrimmed(twin, crewID)}
	if err := saveAgentRegistration(t.Context(), namedMessageAgent{
		ID:           id,
		UserID:       user,
		Name:         "app-" + id,
		Label:        "Worker " + id,
		EverAttached: true,
		Attachment: &namedAgentAttachment{
			ID:            "attach-" + id,
			DeliveryRoute: appAgentDeliveryRoute,
			Provider:      "agentworks",
			DeviceID:      device,
			SessionID:     "chat-" + id,
			ConnectionID:  "website:live-" + id,
			RuntimeInfo:   info,
		},
	}); err != nil {
		t.Fatal(err)
	}
}

// putUnifiedServerProject creates a Crew on the server owned by owner. macPeer, when set, makes it the online copy of
// that Mac project (the pairing record the Mac's "Reach it from your phone and the web" writes).
func putUnifiedServerProject(t *testing.T, f *multiUserFixture, owner, id, macPeer string) string {
	t.Helper()
	root := f.Layout.CrewPhysical(owner, id)
	f.put(root+"/product.json", `{"schema_version":1,"product":"work","id":"`+id+`","title":"`+id+`","session_id":"work:project:`+id+`","owner_id":"`+owner+`"}`)
	f.put(root+"/workflow.json", `{"schema_version":1,"id":"`+id+`","label":"`+id+`","capabilities":{}}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: id, OwnerID: owner, ProjectID: id}); err != nil {
		t.Fatal(err)
	}
	if macPeer != "" {
		if err := crewroot.WriteSync(id, crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "pair-" + id, PeerProjectID: macPeer, MacName: "Owner's Mac"}); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func newUnifiedHubFixture(t *testing.T) *multiUserFixture {
	t.Helper()
	f := newMultiUserFixture(t, sharedIdentityLayout())
	t.Setenv("AGENTWORKS_STATE_DIR", f.State)
	t.Setenv("AGENTWORKS_STATE_ROOT", f.State)
	resetUnifiedDirectoryVersionForTest()
	t.Cleanup(resetUnifiedDirectoryVersionForTest)
	return f
}

// unifiedHubCall sends one request to /api/unified-directory or /api/unified-links as user.
func unifiedHubCall(t *testing.T, f *multiUserFixture, user, method, target string, body any) (int, map[string]any) {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	req.Host = "acme.example.com"
	req = req.WithContext(f.Ctx(user))
	rec := httptest.NewRecorder()
	if strings.HasPrefix(target, "/api/unified-directory") {
		f.API.handleUnifiedDirectory(rec, req)
	} else {
		f.API.handleUnifiedLinks(rec, req)
	}
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func unifiedHubDirectory(t *testing.T, f *multiUserFixture, user string) unifiedDirectoryResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/unified-directory", nil)
	req.Host = "acme.example.com"
	req = req.WithContext(f.Ctx(user))
	rec := httptest.NewRecorder()
	f.API.handleUnifiedDirectory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/unified-directory as %s: %d %s", user, rec.Code, rec.Body.String())
	}
	var dir unifiedDirectoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func unifiedRefusalReason(out map[string]any) string {
	failure, _ := out["error"].(map[string]any)
	return stringField(failure["reason"])
}

// #7454: a Mac project and its online copy on the server are one project. The unified directory lists it once (so
// the # picker never shows it twice), carrying the other half as its pair, whether or not the Mac's chats are
// registered right now.
func TestUnifiedDirectoryListsPairedProjectOnce(t *testing.T) {
	f := newUnifiedHubFixture(t)
	owner := fixtureUserA
	putUnifiedServerProject(t, f, owner, "twin-on", "mac-on")   // its Mac's chats are registered
	putUnifiedServerProject(t, f, owner, "twin-off", "mac-off") // its Mac has no registered chats
	putUnifiedServerProject(t, f, owner, "solo", "")
	saveUnifiedAppAgent(t, "mac-on-1", owner, "device-a", "mac-on", "twin-on")
	saveUnifiedAppAgent(t, "mac-on-2", owner, "device-a", "mac-on", "twin-on")

	dir := unifiedHubDirectory(t, f, owner)
	count := func(ids ...string) int {
		n := 0
		for _, p := range dir.Projects {
			if slices.Contains(ids, p.ProjectID) {
				n++
			}
		}
		return n
	}
	if n := count("twin-on", "mac-on"); n != 1 {
		t.Fatalf("paired project with a registered Mac listed %d times, want once: %+v", n, dir.Projects)
	}
	if n := count("twin-off", "mac-off"); n != 1 {
		t.Fatalf("paired project without a registered Mac listed %d times, want once: %+v", n, dir.Projects)
	}
	for _, p := range dir.Projects {
		switch p.ProjectID {
		case "mac-on":
			if p.HostKind != unifiedHostKindDevice || p.DeviceID != "device-a" || p.AgentCount != 2 || p.Paired == nil ||
				p.Paired.HostKind != unifiedHostKindServer || p.Paired.ProjectID != "twin-on" {
				t.Fatalf("paired Mac project should be listed on its Mac with its online copy as the pair: %+v %+v", p, p.Paired)
			}
		case "twin-off":
			if p.HostKind != unifiedHostKindServer || p.Paired == nil || p.Paired.HostKind != unifiedHostKindDevice || p.Paired.ProjectID != "mac-off" {
				t.Fatalf("online copy of an unregistered Mac project should carry its Mac project as the pair: %+v %+v", p, p.Paired)
			}
		case "solo":
			if p.HostKind != unifiedHostKindServer || p.Paired != nil {
				t.Fatalf("an unpaired server project must not carry a pair: %+v", p)
			}
		}
	}
	if count("solo") != 1 {
		t.Fatalf("unpaired server project missing: %+v", dir.Projects)
	}
}

// #7454: linking a project to its own other half (a server project to the Mac project it is the online copy of) is
// refused as paired_project; the same Mac project links to an unrelated server project of the same owner.
func TestUnifiedLinksRefusePairedSelfLink(t *testing.T) {
	f := newUnifiedHubFixture(t)
	owner := fixtureUserA
	putUnifiedServerProject(t, f, owner, "twin-on", "mac-on")
	putUnifiedServerProject(t, f, owner, "solo", "")
	saveUnifiedAppAgent(t, "mac-on-1", owner, "device-a", "mac-on", "twin-on")
	// A Mac project that the server has no pairing record for, but whose Mac reports its online copy.
	putUnifiedServerProject(t, f, owner, "reported-twin", "")
	saveUnifiedAppAgent(t, "mac-rep-1", owner, "device-a", "mac-rep", "reported-twin")

	macOn := map[string]any{"host_kind": "device", "device_id": "device-a", "project_id": "mac-on"}
	for _, tc := range []struct {
		name     string
		from, to map[string]any
	}{
		{"server pairing record", map[string]any{"host_kind": "server", "project_id": "twin-on"}, macOn},
		{"either direction", macOn, map[string]any{"host_kind": "server", "project_id": "twin-on"}},
		{"reported by the Mac", map[string]any{"host_kind": "device", "device_id": "device-a", "project_id": "mac-rep"}, map[string]any{"host_kind": "server", "project_id": "reported-twin"}},
	} {
		code, out := unifiedHubCall(t, f, owner, http.MethodPost, "/api/unified-links", map[string]any{"from": tc.from, "to": tc.to})
		if code != http.StatusBadRequest || unifiedRefusalReason(out) != "paired_project" {
			t.Fatalf("%s: paired self-link = %d %v, want 400 paired_project", tc.name, code, out)
		}
	}
	// Same owner, same device, same Mac project: an unrelated server project links, so the refusal above is the pair.
	if code, out := unifiedHubCall(t, f, owner, http.MethodPost, "/api/unified-links", map[string]any{"from": map[string]any{"host_kind": "server", "project_id": "solo"}, "to": macOn}); code != http.StatusOK {
		t.Fatalf("link to an unrelated server project: %d %v", code, out)
	}
	if dir := unifiedHubDirectory(t, f, owner); len(dir.Links) != 1 {
		t.Fatalf("want only the unrelated link saved, got %+v", dir.Links)
	}
}

// #7454: a link is one person's own and joins agents only. The owner linking their Team project to a private Mac
// project shows nothing of that Mac to a teammate, the Mac's agent stays Private (#7404), and a teammate cannot link
// the owner's Team project into their own graph.
func TestUnifiedLinksKeepTeamAwayFromPrivateDeviceAgents(t *testing.T) {
	f := newUnifiedHubFixture(t)
	owner, teammate := fixtureUserA, fixtureUserB
	// The owner's Mac Crew, reachable online and with a Team the teammate joined.
	teamRoot := putUnifiedServerProject(t, f, owner, "team-s", "team-mac")
	if err := writeCrewTeam(crewTeam{ProjectID: "team-s", OwnerID: owner, On: true, People: []crewTeamPerson{{UserID: teammate}}}); err != nil {
		t.Fatal(err)
	}
	// The teammate really is in this Team with access to the project, so the refusals below come from the link rule.
	if !crewProjectOwnedByCaller(teammate, teamRoot) {
		t.Fatal("setup: the teammate should have Team access to the project")
	}
	saveUnifiedAppAgent(t, "private-1", owner, "device-a", "private-mac", "")
	saveUnifiedAppAgent(t, "mate-1", teammate, "device-b", "mate-mac", "")

	if code, out := unifiedHubCall(t, f, owner, http.MethodPost, "/api/unified-links", map[string]any{
		"from": map[string]any{"host_kind": "server", "project_id": "team-s"},
		"to":   map[string]any{"host_kind": "device", "device_id": "device-a", "project_id": "private-mac"},
	}); code != http.StatusOK {
		t.Fatalf("owner links their Team project to their private Mac project: %d %v", code, out)
	}

	// The teammate's directory and links hold nothing of the owner's Mac or the owner's link.
	dirMate := unifiedHubDirectory(t, f, teammate)
	for _, a := range dirMate.Agents {
		if a.AgentID == "private-1" || a.DeviceID == "device-a" {
			t.Fatalf("teammate sees the owner's private Mac agent: %+v", a)
		}
	}
	for _, p := range dirMate.Projects {
		if p.DeviceID == "device-a" || p.ProjectID == "team-s" {
			t.Fatalf("teammate's unified directory lists the owner's project: %+v", p)
		}
	}
	if len(dirMate.Links) != 0 {
		t.Fatalf("teammate sees the owner's link: %+v", dirMate.Links)
	}
	// Nor does the linked agent reach the teammate through the agent directory; for the owner it stays Private.
	ctx := t.Context()
	snap, err := readAgentMessageSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range namedMessageAgentDirectory(f.Ctx(teammate), teammate, snap, false)["agents"].([]map[string]any) {
		if row["agent_id"] == "private-1" || row["target"] == "agent:app-private-1" {
			t.Fatalf("teammate's agent directory lists the owner's private Mac agent: %v", row)
		}
	}
	ownerSees := false
	for _, row := range namedMessageAgentDirectory(f.Ctx(owner), owner, snap, false)["agents"].([]map[string]any) {
		if row["agent_id"] == "private-1" {
			ownerSees = true
			if row["published"] != false {
				t.Fatalf("linking published the owner's agent: %v", row)
			}
		}
	}
	if !ownerSees {
		t.Fatal("setup: the owner's own directory should list their Mac agent")
	}

	// Team access is not ownership: the teammate cannot put the owner's Team project into their own link graph
	// (before #7454 a joined member of a Mac Crew's Team passed this check).
	mateMac := map[string]any{"host_kind": "device", "device_id": "device-b", "project_id": "mate-mac"}
	if code, out := unifiedHubCall(t, f, teammate, http.MethodPost, "/api/unified-links", map[string]any{"from": map[string]any{"host_kind": "server", "project_id": "team-s"}, "to": mateMac}); code != http.StatusForbidden || unifiedRefusalReason(out) != "not_owner" {
		t.Fatalf("teammate links the owner's Team project = %d %v, want 403 not_owner", code, out)
	}
	// Their own two projects on their own device link.
	if code, out := unifiedHubCall(t, f, teammate, http.MethodPost, "/api/unified-links", map[string]any{"from": mateMac, "to": map[string]any{"host_kind": "device", "device_id": "device-b", "project_id": "mate-other"}}); code != http.StatusOK {
		t.Fatalf("teammate links their own projects: %d %v", code, out)
	}
	if code, out := unifiedHubCall(t, f, owner, http.MethodGet, "/api/unified-links", nil); code != http.StatusOK || len(out["links"].([]any)) != 1 {
		t.Fatalf("owner's links changed by the teammate: %d %v", code, out)
	}
}

// #7479: deleted/orphaned owner records whose product.json no longer exists on disk (or have an empty title)
// must never appear in GET /api/unified-directory as raw UUIDs.
func TestUnifiedDirectoryExcludesDeletedAndOrphanedServerProjects(t *testing.T) {
	f := newUnifiedHubFixture(t)
	owner := fixtureUserA
	putUnifiedServerProject(t, f, owner, "live-proj", "")
	// Orphaned owner record: no product.json on disk.
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   crewProfileID,
		Folder:    "397a1558-b91d-4edb-b468-c99cb3d00001",
		OwnerID:   owner,
		ProjectID: "397a1558-b91d-4edb-b468-c99cb3d00001",
	}); err != nil {
		t.Fatalf("register orphaned owner record: %v", err)
	}
	// Empty-title manifest record: should not fall back to raw UUID.
	emptyRoot := "Crew/49121ca0-5eb7-43cc-be87-2f0d61a00002"
	f.put(emptyRoot+"/product.json", `{"schema_version":1,"product":"work","id":"49121ca0-5eb7-43cc-be87-2f0d61a00002","title":"","owner_id":"`+owner+`"}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product:   crewProfileID,
		Folder:    "49121ca0-5eb7-43cc-be87-2f0d61a00002",
		OwnerID:   owner,
		ProjectID: "49121ca0-5eb7-43cc-be87-2f0d61a00002",
	}); err != nil {
		t.Fatalf("register empty-title owner record: %v", err)
	}

	dir := unifiedHubDirectory(t, f, owner)
	foundLive := false
	for _, p := range dir.Projects {
		if p.ProjectID == "live-proj" {
			foundLive = true
		}
		if p.ProjectID == "397a1558-b91d-4edb-b468-c99cb3d00001" || p.ProjectID == "49121ca0-5eb7-43cc-be87-2f0d61a00002" {
			t.Fatalf("deleted/orphaned project leaked into unified directory: %+v", p)
		}
	}
	if !foundLive {
		t.Fatalf("expected live-proj in unified directory, got: %+v", dir.Projects)
	}
}
