package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
)

var knowledgebaseInstance struct {
	sync.Mutex
	service *knowledgebase.Service
	config  knowledgebase.Config
}

func knowledgebaseConfig() (knowledgebase.Config, error) {
	org := strings.TrimSpace(os.Getenv("AGENTWORKS_KNOWLEDGEBASE_ORG"))
	if org == "" {
		org = "installation"
	}
	root := strings.TrimSpace(os.Getenv("AGENTWORKS_KNOWLEDGEBASE_ROOT"))
	explicitRoot := root != ""
	if root == "" {
		state, err := workflowCLIStateRoot()
		if err != nil {
			return knowledgebase.Config{}, err
		}
		sum := sha256.Sum256([]byte(org))
		root = filepath.Join(state, "knowledgebase", hex.EncodeToString(sum[:16]))
	}
	if !filepath.IsAbs(root) {
		return knowledgebase.Config{}, fmt.Errorf("AGENTWORKS_KNOWLEDGEBASE_ROOT must be absolute")
	}
	root = filepath.Clean(root)
	// Resolve existing ancestor symlinks even before this data directory exists.
	canonical := func(p string) string {
		p, _ = filepath.Abs(p)
		var tail []string
		for {
			if resolved, err := filepath.EvalSymlinks(p); err == nil {
				for i := len(tail) - 1; i >= 0; i-- {
					resolved = filepath.Join(resolved, tail[i])
				}
				return resolved
			}
			parent := filepath.Dir(p)
			if parent == p {
				return p
			}
			tail = append(tail, filepath.Base(p))
			p = parent
		}
	}
	inside := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	root = canonical(root)
	// Brain's private data (access database, requests, journal) stays outside the workspace tool roots.
	for _, docs := range []string{fsutil.WorkspaceDocsRoot(), fsutil.WorkspaceShellRoot()} {
		docs = canonical(docs)
		if inside(docs, root) || inside(root, docs) {
			return knowledgebase.Config{}, fmt.Errorf("Brain data must be outside workspace tool roots")
		}
	}
	// Its notes are plain files in the documents tree, Brain/, a normal Git folder like every product's (PLAT-633).
	// An explicitly placed Brain (AGENTWORKS_KNOWLEDGEBASE_ROOT, as tests and custom installs set) keeps its notes
	// inside that root unless AGENTWORKS_KNOWLEDGEBASE_LIVE_ROOT names another folder.
	live := strings.TrimSpace(os.Getenv("AGENTWORKS_KNOWLEDGEBASE_LIVE_ROOT"))
	if live == "" && explicitRoot {
		live = filepath.Join(root, "live")
	}
	if live == "" {
		live = filepath.Join(fsutil.WorkspaceDocsRoot(), brainFolderName)
	}
	if !filepath.IsAbs(live) {
		return knowledgebase.Config{}, fmt.Errorf("Brain's folder must be absolute")
	}
	live = canonical(live)
	branch := strings.TrimSpace(os.Getenv("AGENTWORKS_KNOWLEDGEBASE_BACKUP_BRANCH"))
	if branch == "" {
		branch = "main"
	}
	return knowledgebase.Config{Root: root, LiveRoot: live, OrganizationID: org, BackupRemote: strings.TrimSpace(os.Getenv("AGENTWORKS_KNOWLEDGEBASE_BACKUP_REMOTE")), BackupBranch: branch, BackupEncryptionKey: string(deriveSecretsKey()), AllowPrivateBackup: os.Getenv("AGENTWORKS_KNOWLEDGEBASE_BACKUP_ALLOW_PRIVATE") == "true", SecretResolver: knowledgebaseBackupSecret, Embedder: knowledgebase.AutoEmbedderFromEnv()}, nil
}

func knowledgebaseService() (*knowledgebase.Service, error) {
	config, err := knowledgebaseConfig()
	if err != nil {
		return nil, err
	}
	knowledgebaseInstance.Lock()
	defer knowledgebaseInstance.Unlock()
	if knowledgebaseInstance.service == nil || !sameKnowledgebaseConfig(knowledgebaseInstance.config, config) {
		if knowledgebaseInstance.service != nil {
			_ = knowledgebaseInstance.service.Close()
		}
		if err := moveBrainNotesIntoDocuments(filepath.Join(config.Root, "live"), config.LiveRoot); err != nil {
			return nil, fmt.Errorf("move Brain's notes into %s: %w", brainFolderName, err)
		}
		service, err := knowledgebase.New(config)
		if err != nil {
			return nil, err
		}
		knowledgebaseInstance.service, knowledgebaseInstance.config = service, config
		// Brain's folder is a Git repository from the start, not only once a Brain chat opens it (PLAT-633).
		if folder, gitErr := service.EnsureGitRepository(context.Background()); gitErr != nil {
			log.Printf("[BRAIN] Git folder not ready: %v", gitErr)
		} else {
			log.Printf("[BRAIN] Git folder ready at %s (origin configured: %v)", folder.Path, folder.Remote != "")
		}
		if config.Embedder != nil {
			log.Printf("[BRAIN] event=embedder_ready model=%s", config.Embedder.Model())
		} else {
			log.Printf("[BRAIN] event=embedder_disabled reason=no_api_key_or_disabled")
		}
	}
	return knowledgebaseInstance.service, nil
}

func knowledgebaseSyncIdentities(ctx context.Context, service *knowledgebase.Service) error {
	directory, err := loadUserDirectory()
	if err != nil {
		return fmt.Errorf("platform identities unavailable")
	}
	if IsMultiUserMode() && (directory == nil || len(directory.Users) == 0) {
		return fmt.Errorf("platform identities unavailable: refusing an empty directory snapshot")
	}
	var identities []knowledgebase.Identity
	if !IsMultiUserMode() {
		id := GetDefaultUserID()
		identities = append(identities, knowledgebase.Identity{ID: id, Name: id, Type: "user"})
	}
	if directory != nil {
		for _, user := range directory.Users {
			identities = append(identities, knowledgebase.Identity{ID: user.ID, Name: firstNonEmptyTrimmed(user.Username, user.Email, user.ID), Type: "user", Disabled: user.Disabled})
		}
	}
	if err := service.SyncPlatformIdentities(ctx, identities); err != nil {
		return err
	}
	knowledgebaseSyncTeams(service)
	return knowledgebaseEnsureDefaultFolder(ctx, service, directory, identities)
}

func knowledgebaseSyncTeams(service *knowledgebase.Service) {
	if service == nil {
		return
	}
	rawTeams, err := readCompanyTeams()
	if err != nil {
		return
	}
	kbTeams := make([]knowledgebase.Team, 0, len(rawTeams))
	for _, t := range rawTeams {
		kbTeams = append(kbTeams, knowledgebase.Team{
			ID:      t.ID,
			Name:    t.Name,
			Members: append([]string(nil), t.Members...),
		})
	}
	service.SetCompanyTeams(kbTeams)
}

func knowledgebaseUserTeamIDs(userID string) []string {
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.HasPrefix(userID, "service_") {
		return nil
	}
	rawTeams, err := readCompanyTeams()
	if err != nil {
		return nil
	}
	var ids []string
	for _, t := range rawTeams {
		for _, m := range t.Members {
			if m == userID {
				ids = append(ids, t.ID)
				break
			}
		}
	}
	return ids
}

// Every deployment starts Brain with this top-level folder, and every active person is offered Editor on it (see EnsureDefaultFolder).
// Without a folder a member who is not an administrator has nowhere to save. A failure is logged, never blocks the request that synced.
const (
	brainDefaultFolder = "Shared"
	brainDefaultRole   = "Editor"
)

func knowledgebaseEnsureDefaultFolder(ctx context.Context, service *knowledgebase.Service, directory *userDirectory, identities []knowledgebase.Identity) error {
	if directory == nil {
		return nil
	}
	for _, user := range directory.Users {
		if roleForRecord(&user) == UserRoleAdmin && !user.Disabled {
			admin := knowledgebase.Principal{IdentityID: user.ID, IsAdmin: true}
			admin.Recheck = func(ctx context.Context) error {
				live, err := loadUserDirectory()
				if err != nil {
					return err
				}
				if live != nil {
					for _, current := range live.Users {
						if current.ID == user.ID && roleForRecord(&current) == UserRoleAdmin && !current.Disabled {
							return ctx.Err()
						}
					}
				}
				return fmt.Errorf("Brain bootstrap administrator is no longer active")
			}
			if err := service.EnsureDefaultFolder(ctx, admin, brainDefaultFolder, brainDefaultRole, identities); err != nil {
				log.Printf("[BRAIN] default folder %q not ready: %v", brainDefaultFolder, err)
				return nil
			}
			if err := seedKnowledgebaseStarter(ctx, service, admin); err != nil {
				log.Printf("[BRAIN] starter content not ready: %v", err)
			}
			return nil
		}
	}
	return nil
}

// knowledgebaseMCPAllowed is who may connect to Brain through the MCP: every active account on a server that runs
// the product. What a connection can read or write is still decided by folder roles, so this grants no content.
func knowledgebaseMCPAllowed(claims *UserClaims) bool {
	return claims != nil && strings.TrimSpace(claims.UserID) != "" && productEnabled("knowledgebase") && !directoryUserIsDisabled(claims)
}

// knowledgebaseProductAllowed is the Brain product for the app and for agents running as the person: the
// `knowledgebase` product on the account (administrators have every product). A connection (MCP or local token) is
// bounded by its own scopes instead, so it needs only knowledgebaseMCPAllowed.
func knowledgebaseProductAllowed(claims *UserClaims) bool {
	return knowledgebaseMCPAllowed(claims) && (claims.AccessToken != nil || userAllowedProduct(claims, "knowledgebase"))
}

func knowledgebasePrincipal(r *http.Request, claims *UserClaims) knowledgebase.Principal {
	if claims == nil {
		return knowledgebase.Principal{}
	}
	p := knowledgebase.Principal{
		IdentityID: claims.UserID,
		IsAdmin:    currentUserIsAdmin(r),
		TeamIDs:    knowledgebaseUserTeamIDs(claims.UserID),
	}
	wasAdmin := p.IsAdmin
	p.Recheck = func(ctx context.Context) error {
		if !knowledgebaseProductAllowed(claims) || (wasAdmin && !currentUserIsAdmin(r)) {
			return &knowledgebase.Error{Code: "FORBIDDEN", Message: "This identity no longer has the required platform access."}
		}
		if claims.AccessToken == nil {
			return ctx.Err()
		}
		// Local tokens and OAuth MCP connections ("oauth-" IDs) are verified in their own stores.
		if live, err := activeExternalGrantClaims(ctx, claims.AccessToken.ID); err != nil || live == nil || live.UserID != claims.UserID {
			return &knowledgebase.Error{Code: "FORBIDDEN", Message: "This connection is expired or revoked."}
		}
		return nil
	}
	if token := claims.AccessToken; token != nil {
		if token.KnowledgebaseIdentityID != "" {
			p.IdentityID = token.KnowledgebaseIdentityID
			p.IsAdmin = false
			p.TeamIDs = knowledgebaseUserTeamIDs(p.IdentityID)
			wasAdmin = false
		}
		if token.KnowledgebaseFolders != nil {
			caps := append([]knowledgebase.Cap{}, (*token.KnowledgebaseFolders)...)
			p.Caps = &caps
		}
		if !token.Allows("knowledgebase:write") {
			if p.Caps == nil {
				caps := []knowledgebase.Cap{{FolderPath: "", Role: "reader"}}
				p.Caps = &caps
			} else {
				for i := range *p.Caps {
					(*p.Caps)[i].Role = "reader"
				}
			}
		}
	}
	return p
}

func knowledgebaseHTTPError(w http.ResponseWriter, r *http.Request, stage string, err error) {
	// Only the caller cancelling this request is quiet. A live caller still needs
	// an error if an internal operation is cancelled or reaches its deadline.
	if errors.Is(r.Context().Err(), context.Canceled) && errors.Is(err, context.Canceled) {
		return
	}
	if step := knowledgebase.DiagnosticStep(err); step != "" {
		stage = step
	}
	var domain *knowledgebase.Error
	if !errors.As(err, &domain) {
		knowledgebaseLogUnavailable(r, stage, err)
		externalError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Brain is temporarily unavailable.")
		return
	}
	status := http.StatusBadRequest
	switch domain.Code {
	case "NOT_FOUND":
		status = http.StatusNotFound
	case "FORBIDDEN":
		status = http.StatusForbidden
	case "VERSION_CONFLICT", "ACL_VERSION_CONFLICT", "NAME_CONFLICT", "REQUEST_ID_REUSE", "BACKUP_VERSION_CONFLICT", "BACKUP_BRANCH_ADVANCED", "BACKUP_REMOTE_CHANGED", "PATH_PENDING_DELETION_BACKUP":
		status = http.StatusConflict
	case "BACKUP_BUSY", "REQUEST_IN_PROGRESS":
		status = http.StatusConflict
	case "BACKUP_UNAVAILABLE", "BACKUP_OUTCOME_UNKNOWN":
		status = http.StatusServiceUnavailable
		knowledgebaseLogUnavailable(r, stage, err)
	case "LIMIT_EXCEEDED":
		status = http.StatusRequestEntityTooLarge
	case "GIT_MISSING": // logged once where it is found
		status = http.StatusServiceUnavailable
	}
	if domain.RetryAfter != nil {
		w.Header().Set("Retry-After", strconv.Itoa(*domain.RetryAfter))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": domain})
}

func knowledgebaseLogUnavailable(r *http.Request, stage string, err error) {
	class := "internal"
	var syntax *json.SyntaxError
	var valueType *json.UnmarshalTypeError
	var domain *knowledgebase.Error
	switch {
	case errors.Is(err, context.Canceled):
		class = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		class = "deadline_exceeded"
	case errors.Is(err, os.ErrPermission):
		class = "permission_denied"
	case errors.Is(err, os.ErrNotExist):
		class = "not_found"
	case errors.As(err, &syntax), errors.As(err, &valueType):
		class = "invalid_json"
	case errors.As(err, &domain):
		if domain.Code == "BACKUP_OUTCOME_UNKNOWN" {
			class = "backup_outcome_unknown"
		} else {
			class = "backup_unavailable"
		}
	}
	log.Printf("[KB_ERROR] request_id=%q stage=%s class=%s", requestLogID(r), stage, class)
}

func knowledgebaseWriteJSON(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
}

func (api *StreamingAPI) handleKnowledgebaseViewer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if !knowledgebaseProductAllowed(claims) {
		externalError(w, http.StatusNotFound, "NOT_FOUND", "Brain not found.")
		return
	}
	// Reader endpoints never admit a content mutation or an access mutation.
	tool := ""
	switch strings.TrimPrefix(r.URL.Path, "/api/knowledgebase/") {
	case "bootstrap":
		cfg, err := knowledgebaseConfig()
		if err != nil {
			knowledgebaseHTTPError(w, r, "config", err)
			return
		}
		service, err := knowledgebaseService()
		if err != nil {
			knowledgebaseHTTPError(w, r, "store_open", err)
			return
		}
		backupConfigured, err := service.BackupConfigured()
		if err != nil {
			knowledgebaseHTTPError(w, r, "backup_config", err)
			return
		}
		knowledgebaseWriteJSON(w, apicontract.KnowledgeBootstrap{OrganizationID: cfg.OrganizationID, ProfileID: "knowledgebase", ChatWorkspace: "Chats/Knowledgebase", IsAdmin: currentUserIsAdmin(r), IdentityID: claims.UserID, CanWrite: service.CanWriteSomewhere(knowledgebasePrincipal(r, claims)), BackupConfigured: backupConfigured, GitMissing: knowledgebase.GitMissingMessage()})
		return
	case "folders":
		tool = "list_knowledgebase_folders"
	case "entries":
		tool = "list_knowledgebase"
	case "read":
		tool = "read_knowledgebase"
	case "search":
		tool = "search_knowledgebase"
	case "access":
		tool = "get_knowledgebase_access"
	case "backup":
		tool = "get_knowledgebase_backup_status"
	case "changes":
		tool = "list_knowledgebase_changes"
	case "diff":
		tool = "read_knowledgebase_diff"
	default:
		externalError(w, http.StatusNotFound, "NOT_FOUND", "Brain endpoint not found.")
		return
	}
	args := map[string]any{}
	for _, key := range []string{"folder_path", "entry_id", "path", "query", "mode", "type", "tag", "cursor", "glob", "since"} {
		if r.URL.Query().Has(key) {
			args[key] = r.URL.Query().Get(key)
		}
	}
	for _, key := range []string{"limit", "depth", "start_line", "end_line"} {
		if raw := r.URL.Query().Get(key); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil {
				externalError(w, 400, "INVALID_ARGUMENT", "Invalid integer parameter.")
				return
			}
			args[key] = value
		}
	}
	service, err := knowledgebaseService()
	if err != nil {
		knowledgebaseHTTPError(w, r, "store_open", err)
		return
	}
	if err = knowledgebaseSyncIdentities(r.Context(), service); err != nil {
		knowledgebaseHTTPError(w, r, "identity_sync", err)
		return
	}
	result, err := service.Call(r.Context(), knowledgebasePrincipal(r, claims), tool, args)
	if err != nil {
		knowledgebaseHTTPError(w, r, "operation", err)
		return
	}
	knowledgebaseWriteJSON(w, result)
}

func isExternalKnowledgebaseTool(name string) bool {
	return knowledgebase.IsMCPTool(name)
}

func (api *StreamingAPI) externalKnowledgebaseCall(w http.ResponseWriter, r *http.Request, tool string, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	if !knowledgebaseProductAllowed(claims) {
		externalError(w, 404, "NOT_FOUND", "Brain not found.")
		return
	}
	if !knowledgebaseConnectionAllowsAction(claims, tool, args) {
		externalError(w, http.StatusForbidden, "insufficient_scope", "This connection does not allow the requested Brain action.")
		return
	}
	service, err := knowledgebaseService()
	if err != nil {
		knowledgebaseHTTPError(w, r, "store_open", err)
		return
	}
	if err = knowledgebaseSyncIdentities(r.Context(), service); err != nil {
		knowledgebaseHTTPError(w, r, "identity_sync", err)
		return
	}
	principal := knowledgebasePrincipal(r, claims)
	// Only this authenticated external boundary enables direct access actions.
	// App chat continues to use proposals; managed sessions remain content-only.
	if action, _ := args["action"].(string); tool == knowledgebase.ToolAccess && action != "inspect" {
		principal.AccessOnly = true
	}
	result, err := knowledgebaseDispatch(r.Context(), service, principal, claims.UserID, tool, args)
	if err != nil {
		knowledgebaseHTTPError(w, r, "operation", err)
		return
	}
	knowledgebaseWriteJSON(w, map[string]any{"result": result})
}

// knowledgebaseBackupSecret reads a platform (global) secret for a backup destination that names one. Only the
// administrator who sets backup up can name a secret, and only an unrestricted administrator can configure it.
// sameKnowledgebaseConfig compares everything except the secret resolver (a function, always the same one).
func sameKnowledgebaseConfig(a, b knowledgebase.Config) bool {
	return a.Root == b.Root && a.LiveRoot == b.LiveRoot && a.OrganizationID == b.OrganizationID && a.BackupRemote == b.BackupRemote &&
		a.BackupBranch == b.BackupBranch && a.AllowPrivateBackup == b.AllowPrivateBackup && a.BackupEncryptionKey == b.BackupEncryptionKey
}

// startBrainAutoPush delivers Brain's commits to its Git backup a few minutes after the last change, so the backup
// follows every save without anyone asking (owner, 2026-10-08). AGENTWORKS_BRAIN_AUTO_PUSH=off turns it off. A
// remote edited elsewhere is never overwritten: the push stops and the reason is logged and kept for Brain's status.
func startBrainAutoPush(ctx context.Context) {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AGENTWORKS_BRAIN_AUTO_PUSH")), "off") {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		lastError := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			service, err := knowledgebaseService()
			if err != nil {
				continue
			}
			runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			pushed, err := service.AutoPush(runCtx, 5*time.Minute, time.Now())
			cancel()
			switch {
			case err != nil && err.Error() != lastError:
				log.Printf("[BRAIN] automatic backup push: %v", err)
				lastError = err.Error()
			case pushed:
				log.Printf("[BRAIN] automatic backup push: delivered")
				lastError = ""
			case err == nil:
				lastError = ""
			}
		}
	}()
}
