package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/sqliteopen"
	_ "modernc.org/sqlite"
)

const mcpOAuthAccessPrefix = "aw_mcp_"
const mcpOAuthRefreshPrefix = "aw_mcp_refresh_"
const cliOAuthAccessPrefix = "aw_cli_"
const cliOAuthRefreshPrefix = "aw_cli_refresh_"
const cliOAuthClientID = "agentworks-cli"

type mcpOAuthStore struct{ db *sql.DB }

// #3147: every agent-events poll opened the database, chmod-ed it and re-ran
// its schema statements. One prepared handle per store path (the path changes
// with the auth secret) now serves the whole process; Close leaves it open.
var mcpOAuthHandles = struct {
	sync.Mutex
	byPath map[string]*sql.DB
}{byPath: map[string]*sql.DB{}}

type mcpOAuthClient struct {
	ID           string   `json:"client_id"`
	Name         string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
}

type mcpOAuthRequest struct {
	ClientID    string
	RedirectURI string
	Resource    string
	State       string
	Scopes      []string
	Challenge   string
	ExpiresAt   time.Time
}

type mcpOAuthGrant struct {
	BoundAgentName  string
	BoundAgentID    string
	FamilyID        string
	ClientID        string
	Resource        string
	ProjectIdentity string
	Scopes          []string
	WorkflowIDs     []string
	UserID          string
	Username        string
	Email           string
	Provider        string
	Expires         time.Time
}

func pathStrictlyOutside(base, target string) bool {
	if !filepath.IsAbs(base) || !filepath.IsAbs(target) {
		return false
	}
	// On Windows, absolute paths on different drive volumes (e.g. C:\ vs D:\)
	// cannot share a subtree; filepath.Rel returns an error across volumes.
	if bv, tv := filepath.VolumeName(base), filepath.VolumeName(target); bv != "" && tv != "" && !strings.EqualFold(bv, tv) {
		return true
	}
	rel, err := filepath.Rel(base, target)
	return err == nil && rel != "." && (rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func mcpOAuthSecret() (string, error) {
	if err := ValidateConfiguredAuthSecret(); err != nil {
		return "", err
	}
	root, err := workflowCLIStateRoot()
	if err != nil {
		return "", err
	}
	// OAuth clients and refresh tokens are server-owned state, never workflow
	// files. Keep the same isolation rule as personal access tokens.
	docs, err := filepath.Abs(fsutil.WorkspaceDocsRoot())
	if err != nil {
		return "", err
	}
	if !pathStrictlyOutside(docs, root) {
		return "", errors.New("MCP OAuth state must be outside workspace documents")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if actualDocs, e := filepath.EvalSymlinks(docs); e == nil {
		docs = actualDocs
	}
	if !pathStrictlyOutside(docs, resolved) {
		return "", errors.New("MCP OAuth state must be outside workspace documents")
	}
	authority := sha256.Sum256(GetAuthSecret())
	return filepath.Join(resolved, "auth", hex.EncodeToString(authority[:16])+".mcp-oauth.sqlite"), nil
}

func openMCPOAuthStore() (*mcpOAuthStore, error) {
	path, err := mcpOAuthSecret()
	if err != nil {
		return nil, err
	}
	mcpOAuthHandles.Lock()
	defer mcpOAuthHandles.Unlock()
	if db := mcpOAuthHandles.byPath[path]; db != nil {
		return &mcpOAuthStore{db: db}, nil
	}
	db, err := prepareMCPOAuthDatabase(path)
	if err != nil {
		return nil, err
	}
	mcpOAuthHandles.byPath[path] = db
	return &mcpOAuthStore{db: db}, nil
}

func prepareMCPOAuthDatabase(path string) (*sql.DB, error) {
	var err error
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	for _, p := range []string{filepath.Dir(path), path} {
		info, e := os.Lstat(p)
		if e != nil && !os.IsNotExist(e) {
			return nil, e
		}
		if e == nil && info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("MCP OAuth state cannot be a symlink: %s", p)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	if err = os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	// These transactions read a grant before issuing/revoking credentials. Reserve the
	// writer before that read: separate live-event handlers must not invalidate
	// its WAL snapshot between SELECT and UPDATE. No token write is retried.
	db, err := sql.Open("sqlite", sqliteopen.DSN(path)+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// Concurrent requests each used their own connection before the handle was
	// shared; keep that (no pool limit) so one request never waits on another's
	// open transaction for a connection. SQLite's busy timeout still orders writers.
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS agent_connections (family_id TEXT PRIMARY KEY, parent_family TEXT NOT NULL, agent_name TEXT NOT NULL, agent_id TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS clients (id TEXT PRIMARY KEY, name TEXT NOT NULL, redirect_uris TEXT NOT NULL, created_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS requests (hash TEXT PRIMARY KEY, client_id TEXT NOT NULL, redirect_uri TEXT NOT NULL, resource TEXT NOT NULL, state TEXT NOT NULL, scopes TEXT NOT NULL, challenge TEXT NOT NULL, expires_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS codes (hash TEXT PRIMARY KEY, client_id TEXT NOT NULL, redirect_uri TEXT NOT NULL, resource TEXT NOT NULL, scopes TEXT NOT NULL, challenge TEXT NOT NULL, user_id TEXT NOT NULL, username TEXT NOT NULL, email TEXT NOT NULL, provider TEXT NOT NULL, expires_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS tokens (hash TEXT PRIMARY KEY, kind TEXT NOT NULL, family_id TEXT NOT NULL, client_id TEXT NOT NULL, resource TEXT NOT NULL, scopes TEXT NOT NULL, user_id TEXT NOT NULL, username TEXT NOT NULL, email TEXT NOT NULL, provider TEXT NOT NULL, expires_at INTEGER NOT NULL, revoked_at INTEGER)`,
		`CREATE INDEX IF NOT EXISTS tokens_family ON tokens(family_id)`,
		`CREATE INDEX IF NOT EXISTS tokens_user_expires ON tokens(user_id, expires_at)`,
		`CREATE TABLE IF NOT EXISTS revoked_sessions (id TEXT PRIMARY KEY, expires_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS desktop_session_grants (
			session_id TEXT PRIMARY KEY, proof_hash TEXT NOT NULL UNIQUE,
			user_id TEXT NOT NULL, username TEXT NOT NULL, email TEXT NOT NULL, provider TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS cli_devices (hash TEXT PRIMARY KEY, verification_hash TEXT UNIQUE NOT NULL, scopes TEXT NOT NULL, status TEXT NOT NULL, expires_at INTEGER NOT NULL, polled_at INTEGER, user_id TEXT NOT NULL DEFAULT '', username TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '')`,
		`INSERT OR IGNORE INTO clients (id,name,redirect_uris,created_at) VALUES ('agentworks-cli','AgentWorks CLI','[]',0)`,
	} {
		if _, err = db.Exec(ddl); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	// Missing bounds preserve historical read/run access; Builder was never issued.
	for _, table := range []string{"codes", "tokens"} {
		if _, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN workflow_ids TEXT NOT NULL DEFAULT '[]'"); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			_ = db.Close()
			return nil, err
		}
	}
	for _, table := range []string{"codes", "tokens"} {
		if _, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN project_identity TEXT NOT NULL DEFAULT ''"); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			_ = db.Close()
			return nil, err
		}
	}
	return db, nil
}

// Close is kept for callers' defer; the shared handle lives for the process.
func (s *mcpOAuthStore) Close() error { return nil }

func mcpOAuthRandom(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

func mcpOAuthHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *mcpOAuthStore) RegisterClient(ctx context.Context, name string, redirects []string) (mcpOAuthClient, error) {
	id, err := mcpOAuthRandom("mcp_client_")
	if err != nil {
		return mcpOAuthClient{}, err
	}
	data, _ := json.Marshal(redirects)
	result, err := s.db.ExecContext(ctx, `INSERT INTO clients (id,name,redirect_uris,created_at) SELECT ?,?,?,? WHERE (SELECT COUNT(*) FROM clients)<10000`, id, name, string(data), time.Now().Unix())
	if err != nil {
		return mcpOAuthClient{}, err
	}
	rows, _ := result.RowsAffected()
	if rows != 1 {
		return mcpOAuthClient{}, errors.New("MCP OAuth client registration limit reached")
	}
	return mcpOAuthClient{ID: id, Name: name, RedirectURIs: redirects}, nil
}

func (s *mcpOAuthStore) Client(ctx context.Context, id string) (mcpOAuthClient, error) {
	var c mcpOAuthClient
	var redirects string
	err := s.db.QueryRowContext(ctx, `SELECT id,name,redirect_uris FROM clients WHERE id=?`, id).Scan(&c.ID, &c.Name, &redirects)
	if err != nil {
		return c, err
	}
	err = json.Unmarshal([]byte(redirects), &c.RedirectURIs)
	return c, err
}

func (s *mcpOAuthStore) UpsertClient(ctx context.Context, client mcpOAuthClient) error {
	data, _ := json.Marshal(client.RedirectURIs)
	res, err := s.db.ExecContext(ctx, `UPDATE clients SET name=?, redirect_uris=? WHERE id=?`, client.Name, string(data), client.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	res, err = s.db.ExecContext(ctx, `INSERT INTO clients (id,name,redirect_uris,created_at) SELECT ?,?,?,? WHERE (SELECT COUNT(*) FROM clients)<10000`, client.ID, client.Name, string(data), time.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		if _, lookupErr := s.Client(ctx, client.ID); lookupErr == nil {
			return nil
		}
		return errors.New("MCP OAuth client registration limit reached")
	}
	return nil
}

func (s *mcpOAuthStore) SaveRequest(ctx context.Context, req mcpOAuthRequest) (string, error) {
	raw, err := mcpOAuthRandom("mcp_req_")
	if err != nil {
		return "", err
	}
	scopes, _ := json.Marshal(req.Scopes)
	_, err = s.db.ExecContext(ctx, `INSERT INTO requests (hash,client_id,redirect_uri,resource,state,scopes,challenge,expires_at) VALUES (?,?,?,?,?,?,?,?)`, mcpOAuthHash(raw), req.ClientID, req.RedirectURI, req.Resource, req.State, string(scopes), req.Challenge, req.ExpiresAt.Unix())
	return raw, err
}

func (s *mcpOAuthStore) Request(ctx context.Context, raw string) (mcpOAuthRequest, error) {
	var req mcpOAuthRequest
	var scopes string
	var expiry int64
	err := s.db.QueryRowContext(ctx, `SELECT client_id,redirect_uri,resource,state,scopes,challenge,expires_at FROM requests WHERE hash=? AND expires_at>?`, mcpOAuthHash(raw), time.Now().Unix()).Scan(&req.ClientID, &req.RedirectURI, &req.Resource, &req.State, &scopes, &req.Challenge, &expiry)
	if err != nil {
		return req, err
	}
	req.ExpiresAt = time.Unix(expiry, 0)
	err = json.Unmarshal([]byte(scopes), &req.Scopes)
	return req, err
}

func (s *mcpOAuthStore) Decide(ctx context.Context, raw string, user *UserClaims, approve bool, selected ...[]string) (mcpOAuthRequest, string, error) {
	return s.decide(ctx, raw, user, approve, "", selected...)
}

func (s *mcpOAuthStore) decide(ctx context.Context, raw string, user *UserClaims, approve bool, projectIdentity string, selected ...[]string) (mcpOAuthRequest, string, error) {
	return s.decideWithMode(ctx, raw, user, approve, projectIdentity, false, selected...)
}

func (s *mcpOAuthStore) decideWithMode(ctx context.Context, raw string, user *UserClaims, approve bool, projectIdentity string, readOnly bool, selected ...[]string) (mcpOAuthRequest, string, error) {
	req, err := s.Request(ctx, raw)
	if err != nil {
		return req, "", err
	}
	var workflowIDs []string
	if len(selected) > 0 {
		workflowIDs = slices.Clone(selected[0])
	}
	granted := mcpOAuthPersonScopes(user)
	if audience, bound := projectMCPAudienceForResource(req.Resource); bound {
		granted = audience.scopes()
		if approve && projectIdentity == "" {
			return req, "", &mcpOAuthRefusal{errors.New("This project cannot connect yet. Ask its administrator to repair the project, then try connecting again.")}
		}
	} else if readOnly || isMCPReadOnlyScopes(req.Scopes) {
		granted = mcpOAuthReadOnlyScopes()
	}
	if approve {
		// Validate what will really be granted: the scopes this server and account allow, not everything requested.
		workflowIDs = nil // no workflow selection: a connection follows the account's permissions
		if err := validateMCPOAuthBuilderSelection(ctx, user, granted, workflowIDs); err != nil {
			return req, "", &mcpOAuthRefusal{err}
		}
	}
	code := ""
	if approve {
		code, err = mcpOAuthRandom("mcp_code_")
		if err != nil {
			return req, "", err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return req, "", err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM requests WHERE hash=? AND expires_at>?`, mcpOAuthHash(raw), time.Now().Unix())
	if err != nil {
		return req, "", err
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return req, "", sql.ErrNoRows
	}
	if approve {
		scopes, _ := json.Marshal(granted)
		bounds, _ := json.Marshal(workflowIDs)
		_, err = tx.ExecContext(ctx, `INSERT INTO codes (hash,client_id,redirect_uri,resource,scopes,challenge,user_id,username,email,provider,expires_at,workflow_ids,project_identity) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, mcpOAuthHash(code), req.ClientID, req.RedirectURI, req.Resource, string(scopes), req.Challenge, user.UserID, user.Username, user.Email, user.Provider, time.Now().Add(5*time.Minute).Unix(), string(bounds), projectIdentity)
		if err != nil {
			return req, "", err
		}
	}
	return req, code, tx.Commit()
}

func (s *mcpOAuthStore) ExchangeCode(ctx context.Context, raw, clientID, redirectURI, resource, verifier string) (mcpOAuthGrant, string, string, error) {
	var grant mcpOAuthGrant
	var challenge, scopes, savedRedirect, bounds string
	var expiry int64
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return grant, "", "", err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT client_id,redirect_uri,resource,scopes,challenge,user_id,username,email,provider,expires_at,workflow_ids,project_identity FROM codes WHERE hash=?`, mcpOAuthHash(raw)).Scan(&grant.ClientID, &savedRedirect, &grant.Resource, &scopes, &challenge, &grant.UserID, &grant.Username, &grant.Email, &grant.Provider, &expiry, &bounds, &grant.ProjectIdentity)
	if err != nil {
		return grant, "", "", err
	}
	if expiry <= time.Now().Unix() || grant.ClientID != clientID || savedRedirect != redirectURI || grant.Resource != resource || len(verifier) < 43 || len(verifier) > 128 {
		return grant, "", "", errors.New("invalid authorization code")
	}
	for _, c := range verifier {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~') {
			return grant, "", "", errors.New("invalid code verifier")
		}
	}
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(challenge), []byte(want)) != 1 {
		return grant, "", "", errors.New("invalid code verifier")
	}
	if err = json.Unmarshal([]byte(scopes), &grant.Scopes); err != nil {
		return grant, "", "", err
	}
	grant.Scopes = accesstokens.CurrentScopes(grant.Scopes)
	if err = json.Unmarshal([]byte(bounds), &grant.WorkflowIDs); err != nil {
		return grant, "", "", err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM codes WHERE hash=?`, mcpOAuthHash(raw))
	if err != nil {
		return grant, "", "", err
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return grant, "", "", sql.ErrNoRows
	}
	grant.FamilyID, err = mcpOAuthRandom("")
	if err != nil {
		return grant, "", "", err
	}
	access, refresh, err := issueMCPOAuthPair(ctx, tx, &grant)
	if err != nil {
		return grant, "", "", err
	}
	return grant, access, refresh, tx.Commit()
}

func issueMCPOAuthPair(ctx context.Context, tx *sql.Tx, grant *mcpOAuthGrant) (string, string, error) {
	now := time.Now()
	grant.Expires = now.Add(time.Hour)
	access, err := issueMCPOAuthToken(ctx, tx, grant, "access", grant.Expires)
	if err != nil {
		return "", "", err
	}
	refresh, err := issueMCPOAuthToken(ctx, tx, grant, "refresh", now.Add(30*24*time.Hour))
	if err != nil {
		return "", "", err
	}
	return access, refresh, nil
}

func issueMCPOAuthToken(ctx context.Context, tx *sql.Tx, grant *mcpOAuthGrant, kind string, expiry time.Time) (string, error) {
	prefix := mcpOAuthAccessPrefix
	if kind == "refresh" {
		prefix = mcpOAuthRefreshPrefix
	}
	if grant.ClientID == cliOAuthClientID {
		prefix = cliOAuthAccessPrefix
		if kind == "refresh" {
			prefix = cliOAuthRefreshPrefix
		}
	}
	raw, err := mcpOAuthRandom(prefix)
	if err != nil {
		return "", err
	}
	grant.Scopes = accesstokens.CurrentScopes(grant.Scopes)
	scopes, _ := json.Marshal(grant.Scopes)
	bounds, _ := json.Marshal(grant.WorkflowIDs)
	_, err = tx.ExecContext(ctx, `INSERT INTO tokens (hash,kind,family_id,client_id,resource,scopes,user_id,username,email,provider,expires_at,workflow_ids,project_identity) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, mcpOAuthHash(raw), kind, grant.FamilyID, grant.ClientID, grant.Resource, string(scopes), grant.UserID, grant.Username, grant.Email, grant.Provider, expiry.Unix(), string(bounds), grant.ProjectIdentity)
	return raw, err
}

func scanMCPOAuthGrant(row interface{ Scan(...any) error }) (mcpOAuthGrant, error) {
	var grant mcpOAuthGrant
	var scopes, bounds string
	var expiry int64
	err := row.Scan(&grant.FamilyID, &grant.ClientID, &grant.Resource, &scopes, &grant.UserID, &grant.Username, &grant.Email, &grant.Provider, &expiry, &bounds, &grant.ProjectIdentity)
	if err != nil {
		return grant, err
	}
	grant.Expires = time.Unix(expiry, 0)
	if err = json.Unmarshal([]byte(scopes), &grant.Scopes); err == nil {
		grant.Scopes = accesstokens.CurrentScopes(grant.Scopes)
		err = json.Unmarshal([]byte(bounds), &grant.WorkflowIDs)
	}
	return grant, err
}

const mcpOAuthGrantColumns = `family_id,client_id,resource,scopes,user_id,username,email,provider,expires_at,workflow_ids,project_identity`

func (s *mcpOAuthStore) Authenticate(ctx context.Context, raw string) (mcpOAuthGrant, error) {
	if !(strings.HasPrefix(raw, mcpOAuthAccessPrefix) || strings.HasPrefix(raw, cliOAuthAccessPrefix)) || strings.HasPrefix(raw, mcpOAuthRefreshPrefix) || strings.HasPrefix(raw, cliOAuthRefreshPrefix) {
		return mcpOAuthGrant{}, sql.ErrNoRows
	}
	grant, err := scanMCPOAuthGrant(s.db.QueryRowContext(ctx, `SELECT `+mcpOAuthGrantColumns+` FROM tokens WHERE hash=? AND kind='access' AND revoked_at IS NULL AND expires_at>?`, mcpOAuthHash(raw), time.Now().Unix()))
	if err != nil {
		return grant, err
	}
	return s.bindAgentConnection(ctx, grant)
}

func (s *mcpOAuthStore) ActiveFamily(ctx context.Context, family string) (mcpOAuthGrant, error) {
	grant, err := scanMCPOAuthGrant(s.db.QueryRowContext(ctx, `SELECT `+mcpOAuthGrantColumns+` FROM tokens WHERE family_id=? AND kind='access' AND revoked_at IS NULL AND expires_at>? ORDER BY expires_at DESC LIMIT 1`, family, time.Now().Unix()))
	if err != nil {
		return grant, err
	}
	return s.bindAgentConnection(ctx, grant)
}

// LiveFamily is the grant of a family that is still signed in: not revoked, with an access or refresh token that has not expired.
// ActiveFamily needs an unexpired access token; a connection that outlives its access token (a CLI device socket, which never
// renews it) asks this instead, so only a sign-out, a revoked grant or an expired refresh token ends it.
func (s *mcpOAuthStore) LiveFamily(ctx context.Context, family string) (mcpOAuthGrant, error) {
	grant, err := scanMCPOAuthGrant(s.db.QueryRowContext(ctx, `SELECT `+mcpOAuthGrantColumns+` FROM tokens WHERE family_id=? AND revoked_at IS NULL AND expires_at>? ORDER BY expires_at DESC LIMIT 1`, family, time.Now().Unix()))
	if err != nil {
		return grant, err
	}
	return s.bindAgentConnection(ctx, grant)
}

type mcpOAuthAgentBinding struct {
	parent string
	name   string
	id     string
}

func resolveLiveOAuthFamilies(rawGrants map[string]mcpOAuthGrant, bindings map[string]mcpOAuthAgentBinding, dir *userDirectory) map[string]mcpOAuthGrant {
	if len(rawGrants) == 0 {
		return map[string]mcpOAuthGrant{}
	}
	// Validate each unique parent family once (typically 1-5 CLI logins per user).
	type parentCheck struct {
		ok       bool
		resource string
		userID   string
	}
	parents := map[string]parentCheck{}
	checkParent := func(parentID string) parentCheck {
		if checked, ok := parents[parentID]; ok {
			return checked
		}
		res := parentCheck{}
		p, ok := rawGrants[parentID]
		_, isNested := bindings[parentID]
		if ok && !isNested && p.ClientID == cliOAuthClientID {
			claims, err := accessTokenClaimsWithDirectory(mcpOAuthTokenForGrant(p), dir)
			if err == nil && namedAgentOperationAllowed(claims, true) {
				res = parentCheck{ok: true, resource: p.Resource, userID: p.UserID}
			}
		}
		parents[parentID] = res
		return res
	}
	out := make(map[string]mcpOAuthGrant, len(rawGrants))
	for familyID, grant := range rawGrants {
		b, isChild := bindings[familyID]
		if !isChild {
			out[familyID] = grant
			continue
		}
		p := checkParent(b.parent)
		if !p.ok || p.userID != grant.UserID || p.resource != grant.Resource {
			continue
		}
		grant.BoundAgentName, grant.BoundAgentID = b.name, b.id
		out[familyID] = grant
	}
	return out
}

// LiveFamiliesForUser returns all live OAuth grants for userID (both root logins and child agent
// connections whose parent is live and authorized) in two SQLite queries instead of 4 per family.
// Enforces the exact same revocation, expiry, non-nested parent, and authority checks as LiveFamily.
func (s *mcpOAuthStore) LiveFamiliesForUser(ctx context.Context, userID string, dir *userDirectory) (map[string]mcpOAuthGrant, error) {
	nowUnix := time.Now().Unix()
	rows, err := s.db.QueryContext(ctx, `SELECT `+mcpOAuthGrantColumns+` FROM tokens WHERE user_id=? AND revoked_at IS NULL AND expires_at>? ORDER BY family_id, expires_at DESC`, userID, nowUnix)
	if err != nil {
		return nil, err
	}
	rawGrants := map[string]mcpOAuthGrant{}
	for rows.Next() {
		grant, scanErr := scanMCPOAuthGrant(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		if _, exists := rawGrants[grant.FamilyID]; !exists {
			rawGrants[grant.FamilyID] = grant
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(rawGrants) == 0 {
		return map[string]mcpOAuthGrant{}, nil
	}
	bindings := map[string]mcpOAuthAgentBinding{}
	bindRows, err := s.db.QueryContext(ctx, `SELECT ac.family_id, ac.parent_family, ac.agent_name, ac.agent_id FROM agent_connections ac WHERE ac.family_id IN (SELECT DISTINCT family_id FROM tokens WHERE user_id=? AND revoked_at IS NULL AND expires_at>?)`, userID, nowUnix)
	if err != nil {
		return nil, err
	}
	for bindRows.Next() {
		var familyID string
		var b mcpOAuthAgentBinding
		if scanErr := bindRows.Scan(&familyID, &b.parent, &b.name, &b.id); scanErr != nil {
			bindRows.Close()
			return nil, scanErr
		}
		bindings[familyID] = b
	}
	if err := bindRows.Close(); err != nil {
		return nil, err
	}
	if err := bindRows.Err(); err != nil {
		return nil, err
	}
	return resolveLiveOAuthFamilies(rawGrants, bindings, dir), nil
}

// LiveFamiliesByIDs is LiveFamiliesForUser scoped to only the given familyIDs (plus their parent
// families), avoiding full scans of all live tokens for users with hundreds of historical families.
func (s *mcpOAuthStore) LiveFamiliesByIDs(ctx context.Context, userID string, familyIDs []string, dir *userDirectory) (map[string]mcpOAuthGrant, error) {
	requested := make([]string, 0, len(familyIDs))
	requestedSet := make(map[string]struct{}, len(familyIDs))
	for _, id := range familyIDs {
		if id == "" {
			continue
		}
		if _, dup := requestedSet[id]; dup {
			continue
		}
		requestedSet[id] = struct{}{}
		requested = append(requested, id)
	}
	if len(requested) == 0 {
		return map[string]mcpOAuthGrant{}, nil
	}
	const chunkSize = 200
	bindings := map[string]mcpOAuthAgentBinding{}
	loadBindings := func(ids []string) error {
		for start := 0; start < len(ids); start += chunkSize {
			end := min(start+chunkSize, len(ids))
			batch := ids[start:end]
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
			args := make([]any, len(batch))
			for i, id := range batch {
				args[i] = id
			}
			rows, err := s.db.QueryContext(ctx, `SELECT family_id, parent_family, agent_name, agent_id FROM agent_connections WHERE family_id IN (`+placeholders+`)`, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var familyID string
				var b mcpOAuthAgentBinding
				if scanErr := rows.Scan(&familyID, &b.parent, &b.name, &b.id); scanErr != nil {
					rows.Close()
					return scanErr
				}
				bindings[familyID] = b
			}
			if err := rows.Close(); err != nil {
				return err
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
		return nil
	}
	if err := loadBindings(requested); err != nil {
		return nil, err
	}
	extraParents := []string{}
	extraSeen := map[string]struct{}{}
	for _, b := range bindings {
		if b.parent == "" {
			continue
		}
		if _, inReq := requestedSet[b.parent]; inReq {
			continue
		}
		if _, seen := extraSeen[b.parent]; seen {
			continue
		}
		extraSeen[b.parent] = struct{}{}
		extraParents = append(extraParents, b.parent)
	}
	if len(extraParents) > 0 {
		// Also check whether any parent is itself a nested child binding.
		if err := loadBindings(extraParents); err != nil {
			return nil, err
		}
	}
	allIDs := make([]string, 0, len(requested)+len(extraParents))
	allIDs = append(allIDs, requested...)
	allIDs = append(allIDs, extraParents...)
	nowUnix := time.Now().Unix()
	rawGrants := map[string]mcpOAuthGrant{}
	for start := 0; start < len(allIDs); start += chunkSize {
		end := min(start+chunkSize, len(allIDs))
		batch := allIDs[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		args := make([]any, 0, len(batch)+2)
		args = append(args, userID, nowUnix)
		for _, id := range batch {
			args = append(args, id)
		}
		rows, err := s.db.QueryContext(ctx, `SELECT `+mcpOAuthGrantColumns+` FROM tokens WHERE user_id=? AND revoked_at IS NULL AND expires_at>? AND family_id IN (`+placeholders+`) ORDER BY family_id, expires_at DESC`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			grant, scanErr := scanMCPOAuthGrant(rows)
			if scanErr != nil {
				rows.Close()
				return nil, scanErr
			}
			if _, exists := rawGrants[grant.FamilyID]; !exists {
				rawGrants[grant.FamilyID] = grant
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	resolved := resolveLiveOAuthFamilies(rawGrants, bindings, dir)
	out := make(map[string]mcpOAuthGrant, len(requested))
	for id := range requestedSet {
		if g, ok := resolved[id]; ok {
			out[id] = g
		}
	}
	return out, nil
}

func (s *mcpOAuthStore) Refresh(ctx context.Context, raw, clientID, resource string) (mcpOAuthGrant, string, string, error) {
	var grant mcpOAuthGrant
	if !(strings.HasPrefix(raw, mcpOAuthRefreshPrefix) || strings.HasPrefix(raw, cliOAuthRefreshPrefix)) {
		return grant, "", "", sql.ErrNoRows
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return grant, "", "", err
	}
	defer tx.Rollback()
	var scopes, bounds string
	var expiry int64
	var revoked sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT family_id,client_id,resource,scopes,user_id,username,email,provider,expires_at,revoked_at,workflow_ids,project_identity FROM tokens WHERE hash=? AND kind='refresh'`, mcpOAuthHash(raw)).Scan(&grant.FamilyID, &grant.ClientID, &grant.Resource, &scopes, &grant.UserID, &grant.Username, &grant.Email, &grant.Provider, &expiry, &revoked, &bounds, &grant.ProjectIdentity)
	if err != nil {
		return grant, "", "", err
	}
	// Only the registered client and resource may refresh this grant.
	if grant.ClientID != clientID || grant.Resource != resource || (grant.ClientID == cliOAuthClientID) != strings.HasPrefix(raw, cliOAuthRefreshPrefix) {
		mcpOAuthAudit(grant, "refresh_refused", "client_or_resource_mismatch")
		return grant, "", "", errors.New("invalid refresh token")
	}
	if revoked.Valid {
		mcpOAuthAudit(grant, "refresh_refused", "already_revoked")
		return grant, "", "", errors.New("invalid refresh token")
	}
	if expiry <= time.Now().Unix() {
		mcpOAuthAudit(grant, "refresh_refused", "refresh_expired")
		return grant, "", "", errors.New("invalid refresh token")
	}
	if err = json.Unmarshal([]byte(scopes), &grant.Scopes); err != nil {
		return grant, "", "", err
	}
	grant.Scopes = accesstokens.CurrentScopes(grant.Scopes)
	if err = json.Unmarshal([]byte(bounds), &grant.WorkflowIDs); err != nil {
		return grant, "", "", err
	}
	grant, err = bindAgentConnection(ctx, tx, grant)
	if err != nil {
		return grant, "", "", err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM tokens WHERE kind='access' AND family_id=? AND expires_at<=?`, grant.FamilyID, time.Now().Unix()); err != nil {
		return grant, "", "", err
	}
	// The refresh credential and its expiry stay fixed. Concurrent clients,
	// restarts and a lost response can all retry the same credential.
	grant.Expires = time.Now().Add(time.Hour)
	access, err := issueMCPOAuthToken(ctx, tx, &grant, "access", grant.Expires)
	if err != nil {
		return grant, "", "", err
	}
	if err := tx.Commit(); err != nil {
		return grant, "", "", err
	}
	mcpOAuthAudit(grant, "refresh_succeeded", "stable_refresh_token")
	return grant, access, raw, nil
}

// Only server-owned connection identifiers and fixed reasons belong here.
// Never log token values, token hashes, form bodies, or response payloads.
func mcpOAuthAudit(grant mcpOAuthGrant, event, reason string) {
	if event == "refresh_refused" {
		logOnChangeEvery("mcp_oauth_refresh_refused|"+grant.FamilyID+"|"+grant.ClientID+"|"+reason, logOnChangeSteady,
			"[MCP_OAUTH] event=%q family=%q client=%q reason=%q", event, grant.FamilyID, grant.ClientID, reason)
		return
	}
	log.Printf("[MCP_OAUTH] event=%q family=%q client=%q reason=%q", event, grant.FamilyID, grant.ClientID, reason)
}

type mcpOAuthConnection struct {
	Resource      string    `json:"resource"`
	ID            string    `json:"id"`
	ClientName    string    `json:"client_name"`
	Mode          string    `json:"mode"`
	CanSwitchMode bool      `json:"can_switch_mode"`
	Scopes        []string  `json:"scopes"`
	WorkflowIDs   []string  `json:"workflow_ids"`
	AllWorkflows  bool      `json:"all_workflows"`
	ExpiresAt     time.Time `json:"expires_at"`
}

var errMCPOAuthModeImmutable = errors.New("connection mode cannot be toggled for project-bound or agent-bound connections")

func mcpOAuthConnectionModeForScopes(scopes []string) string {
	if isMCPReadOnlyScopes(scopes) {
		return "read_only"
	}
	if !slices.Contains(scopes, "crews:write") && !slices.Contains(scopes, "runs:execute") && !slices.Contains(scopes, "messages:send") && !slices.Contains(scopes, "vault:manage") {
		return "read_only"
	}
	return "read_act"
}

func (s *mcpOAuthStore) Connections(ctx context.Context, userID string) ([]mcpOAuthConnection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.family_id,CASE WHEN a.agent_name IS NULL THEN c.name ELSE 'Agent: ' || a.agent_name END,a.agent_name IS NULL,t.scopes,MAX(t.expires_at),t.workflow_ids,t.resource FROM tokens t JOIN clients c ON c.id=t.client_id LEFT JOIN agent_connections a ON a.family_id=t.family_id WHERE t.user_id=? AND t.kind='refresh' AND t.revoked_at IS NULL AND t.expires_at>? GROUP BY t.family_id,c.name,a.agent_name,t.scopes,t.workflow_ids,t.resource ORDER BY MAX(t.expires_at) DESC`, userID, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	connections := []mcpOAuthConnection{}
	for rows.Next() {
		var c mcpOAuthConnection
		var scopes, bounds string
		var expiry int64
		var isPersonalClient bool
		if err := rows.Scan(&c.ID, &c.ClientName, &isPersonalClient, &scopes, &expiry, &bounds, &c.Resource); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(scopes), &c.Scopes); err != nil {
			return nil, err
		}
		c.Scopes = accesstokens.CurrentScopes(c.Scopes)
		c.Mode = mcpOAuthConnectionModeForScopes(c.Scopes)
		if err := json.Unmarshal([]byte(bounds), &c.WorkflowIDs); err != nil {
			return nil, err
		}
		_, projectBound := projectMCPAudienceForResource(c.Resource)
		c.AllWorkflows = !projectBound && len(c.WorkflowIDs) == 0 && isPersonalClient
		c.CanSwitchMode = c.AllWorkflows
		c.ExpiresAt = time.Unix(expiry, 0)
		connections = append(connections, c)
	}
	return connections, rows.Err()
}

func (s *mcpOAuthStore) SetFamilyMode(ctx context.Context, family, userID string, readOnly bool, claims *UserClaims) (string, []string, error) {
	var clientID, resource, bounds string
	if err := s.db.QueryRowContext(ctx, `SELECT client_id, resource, workflow_ids FROM tokens WHERE family_id=? AND user_id=? AND revoked_at IS NULL AND expires_at>? ORDER BY expires_at DESC LIMIT 1`, family, userID, time.Now().Unix()).Scan(&clientID, &resource, &bounds); err != nil {
		return "", nil, err
	}
	if _, projectBound := projectMCPAudienceForResource(resource); projectBound {
		return "", nil, errMCPOAuthModeImmutable
	}
	var agentID string
	if err := s.db.QueryRowContext(ctx, `SELECT agent_id FROM agent_connections WHERE family_id=?`, family).Scan(&agentID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, err
	} else if err == nil && agentID != "" {
		return "", nil, errMCPOAuthModeImmutable
	}
	var workflowIDs []string
	if json.Unmarshal([]byte(bounds), &workflowIDs) == nil && len(workflowIDs) > 0 {
		return "", nil, errMCPOAuthModeImmutable
	}
	var nextScopes []string
	nextMode := "read_act"
	if readOnly {
		nextScopes = mcpOAuthReadOnlyScopes()
		nextMode = "read_only"
	} else {
		nextScopes = mcpOAuthPersonScopes(claims)
	}
	encoded, err := json.Marshal(nextScopes)
	if err != nil {
		return "", nil, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET scopes=? WHERE family_id=? AND user_id=? AND revoked_at IS NULL`, string(encoded), family, userID)
	if err != nil {
		return "", nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return "", nil, sql.ErrNoRows
	}
	mcpOAuthAudit(mcpOAuthGrant{FamilyID: family, ClientID: clientID}, "family_mode_updated", nextMode)
	return nextMode, nextScopes, nil
}

func (s *mcpOAuthStore) RevokeFamily(ctx context.Context, family, userID string) error {
	return s.revokeFamily(ctx, family, userID, "explicit_disconnect")
}

func (s *mcpOAuthStore) revokeFamily(ctx context.Context, family, userID, reason string) error {
	grant := mcpOAuthGrant{FamilyID: family}
	if err := s.db.QueryRowContext(ctx, `SELECT client_id FROM tokens WHERE family_id=? AND user_id=? LIMIT 1`, family, userID).Scan(&grant.ClientID); err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at=COALESCE(revoked_at,?) WHERE family_id=? AND user_id=? AND revoked_at IS NULL`, time.Now().Unix(), family, userID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	mcpOAuthAudit(grant, "family_revoked", reason)
	return nil
}

// mcpOAuthRefusal is a consent the server refuses for a reason the person can act on (the request itself is intact).
type mcpOAuthRefusal struct{ error }

func (r *mcpOAuthRefusal) Unwrap() error { return r.error }
