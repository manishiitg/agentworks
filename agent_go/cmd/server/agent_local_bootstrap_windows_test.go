//go:build windows

package server

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"golang.org/x/sys/windows"
)

type lockedWinBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedWinBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedWinBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestLocalAgentSocketWindowsDACLFirstInstanceAndClientVerify(t *testing.T) {
	if !pathStrictlyOutside(`D:\workspace-docs`, `C:\Users\example\state`) {
		t.Fatal("expected distinct Windows drive volumes to be strictly outside each other")
	}
	if pathStrictlyOutside(`C:\workspace-docs`, `C:\workspace-docs\sub`) {
		t.Fatal("expected nested Windows subdir to be rejected")
	}
	_ = newTriggerLinkEnv(t)
	// Close cached MCP OAuth SQLite handles before t.TempDir() runs RemoveAll on Windows.
	t.Cleanup(func() {
		mcpOAuthHandles.Lock()
		for p, db := range mcpOAuthHandles.byPath {
			_ = db.Close()
			delete(mcpOAuthHandles.byPath, p)
		}
		mcpOAuthHandles.Unlock()
	})
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("DEFAULT_USER_ID", "owner")
	t.Setenv("AUTH_SECRET", "local-win-pipe-fixture-key")
	t.Setenv("APPDATA", t.TempDir())
	localAppLogin.family, localAppLogin.access = "", ""

	var logs lockedWinBuffer
	prevOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prevOut) })
	logOnChangeLast.Delete("local_bootstrap|allow|windows")

	pipePath, err := agentworksclient.LocalAppSocketPath()
	if err != nil {
		t.Fatalf("LocalAppSocketPath: %v", err)
	}
	if !strings.HasPrefix(pipePath, `\\.\pipe\agentworks-local-app-`) {
		t.Fatalf("unexpected Windows pipe path: %q", pipePath)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/external/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		if !fromLocalAppSocket(r) {
			http.Error(w, "missing local socket context", http.StatusForbidden)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, "missing injected bearer token", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/workflows", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	ln, err := serveLocalAgentSocket(mux, pipePath)
	if err != nil {
		t.Fatalf("serveLocalAgentSocket: %v", err)
	}
	defer ln.Close()

	// 1. First-instance (anti-squatting) check: a second listener on the same pipe
	// name must fail closed with reason=pipe_already_exists.
	if dup, err := listenLocalAgentSocket(pipePath); dup != nil || err == nil {
		if dup != nil {
			dup.Close()
		}
		t.Fatal("expected duplicate listener on same pipe name to be refused")
	} else if !strings.Contains(err.Error(), "pipe_already_exists") {
		t.Fatalf("expected pipe_already_exists error, got: %v", err)
	}
	if !strings.Contains(logs.String(), "event=local_bootstrap_refused os=windows reason=pipe_already_exists") {
		t.Fatalf("expected pipe_already_exists refusal log, got:\n%s", logs.String())
	}

	// 2. DACL check on the live pipe handle: owner == current user, protected DACL,
	// ONLY current user SID and SYSTEM ACEs (NO BA, Users, Everyone, Authenticated Users).
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rawConn, err := winio.DialPipeAccessImpLevel(ctx, pipePath, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
	if err != nil {
		t.Fatalf("DialPipeAccessImpLevel: %v", err)
	}
	fdConn, ok := rawConn.(interface{ Fd() uintptr })
	if !ok {
		rawConn.Close()
		t.Fatal("pipe connection does not expose Fd()")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(fdConn.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	_ = rawConn.Close()
	if err != nil {
		t.Fatalf("GetSecurityInfo: %v", err)
	}
	defer runtime.KeepAlive(sd)
	currentUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	ownerSID, _, err := sd.Owner()
	if err != nil {
		t.Fatalf("sd.Owner: %v", err)
	}
	if !ownerSID.Equals(currentUser.User.Sid) {
		t.Fatalf("pipe owner SID %s != current user SID %s", ownerSID.String(), currentUser.User.Sid.String())
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		t.Fatalf("sd.DACL: acl=%v err=%v", acl, err)
	}
	sawUser, sawSystem := false, false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Fatalf("GetAce(%d): %v", i, err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatalf("unexpected ACE type %d", ace.Header.AceType)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		switch {
		case sid.Equals(currentUser.User.Sid):
			sawUser = true
		case sid.IsWellKnown(windows.WinLocalSystemSid):
			sawSystem = true
		case sid.IsWellKnown(windows.WinBuiltinAdministratorsSid):
			t.Fatalf("pipe DACL must NOT include Administrators (BA) ACE (%s)", sid.String())
		default:
			t.Fatalf("pipe DACL contains unexpected principal SID %s", sid.String())
		}
	}
	if !sawUser || !sawSystem {
		t.Fatalf("expected both current user (%t) and SYSTEM (%t) ACEs in pipe DACL", sawUser, sawSystem)
	}

	// 3. Client LoadLocalAppConfig (tokenless) + shared localAppSocketHandler allowlist
	// + logOnChange (one allow log across multiple requests).
	cfg, _, err := agentworksclient.LoadLocalAppConfig()
	if err != nil {
		t.Fatalf("LoadLocalAppConfig: %v", err)
	}
	if cfg.Server != agentworksclient.LocalAppServer || cfg.Token != "" || cfg.RefreshToken != "" {
		t.Fatalf("expected tokenless local app config, got %+v", cfg)
	}
	httpClient := &http.Client{Timeout: 3 * time.Second, Transport: agentworksclient.LocalAppTransport()}
	for i := 0; i < 2; i++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Server+"/api/external/v1/ping", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("client allowed request %d failed: %v", i, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("client allowed request %d status = %d, want 200", i, resp.StatusCode)
		}
	}
	reqBlocked, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Server+"/api/workflows", nil)
	if err != nil {
		t.Fatal(err)
	}
	respBlocked, err := httpClient.Do(reqBlocked)
	if err != nil {
		t.Fatalf("client blocked request failed: %v", err)
	}
	respBlocked.Body.Close()
	if respBlocked.StatusCode != http.StatusNotFound {
		t.Fatalf("non-messaging route status = %d, want 404", respBlocked.StatusCode)
	}
	if got := strings.Count(logs.String(), "[AGENTBRIDGE] event=local_bootstrap_allow os=windows"); got != 1 {
		t.Fatalf("expected allow log once via logOnChange, got %d:\n%s", got, logs.String())
	}
}
