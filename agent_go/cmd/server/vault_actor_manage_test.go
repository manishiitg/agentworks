package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	loggerv2 "github.com/manishiitg/mcpagent/logger/v2"
)

func TestVaultActorCanManageRefusesNonOwnerAdminOnVaultConnection(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	secret := strings.Repeat("s", 32)
	t.Setenv("CAPLAYER_SERVICE_TOKEN", secret)
	t.Setenv("CAPLAYER_SERVICE_TOKEN_FILE", "")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"admin","username":"admin","admin":true,"can_create":true,"products":[]},
		{"id":"owner","username":"owner","can_create":true,"products":[]},
		{"id":"coowner","username":"coowner","can_create":true,"products":[]},
		{"id":"readonly","username":"readonly","can_create":false,"products":[]}
	]}`)

	const (
		crewConn     = "c-1111aaaa"
		personalConn = "c-2222bbbb"
		platformConn = "c-3333cccc"
		crewVault    = "v-crew0001"
		personalVlt  = "v-pers0001"
	)
	connections := map[string]vaultOAuthConnection{
		crewConn:     {ID: crewConn, VaultID: crewVault, OAuthServer: "Slack", OAuthCredentialID: crewConn, Status: "active"},
		personalConn: {ID: personalConn, VaultID: personalVlt, OAuthServer: "Slack", OAuthCredentialID: personalConn, Status: "active"},
		platformConn: {ID: platformConn, VaultID: "", OAuthServer: "Slack", OAuthCredentialID: platformConn, Status: "active"},
	}
	vaultOwners := map[string]map[string]bool{
		crewVault:   {"owner": true, "coowner": true, "readonly": true},
		personalVlt: {"owner": true},
	}

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if id, ok := strings.CutPrefix(r.URL.Path, "/api/admin/connectors/"); ok {
			c, exists := connections[id]
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(c)
			return
		}
		if vaultID, ok := strings.CutPrefix(r.URL.Path, "/api/vaults/"); ok {
			actor := r.Header.Get("X-CapLayer-Actor")
			if vaultOwners[vaultID][actor] {
				_ = json.NewEncoder(w).Encode(map[string]any{"role": "owner"})
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer gateway.Close()
	t.Setenv("CAPLAYER_SERVICE_URL", gateway.URL)

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	api := &StreamingAPI{logger: loggerv2.NewNoop()}
	ctx := context.Background()

	// Non-owner platform admin must be refused on Crew-vault and personal-vault connections.
	if api.vaultActorCanManage(ctx, "admin", crewConn) {
		t.Fatal("non-owner admin unexpectedly allowed to manage Crew-vault connection")
	}
	if !strings.Contains(logBuf.String(), "[VAULT] event=manage_check") || !strings.Contains(logBuf.String(), "allowed=false reason=not_vault_owner") {
		t.Fatalf("expected structured not_vault_owner refusal log, got: %s", logBuf.String())
	}
	if _, _, err := api.beginVaultConnectionOAuth(ctx, "admin", "sess-1", crewConn, "Slack", "https://example.com/cb", "", ""); err == nil {
		t.Fatal("beginVaultConnectionOAuth unexpectedly allowed non-owner admin on Crew-vault connection")
	}

	logBuf.Reset()
	if api.vaultActorCanManage(ctx, "admin", personalConn) {
		t.Fatal("non-owner admin unexpectedly allowed to manage another user's personal-vault connection")
	}
	if !strings.Contains(logBuf.String(), "allowed=false reason=not_vault_owner") {
		t.Fatalf("expected not_vault_owner log for personal vault, got: %s", logBuf.String())
	}

	// Crew vault owner and co-owner are allowed.
	if !api.vaultActorCanManage(ctx, "owner", crewConn) {
		t.Fatal("Crew vault owner unexpectedly refused")
	}
	if !api.vaultActorCanManage(ctx, "coowner", crewConn) {
		t.Fatal("Crew vault co-owner unexpectedly refused")
	}

	// Read-only account cannot manage even if listed in vault owners.
	logBuf.Reset()
	if api.vaultActorCanManage(ctx, "readonly", crewConn) {
		t.Fatal("read-only account unexpectedly allowed to manage vault connection")
	}
	if !strings.Contains(logBuf.String(), "allowed=false reason=read_only_account") {
		t.Fatalf("expected read_only_account log, got: %s", logBuf.String())
	}

	// Platform-level (non-vault) connections remain manageable by platform Vault admins only.
	if !api.vaultActorCanManage(ctx, "admin", platformConn) {
		t.Fatal("platform Vault admin unexpectedly refused on non-vault platform connection")
	}
	logBuf.Reset()
	if api.vaultActorCanManage(ctx, "owner", platformConn) {
		t.Fatal("non-admin unexpectedly allowed on non-vault platform connection")
	}
	if !strings.Contains(logBuf.String(), "allowed=false reason=not_vault_admin") {
		t.Fatalf("expected not_vault_admin log, got: %s", logBuf.String())
	}
}
