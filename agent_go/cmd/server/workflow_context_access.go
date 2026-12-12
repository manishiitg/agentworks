package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
)

var errLinkedCrewUnavailable = errors.New("This linked project is unavailable or you no longer have access. Remove the link or choose a project you can open.")

type dashboardPageReadKey struct{}

// withDashboardPageRead scopes a read-only workspace client call inside
// handleReportPreviewFile / handleReportPreviewQuery to one project's db/ tree
// so a dashboard-only viewer (#4545: crewPageAccess without crewAccessFor) can
// read published dashboard pages and db/ data without opening general project
// file access.
func withDashboardPageRead(ctx context.Context, workspaceRoot string) context.Context {
	return context.WithValue(ctx, dashboardPageReadKey{}, workspaceProxyCleanPath(workspaceRoot))
}

func dashboardPageReadRoot(ctx context.Context) string {
	root, _ := ctx.Value(dashboardPageReadKey{}).(string)
	return root
}

// Recheck the registered Crew and its current audience for every workspace file operation.
// A session's saved folder grant never supplies permission by itself.
func requireCurrentCrewPathAccess(ctx context.Context, raw string) error {
	return requireCurrentCrewPathAccessFor(ctx, raw, false)
}

func requireCurrentCrewPathAccessFor(ctx context.Context, raw string, write bool) error {
	docs := fsutil.WorkspaceDocsRoot()
	logical := workspaceProxyCleanPath(raw)
	// Classify the path before requiring a person: non-Crew system work keeps
	// its existing policy; a Crew path never falls back to anonymous authority.
	if logical != crewSharedRootName && !strings.HasPrefix(logical, crewSharedRootName+"/") {
		return nil
	}
	claims := GetUserFromContext(ctx)
	if claims == nil || strings.TrimSpace(claims.UserID) == "" {
		return errLinkedCrewUnavailable
	}
	ref, ok := resolveCrewPath(ctx, claims.UserID, logical)
	if !ok {
		return errLinkedCrewUnavailable
	}
	// The owner-name cache has a TTL; authority must use the live registry's
	// mtime-aware cache so transfer/revocation never inherits that old owner.
	record, found := defaultProjectOwners().Lookup(crewProfileID, strings.TrimPrefix(ref.Root, crewSharedRootName+"/"))
	if !found || record.OwnerID == "" {
		return errLinkedCrewUnavailable
	}
	ref.OwnerID = record.OwnerID
	if crewAccessFor(claims, ref) == crewAccessNone {
		// Dashboard-only viewers (#4545) may read published pages and db/ data
		// strictly through the report preview endpoints after live crewPageAccess check.
		pageRoot := dashboardPageReadRoot(ctx)
		if write || pageRoot == "" || pageRoot != ref.Root || (ref.Rest != "db" && !strings.HasPrefix(ref.Rest, "db/")) || !crewPageAccess(claims, ref) {
			return errLinkedCrewUnavailable
		}
	}
	if _, err := fsutil.WorkspacePath(docs, logical); err != nil {
		return errLinkedCrewUnavailable
	}
	return nil
}

// Later tool calls rebuild their mount grants from the live session guard.
// Remove a linked Crew immediately when its current audience no longer admits
// this person; the person's own Crew and unrelated grants remain usable.
func refreshLinkedCrewSessionAccess(ctx context.Context, session string) {
	cfg := common.GetSessionShellConfig(session)
	if cfg == nil {
		return
	}
	var remove []string
	paths := append(append([]string(nil), cfg.ReadPaths...), cfg.WritePaths...)
	for _, path := range paths {
		if err := requireCurrentCrewPathAccess(ctx, path); err != nil {
			remove = appendUniqueStrings(remove, path)
		}
	}
	if len(remove) > 0 {
		updateWorkSessionWorkflowGuard(session, nil, remove...)
	}
}

// Context paths are untrusted request input. Resolve each existing workflow
// against this request's live user permissions before reading its context or
// granting tool/shell access. An unreadable manifest must never grant access.
func authorizeWorkflowContextPaths(ctx context.Context, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	denied := errors.New("One or more attached workflows are unavailable or you no longer have access. Remove the attachment and select an accessible workflow.")
	claims := GetUserFromContext(ctx)
	seen := map[string]bool{}
	result := make([]string, 0, len(paths))
	for _, raw := range paths {
		folder := strings.TrimSuffix(strings.TrimSpace(raw), "/")
		parts := strings.Split(folder, "/")
		if len(parts) != 2 || parts[0] != "Workflow" || parts[1] == "" || parts[1] == "." || parts[1] == ".." || strings.ContainsAny(folder, "\\\x00") {
			return nil, denied
		}
		if seen[folder] {
			continue
		}
		manifest, exists, err := ReadWorkflowManifest(ctx, folder)
		if err != nil || !exists || manifest == nil || !userAllowedWorkflowID(claims, manifest.ID) || workflowAccessForManifest(claims, manifest) == WorkflowAccessNone {
			return nil, denied
		}
		seen[folder] = true
		result = append(result, folder)
	}
	return result, nil
}

func contextReferenceReadRoot(userID, folder string) (string, bool) {
	folder = strings.TrimSuffix(strings.TrimSpace(folder), "/")
	if strings.ContainsAny(folder, "\\\x00") {
		return "", false
	}
	if ref, ok := resolveCrewPath(context.Background(), userID, folder); ok && ref.Rest == "" {
		return ref.Root, true
	}
	parts := strings.Split(folder, "/")
	switch {
	case len(parts) == 2 && parts[0] == "Workflow" && parts[1] != "" && parts[1] != "." && parts[1] != "..":
		return folder, true
	default:
		return "", false
	}
}

// isCrewContextShape accepts only a canonical Crew project root, with no subpath.
func isCrewContextShape(parts []string) bool {
	valid := func(name string) bool {
		return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, ".")
	}
	return len(parts) == 2 && parts[0] == crewSharedRootName && valid(parts[1])
}

// authorizeWorkflowContextPathsWithReadRoots keeps the durable/user-visible
// reference canonical while separately resolving the folder-guard root.
func authorizeWorkflowContextPathsWithReadRoots(ctx context.Context, paths []string) ([]string, []string, error) {
	return authorizeContextPathsWithReadRoots(ctx, paths, false)
}

// authorizeContextPathsWithReadRoots is authorizeWorkflowContextPathsWithReadRoots
// with one relaxation for a turn's saved attachments (skipMissing): an attached
// workflow or crew that no longer exists (its workflow.json / product.json is
// definitely absent) is dropped with a log line instead of failing the whole
// turn -- deleting a crew must not break every crew that had attached it.
// A saved workflow attachment the sender cannot read is dropped the same way.
// Anything else (a read error, a malformed manifest) still denies.
func authorizeContextPathsWithReadRoots(ctx context.Context, paths []string, skipMissing bool) ([]string, []string, error) {
	if len(paths) == 0 {
		return nil, nil, nil
	}
	denied := errors.New("One or more attached workflows or project projects are unavailable or you no longer have access. Remove the attachment and select an accessible project.")
	claims := GetUserFromContext(ctx)
	seen := map[string]bool{}
	result := make([]string, 0, len(paths))
	readRoots := make([]string, 0, len(paths))
	for _, raw := range paths {
		folder := strings.TrimSuffix(strings.TrimSpace(raw), "/")
		parts := strings.Split(folder, "/")
		if strings.ContainsAny(folder, "\\\x00") {
			logContextDenial(claims, folder, "invalid characters")
			return nil, nil, denied
		}
		if seen[folder] {
			continue
		}
		userID := ""
		if claims != nil {
			userID = claims.UserID
		}
		if side, scopeID, targetProjectID, isMachine := parseLinkedMachineTarget(folder); isMachine {
			if claims == nil || strings.TrimSpace(userID) == "" || !IsLocalMode() {
				logContextDenial(claims, folder, "machine reference requires local mode and user")
				if skipMissing {
					continue
				}
				return nil, nil, denied
			}
			if side == linkedMachineSideSSH {
				conn, connErr := desktopConnectionFor(userID, scopeID)
				if connErr != nil || conn.Kind != desktopConnectionKindSSH {
					logContextDenial(claims, folder, "ssh connection not available for user")
					if skipMissing {
						continue
					}
					return nil, nil, denied
				}
			} else if side == linkedMachineSideDevice {
				if localDevice := desktopMachineID(); localDevice != "" && scopeID == localDevice {
					log.Printf("[CREW_LINK] event=refused action=turn_machine_ref side=device scope=%s project=%s reason=same_machine", scopeID, targetProjectID)
					if skipMissing {
						continue
					}
					return nil, nil, denied
				}
				if !deviceReachableForTurnRef(ctx, userID, scopeID) {
					log.Printf("[CREW_LINK] event=refused action=turn_machine_ref side=device scope=%s project=%s reason=different_company_server", scopeID, targetProjectID)
					if skipMissing {
						continue
					}
					return nil, nil, denied
				}
			}
			if side == linkedMachineSideSSH {
				log.Printf("[CREW_LINK] event=turn_machine_ref_admitted side=%s scope=%s project=%s reason=offline_fallback", side, scopeID, targetProjectID)
			} else {
				log.Printf("[CREW_LINK] event=turn_machine_ref_admitted side=%s scope=%s project=%s", side, scopeID, targetProjectID)
			}
			seen[folder] = true
			result = append(result, folder)
			readRoots = append(readRoots, folder)
			continue
		}
		readRoot, validShape := contextReferenceReadRoot(userID, folder)
		if !validShape {
			if skipMissing {
				// A saved reference may outlive its registered project or path.
				// Omit it without reading or resolving a retired location.
				log.Printf("[WORKFLOW_CONTEXT] Skipping attached project %s: it is no longer a registered workflow or project path", folder)
				continue
			}
			logContextDenial(claims, folder, "not a workflow or crew path")
			return nil, nil, denied
		}
		project, _, projectPath := projectProductForPath(readRoot)
		switch {
		case len(parts) == 2 && parts[0] == "Workflow" && parts[1] != "" && parts[1] != "." && parts[1] != "..":
			if skipMissing {
				if _, exists, err := ReadWorkflowManifest(ctx, folder); err == nil && !exists {
					log.Printf("[WORKFLOW_CONTEXT] Skipping attached workflow %s: it no longer exists", folder)
					continue
				}
			}
			if _, err := authorizeWorkflowContextPaths(ctx, []string{folder}); err != nil {
				logContextDenial(claims, folder, "workflow not readable by this user")
				if skipMissing {
					// Left out of this turn (the agent never sees its files); an
					// attachment the owner shared must not block someone who can
					// open the product.
					continue
				}
				return nil, nil, denied
			}
		case isCrewContextShape(parts) && (!projectPath || project.ProfileID == "work"):
			if claims == nil || strings.TrimSpace(claims.UserID) == "" {
				logContextDenial(claims, folder, "no user for a crew attachment")
				return nil, nil, denied
			}
			if err := requireCurrentCrewPathAccess(ctx, readRoot); err != nil {
				logContextDenial(claims, folder, "crew not accessible to this user")
				if skipMissing {
					continue
				}
				return nil, nil, err
			}

			rawManifest, exists, err := readFileFromWorkspace(ctx, readRoot+"/product.json")
			if skipMissing && err == nil && !exists {
				log.Printf("[WORKFLOW_CONTEXT] Skipping attached crew %s: it no longer exists", folder)
				continue
			}
			if err != nil || !exists {
				logContextDenial(claims, folder, "crew has no product.json")
				return nil, nil, denied
			}
			var manifest productProjectManifest
			if json.Unmarshal([]byte(rawManifest), &manifest) != nil || !strings.EqualFold(strings.TrimSpace(manifest.Product), "work") || strings.TrimSpace(manifest.ID) == "" {
				logContextDenial(claims, folder, "crew product.json is not a Work crew")
				return nil, nil, denied
			}
		default:
			logContextDenial(claims, folder, "unsupported attachment path")
			return nil, nil, denied
		}
		seen[folder] = true
		result = append(result, folder)
		readRoots = append(readRoots, readRoot)
	}
	return result, readRoots, nil
}

// mergeDurableWorkflowContextPaths adds workflow.json links to the transient
// # references supplied by a client. Authorization intentionally remains in
// authorizeWorkflowContextPaths so saved links are rechecked on every turn.
func mergeDurableWorkflowContextPaths(ctx context.Context, selectedFolder string, transient []string) []string {
	selected := strings.TrimSuffix(strings.TrimSpace(selectedFolder), "/")
	if !strings.HasPrefix(selected, "Workflow/") {
		return appendUniqueStrings(nil, transient...)
	}
	manifest, exists, err := ReadWorkflowManifest(ctx, selected)
	if err != nil || !exists || manifest == nil {
		return appendUniqueStrings(nil, transient...)
	}
	return appendUniqueStrings(manifest.WorkflowContextPaths, transient...)
}

// admitTurnContextPaths merges a turn's saved workflow links with its
// one-message # references and authorizes them, recording the allowed paths
// and their read roots on req. handleQuery and the bot dry run share it.
func admitTurnContextPaths(ctx context.Context, req *QueryRequest) error {
	req.WorkflowContextPaths = mergeDurableWorkflowContextPaths(ctx, req.SelectedFolder, req.WorkflowContextPaths)
	authCtx := workflowContextAuthorizationContext(ctx)
	contextPaths, contextReadPaths, err := authorizeContextPathsWithReadRoots(authCtx, req.WorkflowContextPaths, true)
	if err != nil {
		return err
	}
	requested := map[string]bool{}
	for _, raw := range req.WorkflowContextPaths {
		requested[strings.TrimSuffix(strings.TrimSpace(raw), "/")] = true
	}
	req.omittedWorkflowContextCount = len(requested) - len(contextPaths)
	req.WorkflowContextPaths = contextPaths
	req.authorizedWorkflowContextReadPaths = contextReadPaths
	return nil
}

// omittedWorkflowContextNote tells the agent that attached context was left
// out for this person, so it does not answer as if it had the full context.
func omittedWorkflowContextNote(n int) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "\n\nNote: 1 attached workflow or project was left out because this person cannot open it.\n"
	}
	return fmt.Sprintf("\n\nNote: %d attached workflows or projects were left out because this person cannot open them.\n", n)
}

// workflowContextAuthorizationContext is the identity a turn's attachments
// are checked against. A bot turn runs on its resource owner's behalf (the
// crew or trigger owner, execution_principal.go), and the attachments saved on
// that crew are the owner's context: they are checked as the owner, so a crew
// answering in Slack has the same attached context as in the owner's web chat
// (user decision 2026-09-26). Every other turn is checked as its caller.
func workflowContextAuthorizationContext(ctx context.Context) context.Context {
	claims := GetUserFromContext(ctx)
	if claims == nil || claims.ExecutionPrincipal == nil {
		return ctx
	}
	ownerID := strings.TrimSpace(claims.ExecutionPrincipal.ResourceOwnerID)
	if ownerID == "" {
		return ctx
	}
	owner := &UserClaims{UserID: ownerID, Username: ownerID}
	if record := directoryUserFor(ownerID, "", ""); record != nil {
		owner.Username = record.Username
		owner.Email = record.Email
	}
	return context.WithValue(ctx, UserContextKey, owner)
}

// logContextDenial records which attachment refused a turn and why; the
// user-facing error is deliberately generic.
func logContextDenial(claims *UserClaims, folder, reason string) {
	userID, principal := "", ""
	if claims != nil {
		userID = claims.UserID
		if claims.ExecutionPrincipal != nil {
			principal = claims.ExecutionPrincipal.Kind
		}
	}
	log.Printf("[CONTEXT_ACCESS] attachment %q refused for user=%s principal=%s: %s", folder, userID, principal, reason)
}
