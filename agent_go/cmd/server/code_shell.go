package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/workproduct"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/wsauth"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// A Crew workspace's plain shell (docs/design/code_product.md, "Terminal").
//
// The workspace service starts the shell in the same sandbox as the shell
// tool (POST /api/shell/interactive/start: Landlock, private /tmp, its own
// tmux server) under the Code's Folder Guard, built here from the project
// exactly as a chat turn builds it. The browser's WebSocket is bridged to the
// workspace's in-sandbox attach (codeShellAttach). Each person with editor
// access or more gets their own shell of the Code; viewers get none. A shell
// with no viewer for codeShellIdleTimeout is stopped.

const (
	codeShellIdleTimeout  = 30 * time.Minute
	codeShellRoleInterval = 30 * time.Second
)

type codeShellState struct {
	socket          string
	viewers         int
	lastSeen        time.Time
	ownerID         string
	projectID       string
	userID          string
	conns           map[*websocket.Conn]bool
	contextCommands []codeShellContextCommand
}

var codeShells = struct {
	sync.Mutex
	byID map[string]*codeShellState
}{byID: map[string]*codeShellState{}}

var codeShellReaperOnce sync.Once

// codeShellSweepOnStart lets tests keep the reaper from stopping a developer's
// real shells.
var codeShellSweepOnStart = true

// A person may open any number of terminals in one project (owner decision 2026-12-02, #5388; replaces the
// 2026-10-03 cap of three). Each positive tab number is its own shell.

// codeShellID names one person's shell of one Code in terminal tab `tab` (any tab >= 1; the workspace
// allows ^[a-z0-9][a-z0-9-]{0,47}$). Tab 1 keeps the id a single terminal always had, so a shell running
// before tabs existed is tab 1.
func codeShellID(ownerID, projectID, userID string, tab int) string {
	key := ownerID + "\x00" + projectID + "\x00" + userID
	if tab > 1 {
		key += "\x00tab" + strconv.Itoa(tab)
	}
	sum := sha256.Sum256([]byte(key))
	return "code-" + hex.EncodeToString(sum[:])[:32]
}

// codeShellTab reads the terminal tab a request is about: none is tab 1, else any whole number from 1 up.
// There is no upper limit; only a malformed or non-positive tab is refused.
func codeShellTab(r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("tab"))
	if raw == "" {
		return 1, true
	}
	tab, err := strconv.Atoi(raw)
	if err != nil || tab < 1 {
		return 0, false
	}
	return tab, true
}

// codeShellFolderGuard is the Folder Guard a chat turn gives the shell tool in
// this Code: the project writable, the profile's read-only folders, the
// user's attached folders, the coding agent's own files write-protected, and
// the Code's own browser.
func (api *StreamingAPI) codeShellFolderGuard(ctx context.Context, userID, root string) *workspace.FolderGuardConfig {
	sandbox := workproduct.BuiltinAgentProfile().Runtime.Sandbox
	if api != nil && api.agentProfiles != nil {
		product, _, ok := projectProductForPath(root)
		if !ok {
			product.ProfileID = workproduct.ProfileID
		}
		if profile, err := api.agentProfiles.Resolve(product.ProfileID, 0, userID); err == nil {
			sandbox = profile.Runtime.Sandbox
		}
	}
	write := strings.TrimSuffix(root, "/") + "/"
	reads := append([]string{write}, agentProfileReadOnlyFolders(sandbox, nil)...)
	writes := []string{write}
	if p, err := readPublishedProject(ctx, root); err == nil && p != nil {
		writes = publishedRuntimeRoots(p.runtimeRoot())
		reads = append(reads, p.sourceRoot()+"/")
	}
	grantRead, grantWrite, _, _ := workFolderGuardInputs(ctx)
	reads = appendUniqueStrings(reads, grantRead...)
	writes = appendUniqueStrings(writes, grantWrite...)
	if roots, found, err := crewStorageRoots(root); found && err == nil {
		reads = append(reads, roots.FilesPath())
		writes = append(writes, roots.FilesPath())
	}
	writes = crewroot.SyncWriteGrants(fsutil.WorkspaceDocsRoot(), writes)
	return &workspace.FolderGuardConfig{
		Enabled:         true,
		ReadPaths:       reads,
		WritePaths:      writes,
		StrictAllowlist: sandbox.IsStrict(),
		BrowserSession:  browserSessionForWorkspace(userID, root),
	}
}

// codeShellTarget authorizes the caller (owner, co-owner or editor) and
// returns their shell id and the Code's root.
func (api *StreamingAPI) codeShellTarget(r *http.Request) (userID, shellID, root string, status int, message string) {
	userID, shellID, root, _, _, status, message = api.codeShellTargetFull(r)
	return
}

func (api *StreamingAPI) codeShellTargetFull(r *http.Request) (userID, shellID, root, ownerID, projectID string, status int, message string) {
	claims := GetUserFromContext(r.Context())
	tab, validTab := codeShellTab(r)
	if !validTab {
		log.Printf("[CODE_SHELL] event=tab_refused project=%s reason=invalid_tab tab=%q", strings.TrimSpace(mux.Vars(r)["project_id"]), r.URL.Query().Get("tab"))
		return "", "", "", "", "", http.StatusBadRequest, "Choose a terminal tab number of 1 or more."
	}
	projectID = strings.TrimSpace(mux.Vars(r)["project_id"])
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || projectID == "" || api == nil || api.agentProfiles == nil {
		return "", "", "", "", "", http.StatusNotFound, "Project workspace not found"
	}
	profileID := strings.TrimSpace(mux.Vars(r)["id"])
	if profileID == "" {
		profileID = workproduct.ProfileID
	}
	if !isProjectProfileID(profileID) {
		return "", "", "", "", "", http.StatusNotFound, "Project not found"
	}
	profile, err := api.agentProfiles.Resolve(profileID, 0, claims.UserID)
	if err != nil || !userAllowedProduct(claims, profile.Product) {
		return "", "", "", "", "", http.StatusNotFound, "Project workspace not found"
	}
	project, err := resolveCrewProjectBinding(r.Context(), claims.UserID, profile, projectID, "")
	if err != nil {
		return "", "", "", "", "", http.StatusNotFound, "Project workspace not found"
	}
	if !project.OwnedByCaller || !userAccessForClaims(claims).CanEdit {
		return "", "", "", "", "", http.StatusForbidden, "Only a project Builder can use its terminal"
	}
	// The authorized binding can still name the pre-move location. Send the
	// trusted canonical root to both the shell and its guard; the workspace
	// correctly refuses a symlink from a private user tree into Crew/.
	root = canonicalCrewWorkspaceRoot(agentProfileRuntimeWorkspace(project.OwnerID, project.Binding.WorkspacePath))
	shellProjectID := crewProfileID + ":" + projectID
	return claims.UserID, codeShellID(project.OwnerID, shellProjectID, claims.UserID, tab), root, project.OwnerID, projectID, 0, ""
}

// codeShellWorkDir is where a new terminal starts: the folder the Files pane
// and the chat's agent work in. A Crew on the person's own folder keeps its
// records in .agentworks/, which the Crew root resolves to, so the terminal
// starts in the project folder itself (owner, 20 Nov). A published project
// starts in its runtime outputs.
func codeShellWorkDir(ctx context.Context, root string) (string, error) {
	p, err := readPublishedProject(ctx, root)
	if err != nil {
		return "", err
	}
	if p != nil {
		return p.runtimeRoot() + "/outputs", nil
	}
	return crewFilesPath(root), nil
}

// codeShellStart starts (or reuses) the sandboxed shell; the workspace call is
// idempotent. It returns the shell's tmux socket.
var codeShellStart = func(ctx context.Context, shellID, workDir string, guard *workspace.FolderGuardConfig, cols, rows int) (string, error) {
	body, _ := json.Marshal(map[string]interface{}{
		"shell_id": shellID, "working_directory": workDir, "folder_guard": guard, "cols": cols, "rows": rows,
		// The Code terminal runs directly as the user on personal machines
		// (Mac, Linux desktop, Windows, SSH machines); hosted servers stay sandboxed.
		"unconfined": cliPersonalHost(),
	})
	var out struct {
		Data struct {
			Socket  string `json:"socket"`
			Session string `json:"session"`
		} `json:"data"`
		Error string `json:"error"`
	}
	if err := codeShellWorkspaceCall(ctx, "/api/shell/interactive/start", body, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Data.Socket) == "" {
		return "", fmt.Errorf("the workspace returned no shell socket")
	}
	return out.Data.Socket, nil
}

// codeShellStartFailedClose is the WebSocket close code the terminal panel shows the reason of.
const codeShellStartFailedClose = 4503

// refuseCodeShell answers a terminal that could not start. A browser cannot read a refused upgrade, so the panel only
// said "Reconnecting…"; the upgrade is accepted and closed with the reason instead.
func (api *StreamingAPI) refuseCodeShell(w http.ResponseWriter, r *http.Request, reason string) {
	upgrader := api.liveAttachUpgrader()
	conn, err := upgrader.Upgrade(unwrapResponseWriter(w), r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	// A close frame carries at most 123 bytes of reason.
	if len(reason) > 120 {
		reason = strings.ToValidUTF8(reason[:120], "")
	}
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(codeShellStartFailedClose, reason), time.Now().Add(5*time.Second))
}

// codeShellFailureReason is the workspace's own words for why a shell did not start.
func codeShellFailureReason(err error) string {
	text := err.Error()
	if at := strings.Index(text, "{"); at >= 0 {
		var body struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		if json.Unmarshal([]byte(text[at:]), &body) == nil {
			return firstNonEmptyTrimmed(body.Message, body.Error, text)
		}
	}
	return text
}

// logCodeShellStartRefused says why a terminal did not start, without the workspace's raw answer (it names server
// folders). An open terminal retries every few seconds, so an unchanged reason is written once, not per try.
// person_is_owner explains most permission_denied lines: the terminal runs as the person's own account on the server,
// and a project's folder is open to its owner's.
func logCodeShellStartRefused(shellID, userID, ownerID, projectID string, err error) {
	reason := codeShellStartReason(err)
	detail := ""
	if reason == "start_failed" { // not a known cause: keep one short line of what it said
		detail = fmt.Sprintf(" detail=%.200q", codeShellFailureReason(err))
	}
	logOnChange("code_shell_start|"+shellID, "[CODE_SHELL] event=start_refused shell=%s user=%s owner=%s project=%s person_is_owner=%t reason=%s%s",
		shellID, userID, ownerID, projectID, userID == ownerID, reason, detail)
}

func codeShellStartReason(err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "permission denied"):
		return "permission_denied"
	case strings.Contains(text, "needs a personal account"):
		return "no_personal_account"
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(text, "timeout"):
		return "timeout"
	case strings.Contains(text, "connection refused"):
		return "workspace_unreachable"
	}
	return "start_failed"
}

var codeShellStop = func(ctx context.Context, shellID string) error {
	body, _ := json.Marshal(map[string]string{"shell_id": shellID})
	return codeShellWorkspaceCall(ctx, "/api/shell/interactive/stop", body, nil)
}

// codeShellUserKey carries whose shell a workspace call is about: the workspace service runs the shell as that
// person's own account, so every call (start, attach, stop, sweep) says who it is for.
type codeShellUserKey struct{}

func withCodeShellUser(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, codeShellUserKey{}, userID)
}

func codeShellUser(ctx context.Context) string {
	if userID, _ := ctx.Value(codeShellUserKey{}).(string); strings.TrimSpace(userID) != "" {
		return userID
	}
	return GetUserIDFromContext(ctx)
}

func codeShellWorkspaceCall(ctx context.Context, route string, body []byte, out interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(getWorkspaceAPIURL(), "/")+route, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	wsauth.SetHeader(req)
	if userID := codeShellUser(ctx); userID != "" {
		req.Header.Set("X-User-ID", userID)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("workspace %s: status %d: %s", route, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// GET /api/agent-profiles/code/projects/{project_id}/shell/stream — the
// caller's own sandboxed shell of this Code, over a WebSocket. Binary frames
// are keystrokes; text frames are JSON control ({"type":"resize",...}).
func (api *StreamingAPI) handleCodeShellStream(w http.ResponseWriter, r *http.Request) {
	if !api.checkLiveAttachOrigin(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	userID, shellID, root, ownerID, projectID, status, message := api.codeShellTargetFull(r)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	// Only a real WebSocket may start a shell: a plain GET would otherwise
	// start one nobody attaches to.
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "a WebSocket upgrade is required", http.StatusBadRequest)
		return
	}
	codeShellReaperOnce.Do(func() { go codeShellReaper() })
	cols, rows := liveAttachInitialSize(r)
	// Tracked before it starts, so a failed start or upgrade never leaves an
	// untracked shell: the idle reaper stops it.
	if added, open := codeShellTrack(shellID, ownerID, projectID, userID); added {
		tab, _ := codeShellTab(r)
		log.Printf("[CODE_SHELL] event=tab_opened owner=%s project=%s user=%s tab=%d shell=%s open_terminals=%d limit=none", ownerID, projectID, userID, tab, shellID, open)
	}
	workDir, e := codeShellWorkDir(r.Context(), root)
	if e != nil {
		log.Printf("[CODE_SHELL] event=start_refused shell=%s user=%s owner=%s project=%s reason=folder_unavailable err=%v", shellID, userID, ownerID, projectID, e)
		api.refuseCodeShell(w, r, "Publication status unavailable; try again.")
		return
	}
	socket, err := codeShellStart(withCodeShellUser(r.Context(), userID), shellID, workDir, api.codeShellFolderGuard(r.Context(), userID, root), cols, rows)
	if err != nil {
		logCodeShellStartRefused(shellID, userID, ownerID, projectID, err)
		api.refuseCodeShell(w, r, codeShellFailureReason(err))
		return
	}

	// The attach client runs in the shell's own sandbox on the workspace
	// service: a tmux client executes what its server tells it to
	// (`detach-client -E`), so one attached from here would give the shell
	// this server's rights.
	shell, err := codeShellAttach(withCodeShellUser(r.Context(), userID), shellID, cols, rows)
	if err != nil {
		log.Printf("[CODE_SHELL] attach %s: %v", shellID, err)
		api.refuseCodeShell(w, r, codeShellFailureReason(err))
		return
	}
	defer shell.Close()
	upgrader := api.liveAttachUpgrader()
	conn, err := upgrader.Upgrade(unwrapResponseWriter(w), r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	codeShellViewer(shellID, socket, +1)
	codeShellConn(shellID, conn, true)
	connection := newCodeShellConnection(r, shellID, projectID, userID)
	defer connection.closed()
	// A project terminal used to send nothing while idle. Ping across both the
	// saved desktop proxy and the browser path, just like native live attach.
	_ = conn.SetReadDeadline(time.Now().Add(liveAttachPongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(liveAttachPongWait))
	})
	defer codeShellViewer(shellID, socket, -1)
	defer codeShellConn(shellID, conn, false)

	// Access is re-checked while the shell is open: a viewer demoted or
	// removed loses it within codeShellRoleInterval (sharing changes and Code
	// deletion also close it at once, see stopCodeShellsFor).
	roleCtx, stopRoleCheck := context.WithCancel(context.Background())
	defer stopRoleCheck()
	go func() {
		ping := time.NewTicker(liveAttachPingInterval)
		defer ping.Stop()
		for {
			select {
			case <-roleCtx.Done():
				return
			case <-ping.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
					connection.ended(err, "ping_failed", websocket.CloseAbnormalClosure)
					_ = conn.Close()
					return
				}
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(codeShellRoleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-roleCtx.Done():
				return
			case <-ticker.C:
				if !projectTerminalBuilder(roleCtx, userID, root) {
					log.Printf("[CODE_SHELL] %s lost access to %s/%s; closing shell %s", userID, ownerID, projectID, shellID)
					connection.ended(nil, "access_revoked", websocket.ClosePolicyViolation)
					// Both ends: the in-sandbox attach client exits too.
					_ = shell.Close()
					_ = conn.Close()
					return
				}
			}
		}
	}()

	contextStream := codeShellContextStream{shellID: shellID}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			kind, data, err := shell.ReadMessage()
			if err != nil || kind != websocket.BinaryMessage {
				if err != nil {
					connection.ended(err, "workspace_closed", websocket.CloseAbnormalClosure)
					return
				}
				continue
			}
			data = contextStream.feed(data)
			if len(data) > 0 {
				if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
					connection.ended(err, "client_write", websocket.CloseAbnormalClosure)
					return
				}
				connection.activity()
			}
		}
	}()
	go func() {
		<-done
		_ = conn.Close()
	}()
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			connection.ended(err, "client_read", websocket.CloseAbnormalClosure)
			return
		}
		connection.activity()
		switch kind {
		case websocket.BinaryMessage:
			if err := shell.WriteMessage(websocket.BinaryMessage, data); err != nil {
				connection.ended(err, "workspace_write", websocket.CloseAbnormalClosure)
				return
			}
		case websocket.TextMessage:
			var control struct {
				Type   string `json:"type"`
				Cols   int    `json:"cols"`
				Rows   int    `json:"rows"`
				Lines  int    `json:"lines"`
				Cancel bool   `json:"cancel"`
			}
			if json.Unmarshal(data, &control) != nil {
				continue
			}
			// Only the two known controls are passed on, rebuilt from their fields (never the browser's raw text).
			var forward []byte
			switch {
			case control.Type == "resize" && control.Cols > 0 && control.Rows > 0:
				forward, _ = json.Marshal(map[string]interface{}{"type": "resize", "cols": min(control.Cols, liveAttachMaxCols), "rows": min(control.Rows, liveAttachMaxRows)})
			case control.Type == "scroll":
				forward, _ = json.Marshal(map[string]interface{}{"type": "scroll", "lines": max(-200, min(control.Lines, 200)), "cancel": control.Cancel})
			}
			if forward != nil {
				if err := shell.WriteMessage(websocket.TextMessage, forward); err != nil {
					connection.ended(err, "workspace_write", websocket.CloseAbnormalClosure)
					return
				}
			}
		}
	}
}

// codeShellAttach opens the workspace service's in-sandbox attach to a
// running shell (binary frames = terminal bytes, text frames = JSON resize).
var codeShellAttachBase = getWorkspaceAPIURL

func codeShellAttach(ctx context.Context, shellID string, cols, rows int) (*websocket.Conn, error) {
	base := strings.TrimSuffix(codeShellAttachBase(), "/")
	switch {
	case strings.HasPrefix(base, "https://"):
		base = "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		base = "ws://" + strings.TrimPrefix(base, "http://")
	}
	target := base + "/api/shell/interactive/attach?" + url.Values{
		"shell_id": {shellID}, "cols": {strconv.Itoa(cols)}, "rows": {strconv.Itoa(rows)},
	}.Encode()
	header := http.Header{}
	if token := wsauth.Token(); token != "" {
		header.Set(wsauth.HeaderName, token)
	}
	if userID := codeShellUser(ctx); userID != "" {
		header.Set("X-User-ID", userID)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 30 * time.Second}
	conn, resp, err := dialer.DialContext(ctx, target, header)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("workspace attach: status %d: %w", resp.StatusCode, err)
		}
		return nil, err
	}
	return conn, nil
}

// POST /api/agent-profiles/code/projects/{project_id}/shell/stop — ends the
// caller's shell of this Code (its processes and files in the shell's own
// folder).
func (api *StreamingAPI) handleCodeShellStop(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_, shellID, _, status, message := api.codeShellTarget(r)
	if status != 0 {
		writeAgentProfileError(w, status, message)
		return
	}
	if err := codeShellStop(r.Context(), shellID); err != nil {
		writeAgentProfileError(w, http.StatusServiceUnavailable, "could not stop the shell")
		return
	}
	codeShells.Lock()
	delete(codeShells.byID, shellID)
	codeShells.Unlock()
	writeAgentProfileJSON(w, http.StatusOK, map[string]interface{}{"stopped": true})
}

// codeShellTrack records a person's shell and reports whether it is new and how many shells that person now
// has in the project (no cap; the count is only logged).
func codeShellTrack(shellID, ownerID, projectID, userID string) (added bool, open int) {
	codeShells.Lock()
	defer codeShells.Unlock()
	state := codeShells.byID[shellID]
	if state == nil {
		state = &codeShellState{}
		codeShells.byID[shellID] = state
		added = true
	}
	state.ownerID, state.projectID, state.userID = ownerID, projectID, userID
	state.lastSeen = time.Now()
	for _, other := range codeShells.byID {
		if other.ownerID == ownerID && other.projectID == projectID && other.userID == userID {
			open++
		}
	}
	return added, open
}

func codeShellConn(shellID string, conn *websocket.Conn, open bool) {
	codeShells.Lock()
	defer codeShells.Unlock()
	state := codeShells.byID[shellID]
	if state == nil {
		return
	}
	if state.conns == nil {
		state.conns = map[*websocket.Conn]bool{}
	}
	if open {
		state.conns[conn] = true
	} else {
		delete(state.conns, conn)
	}
}

// codeGranteeID is the directory id of a user named by id, username or email, else the name as given.
func codeGranteeID(callerID string) string {
	callerID = strings.TrimSpace(callerID)
	if record := directoryUserFor(callerID, callerID, callerID); record != nil {
		return record.ID
	}
	return callerID
}

// stopCodeShellsFor ends the shells of one Code at once: every person's when
// users is empty (the Code was deleted), else only theirs (they lost access).
func stopCodeShellsFor(ownerID, projectID string, users []string) []string {
	match := map[string]bool{}
	for _, user := range users {
		match[codeGranteeID(user)] = true
		match[user] = true
	}
	codeShells.Lock()
	var ids []string
	idUser := map[string]string{}
	var conns []*websocket.Conn
	for id, state := range codeShells.byID {
		if state.ownerID != ownerID || state.projectID != projectID {
			continue
		}
		if len(users) > 0 && !match[state.userID] && !match[codeGranteeID(state.userID)] {
			continue
		}
		ids = append(ids, id)
		idUser[id] = state.userID
		for conn := range state.conns {
			conns = append(conns, conn)
		}
		delete(codeShells.byID, id)
	}
	codeShells.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(withCodeShellUser(context.Background(), idUser[id]), 30*time.Second)
		if err := codeShellStop(ctx, id); err != nil {
			log.Printf("[CODE_SHELL] stop %s: %v", id, err)
		}
		cancel()
	}
	return ids
}

// sweepOrphanCodeShells stops Code shells a previous server process left
// running: at startup nothing tracks them, so nothing would ever stop them. The
// workspace service does it: it can see every slot's shell folder.
func sweepOrphanCodeShells() {
	codeShells.Lock()
	keep := make([]string, 0, len(codeShells.byID))
	for id := range codeShells.byID {
		keep = append(keep, id)
	}
	codeShells.Unlock()
	body, _ := json.Marshal(map[string]interface{}{"prefix": "code-", "keep": keep})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := codeShellWorkspaceCall(ctx, "/api/shell/interactive/sweep", body, nil); err != nil {
		log.Printf("[CODE_SHELL] sweep: %v", err)
	}
}

func codeShellViewer(shellID, socket string, delta int) {
	codeShells.Lock()
	defer codeShells.Unlock()
	state := codeShells.byID[shellID]
	if state == nil {
		state = &codeShellState{}
		codeShells.byID[shellID] = state
	}
	state.socket = socket
	state.viewers += delta
	if state.viewers < 0 {
		state.viewers = 0
	}
	state.lastSeen = time.Now()
}

// codeShellReaper stops shells nobody has watched for codeShellIdleTimeout.
func codeShellReaper() {
	swept := false
	for range time.Tick(time.Minute) {
		// The first tick, not startup itself: the workspace server may not
		// be up yet when this process starts.
		if !swept && codeShellSweepOnStart {
			sweepOrphanCodeShells()
			swept = true
		}
		stopIdleCodeShells(time.Now())
	}
}

func stopIdleCodeShells(now time.Time) []string {
	codeShells.Lock()
	var idle []string
	idleUser := map[string]string{}
	for id, state := range codeShells.byID {
		if state.viewers == 0 && now.Sub(state.lastSeen) >= codeShellIdleTimeout {
			idle = append(idle, id)
			idleUser[id] = state.userID
			delete(codeShells.byID, id)
		}
	}
	codeShells.Unlock()
	for _, id := range idle {
		ctx, cancel := context.WithTimeout(withCodeShellUser(context.Background(), idleUser[id]), 30*time.Second)
		if err := codeShellStop(ctx, id); err != nil {
			log.Printf("[CODE_SHELL] stop idle %s: %v", id, err)
		}
		cancel()
	}
	return idle
}

func projectTerminalBuilder(ctx context.Context, userID, root string) bool {
	claims := currentProjectCallerClaims(ctx, userID)
	product, _, ok := projectProductForPath(root)
	ref, valid := resolveCrewPath(ctx, userID, root)
	return ok && valid && userAllowedProduct(claims, product.ProfileID) && userAccessForClaims(claims).CanEdit && crewAccessFor(claims, ref) == crewAccessOwner
}
