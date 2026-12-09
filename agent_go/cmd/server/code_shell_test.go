package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/gorilla/websocket"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func TestCodeShellIsOwnerOnly(t *testing.T) {
	api, _ := newCodePrivacyFixture(t)
	target := func(userID string) (string, string, int) {
		req := mux.SetURLVars(profileRouteRequest(http.MethodGet, "/x", nil, userID), map[string]string{"project_id": "c0de0001-0000"})
		_, shellID, root, status, _ := api.codeShellTarget(req)
		return shellID, root, status
	}
	ownerShell, root, status := target("owner")
	if status != 0 || root != codePrivacyOwnerRoot || !strings.HasPrefix(ownerShell, "code-") || len(ownerShell) > 48 {
		t.Fatalf("owner shell = %q %q %d", ownerShell, root, status)
	}
	// Code is owner-only: nobody else reaches the owner's terminal, whatever the share list says.
	if _, _, status := target("other"); status != http.StatusNotFound {
		t.Fatalf("a stranger reached the shell: %d", status)
	}
}

func TestCodeShellFolderGuardIsTheProjectOnly(t *testing.T) {
	api, _ := newCodePrivacyFixture(t)
	// A Crew is writable only once its folder and private-record folder exist, as creation makes them
	// (SyncWriteGrants drops a registered Crew whose folders are missing).
	docs := t.TempDir()
	t.Setenv("WORKSPACE_DOCS_PATH", docs)
	private, _ := crewroot.PrivateRoot(docs, "c0de0001-0000")
	for _, dir := range []string{filepath.Join(docs, codePrivacyOwnerRoot), private} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	guard := api.codeShellFolderGuard(ctx, "owner", codePrivacyOwnerRoot)
	// The project folder may be listed with and without its trailing slash; nothing else is writable.
	if !guard.Enabled || len(guard.WritePaths) == 0 {
		t.Fatalf("writes = %v", guard.WritePaths)
	}
	for _, write := range guard.WritePaths {
		if strings.TrimSuffix(write, "/") != codePrivacyOwnerRoot {
			t.Fatalf("writes = %v", guard.WritePaths)
		}
	}
	for _, read := range guard.ReadPaths {
		if !strings.HasPrefix(read, codePrivacyOwnerRoot) && !strings.HasSuffix(read, "/") {
			t.Fatalf("unexpected read %q", read)
		}
		if strings.Contains(read, "_users/") && !strings.HasPrefix(read, codePrivacyOwnerRoot) {
			t.Fatalf("the shell reads another user's tree: %q", read)
		}
	}
}

// Losing access closes an open shell at once: unsharing or demoting a person
// stops only their shell, deleting the Code stops everyone's.
func TestRevokedCodeShellsAreStoppedAndClosed(t *testing.T) {
	previous := codeShellStop
	var stopped []string
	codeShellStop = func(_ context.Context, id string) error {
		stopped = append(stopped, id)
		return nil
	}
	t.Cleanup(func() { codeShellStop = previous })
	codeShells.Lock()
	saved := codeShells.byID
	codeShells.byID = map[string]*codeShellState{}
	codeShells.Unlock()
	t.Cleanup(func() {
		codeShells.Lock()
		codeShells.byID = saved
		codeShells.Unlock()
	})

	ownerShell := codeShellID("owner", "p1", "owner", 1)
	editorShell := codeShellID("owner", "p1", "editor", 1)
	otherCode := codeShellID("owner", "p2", "editor", 1)
	codeShellTrack(ownerShell, "owner", "p1", "owner")
	codeShellTrack(editorShell, "owner", "p1", "editor")
	codeShellTrack(otherCode, "owner", "p2", "editor")

	if got := stopCodeShellsFor("owner", "p1", []string{"editor"}); len(got) != 1 || got[0] != editorShell {
		t.Fatalf("unshare stopped %v, want only the editor's shell", got)
	}
	if got := stopCodeShellsFor("owner", "p1", nil); len(got) != 1 || got[0] != ownerShell {
		t.Fatalf("delete stopped %v, want the owner's remaining shell", got)
	}
	codeShells.Lock()
	_, kept := codeShells.byID[otherCode]
	codeShells.Unlock()
	if !kept || len(stopped) != 2 {
		t.Fatalf("another Code's shell must survive; stopped=%v", stopped)
	}
}

// The test binary must never stop a developer's real Code shells.
func init() { codeShellSweepOnStart = false }

// A person may open any number of terminals in a project (owner decision 2026-12-02, #5388). Tab 1 is the shell a
// single terminal always had; every higher tab is its own shell; only a malformed or non-positive tab is refused.
func TestCodeShellTabs(t *testing.T) {
	legacy := func(ownerID, projectID, userID string) string {
		sum := sha256.Sum256([]byte(ownerID + "\x00" + projectID + "\x00" + userID))
		return "code-" + hex.EncodeToString(sum[:])[:32]
	}
	if got := codeShellID("o", "p", "u", 1); got != legacy("o", "p", "u") {
		t.Fatalf("tab 1 must keep the pre-tab shell id: %s", got)
	}
	seen := map[string]bool{}
	for tab := 1; tab <= 50; tab++ {
		id := codeShellID("o", "p", "u", tab)
		if seen[id] || !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`).MatchString(id) {
			t.Fatalf("tab %d id %q is reused or not a valid workspace shell id", tab, id)
		}
		seen[id] = true
	}
	for raw, want := range map[string]int{"": 1, "1": 1, "2": 2, "4": 4, "99": 99} {
		r := httptest.NewRequest(http.MethodGet, "/x?tab="+raw, nil)
		if got, ok := codeShellTab(r); !ok || got != want {
			t.Errorf("tab=%q -> %d,%v want %d", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"0", "-1", "x", "2.5"} {
		if _, ok := codeShellTab(httptest.NewRequest(http.MethodGet, "/x?tab="+raw, nil)); ok {
			t.Errorf("tab=%q must be refused", raw)
		}
	}
}

// #2831: close telemetry must diagnose the connection, not leak a peer's
// arbitrary close text or query credential into the logs.
func TestProjectTerminalCloseTelemetryDoesNotLogCredentialsOrPeerText(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	request := httptest.NewRequest("GET", "/shell?client_kind=mac_app&client_version=1.2.3&token=private-token", nil)
	connection := newCodeShellConnection(request, "shell", "project", "owner")
	connection.active = time.Now().Add(-2 * time.Second)
	connection.ended(&websocket.CloseError{Code: websocket.CloseGoingAway, Text: "private-close-text"}, "client_read", websocket.CloseAbnormalClosure)
	connection.ended(nil, "workspace_closed", websocket.CloseAbnormalClosure) // keep the first observed cause
	connection.closed()
	result := output.String()
	for _, value := range []string{"event=open", "event=close", "client=mac_app", "app_version=1.2.3", "close_code=1001", "reason=peer_close", "idle_seconds=2."} {
		if !strings.Contains(result, value) {
			t.Errorf("missing terminal lifecycle field %s", value)
		}
	}
	if strings.Count(result, "event=open") != 1 || strings.Count(result, "event=close") != 1 || strings.Contains(result, "private-") {
		t.Fatal("terminal lifecycle logs duplicated or leaked private data")
	}
}

// Seen live: a terminal that could not start only said "Reconnecting…"; the panel now shows the workspace's own words.
func TestCodeShellFailureReasonIsTheWorkspaceMessage(t *testing.T) {
	err := fmt.Errorf(`workspace /api/shell/interactive/start: status 500: {"success":false,"message":"Failed to set up the sandbox: permission denied"}`)
	if got := codeShellFailureReason(err); got != "Failed to set up the sandbox: permission denied" {
		t.Fatalf("reason = %q", got)
	}
}
