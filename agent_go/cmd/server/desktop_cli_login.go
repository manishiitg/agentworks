package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
)

// One identity per Mac (#6242): native Claude Code and Codex chats, their hooks and the agent's own `agentworks` calls
// use the CLI's default login, so the packaged Mac app keeps that login on the account it is signed into, on the same
// server. On app start and after a sign-in, when the default login is missing, on another server or another person's,
// the app asks its server for a CLI login for its own account with its saved sign-in (cliOAuthDesktopPath). A previous
// default that was another person's, or another server's, is kept as a named login; named logins are untouched.
// Source-development runs never change the person's CLI (desktopStartup.ManageCLILogin is set only by the packaged app).

var desktopCLILoginMu sync.Mutex

// syncDesktopCLILogin runs off the request path. prefer is the connection just signed in to ("" on app start).
func (api *StreamingAPI) syncDesktopCLILogin(ctx context.Context, trigger, prefer string) {
	if !desktopStartup.ManageCLILogin || !IsLocalMode() {
		return
	}
	desktopCLILoginMu.Lock()
	defer desktopCLILoginMu.Unlock()
	outcome, reason, detail := syncDesktopCLILoginOnce(ctx, GetDefaultUserID(), prefer)
	log.Printf("[NATIVE_CONNECT] event=cli_login trigger=%s outcome=%s reason=%s%s", trigger, outcome, reason, detail)
}

// syncDesktopCLILoginOnce returns the outcome (current, set, moved_previous, skipped or failed), its reason and the
// IDs for the log line. It never returns or logs a credential.
func syncDesktopCLILoginOnce(ctx context.Context, owner, prefer string) (string, string, string) {
	records, err := readDesktopConnections(owner)
	if err != nil {
		return "failed", "connections_unreadable", ""
	}
	path, err := agentworksclient.DefaultConfigPath()
	if err != nil {
		return "failed", "config_path", ""
	}
	current, err := agentworksclient.LoadConfig(path)
	if err != nil {
		return "failed", "config_unreadable", ""
	}
	c, ok := desktopCLILoginAccount(records, current.Server, prefer)
	if !ok {
		return "skipped", "no_signed_in_account", ""
	}
	detail := fmt.Sprintf(" connection=%s user=%s", c.ID, c.User.ID)
	var info struct {
		Server string `json:"server"`
		User   string `json:"user_id"`
	}
	if status, e := desktopCLILoginCall(ctx, owner, c, http.MethodGet, nil, &info); e != nil || info.Server == "" {
		return "failed", firstNonEmptyTrimmed(status, "server_unreachable"), detail
	}
	if info.User != c.User.ID {
		return "failed", "account_mismatch", detail
	}
	hasLogin := current.Server != "" && (current.Token != "" || current.RefreshToken != "")
	sameServer := sameCLIServer(current.Server, info.Server) || sameCLIServer(current.Server, c.Server)
	body := map[string]string{}
	if hasLogin && sameServer && current.RefreshToken != "" {
		body["current_refresh_token"] = current.RefreshToken // only ever sent to the server it belongs to
	}
	var issued struct {
		Outcome          string `json:"outcome"`
		Server           string `json:"server"`
		User             string `json:"user_id"`
		Access           string `json:"access_token"`
		Refresh          string `json:"refresh_token"`
		ExpiresIn        int    `json:"expires_in"`
		PreviousUser     string `json:"previous_user_id"`
		PreviousUsername string `json:"previous_username"`
	}
	if status, e := desktopCLILoginCall(ctx, owner, c, http.MethodPost, body, &issued); e != nil {
		return "failed", firstNonEmptyTrimmed(status, "server_unreachable"), detail
	}
	if issued.User != c.User.ID {
		return "failed", "account_mismatch", detail
	}
	if issued.Outcome == "current" {
		return "current", "same_account", detail
	}
	if issued.Outcome != "issued" || issued.Access == "" || issued.Refresh == "" || issued.Server == "" {
		return "failed", "invalid_reply", detail
	}
	// Keep the previous default when it is someone else's login, or a login to another server.
	moved, reason := "", "missing"
	switch {
	case !hasLogin:
	case !sameServer:
		moved, reason = desktopCLILoginName(serverLoginName(current.Server)), "other_server"
	case current.RefreshToken == "":
		moved, reason = desktopCLILoginName("previous"), "unverified_login" // a bare token: keep it, it may be someone else's
	case issued.PreviousUser != "" && issued.PreviousUser != c.User.ID:
		moved, reason = desktopCLILoginName(firstNonEmptyTrimmed(issued.PreviousUsername, issued.PreviousUser)), "other_person"
		detail += " previous=" + issued.PreviousUser
	default:
		reason = "expired_login" // this server no longer knows the old login: nothing to keep
	}
	if moved != "" {
		named, e := agentworksclient.LoginPath(moved)
		if e == nil {
			e = agentworksclient.SaveLoginIfSameServer(named, current)
		}
		if e != nil {
			return "failed", "keep_previous_failed", detail
		}
		detail += " kept_as=" + moved
	}
	next := agentworksclient.Config{Server: issued.Server, Token: issued.Access, RefreshToken: issued.Refresh, ExpiresAt: time.Now().Add(time.Duration(issued.ExpiresIn) * time.Second)}
	if err = agentworksclient.SaveConfig(path, next); err != nil {
		return "failed", "save_failed", detail
	}
	if moved != "" {
		return "moved_previous", reason, detail
	}
	return "set", reason, detail
}

// desktopCLILoginAccount is the app's signed-in account the CLI default should use: the one just signed in to, else
// the latest sign-in on the default login's server, else the latest sign-in. Personal SSH machines are not accounts.
func desktopCLILoginAccount(records []desktopConnection, server, prefer string) (desktopConnection, bool) {
	var latest, onServer *desktopConnection
	for i := range records {
		c := &records[i]
		if c.Kind == desktopConnectionKindSSH || c.Token == "" || c.User.ID == "" || strings.TrimSpace(c.Server) == "" {
			continue
		}
		if prefer != "" && c.ID == prefer {
			return *c, true
		}
		latest = c
		if server != "" && sameCLIServer(server, c.Server) {
			onServer = c
		}
	}
	if onServer != nil {
		return *onServer, true
	}
	if latest != nil {
		return *latest, true
	}
	return desktopConnection{}, false
}

func desktopCLILoginCall(ctx context.Context, owner string, c desktopConnection, method string, body any, out any) (string, error) {
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Server, "/")+cliOAuthDesktopPath, reader)
	if err != nil {
		return "bad_server", err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := desktopServerDo(desktopHTTPClient(), owner, c, req)
	if err != nil {
		return "server_unreachable", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "server_not_updated", fmt.Errorf("status %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("server_refused_%d", resp.StatusCode), fmt.Errorf("status %d", resp.StatusCode)
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(out); err != nil {
		return "invalid_reply", err
	}
	return "", nil
}

func sameCLIServer(a, b string) bool {
	x, e1 := agentworksclient.ValidateServer(a)
	y, e2 := agentworksclient.ValidateServer(b)
	return e1 == nil && e2 == nil && strings.EqualFold(x, y)
}

func serverLoginName(server string) string {
	if u, err := url.Parse(server); err == nil && u.Hostname() != "" {
		host, _, _ := strings.Cut(u.Hostname(), ".")
		return host
	}
	return "previous"
}

var cliLoginNameInvalid = regexp.MustCompile(`[^a-z0-9._-]+`)

// desktopCLILoginName turns an account or server name into a free login name (logins are lowercase, at most 32).
func desktopCLILoginName(base string) string {
	base = strings.Trim(cliLoginNameInvalid.ReplaceAllString(strings.ToLower(strings.TrimSpace(base)), "-"), "-._")
	if len(base) > 28 {
		base = strings.Trim(base[:28], "-._")
	}
	if base == "" || agentworksclient.ValidateLoginName(base) != nil {
		base = "previous"
	}
	for i := 1; i < 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		path, err := agentworksclient.LoginPath(name)
		if err != nil {
			continue
		}
		if saved, err := agentworksclient.LoadConfig(path); err == nil && saved.Server == "" {
			return name
		}
	}
	return fmt.Sprintf("previous-%d", time.Now().Unix()%100000)
}
