package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Owner, 8 Dec 2026: an SSH machine gets the Mac's company setup (sign-in apps and the Company › Apps list) so people
// only sign in there. The copy sends what the machine lacks or has with another client ID, and nothing it already has.
func TestSSHCompanySetupSendsOnlyWhatTheMachineLacks(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for key, id := range map[string]string{"slack": "slack-id", "github": "gh-id", "google": "google-new"} {
		if err := writeMCPApp(key, mcpApp{ClientID: id, ClientSecret: "secret-" + key}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeCompanyApps([]companyApp{{Name: "Linear"}, {Name: "Notion"}}); err != nil {
		t.Fatal(err)
	}
	var puts []string
	sentSlack := map[string]string{}
	sshCompanySetupDo = func(_ context.Context, _ string, _ desktopConnection, method, route, _ string, body io.Reader) (*http.Response, error) {
		rec := httptest.NewRecorder()
		switch {
		case method == http.MethodGet && route == "/api/admin/mcp-apps":
			// The machine already has GitHub with the same app and Google with an older one.
			_ = json.NewEncoder(rec).Encode(map[string]any{"apps": []mcpAppGroup{
				{Key: "github", Configured: true, ClientID: "gh-id"},
				{Key: "google", Configured: true, ClientID: "google-old"},
				{Key: "slack"},
			}})
		case method == http.MethodGet && route == "/api/admin/company-apps":
			_ = json.NewEncoder(rec).Encode(adminCompanyAppsView{Apps: []adminCompanyApp{{Name: "linear"}}})
		case method == http.MethodPut:
			puts = append(puts, route)
			if route == "/api/admin/mcp-apps/slack" {
				_ = json.NewDecoder(body).Decode(&sentSlack)
			}
			rec.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected call %s %s", method, route)
		}
		return rec.Result(), nil
	}
	t.Cleanup(func() { sshCompanySetupDo = nil })

	pushCompanySetupToSSH("owner", "0123456789abcdef0123456789abcdef", desktopSSHConfig{Target: "dev@example.com"})

	got := strings.Join(puts, ",")
	for _, want := range []string{"/api/admin/mcp-apps/slack", "/api/admin/mcp-apps/google", "/api/admin/company-apps/Notion"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	if strings.Contains(got, "github") || strings.Contains(got, "Linear") || len(puts) != 3 {
		t.Fatalf("sent something the machine already has: %s", got)
	}
	if sentSlack["client_id"] != "slack-id" || sentSlack["client_secret"] != "secret-slack" {
		t.Fatalf("slack app not sent whole: client_id=%q secret_set=%t", sentSlack["client_id"], sentSlack["client_secret"] != "")
	}
}
