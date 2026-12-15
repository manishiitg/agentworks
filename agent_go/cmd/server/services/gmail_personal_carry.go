package services

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Carrying a person's Google account from their Mac to their server (#8188): the Mac reads the account's refresh
// token from its gog store, and the server checks it with its own Google app before importing it into the person's
// store. Tokens are never logged or echoed.

// ExportGogRefreshToken reads a signed-in account's refresh token from its gog store. gog writes it to a file in a
// private temp folder, which is read once and removed.
func (g *GmailService) ExportGogRefreshToken(ctx context.Context, id string) (string, error) {
	cfg := g.GetConfig()
	conn, ok := findGmailConnection(cfg, id)
	if !ok || conn.AuthBackend != "gog" || strings.TrimSpace(conn.Email) == "" || strings.TrimSpace(conn.ClientName) == "" {
		return "", fmt.Errorf("this Google account is not signed in through gog")
	}
	gogPath := "gog"
	if cfg != nil && strings.TrimSpace(cfg.GogPath) != "" {
		gogPath = cfg.GogPath
	}
	dir, err := os.MkdirTemp("", "agentworks-gog-export-*")
	if err != nil {
		return "", fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("protect temp dir: %w", err)
	}
	out := filepath.Join(dir, "token.json")
	args := gogBaseArgs(gogHomeForConnection(conn), nil)
	args = append(args, "--client", conn.ClientName, "auth", "tokens", "export", conn.Email, "--out", out, "--no-input")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Never echo the command's output.
	if err := exec.CommandContext(ctx, gogPath, args...).Run(); err != nil {
		return "", fmt.Errorf("gog token export: %w", err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		return "", fmt.Errorf("gog token export wrote no file")
	}
	var file struct {
		RefreshToken string `json:"refresh_token"`
	}
	if json.Unmarshal(raw, &file) != nil || strings.TrimSpace(file.RefreshToken) == "" {
		return "", fmt.Errorf("gog token export returned no refresh token")
	}
	return strings.TrimSpace(file.RefreshToken), nil
}

// VerifyGoogleRefreshToken renews refreshToken once through the named client and asks Google whose account it is and
// what it grants. keep is the refresh token to store: Google may hand back a new one.
func VerifyGoogleRefreshToken(ctx context.Context, clientName, refreshToken string) (email string, scopes []string, keep string, err error) {
	cfg, err := gmailOAuthConfig("", clientName, false, false, nil)
	if err != nil {
		return "", nil, "", err
	}
	refreshCtx := context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: gmailTokenRefreshTimeout})
	token, err := cfg.TokenSource(refreshCtx, &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil || token == nil || strings.TrimSpace(token.AccessToken) == "" {
		// The error can carry Google's answer; it is not passed on.
		return "", nil, "", fmt.Errorf("Google did not renew this sign-in")
	}
	scopes, email, err = googleTokenInfo(ctx, token.AccessToken)
	if err != nil || email == "" {
		return "", nil, "", fmt.Errorf("could not verify the Google account identity")
	}
	keep = refreshToken
	if strings.TrimSpace(token.RefreshToken) != "" {
		keep = token.RefreshToken
	}
	return email, scopes, keep, nil
}

// ImportPersonalRefreshToken puts a verified refresh token into connection id's own gog store, under its client.
func (g *GmailService) ImportPersonalRefreshToken(ctx context.Context, id, email, refreshToken string) error {
	conn, ok := g.GetConnection(id)
	if !ok {
		return fmt.Errorf("Google connection %q no longer exists", id)
	}
	return ImportRefreshTokenIntoGog(ctx, gogHomeForConnection(conn), email, conn.ClientName, refreshToken)
}
