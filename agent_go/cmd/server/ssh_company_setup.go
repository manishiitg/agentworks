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
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Company setup on an SSH machine (owner, 8 Dec 2026): the Mac is the company for the machines it adds. Each time a
// machine's tunnel comes up, the Mac copies its Sign-in apps (Slack, Google, GitHub, ...) and its Company › Apps list
// to the machine, so people only sign in to their own accounts there. Accounts and tokens are never copied: each
// person signs in on the machine (the sign-in returns through this Mac, ssh_oauth_return.go).
//
// The copy only adds and updates: a sign-in app is sent when the machine has none or a different client ID, and a
// company app when the machine's list lacks it. Nothing on the machine is removed.

// sshCompanySetupDo is a test hook; nil calls the machine's API as the owner over the tunnel (crewTeamRemoteDo).
// It cannot default to crewTeamRemoteDo directly: that starts the tunnel, which calls back into this copy.
var sshCompanySetupDo func(ctx context.Context, owner string, c desktopConnection, method, route, contentType string, body io.Reader) (*http.Response, error)

func pushCompanySetupToSSH(owner, connID string, cfg desktopSSHConfig) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := desktopConnection{ID: connID, Kind: desktopConnectionKindSSH, SSH: &cfg}
	apps, appsErr := pushSignInAppsToSSH(ctx, owner, c)
	company, companyErr := pushCompanyAppsToSSH(ctx, owner, c)
	reason := ""
	if appsErr != nil {
		reason = "sign_in_apps: " + appsErr.Error()
	} else if companyErr != nil {
		reason = "company_apps: " + companyErr.Error()
	}
	if reason != "" {
		log.Printf("[SSH_COMPANY_SETUP] event=copy_failed connection=%s sign_in_apps_sent=%d company_apps_sent=%d reason=%q", connID, apps, company, reason)
		return
	}
	log.Printf("[SSH_COMPANY_SETUP] event=copied connection=%s sign_in_apps_sent=%d company_apps_sent=%d", connID, apps, company)
}

// pushSignInAppsToSSH sends each of this Mac's sign-in apps the machine lacks or has with another client ID.
func pushSignInAppsToSSH(ctx context.Context, owner string, c desktopConnection) (int, error) {
	dir := filepath.Join(mcpagentTokensRoot(), platformMCPTokenUserID, "apps")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	var remote struct {
		Apps []mcpAppGroup `json:"apps"`
	}
	if err := sshCompanySetupJSON(ctx, owner, c, http.MethodGet, "/api/admin/mcp-apps", nil, &remote); err != nil {
		return 0, err
	}
	remoteClient := map[string]string{}
	for _, g := range remote.Apps {
		if g.Configured {
			remoteClient[g.Key] = g.ClientID
		}
	}
	sent := 0
	for _, entry := range entries {
		key, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || entry.IsDir() || !mcpAppKeyPattern.MatchString(key) {
			continue
		}
		app, err := readMCPApp(key)
		if err != nil || app == nil || remoteClient[key] == app.ClientID {
			continue
		}
		body := map[string]string{"project_id": app.ProjectID, "client_id": app.ClientID, "client_secret": app.ClientSecret}
		if err := sshCompanySetupJSON(ctx, owner, c, http.MethodPut, "/api/admin/mcp-apps/"+url.PathEscape(key), body, nil); err != nil {
			log.Printf("[SSH_COMPANY_SETUP] event=sign_in_app_refused connection=%s key=%s reason=%q", c.ID, key, err.Error())
			continue
		}
		sent++
	}
	return sent, nil
}

// pushCompanyAppsToSSH adds each app on this Mac's Company › Apps list that the machine's list lacks.
func pushCompanyAppsToSSH(ctx context.Context, owner string, c desktopConnection) (int, error) {
	local, err := readCompanyApps()
	if err != nil || len(local) == 0 {
		return 0, err
	}
	var remote adminCompanyAppsView
	if err := sshCompanySetupJSON(ctx, owner, c, http.MethodGet, "/api/admin/company-apps", nil, &remote); err != nil {
		return 0, err
	}
	have := map[string]bool{}
	for _, app := range remote.Apps {
		have[strings.ToLower(app.Name)] = true
	}
	sent := 0
	for _, app := range local {
		if have[strings.ToLower(app.Name)] {
			continue
		}
		if err := sshCompanySetupJSON(ctx, owner, c, http.MethodPut, "/api/admin/company-apps/"+url.PathEscape(app.Name), nil, nil); err != nil {
			log.Printf("[SSH_COMPANY_SETUP] event=company_app_refused connection=%s name=%q reason=%q", c.ID, app.Name, err.Error())
			continue
		}
		sent++
	}
	return sent, nil
}

func sshCompanySetupJSON(ctx context.Context, owner string, c desktopConnection, method, route string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	do := sshCompanySetupDo
	if do == nil {
		do = crewTeamRemoteDo
	}
	resp, err := do(ctx, owner, c, method, route, "application/json", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var refusal struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &refusal) == nil && refusal.Error != "" && len(refusal.Error) <= 300 {
			return fmt.Errorf("%d: %s", resp.StatusCode, refusal.Error)
		}
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}
